package gateway

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestSecurityCenterVersionCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0", "1.0.0", 0},
		{"3.0.2-0ubuntu1.10", "3.0.2-0ubuntu1.18", -1},
		{"3.0.2-0ubuntu1.18", "3.0.2-0ubuntu1.10", 1},
		{"1:9.8p1-1", "8.9p1-3", 1},
		{"1:8.9p1-3ubuntu0.6", "1:9.8p1-1", -1},
		{"3.0.0~rc1", "3.0.0", -1},
		{"3.1.4-r2", "3.1.4-r5", -1},
	}
	for _, tc := range cases {
		if got := comparePkgVersion(tc.a, tc.b); got != tc.want {
			t.Fatalf("comparePkgVersion(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
	// Verify official CVSS v3.1 Base Score calculation prevents inflating AC:H / medium vulns to critical
	if score, ok := computeCVSS3BaseScore("CVSS:3.1/AV:N/AC:H/PR:N/UI:N/S:U/C:H/I:H/A:N"); !ok || cvssToSeverity(score) != "high" {
		t.Fatalf("expected CVSS 7.4 high for CVE-2017-3204 vector, got score=%.1f ok=%v", score, ok)
	}
	if score, ok := computeCVSS3BaseScore("CVSS:3.1/AV:N/AC:L/PR:N/UI:N/S:U/C:H/I:H/A:H"); !ok || cvssToSeverity(score) != "critical" {
		t.Fatalf("expected CVSS 9.8 critical, got score=%.1f ok=%v", score, ok)
	}
	if sev := classifyOSVSeverity(nil, "medium"); sev != "medium" {
		t.Fatalf("expected distro priority medium, got %s", sev)
	}

	// Verify version-qualified OSV ecosystem mapping
	ecoCases := []struct {
		id, ver, pretty, want string
	}{
		{"ubuntu", "22.04", "Ubuntu 22.04.4 LTS", "Ubuntu:22.04:LTS"},
		{"ubuntu", "24.04", "Ubuntu 24.04.2 LTS", "Ubuntu:24.04:LTS"},
		{"ubuntu", "23.10", "Ubuntu 23.10", "Ubuntu:23.10"},
		{"debian", "12", "Debian GNU/Linux 12 (bookworm)", "Debian:12"},
		{"alpine", "3.19.1", "Alpine Linux v3.19", "Alpine:v3.19"},
		{"rocky", "9.3", "Rocky Linux 9.3", "Rocky Linux:9"},
		{"almalinux", "8.9", "AlmaLinux 8.9", "AlmaLinux:8"},
	}
	for _, tc := range ecoCases {
		if got := osvEcosystemForDistro(tc.id, tc.ver, tc.pretty); got != tc.want {
			t.Fatalf("osvEcosystemForDistro(%q,%q,%q) = %q, want %q", tc.id, tc.ver, tc.pretty, got, tc.want)
		}
	}

	// Verify cross-release OSV isolation: Ubuntu:18.04:LTS entry must NOT affect Ubuntu:22.04:LTS
	var rawCross osvRawVuln
	_ = json.Unmarshal([]byte(`{
		"id": "UBUNTU-CVE-2018-1000021",
		"summary": "git client RCE in <=2.15.1",
		"affected": [
			{"package": {"name": "git", "ecosystem": "Ubuntu:18.04:LTS"}, "ranges": [{"type": "ECOSYSTEM", "events": [{"introduced": "0"}, {"fixed": "1:2.17.1-1ubuntu0.1"}]}]}
		]
	}`), &rawCross)
	parsedCross := parseOSVRawVuln(rawCross, "git", "Ubuntu:22.04:LTS")
	if !parsedCross.NotAffectedForEco {
		t.Fatalf("expected Ubuntu:18.04:LTS-only advisory to be marked NotAffectedForEco for Ubuntu:22.04:LTS")
	}

	// Verify multi-release OSV extracts exact release's fixed version
	var rawMulti osvRawVuln
	_ = json.Unmarshal([]byte(`{
		"id": "UBUNTU-CVE-2024-9999",
		"summary": "multi-release pkg vuln",
		"affected": [
			{"package": {"name": "git", "ecosystem": "Ubuntu:20.04:LTS"}, "ranges": [{"type": "ECOSYSTEM", "events": [{"introduced": "0"}, {"fixed": "1:2.25.1-1ubuntu3.12"}]}]},
			{"package": {"name": "git", "ecosystem": "Ubuntu:22.04:LTS"}, "ranges": [{"type": "ECOSYSTEM", "events": [{"introduced": "0"}, {"fixed": "1:2.34.1-1ubuntu1.21"}]}]}
		]
	}`), &rawMulti)
	parsedMulti := parseOSVRawVuln(rawMulti, "git", "Ubuntu:22.04:LTS")
	if parsedMulti.NotAffectedForEco || parsedMulti.FixedVersion != "1:2.34.1-1ubuntu1.21" {
		t.Fatalf("expected exact Ubuntu:22.04:LTS fixed version 1:2.34.1-1ubuntu1.21, got %+v", parsedMulti)
	}

	// Verify concurrency normalization bounds (default 4, max 20)
	if normalizeSecurityConcurrency(0) != 4 || normalizeSecurityConcurrency(-2) != 4 || normalizeSecurityConcurrency(6) != 6 || normalizeSecurityConcurrency(99) != 20 {
		t.Fatalf("unexpected concurrency normalization")
	}
}

func TestSecurityCenterFeedsInspectionAIAndConfirmedRemediation(t *testing.T) {
	f := newWebFixture(t)

	// 1. Unauthenticated must fail with 401
	res := f.request(t, "GET", "/api/security-center/overview", nil, nil)
	if res.StatusCode != 401 {
		t.Fatalf("expected 401 unauthenticated, got %d", res.StatusCode)
	}

	// 2. Non-admin account must fail with 403 on all security center endpoints
	_, err := f.store.saveAccount(context.Background(), "", accountInput{
		Username: "operator1",
		Password: "operator1-fictional-pass-99",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("create operator account: %v", err)
	}
	res = f.request(t, "POST", "/api/login", map[string]string{
		"username": "operator1",
		"password": "operator1-fictional-pass-99",
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("operator1 login failed: %d", res.StatusCode)
	}
	for _, c := range res.Cookies() {
		if c.Name == cookieName {
			f.cookie = c
		}
	}
	for _, ep := range []struct {
		method string
		path   string
	}{
		{"GET", "/api/security-center/overview"},
		{"GET", "/api/security-center/sources"},
		{"GET", "/api/security-center/findings"},
		{"POST", "/api/security-center/inspect"},
	} {
		r := f.request(t, ep.method, ep.path, nil, nil)
		if r.StatusCode != 403 {
			t.Fatalf("expected 403 for non-admin on %s %s, got %d", ep.method, ep.path, r.StatusCode)
		}
	}

	// Switch to administrator session
	f.cookie = nil
	f.login(t)

	// 3. Start local mock OSV, CISA KEV, Custom URL feed, and AI LLM servers
	mockFeeds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/osv/v1/querybatch":
			var req struct {
				Queries []osvQueryItem `json:"queries"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			type batchRes struct {
				Vulns []map[string]any `json:"vulns"`
			}
			results := make([]batchRes, len(req.Queries))
			for i, q := range req.Queries {
				if q.Package.Name == "openssh-server" && comparePkgVersion(q.Version, "1:9.8p1-1") < 0 {
					results[i].Vulns = []map[string]any{{"id": "UBUNTU-CVE-2024-6387"}}
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": results})

		case r.URL.Path == "/osv/v1/vulns/UBUNTU-CVE-2024-6387":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":      "UBUNTU-CVE-2024-6387",
				"summary": "OpenSSH server regreSSHion signal race RCE",
				"details": "Signal handler race condition in sshd on glibc Linux systems.",
				"aliases": []string{"CVE-2024-6387"},
				"severity": []map[string]string{
					{"type": "CVSS_V3", "score": "8.1"},
				},
				"affected": []map[string]any{
					{
						"package": map[string]string{"name": "openssh-server", "ecosystem": "Ubuntu"},
						"ranges": []map[string]any{
							{"type": "ECOSYSTEM", "events": []map[string]string{{"introduced": "0"}, {"fixed": "1:9.8p1-1"}}},
						},
					},
				},
			})

		case r.URL.Path == "/cisa/kev.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"vulnerabilities": []map[string]string{
					{
						"cveID":             "CVE-2024-6387",
						"vendorProject":     "OpenBSD",
						"product":           "OpenSSH",
						"vulnerabilityName": "OpenSSH regreSSHion Vulnerability",
						"shortDescription":  "OpenSSH contains a race condition vulnerability.",
						"requiredAction":    "Apply vendor patches immediately.",
						"dateAdded":         "2024-07-01",
						"dueDate":           "2024-07-22",
					},
				},
			})

		case r.URL.Path == "/custom/rules.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"rules": []SecurityCustomRule{
					{
						ID:             "CORP-RULE-SSH-PORT22",
						Title:          "服务器监听标准 22 端口提示",
						Severity:       "low",
						OS:             "linux",
						TargetField:    "ports",
						MatchRegex:     `:22\b`,
						FixExplanation: "确认业务需要监听 22 端口并配合网关来源白名单保护。",
					},
				},
			})

		default:
			w.WriteHeader(404)
		}
	}))
	defer mockFeeds.Close()

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		prompt := ""
		if len(body.Messages) > 0 {
			prompt = body.Messages[len(body.Messages)-1].Content
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(prompt, `"command"`) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]string{
							"role":    "assistant",
							"content": `{"command": "DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y openssh-server", "explanation": "AI 定制：仅升级 openssh-server 至安全补丁版本 1:9.8p1-1"}`,
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{
					"message": map[string]string{
						"role":    "assistant",
						"content": "AI 研判结论：CVE-2024-6387 属于在野利用高危漏洞，当前版本受影响，建议立即确认执行定向升级。",
					},
				},
			},
		})
	}))
	defer mockLLM.Close()

	// Configure builtin AI model for AI triage & remediation generation
	_, err = f.store.saveStoredAISettings(context.Background(), AISettingsInput{
		EngineMode: "builtin",
		Models: []AIModelInput{
			{
				ID:       "sec-mock-model",
				Name:     "Security Mock LLM",
				Protocol: "openai-compat",
				Model:    "gpt-4o-mini",
				APIURL:   mockLLM.URL + "/v1",
				APIKey:   "sk-fictional-test-key",
			},
		},
	})
	if err != nil {
		t.Fatalf("configure mock AI settings: %v", err)
	}

	// 4. Configure built-in OSV & CISA KEV URLs to local mock server, plus add a Custom URL source
	tr := true
	res = f.request(t, "PUT", "/api/security-center/sources/osv", SecuritySourceInput{
		Name:    "OSV.dev 系统包漏洞库",
		Kind:    "osv",
		URL:     mockFeeds.URL + "/osv/v1/querybatch",
		Enabled: &tr,
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("update osv source failed %d: %s", res.StatusCode, b)
	}

	res = f.request(t, "PUT", "/api/security-center/sources/cisa-kev", SecuritySourceInput{
		Name:    "CISA KEV 高危在野利用目录",
		Kind:    "cisa_kev",
		URL:     mockFeeds.URL + "/cisa/kev.json",
		Enabled: &tr,
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("update kev source failed: %d", res.StatusCode)
	}

	// Builtin source cannot be deleted
	if delRes := f.request(t, "DELETE", "/api/security-center/sources/osv", nil, nil); delRes.StatusCode != 400 {
		t.Fatalf("expected 400 deleting builtin source, got %d", delRes.StatusCode)
	}

	// Sync OSV and CISA KEV
	if syncRes := f.request(t, "POST", "/api/security-center/sources/osv/sync", map[string]any{}, nil); syncRes.StatusCode != 200 {
		b, _ := io.ReadAll(syncRes.Body)
		t.Fatalf("sync osv failed %d: %s", syncRes.StatusCode, b)
	}
	syncKEVRes := f.request(t, "POST", "/api/security-center/sources/cisa-kev/sync", map[string]any{}, nil)
	if syncKEVRes.StatusCode != 200 {
		b, _ := io.ReadAll(syncKEVRes.Body)
		t.Fatalf("sync kev failed %d: %s", syncKEVRes.StatusCode, b)
	}

	// Add & sync Custom URL source
	addCustomRes := f.request(t, "POST", "/api/security-center/sources", SecuritySourceInput{
		Name:    "企业内网自定义规则源",
		Kind:    "custom_url",
		URL:     mockFeeds.URL + "/custom/rules.json",
		Enabled: &tr,
	}, nil)
	if addCustomRes.StatusCode != 200 {
		b, _ := io.ReadAll(addCustomRes.Body)
		t.Fatalf("create custom_url source failed %d: %s", addCustomRes.StatusCode, b)
	}
	var createdCustom struct {
		Item SecuritySource `json:"item"`
	}
	_ = json.NewDecoder(addCustomRes.Body).Decode(&createdCustom)
	if syncCustom := f.request(t, "POST", "/api/security-center/sources/"+createdCustom.Item.ID+"/sync", map[string]any{}, nil); syncCustom.StatusCode != 200 {
		b, _ := io.ReadAll(syncCustom.Body)
		t.Fatalf("sync custom_url failed %d: %s", syncCustom.StatusCode, b)
	}

	// 5. Tag target and configure a scheduled policy, then trigger due scheduler run
	targetCfg := f.input
	targetCfg.Tags = []string{"prod-core"}
	if _, err := f.store.PutTarget(context.Background(), targetCfg); err != nil {
		t.Fatalf("tag target: %v", err)
	}

	polRes := f.request(t, "POST", "/api/security-center/policies", SecurityPolicyInput{
		Name:            "生产核心定时巡检",
		Enabled:         true,
		IntervalMinutes: 60,
		IncludeGateway:  true,
		TargetMode:      "tags",
		TargetTags:      []string{"prod-core"},
		TunnelMode:      "none",
		AIAssist:        true,
		AIModelID:       "sec-mock-model",
	}, nil)
	if polRes.StatusCode != 200 {
		b, _ := io.ReadAll(polRes.Body)
		t.Fatalf("create policy failed %d: %s", polRes.StatusCode, b)
	}
	var createdPol struct {
		Item SecurityPolicy `json:"item"`
	}
	_ = json.NewDecoder(polRes.Body).Decode(&createdPol)

	// Force policy next_run_at to past and test CheckDueSecurityPolicies
	past := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	_, err = f.store.db.Exec(`UPDATE security_policies SET next_run_at=? WHERE id=?`, past, createdPol.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.web.CheckDueSecurityPolicies(context.Background())

	// Verify run history & findings
	runsRes := f.request(t, "GET", "/api/security-center/runs", nil, nil)
	var runsPayload struct {
		Items []SecurityRun `json:"items"`
	}
	_ = json.NewDecoder(runsRes.Body).Decode(&runsPayload)
	if len(runsPayload.Items) == 0 || runsPayload.Items[0].TriggerType != "scheduled" || runsPayload.Items[0].AssetCount != 2 {
		t.Fatalf("expected scheduled run scanning gateway + 1 tagged target, got %+v", runsPayload.Items)
	}

	fRes := f.request(t, "GET", "/api/security-center/findings?status=open", nil, nil)
	var fPayload struct {
		Items []SecurityFinding `json:"items"`
	}
	_ = json.NewDecoder(fRes.Body).Decode(&fPayload)

	var osvKEVFinding, sshEmptyPassFinding, opensslSecFinding, customPortFinding *SecurityFinding
	for i := range fPayload.Items {
		item := &fPayload.Items[i]
		switch item.VulnID {
		case "UBUNTU-CVE-2024-6387":
			osvKEVFinding = item
		case "SSH-BASE-EMPTY-PASS":
			sshEmptyPassFinding = item
		case "SEC-UPGRADE-OPENSSL":
			opensslSecFinding = item
		case "CORP-RULE-SSH-PORT22":
			customPortFinding = item
		}
	}
	if osvKEVFinding == nil || !osvKEVFinding.IsKEV || osvKEVFinding.Severity != "critical" {
		t.Fatalf("expected UBUNTU-CVE-2024-6387 promoted to critical CISA KEV finding, got %+v (all=%+v)", osvKEVFinding, fPayload.Items)
	}
	if osvKEVFinding.AIAssessment == "" {
		t.Fatalf("expected policy AIAssist to populate ai_assessment on top KEV finding")
	}
	if sshEmptyPassFinding == nil || opensslSecFinding == nil || customPortFinding == nil {
		t.Fatalf("missing expected findings: emptyPass=%v openssl=%v customPort=%v", sshEmptyPassFinding != nil, opensslSecFinding != nil, customPortFinding != nil)
	}

	// 6. Attempt auto-remediation WITHOUT confirmation -> MUST fail with 400!
	unconfirmed := f.request(t, "POST", "/api/security-center/findings/"+osvKEVFinding.ID+"/remediate", map[string]any{
		"confirmed": false,
	}, nil)
	if unconfirmed.StatusCode != 400 {
		t.Fatalf("expected 400 when confirmed=false, got %d", unconfirmed.StatusCode)
	}

	// 7. Generate AI fix plan, then confirm & execute auto-remediation + post-fix verification!
	planRes := f.request(t, "POST", "/api/security-center/findings/"+osvKEVFinding.ID+"/ai-plan", map[string]any{
		"model_id": "sec-mock-model",
	}, nil)
	if planRes.StatusCode != 200 {
		b, _ := io.ReadAll(planRes.Body)
		t.Fatalf("ai-plan failed %d: %s", planRes.StatusCode, b)
	}
	var planned struct {
		Item SecurityFinding `json:"item"`
	}
	_ = json.NewDecoder(planRes.Body).Decode(&planned)
	if planned.Item.FixKind != "ai_command" || !strings.Contains(planned.Item.FixCommand, "openssh-server") {
		t.Fatalf("unexpected AI planned command: %+v", planned.Item)
	}

	remRes := f.request(t, "POST", "/api/security-center/findings/"+osvKEVFinding.ID+"/remediate", map[string]any{
		"confirmed": true,
		"command":   planned.Item.FixCommand,
	}, nil)
	if remRes.StatusCode != 200 {
		b, _ := io.ReadAll(remRes.Body)
		t.Fatalf("confirmed remediation failed %d: %s", remRes.StatusCode, b)
	}
	var remDone struct {
		Item SecurityFinding `json:"item"`
	}
	_ = json.NewDecoder(remRes.Body).Decode(&remDone)
	if remDone.Item.Status != "fixed" || remDone.Item.VerifiedAt == "" || !strings.Contains(remDone.Item.LastExecOutput, "自动复检通过") {
		t.Fatalf("expected finding status=fixed after remediation & re-verification, got %+v", remDone.Item)
	}

	// 8. Batch confirm & remediate remaining SSH baseline + openssl security upgrade
	batchRes := f.request(t, "POST", "/api/security-center/findings/batch-remediate", map[string]any{
		"confirmed": true,
		"ids":       []string{sshEmptyPassFinding.ID, opensslSecFinding.ID},
	}, nil)
	if batchRes.StatusCode != 200 {
		b, _ := io.ReadAll(batchRes.Body)
		t.Fatalf("batch remediation failed %d: %s", batchRes.StatusCode, b)
	}
	var batchOut struct {
		FixedCount  int `json:"fixed_count"`
		FailedCount int `json:"failed_count"`
	}
	_ = json.NewDecoder(batchRes.Body).Decode(&batchOut)
	if batchOut.FixedCount != 2 || batchOut.FailedCount != 0 {
		t.Fatalf("expected 2 fixed and 0 failed in batch remediation, got %+v", batchOut)
	}
}

func TestSecurityCenterTunnelInspectionAndGatewayRemediation(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// Make target allow unrestricted public sources to trigger GW-BASE-OPEN-SOURCES
	openTarget := f.input
	openTarget.SourceMode = "custom"
	openTarget.AllowedSources = []string{"0.0.0.0/0"}
	if _, err := f.store.PutTarget(context.Background(), openTarget); err != nil {
		t.Fatalf("update open target: %v", err)
	}

	// Create and connect a real Reverse Tunnel Agent with built-in SSH enabled
	tun, tok := createTestTunnel(t, f, "内网反连节点-SecTest")
	startTestTunnelAgent(t, f, tun.ID, TunnelAgentConfig{
		Token:     tok,
		EnableSSH: true,
		SSHShell:  "/bin/sh",
	})

	// Disable external OSV/KEV for isolated offline tunnel+gateway scan, add an inline custom_json rule matching kernel
	fa, tr := false, true
	_ = f.request(t, "PUT", "/api/security-center/sources/osv", SecuritySourceInput{Name: "OSV", Kind: "osv", Enabled: &fa}, nil)
	_ = f.request(t, "PUT", "/api/security-center/sources/cisa-kev", SecuritySourceInput{Name: "KEV", Kind: "cisa_kev", Enabled: &fa}, nil)

	markerFile := t.TempDir() + "/sec_marker_fixed"
	addRuleRes := f.request(t, "POST", "/api/security-center/sources", SecuritySourceInput{
		Name:    "内联反连主机检测规则",
		Kind:    "custom_json",
		Enabled: &tr,
		Rules: []SecurityCustomRule{
			{
				ID:             "TUNNEL-KERNEL-CHECK",
				CVE:            "CVE-2025-9999",
				Title:          "反连通道 Linux 内核配置核查项",
				Severity:       "high",
				OS:             "linux",
				TargetField:    "kernel",
				MatchRegex:     `[0-9]+\.[0-9]+`,
				FixCommand:     "touch " + markerFile,
				FixExplanation: "在反连节点写入标记文件演示 SSH 修复通道连通。",
			},
		},
	}, nil)
	if addRuleRes.StatusCode != 200 {
		b, _ := io.ReadAll(addRuleRes.Body)
		t.Fatalf("add custom_json source failed %d: %s", addRuleRes.StatusCode, b)
	}

	// Run ad-hoc inspection covering Gateway + Reverse Tunnel only
	inspRes := f.request(t, "POST", "/api/security-center/inspect", map[string]any{
		"include_gateway": true,
		"target_mode":     "none",
		"tunnel_mode":     "ids",
		"tunnel_ids":      []string{tun.ID},
	}, nil)
	if inspRes.StatusCode != 200 {
		b, _ := io.ReadAll(inspRes.Body)
		t.Fatalf("inspect gateway + tunnel failed %d: %s", inspRes.StatusCode, b)
	}

	// Verify findings on both gateway and tunnel
	listRes := f.request(t, "GET", "/api/security-center/findings?status=open", nil, nil)
	var listOut struct {
		Items []SecurityFinding `json:"items"`
	}
	_ = json.NewDecoder(listRes.Body).Decode(&listOut)

	var gwOpenSources, tunFinding *SecurityFinding
	for i := range listOut.Items {
		it := &listOut.Items[i]
		if it.AssetType == "gateway" && it.VulnID == "GW-BASE-OPEN-SOURCES" {
			gwOpenSources = it
		}
		if it.AssetType == "tunnel" && it.AssetID == tun.ID && it.VulnID == "TUNNEL-KERNEL-CHECK" {
			tunFinding = it
		}
	}
	if gwOpenSources == nil {
		t.Fatalf("expected GW-BASE-OPEN-SOURCES finding, got %+v", listOut.Items)
	}
	if tunFinding == nil {
		t.Fatalf("expected TUNNEL-KERNEL-CHECK finding on reverse tunnel, got %+v", listOut.Items)
	}

	// Confirm & auto-remediate GW-BASE-OPEN-SOURCES -> should tighten target to private mode and pass re-verification!
	remGW := f.request(t, "POST", "/api/security-center/findings/"+gwOpenSources.ID+"/remediate", map[string]any{
		"confirmed": true,
	}, nil)
	if remGW.StatusCode != 200 {
		b, _ := io.ReadAll(remGW.Body)
		t.Fatalf("gateway remediation failed %d: %s", remGW.StatusCode, b)
	}
	var remGWOut struct {
		Item SecurityFinding `json:"item"`
	}
	_ = json.NewDecoder(remGW.Body).Decode(&remGWOut)
	if remGWOut.Item.Status != "fixed" {
		t.Fatalf("expected GW-BASE-OPEN-SOURCES fixed after remediation, got %+v", remGWOut.Item)
	}
	updatedTarget, err := f.store.Get(context.Background(), openTarget.ID)
	if err != nil || updatedTarget.SourceMode != "private" {
		t.Fatalf("expected target tightened to SourceMode=private, got %+v (err=%v)", updatedTarget, err)
	}
}

type capturedSMTPMessage struct {
	AuthOK   bool
	MailFrom string
	RcptTo   []string
	Data     string
}

type localMockSMTPServer struct {
	host        string
	port        int
	implicitTLS bool
	wantUser    string
	wantPass    string
	ln          net.Listener
	tlsCfg      *tls.Config
	mu          sync.Mutex
	messages    []capturedSMTPMessage
}

func startLocalMockSMTPServer(t *testing.T, implicitTLS bool, wantUser, wantPass string) *localMockSMTPServer {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ecdsa key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatalf("create self-signed cert: %v", err)
	}
	tlsCfg := &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
		MinVersion:   tls.VersionTLS12,
	}

	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock smtp: %v", err)
	}
	ln := rawLn
	if implicitTLS {
		ln = tls.NewListener(rawLn, tlsCfg)
	}
	addr := rawLn.Addr().(*net.TCPAddr)
	srv := &localMockSMTPServer{
		host:        "127.0.0.1",
		port:        addr.Port,
		implicitTLS: implicitTLS,
		wantUser:    wantUser,
		wantPass:    wantPass,
		ln:          ln,
		tlsCfg:      tlsCfg,
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go srv.handleConn(conn)
		}
	}()
	return srv
}

func (s *localMockSMTPServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

func (s *localMockSMTPServer) last() capturedSMTPMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.messages[len(s.messages)-1]
}

func (s *localMockSMTPServer) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	inTLS := s.implicitTLS
	reader := bufio.NewReader(conn)
	writeLine := func(line string) {
		_, _ = io.WriteString(conn, line+"\r\n")
	}

	writeLine("220 127.0.0.1 ESMTP MockSSHGateway")
	var msg capturedSMTPMessage
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(trimmed)

		switch {
		case strings.HasPrefix(upper, "EHLO "), strings.HasPrefix(upper, "HELO "):
			if !inTLS {
				writeLine("250-127.0.0.1")
				writeLine("250-STARTTLS")
				writeLine("250 AUTH PLAIN LOGIN")
			} else {
				writeLine("250-127.0.0.1")
				writeLine("250 AUTH PLAIN LOGIN")
			}
		case upper == "STARTTLS":
			writeLine("220 Ready to start TLS")
			tlsConn := tls.Server(conn, s.tlsCfg)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = tlsConn
			inTLS = true
			reader = bufio.NewReader(conn)
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			parts := strings.Fields(trimmed)
			var b64 string
			if len(parts) >= 3 {
				b64 = parts[2]
			} else {
				writeLine("334 ")
				next, rErr := reader.ReadString('\n')
				if rErr != nil {
					return
				}
				b64 = strings.TrimSpace(next)
			}
			raw, decErr := base64.StdEncoding.DecodeString(b64)
			expected := "\x00" + s.wantUser + "\x00" + s.wantPass
			if decErr != nil || string(raw) != expected {
				writeLine("535 Authentication credentials invalid")
				continue
			}
			msg.AuthOK = true
			writeLine("235 2.7.0 Authentication successful")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			msg.MailFrom = strings.TrimSpace(trimmed[len("MAIL FROM:"):])
			writeLine("250 2.1.0 Ok")
		case strings.HasPrefix(upper, "RCPT TO:"):
			msg.RcptTo = append(msg.RcptTo, strings.TrimSpace(trimmed[len("RCPT TO:"):]))
			writeLine("250 2.1.5 Ok")
		case upper == "DATA":
			writeLine("354 End data with <CR><LF>.<CR><LF>")
			var buf strings.Builder
			for {
				dline, dErr := reader.ReadString('\n')
				if dErr != nil {
					return
				}
				if dline == ".\r\n" || dline == ".\n" {
					break
				}
				buf.WriteString(dline)
			}
			msg.Data = buf.String()
			s.mu.Lock()
			s.messages = append(s.messages, msg)
			s.mu.Unlock()
			writeLine("250 2.0.0 Queued")
		case upper == "QUIT":
			writeLine("221 2.0.0 Bye")
			return
		default:
			writeLine("250 Ok")
		}
	}
}

func TestSecurityCenterNotificationsWebhookSMTPAndStateChangeDedup(t *testing.T) {
	f := newWebFixture(t)

	// Non-admin check on notification endpoints
	_, err := f.store.saveAccount(context.Background(), "", accountInput{
		Username: "sec_nonadmin",
		Password: "sec_nonadmin_fictional_88",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("create non-admin: %v", err)
	}
	loginRes := f.request(t, "POST", "/api/login", map[string]string{
		"username": "sec_nonadmin",
		"password": "sec_nonadmin_fictional_88",
	}, nil)
	for _, c := range loginRes.Cookies() {
		if c.Name == cookieName {
			f.cookie = c
		}
	}
	for _, ep := range []struct{ method, path string }{
		{"GET", "/api/security-center/notifications"},
		{"PUT", "/api/security-center/notifications"},
		{"POST", "/api/security-center/notifications/test"},
	} {
		if r := f.request(t, ep.method, ep.path, nil, nil); r.StatusCode != 403 {
			t.Fatalf("expected 403 for non-admin on %s %s, got %d", ep.method, ep.path, r.StatusCode)
		}
	}

	// Switch to administrator
	f.cookie = nil
	f.login(t)

	const webhookSecret = "whsec-fictional-hmac-9911"
	const smtpUser = "alert@example.test"
	const smtpPass = "smtp-fictional-token-7722"

	var whMu sync.Mutex
	var whEvents []string
	var whBodies [][]byte

	mockWebhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		sig := r.Header.Get("X-SSH-Gateway-Signature")
		mac := hmac.New(sha256.New, []byte(webhookSecret))
		_, _ = mac.Write(body)
		wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		if sig != wantSig {
			http.Error(w, "invalid signature", http.StatusUnauthorized)
			return
		}
		whMu.Lock()
		whEvents = append(whEvents, r.Header.Get("X-SSH-Gateway-Event"))
		whBodies = append(whBodies, body)
		whMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer mockWebhook.Close()

	// Test both 465 Implicit TLS and 587 STARTTLS
	smtpImplicit := startLocalMockSMTPServer(t, true, smtpUser, smtpPass)
	smtpStartTLS := startLocalMockSMTPServer(t, false, smtpUser, smtpPass)

	// 1. Test 465 Implicit TLS via draft test endpoint
	testImplicitRes := f.request(t, "POST", "/api/security-center/notifications/test", map[string]any{
		"channel": "smtp",
		"settings": SecurityNotificationSettingsInput{
			Triggers: SecurityNotifyTriggers{OnNewCriticalHigh: true, OnInspectFailed: true, DedupMode: "state_change"},
			SMTP: SecuritySMTPConfigInput{
				Enabled:            true,
				Host:               smtpImplicit.host,
				Port:               smtpImplicit.port,
				TLSMode:            "implicit_tls",
				InsecureSkipVerify: true,
				Username:           smtpUser,
				Password:           smtpPass,
				From:               "SSH Gateway <alert@example.test>",
				To:                 []string{"secops@example.test"},
				SubjectPrefix:      "[SSH Gateway Security]",
			},
		},
	}, nil)
	if testImplicitRes.StatusCode != 200 {
		b, _ := io.ReadAll(testImplicitRes.Body)
		t.Fatalf("implicit TLS test failed %d: %s", testImplicitRes.StatusCode, b)
	}
	if smtpImplicit.count() != 1 || !smtpImplicit.last().AuthOK {
		t.Fatalf("expected 1 authenticated implicit TLS email, got count=%d", smtpImplicit.count())
	}

	// 2. Save full notification config (Custom signed Webhook + 587 STARTTLS SMTP)
	saveRes := f.request(t, "PUT", "/api/security-center/notifications", SecurityNotificationSettingsInput{
		Triggers: SecurityNotifyTriggers{
			OnNewCriticalHigh: true,
			OnAnyNewRisk:      false,
			OnInspectFailed:   true,
			OnRemediationDone: true,
			DedupMode:         "state_change",
		},
		Webhook: SecurityWebhookConfigInput{
			Enabled:  true,
			Provider: "custom",
			URL:      mockWebhook.URL + "/hook?token=secret-bot-key",
			Secret:   webhookSecret,
		},
		SMTP: SecuritySMTPConfigInput{
			Enabled:            true,
			Host:               smtpStartTLS.host,
			Port:               smtpStartTLS.port,
			TLSMode:            "starttls",
			InsecureSkipVerify: true,
			Username:           smtpUser,
			Password:           smtpPass,
			From:               "SSH Gateway <alert@example.test>",
			To:                 []string{"secops@example.test", "oncall@example.test"},
			SubjectPrefix:      "[SSH Gateway Security]",
		},
	}, nil)
	if saveRes.StatusCode != 200 {
		b, _ := io.ReadAll(saveRes.Body)
		t.Fatalf("save notification config failed %d: %s", saveRes.StatusCode, b)
	}

	// Verify secrets AND webhook URL are encrypted at rest in SQLite settings table and secrets are never exposed via GET
	var rawStored string
	if err := f.store.db.QueryRow(`SELECT value FROM settings WHERE name=?`, securityNotifySettingsKey).Scan(&rawStored); err != nil {
		t.Fatalf("query stored notification settings: %v", err)
	}
	for _, sensitive := range []string{webhookSecret, smtpPass, "secret-bot-key"} {
		if strings.Contains(rawStored, sensitive) {
			t.Fatalf("sensitive string %q leaked in plaintext SQLite settings: %s", sensitive, rawStored)
		}
	}
	getCfgRes := f.request(t, "GET", "/api/security-center/notifications", nil, nil)
	getCfgBytes, _ := io.ReadAll(getCfgRes.Body)
	if strings.Contains(string(getCfgBytes), webhookSecret) || strings.Contains(string(getCfgBytes), smtpPass) {
		t.Fatalf("GET notifications leaked secret/password: %s", getCfgBytes)
	}
	var getCfgOut struct {
		Settings SecurityNotificationSettingsView `json:"settings"`
	}
	_ = json.Unmarshal(getCfgBytes, &getCfgOut)
	if !getCfgOut.Settings.Webhook.HasSecret || !getCfgOut.Settings.SMTP.HasPassword {
		t.Fatalf("expected HasSecret=true and HasPassword=true, got %+v", getCfgOut.Settings)
	}

	// 3. Verify threshold filtering + state_change deduplication:
	// First run gateway-only (which only has medium GW-BASE-MASTER-PWD) -> OnNewCriticalHigh=true, OnAnyNewRisk=false -> MUST send 0 alerts!
	fa, tr := false, true
	_ = f.request(t, "PUT", "/api/security-center/sources/osv", SecuritySourceInput{Name: "OSV", Kind: "osv", Enabled: &fa}, nil)
	_ = f.request(t, "PUT", "/api/security-center/sources/cisa-kev", SecuritySourceInput{Name: "KEV", Kind: "cisa_kev", Enabled: &fa}, nil)

	r0 := f.request(t, "POST", "/api/security-center/inspect", map[string]any{
		"include_gateway": true,
		"target_mode":     "none",
		"tunnel_mode":     "none",
	}, nil)
	if r0.StatusCode != 200 {
		t.Fatalf("inspect run 0 failed: %d", r0.StatusCode)
	}
	whMu.Lock()
	whCount0 := len(whEvents)
	whMu.Unlock()
	if whCount0 != 0 || smtpStartTLS.count() != 0 {
		t.Fatalf("expected 0 notifications for medium-only finding when OnAnyNewRisk=false, got wh=%d smtp=%d", whCount0, smtpStartTLS.count())
	}

	// Now add a custom_json Critical rule matching the fixture SSH target (f.input.ID)
	addRuleRes := f.request(t, "POST", "/api/security-center/sources", SecuritySourceInput{
		Name:    "高危通知回归规则源",
		Kind:    "custom_json",
		Enabled: &tr,
		Rules: []SecurityCustomRule{
			{
				ID:          "NOTIFY-CRIT-RULE-1",
				CVE:         "CVE-2025-8888",
				Title:       "核心服务高危配置漏洞告警验证项",
				Severity:    "critical",
				TargetField: "kernel",
				MatchRegex:  `[0-9]+`,
				FixCommand:  "echo fixed-notify-crit",
			},
		},
	}, nil)
	if addRuleRes.StatusCode != 200 {
		t.Fatalf("add critical custom rule failed: %d", addRuleRes.StatusCode)
	}

	// Run #1 on fixture SSH target: discovers new Critical finding -> MUST send 1 Webhook + 1 STARTTLS Email
	r1 := f.request(t, "POST", "/api/security-center/inspect", map[string]any{
		"include_gateway": false,
		"target_mode":     "ids",
		"target_ids":      []string{f.input.ID},
		"tunnel_mode":     "none",
	}, nil)
	if r1.StatusCode != 200 {
		t.Fatalf("inspect run 1 failed: %d", r1.StatusCode)
	}
	whMu.Lock()
	whCount1 := len(whEvents)
	whMu.Unlock()
	if whCount1 != 1 || smtpStartTLS.count() != 1 {
		t.Fatalf("expected 1 webhook & 1 starttls email on new Critical finding, got wh=%d smtp=%d", whCount1, smtpStartTLS.count())
	}
	if !strings.Contains(smtpStartTLS.last().Data, "NOTIFY-CRIT-RULE-1") {
		t.Fatalf("expected email body to include NOTIFY-CRIT-RULE-1, got: %s", smtpStartTLS.last().Data)
	}

	// Run #2 (same open finding, no state change): MUST be deduplicated (0 new messages)
	r2 := f.request(t, "POST", "/api/security-center/inspect", map[string]any{
		"include_gateway": false,
		"target_mode":     "ids",
		"target_ids":      []string{f.input.ID},
		"tunnel_mode":     "none",
	}, nil)
	if r2.StatusCode != 200 {
		t.Fatalf("inspect run 2 failed: %d", r2.StatusCode)
	}
	whMu.Lock()
	whCount2 := len(whEvents)
	whMu.Unlock()
	if whCount2 != 1 || smtpStartTLS.count() != 1 {
		t.Fatalf("expected deduplication to suppress duplicate alert on unchanged finding, got wh=%d smtp=%d", whCount2, smtpStartTLS.count())
	}

	// Ignore NOTIFY-CRIT-RULE-1 (clears dedup state), then re-open and inspect -> state changed, MUST alert again!
	listRes := f.request(t, "GET", "/api/security-center/findings?status=open", nil, nil)
	var listOut struct {
		Items []SecurityFinding `json:"items"`
	}
	_ = json.NewDecoder(listRes.Body).Decode(&listOut)
	var critFindingID string
	for _, it := range listOut.Items {
		if it.VulnID == "NOTIFY-CRIT-RULE-1" {
			critFindingID = it.ID
		}
	}
	if critFindingID == "" {
		t.Fatalf("NOTIFY-CRIT-RULE-1 not found in open findings")
	}
	// Disable the custom rule and run inspection so finding transitions open -> fixed (auto-verified resolved), then re-enable rule to test regression fixed -> open!
	var srcsOut struct {
		Items []SecuritySource `json:"items"`
	}
	srcsRes := f.request(t, "GET", "/api/security-center/sources", nil, nil)
	_ = json.NewDecoder(srcsRes.Body).Decode(&srcsOut)
	var customSrcID string
	for _, s := range srcsOut.Items {
		if s.Name == "高危通知回归规则源" {
			customSrcID = s.ID
		}
	}
	_ = f.request(t, "PUT", "/api/security-center/sources/"+customSrcID, SecuritySourceInput{
		Name: "高危通知回归规则源", Kind: "custom_json", Enabled: &fa,
		Rules: []SecurityCustomRule{{ID: "NOTIFY-CRIT-RULE-1", Title: "核心服务高危配置漏洞告警验证项", Severity: "critical", TargetField: "kernel", MatchRegex: `[0-9]+`}},
	}, nil)
	// Also resolve SSH-BASE-EMPTY-PASS by ignoring any other open critical/high findings first so only NOTIFY-CRIT-RULE-1 changes
	for _, it := range listOut.Items {
		if it.ID != critFindingID {
			_ = f.request(t, "PATCH", "/api/security-center/findings/"+it.ID, map[string]string{"status": "ignored"}, nil)
		}
	}
	// Scan with rule disabled -> marks NOTIFY-CRIT-RULE-1 as fixed & clears dedup state
	_ = f.request(t, "POST", "/api/security-center/inspect", map[string]any{
		"include_gateway": false,
		"target_mode":     "ids",
		"target_ids":      []string{f.input.ID},
		"tunnel_mode":     "none",
	}, nil)
	// Re-enable rule and scan -> regression fixed -> open MUST trigger a fresh alert!
	_ = f.request(t, "PUT", "/api/security-center/sources/"+customSrcID, SecuritySourceInput{
		Name: "高危通知回归规则源", Kind: "custom_json", Enabled: &tr,
		Rules: []SecurityCustomRule{{ID: "NOTIFY-CRIT-RULE-1", Title: "核心服务高危配置漏洞告警验证项", Severity: "critical", TargetField: "kernel", MatchRegex: `[0-9]+`}},
	}, nil)
	_ = f.request(t, "POST", "/api/security-center/inspect", map[string]any{
		"include_gateway": false,
		"target_mode":     "ids",
		"target_ids":      []string{f.input.ID},
		"tunnel_mode":     "none",
	}, nil)
	whMu.Lock()
	whCountAfterRegress := len(whEvents)
	whMu.Unlock()
	if whCountAfterRegress != 2 || smtpStartTLS.count() != 2 {
		t.Fatalf("expected regression fixed->open to re-alert, got wh=%d smtp=%d", whCountAfterRegress, smtpStartTLS.count())
	}

	// 4. Unreachable target inspection failure notification + deduplication
	unreachableLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen temp port: %v", err)
	}
	closedPort := unreachableLn.Addr().(*net.TCPAddr).Port
	_ = unreachableLn.Close()

	badTarget, err := f.store.PutTarget(context.Background(), PutInput{
		Target: Target{
			Name:           "Notify-Unreachable-Node",
			Host:           "127.0.0.1",
			Port:           closedPort,
			User:           "ops",
			AuthType:       "password",
			Enabled:        true,
			SourceMode:     "private",
			AllowedSources: []string{"127.0.0.1"},
		},
		TargetPassword: "fictional-bad-node-pw",
	})
	if err != nil {
		t.Fatalf("create unreachable target: %v", err)
	}

	_ = f.request(t, "POST", "/api/security-center/inspect", map[string]any{
		"include_gateway": false,
		"target_mode":     "ids",
		"target_ids":      []string{badTarget.ID},
		"tunnel_mode":     "none",
	}, nil)
	whMu.Lock()
	whCountFail1 := len(whEvents)
	lastFailEvent := whEvents[len(whEvents)-1]
	whMu.Unlock()
	if whCountFail1 != 3 || lastFailEvent != "inspect_failed" || smtpStartTLS.count() != 3 {
		t.Fatalf("expected inspect_failed notification on unreachable host, got wh=%d (%s) smtp=%d", whCountFail1, lastFailEvent, smtpStartTLS.count())
	}

	// Repeat identical unreachable inspection -> suppressed by state_change dedup!
	_ = f.request(t, "POST", "/api/security-center/inspect", map[string]any{
		"include_gateway": false,
		"target_mode":     "ids",
		"target_ids":      []string{badTarget.ID},
		"tunnel_mode":     "none",
	}, nil)
	whMu.Lock()
	whCountFail2 := len(whEvents)
	whMu.Unlock()
	if whCountFail2 != 3 || smtpStartTLS.count() != 3 {
		t.Fatalf("expected repeated identical inspect_failed to be deduplicated, got wh=%d smtp=%d", whCountFail2, smtpStartTLS.count())
	}
}

func TestSecurityCenterScopeProgressAndIntelStats(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// 1. Before scope is configured, ad-hoc empty inspect MUST be rejected with 400
	unconfRes := f.request(t, "POST", "/api/security-center/inspect", map[string]any{}, nil)
	if unconfRes.StatusCode != 400 {
		t.Fatalf("expected 400 when target scope is unconfigured, got %d", unconfRes.StatusCode)
	}

	// 2. Mock CISA KEV with 3 entries: today, 10 days ago, and 120 days ago
	todayStr := time.Now().UTC().Format("2006-01-02")
	tenDaysAgo := time.Now().UTC().AddDate(0, 0, -10).Format("2006-01-02")
	oldDate := time.Now().UTC().AddDate(0, 0, -120).Format("2006-01-02")

	mockKEV := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"vulnerabilities": []map[string]string{
				{
					"cveID":             "CVE-2026-0001",
					"vendorProject":     "OpenBSD",
					"product":           "OpenSSH",
					"vulnerabilityName": "Today KEV Entry",
					"shortDescription":  "Added today.",
					"requiredAction":    "Patch immediately.",
					"dateAdded":         todayStr,
					"dueDate":           todayStr,
				},
				{
					"cveID":             "CVE-2026-0002",
					"vendorProject":     "OpenSSL",
					"product":           "OpenSSL",
					"vulnerabilityName": "This Month KEV Entry",
					"shortDescription":  "Added 10 days ago.",
					"requiredAction":    "Upgrade OpenSSL.",
					"dateAdded":         tenDaysAgo,
					"dueDate":           todayStr,
				},
				{
					"cveID":             "CVE-2024-9999",
					"vendorProject":     "LegacyVendor",
					"product":           "LegacyApp",
					"vulnerabilityName": "Historical KEV Entry",
					"shortDescription":  "Added 120 days ago.",
					"requiredAction":    "Upgrade LegacyApp.",
					"dateAdded":         oldDate,
					"dueDate":           oldDate,
				},
			},
		})
	}))
	defer mockKEV.Close()

	fa, tr := false, true
	_ = f.request(t, "PUT", "/api/security-center/sources/osv", SecuritySourceInput{Name: "OSV", Kind: "osv", Enabled: &fa}, nil)
	_ = f.request(t, "PUT", "/api/security-center/sources/cisa-kev", SecuritySourceInput{Name: "CISA KEV", Kind: "cisa_kev", URL: mockKEV.URL, Enabled: &tr}, nil)
	syncRes := f.request(t, "POST", "/api/security-center/sources/cisa-kev/sync", nil, nil)
	if syncRes.StatusCode != 200 {
		t.Fatalf("sync mock kev failed: %d", syncRes.StatusCode)
	}
	var syncOut struct {
		Item SecuritySource `json:"item"`
	}
	_ = json.NewDecoder(syncRes.Body).Decode(&syncOut)
	if syncOut.Item.ItemCount != 3 || syncOut.Item.DailyAdded != 1 || syncOut.Item.MonthlyAdded != 2 {
		t.Fatalf("expected item_count=3 daily=1 monthly=2, got %+v", syncOut.Item)
	}

	// Verify browsable intel API filtering by window
	dailyRes := f.request(t, "GET", "/api/security-center/intel?source_id=cisa-kev&window=daily", nil, nil)
	var dailyPage SecurityIntelPage
	_ = json.NewDecoder(dailyRes.Body).Decode(&dailyPage)
	if dailyPage.Total != 1 || len(dailyPage.Items) != 1 || dailyPage.Items[0].CVEID != "CVE-2026-0001" {
		t.Fatalf("expected 1 daily intel item CVE-2026-0001, got %+v", dailyPage)
	}

	monthlyRes := f.request(t, "GET", "/api/security-center/intel?source_id=cisa-kev&window=monthly", nil, nil)
	var monthlyPage SecurityIntelPage
	_ = json.NewDecoder(monthlyRes.Body).Decode(&monthlyPage)
	if monthlyPage.Total != 2 || monthlyPage.DailyAdded != 1 || monthlyPage.MonthlyAdded != 2 {
		t.Fatalf("expected 2 monthly intel items, got %+v", monthlyPage)
	}

	// 3. Configure explicit target + vulnerability check scope (min_severity = high, host_baseline only)
	saveScopeRes := f.request(t, "PUT", "/api/security-center/scope", SecurityInspectionScope{
		IncludeGateway: false,
		TargetMode:     "ids",
		TargetIDs:      []string{f.input.ID},
		TunnelMode:     "none",
		CheckScope: SecurityCheckScope{
			OSVPackages:     false,
			CISAKEV:         true,
			DistroUpgrades:  false,
			HostBaseline:    true,
			GatewayBaseline: false,
			CustomRules:     false,
			MinSeverity:     "high",
			PackageScope:    "priority",
		},
	}, nil)
	if saveScopeRes.StatusCode != 200 {
		b, _ := io.ReadAll(saveScopeRes.Body)
		t.Fatalf("save scope failed %d: %s", saveScopeRes.StatusCode, b)
	}

	// Now empty-body inspect uses saved explicit scope and records progress
	inspRes := f.request(t, "POST", "/api/security-center/inspect", map[string]any{}, nil)
	if inspRes.StatusCode != 200 {
		b, _ := io.ReadAll(inspRes.Body)
		t.Fatalf("scoped inspect failed %d: %s", inspRes.StatusCode, b)
	}

	progRes := f.request(t, "GET", "/api/security-center/progress", nil, nil)
	var progOut struct {
		Progress SecurityInspectProgress `json:"progress"`
	}
	_ = json.NewDecoder(progRes.Body).Decode(&progOut)
	if progOut.Progress.Running || progOut.Progress.Phase != "completed" || progOut.Progress.TotalAssets != 1 || progOut.Progress.CompletedAssets != 1 || len(progOut.Progress.Logs) == 0 {
		t.Fatalf("unexpected inspection progress: %+v", progOut.Progress)
	}

	// 4. Verify findings pagination and shared AI assessment across identical vulnerabilities on different hosts
	_ = f.store.upsertAssetFindings(context.Background(), "run-share-1", "target", "asset-a", []SecurityFinding{
		{Fingerprint: "target:asset-a:pkg:snapd:CVE-2017-3204", AssetType: "target", AssetID: "asset-a", AssetName: "Node-A", Category: "package_vuln", VulnID: "UBUNTU-CVE-2017-3204", CVEIDs: []string{"CVE-2017-3204"}, Severity: "critical", Title: "Go SSH MITM"},
	})
	_ = f.store.upsertAssetFindings(context.Background(), "run-share-1", "target", "asset-b", []SecurityFinding{
		{Fingerprint: "target:asset-b:pkg:snapd:CVE-2017-3204", AssetType: "target", AssetID: "asset-b", AssetName: "Node-B", Category: "package_vuln", VulnID: "UBUNTU-CVE-2017-3204", CVEIDs: []string{"CVE-2017-3204"}, Severity: "critical", Title: "Go SSH MITM"},
	})
	pageRes := f.request(t, "GET", "/api/security-center/findings?page=1&page_size=1", nil, nil)
	var paged struct {
		Items []SecurityFinding `json:"items"`
		Total int               `json:"total"`
		Page  int               `json:"page"`
	}
	_ = json.NewDecoder(pageRes.Body).Decode(&paged)
	if len(paged.Items) != 1 || paged.Total < 2 || paged.Page != 1 {
		t.Fatalf("expected paginated findings (1 item, total>=2), got %+v", paged)
	}

	// Save shared AI assessment for Node-A's CVE-2017-3204 -> Node-B MUST automatically inherit it!
	allRes := f.request(t, "GET", "/api/security-center/findings?q=UBUNTU-CVE-2017-3204", nil, nil)
	var allMatched struct {
		Items []SecurityFinding `json:"items"`
	}
	_ = json.NewDecoder(allRes.Body).Decode(&allMatched)
	if len(allMatched.Items) != 2 {
		t.Fatalf("expected 2 findings for UBUNTU-CVE-2017-3204, got %d", len(allMatched.Items))
	}
	if err := f.store.saveSharedAIAssessment(context.Background(), allMatched.Items[0], "共享中文研判：CVE-2017-3204 影响多台主机，建议统一升级 snapd。"); err != nil {
		t.Fatalf("saveSharedAIAssessment: %v", err)
	}
	sibling, err := f.store.GetSecurityFinding(context.Background(), allMatched.Items[1].ID)
	if err != nil || !strings.Contains(sibling.AIAssessment, "共享中文研判") {
		t.Fatalf("expected sibling host finding to share AI assessment, got %+v", sibling)
	}

	// 5. Verify migration backfill populates security_intel_items if empty while security_kev_cache has entries
	_, _ = f.store.db.Exec(`DELETE FROM security_intel_items WHERE source_id='cisa-kev'`)
	f.store.backfillSecurityIntelItems(context.Background())
	afterBackfill, err := f.store.ListSecurityIntelItems(context.Background(), SecurityIntelFilter{SourceID: "cisa-kev", Page: 1, PageSize: 10})
	if err != nil || afterBackfill.Total != 3 {
		t.Fatalf("expected backfill to restore 3 cisa-kev intel items, got total=%d err=%v", afterBackfill.Total, err)
	}
}

func TestSecurityCenterRemediationPlanAndConsolidatedFix(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// Disable external OSV URL so re-verify stays 100% local & hermetic
	f.request(t, "PUT", "/api/security-center/sources/osv", map[string]any{
		"name":    "OSV.dev",
		"kind":    "osv",
		"url":     "http://127.0.0.1:1/osv",
		"enabled": false,
	}, nil)

	targets, err := f.store.List(context.Background())
	if err != nil || len(targets) == 0 {
		t.Fatalf("expected seeded target in webFixture, got err=%v len=%d", err, len(targets))
	}
	target := targets[0]

	// Seed 3 open package vulnerabilities across 2 packages (2 on openssl, 1 on openssh-server) on target
	_ = f.store.upsertAssetFindings(context.Background(), "run-merge-1", "target", target.ID, []SecurityFinding{
		{
			Fingerprint:      "target:" + target.ID + ":pkg:openssl:CVE-2024-0001",
			AssetType:        "target",
			AssetID:          target.ID,
			AssetName:        target.Name,
			OSDistro:         "Ubuntu 22.04.4 LTS",
			Category:         "package_vuln",
			VulnID:           "UBUNTU-CVE-2024-0001",
			CVEIDs:           []string{"CVE-2024-0001"},
			Severity:         "high",
			Title:            "OpenSSL buffer issue 1",
			PackageName:      "openssl",
			InstalledVersion: "3.0.2-0ubuntu1.10",
			FixedVersion:     "3.0.2-0ubuntu1.15",
			FixKind:          "package_upgrade",
			FixCommand:       `if [ "$(id -u)" -eq 0 ]; then DEBIAN_FRONTEND=noninteractive apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y openssl; else sudo -n env DEBIAN_FRONTEND=noninteractive apt-get update -qq && sudo -n env DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y openssl; fi`,
		},
		{
			Fingerprint:      "target:" + target.ID + ":pkg:openssl:CVE-2024-0002",
			AssetType:        "target",
			AssetID:          target.ID,
			AssetName:        target.Name,
			OSDistro:         "Ubuntu 22.04.4 LTS",
			Category:         "package_vuln",
			VulnID:           "UBUNTU-CVE-2024-0002",
			CVEIDs:           []string{"CVE-2024-0002"},
			Severity:         "critical",
			Title:            "OpenSSL critical issue 2",
			PackageName:      "openssl",
			InstalledVersion: "3.0.2-0ubuntu1.10",
			FixedVersion:     "3.0.2-0ubuntu1.18",
			FixKind:          "package_upgrade",
			FixCommand:       `if [ "$(id -u)" -eq 0 ]; then DEBIAN_FRONTEND=noninteractive apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y openssl; else sudo -n env DEBIAN_FRONTEND=noninteractive apt-get update -qq && sudo -n env DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y openssl; fi`,
		},
		{
			Fingerprint:      "target:" + target.ID + ":pkg:openssh-server:CVE-2024-6387",
			AssetType:        "target",
			AssetID:          target.ID,
			AssetName:        target.Name,
			OSDistro:         "Ubuntu 22.04.4 LTS",
			Category:         "package_vuln",
			VulnID:           "UBUNTU-CVE-2024-6387",
			CVEIDs:           []string{"CVE-2024-6387"},
			IsKEV:            true,
			Severity:         "critical",
			Title:            "OpenSSH regreSSHion RCE",
			PackageName:      "openssh-server",
			InstalledVersion: "1:8.9p1-3ubuntu0.6",
			FixedVersion:     "1:9.8p1-1",
			FixKind:          "package_upgrade",
			FixCommand:       `if [ "$(id -u)" -eq 0 ]; then DEBIAN_FRONTEND=noninteractive apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y openssh-server; else sudo -n env DEBIAN_FRONTEND=noninteractive apt-get update -qq && sudo -n env DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y openssh-server; fi`,
		},
	})

	// 1. Query global remediation plan via HTTP API
	planRes := f.request(t, "POST", "/api/security-center/remediation-plan", map[string]any{
		"asset_id": target.ID,
	}, nil)
	if planRes.StatusCode != 200 {
		b, _ := io.ReadAll(planRes.Body)
		t.Fatalf("remediation-plan failed %d: %s", planRes.StatusCode, b)
	}
	var plan SecurityRemediationPlan
	if err := json.NewDecoder(planRes.Body).Decode(&plan); err != nil {
		t.Fatalf("decode plan: %v", err)
	}
	if plan.TotalFindings != 3 || plan.TotalAssets != 1 || plan.TotalPackageGroups != 2 || plan.MergedCommandCount != 1 {
		t.Fatalf("unexpected plan summary: %+v", plan)
	}
	assetPlan := plan.Assets[0]
	if !strings.Contains(assetPlan.MergedPkgCommand, "apt-get install --only-upgrade -y openssh-server openssl") {
		t.Fatalf("expected merged apt-get command for both packages, got: %s", assetPlan.MergedPkgCommand)
	}
	var sslGroup *SecurityPackageGroup
	var allIDs []string
	for i := range assetPlan.PackageGroups {
		pg := &assetPlan.PackageGroups[i]
		allIDs = append(allIDs, pg.FindingIDs...)
		if pg.PackageName == "openssl" {
			sslGroup = pg
		}
	}
	if sslGroup == nil || sslGroup.FindingCount != 2 || sslGroup.TargetVersion != "3.0.2-0ubuntu1.18" || sslGroup.HighestSeverity != "critical" {
		t.Fatalf("unexpected openssl group: %+v", sslGroup)
	}

	// 2. Unconfirmed batch-remediate MUST be rejected
	unconfirmedRes := f.request(t, "POST", "/api/security-center/findings/batch-remediate", map[string]any{
		"confirmed": false,
		"ids":       allIDs,
	}, nil)
	if unconfirmedRes.StatusCode != 400 {
		t.Fatalf("expected 400 for unconfirmed consolidated fix, got %d", unconfirmedRes.StatusCode)
	}

	// 3. Confirmed consolidated batch-remediate MUST execute ONLY 1 SSH upgrade command to fix all 3 CVEs!
	execRes := f.request(t, "POST", "/api/security-center/findings/batch-remediate", map[string]any{
		"confirmed": true,
		"ids":       allIDs,
	}, nil)
	if execRes.StatusCode != 200 {
		b, _ := io.ReadAll(execRes.Body)
		t.Fatalf("consolidated batch-remediate failed %d: %s", execRes.StatusCode, b)
	}
	var consolidated SecurityConsolidatedResult
	if err := json.NewDecoder(execRes.Body).Decode(&consolidated); err != nil {
		t.Fatalf("decode consolidated result: %v", err)
	}
	if consolidated.ExecutedCommands != 1 || consolidated.FixedCount != 3 || consolidated.FailedCount != 0 {
		t.Fatalf("expected 1 merged command fixing 3 findings, got %+v", consolidated)
	}

	// 4. Verify DELETE /api/security-center/findings clears findings cleanly
	clearRes := f.request(t, "DELETE", "/api/security-center/findings", nil, nil)
	if clearRes.StatusCode != 200 {
		b, _ := io.ReadAll(clearRes.Body)
		t.Fatalf("clear findings failed %d: %s", clearRes.StatusCode, b)
	}
	var clearOut struct {
		Deleted int64 `json:"deleted"`
	}
	_ = json.NewDecoder(clearRes.Body).Decode(&clearOut)
	if clearOut.Deleted < 3 {
		t.Fatalf("expected >= 3 deleted findings, got %d", clearOut.Deleted)
	}
	afterClear, _ := f.store.ListSecurityFindings(context.Background(), SecurityFindingFilter{Status: "all"})
	if len(afterClear) != 0 {
		t.Fatalf("expected 0 findings after clear, got %d", len(afterClear))
	}
}

func TestSecurityCenterAuditReportAndBlindSpots(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// Mock OSV returning 503 so we verify OSV failure is surfaced honestly as a blind-spot warning rather than silently returning "clean 0".
	osvFailSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream OSV unavailable", http.StatusServiceUnavailable)
	}))
	defer osvFailSrv.Close()

	// Point built-in OSV to failing mock; leave CISA KEV unsynced (0 items) to also test kev_catalog_empty warning.
	f.request(t, "PUT", "/api/security-center/sources/osv", map[string]any{
		"name":    "OSV",
		"kind":    "osv",
		"url":     osvFailSrv.URL,
		"enabled": true,
	}, nil)
	f.request(t, "PUT", "/api/security-center/sources/cisa-kev", map[string]any{
		"name":    "CISA KEV",
		"kind":    "cisa_kev",
		"url":     osvFailSrv.URL,
		"enabled": true,
	}, nil)

	targets, err := f.store.List(context.Background())
	if err != nil || len(targets) == 0 {
		t.Fatalf("list fixture targets: %v", err)
	}
	target := targets[0]

	// Run inspection covering gateway + fixture SSH target (non-root fixture user cannot read /etc/shadow + OSV fails + KEV empty)
	inspectRes := f.request(t, "POST", "/api/security-center/inspect", map[string]any{
		"include_gateway": true,
		"target_mode":     "ids",
		"target_ids":      []string{target.ID},
		"tunnel_mode":     "none",
	}, nil)
	if inspectRes.StatusCode != 200 {
		b, _ := io.ReadAll(inspectRes.Body)
		t.Fatalf("inspect failed %d: %s", inspectRes.StatusCode, b)
	}
	var inspectOut struct {
		Run SecurityRun `json:"run"`
	}
	if err := json.NewDecoder(inspectRes.Body).Decode(&inspectOut); err != nil {
		t.Fatalf("decode inspect output: %v", err)
	}
	if !inspectOut.Run.HasReport || inspectOut.Run.WarningCount < 2 {
		t.Fatalf("expected report with >=2 blind-spot warnings (OSV failure + shadow/KEV), got hasReport=%v warnings=%d", inspectOut.Run.HasReport, inspectOut.Run.WarningCount)
	}

	// Fetch persisted audit report via GET /api/security-center/runs/{id}
	runRes := f.request(t, "GET", "/api/security-center/runs/"+inspectOut.Run.ID, nil, nil)
	if runRes.StatusCode != 200 {
		b, _ := io.ReadAll(runRes.Body)
		t.Fatalf("GET run report failed %d: %s", runRes.StatusCode, b)
	}
	var runOut struct {
		Run SecurityRun `json:"run"`
	}
	if err := json.NewDecoder(runRes.Body).Decode(&runOut); err != nil {
		t.Fatalf("decode run report: %v", err)
	}
	if runOut.Run.Report == nil || len(runOut.Run.Report.Assets) != 2 {
		t.Fatalf("expected 2 audited assets (gateway + target), got %+v", runOut.Run.Report)
	}

	var gwAudit, hostAudit *SecurityAssetAudit
	for i := range runOut.Run.Report.Assets {
		a := &runOut.Run.Report.Assets[i]
		if a.AssetType == "gateway" {
			gwAudit = a
		} else if a.AssetID == target.ID {
			hostAudit = a
		}
	}
	if gwAudit == nil || len(gwAudit.Checks) != 4 {
		t.Fatalf("expected 4 explicit gateway baseline checks in audit report, got %+v", gwAudit)
	}
	if hostAudit == nil || hostAudit.Status != "partial" || hostAudit.CollectedPackages == 0 {
		t.Fatalf("expected host audit partial with collected packages > 0, got %+v", hostAudit)
	}
	checkCodes := map[string]string{}
	for _, ch := range hostAudit.Checks {
		checkCodes[ch.Key] = ch.DetailCode
	}
	if checkCodes["osv_packages"] != "osv_query_failed" {
		t.Fatalf("expected osv_query_failed warning when OSV returns 503, got %q (checks=%+v)", checkCodes["osv_packages"], hostAudit.Checks)
	}
	if checkCodes["account_baseline"] != "shadow_unreadable" {
		t.Fatalf("expected shadow_unreadable warning for non-root account, got %q", checkCodes["account_baseline"])
	}
	if checkCodes["cisa_kev"] != "kev_catalog_empty" {
		t.Fatalf("expected kev_catalog_empty warning when KEV feed has 0 items, got %q", checkCodes["cisa_kev"])
	}
}
