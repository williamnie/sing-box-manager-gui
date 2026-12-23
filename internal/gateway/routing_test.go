package gateway

import (
	"context"
	"strings"
	"testing"
)

func TestActualMainDefaultRouteMustMatchConfiguredGateway(t *testing.T) {
	cases := []struct {
		name, routes string
		ready        bool
		code         string
	}{
		{"missing", `[]`, false, "default_route_missing"},
		{"different_gateway", `[{"dst":"default","dev":"eth0","gateway":"192.0.2.254"}]`, false, "default_route_mismatch"},
		{"different_interface", `[{"dst":"default","dev":"eth1","gateway":"192.0.2.1"}]`, false, "default_route_mismatch"},
		{"prefer_matching_lowest_metric", `[{"dst":"default","dev":"eth1","gateway":"192.0.2.254","metric":200},{"dst":"default","dev":"eth0","gateway":"192.0.2.1","metric":10}]`, true, ""},
		{"matching_backup_is_insufficient", `[{"dst":"default","dev":"eth1","gateway":"192.0.2.254","metric":10},{"dst":"default","dev":"eth0","gateway":"192.0.2.1","metric":200}]`, false, "default_route_mismatch"},
		{"skip_linkdown", `[{"dst":"default","dev":"eth1","gateway":"192.0.2.254","metric":1,"flags":["linkdown"]},{"dst":"default","dev":"eth0","gateway":"192.0.2.1","metric":200}]`, true, ""},
		{"equal_cost_other_path", `[{"dst":"default","dev":"eth0","gateway":"192.0.2.1","metric":10},{"dst":"default","dev":"eth1","gateway":"192.0.2.254","metric":10}]`, false, "default_route_mismatch"},
		{"multipath", `[{"dst":"default","nexthops":[{"gateway":"192.0.2.1","dev":"eth0"}]}]`, false, "default_route_complex"},
		{"nhid", `[{"dst":"default","nhid":20}]`, false, "default_route_complex"},
		{"blackhole", `[{"dst":"default","type":"blackhole"},{"dst":"default","dev":"eth0","gateway":"192.0.2.1","metric":200}]`, false, "default_route_complex"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, r, c := fixture(t)
			r.defaultRoutes = tc.routes
			v, e := m.Check(context.Background(), "gateway", c)
			if e != nil || v.Ready != tc.ready {
				t.Fatalf("check: %+v %v", v, e)
			}
			if !tc.ready && !findingCode(v.Findings, tc.code) {
				t.Fatalf("missing specific finding: %+v", v.Findings)
			}
			if r.mutations != 0 {
				t.Fatal("route check modified system")
			}
		})
	}
}

func TestComplexPolicyRoutingRequiresManualResolution(t *testing.T) {
	m, r, c := fixture(t)
	ctx := context.Background()
	r.ipRules = "0: from all lookup local\n1000: from 192.0.2.0/24 lookup 200\n32766: from all lookup main"
	v, e := m.Check(ctx, "gateway", c)
	if e != nil || v.Ready || !findingCode(v.Findings, "complex_policy_route") {
		t.Fatalf("custom routing accepted: %+v %v", v, e)
	}
	if _, e = m.Apply(ctx, "gateway", c); e == nil || r.mutations != 0 {
		t.Fatal("custom route silently changed or accepted")
	}
	r.ipRules = ""
	if _, e = m.Apply(ctx, "gateway", c); e != nil {
		t.Fatal(e)
	}
	r.ipRules = "0: from all lookup local\n9000: from all lookup main suppress_prefixlength 0\n9001: not from all fwmark 0x2024 lookup 2022\n32766: from all lookup main\n32768: from all lookup main"
	v, e = m.Check(ctx, "gateway", c)
	if e != nil || !v.Ready {
		t.Fatalf("own automatic rule range rejected: %+v %v", v, e)
	}
}

// 规则取自 sing-box 1.14.2 和 1.14.10（issue #21）；优先级 1 的表号每次启动随机。
func TestRunningSingBoxPolicyRules(t *testing.T) {
	const running = "0:\tfrom all lookup 255\n1:\tfrom all lookup 3986793517\n9000:\tfrom all fwmark 0x2024 goto 9002\n9001:\tfrom all fwmark 0x2023 lookup 2022\n9002:\tfrom all nop\n32766:\tfrom all lookup 254\n32767:\tfrom all lookup 253\n32768:\tnot from all fwmark 0x2024 lookup 2022"
	const masked = "0:\tfrom all lookup 255\n1:\tfrom all lookup 3986793517\n9000:\tfrom all fwmark 0x2024/0x2025 goto 9002\n9001:\tfrom all fwmark 0x2023 lookup 2022\n9002:\tfrom all nop\n32766:\tfrom all lookup 254\n32767:\tfrom all lookup 253\n32768:\tnot from all fwmark 0x2024/0x2025 lookup 2022"
	const owned4 = `[{"type":"local","dst":"127.0.0.1","dev":"eth0","scope":"host","flags":[]}]`
	const owned6 = `[{"type":"local","dst":"::1","dev":"eth0","metric":1024,"flags":[],"pref":"medium"}]`
	cases := []struct {
		name, rules, table4, extra string
		ready                      bool
	}{
		{name: "running", rules: running, table4: owned4, ready: true},
		{name: "running_masked", rules: masked, table4: owned4, ready: true},
		{name: "empty_table", rules: running, table4: `[]`, ready: true},
		{name: "orphan_after_crash", rules: running + "\n1:\tfrom all lookup 12345", table4: owned4, ready: true},
		{name: "foreign_route", rules: running, table4: `[{"type":"local","dst":"127.0.0.1","dev":"eth0"},{"dst":"default","gateway":"192.0.2.9","dev":"eth0"}]`, extra: "1: from all lookup 3986793517"},
		{name: "foreign_local", rules: running, table4: `[{"type":"local","dst":"192.0.2.9","dev":"eth0"}]`, extra: "1: from all lookup 3986793517"},
		{name: "selector_at_priority_1", rules: running + "\n1:\tfrom 192.0.2.7 lookup 3986793517", table4: owned4, extra: "1: from 192.0.2.7 lookup 3986793517"},
		{name: "main_at_priority_1", rules: running + "\n1:\tfrom all lookup 254", table4: owned4, extra: "1: from all lookup 254"},
		{name: "foreign_fallback_mark", rules: running + "\n32768:\tnot from all fwmark 0x99 lookup 2022", table4: owned4, extra: "32768: not from all fwmark 0x99 lookup 2022"},
		{name: "foreign_masked_mark", rules: masked + "\n32768:\tnot from all fwmark 0x99/0xff lookup 2022", table4: owned4, extra: "32768: not from all fwmark 0x99/0xff lookup 2022"},
		{name: "partial_fallback_mask", rules: masked + "\n32768:\tnot from all fwmark 0x2024/0x2000 lookup 2022", table4: owned4, extra: "32768: not from all fwmark 0x2024/0x2000 lookup 2022"},
		{name: "masked_foreign_table", rules: masked + "\n32768:\tnot from all fwmark 0x2024/0x2025 lookup 200", table4: owned4, extra: "32768: not from all fwmark 0x2024/0x2025 lookup 200"},
		{name: "foreign_rule", rules: running + "\n1000:\tfrom 192.0.2.0/24 lookup 200", table4: owned4, extra: "1000: from 192.0.2.0/24 lookup 200"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, r, c := fixture(t)
			ctx := context.Background()
			r.policyTables = map[string]string{"-4 3986793517": tc.table4, "-6 3986793517": owned6}
			r.ipRules = tc.rules
			// 尚无归属记录时，同样的规则属于其他实例。
			if v, e := m.Check(ctx, "gateway", c); e != nil || v.Ready || !findingCode(v.Findings, "complex_policy_route") {
				t.Fatalf("unowned rules accepted: %+v %v", v.Findings, e)
			}
			r.ipRules = ""
			if _, e := m.Apply(ctx, "gateway", c); e != nil {
				t.Fatal(e)
			}
			r.ipRules = tc.rules
			before := r.mutations
			v, e := m.Check(ctx, "gateway", c)
			if e != nil || v.Ready != tc.ready {
				t.Fatalf("check: %+v %v", v.Findings, e)
			}
			if !tc.ready {
				found := false
				for _, f := range v.Findings {
					if f.Code != "complex_policy_route" || !strings.Contains(f.Message, tc.extra) {
						t.Fatalf("unexpected finding: %+v", f)
					}
					found = found || strings.Contains(f.Message, "IPv4 规则："+tc.extra)
				}
				if !found {
					t.Fatalf("rule text missing: %+v", v.Findings)
				}
			}
			if r.mutations != before {
				t.Fatal("check modified system")
			}
		})
	}
}

func TestIPv6ProxyNeedsReadyLANPrefix(t *testing.T) {
	cases := []struct {
		name, addresses string
		ready           bool
	}{
		{"missing", `[{"addr_info":[{"local":"192.0.2.142","prefixlen":24}]}]`, false},
		{"link_local_only", `[{"addr_info":[{"local":"192.0.2.142"},{"local":"fe80::142","prefixlen":64}]}]`, false},
		{"other_prefix", `[{"addr_info":[{"local":"192.0.2.142"},{"local":"fd01::142","prefixlen":64}]}]`, false},
		{"ready", `[{"addr_info":[{"local":"192.0.2.142"},{"local":"fd00::142","prefixlen":64}]}]`, true},
		{"tentative", `[{"addr_info":[{"local":"192.0.2.142"},{"local":"fd00::142","prefixlen":64,"tentative":true}]}]`, false},
		{"dad_failed", `[{"addr_info":[{"local":"192.0.2.142"},{"local":"fd00::142","prefixlen":64,"dadfailed":true}]}]`, false},
		{"expired_preferred", `[{"addr_info":[{"local":"192.0.2.142"},{"local":"fd00::142","prefixlen":64,"preferred_life_time":0}]}]`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, r, c := fixture(t)
			c.IPv6Mode = "proxy"
			c.LANCIDRs = append(c.LANCIDRs, "fd00::/64")
			r.addresses = tc.addresses
			v, e := m.Check(context.Background(), "gateway", c)
			if e != nil || v.Ready != tc.ready {
				t.Fatalf("IPv6 check: %+v %v", v, e)
			}
			if !tc.ready && !findingCode(v.Findings, "lan_ipv6_prefix") {
				t.Fatal("missing IPv6 prefix finding")
			}
			if r.mutations != 0 {
				t.Fatal("prefix check changed system")
			}
		})
	}
}
