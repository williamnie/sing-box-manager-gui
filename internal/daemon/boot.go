package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/xiaobei/singbox-manager/internal/logger"
)

// PrepareBoot 先校验已应用的配置快照，接管后只允许用同一内核和配置启动。
// 开机恢复在开放 API 和调度器前执行。网络就绪重试期间不持有进程锁。
func (pm *ProcessManager) PrepareBoot(ctx context.Context, raw []byte) (func() error, error) {
	pm.opMu.Lock()
	defer pm.opMu.Unlock()
	binary, config := pm.singboxPath, pm.configPath
	before, err := os.Stat(binary)
	if err != nil {
		return nil, fmt.Errorf("无法读取 sing-box 内核: %w", err)
	}
	hash := sha256.Sum256(raw)
	err = pm.withCandidate(raw, func(path string) error {
		return pm.checkBootPath(ctx, binary, path, 60*time.Second)
	})
	if err != nil {
		return nil, err
	}
	return func() error {
		pm.opMu.Lock()
		defer pm.opMu.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		after, err := os.Stat(binary)
		if err != nil || pm.singboxPath != binary || pm.configPath != config ||
			!os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
			return errors.New("开机检查后内核或配置路径已变化，请重新检查")
		}
		return pm.startHealthy(hex.EncodeToString(hash[:]))
	}, nil
}

// 只有管理器自己的检查时限到期才重试一次。退出、外部杀进程和配置错误均直接返回。
func (pm *ProcessManager) checkBootPath(ctx context.Context, binary, config string, timeout time.Duration) error {
	for attempt := 1; attempt <= 2; attempt++ {
		err := pm.runCheck(ctx, binary, config, timeout)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if attempt == 1 {
			logger.Printf("开机配置检查超时（%v 秒），正在重试一次", timeout.Seconds())
		}
	}
	return fmt.Errorf("开机配置检查连续两次超时（每次 %v 秒），请检查主机负载后手动恢复", timeout.Seconds())
}
