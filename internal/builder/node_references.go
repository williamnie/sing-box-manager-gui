package builder

import (
	"fmt"
	"slices"
	"strings"
)

// MissingImportedOutbounds 的索引始终对应原始导入列表，不包含管理器生成的前置规则。
type MissingImportedOutbounds []missingImportedOutbound

type missingImportedOutbound struct {
	Index    int
	Tag      string
	RuleSets []string
}

func (missing MissingImportedOutbounds) Error() string {
	locations := make([]string, 0, len(missing))
	for _, ref := range missing {
		label := fmt.Sprintf("导入规则第 %d 条", ref.Index+1)
		if len(ref.RuleSets) != 0 {
			label += "（" + strings.Join(ref.RuleSets, "、") + "）"
		}
		locations = append(locations, label+" → "+ref.Tag)
	}
	return "出站不存在，请修改以下引用：" + strings.Join(locations, "；")
}

func (missing MissingImportedOutbounds) HasRule(index int) bool {
	return slices.ContainsFunc(missing, func(ref missingImportedOutbound) bool { return ref.Index == index })
}

// 删除后动态生成的组会自动缩减。显式选定的成员、默认节点以及 DNS 和下载出口
// 也要检查，避免组仍然有效或内核未安装时静默丢失这些引用。
func (b *ConfigBuilder) validateRemovedNodes(c *SingBoxConfig) error {
	removed := map[string]bool{}
	for _, n := range b.removedNodes {
		removed[n.Tag] = true
	}
	for _, o := range c.Outbounds {
		tag, _ := o["tag"].(string)
		delete(removed, tag)
	}
	if len(removed) == 0 {
		return nil
	}
	if p := b.settings.ProxyPlan; p != nil && removed[p.DefaultNode] {
		return fmt.Errorf("请先修改代理方案的默认节点 %s", p.DefaultNode)
	}
	for _, f := range b.filters {
		if !f.Enabled || f.NodeTags == nil {
			continue
		}
		for _, n := range b.removedNodes {
			if removed[n.Tag] && b.matchFilter(n, f) {
				return fmt.Errorf("请先在过滤器 %s 的已选节点中移除 %s", f.Name, n.Tag)
			}
		}
	}
	for _, set := range c.Route.RuleSet {
		if tag, _ := set.Raw["download_detour"].(string); removed[tag] {
			return fmt.Errorf("请先修改规则集 %s 的下载出站 %s", set.Raw["tag"], tag)
		}
	}
	servers, _ := c.DNS.Raw["servers"].([]any)
	for _, item := range servers {
		server, _ := item.(map[string]any)
		if tag, _ := server["detour"].(string); removed[tag] {
			return fmt.Errorf("请先修改导入 DNS 服务器 %s 的出站 %s", server["tag"], tag)
		}
	}
	// 构建结果会在导入规则前插入管理器 DNS 规则，提示序号要按导入来源计算。
	policy := b.settings.ImportedPolicy
	if policy == nil || b.dnsBypass() {
		return nil
	}
	rules, _ := policy.DNS["rules"].([]any)
	for i, rule := range rules {
		if tag := removedDNSMatch(rule, removed); tag != "" {
			return fmt.Errorf("请先修改导入 DNS 匹配规则第 %d 条的出站 %s", i+1, tag)
		}
	}
	return nil
}

// DNS outbound 是匹配条件，在逻辑规则中也可以出现在子条件里。
func removedDNSMatch(value any, removed map[string]bool) string {
	rule, _ := value.(map[string]any)
	for _, tag := range stringsFrom(rule["outbound"]) {
		if tag != "any" && removed[tag] {
			return tag
		}
	}
	children, _ := rule["rules"].([]any)
	for _, child := range children {
		if tag := removedDNSMatch(child, removed); tag != "" {
			return tag
		}
	}
	return ""
}
