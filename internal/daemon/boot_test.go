package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBootCheckRetriesOnlyOwnTimeout(t *testing.T) {
	for _, tc := range []struct {
		name, script, message string
		attempts              int
	}{
		{"cold", "if [ ! -f warm ]; then : > warm; exec sleep 5; fi", "", 2},
		{"timeout", "exec sleep 5", "连续两次超时", 2},
		{"invalid", "echo invalid-config >&2; exit 1", "invalid-config", 1},
		{"killed", "kill -KILL $$", "外部终止（SIGKILL）", 1},
		{"canceled", "exec sleep 5", "context canceled", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pm := newHelperManager(t)
			// 用 /bin/sh check -c ... 执行夹具，避免临时可执行文件的首次加载耗时占用测试时限。
			script := filepath.Join(pm.dataDir, "check")
			if err := os.WriteFile(script, []byte("echo check >> attempts\n"+tc.script+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.name == "canceled" {
				cancel()
			}
			err := pm.checkBootPath(ctx, "/bin/sh", pm.configPath, time.Second)
			got, _ := os.ReadFile(filepath.Join(pm.dataDir, "attempts"))
			if string(got) != strings.Repeat("check\n", tc.attempts) {
				t.Fatalf("attempts %q: %v", got, err)
			}
			if (err == nil) != (tc.message == "") || err != nil && !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("wanted %q, got %v", tc.message, err)
			}
		})
	}
}

func TestPreparedBootRequiresSameCoreAndConfig(t *testing.T) {
	for _, name := range []string{"launch", "config changed", "binary replaced", "canceled", "unhealthy"} {
		t.Run(name, func(t *testing.T) {
			pm := newHelperManager(t)
			if name == "binary replaced" {
				pm.singboxPath = filepath.Join(pm.dataDir, "check-core")
				if err := os.WriteFile(pm.singboxPath, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			if name == "unhealthy" {
				if err := os.WriteFile(pm.configPath, []byte(`{"crash":true}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			raw, err := os.ReadFile(pm.configPath)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			start, err := pm.PrepareBoot(ctx, raw)
			if err != nil {
				t.Fatal(err)
			}
			switch name {
			case "config changed":
				err = os.WriteFile(pm.configPath, []byte(`{"other":true}`), 0600)
			case "binary replaced":
				replacement := pm.singboxPath + ".new"
				if err = os.WriteFile(replacement, []byte("#!/bin/sh\nexit 0\n"), 0700); err == nil {
					err = os.Rename(replacement, pm.singboxPath)
				}
			case "canceled":
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			err = start()
			if (err == nil) != (name == "launch") || pm.IsRunning() != (name == "launch") {
				t.Fatalf("unexpected start: %v", err)
			}
			if name == "canceled" && !errors.Is(err, context.Canceled) ||
				name == "config changed" && !strings.Contains(err.Error(), "核心配置已变化") ||
				name == "binary replaced" && !strings.Contains(err.Error(), "内核或配置路径已变化") {
				t.Fatalf("wrong failure: %v", err)
			}
		})
	}
}

func TestStopForGatewayBootRequiresVerifiedRunningConfig(t *testing.T) {
	for _, name := range []string{"same process", "config changed", "different snapshot", "unknown hash", "canceled"} {
		t.Run(name, func(t *testing.T) {
			pm := newHelperManager(t)
			raw, err := os.ReadFile(pm.configPath)
			if err != nil {
				t.Fatal(err)
			}
			if err = pm.Start(); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch name {
			case "config changed":
				if err = os.WriteFile(pm.configPath, []byte(`{"other":true}`), 0600); err != nil {
					t.Fatal(err)
				}
			case "different snapshot":
				raw = []byte(`{"unknown":true}`)
			case "unknown hash":
				pm.mu.Lock()
				pm.identity.ConfigHash = ""
				pm.mu.Unlock()
			case "canceled":
				cancel()
			}
			err = pm.StopForGatewayBoot(ctx, raw)
			if (err == nil) != (name == "same process") || pm.IsRunning() == (name == "same process") {
				t.Fatalf("unexpected stop: %v", err)
			}
		})
	}
}
