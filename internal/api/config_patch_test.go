package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/xiaobei/singbox-manager/internal/configpatch"
	"github.com/xiaobei/singbox-manager/internal/daemon"
	"github.com/xiaobei/singbox-manager/internal/storage"
)

type patchTestProcess struct {
	*fakeProcess
	failApply  bool
	afterApply func()
}

func (p *patchTestProcess) ApplyConfig(raw []byte) error {
	if p.failApply {
		return errors.New("simulated apply failure")
	}
	if err := p.fakeProcess.ApplyConfig(raw); err != nil {
		return err
	}
	if p.afterApply != nil {
		p.afterApply()
	}
	return nil
}

func TestConfigPatchDraftPublishAndRemoval(t *testing.T) {
	s := testServer(t)
	core := &patchTestProcess{fakeProcess: &fakeProcess{path: s.resolvePath(s.store.GetSettings().ConfigPath)}}
	s.processManager = core
	path := "/api/config/patch"
	if response := request(s, "GET", path, nil, nil, ""); response.Code != 401 {
		t.Fatal(response.Code)
	}
	cookie := setup(t, s)
	if response := request(s, "GET", path, nil, cookie, ""); response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("patch draft may be cached")
	}
	call := func(method, endpoint string, payload any, status int) map[string]json.RawMessage {
		t.Helper()
		response := request(s, method, endpoint, payload, cookie, "")
		if response.Code != status {
			t.Fatalf("%s %s: got %d, want %d: %s", method, endpoint, response.Code, status, response.Body.String())
		}
		var result struct {
			Data map[string]json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result.Data
	}
	field := func(data map[string]json.RawMessage, name string) string {
		t.Helper()
		var value string
		if err := json.Unmarshal(data[name], &value); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
		return value
	}
	runningConfig := func() string {
		t.Helper()
		raw, err := os.ReadFile(core.path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	save := func(patch string) {
		t.Helper()
		revision := field(call("GET", path, nil, 200), "revision")
		call("PUT", path, map[string]string{"revision": revision, "patch": patch}, 200)
	}
	check := func() string {
		t.Helper()
		return field(call("POST", "/api/config/check?patch=draft", nil, 200), "revision")
	}
	apply := func(revision string, status int) {
		t.Helper()
		call("POST", "/api/config/apply?patch=draft", map[string]string{"revision": revision}, status)
	}

	const draft = `[
	  {"op":"add","path":"/inbounds/-","value":{"type":"mixed","tag":"work-in","listen":"127.0.0.1","listen_port":2081,"users":[{"username":"work","password":"patch-private"}]}},
	  {"op":"replace","path":"/log/level","value":"debug"},
	  {"op":"add","path":"/outbounds/-","value":{"type":"direct","tag":"patched-direct"}},
	  {"op":"add","select":"$.outbounds[?@.tag == 'patched-direct']","path":"/connect_timeout","value":"5s"},
	  {"op":"replace","path":"/route/final","value":"patched-direct"},
	  {"op":"insert_after","select":"$.route.rules[?@.action == 'hijack-dns' && @.protocol == 'dns']","value":{"domain_suffix":["inserted.example.test"],"action":"route","outbound":"patched-direct"}},
	  {"op":"add","path":"/dns/disable_cache","value":true},
	  {"op":"test","select":"$.inbounds[?@.users[0].password == 'patch-private'].tag","value":"work-in"}
	]`
	originalRevision := field(call("GET", path, nil, 200), "revision")
	save(draft)
	call("PUT", path, map[string]string{"revision": originalRevision, "patch": "[]"}, http.StatusConflict)
	diff := call("GET", "/api/config/diff?patch=draft&view=preview", nil, 200)
	if candidate := field(diff, "candidate"); !strings.Contains(candidate, "work-in") || strings.Contains(candidate, "patch-private") {
		t.Fatalf("bad candidate preview: %s", candidate)
	}
	var changes []configpatch.Change
	if err := json.Unmarshal(diff["patch_changes"], &changes); err != nil || len(changes) != 8 {
		t.Fatalf("invalid preview operations: %v (%d operations)", err, len(changes))
	}
	if bytes.Contains(diff["patch_changes"], []byte("patch-private")) {
		t.Fatal("preview exposed a selector literal")
	}
	if change := changes[5]; change.Op != "insert_after" || change.MatchedPath == nil || *change.MatchedPath != "/route/rules/1" || change.Path != "/route/rules/2" {
		t.Fatalf("invalid anchor preview: %+v", change)
	}
	var info configPreviewInfo
	if err := json.Unmarshal(diff["candidate_info"], &info); err != nil {
		t.Fatal(err)
	}
	download := request(s, "GET", "/api/config/download?source=candidate&patch=draft&hash="+info.Hash, nil, cookie, "")
	if download.Code != 200 || !strings.Contains(download.Body.String(), "work-in") || strings.Contains(download.Body.String(), "patch-private") {
		t.Fatalf("bad draft download: %d", download.Code)
	}
	if err := s.autoApplyConfig(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(runningConfig(), "work-in") {
		t.Fatal("unpublished patch reached automatic apply")
	}

	revision := check()
	settings := s.store.GetSettings()
	settings.MixedPort += 2
	if err := s.store.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	apply(revision, 409)
	revision = check()
	before := runningConfig()
	core.failApply = true
	apply(revision, 400)
	if got := s.store.GetConfigPatch(); got.Draft != draft || got.Published != "" || runningConfig() != before {
		t.Fatal("failure changed the active patch or running configuration")
	}
	core.failApply = false
	apply(revision, 200)
	if got := runningConfig(); !strings.Contains(got, "work-in") || !strings.Contains(got, "patch-private") ||
		!strings.Contains(got, `"level": "debug"`) || !strings.Contains(got, `"final": "patched-direct"`) ||
		!strings.Contains(got, `"disable_cache": true`) || !strings.Contains(got, `"connect_timeout": "5s"`) ||
		!strings.Contains(got, "inserted.example.test") {
		t.Fatal("published configuration did not include the changes to listeners, log, route and DNS")
	}
	if binary := os.Getenv("SBM_TEST_SINGBOX"); binary != "" {
		kernel := daemon.NewProcessManager(binary, core.path, s.store.GetDataDir())
		if err := kernel.CheckConfig([]byte(runningConfig())); err != nil {
			t.Fatal(err)
		}
	}
	reopened, err := storage.NewJSONStore(s.store.GetDataDir())
	if err != nil {
		t.Fatal(err)
	}
	if reopened.GetConfigPatch().Published != draft {
		t.Fatal("publication did not survive reopening the data store")
	}
	save(`[{"op":"remove","select":"$.outbounds[?@.tag == 'nonexistent']"}]`)
	badPreview := request(s, "GET", "/api/config/diff?patch=draft&view=preview", nil, cookie, "")
	if badPreview.Code != 400 || !strings.Contains(badPreview.Body.String(), "命中 0 个") {
		t.Fatalf("missing selector preview error: %d %s", badPreview.Code, badPreview.Body)
	}
	call("POST", "/api/config/check?patch=draft", nil, 400)
	if s.store.GetConfigPatch().Published != draft || !strings.Contains(runningConfig(), "inserted.example.test") {
		t.Fatal("failed selector changed active patch or configuration")
	}
	save("[]")
	if err := s.autoApplyConfig(); err != nil || !strings.Contains(runningConfig(), "work-in") {
		t.Fatalf("clearing the draft changed automatic apply: %v", err)
	}
	apply(check(), 200)
	if strings.Contains(runningConfig(), "work-in") || s.store.GetConfigPatch() != (storage.ConfigPatch{}) {
		t.Fatal("publishing an empty draft did not remove the patch")
	}
}

func TestConfigPatchInterruptedApplyRestoresUncommittedConfig(t *testing.T) {
	s := testServer(t)
	path := s.resolvePath(s.store.GetSettings().ConfigPath)
	original := []byte(`{"old":true}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	patch := storage.ConfigPatch{Draft: `[{"op":"replace","path":"/log/level","value":"debug"}]`}
	if err := s.store.UpdateConfigPatch(patch); err != nil {
		t.Fatal(err)
	}
	s.processManager = &patchTestProcess{fakeProcess: &fakeProcess{path: path}, afterApply: func() {
		info, err := os.Stat(s.configPatchPublicationPath())
		if err != nil || info.Mode().Perm() != 0600 {
			t.Error("recovery record must exist with private permissions before applying")
		}
		if s.store.GetConfigPatch() != patch {
			t.Error("patch became published before ApplyConfig returned")
		}
		panic("simulated interruption after writing the candidate")
	}}
	raw, _, err := s.buildPatchDraft(s.store.Snapshot(), false)
	if err != nil {
		t.Fatal(err)
	}
	res := request(s, "POST", "/api/config/apply?patch=draft", map[string]string{"revision": patchCheckRevision(raw, patch)}, setup(t, s), "")
	if res.Code != 500 {
		t.Fatal(res.Code, res.Body.String())
	}
	if current, err := os.ReadFile(path); err != nil || !bytes.Equal(current, original) || s.store.GetConfigPatch() != patch || s.configPatchPublicationPending() {
		t.Fatalf("interrupted publish was not rolled back: %v", err)
	}
}

func TestConfigPatchRecoveryOnStartup(t *testing.T) {
	for _, tc := range []struct {
		name                                    string
		committed, hadConfig, externallyChanged bool
	}{
		{name: "uncommitted", hadConfig: true},
		{name: "uncommitted first configuration"},
		{name: "committed", committed: true, hadConfig: true},
		{name: "external change", hadConfig: true, externallyChanged: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer(t)
			draft := storage.ConfigPatch{Draft: `[{"op":"replace","path":"/log/level","value":"debug"}]`}
			published := storage.ConfigPatch{Draft: draft.Draft, Published: draft.Draft}
			patch := draft
			if tc.committed {
				patch = published
			}
			if err := s.store.UpdateConfigPatch(patch); err != nil {
				t.Fatal(err)
			}
			previous := []byte(nil)
			if tc.hadConfig {
				previous = []byte(`{"old":true}`)
			}
			candidate := []byte(`{"candidate":true}`)
			core := &fakeProcess{path: s.resolvePath(s.store.GetSettings().ConfigPath)}
			s.processManager = core
			point := configPatchPublication{
				Before: patchRevision(draft), After: patchRevision(published), Candidate: configHash(candidate),
				Config: previous, ConfigExists: tc.hadConfig, BootID: s.bootID(),
			}
			current := candidate
			if tc.externallyChanged {
				current = []byte(`{"changed":true}`)
			}
			if err := os.WriteFile(core.path, current, 0600); err != nil {
				t.Fatal(err)
			}
			record, err := json.Marshal(point)
			if err != nil {
				t.Fatal(err)
			}
			if err := privateWrite(s.configPatchPublicationPath(), record); err != nil {
				t.Fatal(err)
			}
			s.store, err = storage.NewJSONStore(s.store.GetDataDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := s.RecoverConfigPatchPublication(); (err != nil) != tc.externallyChanged {
				t.Fatalf("unexpected startup recovery result: %v", err)
			}
			if s.store.GetConfigPatch() != patch || s.configPatchPublicationPending() != tc.externallyChanged {
				t.Fatal("recovery left unexpected publication state")
			}
			want := previous
			if tc.committed || tc.externallyChanged {
				want = current
			}
			got, exists, err := s.readAppliedConfig()
			if err != nil || exists != (want != nil) || !bytes.Equal(got, want) {
				t.Fatalf("unexpected restored configuration: %s, %v", got, err)
			}
		})
	}
}

func TestConfigPatchUsesExistingGatewayTopology(t *testing.T) {
	s, core, helper := prepareGateway(t)
	cookie := setup(t, s)
	draft := storage.ConfigPatch{Draft: `[{"op":"add","path":"/inbounds/-","value":{"type":"http","tag":"extra-http","listen":"127.0.0.1","listen_port":2081}}]`}
	if err := s.store.UpdateConfigPatch(draft); err != nil {
		t.Fatal(err)
	}
	publish := func() int {
		t.Helper()
		data := s.store.Snapshot()
		raw, _, err := s.buildPatchDraft(data, false)
		if err != nil {
			t.Fatal(err)
		}
		response := request(s, "POST", "/api/config/apply?patch=draft",
			map[string]string{"revision": patchCheckRevision(raw, data.PatchState())}, cookie, "")
		return response.Code
	}
	if status := publish(); status != 409 || helper.applied {
		t.Fatalf("publish changed an inactive gateway: %d", status)
	}
	if response := request(s, "POST", "/api/gateway/apply", nil, cookie, ""); response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	if status := publish(); status != 200 {
		t.Fatalf("publish to active gateway: %d", status)
	}
	raw, err := os.ReadFile(core.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "extra-http") || !strings.Contains(string(raw), "lan-dns") ||
		helper.applyCount != 1 || helper.rollbackCount != 0 {
		t.Fatal("published patch changed the managed gateway topology")
	}
}

func TestConfigPatchProtectsManagedNetwork(t *testing.T) {
	s, _, _ := prepareGateway(t)
	for _, tc := range []struct{ path, value, want string }{
		{"/experimental/clash_api/external_controller", `"0.0.0.0:9091"`, "回环 IP"},
		{"/inbounds/1/auto_route", "false", "TUN"},
		{"/route/default_interface", `"eth2"`, "上游接口"},
		{"/route/rules/2/action", `"route"`, "DNS 劫持"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			data := s.store.Snapshot()
			data.ConfigPatch = &storage.ConfigPatch{Draft: `[{"op":"replace","path":"` + tc.path + `","value":` + tc.value + `}]`}
			_, _, err := s.buildPatchDraft(data, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}

func TestConfigPatchProtectsDNSBypassProjection(t *testing.T) {
	s, _, _ := prepareGateway(t)
	data := s.store.Snapshot()
	data.Settings.Gateway.AccessMode = "dns"
	data.Settings.Gateway.StaticRouteConfirmed = true
	data.Rules = []storage.Rule{{Name: "example", RuleType: "domain", Values: []string{"direct.example"}, Enabled: true, Outbound: "DIRECT"}}
	base, err := s.buildData(data, false)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Route struct {
			Rules []struct{ Domain []string }
		}
	}
	if err := json.Unmarshal([]byte(base), &config); err != nil {
		t.Fatal(err)
	}
	index := -1
	for i, rule := range config.Route.Rules {
		if len(rule.Domain) == 1 && rule.Domain[0] == "direct.example" {
			index = i
			break
		}
	}
	if index == -1 || !strings.Contains(base, `"server": "dns_direct"`) {
		t.Fatal("missing generated direct domain policy")
	}
	for _, tc := range []struct {
		name, operation string
		wantBlocked     bool
	}{
		{"traffic rule", fmt.Sprintf(`{"op":"replace","path":"/route/rules/%d","value":{"domain":["direct.example"],"action":"reject"}}`, index), true},
		{"final outbound", `{"op":"replace","path":"/route/final","value":"REJECT"}`, true},
		{"outbound classification", `{"op":"add","path":"/outbounds/0/detour","value":"REJECT"}`, true},
		{"unreferenced outbound", `{"op":"add","path":"/outbounds/-","value":{"type":"direct","tag":"extra"}}`, false},
		{"log level", `{"op":"replace","path":"/log/level","value":"debug"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data.ConfigPatch = &storage.ConfigPatch{Draft: "[" + tc.operation + "]"}
			_, _, err := s.buildPatchDraft(data, false)
			if tc.wantBlocked && (err == nil || !strings.Contains(err.Error(), "DNS 分流")) {
				t.Fatalf("expected DNS routing guard, got %v", err)
			}
			if !tc.wantBlocked && err != nil {
				t.Fatal(err)
			}
		})
	}
}

type configPatchStateResponse struct {
	Data struct {
		Revision           string `json:"revision"`
		PublicationPending bool   `json:"publication_pending"`
		PublicationError   string `json:"publication_error"`
		PublishedError     string `json:"published_error"`
	} `json:"data"`
}

func readConfigPatchState(t *testing.T, s *Server, cookie *http.Cookie) configPatchStateResponse {
	t.Helper()
	response := request(s, "GET", "/api/config/patch", nil, cookie, "")
	if response.Code != 200 {
		t.Fatalf("GET /api/config/patch: %d %s", response.Code, response.Body.String())
	}
	var state configPatchStateResponse
	if err := json.Unmarshal(response.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func TestConfigPatchPublishedInvalidReported(t *testing.T) {
	s := testServer(t)
	core := &patchTestProcess{fakeProcess: &fakeProcess{path: s.resolvePath(s.store.GetSettings().ConfigPath)}}
	s.processManager = core
	cookie := setup(t, s)
	save := func(patch string, status int) {
		t.Helper()
		state := readConfigPatchState(t, s, cookie)
		response := request(s, "PUT", "/api/config/patch", map[string]string{"revision": state.Data.Revision, "patch": patch}, cookie, "")
		if response.Code != status {
			t.Fatalf("PUT patch: %d %s", response.Code, response.Body.String())
		}
	}
	publish := func() {
		t.Helper()
		check := request(s, "POST", "/api/config/check?patch=draft", nil, cookie, "")
		if check.Code != 200 {
			t.Fatalf("check: %d %s", check.Code, check.Body.String())
		}
		var result struct {
			Data struct {
				Revision string `json:"revision"`
			} `json:"data"`
		}
		if err := json.Unmarshal(check.Body.Bytes(), &result); err != nil || result.Data.Revision == "" {
			t.Fatalf("missing check revision: %v %s", err, check.Body.String())
		}
		response := request(s, "POST", "/api/config/apply?patch=draft", map[string]string{"revision": result.Data.Revision}, cookie, "")
		if response.Code != 200 {
			t.Fatalf("publish: %d %s", response.Code, response.Body.String())
		}
	}
	if state := readConfigPatchState(t, s, cookie); state.Data.PublishedError != "" {
		t.Fatalf("unexpected published error before publishing: %s", state.Data.PublishedError)
	}
	save(`[{"op":"test","path":"/log/level","value":"info"}]`, 200)
	publish()
	if state := readConfigPatchState(t, s, cookie); state.Data.PublishedError != "" {
		t.Fatalf("unexpected published error for a valid patch: %s", state.Data.PublishedError)
	}
	settings := s.store.GetSettings()
	settings.LogLevel = "debug"
	if err := s.store.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	invalid := readConfigPatchState(t, s, cookie).Data.PublishedError
	if !strings.Contains(invalid, "JSON Patch 第 1 条") || strings.Contains(invalid, "info") {
		t.Fatalf("missing published patch failure or leaked value: %q", invalid)
	}
	if err := s.autoApplyConfig(); err == nil || !strings.Contains(err.Error(), "JSON Patch 第 1 条") {
		t.Fatalf("automatic apply did not reject the invalid published patch: %v", err)
	}
	save("[]", 200)
	publish()
	if state := readConfigPatchState(t, s, cookie); state.Data.PublishedError != "" || s.store.GetConfigPatch() != (storage.ConfigPatch{}) {
		t.Fatalf("clearing the patch did not clear the failure: %+v %+v", state.Data, s.store.GetConfigPatch())
	}
}

func TestPrepareStartupSkipsBootRecoveryWhenPatchUnresolved(t *testing.T) {
	f := newAgentFixture(t)
	s := f.s
	s.bootID = func() string { return "boot-A" }
	setBootSwitch(t, s, f.cookie, "desktop", true, 200)
	draft := storage.ConfigPatch{Draft: `[{"op":"replace","path":"/log/level","value":"debug"}]`}
	published := storage.ConfigPatch{Draft: draft.Draft, Published: draft.Draft}
	if err := s.store.UpdateConfigPatch(draft); err != nil {
		t.Fatal(err)
	}
	point := configPatchPublication{
		Before: patchRevision(draft), After: patchRevision(published), Candidate: configHash([]byte(`{"candidate":true}`)),
		Config: []byte(`{"old":true}`), ConfigExists: true, Running: false, BootID: "boot-A",
	}
	record, err := json.Marshal(point)
	if err != nil {
		t.Fatal(err)
	}
	if err := privateWrite(s.configPatchPublicationPath(), record); err != nil {
		t.Fatal(err)
	}
	// 已应用配置本身有效且符合开机恢复条件，但在补丁发布之外发生了变化。
	s2, p2 := restartServer(t, f, "boot-B", false)
	s2.PrepareStartup(context.Background())
	if p2.starts != 0 {
		t.Fatalf("boot recovery started the core with an unresolved patch publication: starts=%d", p2.starts)
	}
	if !s2.configPatchPublicationPending() || s2.configPatchRecoveryFailure() == "" {
		t.Fatal("unresolved patch publication was not retained for manual handling")
	}
	login := request(s2, "POST", "/api/auth/login", map[string]any{"password": "test-password-1234"}, nil, "")
	if login.Code != 200 {
		t.Fatalf("login after restart: %d %s", login.Code, login.Body.String())
	}
	cookie := login.Result().Cookies()[0]
	state := readConfigPatchState(t, s2, cookie)
	if !state.Data.PublicationPending || !strings.Contains(state.Data.PublicationError, "运行配置已在补丁发布之外变更") {
		t.Fatalf("startup failure not reported to the UI: %+v", state.Data)
	}
	response := request(s2, "PUT", "/api/config/patch", map[string]string{"revision": state.Data.Revision, "patch": "[]"}, cookie, "")
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), "补丁发布尚未恢复") {
		t.Fatalf("write gate did not block writes: %d %s", response.Code, response.Body.String())
	}
	rollback := request(s2, "POST", "/api/gateway/rollback", nil, cookie, "")
	if rollback.Code == http.StatusServiceUnavailable {
		t.Fatalf("recovery endpoint remained blocked: %d %s", rollback.Code, rollback.Body.String())
	}

	// 人工删除恢复点后状态清除，写入与开机自动恢复恢复可用。
	if err := os.Remove(s2.configPatchPublicationPath()); err != nil {
		t.Fatal(err)
	}
	cleared := readConfigPatchState(t, s2, cookie)
	if cleared.Data.PublicationPending || cleared.Data.PublicationError != "" {
		t.Fatalf("clearing the recovery point did not clear the status: %+v", cleared.Data)
	}
	s2.PrepareStartup(context.Background())
	if p2.starts != 1 {
		t.Fatalf("boot recovery did not resume after clearing the recovery point: starts=%d", p2.starts)
	}
}

func TestConfigPatchWriteGateExemptions(t *testing.T) {
	cases := map[string]bool{
		"/api/auth/password":                 true,
		"/api/config/check":                  true,
		"/api/gateway/preview":               true,
		"/api/gateway/rollback":              true,
		"/api/service/stop":                  true,
		"/api/agent/changesets/abc/resolve":  true,
		"/api/agent/changesets/abc/rollback": true,
		"/api/agent/changesets/abc/apply":    false,
		"/api/config/patch":                  false,
		"/api/config/apply":                  false,
		"/api/gateway/apply":                 false,
		"/api/service/reload":                false,
		"/api/settings":                      false,
		"/api/agent/v1/changesets/abc/apply": false,
	}
	for path, want := range cases {
		if got := configPatchWriteExempt(path); got != want {
			t.Errorf("configPatchWriteExempt(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestConfigPatchPublishChecksRuleSets(t *testing.T) {
	s := testServer(t)
	core := &patchTestProcess{fakeProcess: &fakeProcess{path: s.resolvePath(s.store.GetSettings().ConfigPath)}}
	s.processManager = core
	cookie := setup(t, s)
	addGeositeRule(t, s, "sbm-publish-gone")
	s.probeRuleSet = statusFor()
	state := readConfigPatchState(t, s, cookie)
	response := request(s, "PUT", "/api/config/patch", map[string]string{
		"revision": state.Data.Revision,
		"patch":    `[{"op":"replace","path":"/log/level","value":"debug"}]`,
	}, cookie, "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	check := request(s, "POST", "/api/config/check?patch=draft", nil, cookie, "")
	if check.Code != 200 {
		t.Fatal(check.Code, check.Body.String())
	}
	var result struct {
		Data struct {
			Revision string `json:"revision"`
		} `json:"data"`
	}
	if err := json.Unmarshal(check.Body.Bytes(), &result); err != nil || result.Data.Revision == "" {
		t.Fatalf("missing check revision: %v %s", err, check.Body.String())
	}
	s.probeRuleSet = statusFor("sbm-publish-gone")
	response = request(s, "POST", "/api/config/apply?patch=draft", map[string]string{"revision": result.Data.Revision}, cookie, "")
	if response.Code != 400 || !strings.Contains(response.Body.String(), "geosite-sbm-publish-gone") {
		t.Fatalf("publish did not check rule sets: %d %s", response.Code, response.Body.String())
	}
	if core.applies != 0 || s.store.GetConfigPatch().Published != "" || s.configPatchPublicationPending() {
		t.Fatalf("publish touched the core or patch state despite a missing rule set: %+v", s.store.GetConfigPatch())
	}
}

func TestAgentApplyPreservesPublishedPatch(t *testing.T) {
	f := newAgentFixture(t)
	const published = `[{"op":"add","path":"/inbounds/-","value":{"type":"mixed","tag":"patch-marker","listen":"127.0.0.1","listen_port":2081}}]`
	if err := f.s.store.UpdateConfigPatch(storage.ConfigPatch{Draft: published, Published: published}); err != nil {
		t.Fatal(err)
	}
	raw, err := f.s.buildData(f.s.store.Snapshot(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.p.path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cs := f.create(t, ruleOp("with-patch", "patch.example"))
	f.apply(t, cs.Data.ID)
	if !appliedHas(t, f.p, "patch-marker") || !appliedHas(t, f.p, "patch.example") {
		t.Fatalf("agent apply dropped the published patch: %s", mustReadFile(t, f.p.path))
	}
}

func mustReadFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPrepareStartupSkipsAgentRecoveryWhenPatchUnresolved(t *testing.T) {
	f := newAgentFixture(t)
	s := f.s
	s.bootID = func() string { return "boot-A" }
	draft := storage.ConfigPatch{Draft: `[{"op":"replace","path":"/log/level","value":"debug"}]`}
	published := storage.ConfigPatch{Draft: draft.Draft, Published: draft.Draft}
	if err := s.store.UpdateConfigPatch(draft); err != nil {
		t.Fatal(err)
	}
	cs := f.create(t, ruleOp("pending-agent", "pending-agent.example"))
	f.apply(t, cs.Data.ID)
	point := configPatchPublication{
		Before: patchRevision(draft), After: patchRevision(published), Candidate: configHash([]byte(`{"candidate":true}`)),
		Config: []byte(`{"old":true}`), ConfigExists: true, Running: true, BootID: "boot-A",
	}
	record, err := json.Marshal(point)
	if err != nil {
		t.Fatal(err)
	}
	if err := privateWrite(s.configPatchPublicationPath(), record); err != nil {
		t.Fatal(err)
	}
	s2, p2 := restartServer(t, f, "boot-A", false)
	s2.PrepareStartup(context.Background())
	view, ok := s2.getChangesetView(cs.Data.ID)
	if !ok || view["state"] != csPending || !appliedHas(t, p2, "pending-agent.example") {
		t.Fatalf("unresolved patch publication did not skip agent recovery: state=%v ok=%v", view["state"], ok)
	}
	if err := os.Remove(s2.configPatchPublicationPath()); err != nil {
		t.Fatal(err)
	}
	s2.PrepareStartup(context.Background())
	view, _ = s2.getChangesetView(cs.Data.ID)
	if view["state"] != csRolledBack {
		t.Fatalf("agent recovery did not resume after clearing the recovery point: %v", view["state"])
	}
}

func TestDataChangeValidationIgnoresInvalidPublishedPatch(t *testing.T) {
	s, cookie, _ := proxyPlanFixture(t)
	settings := s.store.GetSettings()
	settings.AutoApply = false
	settings.LogLevel = "debug"
	if err := s.store.UpdateSettings(settings); err != nil {
		t.Fatal(err)
	}
	const stale = `[{"op":"test","path":"/log/level","value":"info"}]`
	if err := s.store.UpdateConfigPatch(storage.ConfigPatch{Draft: stale, Published: stale}); err != nil {
		t.Fatal(err)
	}
	if state := readConfigPatchState(t, s, cookie); state.Data.PublishedError == "" {
		t.Fatal("expected the published patch to be reported as invalid")
	}
	filter := s.store.GetFilters()[0]
	filter.Enabled = false
	response := request(s, "PUT", "/api/filters/"+filter.ID, filter, cookie, "")
	if response.Code != 200 {
		t.Fatalf("invalid published patch blocked a data change: %d %s", response.Code, response.Body.String())
	}
	if s.store.GetFilters()[0].Enabled {
		t.Fatal("filter change was not saved")
	}
}
