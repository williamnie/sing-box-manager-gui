package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/xiaobei/singbox-manager/internal/logger"
	"github.com/xiaobei/singbox-manager/internal/storage"
)

type configPatchPublication struct {
	Before       string `json:"before"`
	After        string `json:"after"`
	Candidate    string `json:"candidate"`
	Config       []byte `json:"config"`
	ConfigExists bool   `json:"config_exists"`
	Running      bool   `json:"running"`
	BootID       string `json:"boot_id"`
}

func (s *Server) configPatchPublicationPath() string {
	return filepath.Join(s.store.GetDataDir(), "config-patch-pending.json")
}

func (s *Server) configPatchPublicationPending() bool {
	_, err := os.Stat(s.configPatchPublicationPath())
	return !os.IsNotExist(err)
}

// applyConfigPatch 在持有写入锁和内核操作锁时调用。Published 落盘是提交点。
func (s *Server) applyConfigPatch(raw []byte, old, next storage.ConfigPatch) (status int, result error) {
	if old == next {
		return http.StatusBadRequest, s.processManager.ApplyConfig(raw)
	}
	previous, existed, err := s.readAppliedConfig()
	if err != nil {
		return http.StatusInternalServerError, fmt.Errorf("读取发布前配置失败: %w", err)
	}
	point := configPatchPublication{
		Before: patchRevision(old), After: patchRevision(next), Candidate: configHash(raw),
		Config: previous, ConfigExists: existed, Running: s.processManager.IsRunning(), BootID: s.bootID(),
	}
	record, err := json.Marshal(point)
	if err == nil {
		err = privateWrite(s.configPatchPublicationPath(), record)
	}
	if err != nil {
		return http.StatusInternalServerError, fmt.Errorf("保存补丁发布恢复点失败: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			if err := s.recoverConfigPatchPublicationTracked(); err != nil {
				logger.Printf("补丁发布自动恢复失败: %s", logger.Redact(err.Error()))
				status = http.StatusInternalServerError
				result = errors.Join(result, fmt.Errorf("恢复补丁发布失败: %w", err))
			}
		}
	}()
	if err := syncDir(s.store.GetDataDir()); err != nil {
		return http.StatusInternalServerError, fmt.Errorf("同步补丁发布恢复点失败: %w", err)
	}
	if err := s.processManager.ApplyConfig(raw); err != nil {
		return http.StatusBadRequest, err
	}
	if err := s.store.UpdateConfigPatch(next); err != nil {
		return http.StatusInternalServerError, fmt.Errorf("保存已发布 JSON Patch 失败: %w", err)
	}
	committed = true
	if err := s.finishConfigPatchPublication(); err != nil {
		return http.StatusInternalServerError, fmt.Errorf("补丁已应用，结算发布记录失败: %w", err)
	}
	return http.StatusOK, nil
}

// RecoverConfigPatchPublication 在启动调度和 HTTP 服务前结算上次补丁发布。
func (s *Server) RecoverConfigPatchPublication() error {
	s.operationMu.Lock()
	defer s.operationMu.Unlock()
	return s.recoverConfigPatchPublicationTracked()
}

// PrepareStartup 在开放 API 和启动调度前结算未完成的补丁发布。
// 恢复失败时不阻塞管理器启动：保留恢复点、暂停配置写入并跳过开机与 Agent 自动恢复，
// 由界面提示待恢复状态和人工处理方法。
func (s *Server) PrepareStartup(ctx context.Context) {
	if err := s.RecoverConfigPatchPublication(); err != nil {
		logger.Printf("补丁发布恢复失败，配置写入已暂停并跳过开机自动恢复: %s", logger.Redact(err.Error()))
		return
	}
	s.RecoverStartup(ctx)
}

func (s *Server) recoverConfigPatchPublicationTracked() error {
	err := s.recoverConfigPatchPublication()
	if s.configPatchPublicationPending() {
		s.setConfigPatchRecoveryFailure(err)
	} else {
		s.setConfigPatchRecoveryFailure(nil)
	}
	return err
}

func (s *Server) setConfigPatchRecoveryFailure(err error) {
	s.configPatchMu.Lock()
	defer s.configPatchMu.Unlock()
	if err == nil {
		s.configPatchError = ""
		return
	}
	s.configPatchError = logger.Redact(err.Error())
}

func (s *Server) configPatchRecoveryFailure() string {
	s.configPatchMu.Lock()
	defer s.configPatchMu.Unlock()
	if !s.configPatchPublicationPending() {
		s.configPatchError = ""
		return ""
	}
	return s.configPatchError
}

// configPatchWriteExempt 返回补丁发布待恢复期间仍需可用的非配置写入入口：
// 认证、只读校验、网关/服务恢复以及 Agent 管理员处理与令牌管理。
func configPatchWriteExempt(path string) bool {
	if strings.HasPrefix(path, "/api/auth/") {
		return true
	}
	switch path {
	case "/api/config/check", "/api/gateway/preview", "/api/gateway/check",
		"/api/proxy-plan/preview", "/api/config/import/preview", "/api/migration/preview",
		"/api/nodes/parse", "/api/update/check",
		"/api/gateway/rollback", "/api/gateway/restart-manager",
		"/api/service/start", "/api/service/stop", "/api/service/restart":
		return true
	}
	if strings.HasPrefix(path, "/api/agent/") {
		return !strings.HasSuffix(path, "/apply")
	}
	return false
}

func (s *Server) configPatchWriteGate(c *gin.Context) bool {
	if !s.configPatchPublicationPending() {
		return true
	}
	// 恢复只在启动、发布失败补偿和内核安装时尝试；门禁直接拒绝，避免每个写请求都阻塞重试。
	message := "补丁发布尚未恢复"
	if failure := s.configPatchRecoveryFailure(); failure != "" {
		message += ": " + failure
	}
	c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": message})
	return false
}

func (s *Server) recoverConfigPatchPublication() error {
	record, err := os.ReadFile(s.configPatchPublicationPath())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var point configPatchPublication
	if err := json.Unmarshal(record, &point); err != nil || point.Before == "" || point.After == "" || point.Before == point.After || point.Candidate == "" {
		return fmt.Errorf("补丁发布恢复点格式无效")
	}
	current, exists, err := s.readAppliedConfig()
	if err != nil {
		return err
	}
	isCandidate := exists && configHash(current) == point.Candidate
	switch patchRevision(s.store.GetConfigPatch()) {
	case point.After:
		if !isCandidate {
			return fmt.Errorf("已提交的补丁与运行配置不一致")
		}
	case point.Before:
		isPrevious := exists == point.ConfigExists && bytes.Equal(current, point.Config)
		if !isPrevious && !isCandidate {
			return fmt.Errorf("运行配置已在补丁发布之外变更")
		}
		if err := s.restoreConfigPatchPublication(point, isPrevious); err != nil {
			return err
		}
	default:
		return fmt.Errorf("补丁草案或已发布版本已在发布之外变更")
	}
	return s.finishConfigPatchPublication()
}

func (s *Server) finishConfigPatchPublication() error {
	// 先同步 data.json 的提交状态，再删除恢复点。
	if err := syncDir(s.store.GetDataDir()); err != nil {
		return err
	}
	if err := os.Remove(s.configPatchPublicationPath()); err != nil {
		return err
	}
	return syncDir(s.store.GetDataDir())
}

func (s *Server) restoreConfigPatchPublication(point configPatchPublication, isPrevious bool) error {
	settings := s.store.GetSettings()
	boot := s.bootID()
	sameBoot := boot != "" && boot == point.BootID
	running := s.processManager.IsRunning()
	path := s.resolvePath(settings.ConfigPath)
	if !isPrevious {
		if running && !sameBoot {
			return fmt.Errorf("主机启动状态已变化，无法自动替换运行配置")
		}
		if point.ConfigExists {
			if running {
				if err := s.requireGatewayState(settings); err != nil {
					return err
				}
			}
			if err := s.processManager.RestoreConfig(point.Config); err != nil {
				return err
			}
		} else {
			if err := s.processManager.Stop(); err != nil {
				return err
			}
			if err := os.Remove(path); err != nil {
				return err
			}
			if err := syncDir(filepath.Dir(path)); err != nil {
				return err
			}
		}
	}

	if sameBoot && point.Running && !s.processManager.IsRunning() {
		if err := s.requireGatewayState(settings); err != nil {
			return err
		}
		return s.processManager.Start()
	}
	return nil
}
