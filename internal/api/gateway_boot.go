package api

import (
	"context"
	"fmt"
	"time"

	"github.com/xiaobei/singbox-manager/internal/gateway"
	"github.com/xiaobei/singbox-manager/internal/logger"
)

// RecoverStartup 在调度和监听之前执行。跨启动回滚未确认变更时保持核心停止。
func (s *Server) RecoverStartup(ctx context.Context) {
	blocked := s.agentWriteBlocked()
	s.RecoverAgentOperations()
	if blocked || s.agentWriteBlocked() {
		return
	}
	if err := s.resumeDNS(ctx, 2*time.Second); err != nil {
		logger.Printf("DNS 旁路自动恢复失败，请在部署与设备检查网关：%v", logger.Redact(err.Error()))
	}
}

func (s *Server) resumeDNS(ctx context.Context, delay time.Duration) error {
	settings := s.store.GetSettings()
	c := gateway.Normalize(settings.Gateway)
	if s.platform != "linux" || settings.DeploymentRole != "gateway" || !c.Enabled || c.AccessMode != "dns" || s.processManager.IsRunning() {
		return nil
	}
	plan, err := gateway.Preview("gateway", c)
	if err != nil {
		return err
	}
	if err = s.checkGatewayRecord(settings); err != nil {
		return err
	}
	checked := false
	// 只重试辅助服务连接与写入前的网络检查，绝不重复提交结果未知的事务。
	for attempt := 0; attempt < 16; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		status, statusErr := s.gateway.Status(ctx)
		if statusErr != nil {
			err = statusErr
			continue
		}
		if !status.Rebooted {
			return nil
		}
		if status.ConfigDigest != plan.ConfigDigest || status.Drift || status.Applied || !status.RecoveryRequired {
			return fmt.Errorf("旧网关状态或拓扑不一致，拒绝自动恢复")
		}
		// 直接启动已应用文件，避免将保存但未应用的策略带入本次启动。
		if !checked {
			raw, exists, readErr := s.readAppliedConfig()
			if readErr != nil || !exists {
				return fmt.Errorf("无法读取已应用的核心配置")
			}
			if err = s.processManager.CheckConfig(raw); err != nil {
				return err
			}
			checked = true
		}
		result, resumeErr := s.gateway.ResumeDNS(ctx, c)
		if resumeErr != nil {
			err = gatewayFailure(result, resumeErr)
			if result.Rebooted && networkPending(result.Findings) {
				continue
			}
			// 响应丢失时，只有本次启动已完整接管同一拓扑才继续。
			if result.Rebooted || ctx.Err() != nil {
				return err
			}
			result, statusErr = s.gateway.Status(ctx)
			if statusErr != nil || !result.Applied {
				return err
			}
		}
		if !result.Applied || result.Rebooted || result.Drift || result.RecoveryRequired || result.ConfigDigest != plan.ConfigDigest {
			return gatewayFailure(result, fmt.Errorf("辅助服务未确认 DNS 旁路已恢复"))
		}
		return s.startResumedDNS(ctx)
	}
	return err
}

func (s *Server) startResumedDNS(ctx context.Context) error {
	var err error
	if err = ctx.Err(); err == nil {
		err = s.processManager.Start()
	}
	if err == nil {
		logger.Printf("主机重启后已恢复 DNS 旁路并启动核心")
		return nil
	}
	// Start 已做健康检查和失败停机。仅撤回本次接管，保留原恢复点和用户配置。
	if s.processManager.IsRunning() {
		return fmt.Errorf("核心仍在运行，保留网关资源等待核对：%w", err)
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	after, rollbackErr := s.gateway.Rollback(cleanup)
	if rollbackErr != nil || after.Applied || after.RecoveryRequired || after.Drift {
		return fmt.Errorf("核心启动失败：%w，网关撤回未完成：%v", err, rollbackErr)
	}
	return fmt.Errorf("核心启动失败，已撤回本次接管：%w", err)
}

func networkPending(findings []gateway.Finding) bool {
	for _, f := range findings {
		if f.Severity != "error" {
			continue
		}
		switch f.Code {
		case "lan_address", "uplink", "default_route_missing", "return_route":
		default:
			return false
		}
	}
	return true
}
