package configpatch

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestApplySelectorOperations(t *testing.T) {
	patch, err := Parse(`[
		{"op":"add","path":"/route/rules/0","value":{"action":"first"}},
		{"op":"insert_before","select":"$.route.rules[?@.action == 'hijack-dns' && @.protocol == 'dns']","value":{"action":"before"}},
		{"op":"insert_after","select":"$.route.rules[?@.action == 'hijack-dns']","value":{"action":"after"}},
		{"op":"add","select":"$.outbounds[?@.tag == 'DIRECT']","path":"/a~1b~0","value":1},
		{"op":"test","select":"$.outbounds[0]['a/b~']","value":1.0},
		{"op":"replace","select":"$.outbounds[0,0]['a/b~']","value":null},
		{"op":"remove","select":"$.outbounds.*['a/b~']"}
	]`)
	if err != nil {
		t.Fatal(err)
	}
	raw, changes, err := patch.ApplyWithChanges(baseConfig)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Route     struct{ Rules []struct{ Action string } }
		Outbounds []map[string]any
	}
	if err := json.Unmarshal([]byte(raw), &config); err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, rule := range config.Route.Rules {
		actions = append(actions, rule.Action)
	}
	wantActions := []string{"first", "sniff", "before", "hijack-dns", "after", ""}
	if !reflect.DeepEqual(actions, wantActions) {
		t.Fatalf("unexpected rule order: %v", actions)
	}
	if _, exists := config.Outbounds[0]["a/b~"]; exists {
		t.Fatal("selected field was not removed")
	}
	for i, want := range []struct{ op, match, path string }{
		{"insert_before", "/route/rules/2", "/route/rules/2"},
		{"insert_after", "/route/rules/3", "/route/rules/4"},
		{"add", "/outbounds/0", "/outbounds/0/a~1b~0"},
		{"test", "/outbounds/0/a~1b~0", "/outbounds/0/a~1b~0"},
	} {
		change := changes[i+1]
		if change.Op != want.op || change.Path != want.path || change.MatchedPath == nil || *change.MatchedPath != want.match {
			t.Fatalf("unexpected preview at %d: %+v", i+1, change)
		}
	}
}

func TestSelectorDeduplicatesIntermediateLocations(t *testing.T) {
	patch, err := Parse(`[
		{"op":"replace","select":"$['list','list'][?count(@.tags[0,0]) == 2].value","value":true}
	]`)
	if err != nil {
		t.Fatal(err)
	}
	base := `{"list":[{"tags":["a"],"value":false},{"tags":[],"value":false}]}`
	_, changes, err := patch.ApplyWithChanges(base)
	if err != nil {
		t.Fatal(err)
	}
	if changes[0].Path != "/list/0/value" {
		t.Fatalf("unexpected destination: %s", changes[0].Path)
	}
}

func TestSelectorErrors(t *testing.T) {
	for _, tc := range []struct{ name, operation, want string }{
		{"invalid syntax", `{"op":"remove","select":"$.outbounds[?"}`, "select 语法无效"},
		{"null selector", `{"op":"remove","select":null}`, "必须是 JSONPath 字符串"},
		{"missing", `{"op":"remove","select":"$.outbounds[?@.tag == 'missing']"}`, "命中 0 个"},
		{"ambiguous", `{"op":"remove","select":"$.route.rules[*]"}`, "命中 3 个"},
		{"insertion at an object key", `{"op":"insert_before","select":"$.route","value":{}}`, "需要选中一个数组元素"},
		{"insertion at root", `{"op":"insert_after","select":"$","value":{}}`, "需要选中一个数组元素"},
		{"insertion with path", `{"op":"insert_after","select":"$.route.rules[0]","path":"","value":{}}`, "请省略 path"},
		{"add without relative path", `{"op":"add","select":"$.outbounds","value":{}}`, "需要相对 path"},
		{"invalid relative path", `{"op":"replace","select":"$.route","path":"rules","value":[]}`, "JSON Pointer"},
		{"conflicting source", `{"op":"remove","select":"$.route","from":"/outbounds"}`, "不支持 from"},
		{"nonexistent child", `{"op":"replace","select":"$.route","path":"/missing","value":[]}`, "已命中节点"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patch, err := Parse("[" + addInbound + "," + tc.operation + "]")
			if err == nil {
				raw, changes, applyErr := patch.ApplyWithChanges(baseConfig)
				if raw != "" || len(changes) > 0 {
					t.Fatal("partial patch exposed")
				}
				err = applyErr
			}
			if err == nil || !strings.Contains(err.Error(), "第 2 条") || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q for second operation", err, tc.want)
			}
		})
	}
}
