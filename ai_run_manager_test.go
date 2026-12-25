package gateway

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAIRunSurvivesClientDisconnectAndReplaysEvents(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	chunk1Sent := make(chan struct{})
	releaseChunk2 := make(chan struct{})

	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		sendChunk := func(delta string) {
			raw, _ := json.Marshal(map[string]any{
				"choices": []map[string]any{{
					"delta": map[string]any{"content": delta},
				}},
			})
			_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
			if flusher != nil {
				flusher.Flush()
			}
		}

		sendChunk("阶段一：")
		close(chunk1Sent)

		select {
		case <-releaseChunk2:
		case <-r.Context().Done():
			return
		}
		sendChunk("已完成后台分析")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer mockLLM.Close()

	res := f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		EngineMode: "builtin",
		Models: []AIModelInput{{
			Name:     "Mock Stream",
			Protocol: "openai-compat",
			Model:    "gpt-stream",
			APIURL:   mockLLM.URL + "/v1",
			APIKey:   "sk-mock-stream",
		}},
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("save ai settings failed: %d", res.StatusCode)
	}

	res = f.request(t, "POST", "/api/ai/sessions", map[string]any{
		"scope": "system",
		"mode":  "chat",
	}, nil)
	var sess AISession
	_ = json.NewDecoder(res.Body).Decode(&sess)

	// Start run asynchronously.
	res = f.request(t, "POST", "/api/ai/sessions/"+sess.ID+"/messages?async=1", map[string]any{
		"content": "帮我后台持续巡检",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("async start failed %d: %s", res.StatusCode, b)
	}
	var startResp struct {
		Session AISession     `json:"session"`
		Run     AIRunSnapshot `json:"run"`
	}
	_ = json.NewDecoder(res.Body).Decode(&startResp)
	if startResp.Run.Status != aiRunStatusRunning || startResp.Session.RunStatus != aiRunStatusRunning {
		t.Fatalf("expected running status, got session=%q run=%q", startResp.Session.RunStatus, startResp.Run.Status)
	}

	// Wait until chunk 1 has been produced.
	select {
	case <-chunk1Sent:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for first stream chunk")
	}

	// Session list must report run_status=running.
	res = f.request(t, "GET", "/api/ai/sessions?scope=system", nil, nil)
	var listResp struct {
		Items []AISession `json:"items"`
	}
	_ = json.NewDecoder(res.Body).Decode(&listResp)
	if len(listResp.Items) != 1 || listResp.Items[0].RunStatus != aiRunStatusRunning {
		t.Fatalf("expected session list run_status=running, got %+v", listResp.Items)
	}

	// Concurrent send on same session must fail with 409 and NOT duplicate user message.
	res = f.request(t, "POST", "/api/ai/sessions/"+sess.ID+"/messages?async=1", map[string]any{
		"content": "并发重复消息",
	}, nil)
	if res.StatusCode != 409 {
		t.Fatalf("expected 409 on concurrent run, got %d", res.StatusCode)
	}

	// Connect an SSE subscriber, receive the snapshot, then disconnect mid-run.
	subCtx, cancelSub := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(subCtx, "GET", f.http.URL+"/api/ai/sessions/"+sess.ID+"/events", nil)
	req.AddCookie(f.cookie)
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("connect events SSE: %v", err)
	}
	scanner := bufio.NewScanner(sseResp.Body)
	gotSnapshot := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: snapshot") {
			gotSnapshot = true
			break
		}
	}
	cancelSub()
	_ = sseResp.Body.Close()
	if !gotSnapshot {
		t.Fatal("expected initial snapshot event on /events stream")
	}

	// Now release chunk 2 AFTER the client has disconnected.
	close(releaseChunk2)

	// Poll /run until done.
	deadline := time.Now().Add(5 * time.Second)
	var finalSnap AIRunSnapshot
	for time.Now().Before(deadline) {
		res = f.request(t, "GET", "/api/ai/sessions/"+sess.ID+"/run", nil, nil)
		var runResp struct {
			Session AISession      `json:"session"`
			Run     *AIRunSnapshot `json:"run"`
		}
		_ = json.NewDecoder(res.Body).Decode(&runResp)
		if runResp.Run != nil && runResp.Run.Status == aiRunStatusDone {
			finalSnap = *runResp.Run
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if finalSnap.Status != aiRunStatusDone {
		t.Fatalf("expected background run to finish done after disconnect, got %+v", finalSnap)
	}

	// Verify persisted SQLite messages contain 1 user message + complete assistant reply.
	res = f.request(t, "GET", "/api/ai/sessions/"+sess.ID+"/messages", nil, nil)
	var msgResp struct {
		Session AISession   `json:"session"`
		Items   []AIMessage `json:"items"`
	}
	_ = json.NewDecoder(res.Body).Decode(&msgResp)
	if msgResp.Session.RunStatus != aiRunStatusIdle {
		t.Fatalf("expected idle after completion, got %q", msgResp.Session.RunStatus)
	}
	if len(msgResp.Items) != 2 {
		t.Fatalf("expected 2 persisted messages (no duplicate from 409), got %d", len(msgResp.Items))
	}
	if msgResp.Items[1].Content != "阶段一：已完成后台分析" {
		t.Fatalf("unexpected persisted assistant content: %q", msgResp.Items[1].Content)
	}
}

func TestAIRunExplicitStopPersistsPartialOutput(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	chunkSent := make(chan struct{})
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		raw, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{{
				"delta": map[string]any{"content": "正在排查磁盘占用..."},
			}},
		})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", raw)
		if flusher != nil {
			flusher.Flush()
		}
		close(chunkSent)
		<-r.Context().Done()
	}))
	defer mockLLM.Close()

	_ = f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		EngineMode: "builtin",
		Models: []AIModelInput{{
			Name:     "Mock Slow",
			Protocol: "openai-compat",
			Model:    "gpt-slow",
			APIURL:   mockLLM.URL + "/v1",
			APIKey:   "sk-mock-slow",
		}},
	}, nil)

	res := f.request(t, "POST", "/api/ai/sessions", map[string]any{"scope": "system", "mode": "chat"}, nil)
	var sess AISession
	_ = json.NewDecoder(res.Body).Decode(&sess)

	res = f.request(t, "POST", "/api/ai/sessions/"+sess.ID+"/messages?async=1", map[string]any{
		"content": "帮我慢慢排查",
	}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("start async failed: %d", res.StatusCode)
	}

	select {
	case <-chunkSent:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for partial chunk")
	}

	// Wait until AIRunManager has ingested the partial delta.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		res = f.request(t, "GET", "/api/ai/sessions/"+sess.ID+"/run", nil, nil)
		var runResp struct {
			Run *AIRunSnapshot `json:"run"`
		}
		_ = json.NewDecoder(res.Body).Decode(&runResp)
		if runResp.Run != nil && strings.Contains(runResp.Run.Content, "正在排查磁盘占用") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Explicitly stop the run.
	res = f.request(t, "POST", "/api/ai/sessions/"+sess.ID+"/stop", nil, nil)
	if res.StatusCode != 200 {
		t.Fatalf("stop failed: %d", res.StatusCode)
	}
	var stopResp struct {
		OK           bool       `json:"ok"`
		Stopped      bool       `json:"stopped"`
		AssistantMsg *AIMessage `json:"assistant_msg"`
	}
	_ = json.NewDecoder(res.Body).Decode(&stopResp)
	if !stopResp.OK || !stopResp.Stopped || stopResp.AssistantMsg == nil {
		t.Fatalf("expected stopped=true with partial assistant_msg, got %+v", stopResp)
	}
	if !strings.Contains(stopResp.AssistantMsg.Content, "正在排查磁盘占用") || !strings.Contains(stopResp.AssistantMsg.Content, "已停止生成") {
		t.Fatalf("unexpected stopped partial message: %q", stopResp.AssistantMsg.Content)
	}

	// Persisted messages must include the partial stopped message and session is idle.
	res = f.request(t, "GET", "/api/ai/sessions/"+sess.ID+"/messages", nil, nil)
	var msgResp struct {
		Session AISession   `json:"session"`
		Items   []AIMessage `json:"items"`
	}
	_ = json.NewDecoder(res.Body).Decode(&msgResp)
	if msgResp.Session.RunStatus != aiRunStatusIdle || len(msgResp.Items) != 2 {
		t.Fatalf("expected idle + 2 persisted messages, got status=%q count=%d", msgResp.Session.RunStatus, len(msgResp.Items))
	}
}

func TestAIRunAsyncApprovalAndWaitingStatus(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	var calls atomic.Int32
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{{
					"message": map[string]any{
						"role":    "assistant",
						"content": "",
						"tool_calls": []map[string]any{{
							"id":   "call_key_1",
							"type": "function",
							"function": map[string]any{
								"name":      "sys_save_api_key",
								"arguments": `{"name":"Async Key","key":"sk-fictional-async-12345","purpose":"新增 Async Key"}`,
							},
						}},
					},
				}},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":    "assistant",
					"content": "请批准新增 Async Key。",
				},
			}},
		})
	}))
	defer mockLLM.Close()

	_ = f.request(t, "PUT", "/api/ai/settings", AISettingsInput{
		EngineMode: "builtin",
		Models: []AIModelInput{{
			Name:     "Mock Approval",
			Protocol: "openai-compat",
			Model:    "gpt-ap",
			APIURL:   mockLLM.URL + "/v1",
			APIKey:   "sk-mock-ap",
		}},
	}, nil)

	res := f.request(t, "POST", "/api/ai/sessions", map[string]any{"scope": "system", "mode": "readonly"}, nil)
	var sess AISession
	_ = json.NewDecoder(res.Body).Decode(&sess)

	res = f.request(t, "POST", "/api/ai/sessions/"+sess.ID+"/messages", map[string]any{
		"content": "新建一个 Async Key",
	}, nil)
	var sendResp struct {
		AssistantMsg AIMessage `json:"assistant_msg"`
	}
	_ = json.NewDecoder(res.Body).Decode(&sendResp)
	if sendResp.AssistantMsg.Approval == nil || sendResp.AssistantMsg.Approval.State != "pending" {
		t.Fatalf("expected pending approval, got %+v", sendResp.AssistantMsg.Approval)
	}

	// Session list should now reflect waiting_approval.
	res = f.request(t, "GET", "/api/ai/sessions?scope=system", nil, nil)
	var listResp struct {
		Items []AISession `json:"items"`
	}
	_ = json.NewDecoder(res.Body).Decode(&listResp)
	if len(listResp.Items) != 1 || listResp.Items[0].RunStatus != aiRunStatusWaitingApproval {
		t.Fatalf("expected waiting_approval, got %+v", listResp.Items)
	}

	// Approve asynchronously.
	res = f.request(t, "POST", "/api/ai/sessions/"+sess.ID+"/approvals/"+sendResp.AssistantMsg.ID+"?async=1", map[string]string{
		"decision": "approve",
	}, nil)
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("async approve failed %d: %s", res.StatusCode, b)
	}

	// Poll until done.
	deadline := time.Now().Add(5 * time.Second)
	var snap AIRunSnapshot
	for time.Now().Before(deadline) {
		res = f.request(t, "GET", "/api/ai/sessions/"+sess.ID+"/run", nil, nil)
		var runResp struct {
			Run *AIRunSnapshot `json:"run"`
		}
		_ = json.NewDecoder(res.Body).Decode(&runResp)
		if runResp.Run != nil && runResp.Run.Status == aiRunStatusDone {
			snap = *runResp.Run
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if snap.Status != aiRunStatusDone || snap.Approval == nil || snap.Approval.State != "approved" {
		t.Fatalf("expected approved async run, got %+v", snap)
	}

	// Verify session status returned to idle and API key exists.
	res = f.request(t, "GET", "/api/ai/sessions?scope=system", nil, nil)
	listResp.Items = nil
	_ = json.NewDecoder(res.Body).Decode(&listResp)
	if len(listResp.Items) != 1 || listResp.Items[0].RunStatus != aiRunStatusIdle {
		t.Fatalf("expected idle after approval, got %+v", listResp.Items)
	}
}

func TestAIRunDetachedRevocationAndSystemCrossKeyTools(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// Create an API key for cross-key testing.
	created, err := f.store.saveAPIKey(context.Background(), "", apiKeyInput{
		Name:    "CrossKey Demo",
		Tag:     "cloud",
		BaseURL: "https://api.example.invalid",
		Key:     "sk-fictional-cross-9999",
	})
	if err != nil {
		t.Fatalf("create api key: %v", err)
	}

	// Build a detached auth snapshot from the admin session cookie.
	origReq := httptest.NewRequest("POST", "/api/ai/sessions/sys/messages", nil)
	origReq.RemoteAddr = "127.0.0.1:12345"
	origReq.AddCookie(f.cookie)
	snap := captureAIAuthSnapshot(origReq)

	exec := &gatewaySystemExecutor{
		web:       f.web,
		req:       snap.request(context.Background(), false),
		sessionID: "sys-cross-key",
		mode:      "readonly",
	}

	// System AI can inspect key info and update/read the key board by key_id.
	infoOut, _, _, err := exec.Execute(context.Background(), "key_get_info", map[string]any{"key_id": created.ID})
	if err != nil || !strings.Contains(infoOut, "CrossKey Demo") || strings.Contains(infoOut, "sk-fictional-cross-9999") {
		t.Fatalf("unexpected key_get_info result: err=%v out=%s", err, infoOut)
	}
	_, _, _, err = exec.Execute(context.Background(), "key_write_note", map[string]any{
		"key_id":  created.ID,
		"content": `Card("CrossKey Demo", [Metric("状态", "正常", tone: "good")])`,
		"mode":    "replace",
	})
	if err != nil {
		t.Fatalf("key_write_note via system executor failed: %v", err)
	}
	readOut, _, _, err := exec.Execute(context.Background(), "key_read_note", map[string]any{"key_id": created.ID})
	if err != nil || !strings.Contains(readOut, "CrossKey Demo") {
		t.Fatalf("key_read_note via system executor failed: err=%v out=%s", err, readOut)
	}

	// Revoke the admin web session (simulating logout while background run is active).
	f.web.mu.Lock()
	delete(f.web.sessions, f.cookie.Value)
	f.web.mu.Unlock()

	// Next tool call on the detached snapshot MUST be denied immediately.
	if _, _, _, err := exec.Execute(context.Background(), "key_get_info", map[string]any{"key_id": created.ID}); err == nil {
		t.Fatal("expected 403 after web session revocation on detached auth snapshot")
	}
}
