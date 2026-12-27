package api

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaobei/singbox-manager/internal/gateway"
)

func setBootSwitch(t *testing.T, s *Server, cookie *http.Cookie, mode string, enabled bool, code int) {
	t.Helper()
	w := request(s, "PUT", "/api/service/boot-recovery", map[string]any{"mode": mode, "enabled": enabled}, cookie, "")
	if w.Code != code {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestDesktopBootRecovery(t *testing.T) {
	for _, name := range []string{"mixed", "tun", "disabled", "missing config", "invalid config", "gateway config", "agent blocked", "unknown boot", "same boot", "already running", "corrupt record"} {
		t.Run(name, func(t *testing.T) {
			f := newAgentFixture(t)
			s := f.s
			s.bootID = func() string { return "first" }
			settings := s.store.GetSettings()
			settings.TunEnabled = name == "tun"
			raw, err := s.buildSettings(settings, false)
			if err != nil || strings.Contains(raw, "tun-in") != settings.TunEnabled {
				t.Fatal("fixture config", err)
			}
			if err = os.WriteFile(f.p.path, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			// 草案与已应用的 TUN 设置恰好相反，恢复不能重建候选配置。
			settings.TunEnabled = !settings.TunEnabled
			if err = s.store.UpdateSettings(settings); err != nil {
				t.Fatal(err)
			}
			if s.bootStatus(settings).Enabled {
				t.Fatal("enabled by default")
			}
			setBootSwitch(t, s, f.cookie, "desktop", true, 200)
			if name == "disabled" {
				setBootSwitch(t, s, f.cookie, "desktop", false, 200)
			}
			boot := "second"
			switch name {
			case "missing config":
				err = os.Remove(f.p.path)
			case "gateway config":
				err = os.WriteFile(f.p.path, []byte(`{"inbounds":[{"type":"direct","tag":"lan-dns"}]}`), 0600)
			case "unknown boot":
				boot = ""
			case "same boot":
				boot = "first"
			case "corrupt record":
				err = os.WriteFile(filepath.Join(s.store.GetDataDir(), "boot-recovery.json"), []byte("{"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			s2, p := restartServer(t, f, boot, name == "already running")
			p.failCheck = name == "invalid config"
			if name == "agent blocked" {
				s2.agent.err = errors.New("blocked")
			}
			s2.RecoverStartup(context.Background())
			want := name == "mixed" || name == "tun"
			if (p.starts == 1) != want || p.applies != 0 {
				t.Fatalf("unexpected core operation: starts=%d applies=%d", p.starts, p.applies)
			}
			status := s2.bootStatus(s2.store.GetSettings())
			if want {
				applied, err := os.ReadFile(f.p.path)
				if err != nil || string(applied) != raw || status.Error != "" || s2.store.GetSettings().TunEnabled != settings.TunEnabled {
					t.Fatal("applied file or draft changed", status, err)
				}
			}
			if !want && name != "same boot" && name != "disabled" && name != "already running" && status.Error == "" {
				t.Fatal("missing boot failure reason")
			}
			s3, p3 := restartServer(t, f, boot, false)
			s3.RecoverStartup(context.Background())
			if p3.starts != 0 {
				t.Fatal("retried on a manager restart")
			}
		})
	}
}

func TestBootSwitchAndManualStop(t *testing.T) {
	f := newAgentFixture(t)
	s := f.s
	s.bootID = func() string { return "first" }
	setBootSwitch(t, s, nil, "desktop", true, 401)
	setBootSwitch(t, s, f.cookie, "full", true, 409)
	setBootSwitch(t, s, f.cookie, "dns", true, 400)
	setBootSwitch(t, s, f.cookie, "desktop", true, 200)
	if w := request(s, "POST", "/api/service/stop", nil, f.cookie, ""); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	s.bootID = func() string { return "second" }
	s.RecoverStartup(context.Background())
	if f.p.starts != 0 || !s.bootStatus(s.store.GetSettings()).Paused {
		t.Fatal("manual stop not respected")
	}
	if w := request(s, "POST", "/api/service/start", nil, f.cookie, ""); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	if s.bootStatus(s.store.GetSettings()).Paused {
		t.Fatal("manual start did not resume boot recovery")
	}
	// 启动后同一次开机内进程退出，重启管理器不应再拉起。
	for _, boot := range []string{"second", "third"} {
		s2, p := restartServer(t, f, boot, false)
		s2.RecoverStartup(context.Background())
		if p.IsRunning() != (boot == "third") {
			t.Fatal("unexpected start in boot", boot)
		}
	}
}

func TestFullGatewayBootRecovery(t *testing.T) {
	for _, name := range []string{"reboot", "network delayed", "response lost", "manual stop", "rollback", "missing backup", "missing record", "changed config", "changed topology", "start failed", "same boot", "agent blocked", "preflight failed", "canceled", "canceled lost response"} {
		t.Run(name, func(t *testing.T) {
			s, p, g := prepareGateway(t)
			s.bootID = func() string { return "before" }
			cookie := setup(t, s)
			setBootSwitch(t, s, cookie, "full", true, 409)
			if w := request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			setBootSwitch(t, s, cookie, "full", true, 200)
			if name == "rollback" {
				for _, action := range []string{"rollback", "apply"} {
					if w := request(s, "POST", "/api/gateway/"+action, nil, cookie, ""); w.Code != 200 {
						t.Fatal(w.Body.String())
					}
				}
				if s.bootStatus(s.store.GetSettings()).Enabled {
					t.Fatal("new takeover inherited previous opt-in")
				}
			}
			if name == "manual stop" {
				if w := request(s, "POST", "/api/service/stop", nil, cookie, ""); w.Code != 200 {
					t.Fatal(w.Body.String())
				}
			}
			backupPath := filepath.Join(s.store.GetDataDir(), "gateway-before.json")
			backup, err := os.ReadFile(backupPath)
			if err != nil {
				t.Fatal(err)
			}
			settings := s.store.GetSettings()
			settings.LogLevel = "debug"
			if err = s.store.UpdateSettings(settings); err != nil {
				t.Fatal(err)
			}
			p.running, g.applied, g.rebooted = false, false, true
			s.bootID = func() string { return "after" }
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch name {
			case "network delayed":
				g.waitNetwork = true
			case "response lost":
				g.failAfterApply = true
			case "missing backup":
				err = os.Remove(backupPath)
			case "missing record":
				err = os.Remove(filepath.Join(s.store.GetDataDir(), "gateway-active.json"))
			case "changed config":
				err = os.WriteFile(p.path, []byte(`{"inbounds":[{"type":"mixed"}]}`), 0600)
			case "changed topology":
				g.digest = "other"
			case "same boot":
				s.bootID = func() string { return "before" }
			case "agent blocked":
				s.agent.err = errors.New("blocked")
			case "start failed":
				p.failStart, g.restoreUpdateFirst = true, true
			case "preflight failed":
				g.resumeFailure = &gateway.Finding{Severity: "error", Code: "dhcp_port", Message: "DHCP 端口冲突 token=private-value"}
			case "canceled", "canceled lost response":
				g.cancel = cancel
				g.failAfterApply = name == "canceled lost response"
			}
			if err != nil {
				t.Fatal(err)
			}
			applies, checks := p.applies, p.checks
			if name == "network delayed" {
				if err = s.recoverBoot(ctx, false, 0); err != nil || g.fullResumes != 2 {
					t.Fatal("network retry", err)
				}
			} else {
				s.RecoverStartup(ctx)
			}
			want := name == "reboot" || name == "network delayed" || name == "response lost"
			if p.running != want || g.applied != want || p.applies != applies || g.resumes != 0 || !s.store.GetSettings().Gateway.Enabled {
				t.Fatalf("unexpected result: core=%+v helper=%+v status=%+v", p, g, s.bootStatus(settings))
			}
			if want && p.checks != checks+1 {
				t.Fatalf("expected one boot check before takeover, got %d", p.checks-checks)
			}
			if name == "start failed" && g.rollbackCount != 2 || strings.HasPrefix(name, "canceled") && (g.rollbackCount != 1 || g.rollbackCanceled) {
				t.Fatal("failed to withdraw this takeover")
			}
			if name == "preflight failed" {
				for _, path := range []string{"/api/service/status", "/api/gateway/status"} {
					w := request(s, "GET", path, nil, cookie, "")
					if w.Code != 200 || !strings.Contains(w.Body.String(), "DHCP 端口冲突") || strings.Contains(w.Body.String(), "private-value") || g.fullResumes != 1 {
						t.Fatal("missing or unsafe preflight reason", w.Body.String())
					}
				}
			}
			if name != "missing backup" {
				after, err := os.ReadFile(backupPath)
				if err != nil || !bytes.Equal(backup, after) {
					t.Fatal("lost restore point", err)
				}
			}
			resumes := g.fullResumes
			p.running = false
			s.RecoverStartup(context.Background())
			if p.running || g.fullResumes != resumes {
				t.Fatal("same boot retry")
			}
		})
	}
}
