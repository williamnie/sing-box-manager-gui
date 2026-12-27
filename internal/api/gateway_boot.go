package api

import (
	"context"
	"fmt"
	"time"

	"github.com/xiaobei/singbox-manager/internal/gateway"
	"github.com/xiaobei/singbox-manager/internal/logger"
	"github.com/xiaobei/singbox-manager/internal/storage"
)

func (s *Server) resumeGateway(ctx context.Context, settings *storage.Settings, topology string, delay time.Duration) error {
	c := gateway.Normalize(settings.Gateway)
	if s.platform != "linux" || settings.DeploymentRole != "gateway" || !c.Enabled {
		return fmt.Errorf("仅支持恢复已启用的 Linux 网关")
	}
	plan, err := gateway.Preview("gateway", c)
	if err != nil {
		return err
	}
	if err = s.checkGatewayRecord(settings); err != nil {
		return err
	}
	resume := s.gateway.ResumeDNS
	if c.AccessMode == "full" {
		if topology != plan.ConfigDigest {
			return fmt.Errorf("完整网关拓扑与开启自动恢复时不一致")
		}
		if _, err = s.readGatewayBackup(); err != nil {
			return err
		}
		resume = s.gateway.ResumeFull
	}
	var start func() error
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
			if status.Applied && !status.Drift && !status.RecoveryRequired && status.ConfigDigest == plan.ConfigDigest && s.processManager.IsRunning() {
				return nil
			}
			if status.RecoveryRequired || status.Drift || c.AccessMode == "full" {
				return gatewayFailure(status, fmt.Errorf("辅助服务未确认主机重启，请手动检查"))
			}
			return nil
		}
		if status.ConfigDigest != plan.ConfigDigest || status.Drift || status.Applied || !status.RecoveryRequired {
			return fmt.Errorf("旧网关状态或拓扑不一致，拒绝自动恢复")
		}
		// 直接启动已应用文件，避免将保存但未应用的策略带入本次启动。
		if start == nil {
			if start, err = s.prepareBootCore(ctx, settings); err != nil {
				return err
			}
		}
		result, resumeErr := resume(ctx, c)
		if resumeErr != nil {
			err = resumeErr
			for _, f := range result.Findings {
				if f.Severity == "error" && f.Message != "" {
					err = fmt.Errorf("%w\n%s", err, f.Message)
				}
			}
			if result.Rebooted && networkPending(result.Findings) {
				continue
			}
			// 响应丢失时，只有本次启动已完整接管同一拓扑才继续。
			if result.Rebooted {
				return err
			}
			// 管理器收到停止信号时仍须核对结果，确认本次接管后才能安全撤回。
			verify, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			result, statusErr = s.gateway.Status(verify)
			cancel()
			if statusErr != nil || !result.Applied {
				return err
			}
		}
		if !result.Applied || result.Rebooted || result.Drift || result.RecoveryRequired || result.ConfigDigest != plan.ConfigDigest {
			return gatewayFailure(result, fmt.Errorf("辅助服务未确认接管已恢复"))
		}
		return s.startResumedGateway(start)
	}
	return err
}

func (s *Server) startResumedGateway(start func() error) error {
	err := start()
	if err == nil {
		logger.Printf("主机重启后已恢复接管并启动核心")
		return nil
	}
	// 启动流程已做健康检查和失败停机。仅撤回本次接管，保留原恢复点和用户配置。
	if s.processManager.IsRunning() {
		return fmt.Errorf("核心仍在运行，保留网关资源等待核对：%w", err)
	}
	cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	after, rollbackErr := s.rollbackGatewayResources(cleanup)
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
		case "lan_address", "lan_ipv6_prefix", "uplink", "default_route_missing", "return_route":
		default:
			return false
		}
	}
	return true
}
