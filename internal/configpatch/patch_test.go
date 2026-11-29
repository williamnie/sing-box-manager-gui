package configpatch

import (
	"strings"
	"testing"
)

const baseConfig = `{
  "inbounds": [{"type":"mixed","tag":"mixed-in","listen":"127.0.0.1","listen_port":2080}],
  "outbounds": [{"type":"direct","tag":"DIRECT"}],
  "route":{"rules":[{"action":"sniff"},{"action":"hijack-dns","protocol":"dns"},{"outbound":"DIRECT","ip_is_private":true}]}
}`

const addInbound = `{"op":"add","path":"/inbounds/-","value":{"type":"mixed","tag":"work-in","listen":"127.0.0.1","listen_port":2081}}`

func TestApplyExtraListenersAndRoutes(t *testing.T) {
	text := `[
	  {"op":"test","path":"/inbounds/0/listen_port","value":2.080e3},
	  ` + addInbound + `,
	  {"op":"copy","from":"/inbounds/1","path":"/inbounds/-"},
	  {"op":"replace","path":"/inbounds/2/tag","value":"other-in"},
	  {"op":"replace","path":"/inbounds/2/listen_port","value":2082},
	  {"op":"move","from":"/inbounds/2","path":"/inbounds/1"},
	  {"op":"remove","path":"/inbounds/1"},
	  {"op":"add","path":"/route/rules/2","value":{"inbound":["work-in"],"action":"route","outbound":"DIRECT"}}
	]`
	patch, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	got, err := patch.Apply(baseConfig)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, `"tag": "work-in"`) || !strings.Contains(got, `"inbound": [`) || strings.Contains(got, "other-in") {
		t.Fatal(got)
	}
}

func TestRejectsInvalidPatch(t *testing.T) {
	for _, tc := range []struct{ name, patch, want string }{
		{"invalid escape", `[{"op":"add","path":"/x~2","value":{}}]`, "JSON Pointer"},
		{"invalid path type", `[{"op":"add","path":null,"value":{}}]`, "JSON Pointer"},
		{"invalid from", `[{"op":"copy","from":"experimental","path":"/new"}]`, "from"},
		{"missing path", "[" + addInbound + `,{"op":"test","path":"/inbounds/1/users","value":null}]`, "第 2 条"},
		{"null value", `[{"op":"test","path":"/inbounds/0/tag"}]`, "缺少 value"},
		{"array index", `[{"op":"replace","path":"/inbounds/00/tag","value":"a"}]`, "第 1 条"},
		{"duplicate op", `[{"op":"remove","op":"test","path":"/inbounds/0/tag","value":"mixed-in"}]`, "重复"},
		{"remove root", `[{"op":"remove","path":""}]`, "JSON 对象"},
		{"move to descendant", `[{"op":"move","from":"/route","path":"/route/sub"}]`, "子路径"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			patch, err := Parse(tc.patch)
			if err == nil {
				_, err = patch.Apply(baseConfig)
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %s", err, tc.want)
			}
		})
	}
}

func TestApplyAcrossConfigAndToRoot(t *testing.T) {
	patch, err := Parse(`[
	  {"op":"add","path":"/log","value":{"level":"info"}},
	  {"op":"replace","path":"/log/level","value":"debug"},
	  {"op":"add","path":"/dns","value":{"servers":[],"01":null}},
	  {"op":"test","path":"/dns/01","value":null},
	  {"op":"copy","from":"/log/level","path":"/dns/a~1b~0c"},
	  {"op":"move","from":"/route","path":"/routing"},
	  {"op":"remove","path":"/outbounds/0"},
	  {"op":"copy","from":"","path":"/snapshot"},
	  {"op":"copy","from":"/snapshot","path":""},
	  {"op":"test","path":"/dns/a~1b~0c","value":"debug"}
	]`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := patch.Apply(baseConfig)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"level": "debug"`, `"a/b~c": "debug"`, `"routing"`, `"outbounds": []`} {
		if !strings.Contains(got, field) {
			t.Fatalf("missing %s in %s", field, got)
		}
	}
	if strings.Contains(got, `"snapshot"`) {
		t.Fatal("copying to the document root did not replace it")
	}
}
