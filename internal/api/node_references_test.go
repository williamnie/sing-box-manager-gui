package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/xiaobei/singbox-manager/internal/storage"
)

const oldExit = "新加坡 AWS Lightsail"
const newExit = "日本 ACCK SoftBank-IIJ"

func nodeReferenceFixture(t *testing.T) *agentFixture {
	t.Helper()
	f := newAgentFixture(t)
	d := f.s.store.Snapshot()
	d.RuleGroups = nil
	d.Settings.ProxyPlan = &storage.ProxyPlan{Primary: "Proxy", ManagedOnly: true}
	p := &storage.ImportedPolicy{Final: "Proxy"}
	d.Settings.ImportedPolicy = p
	for i := range 29 {
		p.Rules = append(p.Rules, map[string]any{"domain": fmt.Sprintf("rule-%d.example", i), "outbound": "DIRECT"})
	}
	for _, ref := range []struct {
		index int
		tag   string
	}{{18, "Telegram1"}, {28, "Telegram0"}} {
		i, tag := ref.index, ref.tag
		p.RuleSets = append(p.RuleSets, map[string]any{"tag": tag, "type": "inline", "rules": []any{map[string]any{"domain_suffix": "example.org"}}})
		p.Rules[i] = map[string]any{"rule_set": []string{tag}, "network": "tcp", "outbound": oldExit, "override_port": 443}
	}
	for _, exit := range []struct{ id, tag string }{{"old", oldExit}, {"new", newExit}} {
		d.ManualNodes = append(d.ManualNodes, storage.ManualNode{ID: exit.id, Enabled: true, Node: storage.Node{Tag: exit.tag, Type: "socks", Server: "192.0.2.1", ServerPort: 1080}})
	}
	if err := f.s.store.Replace(d); err != nil {
		t.Fatal(err)
	}
	if err := f.s.autoApplyConfig(); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestNodeDeletionRefusesReferencedNodeThroughBothAPIs(t *testing.T) {
	for _, entry := range []string{"gui", "ctl"} {
		t.Run(entry, func(t *testing.T) {
			f := nodeReferenceFixture(t)
			before := f.s.store.Snapshot()
			var code int
			var body string
			if entry == "gui" {
				w := request(f.s, http.MethodDelete, "/api/manual-nodes/old", nil, f.cookie, "")
				code, body = w.Code, w.Body.String()
			} else {
				w := f.call("POST", "/api/agent/v1/changesets", map[string]any{"ops": []agentOp{{Action: "delete", Resource: "manual_node", ID: "old"}}})
				code, body = w.Code, w.Body.String()
			}
			if code < 400 || code >= 500 {
				t.Fatalf("unexpected %d: %s", code, body)
			}
			for _, text := range []string{"19", "Telegram1", "29", "Telegram0", oldExit} {
				if !strings.Contains(body, text) {
					t.Fatalf("missing %q: %s", text, body)
				}
			}
			disk, err := storage.NewJSONStore(f.s.store.GetDataDir())
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, disk.Snapshot()) || !reflect.DeepEqual(before, f.s.store.Snapshot()) || f.p.applies != 1 {
				t.Fatal("rejected deletion changed saved or applied config")
			}
		})
	}
}

func TestImportedRuleRepairOneAtATime(t *testing.T) {
	for _, auto := range []bool{false, true} {
		t.Run(fmt.Sprintf("auto=%t", auto), func(t *testing.T) {
			f := nodeReferenceFixture(t)
			// 模拟历史版本留下的草案。
			if err := f.s.store.DeleteManualNode("old"); err != nil {
				t.Fatal(err)
			}
			d := f.s.store.Snapshot()
			d.Settings.AutoApply = auto
			if err := f.s.store.Replace(d); err != nil {
				t.Fatal(err)
			}
			oldConfig, err := os.ReadFile(f.p.path)
			if err != nil {
				t.Fatal(err)
			}
			save := func(index int, rev string, updates map[string]any) (int, string) {
				w := request(f.s, "PUT", fmt.Sprintf("/api/rules/imported/%d", index), map[string]any{"revision": rev, "updates": updates}, f.cookie, "")
				return w.Code, w.Body.String()
			}
			rev := importedPolicyRevision(d.Settings.ImportedPolicy)
			for _, tc := range []struct {
				index   int
				updates map[string]any
			}{
				{0, map[string]any{"outbound": newExit}}, {18, map[string]any{"outbound": "also-missing"}}, {18, map[string]any{"outbound": newExit, "rule_set": []string{"unknown-set"}}},
			} {
				if code, body := save(tc.index, rev, tc.updates); code != 400 || !reflect.DeepEqual(d, f.s.store.Snapshot()) {
					t.Fatalf("invalid partial save: %d %s", code, body)
				}
			}
			f.p.failCheck = true
			if code, body := save(18, rev, map[string]any{"outbound": newExit}); code != 400 || !reflect.DeepEqual(d, f.s.store.Snapshot()) {
				t.Fatalf("kernel rejection: %d %s", code, body)
			}
			f.p.failCheck = false
			code, body := save(18, rev, map[string]any{"outbound": newExit})
			if code != 200 || !strings.Contains(body, "Telegram0") || !strings.Contains(body, "29") || strings.Contains(body, "Telegram1") {
				t.Fatalf("partial repair: %d %s", code, body)
			}
			d.Settings.ImportedPolicy.Rules[18]["outbound"] = newExit
			reloaded, err := storage.NewJSONStore(f.s.store.GetDataDir())
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(d, reloaded.Snapshot()) {
				t.Fatal("partial repair did not persist exactly the selected edit")
			}
			checkConfig := func(unchanged bool) {
				t.Helper()
				raw, err := os.ReadFile(f.p.path)
				if err != nil || (string(raw) == string(oldConfig)) != unchanged || !f.p.IsRunning() {
					t.Fatal("unexpected running config", err)
				}
			}
			checkConfig(true)
			if f.p.applies != 1 {
				t.Fatal("partial repair applied")
			}
			overview := request(f.s, "GET", "/api/rules/overview", nil, f.cookie, "")
			var state struct {
				Data struct {
					DraftError string `json:"draft_error"`
				}
			}
			if err := json.Unmarshal(overview.Body.Bytes(), &state); err != nil || !strings.Contains(state.Data.DraftError, "Telegram0") {
				t.Fatalf("remaining reference not visible on reload: %s", state.Data.DraftError)
			}
			if code, _ := save(28, rev, map[string]any{"outbound": newExit}); code != 409 {
				t.Fatal("stale editor accepted")
			}
			code, body = save(28, importedPolicyRevision(d.Settings.ImportedPolicy), map[string]any{"outbound": newExit})
			want, applies := "saved", 1
			if auto {
				want, applies = "applied", 2
			}
			if code != 200 || !strings.Contains(body, `"application":"`+want+`"`) || f.p.applies != applies {
				t.Fatalf("final repair: %d %s", code, body)
			}
			d.Settings.ImportedPolicy.Rules[28]["outbound"] = newExit
			if !reflect.DeepEqual(d, f.s.store.Snapshot()) {
				t.Fatal("final repair changed other settings, conditions or rule order")
			}
			checkConfig(!auto)
			if w := f.call("GET", "/api/agent/v1/config/diff", nil); w.Code != 200 {
				t.Fatalf("agent could not preview repaired configuration: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestNodeDeletionExplicitReferencesAndBatchRelease(t *testing.T) {
	f := nodeReferenceFixture(t)
	base := f.s.store.Snapshot()
	base.Settings.ImportedPolicy.Rules = nil

	for _, tc := range []struct {
		name     string
		set      func(*storage.AppData)
		location string
	}{
		{"preferred", func(d *storage.AppData) { d.Settings.ProxyPlan.DefaultNode = oldExit }, "默认节点"},
		{"pinned filter member", func(d *storage.AppData) {
			d.Filters = []storage.Filter{{ID: "f", Name: "精选", Mode: "select", Enabled: true, NodeTags: []string{oldExit, newExit}}}
		}, "精选"},
		{"custom rule", func(d *storage.AppData) {
			d.Rules = []storage.Rule{{ID: "rule", Name: "办公流量", Enabled: true, RuleType: "domain", Values: []string{"example.org"}, Outbound: oldExit}}
		}, "办公流量"},
		{"imported DNS", func(d *storage.AppData) {
			d.Settings.ImportedPolicy.DNS = map[string]any{"servers": []any{map[string]any{"type": "tcp", "tag": "远程解析", "server": "192.0.2.8", "detour": oldExit}}}
		}, "DNS"},
		{"nested DNS outbound match", func(d *storage.AppData) {
			d.Settings.ImportedPolicy.DNS = map[string]any{"rules": []any{map[string]any{"type": "logical", "mode": "and", "rules": []any{map[string]any{"outbound": []any{oldExit}}}, "server": "dns_direct"}}}
		}, "DNS 匹配规则第 1 条"},
		{"download detour", func(d *storage.AppData) {
			d.Settings.ImportedPolicy.RuleSets = []map[string]any{{"tag": "办公地址", "type": "remote", "format": "binary", "url": "https://example.org/list.srs", "download_detour": oldExit}}
		}, "办公地址"},
		{"outbound detour", func(d *storage.AppData) {
			for i, n := range d.ManualNodes {
				if n.ID == "new" {
					d.ManualNodes[i].Node.Extra = map[string]any{"detour": oldExit}
				}
			}
		}, newExit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := deepCopy(base)
			tc.set(d)
			if err := f.s.store.Replace(d); err != nil {
				t.Fatal(err)
			}
			if _, err := f.s.buildData(d, true); err != nil {
				t.Fatal("invalid fixture", err)
			}
			w := request(f.s, "DELETE", "/api/manual-nodes/old", nil, f.cookie, "")
			if w.Code != 400 || !strings.Contains(w.Body.String(), tc.location) || !reflect.DeepEqual(d, f.s.store.Snapshot()) {
				t.Fatalf("unexpected deletion response: %d %s", w.Code, w.Body.String())
			}
		})
	}

	base.Filters = []storage.Filter{{ID: "f", Name: "精选", Mode: "select", Enabled: true, NodeTags: []string{oldExit, newExit}}}
	if err := f.s.store.Replace(base); err != nil {
		t.Fatal(err)
	}
	ops := []agentOp{{Action: "delete", Resource: "manual_node", ID: "old"}}
	if w := f.call("POST", "/api/agent/v1/changesets", map[string]any{"ops": ops}); w.Code != 400 || !strings.Contains(w.Body.String(), "精选") {
		t.Fatalf("agent did not enforce pinned members: %d %s", w.Code, w.Body.String())
	}
	ops = append(ops, agentOp{Action: "update", Resource: "filter", ID: "f", Value: json.RawMessage(`{"node_tags":["日本 ACCK SoftBank-IIJ"]}`)})
	w := f.call("POST", "/api/agent/v1/changesets", map[string]any{"ops": ops})
	if w.Code >= 300 {
		t.Fatalf("batch released reference: %d %s", w.Code, w.Body.String())
	}
	// 只在某个订阅中选中的同名成员不引用手动节点；动态组跟随节点列表重建。
	base.Filters[0].Subscriptions = []string{"other-source"}
	base.Filters = append(base.Filters, storage.Filter{ID: "dynamic", Name: "动态", Mode: "select", Enabled: true})
	if err := f.s.store.Replace(base); err != nil {
		t.Fatal(err)
	}
	w = request(f.s, "DELETE", "/api/manual-nodes/old", nil, f.cookie, "")
	if w.Code != 200 || len(f.s.store.GetManualNodes()) != 1 {
		t.Fatal("unreferenced node", w.Code, w.Body.String())
	}
}

func TestSubscriptionDeletionProtectsMemberNodes(t *testing.T) {
	f := nodeReferenceFixture(t)
	d := f.s.store.Snapshot()
	for i, n := range d.ManualNodes {
		if n.ID == "old" {
			d.Subscriptions = []storage.Subscription{{ID: "office", Enabled: true, Nodes: []storage.Node{n.Node}}}
			d.ManualNodes = append(d.ManualNodes[:i], d.ManualNodes[i+1:]...)
			break
		}
	}
	if err := f.s.store.Replace(d); err != nil {
		t.Fatal(err)
	}
	w := request(f.s, "DELETE", "/api/subscriptions/office", nil, f.cookie, "")
	if w.Code != 400 || !strings.Contains(w.Body.String(), "Telegram0") || !reflect.DeepEqual(d, f.s.store.Snapshot()) {
		t.Fatal(w.Code, w.Body.String())
	}
}
