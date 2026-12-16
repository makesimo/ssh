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
