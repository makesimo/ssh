package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestUnifiedAISessionsAndPermissions(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)
	adminCookie := f.cookie

	// Create a target and a non-admin user authorized for that target
	targetRes, err := f.store.PutTarget(context.Background(), PutInput{
		Target: Target{
			Name:       "web-node-1",
			Host:       "10.0.0.11",
			Port:       22,
			User:       "ops",
			AuthType:       "password",
			SourceMode:     "private",
			AllowedSources: []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"},
			Enabled:        true,
		},
		TargetPassword: "fictional-target-pw-1",
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}
	userID, err := f.store.saveAccount(context.Background(), "", accountInput{
		Username:  "alice",
		Password:  "alice-fictional-pass-123",
		Enabled:   true,
		TargetIDs: []string{targetRes.ID},
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	// Admin creates one system session and one machine session
	res := f.request(t, "POST", "/api/ai/sessions", map[string]any{
		"scope": "system",
		"title": "系统运维会话",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("create system session failed %d: %s", res.StatusCode, b)
	}
	var sysSess AISession
	_ = json.NewDecoder(res.Body).Decode(&sysSess)
	if sysSess.Scope != "system" || sysSess.TargetID != "" {
		t.Fatalf("unexpected system session: %+v", sysSess)
	}

	res = f.request(t, "POST", "/api/ai/sessions", map[string]any{
		"scope":     "machine",
		"target_id": targetRes.ID,
		"title":     "检查 web-node-1",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("create machine session failed %d: %s", res.StatusCode, b)
	}
	var machSess AISession
	_ = json.NewDecoder(res.Body).Decode(&machSess)
	if machSess.Scope != "machine" || machSess.TargetID != targetRes.ID || machSess.TargetName != "web-node-1" {
		t.Fatalf("unexpected machine session: %+v", machSess)
	}

	// Admin lists all sessions and filters by scope
	res = f.request(t, "GET", "/api/ai/sessions", nil, nil)
	var listAll struct {
		Items []AISession `json:"items"`
	}
	_ = json.NewDecoder(res.Body).Decode(&listAll)
	if len(listAll.Items) != 2 {
		t.Fatalf("expected 2 sessions for admin, got %d", len(listAll.Items))
	}

	res = f.request(t, "GET", "/api/ai/sessions?scope=system", nil, nil)
	var listSys struct {
		Items []AISession `json:"items"`
	}
	_ = json.NewDecoder(res.Body).Decode(&listSys)
	if len(listSys.Items) != 1 || listSys.Items[0].ID != sysSess.ID {
		t.Fatalf("expected 1 system session, got %+v", listSys.Items)
	}

	// Non-admin logs in: cannot create system session (403)
	f.cookie = nil
	res = f.request(t, "POST", "/api/login", map[string]string{
		"username": "alice",
		"password": "alice-fictional-pass-123",
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("alice login failed: %d", res.StatusCode)
	}
	for _, c := range res.Cookies() {
		if c.Name == cookieName {
			f.cookie = c
		}
	}

	res = f.request(t, "POST", "/api/ai/sessions", map[string]any{"scope": "system"}, nil)
	if res.StatusCode != 403 {
		t.Fatalf("expected 403 for non-admin creating system session, got %d", res.StatusCode)
	}

	// Non-admin can create machine session for authorized target
	res = f.request(t, "POST", "/api/ai/sessions", map[string]any{
		"scope":     "machine",
		"target_id": targetRes.ID,
		"title":     "alice ssh chat",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("alice create machine session failed %d: %s", res.StatusCode, b)
	}

	// Revoke alice's target access -> session must no longer be visible
	if _, err := f.store.saveAccount(context.Background(), userID, accountInput{
		Username:  "alice",
		Enabled:   true,
		TargetIDs: []string{},
	}); err != nil {
		t.Fatalf("revoke target: %v", err)
	}
	res = f.request(t, "GET", "/api/ai/sessions", nil, nil)
	var aliceList struct {
		Items []AISession `json:"items"`
	}
	_ = json.NewDecoder(res.Body).Decode(&aliceList)
	if len(aliceList.Items) != 0 {
		t.Fatalf("expected 0 sessions after target revocation, got %d", len(aliceList.Items))
	}

	// Restore admin cookie and delete system session
	f.cookie = adminCookie
	res = f.request(t, "DELETE", "/api/ai/sessions/"+sysSess.ID, nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("delete system session failed: %d", res.StatusCode)
	}
}

func TestSystemAIToolsApprovalAndExecution(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	var step atomic.Int32
	secretTargetPW := "fictional-secret-ssh-pw-98765"
	secretUserPW := "fictional-user-pw-12345678"

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := step.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			// Request sys_save_target (will be intercepted by approval in readonly mode)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]any{{
							"id":   "call_1",
							"type": "function",
							"function": map[string]any{
								"name": "sys_save_target",
								"arguments": `{"name":"db-prod","host":"10.0.1.20","port":2222,"user":"dbadmin","target_password":"` + secretTargetPW + `","tags":["prod"],"purpose":"新增生产数据库主机"}`,
							},
						}},
					},
				}},
			})
		case 2:
			// In full mode: create a user directly
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]any{{
							"id":   "call_2",
							"type": "function",
							"function": map[string]any{
								"name":      "sys_save_user",
								"arguments": `{"username":"bob","password":"` + secretUserPW + `","enabled":true,"tags":["prod"],"purpose":"创建运维用户 bob"}`,
							},
						}},
					},
				}},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role":    "assistant",
						"content": "已完成用户 bob 创建。",
					},
				}},
			})
		}
	}))
	defer mockLLM.Close()

	// Configure AI model pointing to mock server (builtin engine)
	res := f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		EngineMode: "builtin",
		Models: []AIModelInput{{
			Name:     "Mock GPT",
			Protocol: "openai-compat",
			Model:    "gpt-mock",
			APIURL:   mockLLM.URL + "/v1",
			APIKey:   "sk-mock-key",
		}},
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("save ai settings failed %d: %s", res.StatusCode, b)
	}

	// Create system session in readonly mode
	res = f.request(t, "POST", "/api/ai/sessions", map[string]any{
		"scope": "system",
		"mode":  "readonly",
	}, nil)
	var sess AISession
	_ = json.NewDecoder(res.Body).Decode(&sess)

	// Send message -> should produce pending approval without leaking secretTargetPW
	res = f.request(t, "POST", "/api/ai/sessions/"+sess.ID+"/messages", map[string]any{
		"content": "帮我新增一台 db-prod 服务器",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("send system ai message failed %d: %s", res.StatusCode, b)
	}
	rawBody, _ := io.ReadAll(res.Body)
	if strings.Contains(string(rawBody), secretTargetPW) {
		t.Fatal("target password leaked in API response")
	}
	var sendResp struct {
		AssistantMsg AIMessage `json:"assistant_msg"`
	}
	_ = json.Unmarshal(rawBody, &sendResp)
	if sendResp.AssistantMsg.Approval == nil || sendResp.AssistantMsg.Approval.State != "pending" {
		t.Fatalf("expected pending approval, got %+v", sendResp.AssistantMsg.Approval)
	}
	if sendResp.AssistantMsg.Approval.PayloadEnc != "" {
		t.Fatal("encrypted payload should not be exposed in HTTP response")
	}

	// Ensure DB approval_json also does not contain plaintext password
	var dbApproval string
	_ = f.store.db.QueryRow(`SELECT approval_json FROM ai_messages WHERE id=?`, sendResp.AssistantMsg.ID).Scan(&dbApproval)
	if strings.Contains(dbApproval, secretTargetPW) {
		t.Fatal("plaintext password found in ai_messages.approval_json")
	}

	// Approve -> target should be created in SQLite
	res = f.request(t, "POST", "/api/ai/sessions/"+sess.ID+"/approvals/"+sendResp.AssistantMsg.ID, map[string]string{
		"decision": "approve",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("approve system action failed %d: %s", res.StatusCode, b)
	}
	targets, err := f.store.List(context.Background())
	if err != nil {
		t.Fatalf("list targets: %v", err)
	}
	foundTarget := false
	for _, tgt := range targets {
		if tgt.Name == "db-prod" && tgt.Host == "10.0.1.20" && tgt.Port == 2222 {
			foundTarget = true
		}
	}
	if !foundTarget {
		t.Fatalf("expected db-prod target to be created after approval, got %+v", targets)
	}

	// Full mode -> sys_save_user executes immediately without approval card
	res = f.request(t, "POST", "/api/ai/sessions/"+sess.ID+"/messages", map[string]any{
		"content": "创建用户 bob",
		"mode":    "full",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("send full mode message failed %d: %s", res.StatusCode, b)
	}
	rawBody2, _ := io.ReadAll(res.Body)
	if strings.Contains(string(rawBody2), secretUserPW) {
		t.Fatal("user password leaked in full mode response")
	}
	var count int
	_ = f.store.db.QueryRow(`SELECT COUNT(*) FROM users WHERE username='bob'`).Scan(&count)
	if count != 1 {
		t.Fatalf("expected user bob to exist, count=%d", count)
	}
}

func TestBuildSystemAISystemPromptGenUI(t *testing.T) {
	enabled := buildSystemAISystemPrompt("protected", true)
	if !strings.Contains(enabled, "[Inline Interactive UI enabled for this session]") {
		t.Fatalf("expected genui specification in system AI prompt when enabled")
	}
	if !strings.Contains(enabled, `Card("SSH Hosts (2)"`) {
		t.Fatalf("expected DSL example in system AI prompt when enabled")
	}

	disabled := buildSystemAISystemPrompt("protected", false)
	if strings.Contains(disabled, "[Inline Interactive UI enabled for this session]") || strings.Contains(disabled, "```ui") {
		t.Fatalf("expected no genui instructions when disabled, got: %s", disabled)
	}
}

func TestSystemAIAPIKeyToolsAndRedaction(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	secretKey := "sk-fictional-sys-key-1234567890"
	secretVal := "sec-fictional-sys-secret-987654"
	summary := formatSystemCommandSummary("sys_save_api_key", map[string]any{
		"name":   "Demo Provider",
		"key":    secretKey,
		"secret": secretVal,
	})
	if strings.Contains(summary, secretKey) || strings.Contains(summary, secretVal) {
		t.Fatalf("expected api key secrets to be redacted in command summary, got: %s", summary)
	}
	if !strings.Contains(summary, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] placeholder in command summary, got: %s", summary)
	}

	req := httptest.NewRequest("POST", "/api/ai/sessions", nil)
	if f.cookie != nil {
		req.AddCookie(f.cookie)
	}
	exec := &gatewaySystemExecutor{web: f.web, req: req, sessionID: "test-sess", mode: "full"}

	saveOut, _, _, err := exec.Execute(context.Background(), "sys_save_api_key", map[string]any{
		"name":     "OpenAI Relay",
		"tag":      "llm",
		"base_url": "https://api.example.invalid/v1",
		"key":      secretKey,
		"secret":   secretVal,
		"remark":   "test key",
	})
	if err != nil {
		t.Fatalf("sys_save_api_key failed: %v", err)
	}
	if strings.Contains(saveOut, secretKey) || strings.Contains(saveOut, secretVal) {
		t.Fatalf("sys_save_api_key leaked secret in output: %s", saveOut)
	}
	var saved struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(saveOut), &saved); err != nil || saved.ID == "" {
		t.Fatalf("unexpected save output: %s (%v)", saveOut, err)
	}

	listOut, _, _, err := exec.Execute(context.Background(), "sys_list_api_keys", map[string]any{"tag": "llm"})
	if err != nil {
		t.Fatalf("sys_list_api_keys failed: %v", err)
	}
	if !strings.Contains(listOut, "OpenAI Relay") || strings.Contains(listOut, secretKey) {
		t.Fatalf("unexpected sys_list_api_keys output: %s", listOut)
	}

	if _, _, _, err := exec.Execute(context.Background(), "sys_delete_api_key", map[string]any{"id": saved.ID}); err != nil {
		t.Fatalf("sys_delete_api_key failed: %v", err)
	}
	listAfter, _, _, err := exec.Execute(context.Background(), "sys_list_api_keys", nil)
	if err != nil {
		t.Fatalf("sys_list_api_keys after delete failed: %v", err)
	}
	if strings.Contains(listAfter, saved.ID) {
		t.Fatalf("expected api key %s to be deleted, got: %s", saved.ID, listAfter)
	}
}

func TestSystemAIRemoteSSHToolsApproval(t *testing.T) {
	specs := systemToolSpecs()
	has := map[string]bool{}
	for _, s := range specs {
		has[s.Name] = true
	}
	for _, name := range []string{"remote_inspect", "remote_read_file", "remote_exec"} {
		if !has[name] {
			t.Fatalf("expected systemToolSpecs to include %s", name)
		}
	}

	f := newWebFixture(t)
	f.login(t)
	targetRes, err := f.store.PutTarget(context.Background(), PutInput{
		Target: Target{
			Name:           "prod-app-1",
			Host:           "10.0.0.21",
			Port:           22,
			User:           "ops",
			AuthType:       "password",
			SourceMode:     "private",
			AllowedSources: []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"},
			Enabled:        true,
		},
		TargetPassword: "fictional-target-pw-2",
	})
	if err != nil {
		t.Fatalf("create target: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/ai/sessions/sys-remote-test/messages", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(f.cookie)
	exec := &gatewaySystemExecutor{
		web:       f.web,
		req:       req,
		sessionID: "sys-remote-test",
		mode:      "readonly",
	}

	if _, _, _, err := exec.Execute(context.Background(), "remote_exec", map[string]any{"command": "systemctl restart nginx"}); err == nil {
		t.Fatalf("expected error when target_id is missing")
	}

	out, _, ap, err := exec.Execute(context.Background(), "remote_exec", map[string]any{
		"target_id": targetRes.ID,
		"command":   "systemctl restart nginx",
		"purpose":   "重启 Nginx 服务",
	})
	if err != nil {
		t.Fatalf("remote_exec approval failed: %v", err)
	}
	if out != "WAITING_FOR_USER_APPROVAL" || ap == nil {
		t.Fatalf("expected pending approval card, got out=%q ap=%+v", out, ap)
	}
	if ap.State != "pending" || ap.TargetID != targetRes.ID || ap.TargetName != "prod-app-1" || ap.PayloadEnc == "" {
		t.Fatalf("unexpected approval payload: %+v", ap)
	}
}

func TestSystemAISecurityCenterTools(t *testing.T) {
	specs := systemToolSpecs()
	has := map[string]bool{}
	for _, s := range specs {
		has[s.Name] = true
	}
	for _, name := range []string{"sys_get_security_overview", "sys_list_security_findings"} {
		if !has[name] {
			t.Fatalf("expected systemToolSpecs to include %s", name)
		}
	}

	f := newWebFixture(t)
	f.login(t)
	ctx := context.Background()

	err := f.store.upsertAssetFindings(ctx, "run-ai-test", "target", f.input.ID, []SecurityFinding{
		{
			Fingerprint:      "target:" + f.input.ID + ":pkg:openssh-server:UBUNTU-CVE-2024-6387",
			AssetType:        "target",
			AssetID:          f.input.ID,
			AssetName:        f.input.Name,
			OSDistro:         "Ubuntu 22.04",
			Category:         "package_vuln",
			SourceID:         "osv",
			VulnID:           "UBUNTU-CVE-2024-6387",
			CVEIDs:           []string{"CVE-2024-6387"},
			IsKEV:            true,
			Severity:         "critical",
			Title:            "OpenSSH regreSSHion RCE",
			PackageName:      "openssh-server",
			InstalledVersion: "1:8.9p1-3",
			FixedVersion:     "1:9.8p1-1",
			FixKind:          "package_upgrade",
			FixCommand:       "apt-get install --only-upgrade -y openssh-server",
		},
		{
			Fingerprint: "gateway:self:baseline:GW-BASE-MASTER-PWD",
			AssetType:   "gateway",
			AssetID:     "gateway",
			AssetName:   "SSH Gateway 网关自身",
			Category:    "baseline",
			SourceID:    "builtin-baseline",
			VulnID:      "GW-BASE-MASTER-PWD",
			Severity:    "medium",
			Title:       "网关尚未启用主密码保护",
			FixKind:     "gateway_setting",
		},
	})
	if err != nil {
		t.Fatalf("seed findings: %v", err)
	}

	// Mark the gateway finding as fixed so default "pending" filter excludes it
	all, err := f.store.ListSecurityFindings(ctx, SecurityFindingFilter{Status: "all"})
	if err != nil || len(all) != 2 {
		t.Fatalf("expected 2 seeded findings, got %d (%v)", len(all), err)
	}
	for _, item := range all {
		if item.VulnID == "GW-BASE-MASTER-PWD" {
			_, _ = f.store.db.Exec(`UPDATE security_findings SET status='fixed' WHERE id=?`, item.ID)
		}
	}

	req := httptest.NewRequest("POST", "/api/ai/sessions/sys-sec-test/messages", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.AddCookie(f.cookie)
	// Readonly mode must execute security query tools immediately without approval cards
	exec := &gatewaySystemExecutor{
		web:       f.web,
		req:       req,
		sessionID: "sys-sec-test",
		mode:      "readonly",
	}

	ovOut, trace, ap, err := exec.Execute(ctx, "sys_get_security_overview", nil)
	if err != nil || ap != nil {
		t.Fatalf("sys_get_security_overview failed: err=%v ap=%+v", err, ap)
	}
	if !strings.HasPrefix(trace.Status, "readonly") || !strings.Contains(ovOut, `"kev_open": 1`) || !strings.Contains(ovOut, `"fixed_total": 1`) {
		t.Fatalf("unexpected overview output: %s", ovOut)
	}

	// Default pending query returns only the open KEV finding, excluding the fixed item
	pendingOut, _, ap, err := exec.Execute(ctx, "sys_list_security_findings", map[string]any{})
	if err != nil || ap != nil {
		t.Fatalf("sys_list_security_findings failed: err=%v ap=%+v", err, ap)
	}
	if !strings.Contains(pendingOut, "UBUNTU-CVE-2024-6387") || strings.Contains(pendingOut, "GW-BASE-MASTER-PWD") {
		t.Fatalf("expected pending findings to include only open KEV vuln, got: %s", pendingOut)
	}

	// Filtering status="fixed" returns the fixed gateway baseline item
	fixedOut, _, _, err := exec.Execute(ctx, "sys_list_security_findings", map[string]any{"status": "fixed"})
	if err != nil || !strings.Contains(fixedOut, "GW-BASE-MASTER-PWD") {
		t.Fatalf("expected fixed findings query to return GW-BASE-MASTER-PWD, got err=%v out=%s", err, fixedOut)
	}

	// Non-admin request must be rejected with 403
	unauthReq := httptest.NewRequest("POST", "/api/ai/sessions/sys-sec-test/messages", nil)
	unauthExec := &gatewaySystemExecutor{web: f.web, req: unauthReq, sessionID: "s", mode: "readonly"}
	if _, _, _, err := unauthExec.Execute(ctx, "sys_list_security_findings", nil); err == nil {
		t.Fatalf("expected error for non-admin request")
	}
}
