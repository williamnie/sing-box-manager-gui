package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/xiaobei/singbox-manager/internal/builder"
	"github.com/xiaobei/singbox-manager/internal/gateway"
	"github.com/xiaobei/singbox-manager/internal/logger"
	"github.com/xiaobei/singbox-manager/internal/storage"
)

// 开机偏好独立于部署草案、配置导入和网关摘要。读者只会看到原子替换前后的完整记录。
// 写入在开放 API 前或持有 operationMu 时进行。
type bootStatus struct {
	Mode    string `json:"mode"`
	Enabled bool   `json:"enabled"`
	Paused  bool   `json:"paused"`
	Error   string `json:"error,omitempty"`
}

type bootRecord struct {
	bootStatus
	BootID   string `json:"boot_id,omitempty"`
	Topology string `json:"topology,omitempty"`
}

func bootMode(settings *storage.Settings) string {
	if settings.DeploymentRole == "desktop" {
		return "desktop"
	}
	return gateway.Normalize(settings.Gateway).AccessMode
}

func (s *Server) readBootRecord(settings *storage.Settings) bootRecord {
	mode := bootMode(settings)
	empty := bootRecord{bootStatus: bootStatus{Mode: mode}}
	if mode == "dns" {
		// DNS 旁路继续以原有的显式启用记录为准，无需新开关。
		empty.Enabled = settings.Gateway.Enabled
		return empty
	}
	raw, err := os.ReadFile(filepath.Join(s.store.GetDataDir(), "boot-recovery.json"))
	if os.IsNotExist(err) {
		return empty
	}
	var record bootRecord
	if err != nil || json.Unmarshal(raw, &record) != nil || (record.Enabled && record.BootID == "") {
		empty.Error = "无法读取开机恢复记录，请重新设置开关"
		return empty
	}
	if record.Mode != mode || (mode == "full" && !settings.Gateway.Enabled) {
		return empty
	}
	return record
}

func (s *Server) saveBootRecord(record bootRecord) error {
	data, err := json.Marshal(record)
	if err != nil || privateWrite(filepath.Join(s.store.GetDataDir(), "boot-recovery.json"), data) != nil {
		return errors.New("无法保存开机恢复记录，请检查数据目录权限和空间")
	}
	return nil
}

func (s *Server) bootStatus(settings *storage.Settings) bootStatus {
	status := s.readBootRecord(settings).bootStatus
	if warning := s.bootWarning.Load(); warning != nil && status.Enabled && status.Mode == warning.Mode && !status.Paused {
		status.Error = warning.Error
	}
	return status
}

func (s *Server) updateBootRecovery(c *gin.Context) {
	s.operationMu.Lock()
	defer s.operationMu.Unlock()
	var req struct {
		Mode    string `json:"mode"`
		Enabled *bool  `json:"enabled"`
	}
	if c.ShouldBindJSON(&req) != nil || req.Enabled == nil || (req.Mode != "desktop" && req.Mode != "full") {
		c.JSON(400, gin.H{"error": "请指定单机或完整网关的开机恢复开关"})
		return
	}
	settings := s.store.GetSettings()
	if req.Mode != bootMode(settings) {
		c.JSON(409, gin.H{"error": "部署模式已变化，请刷新页面"})
		return
	}
	record := bootRecord{bootStatus: bootStatus{Mode: req.Mode, Enabled: *req.Enabled}}
	if record.Enabled {
		record.BootID = s.bootID()
		if record.BootID == "" {
			c.JSON(409, gin.H{"error": "无法确认系统启动身份，已跳过开机恢复"})
			return
		}
		if req.Mode == "full" {
			if !s.processManager.IsRunning() {
				c.JSON(409, gin.H{"error": "请先启用完整网关并启动核心"})
				return
			}
			if err := s.requireGatewayState(settings); err != nil {
				c.JSON(409, gin.H{"error": err.Error()})
				return
			}
			plan, _ := gateway.Preview("gateway", settings.Gateway) // requireGatewayState 已验证
			record.Topology = plan.ConfigDigest
		}
	}
	if err := s.saveBootRecord(record); err != nil {
		c.JSON(500, gin.H{"error": err.Error()})
		return
	}
	s.bootWarning.Store(nil)
	c.JSON(200, gin.H{"data": record.bootStatus})
}

// 只响应用户显式的停止/启动，不将进程退出、升级或内部回滚视作用户停用。
func (s *Server) setBootPaused(paused bool) error {
	record := s.readBootRecord(s.store.GetSettings())
	if !record.Enabled || record.Mode == "dns" || (record.Paused == paused && record.Error == "") {
		return nil
	}
	record.Paused, record.Error = paused, ""
	if !paused {
		// 用户可能在暂停期间重启过主机，恢复偏好应从当前启动算起。
		record.BootID = s.bootID()
		if record.BootID == "" {
			return errors.New("无法确认系统启动身份，已跳过开机恢复")
		}
	}
	return s.saveBootRecord(record)
}

func (s *Server) serviceStarted(c *gin.Context, message string) {
	s.bootWarning.Store(nil)
	if err := s.setBootPaused(false); err != nil {
		c.JSON(200, gin.H{"message": message, "warning": err.Error()})
		return
	}
	c.JSON(200, gin.H{"message": message})
}

// RecoverStartup 在调度和监听之前执行。跨启动回滚未确认变更时保持核心停止。
func (s *Server) RecoverStartup(ctx context.Context) {
	blocked := s.agentWriteBlocked()
	s.RecoverAgentOperations()
	s.bootWarning.Store(nil)
	if err := s.recoverBoot(ctx, blocked || s.agentWriteBlocked(), 2*time.Second); err != nil {
		warning := &bootStatus{Mode: bootMode(s.store.GetSettings()), Error: logger.Redact(err.Error())}
		s.bootWarning.Store(warning)
		logger.Printf("开机自动恢复失败：%s", warning.Error)
	}
}

func (s *Server) recoverBoot(ctx context.Context, blocked bool, delay time.Duration) error {
	settings := s.store.GetSettings()
	record := s.readBootRecord(settings)
	if !record.Enabled || record.Paused {
		return nil
	}
	if record.Mode == "dns" {
		if s.processManager.IsRunning() {
			return nil
		}
		if blocked {
			return errors.New("启动时存在未确认的 Agent 变更，已跳过开机恢复")
		}
		return s.resumeGateway(ctx, settings, "", delay)
	}
	current := s.bootID()
	if current == "" {
		return errors.New("无法确认系统启动身份，已跳过开机恢复")
	}
	if record.BootID == current {
		return nil
	}
	if record.Mode == "desktop" && s.processManager.IsRunning() {
		// 外部已启动本实例，记下本次开机，避免它退出后因管理器重启再次拉起。
		record.BootID, record.Error = current, ""
		return s.saveBootRecord(record)
	}
	// 先记录已处理的启动，防止失败后管理器重启重复接管或绕过 Agent 回滚。
	record.BootID, record.Error = current, "开机恢复中断，请手动检查"
	if err := s.saveBootRecord(record); err != nil {
		return err
	}
	var err error
	switch {
	case blocked:
		err = errors.New("启动时存在未确认的 Agent 变更，已跳过开机恢复")
	case record.Mode == "full" && record.Topology != "":
		err = s.resumeGateway(ctx, settings, record.Topology, delay)
	case record.Mode == "desktop" && !settings.Gateway.Enabled:
		var start func() error
		if start, err = s.prepareBootCore(ctx, settings); err == nil {
			err = start()
		}
	default:
		err = errors.New("开机恢复模式与已应用的配置不匹配")
	}
	record.Error = ""
	if err != nil {
		record.Error = logger.Redact(err.Error())
	}
	return errors.Join(err, s.saveBootRecord(record))
}

func (s *Server) prepareBootCore(ctx context.Context, settings *storage.Settings) (func() error, error) {
	raw, exists, err := s.readAppliedConfig()
	if err != nil || !exists {
		return nil, errors.New("无法读取已应用的核心配置")
	}
	if bootMode(settings) != "dns" && !matchesBootMode(raw, settings) {
		return nil, errors.New("开机恢复模式与已应用的配置不匹配")
	}
	start, err := s.processManager.PrepareBoot(ctx, raw)
	if err != nil {
		return nil, err
	}
	// 完整网关的旧接管记录、恢复点及启动身份已由 resumeGateway 核实。
	// 提前启动的受管 TUN 会占用策略路由，先释放它，再让 helper 完整预检。
	if bootMode(settings) == "full" && s.processManager.IsRunning() {
		if err := s.processManager.StopForGatewayBoot(ctx, raw); err != nil {
			return nil, err
		}
		logger.Printf("已停止提前运行的受管核心，正在重新检查完整网关")
	}
	return start, nil
}

// 只核对接管相关字段。不能用当前草案重建配置，否则会把未应用的更改带入启动。
func matchesBootMode(raw []byte, settings *storage.Settings) bool {
	var applied struct {
		Inbounds []builder.Inbound `json:"inbounds"`
		Route    struct {
			DefaultInterface string `json:"default_interface"`
		} `json:"route"`
	}
	if json.Unmarshal(raw, &applied) != nil || len(applied.Inbounds) == 0 {
		return false
	}
	g := gateway.Normalize(settings.Gateway)
	var tun, dns bool
	for _, in := range applied.Inbounds {
		if in.Type == "tproxy" {
			return false
		}
		if settings.DeploymentRole == "desktop" {
			if in.Tag == "lan-dns" || in.InterfaceName == gateway.TUNInterface || in.AutoRedirect {
				return false
			}
			continue
		}
		if in.Type == "tun" {
			tun = in.InterfaceName == gateway.TUNInterface && in.AutoRedirect && in.AutoRoute && in.StrictRoute &&
				slices.Equal(in.IncludeInterface, []string{g.LANInterface}) && slices.Equal(in.RouteExcludeAddress, g.ExcludeCIDRs)
		}
		if in.Tag == "lan-dns" {
			dns = in.Type == "direct" && in.Listen == g.LANAddress && in.ListenPort == g.DNSPort
		}
	}
	return settings.DeploymentRole == "desktop" || (tun && dns && applied.Route.DefaultInterface == g.UplinkInterface)
}
