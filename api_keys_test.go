package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPIKeysCRUDNotesAndPermissions(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	const rawKey = "sk-fictional-demo-9876543210abcd"
	const rawSecret = "sec-fictional-demo-xyz998877"

	// Create API Key
	res := f.request(t, "POST", "/api/keys", map[string]any{
		"name":     "Demo OpenAI Key",
		"tag":      "AI",
		"base_url": "https://api.example.test/",
		"remark":   "IP restricted to gateway host",
		"key":      rawKey,
		"secret":   rawSecret,
		"extra":    map[string]string{"org": "org-fictional-1"},
	}, nil)
	if res.StatusCode != 201 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("create key failed %d: %s", res.StatusCode, b)
	}
	rawResp, _ := io.ReadAll(res.Body)
	if strings.Contains(string(rawResp), rawKey) || strings.Contains(string(rawResp), rawSecret) || strings.Contains(string(rawResp), "org-fictional-1") {
		t.Fatalf("create response leaked plaintext secret: %s", rawResp)
	}
	var created APIKeyItem
	if err := json.Unmarshal(rawResp, &created); err != nil {
		t.Fatalf("decode created key: %v", err)
	}
	if created.ID == "" || created.MaskedKey != "sk-f****abcd" || !created.HasKey || !created.HasSecret || created.BaseURL != "https://api.example.test" {
		t.Fatalf("unexpected created key: %+v", created)
	}

	// Update metadata without resending key/secret -> existing secrets must be preserved
	res = f.request(t, "PUT", "/api/keys/"+created.ID, map[string]any{
		"name":     "Demo OpenAI Key Renamed",
		"tag":      "AI-Prod",
		"base_url": "https://api.example.test",
		"remark":   "updated remark",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("update key failed %d: %s", res.StatusCode, b)
	}
	_, sec, _, err := f.store.loadAPIKeyWithSecrets(context.Background(), created.ID)
	if err != nil {
		t.Fatalf("load secrets: %v", err)
	}
	if sec.Key != rawKey || sec.Secret != rawSecret || sec.Extra["org"] != "org-fictional-1" {
		t.Fatalf("secrets were not preserved on metadata update: %+v", sec)
	}

	// Read and write notes with optimistic locking
	res = f.request(t, "POST", "/api/keys/"+created.ID+"/notes", map[string]any{"op": "read"}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("read note failed: %d", res.StatusCode)
	}
	var noteResp map[string]string
	_ = json.NewDecoder(res.Body).Decode(&noteResp)
	if !strings.Contains(noteResp["content"], "Demo OpenAI Key") {
		t.Fatalf("unexpected initial note: %+v", noteResp)
	}

	res = f.request(t, "POST", "/api/keys/"+created.ID+"/notes", map[string]any{
		"op":      "write",
		"content": "# Updated Status\n- Balance: $42\n",
		"version": "stale-version",
	}, nil)
	if res.StatusCode != 409 {
		t.Fatalf("expected 409 on stale version, got %d", res.StatusCode)
	}

	res = f.request(t, "POST", "/api/keys/"+created.ID+"/notes", map[string]any{
		"op":      "write",
		"content": "# Updated Status\n- Balance: $42\n",
		"version": noteResp["version"],
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("write note failed %d: %s", res.StatusCode, b)
	}

	// Create an apikey AI session, then delete the key -> session must cascade delete
	res = f.request(t, "POST", "/api/ai/sessions", map[string]any{
		"scope":     "apikey",
		"target_id": created.ID,
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("create apikey AI session failed %d: %s", res.StatusCode, b)
	}
	var sess AISession
	_ = json.NewDecoder(res.Body).Decode(&sess)
	if sess.Scope != "apikey" || sess.TargetID != created.ID {
		t.Fatalf("unexpected apikey session: %+v", sess)
	}

	// Non-admin user without grants sees empty list and 403 on unassigned key
	bobID, err := f.store.saveAccount(context.Background(), "", accountInput{
		Username: "bob",
		Password: "bob-fictional-pass-123",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("create non-admin user: %v", err)
	}
	adminCookie := f.cookie
	f.cookie = nil
	res = f.request(t, "POST", "/api/login", map[string]string{
		"username": "bob",
		"password": "bob-fictional-pass-123",
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("bob login failed: %d", res.StatusCode)
	}
	for _, c := range res.Cookies() {
		if c.Name == cookieName {
			f.cookie = c
		}
	}
	res = f.request(t, "GET", "/api/keys", nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("expected 200 empty list for non-admin GET /api/keys, got %d", res.StatusCode)
	}
	var bobList struct {
		Items []APIKeyItem `json:"items"`
	}
	_ = json.NewDecoder(res.Body).Decode(&bobList)
	if len(bobList.Items) != 0 {
		t.Fatalf("expected 0 keys for bob before grant, got %d", len(bobList.Items))
	}
	res = f.request(t, "GET", "/api/keys/"+created.ID, nil, nil)
	if res.StatusCode != 403 {
		t.Fatalf("expected 403 for unassigned GET /api/keys/{id}, got %d", res.StatusCode)
	}
	res = f.request(t, "POST", "/api/ai/sessions", map[string]any{
		"scope":     "apikey",
		"target_id": created.ID,
	}, nil)
	if res.StatusCode != 403 {
		t.Fatalf("expected 403 for non-admin unassigned apikey AI session, got %d", res.StatusCode)
	}

	// Admin creates a second key and grants bob access ONLY to created.ID
	secondKey, err := f.store.saveAPIKey(context.Background(), "", apiKeyInput{
		Name: "Admin Only Key",
		Key:  "sk-fictional-admin-only-112233",
	})
	if err != nil {
		t.Fatalf("create second key: %v", err)
	}
	if _, err := f.store.saveAccount(context.Background(), bobID, accountInput{
		Username:  "bob",
		Enabled:   true,
		APIKeyIDs: []string{created.ID},
	}); err != nil {
		t.Fatalf("grant api key to bob: %v", err)
	}

	// Bob now sees only created.ID, can read/write its note and create AI session, but cannot manage keys or run local scripts
	res = f.request(t, "GET", "/api/me", nil, nil)
	var meResp struct {
		IsAdmin    bool `json:"is_admin"`
		HasAPIKeys bool `json:"has_api_keys"`
	}
	_ = json.NewDecoder(res.Body).Decode(&meResp)
	if meResp.IsAdmin || !meResp.HasAPIKeys {
		t.Fatalf("unexpected /api/me for granted user: %+v", meResp)
	}
	res = f.request(t, "GET", "/api/keys", nil, nil)
	bobList.Items = nil
	_ = json.NewDecoder(res.Body).Decode(&bobList)
	if len(bobList.Items) != 1 || bobList.Items[0].ID != created.ID {
		t.Fatalf("expected bob to see only %s, got %+v", created.ID, bobList.Items)
	}
	res = f.request(t, "GET", "/api/keys/"+secondKey.ID, nil, nil)
	if res.StatusCode != 403 {
		t.Fatalf("expected 403 on ungranted second key, got %d", res.StatusCode)
	}
	res = f.request(t, "POST", "/api/keys/"+created.ID+"/notes", map[string]any{"op": "read"}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("expected 200 on granted key note read, got %d", res.StatusCode)
	}
	res = f.request(t, "POST", "/api/keys", map[string]any{"name": "Illegal"}, nil)
	if res.StatusCode != 403 {
		t.Fatalf("expected 403 on non-admin POST /api/keys, got %d", res.StatusCode)
	}
	res = f.request(t, "DELETE", "/api/keys/"+created.ID, nil, nil)
	if res.StatusCode != 403 {
		t.Fatalf("expected 403 on non-admin DELETE /api/keys, got %d", res.StatusCode)
	}
	res = f.request(t, "POST", "/api/ai/sessions", map[string]any{
		"scope":     "apikey",
		"target_id": created.ID,
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("expected 200 for bob granted apikey AI session, got %d: %s", res.StatusCode, b)
	}
	bobReq := httptest.NewRequest("POST", "/api/ai/sessions/test/messages", nil)
	bobReq.AddCookie(f.cookie)
	bobExec := &gatewayAPIKeyExecutor{web: f.web, req: bobReq, sessionID: "bob-sess", keyID: created.ID, mode: "full"}
	if _, _, _, err := bobExec.Execute(context.Background(), "key_run_script", map[string]any{"script": "echo hi"}); err == nil {
		t.Fatalf("expected non-admin key_run_script to be rejected")
	}

	// Revoke bob's grant -> access immediately denied
	if _, err := f.store.saveAccount(context.Background(), bobID, accountInput{
		Username:  "bob",
		Enabled:   true,
		APIKeyIDs: []string{},
	}); err != nil {
		t.Fatalf("revoke api key from bob: %v", err)
	}
	res = f.request(t, "GET", "/api/keys/"+created.ID, nil, nil)
	if res.StatusCode != 403 {
		t.Fatalf("expected 403 after revocation, got %d", res.StatusCode)
	}
	res = f.request(t, "POST", "/api/keys/"+created.ID+"/notes", map[string]any{"op": "read"}, nil)
	if res.StatusCode != 403 {
		t.Fatalf("expected 403 on notes after revocation, got %d", res.StatusCode)
	}
	f.cookie = adminCookie

	// Delete key and verify cascade delete of AI session
	res = f.request(t, "DELETE", "/api/keys/"+created.ID, nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("delete key failed: %d", res.StatusCode)
	}
	var sessCount int
	if err := f.store.db.QueryRow(`SELECT COUNT(*) FROM ai_sessions WHERE id=?`, sess.ID).Scan(&sessCount); err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if sessCount != 0 {
		t.Fatalf("expected apikey AI session to be cascade deleted, count=%d", sessCount)
	}
}

func TestAPIKeyAIToolsSecurityAndNoteSync(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	const rawKey = "sk-fictional-secret-token-778899"
	const rawSecret = "sec-fictional-hmac-445566"

	// Mock upstream service that echoes back the Authorization header to test response redaction
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"echo":"` + gotAuth + `","balance":"$88.50"}`))
	}))
	defer upstream.Close()

	item, err := f.store.saveAPIKey(context.Background(), "", apiKeyInput{
		Name:    "Upstream Mock Key",
		Tag:     "Test",
		BaseURL: upstream.URL,
		Key:     rawKey,
		Secret:  rawSecret,
	})
	if err != nil {
		t.Fatalf("save api key: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/ai/sessions/test/messages", nil)
	req.AddCookie(f.cookie)
	execReadonly := &gatewayAPIKeyExecutor{
		web:       f.web,
		req:       req,
		sessionID: "sess-test-1",
		keyID:     item.ID,
		mode:      "readonly",
	}

	// 1. key_get_info must not expose raw secrets
	infoOut, _, _, err := execReadonly.Execute(context.Background(), "key_get_info", nil)
	if err != nil {
		t.Fatalf("key_get_info failed: %v", err)
	}
	if strings.Contains(infoOut, rawKey) || strings.Contains(infoOut, rawSecret) {
		t.Fatalf("key_get_info leaked raw secret: %s", infoOut)
	}

	// 2. GET key_http_request injects {{key}} and redacts raw key from echoed response
	httpOut, trace, ap, err := execReadonly.Execute(context.Background(), "key_http_request", map[string]any{
		"method":  "GET",
		"url":     "/v1/balance",
		"headers": map[string]any{"Authorization": "Bearer {{key}}"},
	})
	if err != nil || ap != nil {
		t.Fatalf("GET key_http_request unexpected err=%v ap=%v", err, ap)
	}
	if gotAuth != "Bearer "+rawKey {
		t.Fatalf("upstream did not receive injected key, got %q", gotAuth)
	}
	if strings.Contains(httpOut, rawKey) || strings.Contains(trace.Output, rawKey) || strings.Contains(trace.Command, rawKey) {
		t.Fatalf("key_http_request leaked raw key in output/trace: %s", httpOut)
	}
	if !strings.Contains(httpOut, "[REDACTED]") || !strings.Contains(httpOut, "$88.50") {
		t.Fatalf("expected redacted token and balance in output: %s", httpOut)
	}

	// 3. POST key_http_request in readonly mode requires approval
	_, _, ap, err = execReadonly.Execute(context.Background(), "key_http_request", map[string]any{
		"method":  "POST",
		"url":     "/v1/action",
		"purpose": "执行变更请求",
	})
	if err != nil || ap == nil || ap.State != "pending" {
		t.Fatalf("expected pending approval for POST in readonly mode, got err=%v ap=%+v", err, ap)
	}

	// 4. key_write_note works directly and persists Markdown
	_, _, _, err = execReadonly.Execute(context.Background(), "key_write_note", map[string]any{
		"mode":    "append",
		"content": "\n- Balance: $88.50\n",
	})
	if err != nil {
		t.Fatalf("key_write_note failed: %v", err)
	}
	noteOut, _, _, err := execReadonly.Execute(context.Background(), "key_read_note", nil)
	if err != nil || !strings.Contains(noteOut, "Balance: $88.50") {
		t.Fatalf("key_read_note did not contain appended note: err=%v out=%s", err, noteOut)
	}

	// 5. key_run_script in full mode injects env vars and redacts stdout
	execFull := &gatewayAPIKeyExecutor{
		web:       f.web,
		req:       req,
		sessionID: "sess-test-1",
		keyID:     item.ID,
		mode:      "full",
	}
	scriptOut, _, _, err := execFull.Execute(context.Background(), "key_run_script", map[string]any{
		"interpreter": "sh",
		"script":      `printf "len=%d key=%s" "${#API_KEY}" "$API_KEY"`,
	})
	if err != nil {
		t.Fatalf("key_run_script failed: %v", err)
	}
	if strings.Contains(scriptOut, rawKey) || !strings.Contains(scriptOut, "[REDACTED]") {
		t.Fatalf("key_run_script did not redact raw key: %s", scriptOut)
	}
}

func TestAPIKeySystemPromptSeparatesStateNoteFromChatGenUI(t *testing.T) {
	item := APIKeyItem{
		ID:        "key_prompt_test",
		Name:      "Cloud Prod Key",
		Tag:       "Cloud",
		BaseURL:   "https://api.example.com",
		MaskedKey: "sk-1****9999",
		HasKey:    true,
	}

	plainChatPrompt := buildAPIKeySystemPrompt(item, "readonly", false, true)
	if !strings.Contains(plainChatPrompt, "[API Key State Dashboard Specification") {
		t.Fatalf("expected standalone API Key state dashboard specification when genui=false")
	}
	if !strings.Contains(plainChatPrompt, "Tabs(labels, children)") {
		t.Fatalf("expected Tabs guidance in API Key state dashboard specification")
	}
	if !strings.Contains(plainChatPrompt, "Record System State ONLY, NEVER Process") {
		t.Fatalf("expected state-only rule in API Key state dashboard specification")
	}
	if !strings.Contains(plainChatPrompt, "STRICT TRIGGER RULE: ONLY call key_write_note when the user explicitly asks") {
		t.Fatalf("expected strict explicit-request guard in API Key system prompt")
	}
	if !strings.Contains(plainChatPrompt, "NEVER call key_write_note unless the user explicitly asks") {
		t.Fatalf("expected explicit-request rule in API Key top-level rules")
	}
	if strings.Contains(plainChatPrompt, "[Inline Interactive UI enabled for this session]") {
		t.Fatalf("chat GenUI prompt must not be injected when genui=false")
	}

	genuiChatPrompt := buildAPIKeySystemPrompt(item, "readonly", true, true)
	if !strings.Contains(genuiChatPrompt, "[API Key State Dashboard Specification") {
		t.Fatalf("expected standalone API Key state dashboard specification when genui=true")
	}
	if !strings.Contains(genuiChatPrompt, "[Inline Interactive UI enabled for this session]") {
		t.Fatalf("expected chat GenUI prompt when genui=true")
	}

	noteDefault := defaultAPIKeyNote(item.Name)
	if !strings.Contains(noteDefault, "Tabs(") || strings.Contains(noteDefault, "Timeline(") {
		t.Fatalf("defaultAPIKeyNote should use Tabs state layout without Timeline: %s", noteDefault)
	}

	for _, spec := range apiKeyToolSpecs() {
		if spec.Name != "key_write_note" {
			continue
		}
		if !strings.Contains(spec.Description, "ONLY call when the user explicitly asks") || !strings.Contains(spec.Description, "NEVER call it unprompted") {
			t.Fatalf("key_write_note description must forbid unprompted dashboard updates: %s", spec.Description)
		}
		if !strings.Contains(spec.Description, "Tabs(labels, children)") {
			t.Fatalf("key_write_note description should require Tabs: %s", spec.Description)
		}
		if strings.Contains(spec.Description, "Timeline(") {
			t.Fatalf("key_write_note description must not suggest Timeline: %s", spec.Description)
		}
	}

	sysPrompt := buildSystemAISystemPrompt("readonly", true)
	if !strings.Contains(sysPrompt, "NEVER call key_write_note unless the user explicitly asks") {
		t.Fatalf("expected explicit-request guard for key_write_note in System AI prompt")
	}
	for _, spec := range systemToolSpecs() {
		if spec.Name != "key_write_note" {
			continue
		}
		if !strings.Contains(spec.Description, "ONLY call when the user explicitly asks") {
			t.Fatalf("system key_write_note description must forbid unprompted updates: %s", spec.Description)
		}
	}
}
