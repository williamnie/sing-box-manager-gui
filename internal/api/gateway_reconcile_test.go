package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiaobei/singbox-manager/internal/gateway"
)

func TestFullGatewayBootWithRunningCore(t *testing.T) {
	for _, name := range []string{"resume", "healthy", "wrong topology", "unknown owner", "missing state", "agent blocked", "foreign rules", "manual stop"} {
		t.Run(name, func(t *testing.T) {
			s, p, g := prepareGateway(t)
			s.bootID = func() string { return "first" }
			cookie := setup(t, s)
			if w := request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			setBootSwitch(t, s, cookie, "full", true, 200)
			original, err := os.ReadFile(p.path)
			if err != nil {
				t.Fatal(err)
			}
			g.rebooted, g.applied = true, false
			switch name {
			case "healthy":
				g.rebooted, g.applied = false, true
			case "wrong topology":
				g.digest = "unrelated"
			case "unknown owner":
				p.bootStopErr = errors.New("foreign process")
			case "missing state":
				g.rebooted, g.digest = false, ""
			case "agent blocked":
				s.agent.err = errors.New("blocked")
			case "foreign rules":
				g.resumeFailure = &gateway.Finding{Severity: "error", Code: "other_tun", Message: "other instance"}
			case "manual stop":
				if w := request(s, "POST", "/api/service/stop", nil, cookie, ""); w.Code != 200 {
					t.Fatal(w.Body.String())
				}
				p.running = true
			}
			s.bootID = func() string { return "second" }
			s.RecoverStartup(context.Background())
			status := s.bootStatus(s.store.GetSettings())
			shouldStop := name == "resume" || name == "foreign rules"
			healthy := name == "resume" || name == "healthy"
			if p.running != (name != "foreign rules") || g.applied != healthy || g.fullResumes != p.bootStops || (p.bootStops == 1) != shouldStop {
				t.Fatalf("core=%+v gateway=%+v boot=%+v", p, g, status)
			}
			if (status.Error == "") != (healthy || name == "manual stop") || status.Paused != (name == "manual stop") {
				t.Fatal(status)
			}
			if after, err := os.ReadFile(p.path); err != nil || !bytes.Equal(original, after) {
				t.Fatal("boot recovery changed applied config", err)
			}
			stops, resumes := p.bootStops, g.fullResumes
			s.RecoverStartup(context.Background())
			if p.bootStops != stops || g.fullResumes != resumes {
				t.Fatal("same boot repeated recovery")
			}
		})
	}
}

func TestGatewayRollbackNeverRestartsTakeover(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		restart      bool
	}{
		{"mixed", `{"inbounds":[{"type":"mixed","listen_port":2080}]}`, true},
		{"tun", `{"inbounds":[{"type":"mixed"},{"type":"tun","auto_route":true}]}`, false},
		{"full", `{"inbounds":[{"type":"tun","interface_name":"sbm-tun","auto_redirect":true}]}`, false},
		{"tproxy", `{"inbounds":[{"type":"tproxy"}]}`, false},
		{"gateway dns", `{"inbounds":[{"type":"direct","tag":"lan-dns"}]}`, false},
		{"unknown", `{"inbounds":[{"type":"unknown"}]}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, g := prepareGateway(t)
			cookie := setup(t, s)
			if w := request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			backup, err := s.readGatewayBackup()
			if err != nil {
				t.Fatal(err)
			}
			backup.Running, backup.Config = true, []byte(tc.config)
			raw, err := json.Marshal(backup)
			if err != nil {
				t.Fatal(err)
			}
			if err = privateWrite(filepath.Join(s.store.GetDataDir(), "gateway-before.json"), raw); err != nil {
				t.Fatal(err)
			}
			w := request(s, "POST", "/api/gateway/rollback", nil, cookie, "")
			if w.Code != 200 || p.running != tc.restart || g.applied || s.store.GetSettings().Gateway.Enabled ||
				strings.Contains(w.Body.String(), "核心保持停止") == tc.restart {
				t.Fatal(w.Code, w.Body.String(), p.running)
			}
			if disk, err := os.ReadFile(p.path); err != nil || string(disk) != tc.config {
				t.Fatal("lost original config", err)
			}
		})
	}
}

type gatewayRejectApply struct{ *fakeGateway }

func (g gatewayRejectApply) Apply(context.Context, string, gateway.Config) (gateway.Status, error) {
	return gateway.Status{Findings: []gateway.Finding{{Severity: "error", Code: "other_tun", Message: "检测到既有 sing-box 自动重定向表，拒绝争抢实例资源"}}}, errors.New("网关启用前检查未通过")
}

func TestGatewayRejectAfterPreflightPreservesRecoveryPoint(t *testing.T) {
	for _, exists := range []bool{false, true} {
		s, p, g := prepareGateway(t)
		cookie := setup(t, s)
		s.gateway = gatewayRejectApply{g}
		path := filepath.Join(s.store.GetDataDir(), "gateway-before.json")
		original := []byte(`{"running":false,"settings":{}}`)
		if exists {
			if err := privateWrite(path, original); err != nil {
				t.Fatal(err)
			}
		}
		if w := request(s, "POST", "/api/gateway/check", nil, cookie, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"ready":true`) {
			t.Fatal(w.Body.String())
		}
		p.running = true
		w := request(s, "POST", "/api/gateway/apply", nil, cookie, "")
		if w.Code != 400 || !strings.Contains(w.Body.String(), "自动重定向表") || g.rollbackCount != 0 || p.applies != 0 || !p.running {
			t.Fatal(w.Code, w.Body.String())
		}
		got, err := os.ReadFile(path)
		if exists && (err != nil || !bytes.Equal(got, original)) || !exists && !os.IsNotExist(err) {
			t.Fatal("failed attempt became the rollback target", err)
		}
	}
}

func TestExplicitGatewayApplyStartsStoppedCore(t *testing.T) {
	for _, name := range []string{"gateway/apply", "service/start", "service/restart", "config/apply", "start failed", "drift"} {
		t.Run(name, func(t *testing.T) {
			s, p, g := prepareGateway(t)
			cookie := setup(t, s)
			if w := request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			setBootSwitch(t, s, cookie, "full", true, 200)
			if w := request(s, "POST", "/api/service/stop", nil, cookie, ""); w.Code != 200 {
				t.Fatal(w.Body.String())
			}
			path, code, start := name, 200, true
			switch name {
			case "config/apply":
				start = false
			case "start failed":
				path, code, start, p.failStart = "gateway/apply", 500, false, true
			case "drift":
				path, code, start, g.digest = "gateway/apply", 400, false, "changed"
			}
			w := request(s, "POST", "/api/"+path, nil, cookie, "")
			if w.Code != code || p.running != start || g.applyCount != 1 || !g.applied || s.bootStatus(s.store.GetSettings()).Paused == start {
				t.Fatalf("HTTP %d %s, core=%+v, helper=%+v", w.Code, w.Body.String(), p, g)
			}
		})
	}
}

func TestGatewayStateMismatchBlocksPreflight(t *testing.T) {
	s, p, g := prepareGateway(t)
	s.version = "fixture-version"
	cookie := setup(t, s)
	if w := request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	for _, digest := range []string{"wrong", ""} {
		g.applied, g.digest = digest != "", digest
		w := request(s, "GET", "/api/gateway/status", nil, cookie, "")
		var result struct {
			Data struct {
				Version    string `json:"sbm_version"`
				Running    bool   `json:"core_running"`
				Enabled    bool   `json:"enabled"`
				Configured bool   `json:"configured_enabled"`
			}
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Data.Version != s.version || !result.Data.Running || result.Data.Enabled || !result.Data.Configured || !strings.Contains(w.Body.String(), "网关接管未生效") {
			t.Fatal(w.Body.String())
		}
		w = request(s, "POST", "/api/gateway/check", nil, cookie, "")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"ready":false`) || !strings.Contains(w.Body.String(), "gateway_state") || !p.running {
			t.Fatal(w.Body.String())
		}
	}
}
