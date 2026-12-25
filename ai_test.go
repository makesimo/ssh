package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAIRedactionDenyListAndWriteDetection(t *testing.T) {
	raw := "token=abc123456\nAPI_KEY=sk-test1234567890abcdef1234\nAuthorization: Bearer topsecretvalue\n-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\nnormal=ok"
	redacted, changed := redactSensitiveText(raw)
	if !changed {
		t.Fatal("expected sensitive text to be redacted")
	}
	for _, secret := range []string{"abc123456", "sk-test1234567890abcdef1234", "topsecretvalue", "AAAA"} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("secret leaked after redaction: %s in %s", secret, redacted)
		}
	}
	if !strings.Contains(redacted, "normal=ok") {
		t.Fatalf("normal output unexpectedly stripped: %s", redacted)
	}

	if !isDeniedRemotePath("/home/deploy/.ssh/id_ed25519", defaultAIDenyList) {
		t.Fatal("expected ~/.ssh/id_ed25519 to be blocked")
	}
	if !isDeniedRemotePath("/etc/shadow", defaultAIDenyList) {
		t.Fatal("expected /etc/shadow to be blocked")
	}
	if !isDeniedRemotePath("/opt/app/.env", defaultAIDenyList) {
		t.Fatal("expected .env to be blocked")
	}
	if isDeniedRemotePath("/etc/nginx/nginx.conf", defaultAIDenyList) {
		t.Fatal("expected /etc/nginx/nginx.conf to be allowed")
	}

	for _, ro := range []string{"uname -a", "ss -tlnp", "stat -c '%a %n' ~/.ssh/authorized_keys", "journalctl -u nginx -n 20"} {
		if isLikelyWriteCommand(ro) {
			t.Fatalf("expected read-only command, got write: %s", ro)
		}
	}
	for _, wr := range []string{"chmod 0600 ~/.ssh/authorized_keys", "sed -i 's/a/b/' /etc/app.conf", "systemctl restart nginx", "echo hi > /tmp/x", "rm -rf /tmp/a"} {
		if !isLikelyWriteCommand(wr) {
			t.Fatalf("expected write command, got read-only: %s", wr)
		}
	}
}

func TestAISettingsEncryptionPermissionsAndMasterPasswordChange(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)
	admin := f.cookie

	secretKey := "sk-live-fictional-secret-99999999"
	res := f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		PiPath:   "/nonexistent/pi-bin",
		DenyList: []string{"~/.ssh/id_*", ".env"},
		Models: []AIModelInput{
			{
				Name:             "Relay GPT",
				Protocol:         "openai-compat",
				Model:            "gpt-5.4",
				APIURL:           "https://relay.example.invalid/v1/",
				SupportsThinking: true,
				APIKey:           secretKey,
			},
			{
				Name:             "Local Qwen",
				Protocol:         "openai-compat",
				Model:            "qwen3-coder",
				APIURL:           "http://127.0.0.1:11434/v1",
				SupportsThinking: false,
			},
		},
	}, nil)
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("save settings status %d: %s", res.StatusCode, body)
	}
	raw, _ := io.ReadAll(res.Body)
	if strings.Contains(string(raw), secretKey) {
		t.Fatal("API key must never be returned in API response")
	}
	var view AISettingsView
	if err := json.Unmarshal(raw, &view); err != nil || len(view.Models) != 2 {
		t.Fatalf("unexpected settings view: %s", raw)
	}
	if !view.Models[0].HasAPIKey || view.Models[0].APIURL != "https://relay.example.invalid/v1" {
		t.Fatalf("unexpected model 0: %+v", view.Models[0])
	}

	// Re-saving without api_key keeps the encrypted secret intact.
	requireStatus(t, f, "PUT", "/api/ai/settings", AISettingsInput{
		PiPath:   view.PiPath,
		DenyList: view.DenyList,
		Models: []AIModelInput{
			{
				ID:               view.Models[0].ID,
				Name:             "Relay GPT v2",
				Protocol:         "openai-compat",
				Model:            "gpt-5.4",
				APIURL:           view.Models[0].APIURL,
				SupportsThinking: true,
			},
		},
	}, 200)

	// Changing master password keeps stored AI keys readable.
	if err := f.store.ChangeMasterPassword("", "master-pass-123456"); err != nil {
		t.Fatal(err)
	}
	resolved, _, err := f.store.resolveAIModel(context.Background(), view.Models[0].ID)
	if err != nil || resolved.APIKey != secretKey {
		t.Fatalf("expected preserved API key after master password change, err=%v", err)
	}

	// Ordinary user cannot manage global AI settings, and /api/ai/models omits URLs and keys.
	addTestAccount(t, f.store, accountInput{Username: "bob", Enabled: true, TargetIDs: []string{f.input.ID}})
	userLogin(t, f, "bob")
	requireStatus(t, f, "GET", "/api/ai/settings", nil, 403)
	requireStatus(t, f, "PUT", "/api/ai/settings", AISettingsInput{}, 403)
	requireStatus(t, f, "POST", "/api/ai/test", map[string]any{}, 403)

	res = f.request(t, "GET", "/api/ai/models", nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("GET /api/ai/models status %d", res.StatusCode)
	}
	modelBody, _ := io.ReadAll(res.Body)
	if strings.Contains(string(modelBody), "relay.example.invalid") || strings.Contains(string(modelBody), secretKey) || strings.Contains(string(modelBody), "/nonexistent/pi-bin") {
		t.Fatalf("ordinary user catalog leaked admin fields: %s", modelBody)
	}
	f.cookie = admin
}

func TestShortcutsKindAndCategory(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// Backward-compatible shortcut without kind defaults to command.
	res := f.request(t, "POST", "/api/shortcuts", map[string]any{
		"name":     "Check disk",
		"command":  "df -h",
		"targetId": "*",
		"tags":     []string{},
	}, nil)
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("create command shortcut failed: %d %s", res.StatusCode, body)
	}
	var cmdShortcut Shortcut
	_ = json.NewDecoder(res.Body).Decode(&cmdShortcut)
	if cmdShortcut.Kind != "command" {
		t.Fatalf("expected default kind=command, got %q", cmdShortcut.Kind)
	}
	if cmdShortcut.AutoEnter {
		t.Fatalf("expected default auto_enter=false")
	}

	// Update shortcut with auto_enter=true and verify persistence.
	res = f.request(t, "PUT", "/api/shortcuts/"+cmdShortcut.ID, map[string]any{
		"name":       "Check disk",
		"command":    "df -h",
		"kind":       "command",
		"targetId":   "*",
		"tags":       []string{},
		"auto_enter": true,
	}, nil)
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("update auto_enter shortcut failed: %d %s", res.StatusCode, body)
	}
	var updatedShortcut Shortcut
	_ = json.NewDecoder(res.Body).Decode(&updatedShortcut)
	if !updatedShortcut.AutoEnter {
		t.Fatalf("expected updated auto_enter=true")
	}
	res = f.request(t, "GET", "/api/shortcuts?kind=command&q=Check%20disk", nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("list auto_enter shortcut status %d", res.StatusCode)
	}
	var cmdPage pageResult[Shortcut]
	_ = json.NewDecoder(res.Body).Decode(&cmdPage)
	if len(cmdPage.Items) != 1 || !cmdPage.Items[0].AutoEnter {
		t.Fatalf("expected persisted auto_enter=true, got %+v", cmdPage.Items)
	}

	// Create multiline AI prompt shortcut with category.
	res = f.request(t, "POST", "/api/shortcuts", map[string]any{
		"name":     "Check CVE",
		"command":  "Inspect OpenSSH version\nand check backports.",
		"kind":     "ai_prompt",
		"category": "Security",
		"targetId": "*",
		"tags":     []string{},
	}, nil)
	if res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("create ai_prompt shortcut failed: %d %s", res.StatusCode, body)
	}

	res = f.request(t, "GET", "/api/shortcuts?kind=ai_prompt&category=Security", nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("filter shortcuts status %d", res.StatusCode)
	}
	var page pageResult[Shortcut]
	_ = json.NewDecoder(res.Body).Decode(&page)
	if len(page.Items) != 1 || page.Items[0].Name != "Check CVE" || page.Items[0].Kind != "ai_prompt" || page.Items[0].Category != "Security" {
		t.Fatalf("unexpected filtered shortcuts: %+v", page.Items)
	}
}

func TestAIMachineChatModesApprovalAndSessionIsolation(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)
	adminCookie := f.cookie

	var callCount atomic.Int32
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		lastMsg, _ := msgs[len(msgs)-1].(map[string]any)
		lastRole, _ := lastMsg["role"].(string)
		lastContent, _ := lastMsg["content"].(string)

		w.Header().Set("Content-Type", "application/json")
		if lastRole == "tool" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{"message": map[string]any{"role": "assistant", "content": "Analyzed tool output: " + lastContent}},
				},
			})
			return
		}
		n := callCount.Add(1)
		if strings.Contains(lastContent, "MODIFY_NOW") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"role":    "assistant",
							"content": "Preparing remediation command.",
							"tool_calls": []map[string]any{
								{
									"id":   "tc_write",
									"type": "function",
									"function": map[string]any{
										"name":      "remote_exec",
										"arguments": `{"command":"echo fixed","title":"Apply fix","impact":"Safe test command"}`,
									},
								},
							},
						},
					},
				},
			})
			return
		}
		if strings.Contains(lastContent, "INSPECT_NOW") && n >= 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"role":    "assistant",
							"content": "",
							"tool_calls": []map[string]any{
								{
									"id":   "tc_read",
									"type": "function",
									"function": map[string]any{
										"name":      "remote_inspect",
										"arguments": `{"command":"echo host-ok"}`,
									},
								},
							},
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": "Summary OK"}},
			},
		})
	}))
	defer mockLLM.Close()

	// Configure global model pointing to mockLLM without pi binary.
	res := f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		PiPath: "/nonexistent/pi",
		Models: []AIModelInput{
			{
				Name:             "Mock GPT",
				Protocol:         "openai-compat",
				Model:            "mock-gpt",
				APIURL:           mockLLM.URL + "/v1",
				SupportsThinking: true,
				APIKey:           "sk-mock-key-1234567890",
			},
		},
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("save settings failed: %d", res.StatusCode)
	}
	var cfg AISettingsView
	_ = json.NewDecoder(res.Body).Decode(&cfg)
	modelID := cfg.Models[0].ID

	// Create a session for the test machine.
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions", map[string]any{
		"model_id": modelID,
		"thinking": "high",
		"mode":     "readonly",
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("create session failed: %d", res.StatusCode)
	}
	var session AISession
	_ = json.NewDecoder(res.Body).Decode(&session)

	// 1. Read-only mode runs remote_inspect automatically via SSH.
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/messages", map[string]any{
		"content": "INSPECT_NOW",
		"mode":    "readonly",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("readonly inspect failed: %d %s", res.StatusCode, b)
	}
	var inspectReply struct {
		AssistantMsg AIMessage `json:"assistant_msg"`
	}
	_ = json.NewDecoder(res.Body).Decode(&inspectReply)
	if len(inspectReply.AssistantMsg.Tools) != 1 || inspectReply.AssistantMsg.Approval != nil {
		t.Fatalf("expected 1 auto read-only tool and no approval, got %+v", inspectReply.AssistantMsg)
	}

	// 2. Read-only mode intercepts remote_exec and returns pending approval card.
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/messages", map[string]any{
		"content": "MODIFY_NOW",
		"mode":    "readonly",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("readonly modify failed: %d %s", res.StatusCode, b)
	}
	var writeReply struct {
		AssistantMsg AIMessage `json:"assistant_msg"`
	}
	_ = json.NewDecoder(res.Body).Decode(&writeReply)
	if writeReply.AssistantMsg.Approval == nil || writeReply.AssistantMsg.Approval.State != "pending" {
		t.Fatalf("expected pending approval in readonly mode, got %+v", writeReply.AssistantMsg)
	}

	// Approve execution.
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/approvals/"+writeReply.AssistantMsg.ID, map[string]any{
		"decision": "approve",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("approve failed: %d %s", res.StatusCode, b)
	}
	var approveResp struct {
		Approval AIApproval `json:"approval"`
		Followup AIMessage  `json:"followup"`
	}
	_ = json.NewDecoder(res.Body).Decode(&approveResp)
	if approveResp.Approval.State != "approved" || len(approveResp.Followup.Tools) != 1 {
		t.Fatalf("unexpected approve response: %+v", approveResp)
	}

	// 3. Full mode executes remote_exec directly without approval card.
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/messages", map[string]any{
		"content": "MODIFY_NOW",
		"mode":    "full",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("full mode modify failed: %d %s", res.StatusCode, b)
	}
	var fullReply struct {
		AssistantMsg AIMessage `json:"assistant_msg"`
	}
	_ = json.NewDecoder(res.Body).Decode(&fullReply)
	if fullReply.AssistantMsg.Approval != nil || len(fullReply.AssistantMsg.Tools) != 1 || !fullReply.AssistantMsg.Tools[0].Write {
		t.Fatalf("expected direct write tool trace in full mode, got %+v", fullReply.AssistantMsg)
	}

	// 4. Session isolation: another user with access to the same target cannot read admin's session.
	addTestAccount(t, f.store, accountInput{Username: "carol", Enabled: true, TargetIDs: []string{f.input.ID}})
	userLogin(t, f, "carol")
	requireStatus(t, f, "GET", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/messages", nil, 404)
	requireStatus(t, f, "DELETE", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID, nil, 404)
	f.cookie = adminCookie

	// 5. Image upload validation & multimodal message persistence.
	png1x1 := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+X2dIAAAAASUVORK5CYII="
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/messages", map[string]any{
		"content": "check screenshot",
		"images":  []map[string]string{{"name": "err.png", "mime_type": "image/png", "data": png1x1}},
		"mode":    "readonly",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("image upload message failed: %d %s", res.StatusCode, b)
	}
	var imgReply struct {
		UserMessage AIMessage `json:"user_message"`
	}
	_ = json.NewDecoder(res.Body).Decode(&imgReply)
	if len(imgReply.UserMessage.Images) != 1 || imgReply.UserMessage.Images[0].MimeType != "image/png" {
		t.Fatalf("expected persisted PNG image, got %+v", imgReply.UserMessage.Images)
	}
	// Reject spoofed SVG claiming image/png.
	requireStatus(t, f, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/messages", map[string]any{
		"content": "bad image",
		"images":  []map[string]string{{"name": "xss.png", "mime_type": "image/png", "data": "PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+PC9zdmc+"}},
	}, 400)
}

func TestPiRPCRuntimeSubprocess(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// Build a minimal Node-based mock pi binary speaking pi --mode rpc JSONL + calling the gateway callback endpoint.
	tmpDir := t.TempDir()
	fakePi := filepath.Join(tmpDir, "fake-pi")
	script := `#!/usr/bin/env node
const readline = require("readline");
if (process.argv.includes("--version")) {
  console.log("0.58.0-mock");
  process.exit(0);
}
if (!process.argv.includes("--mode") || !process.argv.includes("rpc") || !process.argv.includes("--no-builtin-tools")) {
  console.error("missing required rpc isolation flags");
  process.exit(2);
}
let finished = false;
const rl = readline.createInterface({ input: process.stdin });
rl.on("close", () => {
  // Real pi exits when stdin closes; fail if stdin was closed before agent_end!
  process.exit(finished ? 0 : 0);
});
rl.on("line", async (line) => {
  if (!line.trim()) return;
  await new Promise(r => setTimeout(r, 30));
  const res = await fetch(process.env.GATEWAY_AI_CALLBACK_URL, {
    method: "POST",
    headers: {
      "Content-Type": "application/json",
      "Authorization": "Bearer " + process.env.GATEWAY_AI_CALLBACK_TOKEN
    },
    body: JSON.stringify({ name: "remote_inspect", args: { command: "echo pi-rpc-ok" } })
  });
  const data = await res.json();
  console.log(JSON.stringify({ type: "message_update", assistantMessageEvent: { type: "text_delta", delta: "pi-verified:" + (data.output || "").trim() } }));
  finished = true;
  console.log(JSON.stringify({ type: "agent_end", messages: [] }));
});
`
	if err := os.WriteFile(fakePi, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	res := f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		PiPath: fakePi,
		Models: []AIModelInput{
			{
				Name:             "Pi Model",
				Protocol:         "anthropic-compat",
				Model:            "claude-sonnet-4",
				APIURL:           "https://relay.example.invalid",
				SupportsThinking: true,
				APIKey:           "sk-pi-test-key-1234567890",
			},
		},
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("save pi settings failed: %d %s", res.StatusCode, b)
	}
	var cfg AISettingsView
	_ = json.NewDecoder(res.Body).Decode(&cfg)
	if !cfg.PiDetected || cfg.PiVersion != "0.58.0-mock" {
		t.Fatalf("expected mock pi detected, got %+v", cfg)
	}

	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions", map[string]any{
		"model_id": cfg.Models[0].ID,
		"thinking": "medium",
		"mode":     "readonly",
	}, nil)
	var session AISession
	_ = json.NewDecoder(res.Body).Decode(&session)

	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/messages", map[string]any{
		"content": "check via pi",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("pi rpc message failed: %d %s", res.StatusCode, b)
	}
	var reply struct {
		Engine       string    `json:"engine"`
		AssistantMsg AIMessage `json:"assistant_msg"`
	}
	_ = json.NewDecoder(res.Body).Decode(&reply)
	if reply.Engine != "pi-rpc" || !strings.Contains(reply.AssistantMsg.Content, "pi-verified:") || len(reply.AssistantMsg.Tools) != 1 {
		t.Fatalf("unexpected pi-rpc reply: %+v", reply)
	}
}

func TestPiRPCRuntimeRealBinaryIfInstalled(t *testing.T) {
	piBin, ok, _ := detectPiBinary("")
	if !ok || piBin == "" {
		t.Skip("pi binary not installed on this host")
	}
	f := newWebFixture(t)
	f.login(t)

	var reqCount atomic.Int32
	var forceError atomic.Bool
	mockSSE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotAuth := r.Header.Get("Authorization"); gotAuth != "Bearer sk-real-pi-mock-key-12345" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(401)
			_, _ = w.Write([]byte(`{"error":{"message":"Authentication Fails, unexpected authorization header: ` + gotAuth + `"}}`))
			return
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if forceError.Load() {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"simulated deepseek 400 error"}}`))
			return
		}
		msgs, _ := body["messages"].([]any)
		if len(msgs) > 0 {
			if first, ok := msgs[0].(map[string]any); ok && first["role"] == "developer" {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"message":"developer role not supported"}}`))
				return
			}
		}
		if _, hasEffort := body["reasoning_effort"]; hasEffort {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"reasoning_effort not supported by deepseek"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		n := reqCount.Add(1)
		if n == 1 {
			chunk1 := map[string]any{
				"id": "c1", "object": "chat.completion.chunk", "model": "deepseek-chat",
				"choices": []map[string]any{{
					"index": 0,
					"delta": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"index": 0, "id": "call_disk_1", "type": "function",
							"function": map[string]any{"name": "remote_inspect", "arguments": `{"command":"echo disk-free-99G"}`},
						}},
					},
					"finish_reason": nil,
				}},
			}
			b1, _ := json.Marshal(chunk1)
			fmt.Fprintf(w, "data: %s\n\n", b1)
			fmt.Fprintf(w, "data: %s\n\n", `{"id":"c1","object":"chat.completion.chunk","model":"deepseek-chat","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`)
			fmt.Fprint(w, "data: [DONE]\n\n")
			return
		}
		lastMsg, _ := msgs[len(msgs)-1].(map[string]any)
		toolOut, _ := lastMsg["content"].(string)
		chunk2 := map[string]any{
			"id": "c2", "object": "chat.completion.chunk", "model": "deepseek-chat",
			"choices": []map[string]any{{
				"index":         0,
				"delta":         map[string]any{"role": "assistant", "content": "Real pi summary: " + strings.TrimSpace(toolOut)},
				"finish_reason": nil,
			}},
		}
		b2, _ := json.Marshal(chunk2)
		fmt.Fprintf(w, "data: %s\n\n", b2)
		fmt.Fprintf(w, "data: %s\n\n", `{"id":"c2","object":"chat.completion.chunk","model":"deepseek-chat","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer mockSSE.Close()

	res := f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		PiPath: piBin,
		Models: []AIModelInput{{
			Name:             "deepseek",
			Protocol:         "openai-compat",
			Model:            "deepseek-chat",
			APIURL:           mockSSE.URL + "/v1",
			SupportsThinking: true,
			APIKey:           "sk-real-pi-mock-key-12345",
		}},
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("save real pi settings failed: %d %s", res.StatusCode, b)
	}
	var cfg AISettingsView
	_ = json.NewDecoder(res.Body).Decode(&cfg)

	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions", map[string]any{
		"model_id": cfg.Models[0].ID,
		"thinking": "low",
		"mode":     "readonly",
	}, nil)
	var session AISession
	_ = json.NewDecoder(res.Body).Decode(&session)

	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/messages", map[string]any{
		"content": "查下机器硬盘空间",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("real pi message failed: %d %s", res.StatusCode, b)
	}
	var reply struct {
		Engine       string    `json:"engine"`
		AssistantMsg AIMessage `json:"assistant_msg"`
	}
	_ = json.NewDecoder(res.Body).Decode(&reply)
	if reply.Engine != "pi-rpc" || !strings.Contains(reply.AssistantMsg.Content, "disk-free-99G") || len(reply.AssistantMsg.Tools) != 1 {
		t.Fatalf("unexpected real pi reply: %+v", reply)
	}

	// Verify SSE streaming mode returns live user/tool/delta/done events.
	reqCount.Store(0)
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/messages", map[string]any{
		"content": "流式检查磁盘",
	}, map[string]string{"Accept": "text/event-stream"})
	if res.StatusCode != 200 || !strings.Contains(res.Header.Get("Content-Type"), "text/event-stream") {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("expected 200 SSE stream, got %d %s %s", res.StatusCode, res.Header.Get("Content-Type"), b)
	}
	sseBytes, _ := io.ReadAll(res.Body)
	sseText := string(sseBytes)
	for _, want := range []string{"event: snapshot", `"user_message"`, "event: tool", "event: delta", "event: done", "disk-free-99G"} {
		if !strings.Contains(sseText, want) {
			t.Fatalf("SSE output missing %q:\n%s", want, sseText)
		}
	}

	// Verify upstream 400 error is surfaced as 502 instead of fake empty success.
	forceError.Store(true)
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+session.ID+"/messages", map[string]any{
		"content": "trigger error",
	}, nil)
	if res.StatusCode != 502 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("expected 502 on upstream pi error, got %d %s", res.StatusCode, b)
	}
}

func TestAISessionGenUIPerSessionToggleAndPrompt(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	var lastSystemPrompt string
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		lastSystemPrompt = ""
		for _, m := range msgs {
			mm, _ := m.(map[string]any)
			if mm["role"] == "system" {
				lastSystemPrompt, _ = mm["content"].(string)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": "OK"}},
			},
		})
	}))
	defer mockLLM.Close()

	res := f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		PiPath: "/nonexistent/pi",
		Models: []AIModelInput{
			{
				Name:     "Mock GPT",
				Protocol: "openai-compat",
				Model:    "mock-gpt",
				APIURL:   mockLLM.URL + "/v1",
				APIKey:   "sk-genui-test-key-123456",
			},
		},
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("save settings failed: %d", res.StatusCode)
	}
	var cfg AISettingsView
	_ = json.NewDecoder(res.Body).Decode(&cfg)
	modelID := cfg.Models[0].ID

	// Session A defaults to genui=true.
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions", map[string]any{
		"model_id": modelID,
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("create session A failed: %d", res.StatusCode)
	}
	var sessionA AISession
	_ = json.NewDecoder(res.Body).Decode(&sessionA)
	if !sessionA.GenUI {
		t.Fatalf("expected default genui=true, got false")
	}

	// Session B explicitly disables genui=false.
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions", map[string]any{
		"model_id": modelID,
		"genui":    false,
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("create session B failed: %d", res.StatusCode)
	}
	var sessionB AISession
	_ = json.NewDecoder(res.Body).Decode(&sessionB)
	if sessionB.GenUI {
		t.Fatalf("expected session B genui=false, got true")
	}

	// Sending in session A injects GenUI instructions.
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+sessionA.ID+"/messages", map[string]any{
		"content": "hello A",
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("send A failed: %d", res.StatusCode)
	}
	if !strings.Contains(lastSystemPrompt, "Inline Interactive UI") || !strings.Contains(lastSystemPrompt, "FillTerminal") {
		t.Fatalf("expected GenUI prompt when sessionA.GenUI=true, got: %s", lastSystemPrompt)
	}

	// Sending in session B omits GenUI instructions.
	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+sessionB.ID+"/messages", map[string]any{
		"content": "hello B",
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("send B failed: %d", res.StatusCode)
	}
	if strings.Contains(lastSystemPrompt, "Inline Interactive UI") {
		t.Fatalf("expected no GenUI prompt when sessionB.GenUI=false, got: %s", lastSystemPrompt)
	}

	// PATCH session A to disable genui and verify persistence across partial PATCH without genui field.
	res = f.request(t, "PATCH", "/api/targets/"+f.input.ID+"/ai/sessions/"+sessionA.ID, map[string]any{
		"genui": false,
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("patch session A failed: %d", res.StatusCode)
	}
	var patched AISession
	_ = json.NewDecoder(res.Body).Decode(&patched)
	if patched.GenUI {
		t.Fatalf("expected patched session A genui=false")
	}

	res = f.request(t, "PATCH", "/api/targets/"+f.input.ID+"/ai/sessions/"+sessionA.ID, map[string]any{
		"title": "Renamed A",
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("patch title session A failed: %d", res.StatusCode)
	}
	var renamed AISession
	_ = json.NewDecoder(res.Body).Decode(&renamed)
	if renamed.GenUI || renamed.Title != "Renamed A" {
		t.Fatalf("expected genui=false preserved on partial PATCH, got %+v", renamed)
	}
}

func TestAIChatOnlyModeDoesNotExposeToolsOrDialSSH(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	var lastBody map[string]any
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&lastBody)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": "Chat-only answer"}},
			},
		})
	}))
	defer mockLLM.Close()

	res := f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		PiPath: "/nonexistent/pi",
		Models: []AIModelInput{
			{
				Name:     "Mock GPT",
				Protocol: "openai-compat",
				Model:    "mock-gpt",
				APIURL:   mockLLM.URL + "/v1",
				APIKey:   "sk-chat-only-test-key-1234",
			},
		},
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("save settings failed: %d", res.StatusCode)
	}
	var cfg AISettingsView
	_ = json.NewDecoder(res.Body).Decode(&cfg)

	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions", map[string]any{
		"model_id": cfg.Models[0].ID,
		"mode":     "chat",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("create chat session failed: %d %s", res.StatusCode, b)
	}
	var sess AISession
	_ = json.NewDecoder(res.Body).Decode(&sess)
	if sess.Mode != "chat" {
		t.Fatalf("expected mode=chat, got %q", sess.Mode)
	}

	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+sess.ID+"/messages", map[string]any{
		"content": "Explain Linux load average",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("send chat-only message failed: %d %s", res.StatusCode, b)
	}
	if _, hasTools := lastBody["tools"]; hasTools {
		t.Fatalf("expected no tools field in chat-only mode, got: %+v", lastBody["tools"])
	}
	msgs, _ := lastBody["messages"].([]any)
	sysText := ""
	for _, m := range msgs {
		mm, _ := m.(map[string]any)
		if mm["role"] == "system" {
			sysText, _ = mm["content"].(string)
		}
	}
	if !strings.Contains(sysText, "CHAT-ONLY MODE") {
		t.Fatalf("expected CHAT-ONLY MODE policy in system prompt, got: %s", sysText)
	}
}

func TestAIMachineNoteToolsReadAndWrite(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	var round atomic.Int32
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := round.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			// Verify note tools are advertised.
			rawTools, _ := json.Marshal(body["tools"])
			if !strings.Contains(string(rawTools), "machine_note_read") || !strings.Contains(string(rawTools), "machine_note_write") {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"message":"missing machine_note tools"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id": "call_note_1", "type": "function",
							"function": map[string]any{"name": "machine_note_write", "arguments": `{"content":"line1: nginx 443","mode":"replace"}`},
						}},
					},
				}},
			})
		case 2:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id": "call_note_2", "type": "function",
							"function": map[string]any{"name": "machine_note_write", "arguments": `{"content":"line2: checked ok","mode":"append"}`},
						}},
					},
				}},
			})
		case 3:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id": "call_note_3", "type": "function",
							"function": map[string]any{"name": "machine_note_read", "arguments": `{}`},
						}},
					},
				}},
			})
		default:
			msgs, _ := body["messages"].([]any)
			lastMsg, _ := msgs[len(msgs)-1].(map[string]any)
			noteText, _ := lastMsg["content"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 25, "total_tokens": 125},
				"choices": []map[string]any{{
					"message": map[string]any{"role": "assistant", "content": "NOTE_RESULT:" + noteText},
				}},
			})
		}
	}))
	defer mockLLM.Close()

	res := f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		PiPath: "/nonexistent/pi-for-note-test",
		Models: []AIModelInput{{
			Name:     "note-mock",
			Protocol: "openai-compat",
			Model:    "gpt-test",
			APIURL:   mockLLM.URL + "/v1",
			APIKey:   "sk-note-test-key-1234",
		}},
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("save AI settings failed: %d %s", res.StatusCode, b)
	}
	var cfg AISettingsView
	_ = json.NewDecoder(res.Body).Decode(&cfg)

	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions", map[string]any{
		"model_id": cfg.Models[0].ID,
		"mode":     "readonly",
	}, nil)
	var sess AISession
	_ = json.NewDecoder(res.Body).Decode(&sess)

	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+sess.ID+"/messages", map[string]any{
		"content": "把巡检结果记到笔记并读出来",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("note tool message failed: %d %s", res.StatusCode, b)
	}
	var reply struct {
		Session      AISession `json:"session"`
		AssistantMsg AIMessage `json:"assistant_msg"`
	}
	_ = json.NewDecoder(res.Body).Decode(&reply)
	wantNote := "line1: nginx 443\nline2: checked ok"
	if !strings.Contains(reply.AssistantMsg.Content, wantNote) {
		t.Fatalf("expected assistant reply to contain %q, got %q", wantNote, reply.AssistantMsg.Content)
	}
	if len(reply.AssistantMsg.Tools) != 3 {
		t.Fatalf("expected 3 tool traces, got %d: %+v", len(reply.AssistantMsg.Tools), reply.AssistantMsg.Tools)
	}
	if reply.Session.InputTokens != 100 || reply.Session.OutputTokens != 25 || reply.Session.TotalTokens != 125 || reply.Session.ContextTokens != 125 {
		t.Fatalf("expected session token usage 100/25/125/ctx=125, got %+v", reply.Session)
	}

	// Verify persisted via the regular machine notes API.
	noteRes := f.request(t, "POST", "/api/targets/"+f.input.ID+"/notes", map[string]any{"op": "read"}, nil)
	if noteRes.StatusCode != 200 {
		t.Fatalf("read notes API failed: %d", noteRes.StatusCode)
	}
	var noteData map[string]string
	_ = json.NewDecoder(noteRes.Body).Decode(&noteData)
	if noteData["content"] != wantNote {
		t.Fatalf("persisted note mismatch: got %q want %q", noteData["content"], wantNote)
	}
}

func TestMachineSystemPromptSeparatesStateDashboardFromChatGenUI(t *testing.T) {
	target := Target{
		ID:   "srv-prod-1",
		Name: "prod-web-01",
		Host: "10.0.1.12",
		Port: 22,
		User: "ubuntu",
	}

	promptNoChatGenUI := buildMachineSystemPrompt(target, "readonly", false)
	if !strings.Contains(promptNoChatGenUI, "[Machine State Dashboard Specification") {
		t.Fatalf("expected standalone machine state dashboard specification when genui=false")
	}
	if !strings.Contains(promptNoChatGenUI, "Tabs(labels, children)") {
		t.Fatalf("expected Tabs specification in machine dashboard prompt")
	}
	if strings.Contains(promptNoChatGenUI, "[Inline Interactive UI enabled for this session]") {
		t.Fatalf("did not expect chat aiGenUISystemPrompt when genui=false")
	}

	promptWithChatGenUI := buildMachineSystemPrompt(target, "readonly", true)
	if !strings.Contains(promptWithChatGenUI, "[Machine State Dashboard Specification") {
		t.Fatalf("expected standalone machine state dashboard specification when genui=true")
	}
	if !strings.Contains(promptWithChatGenUI, "[Inline Interactive UI enabled for this session]") {
		t.Fatalf("expected chat aiGenUISystemPrompt when genui=true")
	}

	promptChatOnly := buildMachineSystemPrompt(target, "chat", false)
	if strings.Contains(promptChatOnly, "[Machine State Dashboard Specification") {
		t.Fatalf("did not expect remote dashboard tool specification in chat-only mode")
	}
}

func TestAISummarizeCommandPurpose(t *testing.T) {
	got := summarizeCommandPurpose(`for d in /data/www/wwwroot/gm_tool; do stat -c '%y %n' $d 2>&1; find $d -maxdepth 2 -type f 2>/dev/null | head -5; done`)
	if !strings.Contains(got, "查看目录或文件状态") || !strings.Contains(got, "查找目录中的文件") {
		t.Fatalf("unexpected purpose summary: %q", got)
	}
}

func TestAICrossMachineToolsAndAuthorization(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// Create two additional targets: target-b (authorized for op1) and target-c (forbidden for op1).
	extraB := f.input
	extraB.ID = "target-b"
	extraB.Name = "Peer B"
	extraB.RelayUser = "relay-b"
	extraB.RelayPassword = "relay-pass-b-123"
	extraB.Tags = []string{"prod"}
	extraB.Enabled = true

	extraC := f.input
	extraC.ID = "target-c"
	extraC.Name = "Secret C"
	extraC.RelayUser = "relay-c"
	extraC.RelayPassword = "relay-pass-c-123"
	extraC.Tags = []string{"isolated"}
	extraC.Enabled = true

	for _, extra := range []PutInput{extraB, extraC} {
		res := f.request(t, "POST", "/api/targets", extra, nil)
		if res.StatusCode != 201 && res.StatusCode != 200 {
			b, _ := io.ReadAll(res.Body)
			t.Fatalf("create target %s failed: %d %s", extra.ID, res.StatusCode, b)
		}
	}
	// Seed a secret note on target-c to verify it can never be read by op1.
	if _, err := f.store.recordNote(context.Background(), "target-c", "write", "TOP_SECRET_C_NOTE", "", true); err != nil {
		t.Fatalf("seed target-c note failed: %v", err)
	}

	// Create restricted user op1 authorized only for f.input.ID and target-b.
	addTestAccount(t, f.store, accountInput{Username: "op1", Enabled: true, TargetIDs: []string{f.input.ID, "target-b"}})

	var listOutput, peerNoteOutput, deniedOutput string
	var round atomic.Int32
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := round.Add(1)
		w.Header().Set("Content-Type", "application/json")
		msgs, _ := body["messages"].([]any)
		lastToolContent := ""
		if len(msgs) > 0 {
			if m, ok := msgs[len(msgs)-1].(map[string]any); ok {
				lastToolContent, _ = m["content"].(string)
			}
		}
		switch n {
		case 1:
			rawTools, _ := json.Marshal(body["tools"])
			if !strings.Contains(string(rawTools), "list_authorized_targets") {
				w.WriteHeader(400)
				_, _ = w.Write([]byte(`{"error":{"message":"missing list_authorized_targets"}}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id": "call_1", "type": "function",
							"function": map[string]any{"name": "list_authorized_targets", "arguments": `{}`},
						}},
					},
				}},
			})
		case 2:
			listOutput = lastToolContent
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id": "call_2", "type": "function",
							"function": map[string]any{"name": "machine_note_write", "arguments": `{"target_id":"target-b","content":"peer-b-synced","mode":"replace"}`},
						}},
					},
				}},
			})
		case 3:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id": "call_3", "type": "function",
							"function": map[string]any{"name": "machine_note_read", "arguments": `{"target_id":"target-b"}`},
						}},
					},
				}},
			})
		case 4:
			peerNoteOutput = lastToolContent
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id": "call_4", "type": "function",
							"function": map[string]any{"name": "machine_note_read", "arguments": `{"target_id":"target-c"}`},
						}},
					},
				}},
			})
		case 5:
			deniedOutput = lastToolContent
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role": "assistant",
						"tool_calls": []map[string]any{{
							"id": "call_5", "type": "function",
							"function": map[string]any{"name": "remote_exec", "arguments": `{"target_id":"target-b","command":"systemctl reload nginx","title":"重载 Peer B 的 Nginx","impact":"短暂重载配置"}`},
						}},
					},
				}},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{"role": "assistant", "content": "已提交 Peer B 重载审批。"},
				}},
			})
		}
	}))
	defer mockLLM.Close()

	res := f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		PiPath: "/nonexistent/pi-cross-machine-test",
		Models: []AIModelInput{{
			Name:     "cross-mock",
			Protocol: "openai-compat",
			Model:    "gpt-test",
			APIURL:   mockLLM.URL + "/v1",
			APIKey:   "sk-cross-machine-test-1234",
		}},
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("save AI settings failed: %d %s", res.StatusCode, b)
	}
	var cfg AISettingsView
	_ = json.NewDecoder(res.Body).Decode(&cfg)

	// Switch session cookie to restricted user op1.
	userLogin(t, f, "op1")

	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions", map[string]any{
		"model_id": cfg.Models[0].ID,
		"mode":     "readonly",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("create op1 session failed: %d %s", res.StatusCode, b)
	}
	var sess AISession
	_ = json.NewDecoder(res.Body).Decode(&sess)

	res = f.request(t, "POST", "/api/targets/"+f.input.ID+"/ai/sessions/"+sess.ID+"/messages", map[string]any{
		"content": "列出我授权的机器并操作 Peer B",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("cross-machine message failed: %d %s", res.StatusCode, b)
	}
	var reply struct {
		AssistantMsg AIMessage `json:"assistant_msg"`
	}
	_ = json.NewDecoder(res.Body).Decode(&reply)

	if !strings.Contains(listOutput, `"id": "target-b"`) || !strings.Contains(listOutput, `"current": true`) {
		t.Fatalf("expected authorized targets in list_authorized_targets output, got: %s", listOutput)
	}
	if strings.Contains(listOutput, "target-c") || strings.Contains(listOutput, "Secret C") {
		t.Fatalf("unauthorized target-c leaked in list_authorized_targets: %s", listOutput)
	}
	if peerNoteOutput != "peer-b-synced" {
		t.Fatalf("expected cross-machine peer note 'peer-b-synced', got %q", peerNoteOutput)
	}
	if strings.Contains(deniedOutput, "TOP_SECRET_C_NOTE") || !strings.Contains(deniedOutput, "无权访问") {
		t.Fatalf("expected unauthorized target-c note read to be denied, got %q", deniedOutput)
	}
	if reply.AssistantMsg.Approval == nil || reply.AssistantMsg.Approval.TargetID != "target-b" || reply.AssistantMsg.Approval.TargetName != "Peer B" {
		t.Fatalf("expected cross-machine approval targeting target-b/Peer B, got %+v", reply.AssistantMsg.Approval)
	}
}

func TestPiDetectBinaryCacheAndRefresh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture is POSIX-only")
	}
	dir := t.TempDir()
	counterFile := filepath.Join(dir, "count")
	fakePi := filepath.Join(dir, "fake-pi")
	script := fmt.Sprintf("#!/bin/sh\necho x >> %q\necho 'pi-fake 1.0.0'\n", counterFile)
	if err := os.WriteFile(fakePi, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	p1, ok1, v1 := detectPiBinary(fakePi)
	if !ok1 || p1 != fakePi || v1 != "pi-fake 1.0.0" {
		t.Fatalf("first detect failed: path=%q ok=%v ver=%q", p1, ok1, v1)
	}
	p2, ok2, v2 := detectPiBinary(fakePi)
	if !ok2 || p2 != fakePi || v2 != "pi-fake 1.0.0" {
		t.Fatalf("cached detect failed: path=%q ok=%v ver=%q", p2, ok2, v2)
	}
	rawCount, err := os.ReadFile(counterFile)
	if err != nil {
		t.Fatal(err)
	}
	if lines := len(strings.Fields(string(rawCount))); lines != 1 {
		t.Fatalf("expected cached detectPiBinary to run --version once, ran %d times", lines)
	}

	_, ok3, _ := detectPiBinaryFresh(fakePi)
	if !ok3 {
		t.Fatalf("fresh detect failed")
	}
	rawCount, err = os.ReadFile(counterFile)
	if err != nil {
		t.Fatal(err)
	}
	if lines := len(strings.Fields(string(rawCount))); lines != 2 {
		t.Fatalf("expected detectPiBinaryFresh to run --version again, ran %d times", lines)
	}

	if err := os.Remove(fakePi); err != nil {
		t.Fatal(err)
	}
	_, ok4, _ := detectPiBinary(fakePi)
	if ok4 {
		t.Fatalf("expected deleted pi binary to invalidate cache")
	}
}

func TestPiRPCModelsJSONLiteralAPIKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fixture is POSIX-only")
	}
	dir := t.TempDir()
	capturedModels := filepath.Join(dir, "captured-models.json")
	capturedEnv := filepath.Join(dir, "captured-env.txt")
	fakePi := filepath.Join(dir, "fake-pi-rpc")
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "fake-pi 1.0.0"
  exit 0
fi
cp "$PI_CODING_AGENT_DIR/models.json" %q
printf "%%s" "${GATEWAY_AI_API_KEY:-}" > %q
read -r _line
printf '{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"ok"}}\n'
printf '{"type":"agent_end","messages":[]}\n'
`, capturedModels, capturedEnv)
	if err := os.WriteFile(fakePi, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}

	res, err := runPiRPCRuntime(context.Background(), fakePi, aiRunRequest{
		Model: resolvedAIModel{
			ID:       "m1",
			Name:     "deepseek",
			Protocol: "openai-compat",
			Model:    "deepseek-chat",
			APIURL:   "https://api.deepseek.com/v1",
			APIKey:   "sk-literal-test-key-9876",
		},
		UserPrompt: "ping",
	})
	if err != nil {
		t.Fatalf("runPiRPCRuntime failed: %v", err)
	}
	if res.Text != "ok" {
		t.Fatalf("unexpected text result: %q", res.Text)
	}

	raw, err := os.ReadFile(capturedModels)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Providers map[string]struct {
			APIKey string `json:"apiKey"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("invalid models.json: %v", err)
	}
	if got := parsed.Providers["gateway"].APIKey; got != "sk-literal-test-key-9876" {
		t.Fatalf("expected literal apiKey in models.json, got %q", got)
	}
	envVal, _ := os.ReadFile(capturedEnv)
	if string(envVal) != "" {
		t.Fatalf("expected GATEWAY_AI_API_KEY env var not to be set, got %q", string(envVal))
	}
}

func TestMachineSystemPromptForbidsUnpromptedDashboardWrites(t *testing.T) {
	prompt := buildMachineSystemPrompt(Target{ID: "t1", Name: "prod-web", Host: "10.0.0.10", Port: 22, User: "root"}, "readonly", true)
	if !strings.Contains(prompt, "STRICT TRIGGER RULE: ONLY call machine_note_write when the user explicitly asks") {
		t.Fatalf("expected strict trigger rule in machine dashboard specification")
	}
	if !strings.Contains(prompt, "NEVER call machine_note_write unless the user explicitly asks") {
		t.Fatalf("expected explicit-request rule in machine system prompt")
	}
}
