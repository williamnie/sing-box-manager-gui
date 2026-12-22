package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/xiaobei/singbox-manager/internal/gateway"
	"github.com/xiaobei/singbox-manager/internal/storage"
)

func addGeositeRule(t *testing.T, s *Server, names ...string) {
	t.Helper()
	if err := s.store.AddRule(storage.Rule{ID: "rs-" + names[0], Name: "rs", RuleType: "geosite", Values: names, Outbound: "DIRECT", Enabled: true}); err != nil {
		t.Fatal(err)
	}
}

func statusFor(missing ...string) func(context.Context, string) (int, error) {
	return func(_ context.Context, address string) (int, error) {
		for _, name := range missing {
			if strings.Contains(address, name) {
				return 404, nil
			}
		}
		return 200, nil
	}
}

func TestMissingRuleSetBlocksCheckAndApplyBeforeRestart(t *testing.T) {
	s, p, g := prepareGateway(t)
	cookie := setup(t, s)
	addGeositeRule(t, s, "sbm-gone", "sbm-lost", "sbm-fine")
	s.probeRuleSet = statusFor("sbm-gone", "sbm-lost")
	before, _ := os.ReadFile(p.path)

	w := request(s, "POST", "/api/gateway/check", nil, cookie, "")
	var body struct{ Data gateway.CheckResult }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Data.Ready || !strings.Contains(w.Body.String(), "ruleset_missing") {
		t.Fatalf("check: %d %s", w.Code, w.Body.String())
	}
	for _, path := range []string{"/api/gateway/apply", "/api/config/check"} {
		w = request(s, "POST", path, nil, cookie, "")
		if w.Code != 400 || !strings.Contains(w.Body.String(), "geosite-sbm-gone（HTTP 404）") || !strings.Contains(w.Body.String(), "geosite-sbm-lost") || strings.Contains(w.Body.String(), "sbm-fine") {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
	}
	if g.applyCount != 0 {
		t.Fatal("helper touched despite missing rule set")
	}

	// 已启用的网关走日常应用路径，同样须在重启前拦截。
	s.probeRuleSet = statusFor()
	if w = request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	after, _ := os.ReadFile(p.path)
	if string(after) == string(before) {
		t.Fatal("config not applied")
	}
	applies := p.applies
	addGeositeRule(t, s, "sbm-new")
	s.probeRuleSet = statusFor("sbm-new")
	if w = request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 400 || !strings.Contains(w.Body.String(), "geosite-sbm-new") {
		t.Fatalf("apply: %d %s", w.Code, w.Body.String())
	}
	if p.applies != applies {
		t.Fatal("kernel restarted despite missing rule set")
	}
}

func TestAppliedAndUnreachableRuleSetsOnlyWarn(t *testing.T) {
	s, _, _ := prepareGateway(t)
	cookie := setup(t, s)
	addGeositeRule(t, s, "sbm-one")
	s.probeRuleSet = func(_ context.Context, address string) (int, error) {
		return 0, &url.Error{Op: "Get", URL: address + "?token=leak", Err: errors.New("i/o timeout")}
	}
	w := request(s, "POST", "/api/gateway/check", nil, cookie, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ready":true`) || !strings.Contains(w.Body.String(), "i/o timeout") || strings.Contains(w.Body.String(), "leak") {
		t.Fatalf("unreachable: %d %s", w.Code, w.Body.String())
	}
	if w = request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 200 {
		t.Fatal(w.Body.String())
	}

	// 已应用的规则集被上游删除：预检警告，应用不再访问它，也不阻止启动。
	s.probeRuleSet = statusFor("sbm-one")
	w = request(s, "POST", "/api/gateway/check", nil, cookie, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ready":true`) || !strings.Contains(w.Body.String(), "ruleset_unverified") {
		t.Fatalf("applied: %d %s", w.Code, w.Body.String())
	}
	var probes atomic.Int32
	s.probeRuleSet = func(context.Context, string) (int, error) { probes.Add(1); return 404, nil }
	if w = request(s, "POST", "/api/gateway/apply", nil, cookie, ""); w.Code != 200 || probes.Load() != 0 {
		t.Fatalf("reapply: %d probes=%d %s", w.Code, probes.Load(), w.Body.String())
	}
}

func TestRuleSetProxyDetourAndCredentials(t *testing.T) {
	s := testServer(t)
	s.probeRuleSet = statusFor("list")
	config := func(detour string) []byte {
		return []byte(`{"route":{"rule_set":[{"type":"local","tag":"l","path":"list"},{"type":"remote","tag":"r","url":"https://user:pass@example.org/list.srs?token=abc","download_detour":"` + detour + `"}]}}`)
	}
	if r := s.checkRuleSets(context.Background(), config("Proxy"), true); len(r.Missing) != 0 || len(r.Warnings) != 1 {
		t.Fatalf("proxy detour: %+v", r)
	}
	r := s.checkRuleSets(context.Background(), config("DIRECT"), true)
	if len(r.Missing) != 1 || strings.Contains(r.Missing[0], "pass") || strings.Contains(r.Missing[0], "abc") {
		t.Fatalf("direct: %+v", r)
	}
}

func TestProbeRuleSetStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ok.srs" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	for path, want := range map[string]int{"/ok.srs": 200, "/none.srs": 404} {
		if got, err := probeRuleSet(context.Background(), server.URL+path); err != nil || got != want {
			t.Fatalf("%s: %d %v", path, got, err)
		}
	}
}
