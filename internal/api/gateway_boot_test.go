package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/xiaobei/singbox-manager/internal/gateway"
)

type bootRecoveryHelper struct {
	*fakeGateway
	stale        *gateway.Status
	blockArchive bool
	blockCheck   bool
	steps        []string
}

func (h *bootRecoveryHelper) Status(ctx context.Context) (gateway.Status, error) {
	if h.stale != nil {
		return *h.stale, nil
	}
	return h.fakeGateway.Status(ctx)
}

func (h *bootRecoveryHelper) Rollback(ctx context.Context) (gateway.Status, error) {
	if h.stale == nil {
		h.steps = append(h.steps, "rollback")
		return h.fakeGateway.Rollback(ctx)
	}
	h.steps = append(h.steps, "archive")
	if h.blockArchive {
		return *h.stale, errors.New("existing TUN still owns routes")
	}
	if _, err := h.fakeGateway.Rollback(ctx); err != nil {
		return gateway.Status{}, err
	}
	h.stale = nil
	return gateway.Status{Findings: []gateway.Finding{{Code: "previous_boot_archived"}}}, nil
}

func (h *bootRecoveryHelper) Check(_ context.Context, role string, cfg gateway.Config) (gateway.CheckResult, error) {
	h.steps = append(h.steps, "check")
	plan, err := gateway.Preview(role, cfg)
	if cfg.AutoIPv6() {
		plan.IPv6Prefixes = []string{"2001:db8:1::/64"}
	}
	if h.blockCheck {
		return gateway.CheckResult{Ready: false, Findings: []gateway.Finding{{Severity: "error", Code: "ownership"}}}, nil
	}
	return gateway.CheckResult{Ready: true, Plan: plan}, err
}

func (h *bootRecoveryHelper) Apply(ctx context.Context, role string, cfg gateway.Config) (gateway.Status, error) {
	h.steps = append(h.steps, "apply")
	return h.fakeGateway.Apply(ctx, role, cfg)
}

func prepareBootRecovery(t *testing.T) (*Server, *fakeProcess, *bootRecoveryHelper) {
	t.Helper()
	s, p, g := prepareGateway(t)
	cfg := s.store.GetSettings()
	cfg.Gateway.IPv6Mode, cfg.Gateway.IPv6LANSource = "proxy", "auto"
	cfg.AutoApply = false
	if err := s.store.UpdateSettings(cfg); err != nil {
		t.Fatal(err)
	}
	cookie := setup(t, s)
	if w := request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	cfg = s.store.GetSettings()
	cfg.AutoApply = true
	cfg.LogLevel = "debug"
	if err := s.store.UpdateSettings(cfg); err != nil {
		t.Fatal(err)
	}
	h := &bootRecoveryHelper{
		fakeGateway: g,
		stale: &gateway.Status{
			Rebooted: true, RecoveryRequired: true, ConfigDigest: g.digest,
			Findings: []gateway.Finding{{Severity: "error", Code: "rebooted"}},
		},
	}
	s.gateway = h
	return s, p, h
}

func TestRecoverBootGatewayRechecksAndPreservesLatestSettings(t *testing.T) {
	s, p, h := prepareBootRecovery(t)
	before := s.store.GetSettings()
	appliedConfig, err := os.ReadFile(p.path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecoverBootGateway(context.Background()); err != nil {
		t.Fatal(err)
	}
	wantSteps := []string{"archive", "check", "apply"}
	if !reflect.DeepEqual(h.steps, wantSteps) || !p.running || !h.applied {
		t.Fatalf("cold boot sequence = %v, core running = %t, helper applied = %t", h.steps, p.running, h.applied)
	}
	if after := s.store.GetSettings(); !reflect.DeepEqual(before, after) {
		t.Fatal("recovery did not preserve the current settings")
	}

	if after, err := os.ReadFile(p.path); err != nil || string(after) != string(appliedConfig) {
		t.Fatal("recovery applied an unreviewed draft", err)
	}

	var backup gatewayBackup
	backupPath := filepath.Join(s.store.GetDataDir(), "gateway-before.json")
	raw, err := os.ReadFile(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &backup); err != nil {
		t.Fatal(err)
	}
	if string(backup.Config) != `{"old":true}` || backup.Running {
		t.Fatal("recovery overwrote the prior manual rollback point")
	}

	// An operator stops the core during the same boot and restarts the manager.
	if err := p.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := s.RecoverBootGateway(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(h.steps, wantSteps) || p.running {
		t.Fatalf("same boot unexpectedly restarted the stopped core: %v", h.steps)
	}
}

func TestRecoverBootGatewayDoesNotMutateUnsuitableState(t *testing.T) {
	for _, tc := range []struct {
		name    string
		alter   func(*bootRecoveryHelper)
		archive bool
	}{
		{name: "unknown boot", alter: func(h *bootRecoveryHelper) { h.stale.Rebooted = false }},
		{name: "different topology", alter: func(h *bootRecoveryHelper) { h.stale.ConfigDigest = "other-topology" }},
		{name: "foreign resources", alter: func(h *bootRecoveryHelper) { h.blockArchive = true }, archive: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, p, h := prepareBootRecovery(t)
			tc.alter(h)
			before := s.store.GetSettings()
			_ = s.RecoverBootGateway(context.Background())
			var wantSteps []string
			if tc.archive {
				wantSteps = []string{"archive"}
			}
			if !reflect.DeepEqual(h.steps, wantSteps) || p.running || h.applyCount != 1 {
				t.Fatalf("unsafe boot took action: %v", h.steps)
			}
			if !reflect.DeepEqual(s.store.GetSettings(), before) {
				t.Fatal("blocked recovery changed configured settings")
			}
		})
	}
}

func TestRecoverBootGatewayRefusesDHCPAndNAT(t *testing.T) {
	for _, enable := range []string{"dhcp", "nat"} {
		t.Run(enable, func(t *testing.T) {
			s, p, h := prepareBootRecovery(t)
			cfg := s.store.GetSettings()
			cfg.Gateway.NAT = enable == "nat"
			cfg.Gateway.DHCP.Enabled = enable == "dhcp"
			cfg.Gateway.DHCP.RangeStart = "192.0.2.10"
			cfg.Gateway.DHCP.RangeEnd = "192.0.2.20"
			plan, err := gateway.Preview(cfg.DeploymentRole, cfg.Gateway)
			if err != nil {
				t.Fatal(err)
			}
			h.stale.ConfigDigest = plan.ConfigDigest
			applied, err := json.Marshal(cfg.Gateway)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(s.store.GetDataDir(), "gateway-active.json"), applied, 0600); err != nil {
				t.Fatal(err)
			}
			if err := s.store.UpdateSettings(cfg); err != nil {
				t.Fatal(err)
			}
			if err := s.RecoverBootGateway(context.Background()); err == nil {
				t.Fatal("automatic DHCP or NAT activation was not refused")
			}
			if len(h.steps) != 0 || p.running || h.applyCount != 1 {
				t.Fatalf("automatically activated DHCP or NAT: %v", h.steps)
			}
		})
	}
}

func TestRecoverBootGatewayCheckFailureLeavesManualRecoveryAvailable(t *testing.T) {
	s, p, h := prepareBootRecovery(t)
	h.blockCheck = true
	before := s.store.GetSettings()
	if err := s.RecoverBootGateway(context.Background()); err == nil {
		t.Fatal("preflight failure was not reported")
	}
	if !reflect.DeepEqual(h.steps, []string{"archive", "check"}) || h.applied || p.running {
		t.Fatalf("gateway activated despite failed preflight: %v", h.steps)
	}
	before.Gateway.Enabled = false
	if !reflect.DeepEqual(s.store.GetSettings(), before) {
		t.Fatal("failed preflight left the gateway enabled or changed other settings")
	}
}

func TestRecoverBootGatewayCoreFailureRollsBackFreshHelper(t *testing.T) {
	s, p, h := prepareBootRecovery(t)
	p.failStart = true
	if err := s.RecoverBootGateway(context.Background()); err == nil {
		t.Fatal("core start failure was not reported")
	}
	if !reflect.DeepEqual(h.steps, []string{"archive", "check", "apply", "rollback"}) || h.applied || p.running {
		t.Fatalf("core start failure left takeover active: %v", h.steps)
	}
	if current := s.store.GetSettings(); current.Gateway.Enabled || current.LogLevel != "debug" {
		t.Fatal("core start failure did not preserve the current disabled draft")
	}
}
