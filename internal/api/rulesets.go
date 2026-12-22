package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/xiaobei/singbox-manager/internal/gateway"
	"github.com/xiaobei/singbox-manager/internal/logger"
)

const (
	ruleSetProbeTimeout = 5 * time.Second
	ruleSetCheckTimeout = 8 * time.Second
	ruleSetProbeWorkers = 8
)

type remoteRuleSet struct {
	Tag    string `json:"tag"`
	Type   string `json:"type"`
	URL    string `json:"url"`
	Detour string `json:"download_detour"`
}

// ruleSetReport 区分确定会让内核启动失败的缺失，与不足以阻止应用的疑似问题。
type ruleSetReport struct{ Missing, Warnings []string }

func (r ruleSetReport) err() error {
	if len(r.Missing) == 0 {
		return nil
	}
	return errors.New("以下规则集文件不存在，未应用配置；请修正或停用引用它们的规则，或检查规则集下载地址：\n" + strings.Join(r.Missing, "\n"))
}

func remoteRuleSets(raw []byte) []remoteRuleSet {
	var config struct {
		Route struct {
			RuleSets []remoteRuleSet `json:"rule_set"`
		} `json:"route"`
	}
	if json.Unmarshal(raw, &config) != nil {
		return nil
	}
	sets := []remoteRuleSet{}
	for _, set := range config.Route.RuleSets {
		if set.Type == "remote" && set.URL != "" {
			sets = append(sets, set)
		}
	}
	return sets
}

// probeRuleSet 直连请求规则集，只看状态码；使用 GET 是因为部分镜像不支持 HEAD。
func probeRuleSet(ctx context.Context, address string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, err
	}
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	resp, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil {
		return 0, err
	}
	resp.Body.Close()
	return resp.StatusCode, nil
}

// checkRuleSets 补足 sing-box check 不下载远程规则集的缺口。
// 已应用的规则集可能仍在内核缓存中，上游删除后不能因此阻止应用或开机启动，故只警告；
// newOnly 时直接跳过它们，避免日常应用重复访问网络。
func (s *Server) checkRuleSets(ctx context.Context, candidate []byte, newOnly bool) ruleSetReport {
	applied := map[string]bool{}
	if raw, _, err := s.readAppliedConfig(); err == nil {
		for _, set := range remoteRuleSets(raw) {
			applied[set.Tag+"\n"+set.URL] = true
		}
	}
	sets := []remoteRuleSet{}
	for _, set := range remoteRuleSets(candidate) {
		if !newOnly || !applied[set.Tag+"\n"+set.URL] {
			sets = append(sets, set)
		}
	}
	type outcome struct {
		status int
		err    error
	}
	outcomes := make([]outcome, len(sets))
	ctx, cancel := context.WithTimeout(ctx, ruleSetCheckTimeout)
	defer cancel()
	slots := make(chan struct{}, ruleSetProbeWorkers)
	var wg sync.WaitGroup
	for i, set := range sets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			probeCtx, cancel := context.WithTimeout(ctx, ruleSetProbeTimeout)
			defer cancel()
			outcomes[i].status, outcomes[i].err = s.probeRuleSet(probeCtx, set.URL)
		}()
	}
	wg.Wait()

	var report ruleSetReport
	for i, set := range sets {
		result, address := outcomes[i], displayURL(set.URL)
		switch {
		case result.err != nil:
			// url.Error 含完整地址，可能带凭据，只保留内层原因。
			cause := result.err
			var urlErr *url.Error
			if errors.As(cause, &urlErr) {
				cause = urlErr.Err
			}
			report.Warnings = append(report.Warnings, fmt.Sprintf("无法确认规则集 %s 是否存在（%s）： %s", set.Tag, logger.Redact(cause.Error()), address))
		case result.status == http.StatusNotFound || result.status == http.StatusGone:
			line := fmt.Sprintf("%s（HTTP %d）： %s", set.Tag, result.status, address)
			if applied[set.Tag+"\n"+set.URL] {
				report.Warnings = append(report.Warnings, "已应用的规则集在下载地址上不存在，内核缓存失效后将无法启动： "+line)
			} else if set.Detour != "DIRECT" {
				// 内核经其他出站下载，直连结果不能作为拦截依据。
				report.Warnings = append(report.Warnings, "直连检查时规则集不存在，内核将经其他出站下载： "+line)
			} else {
				report.Missing = append(report.Missing, line)
			}
		case result.status != http.StatusOK:
			report.Warnings = append(report.Warnings, fmt.Sprintf("规则集 %s 的下载地址返回 HTTP %d： %s", set.Tag, result.status, address))
		}
	}
	return report
}

// requireRuleSets 在写入配置和重启内核之前拦截新增的缺失规则集。
func (s *Server) requireRuleSets(ctx context.Context, candidate []byte) error {
	report := s.checkRuleSets(ctx, candidate, true)
	for _, warning := range report.Warnings {
		logger.Printf("规则集检查: %s", warning)
	}
	return report.err()
}

func (r ruleSetReport) addTo(result *gateway.CheckResult) {
	for _, line := range r.Missing {
		result.Ready = false
		result.Findings = append(result.Findings, gateway.Finding{Severity: "error", Code: "ruleset_missing", Message: "规则集文件不存在，应用后内核将无法启动： " + line})
	}
	for _, line := range r.Warnings {
		result.Findings = append(result.Findings, gateway.Finding{Severity: "warning", Code: "ruleset_unverified", Message: line})
	}
}

// displayURL 去掉可能携带凭据的用户信息、查询参数和片段。
func displayURL(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return "（地址无效）"
	}
	u.User, u.RawQuery, u.Fragment = nil, "", ""
	return u.String()
}
