package api

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/xiaobei/singbox-manager/internal/gateway"
	"github.com/xiaobei/singbox-manager/internal/logger"
)

// RecoverBootGateway restores the last applied full gateway on a new Linux boot.
// The manager calls it only when the operator explicitly enables boot recovery.
func (s *Server) RecoverBootGateway(ctx context.Context) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	s.operationMu.Lock()
	defer s.operationMu.Unlock()

	settings := s.store.GetSettings()
	config := gateway.Normalize(settings.Gateway)
	if s.platform != "linux" || settings.DeploymentRole != "gateway" || !config.Enabled || config.AccessMode != "full" {
		return nil
	}

	status, err := s.gateway.Status(ctx)
	if err != nil {
		return fmt.Errorf("查询网关启动状态: %w", err)
	}
	if !status.Rebooted || !status.RecoveryRequired {
		return nil
	}
	if status.Applied || status.Drift || config.DHCP.Enabled || config.NAT || s.processManager.IsRunning() || s.agentWriteBlocked() {
		return fmt.Errorf("当前网关配置、内核或未完成操作不允许开机恢复")
	}
	plan, err := gateway.Preview(settings.DeploymentRole, config)
	if err != nil {
		return err
	}
	if status.ConfigDigest != plan.ConfigDigest {
		return fmt.Errorf("上次应用的网关拓扑与当前设置不一致")
	}
	if err := s.requireGatewayApplicationRecord(config); err != nil {
		return err
	}

	// Recovery uses the last applied configuration, leaving unapplied drafts in the store.
	configPath := filepath.Join(s.store.GetDataDir(), "generated", "config.json")
	if filepath.Clean(s.resolvePath(settings.ConfigPath)) != configPath {
		return fmt.Errorf("开机恢复只使用管理器的默认生成配置路径")
	}
	candidate, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("读取上次应用的网关配置: %w", err)
	}
	if len(candidate) == 0 {
		return fmt.Errorf("上次应用的网关配置为空")
	}

	// Keep the original pre-gateway backing configuration for a later explicit restore.
	backupData, err := os.ReadFile(filepath.Join(s.store.GetDataDir(), "gateway-before.json"))
	var backup gatewayBackup
	if err != nil || json.Unmarshal(backupData, &backup) != nil || backup.Settings == nil {
		return fmt.Errorf("缺少原网关恢复点")
	}

	logger.Printf("检测到新的系统启动，正在检查并归档上次的网关状态")
	archived, err := s.gateway.Rollback(ctx)
	if err != nil {
		return fmt.Errorf("归档上次启动的网关状态: %w", err)
	}
	if archived.Applied || archived.Drift || archived.RecoveryRequired || archived.Rebooted ||
		!slices.ContainsFunc(archived.Findings, func(f gateway.Finding) bool { return f.Code == "previous_boot_archived" }) {
		return fmt.Errorf("未确认上次启动的网关状态已归档")
	}

	// A failed preflight leaves the saved topology available for manual application.
	settings.Gateway.Enabled = false
	if err := s.store.UpdateSettings(settings); err != nil {
		return fmt.Errorf("保存网关待应用状态: %w", err)
	}
	if err := s.checkBootGateway(ctx, settings.DeploymentRole, config); err != nil {
		return err
	}
	backup.Settings = s.store.GetSettings()
	if _, err := s.applyGateway(ctx, settings, candidate, &backup); err != nil {
		return fmt.Errorf("重新应用已配置的网关: %w", err)
	}
	logger.Printf("已重新应用上次的完整网关配置")
	return nil
}

func (s *Server) checkBootGateway(ctx context.Context, role string, config gateway.Config) error {
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		check, err := s.gateway.Check(ctx, role, config)
		if err != nil {
			return fmt.Errorf("本次启动的网关预检失败: %w", err)
		}
		if !check.Ready {
			for _, finding := range check.Findings {
				if finding.Severity == "error" {
					return fmt.Errorf("本次启动的网关预检失败（%s）: %s", finding.Code, finding.Message)
				}
			}
			return fmt.Errorf("本次启动的网关预检未通过")
		}
		if !config.AutoIPv6() || len(check.Plan.IPv6Prefixes) > 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("未检测到自动 IPv6 网关所需的局域网前缀: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}
