package gateway

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	aiDefaultContextWindow = 400_000
	aiAutoCompactThreshold = 380_000
)

type AISession struct {
	ID             string `json:"id"`
	Scope          string `json:"scope"`
	TargetID       string `json:"target_id"`
	TargetName     string `json:"target_name,omitempty"`
	Title          string `json:"title"`
	ModelID        string `json:"model_id"`
	Thinking       string `json:"thinking"`
	Mode           string `json:"mode"`
	GenUI          bool   `json:"genui"`
	InputTokens    int64  `json:"input_tokens"`
	OutputTokens   int64  `json:"output_tokens"`
	TotalTokens    int64  `json:"total_tokens"`
	ContextTokens  int64  `json:"context_tokens"`
	ContextSummary string `json:"-"`
	RunStatus      string `json:"run_status"`
	ActiveRunID    string `json:"active_run_id,omitempty"`
	LastError      string `json:"last_error,omitempty"`
	CreatedAt      string `json:"created_at"`
	UpdatedAt      string `json:"updated_at"`
}

func normalizeAIScope(scope string) (string, bool) {
	switch strings.TrimSpace(scope) {
	case "", "machine":
		return "machine", true
	case "system":
		return "system", true
	case "apikey":
		return "apikey", true
	default:
		return "", false
	}
}

func aiBoolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

type AIMessage struct {
	ID         string        `json:"id"`
	SessionID  string        `json:"session_id"`
	Role       string        `json:"role"`
	Content    string        `json:"content"`
	Images     []AIImage     `json:"images,omitempty"`
	ModelLabel string        `json:"model_label,omitempty"`
	Thinking   string        `json:"thinking,omitempty"`
	Tools      []AIToolTrace `json:"tools,omitempty"`
	Blocks     []AIBlock     `json:"blocks,omitempty"`
	Approval   *AIApproval   `json:"approval,omitempty"`
	CreatedAt  string        `json:"created_at"`
}

func normalizeAIMode(mode string) (string, bool) {
	switch strings.TrimSpace(mode) {
	case "", "readonly":
		return "readonly", true
	case "chat":
		return "chat", true
	case "ask":
		return "ask", true
	case "full":
		return "full", true
	default:
		return "", false
	}
}

func normalizeAIThinking(level string) (string, bool) {
	switch strings.TrimSpace(level) {
	case "":
		return "medium", true
	case "off", "low", "medium", "high":
		return strings.TrimSpace(level), true
	default:
		return "", false
	}
}

func (web *Web) aiRoutes(mux *http.ServeMux) {
	web.aiSettingsRoutes(mux)
	mux.HandleFunc("GET /api/ai/sessions", web.protected(web.listAllAISessions))
	mux.HandleFunc("GET /api/ai/sessions/status-stream", web.protected(web.streamAISessionStatuses))
	mux.HandleFunc("POST /api/ai/sessions", web.protected(web.createUnifiedAISession))
	mux.HandleFunc("PATCH /api/ai/sessions/{sessionId}", web.protected(web.updateUnifiedAISession))
	mux.HandleFunc("DELETE /api/ai/sessions/{sessionId}", web.protected(web.deleteUnifiedAISession))
	mux.HandleFunc("GET /api/ai/sessions/{sessionId}/messages", web.protected(web.listUnifiedAIMessages))
	mux.HandleFunc("POST /api/ai/sessions/{sessionId}/messages", web.protected(web.sendUnifiedAIMessage))
	mux.HandleFunc("GET /api/ai/sessions/{sessionId}/events", web.protected(web.streamUnifiedAIRunEvents))
	mux.HandleFunc("GET /api/ai/sessions/{sessionId}/run", web.protected(web.getUnifiedAIRun))
	mux.HandleFunc("POST /api/ai/sessions/{sessionId}/stop", web.protected(web.stopUnifiedAIRun))
	mux.HandleFunc("POST /api/ai/sessions/{sessionId}/approvals/{messageId}", web.protected(web.decideUnifiedAIApproval))

	mux.HandleFunc("GET /api/targets/{id}/ai/sessions", web.machineProtected(web.listAISessions))
	mux.HandleFunc("POST /api/targets/{id}/ai/sessions", web.machineProtected(web.createAISession))
	mux.HandleFunc("PATCH /api/targets/{id}/ai/sessions/{sessionId}", web.machineProtected(web.updateAISession))
	mux.HandleFunc("DELETE /api/targets/{id}/ai/sessions/{sessionId}", web.machineProtected(web.deleteAISession))
	mux.HandleFunc("GET /api/targets/{id}/ai/sessions/{sessionId}/messages", web.machineProtected(web.listAIMessages))
	mux.HandleFunc("POST /api/targets/{id}/ai/sessions/{sessionId}/messages", web.machineProtected(web.sendAIMessage))
	mux.HandleFunc("GET /api/targets/{id}/ai/sessions/{sessionId}/events", web.machineProtected(web.streamAIRunEvents))
	mux.HandleFunc("GET /api/targets/{id}/ai/sessions/{sessionId}/run", web.machineProtected(web.getAIRun))
	mux.HandleFunc("POST /api/targets/{id}/ai/sessions/{sessionId}/stop", web.machineProtected(web.stopAIRun))
	mux.HandleFunc("POST /api/targets/{id}/ai/sessions/{sessionId}/approvals/{messageId}", web.machineProtected(web.decideAIApproval))
}

func (s *Store) getAISession(ctx context.Context, sessionID, targetID, userID string) (AISession, error) {
	var item AISession
	var genuiInt int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, scope, target_id, title, model_id, thinking, mode, genui_enabled, input_tokens, output_tokens, total_tokens, context_tokens, context_summary, created_at, updated_at
		 FROM ai_sessions WHERE id=? AND target_id=? AND user_id=?`,
		sessionID, targetID, userID,
	).Scan(&item.ID, &item.Scope, &item.TargetID, &item.Title, &item.ModelID, &item.Thinking, &item.Mode, &genuiInt, &item.InputTokens, &item.OutputTokens, &item.TotalTokens, &item.ContextTokens, &item.ContextSummary, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return item, fail(404, "AI 会话不存在")
	}
	if item.Scope == "" {
		item.Scope = "machine"
	}
	item.GenUI = genuiInt != 0
	return item, err
}

func (s *Store) getAISessionByID(ctx context.Context, sessionID, userID string) (AISession, error) {
	var item AISession
	var genuiInt int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, scope, target_id, title, model_id, thinking, mode, genui_enabled, input_tokens, output_tokens, total_tokens, context_tokens, context_summary, created_at, updated_at
		 FROM ai_sessions WHERE id=? AND user_id=?`,
		sessionID, userID,
	).Scan(&item.ID, &item.Scope, &item.TargetID, &item.Title, &item.ModelID, &item.Thinking, &item.Mode, &genuiInt, &item.InputTokens, &item.OutputTokens, &item.TotalTokens, &item.ContextTokens, &item.ContextSummary, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return item, fail(404, "AI 会话不存在")
	}
	if item.Scope == "" {
		item.Scope = "machine"
	}
	item.GenUI = genuiInt != 0
	return item, err
}

func (s *Store) listAIMessagesForSession(ctx context.Context, sessionID string) ([]AIMessage, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, session_id, role, content, images_json, model_label, thinking, tools_json, blocks_json, approval_json, created_at
		 FROM ai_messages WHERE session_id=? ORDER BY created_at ASC, rowid ASC`,
		sessionID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]AIMessage, 0)
	for rows.Next() {
		var msg AIMessage
		var imagesJSON, toolsJSON, blocksJSON, approvalJSON string
		if err := rows.Scan(&msg.ID, &msg.SessionID, &msg.Role, &msg.Content, &imagesJSON, &msg.ModelLabel, &msg.Thinking, &toolsJSON, &blocksJSON, &approvalJSON, &msg.CreatedAt); err != nil {
			return nil, err
		}
		if imagesJSON != "" && imagesJSON != "[]" {
			_ = json.Unmarshal([]byte(imagesJSON), &msg.Images)
		}
		if toolsJSON != "" && toolsJSON != "[]" {
			_ = json.Unmarshal([]byte(toolsJSON), &msg.Tools)
		}
		if blocksJSON != "" && blocksJSON != "[]" {
			_ = json.Unmarshal([]byte(blocksJSON), &msg.Blocks)
		}
		if approvalJSON != "" {
			var ap AIApproval
			if err := json.Unmarshal([]byte(approvalJSON), &ap); err == nil && ap.Command != "" {
				ap.PayloadEnc = ""
				msg.Approval = &ap
			}
		}
		items = append(items, msg)
	}
	return items, rows.Err()
}

func (s *Store) insertAIMessage(ctx context.Context, msg AIMessage) (AIMessage, error) {
	if msg.ID == "" {
		msg.ID = uuid.NewString()
	}
	if msg.CreatedAt == "" {
		msg.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	imagesBytes := []byte("[]")
	if len(msg.Images) > 0 {
		if b, err := json.Marshal(msg.Images); err == nil {
			imagesBytes = b
		}
	}
	toolsBytes := []byte("[]")
	if len(msg.Tools) > 0 {
		if b, err := json.Marshal(msg.Tools); err == nil {
			toolsBytes = b
		}
	}
	blocksBytes := []byte("[]")
	if len(msg.Blocks) > 0 {
		if b, err := json.Marshal(msg.Blocks); err == nil {
			blocksBytes = b
		}
	}
	approvalStr := ""
	if msg.Approval != nil {
		if b, err := json.Marshal(msg.Approval); err == nil {
			approvalStr = string(b)
		}
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO ai_messages(id, session_id, role, content, images_json, model_label, thinking, tools_json, blocks_json, approval_json, created_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		msg.ID, msg.SessionID, msg.Role, msg.Content, string(imagesBytes), msg.ModelLabel, msg.Thinking, string(toolsBytes), string(blocksBytes), approvalStr, msg.CreatedAt,
	)
	if err != nil {
		return AIMessage{}, err
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE ai_sessions SET updated_at=? WHERE id=?`, msg.CreatedAt, msg.SessionID)
	return msg, nil
}

func (web *Web) authorizeAISession(r *http.Request, session AISession) error {
	if session.Scope == "system" {
		if !web.isAdmin(r) {
			return fail(403, "仅管理员可操作")
		}
		return nil
	}
	if session.Scope == "apikey" {
		if !web.canAccessAPIKey(r, session.TargetID) {
			return fail(403, "没有此 Key 的访问权限")
		}
		return nil
	}
	if !web.canAccess(r, session.TargetID) {
		return fail(403, "没有此机器的访问权限")
	}
	return nil
}

func (web *Web) listAllAISessions(w http.ResponseWriter, r *http.Request) {
	userID := web.sessionID(r)
	isAdmin := web.isAdmin(r)
	scopeFilter := strings.TrimSpace(r.URL.Query().Get("scope"))
	targetFilter := strings.TrimSpace(r.URL.Query().Get("target_id"))
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	rows, err := web.store.db.QueryContext(r.Context(),
		`SELECT id, scope, target_id, title, model_id, thinking, mode, genui_enabled, input_tokens, output_tokens, total_tokens, context_tokens, created_at, updated_at
		 FROM ai_sessions WHERE user_id=? ORDER BY updated_at DESC, rowid DESC LIMIT 200`,
		userID,
	)
	if err != nil {
		machineFailure(w, err)
		return
	}
	rawItems := make([]AISession, 0)
	for rows.Next() {
		var item AISession
		var genuiInt int
		if err := rows.Scan(&item.ID, &item.Scope, &item.TargetID, &item.Title, &item.ModelID, &item.Thinking, &item.Mode, &genuiInt, &item.InputTokens, &item.OutputTokens, &item.TotalTokens, &item.ContextTokens, &item.CreatedAt, &item.UpdatedAt); err != nil {
			rows.Close()
			machineFailure(w, err)
			return
		}
		if item.Scope == "" {
			item.Scope = "machine"
		}
		item.GenUI = genuiInt != 0
		rawItems = append(rawItems, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		machineFailure(w, err)
		return
	}
	rows.Close()

	targetNames := map[string]string{}
	if targets, err := web.store.List(r.Context()); err == nil {
		for _, t := range targets {
			targetNames[t.ID] = t.Name
		}
	}
	apiKeyNames := map[string]string{}
	if keys, err := web.store.listAPIKeysForUser(r.Context(), userID); err == nil {
		for _, k := range keys {
			apiKeyNames[k.ID] = k.Name
		}
	}

	items := make([]AISession, 0, len(rawItems))
	for _, item := range rawItems {
		if item.Scope == "system" {
			if !isAdmin {
				continue
			}
		} else if item.Scope == "apikey" {
			if !web.canAccessAPIKey(r, item.TargetID) {
				continue
			}
			item.TargetName = apiKeyNames[item.TargetID]
		} else {
			if !web.canAccess(r, item.TargetID) {
				continue
			}
			item.TargetName = targetNames[item.TargetID]
		}
		if scopeFilter != "" && item.Scope != scopeFilter {
			continue
		}
		if targetFilter != "" && item.TargetID != targetFilter {
			continue
		}
		if q != "" {
			hay := strings.ToLower(item.Title + " " + item.TargetName)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		items = append(items, item)
	}
	web.hydrateAISessions(r.Context(), items, userID)
	jsonResponse(w, 200, map[string]any{"items": items})
}

func (web *Web) listAISessions(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	userID := web.sessionID(r)
	rows, err := web.store.db.QueryContext(r.Context(),
		`SELECT id, scope, target_id, title, model_id, thinking, mode, genui_enabled, input_tokens, output_tokens, total_tokens, context_tokens, created_at, updated_at
		 FROM ai_sessions WHERE target_id=? AND user_id=? ORDER BY updated_at DESC, rowid DESC LIMIT 50`,
		targetID, userID,
	)
	if err != nil {
		machineFailure(w, err)
		return
	}
	defer rows.Close()
	items := make([]AISession, 0)
	for rows.Next() {
		var item AISession
		var genuiInt int
		if err := rows.Scan(&item.ID, &item.Scope, &item.TargetID, &item.Title, &item.ModelID, &item.Thinking, &item.Mode, &genuiInt, &item.InputTokens, &item.OutputTokens, &item.TotalTokens, &item.ContextTokens, &item.CreatedAt, &item.UpdatedAt); err != nil {
			machineFailure(w, err)
			return
		}
		if item.Scope == "" {
			item.Scope = "machine"
		}
		item.GenUI = genuiInt != 0
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		machineFailure(w, err)
		return
	}
	web.hydrateAISessions(r.Context(), items, userID)
	jsonResponse(w, 200, map[string]any{"items": items})
}

type aiSessionInput struct {
	Scope    string `json:"scope"`
	TargetID string `json:"target_id"`
	Title    string `json:"title"`
	ModelID  string `json:"model_id"`
	Thinking string `json:"thinking"`
	Mode     string `json:"mode"`
	GenUI    *bool  `json:"genui,omitempty"`
}

func (web *Web) createUnifiedAISession(w http.ResponseWriter, r *http.Request) {
	var in aiSessionInput
	if r.Body != nil {
		if err := decodeJSON(w, r, &in); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	scope, ok := normalizeAIScope(in.Scope)
	if !ok {
		apiError(w, 400, "会话类型无效")
		return
	}
	targetID := strings.TrimSpace(in.TargetID)
	targetName := ""
	if scope == "system" {
		if !web.isAdmin(r) {
			apiError(w, 403, "仅管理员可操作")
			return
		}
		targetID = ""
	} else if scope == "apikey" {
		if targetID == "" || !web.canAccessAPIKey(r, targetID) {
			apiError(w, 403, "没有此 Key 的访问权限")
			return
		}
		item, err := web.store.getAPIKeyItem(r.Context(), targetID)
		if err != nil {
			machineFailure(w, err)
			return
		}
		targetName = item.Name
	} else {
		if targetID == "" || !web.canAccess(r, targetID) {
			apiError(w, 403, "没有此机器的访问权限")
			return
		}
		if rec, err := web.store.Get(r.Context(), targetID); err == nil {
			targetName = rec.Name
		}
	}
	web.createAISessionWithInput(w, r, scope, targetID, targetName, in)
}

func (web *Web) createAISession(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	var in aiSessionInput
	if r.Body != nil {
		if err := decodeJSON(w, r, &in); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	targetName := ""
	if rec, err := web.store.Get(r.Context(), targetID); err == nil {
		targetName = rec.Name
	}
	web.createAISessionWithInput(w, r, "machine", targetID, targetName, in)
}

func (web *Web) createAISessionWithInput(w http.ResponseWriter, r *http.Request, scope, targetID, targetName string, in aiSessionInput) {
	userID := web.sessionID(r)
	mode, ok := normalizeAIMode(in.Mode)
	if !ok {
		apiError(w, 400, "执行模式无效")
		return
	}
	thinking, ok := normalizeAIThinking(in.Thinking)
	if !ok {
		apiError(w, 400, "思考强度无效")
		return
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		if scope == "system" {
			title = "系统助手"
		} else if scope == "apikey" {
			if targetName != "" {
				title = targetName
			} else {
				title = "Key 助手"
			}
		} else {
			title = "新会话"
		}
	}
	if !utf8.ValidString(title) || len(utf16.Encode([]rune(title))) > 48 {
		apiError(w, 400, "会话标题需为 48 字以内的有效文本")
		return
	}
	modelID := strings.TrimSpace(in.ModelID)
	if modelID == "" {
		if cfg, err := web.store.loadStoredAISettings(r.Context()); err == nil && len(cfg.Models) > 0 {
			modelID = cfg.Models[0].ID
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	genui := true
	if in.GenUI != nil {
		genui = *in.GenUI
	}
	item := AISession{
		ID:         uuid.NewString(),
		Scope:      scope,
		TargetID:   targetID,
		TargetName: targetName,
		Title:      title,
		ModelID:    modelID,
		Thinking:   thinking,
		Mode:       mode,
		GenUI:      genui,
		RunStatus:  aiRunStatusIdle,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	_, err := web.store.db.ExecContext(r.Context(),
		`INSERT INTO ai_sessions(id, scope, target_id, user_id, title, model_id, thinking, mode, genui_enabled, created_at, updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?)`,
		item.ID, item.Scope, item.TargetID, userID, item.Title, item.ModelID, item.Thinking, item.Mode, aiBoolInt(item.GenUI), item.CreatedAt, item.UpdatedAt,
	)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, item)
}

func (web *Web) updateUnifiedAISession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	current, err := web.store.getAISessionByID(r.Context(), sessionID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if err := web.authorizeAISession(r, current); err != nil {
		machineFailure(w, err)
		return
	}
	web.updateAISessionCore(w, r, current, userID)
}

func (web *Web) updateAISession(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	current, err := web.store.getAISession(r.Context(), sessionID, targetID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.updateAISessionCore(w, r, current, userID)
}

func (web *Web) updateAISessionCore(w http.ResponseWriter, r *http.Request, current AISession, userID string) {
	var in aiSessionInput
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	if strings.TrimSpace(in.Title) != "" {
		title := strings.TrimSpace(in.Title)
		if !utf8.ValidString(title) || len(utf16.Encode([]rune(title))) > 48 {
			apiError(w, 400, "会话标题需为 48 字以内的有效文本")
			return
		}
		current.Title = title
	}
	if strings.TrimSpace(in.ModelID) != "" {
		current.ModelID = strings.TrimSpace(in.ModelID)
	}
	if strings.TrimSpace(in.Thinking) != "" {
		th, ok := normalizeAIThinking(in.Thinking)
		if !ok {
			apiError(w, 400, "思考强度无效")
			return
		}
		current.Thinking = th
	}
	if strings.TrimSpace(in.Mode) != "" {
		mode, ok := normalizeAIMode(in.Mode)
		if !ok {
			apiError(w, 400, "执行模式无效")
			return
		}
		current.Mode = mode
	}
	if in.GenUI != nil {
		current.GenUI = *in.GenUI
	}
	current.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	_, err := web.store.db.ExecContext(r.Context(),
		`UPDATE ai_sessions SET title=?, model_id=?, thinking=?, mode=?, genui_enabled=?, updated_at=? WHERE id=? AND user_id=?`,
		current.Title, current.ModelID, current.Thinking, current.Mode, aiBoolInt(current.GenUI), current.UpdatedAt, current.ID, userID,
	)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.hydrateAISession(r.Context(), &current, userID)
	jsonResponse(w, 200, current)
}

func (web *Web) deleteUnifiedAISession(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	current, err := web.store.getAISessionByID(r.Context(), sessionID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if err := web.authorizeAISession(r, current); err != nil {
		machineFailure(w, err)
		return
	}
	result, err := web.store.db.ExecContext(r.Context(),
		`DELETE FROM ai_sessions WHERE id=? AND user_id=?`,
		sessionID, userID,
	)
	if err != nil {
		machineFailure(w, err)
		return
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		apiError(w, 404, "AI 会话不存在")
		return
	}
	if web.aiRuns != nil {
		web.aiRuns.deleteSession(sessionID)
	}
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func (web *Web) deleteAISession(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	result, err := web.store.db.ExecContext(r.Context(),
		`DELETE FROM ai_sessions WHERE id=? AND target_id=? AND user_id=?`,
		sessionID, targetID, userID,
	)
	if err != nil {
		machineFailure(w, err)
		return
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		apiError(w, 404, "AI 会话不存在")
		return
	}
	if web.aiRuns != nil {
		web.aiRuns.deleteSession(sessionID)
	}
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func (web *Web) listUnifiedAIMessages(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	session, err := web.store.getAISessionByID(r.Context(), sessionID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if err := web.authorizeAISession(r, session); err != nil {
		machineFailure(w, err)
		return
	}
	if session.Scope == "machine" && session.TargetID != "" {
		if rec, err := web.store.Get(r.Context(), session.TargetID); err == nil {
			session.TargetName = rec.Name
		}
	} else if session.Scope == "apikey" && session.TargetID != "" {
		if item, err := web.store.getAPIKeyItem(r.Context(), session.TargetID); err == nil {
			session.TargetName = item.Name
		}
	}
	web.hydrateAISession(r.Context(), &session, userID)
	messages, err := web.store.listAIMessagesForSession(r.Context(), session.ID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	resp := map[string]any{"session": session, "items": messages}
	if web.aiRuns != nil {
		if run := web.aiRuns.getRun(session.ID, userID); run != nil {
			snap := run.snapshot()
			if snap.Status == aiRunStatusRunning {
				resp["run"] = snap
			}
		}
	}
	jsonResponse(w, 200, resp)
}

func (web *Web) listAIMessages(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	session, err := web.store.getAISession(r.Context(), sessionID, targetID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.hydrateAISession(r.Context(), &session, userID)
	messages, err := web.store.listAIMessagesForSession(r.Context(), session.ID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	resp := map[string]any{"session": session, "items": messages}
	if web.aiRuns != nil {
		if run := web.aiRuns.getRun(session.ID, userID); run != nil {
			snap := run.snapshot()
			if snap.Status == aiRunStatusRunning {
				resp["run"] = snap
			}
		}
	}
	jsonResponse(w, 200, resp)
}

type aiSendMessageInput struct {
	Content        string    `json:"content"`
	Images         []AIImage `json:"images,omitempty"`
	ModelID        string    `json:"model_id"`
	Thinking       string    `json:"thinking"`
	Mode           string    `json:"mode"`
	GenUI          *bool     `json:"genui,omitempty"`
	TerminalOutput string    `json:"terminal_output"`
}

func decodeLargeAIJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return fmt.Errorf("JSON 配置无效或图片过大")
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("只允许一个 JSON 对象")
	}
	return nil
}

type gatewayRemoteExecutor struct {
	web      *Web
	req      *http.Request
	auth     *aiAuthSnapshot
	targetID string
	mode     string
	denyList []string
}

func (e *gatewayRemoteExecutor) connectTarget(ctx context.Context, targetID string, timeout time.Duration) (*ssh.Client, context.Context, func(), error) {
	client, opCtx, done, err := e.web.machineClientForTarget(e.req.WithContext(ctx), targetID, timeout)
	if err != nil && e.auth != nil && e.req != nil && e.req.URL != nil && e.req.URL.Query().Has("shared") && isHTTPStatusError(err, 409) {
		return e.web.machineClientForTarget(e.auth.request(ctx, true), targetID, timeout)
	}
	return client, opCtx, done, err
}

func (e *gatewayRemoteExecutor) resolveTarget(ctx context.Context, rawTargetID string) (string, string, bool, error) {
	tid := strings.TrimSpace(rawTargetID)
	if tid == "" || tid == e.targetID {
		return e.targetID, "", false, nil
	}
	if !identifier.MatchString(tid) || !e.web.canAccess(e.req, tid) {
		return "", "", false, fail(403, "当前账号无权访问目标服务器或授权已撤销："+tid)
	}
	rec, err := e.web.store.Get(ctx, tid)
	if err != nil {
		return "", "", false, fail(404, "目标服务器不存在："+tid)
	}
	if !rec.Enabled {
		return "", "", false, fail(403, "目标服务器已禁用："+tid)
	}
	name := strings.TrimSpace(rec.Name)
	if name == "" {
		name = tid
	}
	return tid, name, true, nil
}

func formatToolTargetCommand(targetName string, isRemote bool, cmd string) string {
	if !isRemote || targetName == "" {
		return cmd
	}
	return "[" + targetName + "] " + cmd
}

type aiAuthorizedTargetSummary struct {
	ID      string   `json:"id"`
	Seq     int64    `json:"seq"`
	Name    string   `json:"name"`
	Host    string   `json:"host"`
	Port    int      `json:"port"`
	User    string   `json:"user"`
	Tags    []string `json:"tags"`
	Remark  string   `json:"remark,omitempty"`
	Enabled bool     `json:"enabled"`
	Current bool     `json:"current,omitempty"`
}

func (e *gatewayRemoteExecutor) listAuthorizedTargets(ctx context.Context, query, tag string) ([]aiAuthorizedTargetSummary, error) {
	uid := e.web.sessionID(e.req)
	args := []any{uid, uid}
	sqlText := `SELECT t.config,t.revision,t.rowid FROM targets t WHERE ` + targetAccessSQL
	if q := strings.ToLower(strings.TrimSpace(query)); q != "" {
		sqlText += ` AND instr(gateway_lower(t.id||' '||COALESCE(json_extract(t.config,'$.name'),'')||' '||COALESCE(json_extract(t.config,'$.host'),'')||' '||COALESCE(json_extract(t.config,'$.remark'),'')||' '||COALESCE((SELECT group_concat(value,' ') FROM json_each(t.config,'$.tags')),'')),?)>0`
		args = append(args, q)
	}
	if tg := strings.TrimSpace(tag); tg != "" {
		sqlText += ` AND EXISTS(SELECT 1 FROM json_each(t.config,'$.tags') WHERE value=?)`
		args = append(args, tg)
	}
	sqlText += ` ORDER BY ` + targetSeqOrder + ` LIMIT 50`
	rows, err := e.web.store.db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]aiAuthorizedTargetSummary, 0, 16)
	for rows.Next() {
		t, err := scanTarget(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, aiAuthorizedTargetSummary{
			ID:      t.ID,
			Seq:     t.Seq,
			Name:    t.Name,
			Host:    t.Host,
			Port:    t.Port,
			User:    t.User,
			Tags:    t.Tags,
			Remark:  t.Remark,
			Enabled: t.Enabled,
			Current: t.ID == e.targetID,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (e *gatewayRemoteExecutor) runCommand(ctx context.Context, targetID, cmd string) (string, bool, error) {
	client, opCtx, done, err := e.connectTarget(ctx, targetID, 25*time.Second)
	if err != nil {
		return "", false, err
	}
	defer done()
	session, err := client.NewSession()
	if err != nil {
		return "", false, err
	}
	defer session.Close()

	var buf limitedBuffer
	session.Stdout = &buf
	session.Stderr = &buf

	runDone := make(chan error, 1)
	go func() {
		runDone <- session.Run(cmd)
	}()
	select {
	case <-opCtx.Done():
		_ = session.Close()
		return "", false, opCtx.Err()
	case runErr := <-runDone:
		out, redacted := redactSensitiveText(buf.String())
		if runErr != nil {
			if out == "" {
				out = runErr.Error()
			} else {
				out = out + "\n[exit error: " + runErr.Error() + "]"
			}
		}
		return out, redacted, nil
	}
}

func (e *gatewayRemoteExecutor) readRemoteFile(ctx context.Context, targetID, rawPath string) (string, bool, error) {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return "", false, fail(400, "文件路径不能为空")
	}
	if isDeniedRemotePath(p, e.denyList) {
		return "", false, fail(403, "该路径命中高敏拦截策略，禁止读取："+p)
	}
	client, opCtx, done, err := e.connectTarget(ctx, targetID, 20*time.Second)
	if err != nil {
		return "", false, err
	}
	defer done()
	sc, err := sftp.NewClient(client)
	if err != nil {
		return "", false, err
	}
	defer sc.Close()
	targetPath := p
	if strings.HasPrefix(p, "~/") {
		if wd, werr := sc.Getwd(); werr == nil {
			targetPath = path.Join(wd, strings.TrimPrefix(p, "~/"))
		}
	}
	if isDeniedRemotePath(targetPath, e.denyList) {
		return "", false, fail(403, "该路径命中高敏拦截策略，禁止读取："+p)
	}
	f, err := sc.Open(targetPath)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	if opCtx.Err() != nil {
		return "", false, opCtx.Err()
	}
	raw, err := io.ReadAll(io.LimitReader(f, 128*1024))
	if err != nil {
		return "", false, err
	}
	out, redacted := redactSensitiveText(string(raw))
	return out, redacted, nil
}

func summarizeCommandPurpose(cmd string) string {
	lower := strings.ToLower(cmd)
	var actions []string
	add := func(label string) {
		for _, existing := range actions {
			if existing == label {
				return
			}
		}
		actions = append(actions, label)
	}
	if strings.Contains(lower, "stat ") || strings.Contains(lower, "ls ") {
		add("查看目录或文件状态与修改时间")
	}
	if strings.Contains(lower, "find ") {
		add("按条件查找目录中的文件")
	}
	if strings.Contains(lower, "git ") {
		add("查看或操作 Git 仓库信息")
	}
	if strings.Contains(lower, "grep ") || strings.Contains(lower, "rg ") {
		add("检索文件或日志内容")
	}
	if strings.Contains(lower, "systemctl ") || strings.Contains(lower, "service ") {
		add("查看或管理系统服务状态")
	}
	if strings.Contains(lower, "docker ") {
		add("查看或管理 Docker 容器")
	}
	if strings.Contains(lower, "nginx") {
		add("检查或重载 Nginx 配置")
	}
	if strings.Contains(lower, "df ") || strings.Contains(lower, "du ") || strings.Contains(lower, "free ") {
		add("检查磁盘或内存资源占用")
	}
	if strings.Contains(lower, "ps ") || strings.Contains(lower, "ss ") || strings.Contains(lower, "netstat ") {
		add("检查运行进程或端口监听状态")
	}
	if strings.Contains(lower, "cat ") || strings.Contains(lower, "head ") || strings.Contains(lower, "tail ") {
		add("读取文件或日志片段")
	}
	if strings.Contains(lower, "rm ") || strings.Contains(lower, "mv ") || strings.Contains(lower, "cp ") || strings.Contains(lower, "chmod ") || strings.Contains(lower, "chown ") || strings.Contains(lower, "sed ") {
		add("修改或整理目标机文件")
	}
	if len(actions) == 0 {
		return "在目标机执行自定义 Shell 命令（请核对下方具体命令）"
	}
	if len(actions) > 2 {
		actions = actions[:2]
	}
	return "用途：" + strings.Join(actions, "，并")
}

func (e *gatewayRemoteExecutor) Execute(ctx context.Context, toolName string, args map[string]any) (string, AIToolTrace, *AIApproval, error) {
	if e.mode == "chat" {
		return "SSH remote tools are disabled in chat-only mode.", AIToolTrace{}, nil, fmt.Errorf("chat-only mode does not allow SSH execution")
	}
	strArg := func(k string) string {
		if v, ok := args[k].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	switch toolName {
	case "list_authorized_targets":
		q := strArg("query")
		tg := strArg("tag")
		items, err := e.listAuthorizedTargets(ctx, q, tg)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: "list targets", Status: "error", Output: err.Error()}, nil, err
		}
		raw, _ := json.MarshalIndent(items, "", "  ")
		out := string(raw)
		cmdLabel := "list authorized targets"
		if q != "" {
			cmdLabel += " q=" + q
		}
		if tg != "" {
			cmdLabel += " tag=" + tg
		}
		return out, AIToolTrace{Name: toolName, Command: cmdLabel, Status: fmt.Sprintf("readonly · %d servers", len(items)), Output: out}, nil, nil

	case "remote_inspect":
		cmd := strArg("command")
		if cmd == "" {
			return "", AIToolTrace{}, nil, fmt.Errorf("command is required")
		}
		execTargetID, targetName, isRemote, err := e.resolveTarget(ctx, strArg("target_id"))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: cmd, Status: "error", Output: err.Error()}, nil, err
		}
		traceCmd := formatToolTargetCommand(targetName, isRemote, cmd)
		purpose := strArg("purpose")
		if purpose == "" {
			purpose = strArg("title")
		}
		if purpose == "" {
			purpose = summarizeCommandPurpose(cmd)
		}
		if e.mode == "ask" {
			impact := "当前为每步确认模式，批准后在目标机执行该只读检查命令。"
			if isRemote {
				impact = fmt.Sprintf("当前为每步确认模式，批准后将在跨机目标「%s」执行该只读检查命令。", targetName)
			}
			ap := &AIApproval{
				Kind:       "readonly",
				State:      "pending",
				Title:      purpose,
				Impact:     impact,
				ToolName:   "remote_inspect",
				Command:    cmd,
				TargetID:   execTargetID,
				TargetName: targetName,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		if e.mode == "readonly" && isLikelyWriteCommand(cmd) {
			impact := "当前为只读模式，检测到潜在修改/重定向操作已拦截；请核对上方用途与下方命令，批准后执行或填入终端手动操作。"
			if isRemote {
				impact = fmt.Sprintf("当前为只读模式，检测到在跨机目标「%s」的潜在修改/重定向操作已拦截；请核对上方用途与下方命令，批准后执行。", targetName)
			}
			ap := &AIApproval{
				Kind:       "write",
				State:      "pending",
				Title:      purpose,
				Impact:     impact,
				ToolName:   "remote_exec",
				Command:    cmd,
				TargetID:   execTargetID,
				TargetName: targetName,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		start := time.Now()
		out, redacted, err := e.runCommand(ctx, execTargetID, cmd)
		auditPrefix := "AI 只读检查："
		if isRemote {
			auditPrefix = "AI 跨机只读检查："
		}
		e.web.store.logEvent(execTargetID, sourceIP(e.req), auditPrefix+truncateAudit(cmd))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: traceCmd, Status: "error", Output: err.Error()}, nil, err
		}
		status := fmt.Sprintf("readonly · %dms", time.Since(start).Milliseconds())
		if redacted {
			status += " · redacted"
		}
		return out, AIToolTrace{Name: toolName, Command: traceCmd, Status: status, Output: out, Redacted: redacted}, nil, nil

	case "remote_read_file":
		p := strArg("path")
		if p == "" {
			return "", AIToolTrace{}, nil, fmt.Errorf("path is required")
		}
		execTargetID, targetName, isRemote, err := e.resolveTarget(ctx, strArg("target_id"))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: p, Status: "error", Output: err.Error()}, nil, err
		}
		traceCmd := formatToolTargetCommand(targetName, isRemote, p)
		if isDeniedRemotePath(p, e.denyList) {
			msg := "该路径命中高敏拦截策略，已禁止读取：" + p
			e.web.store.logEvent(execTargetID, sourceIP(e.req), "AI 读取高敏文件已拦截："+truncateAudit(p))
			return msg, AIToolTrace{Name: toolName, Command: traceCmd, Status: "blocked", Output: msg, Redacted: true}, nil, nil
		}
		if e.mode == "ask" {
			purpose := strArg("purpose")
			if purpose == "" {
				purpose = "用途：只读获取目标机文件 " + p
			}
			impact := "当前为每步确认模式，批准后只读获取该文件内容（自动脱敏）。"
			if isRemote {
				impact = fmt.Sprintf("当前为每步确认模式，批准后将在跨机目标「%s」只读获取该文件内容（自动脱敏）。", targetName)
			}
			ap := &AIApproval{
				Kind:       "readonly",
				State:      "pending",
				Title:      purpose,
				Impact:     impact,
				ToolName:   "remote_read_file",
				Command:    p,
				TargetID:   execTargetID,
				TargetName: targetName,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		out, redacted, err := e.readRemoteFile(ctx, execTargetID, p)
		auditPrefix := "AI 读取文件："
		if isRemote {
			auditPrefix = "AI 跨机读取文件："
		}
		e.web.store.logEvent(execTargetID, sourceIP(e.req), auditPrefix+truncateAudit(p))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: traceCmd, Status: "error", Output: err.Error()}, nil, err
		}
		status := "readonly"
		if redacted {
			status = "readonly · redacted"
		}
		return out, AIToolTrace{Name: toolName, Command: traceCmd, Status: status, Output: out, Redacted: redacted}, nil, nil

	case "remote_exec":
		cmd := strArg("command")
		if cmd == "" {
			return "", AIToolTrace{}, nil, fmt.Errorf("command is required")
		}
		execTargetID, targetName, isRemote, err := e.resolveTarget(ctx, strArg("target_id"))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: cmd, Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		traceCmd := formatToolTargetCommand(targetName, isRemote, cmd)
		title := strArg("title")
		if title == "" {
			title = strArg("purpose")
		}
		if title == "" {
			title = summarizeCommandPurpose(cmd)
		}
		impact := strArg("impact")
		if impact == "" {
			if isRemote {
				impact = fmt.Sprintf("将在跨机目标「%s」直接修改系统状态，请确认命令内容与影响范围。", targetName)
			} else {
				impact = "将直接修改目标机状态，请确认命令内容与影响范围。"
			}
		}
		if e.mode != "full" {
			ap := &AIApproval{
				Kind:       "write",
				State:      "pending",
				Title:      title,
				Impact:     impact,
				ToolName:   "remote_exec",
				Command:    cmd,
				TargetID:   execTargetID,
				TargetName: targetName,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		start := time.Now()
		out, redacted, err := e.runCommand(ctx, execTargetID, cmd)
		auditPrefix := "AI 全放开模式执行命令："
		if isRemote {
			auditPrefix = "AI 跨机全放开模式执行命令："
		}
		e.web.store.logEvent(execTargetID, sourceIP(e.req), auditPrefix+truncateAudit(cmd))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: traceCmd, Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		status := fmt.Sprintf("full · %dms", time.Since(start).Milliseconds())
		if redacted {
			status += " · redacted"
		}
		return out, AIToolTrace{Name: toolName, Command: traceCmd, Status: status, Output: out, Write: true, Redacted: redacted}, nil, nil

	case "machine_note_read":
		execTargetID, targetName, isRemote, err := e.resolveTarget(ctx, strArg("target_id"))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: "read dashboard", Status: "error", Output: err.Error()}, nil, err
		}
		if !e.web.canAccess(e.req, execTargetID) {
			return "", AIToolTrace{Name: toolName, Command: "read dashboard", Status: "error", Output: "登录已失效或机器授权已撤销"}, nil, fmt.Errorf("登录已失效或机器授权已撤销")
		}
		traceCmd := formatToolTargetCommand(targetName, isRemote, "read dashboard")
		res, err := e.web.store.recordNote(ctx, execTargetID, "read", "", "", false)
		e.web.store.logEvent(execTargetID, sourceIP(e.req), "AI 读取机器看板")
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: traceCmd, Status: "error", Output: err.Error()}, nil, err
		}
		content := res["content"]
		out := content
		if strings.TrimSpace(out) == "" {
			out = "(当前机器看板为空)"
		}
		return out, AIToolTrace{Name: toolName, Command: traceCmd, Status: fmt.Sprintf("readonly · %d chars", utf8.RuneCountInString(content)), Output: out}, nil, nil

	case "machine_note_write":
		execTargetID, targetName, isRemote, err := e.resolveTarget(ctx, strArg("target_id"))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: "write dashboard", Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		if !e.web.canAccess(e.req, execTargetID) {
			return "", AIToolTrace{Name: toolName, Command: "write dashboard", Status: "error", Output: "登录已失效或机器授权已撤销", Write: true}, nil, fmt.Errorf("登录已失效或机器授权已撤销")
		}
		rawContent, ok := args["content"].(string)
		if !ok {
			return "", AIToolTrace{}, nil, fmt.Errorf("content is required")
		}
		writeMode := strings.ToLower(strArg("mode"))
		if writeMode == "" {
			writeMode = "replace"
		}
		if writeMode != "replace" && writeMode != "append" {
			return "", AIToolTrace{}, nil, fmt.Errorf("mode must be replace or append")
		}
		traceCmd := formatToolTargetCommand(targetName, isRemote, writeMode+" dashboard")
		nextContent := rawContent
		if writeMode == "append" {
			existing, err := e.web.store.recordNote(ctx, execTargetID, "read", "", "", false)
			if err != nil {
				return "", AIToolTrace{Name: toolName, Command: traceCmd, Status: "error", Output: err.Error(), Write: true}, nil, err
			}
			prev := existing["content"]
			if prev != "" && nextContent != "" {
				if strings.HasSuffix(prev, "\n") {
					nextContent = prev + nextContent
				} else {
					nextContent = prev + "\n" + nextContent
				}
			} else if prev != "" {
				nextContent = prev
			}
		}
		if len(nextContent) > noteLimit || !utf8.ValidString(nextContent) {
			return "", AIToolTrace{Name: toolName, Command: traceCmd, Status: "error", Output: "看板内容必须是 2 MiB 以内的 UTF-8 文本", Write: true}, nil, fmt.Errorf("看板内容必须是 2 MiB 以内的 UTF-8 文本")
		}
		res, err := e.web.store.recordNote(ctx, execTargetID, "write", nextContent, "", true)
		e.web.store.logEvent(execTargetID, sourceIP(e.req), "AI 更新机器看板（"+writeMode+"）")
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: traceCmd, Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		summary := fmt.Sprintf("已更新机器看板（%s，共 %d 字符，version=%s）", writeMode, utf8.RuneCountInString(nextContent), res["version"])
		return summary, AIToolTrace{Name: toolName, Command: traceCmd, Status: fmt.Sprintf("saved · %d chars", utf8.RuneCountInString(nextContent)), Output: summary, Write: true}, nil, nil

	case "remote_screenshot":
		execTargetID, targetName, isRemote, err := e.resolveTarget(ctx, strArg("target_id"))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: "capture desktop screenshot", Status: "error", Output: err.Error()}, nil, err
		}
		traceCmd := formatToolTargetCommand(targetName, isRemote, "capture desktop screenshot")
		purpose := strArg("purpose")
		if purpose == "" {
			purpose = "抓取远程桌面截图以查看当前界面状态"
		}
		if e.mode == "ask" {
			impact := "当前为每步确认模式，批准后将通过 VNC 抓取一帧目标机桌面截图（只读）。"
			if isRemote {
				impact = fmt.Sprintf("当前为每步确认模式，批准后将抓取跨机目标「%s」的桌面截图（只读）。", targetName)
			}
			ap := &AIApproval{
				Kind:       "readonly",
				State:      "pending",
				Title:      purpose,
				Impact:     impact,
				ToolName:   "remote_screenshot",
				Command:    "capture desktop screenshot",
				TargetID:   execTargetID,
				TargetName: targetName,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		start := time.Now()
		summary, img, err := e.captureDesktopScreenshot(ctx, execTargetID)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: traceCmd, Status: "error", Output: err.Error()}, nil, err
		}
		return summary, AIToolTrace{
			Name:    toolName,
			Command: traceCmd,
			Status:  fmt.Sprintf("readonly · %dms", time.Since(start).Milliseconds()),
			Output:  summary,
			Image:   img,
		}, nil, nil

	case "remote_record_gif":
		execTargetID, targetName, isRemote, err := e.resolveTarget(ctx, strArg("target_id"))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: "record desktop GIF", Status: "error", Output: err.Error()}, nil, err
		}
		durationSec := intArg(args, "duration_sec")
		if durationSec <= 0 {
			durationSec = 5
		}
		if durationSec > 15 {
			durationSec = 15
		}
		fps := intArg(args, "fps")
		if fps <= 0 {
			fps = 3
		}
		if fps > 6 {
			fps = 6
		}
		cmdLabel := fmt.Sprintf("record desktop GIF (%ds @ %dfps)", durationSec, fps)
		traceCmd := formatToolTargetCommand(targetName, isRemote, cmdLabel)
		purpose := strArg("purpose")
		if purpose == "" {
			purpose = fmt.Sprintf("录制 %d 秒远程桌面 GIF 观察动态变化", durationSec)
		}
		if e.mode == "ask" {
			paramJSON, _ := json.Marshal(map[string]int{"duration_sec": durationSec, "fps": fps})
			impact := fmt.Sprintf("当前为每步确认模式，批准后将通过 VNC 录制 %d 秒（%d FPS）桌面 GIF（只读）。", durationSec, fps)
			if isRemote {
				impact = fmt.Sprintf("当前为每步确认模式，批准后将录制跨机目标「%s」的 %d 秒桌面 GIF（只读）。", targetName, durationSec)
			}
			ap := &AIApproval{
				Kind:       "readonly",
				State:      "pending",
				Title:      purpose,
				Impact:     impact,
				ToolName:   "remote_record_gif",
				Command:    string(paramJSON),
				TargetID:   execTargetID,
				TargetName: targetName,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		start := time.Now()
		summary, img, err := e.recordDesktopGIF(ctx, execTargetID, durationSec, fps)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: traceCmd, Status: "error", Output: err.Error()}, nil, err
		}
		return summary, AIToolTrace{
			Name:    toolName,
			Command: traceCmd,
			Status:  fmt.Sprintf("readonly · %dms", time.Since(start).Milliseconds()),
			Output:  summary,
			Image:   img,
		}, nil, nil

	case "remote_desktop_action":
		act, err := parseVNCActionFromArgs(args)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: strArg("action"), Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		execTargetID, targetName, isRemote, err := e.resolveTarget(ctx, strArg("target_id"))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: summarizeVNCAction(act), Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		actionSummary := summarizeVNCAction(act)
		traceCmd := formatToolTargetCommand(targetName, isRemote, actionSummary)
		purpose := strArg("purpose")
		if purpose == "" {
			purpose = "远程桌面操作：" + actionSummary
		}
		if e.mode != "full" {
			actionJSON, _ := json.Marshal(act)
			impact := fmt.Sprintf("将在目标机远程桌面执行 GUI 操作：%s。请核对坐标/按键后批准。", actionSummary)
			if isRemote {
				impact = fmt.Sprintf("将在跨机目标「%s」远程桌面执行 GUI 操作：%s。请核对后批准。", targetName, actionSummary)
			}
			ap := &AIApproval{
				Kind:       "write",
				State:      "pending",
				Title:      purpose,
				Impact:     impact,
				ToolName:   "remote_desktop_action",
				Command:    string(actionJSON),
				TargetID:   execTargetID,
				TargetName: targetName,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		start := time.Now()
		result, err := e.performDesktopAction(ctx, execTargetID, act)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: traceCmd, Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		return result, AIToolTrace{
			Name:    toolName,
			Command: traceCmd,
			Status:  fmt.Sprintf("executed · %dms", time.Since(start).Milliseconds()),
			Output:  result,
			Write:   true,
		}, nil, nil

	default:
		return "", AIToolTrace{}, nil, fmt.Errorf("unknown tool: %s", toolName)
	}
}

type limitedBuffer struct {
	buf bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remain := (256 * 1024) - b.buf.Len()
	if remain <= 0 {
		return len(p), nil
	}
	if len(p) > remain {
		p = p[:remain]
	}
	_, _ = b.buf.Write(p)
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }

func truncateAudit(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\n", " "), "\r", " ")
	s, _ = redactSensitiveText(s)
	if len(s) > 120 {
		return s[:120] + "..."
	}
	return s
}

const aiGenUISystemPrompt = `
[Inline Interactive UI enabled for this session]
This chat renders ` + "```ui" + ` fenced blocks as live interactive cards. Use ` + "```ui" + ` when structured visualization or interactive controls make the answer clearer (health summaries, metrics, tables, charts, security findings, remediation plans, parameter calculators, or clickable follow-ups/terminal commands). Keep simple short answers in plain text.
Open with one brief plain-text sentence before a ` + "```ui" + ` block, wrap each UI in one Card(...), and ground all numbers/status in actual tool output (never fabricate metrics or embed secrets).

DSL syntax: function-call expressions only (NEVER YAML or indented blocks like ` + "`Card\\n  Title: ...`" + `). One statement per line; quote all strings with double quotes and wrap children/rows in ` + "`[...]`" + `. ` + "`$x = 10`" + ` declares reactive local state; ` + "`name = expr`" + ` binds a value; ` + "`f = (a, b) => expr`" + ` defines a helper; bare expressions render. JS expressions (` + "`?: ?? ?. ...spread`" + `, array/string methods, ` + "`Math.*`" + `, ` + "`round(x, d)`" + `, ` + "`fmt(x, d)`" + `, ` + "`sum(list)`" + `) are supported; no ` + "`if`" + `, ` + "`for`" + `, or reassignment. Named arguments go last, e.g. ` + "`Slider($n, 1, 100, label: \"Workers\")`" + `.
Components (tone: neutral|good|warn|bad|info):
- Layout: Card(title, children) · Row(children) · Stack(children) · Grid(children, columns?) · Tabs(labels, children) · Details(title, children, open?) · Divider()
- Content: Text(text, tone?) · Callout(text, tone?, title?) · Metric(label, value, note?, tone?) · Badge(text, tone?) · KeyValue(pairs) · List(items)
- Data: Table(columns, rows) · Chart(type: "bar"|"line"|"area"|"pie", labels, series, unit?, stacked?) · Sparkline(values, tone?) · Progress(value, max?, label?, tone?) · Gauge(value, min?, max?, label?, tone?) · SegmentedBar(parts, unit?) · Steps(items) · Timeline(items) · Code(code, language?) · Logs(output, command?, exit?) · Findings(items, title?) · Status(items) · Plan(steps, submit?)
- Inputs: Slider($v, min, max, step?, label?) · Toggle($v, label) · Choice($v, options, label?) · Select($v, options, label?) · Checklist($v, options, label?) · Input($v, label?, placeholder?) · TextArea($v, label?, placeholder?) · Button(label, action?, variant: "primary"|"secondary"|"destructive"?) · Form(children, submit?) · FollowUps(prompts)
Actions: Send(text) · FillTerminal(command) · Set($state, value) · Copy(text) — an array runs in order. FillTerminal(command) fills the WebSSH terminal input for user review without auto-executing.
Example:
` + "```ui" + `
Card("SSH Hosts (2)", [
  Table(["Name", "Address", "Status"], [
    ["web-1", "10.0.0.1:22", Badge("Enabled", tone: "good")],
    ["db-1", "10.0.0.2:22", Badge("Disabled", tone: "warn")]
  ])
])
` + "```" + ``

const machineDashboardSystemPrompt = `
[Machine State Dashboard Specification — strictly for machine_note_write, separate from chat replies]
The bound machine dashboard panel is a persistent System State Dashboard rendered strictly as raw GenUI DSL (Markdown is DISABLED; NEVER wrap machine_note_write content in ` + "```ui" + ` fences).
STRICT TRIGGER RULE: ONLY call machine_note_write when the user explicitly asks to record, organize, or update the dashboard (or triggers a dashboard refresh prompt). NEVER create, modify, or overwrite the dashboard unprompted during normal Q&A, inspection, troubleshooting, or after executing server changes — simply reply in chat.

Content rules (Record System State ONLY, NEVER Process):
- Record ONLY the current, verified state of the server: OS/kernel/arch/uptime, CPU/load/memory/swap & disk mount utilization, active services & listening ports, containers/runtimes (Docker, systemd units, databases, language runtimes), verified service directories & config paths, SSH/firewall/security posture, active unresolved alerts, and the latest sync timestamp.
- NEVER record troubleshooting steps, executed command history, trial-and-error attempts, raw log dumps, or chronological activity timelines.
- Do NOT use process/chat components (Timeline, Steps, Logs, Plan, FollowUps) in the machine dashboard.
- Always call machine_note_read first, merge new findings into existing verified facts (preserving valid paths/conventions while updating stale metrics in place and removing resolved alerts), and save the complete dashboard via machine_note_write(mode="replace"). Avoid mode="append" so historical snapshots never stack up.

Structure & Tabs rules (Use Tabs extensively to separate categories and counts):
- Wrap the entire dashboard in one top-level Card("<Host Name or Role>", [...]).
- Place a compact top summary Row([Metric(...), ...]) with 2-4 key KPIs (e.g. OS/uptime, CPU/load, memory/disk, last sync), plus a single Callout(..., tone: "warn"|"bad") only when active alerts exist.
- Use Tabs(labels, children) as the primary body to separate distinct system dimensions and item counts instead of a long flat page. Put item counts directly in tab labels when applicable, e.g. ["系统概览", "服务与端口 (5)", "存储挂载 (3)", "容器与环境 (4)", "路径与安全", "异常 (1)"].
- When a single category has multiple subsets or large counts (e.g. running vs stopped services/containers, or multiple project groups), use nested Tabs or local Choice($filter, [...]) filtering inside that tab.
- Tabs syntax rule: labels and children MUST have the exact same length (1-to-1 match), and each entry in children MUST be a single container node (prefer Stack([...])).
- Keep actionable buttons concise in a single footer Row: use Button(..., Send(...)) to let the user re-sync full state or re-check specific items via AI (and optionally FillTerminal(command) for safe read-only terminal commands).

Machine Dashboard GenUI DSL syntax (function-call expressions only; NEVER YAML/indented blocks or Markdown):
- One statement per line; double-quote all strings; wrap children/rows in [...]; named arguments go last.
- Optional local reactive state: $filter = "all" · bindings: name = expr · helpers: f = (a) => expr · JS expressions (?: ?? ?. ...spread, array/string methods, Math.*, round(x, d), fmt(x, d), sum(list)); no if/for/reassignment.
- Allowed components (tone: neutral|good|warn|bad|info):
  * Layout: Card(title, children) · Tabs(labels, children) · Stack(children) · Row(children) · Grid(children, columns?) · Details(title, children, open?) · Divider()
  * State & Data: Metric(label, value, note?, tone?) · Badge(text, tone?) · KeyValue(pairs) · Table(columns, rows) · Progress(value, max?, label?, tone?) · Gauge(value, min?, max?, label?, tone?) · SegmentedBar(parts, unit?) · Chart(type: "bar"|"line"|"area"|"pie", labels, series, unit?, stacked?) · Callout(text, tone?, title?) · Text(text, tone?) · List(items) · Status(items) · Findings(items, title?)
  * Controls & Actions: Choice($v, options, label?) · Select($v, options, label?) · Button(label, action?, variant: "primary"|"secondary"|"destructive"?) · Send(text) · FillTerminal(command) · Set($state, value) · Copy(text)

Machine State Dashboard Example (pass raw DSL below to machine_note_write without fences):
Card("prod-web-01", [
  Row([
    Metric("系统与运行", "Ubuntu 24.04", note: "运行 48 天 · 4C8G", tone: "good"),
    Metric("CPU / 负载", "18%", note: "Load 0.42 / 0.38", tone: "good"),
    Metric("内存 / 磁盘", "62% / 71%", note: "/data 占用最高", tone: "info"),
    Metric("最近同步", "2026-12-20 15:00", note: "异常 1", tone: "warn")
  ]),
  Tabs(
    ["系统概览", "服务与端口 (2)", "存储挂载 (2)", "路径与安全", "异常 (1)"],
    [
      Stack([
        Progress(62, 100, label: "内存使用率", tone: "info"),
        KeyValue({"内核架构": "6.8.0-generic (x86_64)", "主机地址": "10.0.1.12:22", "登录用户": "ubuntu"})
      ]),
      Stack([
        Table(["服务", "监听端口", "状态", "备注"], [
          ["nginx", "0.0.0.0:80, 443", Badge("active", tone: "good"), "反向代理"],
          ["postgresql", "127.0.0.1:5432", Badge("active", tone: "good"), "主库"]
        ])
      ]),
      Stack([
        Table(["挂载点", "容量", "已用", "状态"], [
          ["/", "80 GiB", "34%", Badge("正常", tone: "good")],
          ["/data", "500 GiB", "71%", Badge("正常", tone: "info")]
        ])
      ]),
      Stack([
        KeyValue({"Nginx 配置": "/etc/nginx/conf.d", "应用目录": "/opt/app", "SSH 策略": "仅密钥登录"})
      ]),
      Stack([
        Callout("/var/log/nginx 日志增长较快，请关注轮转配置", tone: "warn", title: "待关注项")
      ])
    ]
  ),
  Row([
    Button("全量刷新状态", Send("请先读取当前机器看板，通过只读检查核对最新系统资源、服务端口、磁盘容器与安全状态，合并保留有效路径配置后用 Tabs 原地更新状态看板（只记当前状态，不记过程）。"), variant: "primary"),
    Button("复查异常项", Send("请只读复查当前看板中的异常项最新状态，若已恢复则移除并更新各 Tab 计数。"), variant: "secondary")
  ])
])`

func buildMachineSystemPrompt(target Target, mode string, genui bool) string {
	var b strings.Builder
	b.WriteString("You are the SSH Gateway per-machine security & operations assistant.\n")
	b.WriteString("Respond concisely in the user's language (default Chinese). Ground every conclusion in actual evidence returned by remote tools; if evidence is missing or permission is denied, explicitly state it cannot be determined.\n")
	b.WriteString(fmt.Sprintf("Target machine: name=%s, id=%s, host=%s:%d, user=%s", target.Name, target.ID, target.Host, target.Port, target.User))
	if len(target.Tags) > 0 {
		b.WriteString(", tags=" + strings.Join(target.Tags, ","))
	}
	if target.Remark != "" {
		b.WriteString("\nTarget remark: " + target.Remark)
	}
	b.WriteString("\nExecution policy: ")
	switch mode {
	case "chat":
		b.WriteString("CHAT-ONLY MODE (no SSH connection or remote tools available). Answer directly using general operations knowledge and any text, logs, or screenshots the user provides. Do not attempt to call remote tools; if live host inspection is required, suggest commands the user can run or ask them to switch to Read-only mode.")
	case "full":
		b.WriteString("FULL MODE (read & write allowed). Always verify changes with a read-only check after modifying the machine.")
	case "ask":
		b.WriteString("ASK MODE (every tool call requires user approval). Propose concise, targeted read-only or remediation commands.")
	default:
		b.WriteString("READ-ONLY MODE (read-only inspection runs automatically; any modifying command must use remote_exec so the user gets an approval card before execution).")
	}
	if mode != "chat" {
		b.WriteString("\nTool explanation rule: Whenever calling remote_inspect, remote_read_file, or remote_exec, always fill `purpose` (or `title` + `impact`) with a short, plain Chinese explanation of what the command does so the administrator immediately understands its purpose on any approval card.")
		b.WriteString("\nMulti-server tools: You can call list_authorized_targets (with optional `query` or `tag`) to discover other SSH servers authorized for the current logged-in account, and pass their `target_id` to remote_inspect, remote_read_file, remote_exec, machine_note_read, or machine_note_write to inspect or coordinate across multiple servers simultaneously (strictly enforced by the current account's permissions and execution policy).")
		b.WriteString("\nMachine state dashboard tools: You can call machine_note_read to read the persistent System State Dashboard (GenUI DSL) of a machine, but NEVER call machine_note_write unless the user explicitly asks to record, organize, or update the dashboard (or triggers a dashboard refresh prompt). Do NOT proactively or automatically update the dashboard during normal Q&A, inspections, troubleshooting, or after modifying the server — reply in chat only. When explicitly requested, updating the machine dashboard follows its own standalone specification below (raw GenUI DSL without fences, system state only without troubleshooting steps/timelines, organized with Tabs by category and count) and is separate from chat reply formatting.")
		if target.VNCEnabled {
			b.WriteString("\nRemote desktop (VNC) tools: VNC is enabled on this machine. You can call remote_screenshot (read-only) to inspect the live GUI desktop, remote_record_gif (read-only, 1-15s) to capture animated desktop progress, and propose GUI clicks/typing/key combos via remote_desktop_action (requires user approval outside full mode; always pass ref_width and ref_height matching the screenshot dimensions).")
		}
		if genui {
			b.WriteString("\nChat reply format: interactive chat cards (wrapped in ```ui fences) are enabled per the Inline Interactive UI section below, strictly for chat messages — do NOT mix chat/process components (Timeline/Steps/Logs/Plan/FollowUps) into machine_note_write.")
		} else {
			b.WriteString("\nChat reply format: keep chat replies in concise plain text only (do NOT emit ```ui blocks in chat replies). Use GenUI DSL strictly for machine_note_write per the Machine State Dashboard Specification below.")
		}
		b.WriteString("\n")
		b.WriteString(machineDashboardSystemPrompt)
	}
	if genui {
		b.WriteString("\n")
		b.WriteString(aiGenUISystemPrompt)
	}
	return b.String()
}

func (web *Web) compactSessionHistory(ctx context.Context, piPath string, model resolvedAIModel, existingSummary string, messages []AIMessage) string {
	var raw strings.Builder
	if strings.TrimSpace(existingSummary) != "" {
		raw.WriteString("已有历史摘要：\n")
		raw.WriteString(strings.TrimSpace(existingSummary))
		raw.WriteString("\n\n新增待压缩对话：\n")
	}
	for _, m := range messages {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		text := strings.TrimSpace(m.Content)
		if text == "" {
			continue
		}
		runes := []rune(text)
		if len(runes) > 1200 {
			text = string(runes[:1200]) + "..."
		}
		raw.WriteString(m.Role)
		raw.WriteString(": ")
		raw.WriteString(text)
		raw.WriteString("\n")
		if raw.Len() > 32000 {
			break
		}
	}
	source := strings.TrimSpace(raw.String())
	if source == "" {
		return strings.TrimSpace(existingSummary)
	}
	compactCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	res, err := runAIRuntime(compactCtx, aiRunRequest{
		PiPath:       piPath,
		Model:        model,
		Thinking:     "off",
		SystemPrompt: "你是运维会话上下文压缩器。请将以下历史对话压缩为简洁、结构化的中文要点（保留关键服务器路径、配置结论、已执行操作、未解决待办与用户偏好），控制在 800 字以内，严禁输出任何敏感密钥。",
		UserPrompt:   source,
	})
	if err == nil && strings.TrimSpace(res.Text) != "" {
		clean, _ := redactSensitiveText(strings.TrimSpace(res.Text))
		return clean
	}
	// 模型摘要失败时降级为紧凑截断，保证不阻塞正常对话。
	runes := []rune(source)
	if len(runes) > 1600 {
		return string(runes[:1600]) + "..."
	}
	return source
}

func (web *Web) sendUnifiedAIMessage(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	session, err := web.store.getAISessionByID(r.Context(), sessionID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if err := web.authorizeAISession(r, session); err != nil {
		machineFailure(w, err)
		return
	}
	web.sendAIMessageCore(w, r, session, userID)
}

func (web *Web) sendAIMessage(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)

	session, err := web.store.getAISession(r.Context(), sessionID, targetID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.sendAIMessageCore(w, r, session, userID)
}

func (web *Web) sendAIMessageCore(w http.ResponseWriter, r *http.Request, session AISession, userID string) {
	targetID := session.TargetID
	var in aiSendMessageInput
	if err := decodeLargeAIJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	images, err := validateAIImages(in.Images)
	if err != nil {
		machineFailure(w, err)
		return
	}
	content := strings.TrimSpace(in.Content)
	if content == "" && len(images) == 0 {
		apiError(w, 400, "消息内容需为 1～8000 字的有效文本")
		return
	}
	if !utf8.ValidString(content) || len(utf16.Encode([]rune(content))) > 8000 {
		apiError(w, 400, "消息内容需为 1～8000 字的有效文本")
		return
	}
	if content == "" && len(images) > 0 {
		content = "请结合当前机器状态分析附带的图片内容。"
	}

	if strings.TrimSpace(in.ModelID) != "" {
		session.ModelID = strings.TrimSpace(in.ModelID)
	}
	if strings.TrimSpace(in.Thinking) != "" {
		th, ok := normalizeAIThinking(in.Thinking)
		if !ok {
			apiError(w, 400, "思考强度无效")
			return
		}
		session.Thinking = th
	}
	if strings.TrimSpace(in.Mode) != "" {
		mode, ok := normalizeAIMode(in.Mode)
		if !ok {
			apiError(w, 400, "执行模式无效")
			return
		}
		session.Mode = mode
	}
	if in.GenUI != nil {
		session.GenUI = *in.GenUI
	}

	resolvedModel, cfg, err := web.store.resolveAIModel(r.Context(), session.ModelID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	session.ModelID = resolvedModel.ID
	effectiveThinking := session.Thinking
	if !resolvedModel.SupportsThinking {
		effectiveThinking = "off"
	}

	// 自动使用首条问题更新默认标题
	if session.Title == "新会话" || session.Title == "系统助手" || session.Title == "New chat" || session.Title == "System Assistant" {
		firstLine := strings.TrimSpace(strings.Split(content, "\n")[0])
		runes := []rune(firstLine)
		if len(runes) > 22 {
			firstLine = string(runes[:22]) + "…"
		}
		if firstLine != "" {
			session.Title = firstLine
		}
	}
	session.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	_, _ = web.store.db.ExecContext(r.Context(),
		`UPDATE ai_sessions SET title=?, model_id=?, thinking=?, mode=?, genui_enabled=?, updated_at=? WHERE id=? AND user_id=?`,
		session.Title, session.ModelID, session.Thinking, session.Mode, aiBoolInt(session.GenUI), session.UpdatedAt, session.ID, userID,
	)

	displayUserContent := content
	promptForModel := content
	if termOut := strings.TrimSpace(in.TerminalOutput); termOut != "" {
		cleanTerm, _ := redactSensitiveText(termOut)
		displayUserContent = content + "\n\n[Terminal output]\n" + cleanTerm
		promptForModel = content + "\n\nAttached recent terminal output (redacted):\n```\n" + cleanTerm + "\n```"
	}

	prevMessages, err := web.store.listAIMessagesForSession(r.Context(), session.ID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if session.ContextTokens >= aiAutoCompactThreshold && len(prevMessages) > 4 {
		cutoff := len(prevMessages) - 4
		compacted := web.compactSessionHistory(r.Context(), cfg.PiPath, resolvedModel, session.ContextSummary, prevMessages[:cutoff])
		if compacted != "" {
			session.ContextSummary = compacted
			estTokens := int64(utf8.RuneCountInString(compacted)/2) + 512
			session.ContextTokens = estTokens
			_, _ = web.store.db.ExecContext(r.Context(),
				`UPDATE ai_sessions SET context_summary=?, context_tokens=? WHERE id=? AND target_id=? AND user_id=?`,
				session.ContextSummary, session.ContextTokens, session.ID, targetID, userID,
			)
			web.store.logEvent(targetID, sourceIP(r), "AI 会话上下文达到 380k，已自动压缩")
		}
	}
	history := make([]aiTurnMessage, 0, len(prevMessages)+1)
	if strings.TrimSpace(session.ContextSummary) != "" {
		history = append(history, aiTurnMessage{
			Role:    "assistant",
			Content: "[自动压缩的历史上下文摘要]\n" + strings.TrimSpace(session.ContextSummary),
		})
	}
	maxRecent := 16
	if strings.TrimSpace(session.ContextSummary) != "" {
		maxRecent = 6
	}
	startIdx := 0
	if len(prevMessages) > maxRecent {
		startIdx = len(prevMessages) - maxRecent
	}
	for _, m := range prevMessages[startIdx:] {
		if m.Role == "user" || m.Role == "assistant" {
			history = append(history, aiTurnMessage{Role: m.Role, Content: m.Content})
		}
	}

	var (
		systemPrompt string
		toolScope    string
	)
	if session.Scope == "system" {
		toolScope = "system"
		systemPrompt = buildSystemAISystemPrompt(session.Mode, session.GenUI)
	} else if session.Scope == "apikey" {
		toolScope = "apikey"
		keyItem, err := web.store.getAPIKeyItem(r.Context(), targetID)
		if err != nil {
			machineFailure(w, err)
			return
		}
		session.TargetName = keyItem.Name
		systemPrompt = buildAPIKeySystemPrompt(keyItem, session.Mode, session.GenUI, web.isAdmin(r))
	} else {
		targetRecord, err := web.store.Get(r.Context(), targetID)
		if err != nil {
			machineFailure(w, err)
			return
		}
		session.TargetName = targetRecord.Name
		systemPrompt = buildMachineSystemPrompt(targetRecord, session.Mode, session.GenUI)
	}

	auth := captureAIAuthSnapshot(r)
	run, err := web.runManager().startRun(session, userID, "message", resolvedModel.Name, effectiveThinking, nil, "", aiRunTimeout)
	if err != nil {
		machineFailure(w, err)
		return
	}

	userMsg, err := web.store.insertAIMessage(r.Context(), AIMessage{
		SessionID: session.ID,
		Role:      "user",
		Content:   displayUserContent,
		Images:    images,
	})
	if err != nil {
		run.finishError(session, err)
		web.runManager().completeRun(run, aiRunStatusError, err.Error())
		machineFailure(w, err)
		return
	}
	run.setUserMessage(session, userMsg)

	go web.executeAIMessageRun(run, session, userID, auth, cfg, resolvedModel, effectiveThinking, toolScope, systemPrompt, history, promptForModel, images)

	wantsAsync := r.URL.Query().Get("async") == "1"
	if wantsAsync {
		snap := run.snapshot()
		sessOut := session
		if snap.Session != nil {
			sessOut = *snap.Session
		}
		jsonResponse(w, 200, map[string]any{
			"session":      sessOut,
			"user_message": userMsg,
			"run":          snap,
		})
		return
	}

	wantsStream := strings.Contains(r.Header.Get("Accept"), "text/event-stream") || r.URL.Query().Get("stream") == "1"
	if wantsStream {
		web.serveAIRunSSE(w, r, run, 0)
		return
	}

	// Legacy synchronous JSON caller: wait for the server-side run to finish,
	// while never canceling the run if the client disconnects mid-flight.
	select {
	case <-r.Context().Done():
		return
	case <-run.doneCh:
	}

	snap := run.snapshot()
	if snap.Status == aiRunStatusError {
		if rerr := run.resultError(); rerr != nil {
			machineFailure(w, rerr)
		} else {
			machineFailure(w, fail(502, snap.Error))
		}
		return
	}
	sessOut := session
	if snap.Session != nil {
		sessOut = *snap.Session
	}
	donePayload := map[string]any{
		"session":       sessOut,
		"user_message":  userMsg,
		"assistant_msg": snap.AssistantMsg,
		"engine":        snap.Engine,
	}
	jsonResponse(w, 200, donePayload)
}

func (web *Web) executeAIMessageRun(
	run *aiActiveRun,
	session AISession,
	userID string,
	auth aiAuthSnapshot,
	cfg storedAISettings,
	resolvedModel resolvedAIModel,
	effectiveThinking string,
	toolScope string,
	systemPrompt string,
	history []aiTurnMessage,
	promptForModel string,
	images []AIImage,
) {
	detachedReq := auth.request(run.ctx, false)
	var executor aiToolExecutor
	if session.Mode != "chat" {
		switch session.Scope {
		case "system":
			executor = &gatewaySystemExecutor{
				web:       web,
				req:       detachedReq,
				sessionID: session.ID,
				mode:      session.Mode,
				denyList:  cfg.DenyList,
			}
		case "apikey":
			executor = &gatewayAPIKeyExecutor{
				web:       web,
				req:       detachedReq,
				sessionID: session.ID,
				keyID:     session.TargetID,
				mode:      session.Mode,
			}
		default:
			authCopy := auth
			executor = &gatewayRemoteExecutor{
				web:      web,
				req:      detachedReq,
				auth:     &authCopy,
				targetID: session.TargetID,
				mode:     session.Mode,
				denyList: cfg.DenyList,
			}
		}
	}

	runReq := aiRunRequest{
		EngineMode:   cfg.EngineMode,
		PiPath:       cfg.PiPath,
		Model:        resolvedModel,
		Thinking:     effectiveThinking,
		ToolScope:    toolScope,
		SystemPrompt: systemPrompt,
		History:      history,
		UserPrompt:   promptForModel,
		Images:       images,
		Executor:     executor,
		OnDelta:      run.appendDelta,
		OnThinking:   run.appendThinking,
		OnTool:       run.appendTool,
	}

	result, runErr := runAIRuntime(run.ctx, runReq)

	// Explicit user stop: preserve partial output into SQLite.
	if run.isStopRequested() {
		partialText, partialTools, partialBlocks := run.partialState()
		trimmed := strings.TrimSpace(partialText)
		var stoppedMsg *AIMessage
		if trimmed != "" || len(partialTools) > 0 || len(partialBlocks) > 0 {
			stoppedNote := "*已停止生成*"
			contentOut := stoppedNote
			if trimmed != "" {
				contentOut = trimmed + "\n\n" + stoppedNote
			}
			appendTextBlock(&partialBlocks, stoppedNote)
			dbCtx, dbCancel := context.WithTimeout(context.Background(), 5*time.Second)
			if saved, serr := web.store.insertAIMessage(dbCtx, AIMessage{
				SessionID:  session.ID,
				Role:       "assistant",
				Content:    contentOut,
				ModelLabel: resolvedModel.Name,
				Thinking:   effectiveThinking,
				Tools:      partialTools,
				Blocks:     partialBlocks,
			}); serr == nil {
				stoppedMsg = &saved
				session.UpdatedAt = saved.CreatedAt
			}
			dbCancel()
		}
		nextStatus := aiRunStatusIdle
		dbCtx, dbCancel := context.WithTimeout(context.Background(), 3*time.Second)
		if web.store.sessionHasPendingApproval(dbCtx, session.ID) {
			nextStatus = aiRunStatusWaitingApproval
		}
		dbCancel()
		session.RunStatus = nextStatus
		session.ActiveRunID = ""
		session.LastError = ""
		run.finishStopped(session, stoppedMsg)
		web.runManager().completeRun(run, nextStatus, "")
		return
	}

	if runErr != nil {
		errObj := fail(502, runErr.Error())
		session.RunStatus = aiRunStatusError
		session.ActiveRunID = ""
		session.LastError = runErr.Error()
		run.finishError(session, errObj)
		web.runManager().completeRun(run, aiRunStatusError, runErr.Error())
		return
	}

	replyText := strings.TrimSpace(result.Text)
	blocks := result.Blocks
	if replyText == "" {
		if result.Approval != nil {
			replyText = "该操作需要你的确认后才会执行，请核对下方命令预览。"
			appendTextBlock(&blocks, replyText)
		} else if len(result.Tools) > 0 {
			replyText = "已完成工具检查，请展开上方工具调用查看输出结果。"
			appendTextBlock(&blocks, replyText)
		} else {
			errMsg := "模型未返回任何内容，请检查模型配置、API URL 或思考强度设置"
			session.RunStatus = aiRunStatusError
			session.ActiveRunID = ""
			session.LastError = errMsg
			run.finishError(session, fail(502, errMsg))
			web.runManager().completeRun(run, aiRunStatusError, errMsg)
			return
		}
	}

	dbCtx, dbCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer dbCancel()

	assistantMsg, err := web.store.insertAIMessage(dbCtx, AIMessage{
		SessionID:  session.ID,
		Role:       "assistant",
		Content:    replyText,
		ModelLabel: resolvedModel.Name,
		Thinking:   effectiveThinking,
		Tools:      result.Tools,
		Blocks:     blocks,
		Approval:   result.Approval,
	})
	if err != nil {
		session.RunStatus = aiRunStatusError
		session.ActiveRunID = ""
		session.LastError = err.Error()
		run.finishError(session, err)
		web.runManager().completeRun(run, aiRunStatusError, err.Error())
		return
	}
	if assistantMsg.Approval != nil {
		cp := *assistantMsg.Approval
		cp.PayloadEnc = ""
		assistantMsg.Approval = &cp
	}
	if result.Usage.TotalTokens > 0 || result.Usage.InputTokens > 0 || result.Usage.OutputTokens > 0 {
		now := time.Now().UTC().Format(time.RFC3339Nano)
		ctxTokens := result.Usage.ContextTokens
		if ctxTokens <= 0 {
			ctxTokens = result.Usage.TotalTokens
		}
		if _, uerr := web.store.db.ExecContext(dbCtx,
			`UPDATE ai_sessions SET input_tokens=input_tokens+?, output_tokens=output_tokens+?, total_tokens=total_tokens+?, context_tokens=CASE WHEN ?>0 THEN ? ELSE context_tokens END, updated_at=? WHERE id=? AND user_id=?`,
			result.Usage.InputTokens, result.Usage.OutputTokens, result.Usage.TotalTokens, ctxTokens, ctxTokens, now, session.ID, userID,
		); uerr == nil {
			session.InputTokens += result.Usage.InputTokens
			session.OutputTokens += result.Usage.OutputTokens
			session.TotalTokens += result.Usage.TotalTokens
			if ctxTokens > 0 {
				session.ContextTokens = ctxTokens
			}
			session.UpdatedAt = now
		}
	} else {
		session.UpdatedAt = assistantMsg.CreatedAt
	}

	nextStatus := aiRunStatusIdle
	if assistantMsg.Approval != nil && assistantMsg.Approval.State == "pending" {
		nextStatus = aiRunStatusWaitingApproval
	} else if web.store.sessionHasPendingApproval(dbCtx, session.ID) {
		nextStatus = aiRunStatusWaitingApproval
	}
	session.RunStatus = nextStatus
	session.ActiveRunID = ""
	session.LastError = ""

	run.finishDone(session, &assistantMsg, nil, result.Engine)
	web.runManager().completeRun(run, nextStatus, "")
}

type aiApprovalDecisionInput struct {
	Decision string `json:"decision"` // "approve" | "reject"
}

func (web *Web) decideUnifiedAIApproval(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionId")
	messageID := r.PathValue("messageId")
	userID := web.sessionID(r)
	session, err := web.store.getAISessionByID(r.Context(), sessionID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if err := web.authorizeAISession(r, session); err != nil {
		machineFailure(w, err)
		return
	}
	web.decideAIApprovalCore(w, r, session, messageID)
}

func (web *Web) decideAIApproval(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	sessionID := r.PathValue("sessionId")
	messageID := r.PathValue("messageId")
	userID := web.sessionID(r)

	session, err := web.store.getAISession(r.Context(), sessionID, targetID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.decideAIApprovalCore(w, r, session, messageID)
}

func (web *Web) decideAIApprovalCore(w http.ResponseWriter, r *http.Request, session AISession, messageID string) {
	targetID := session.TargetID
	var in aiApprovalDecisionInput
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	if in.Decision != "approve" && in.Decision != "reject" {
		apiError(w, 400, "审批决定无效")
		return
	}

	var approvalJSON string
	err := web.store.db.QueryRowContext(r.Context(),
		`SELECT approval_json FROM ai_messages WHERE id=? AND session_id=?`,
		messageID, session.ID,
	).Scan(&approvalJSON)
	if errors.Is(err, sql.ErrNoRows) || approvalJSON == "" {
		apiError(w, 404, "待审批操作不存在")
		return
	}
	if err != nil {
		machineFailure(w, err)
		return
	}
	var ap AIApproval
	if err := json.Unmarshal([]byte(approvalJSON), &ap); err != nil {
		machineFailure(w, err)
		return
	}
	if ap.State != "pending" {
		apiError(w, 409, "该操作已完成审批")
		return
	}

	userID := web.sessionID(r)
	now := time.Now().UTC().Format(time.RFC3339)
	if in.Decision == "reject" {
		ap.State = "rejected"
		ap.DecidedAt = now
		ap.PayloadEnc = ""
		updatedJSON, _ := json.Marshal(ap)
		_, _ = web.store.db.ExecContext(r.Context(), `UPDATE ai_messages SET approval_json=? WHERE id=? AND session_id=?`, string(updatedJSON), messageID, session.ID)
		web.store.logEvent(targetID, sourceIP(r), "拒绝 AI 建议操作："+truncateAudit(ap.Command))
		cancelText := "已取消该操作，不会对目标机器进行任何修改。"
		if session.Scope == "system" {
			cancelText = "已取消该系统配置操作，未做任何修改。"
		} else if session.Scope == "apikey" {
			cancelText = "已取消该 Key 操作，未发起请求或执行脚本。"
		}
		followMsg, err := web.store.insertAIMessage(r.Context(), AIMessage{
			SessionID: session.ID,
			Role:      "assistant",
			Content:   cancelText,
		})
		if err != nil {
			machineFailure(w, err)
			return
		}
		nextStatus := aiRunStatusIdle
		if web.store.sessionHasPendingApproval(r.Context(), session.ID) {
			nextStatus = aiRunStatusWaitingApproval
		}
		web.runManager().clearLastError(session.ID)
		web.runManager().broadcastStatus(userID, aiSessionStatusEvent{
			SessionID: session.ID,
			Scope:     session.Scope,
			TargetID:  session.TargetID,
			RunStatus: nextStatus,
			UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		})
		jsonResponse(w, 200, map[string]any{"approval": ap, "followup": followMsg})
		return
	}

	// Pre-validate synchronous authorization & payload integrity before spawning background approval run.
	var systemArgs map[string]any
	if session.Scope == "system" || session.Scope == "apikey" {
		if session.Scope == "system" && !web.isAdmin(r) {
			apiError(w, 403, "仅管理员可操作")
			return
		}
		if session.Scope == "apikey" && !web.canAccessAPIKey(r, session.TargetID) {
			apiError(w, 403, "没有此 Key 的访问权限")
			return
		}
		if ap.PayloadEnc == "" {
			apiError(w, 400, "审批记录缺少可执行参数")
			return
		}
		plainPayload, err := web.store.decryptAIKey("approval:"+session.ID, ap.PayloadEnc)
		if err != nil {
			machineFailure(w, err)
			return
		}
		if err := json.Unmarshal([]byte(plainPayload), &systemArgs); err != nil {
			apiError(w, 400, "审批参数解析失败")
			return
		}
	} else {
		if apTarget := strings.TrimSpace(ap.TargetID); apTarget != "" && apTarget != targetID {
			if !identifier.MatchString(apTarget) || !web.canAccess(r, apTarget) {
				apiError(w, 403, "当前账号无权访问该目标服务器或授权已撤销")
				return
			}
		}
		if ap.ToolName == "remote_desktop_action" {
			var act VNCAction
			if err := json.Unmarshal([]byte(ap.Command), &act); err != nil {
				apiError(w, 400, "审批记录中的桌面操作参数无效")
				return
			}
		}
	}

	auth := captureAIAuthSnapshot(r)
	run, err := web.runManager().startRun(session, userID, "approval", "", "", nil, messageID, aiApprovalRunTimeout)
	if err != nil {
		machineFailure(w, err)
		return
	}

	go web.executeAIApprovalRun(run, session, userID, messageID, ap, systemArgs, auth)

	if r.URL.Query().Get("async") == "1" {
		jsonResponse(w, 200, map[string]any{
			"status": aiRunStatusRunning,
			"run":    run.snapshot(),
		})
		return
	}

	select {
	case <-r.Context().Done():
		return
	case <-run.doneCh:
	}

	snap := run.snapshot()
	if snap.Status == aiRunStatusError {
		if rerr := run.resultError(); rerr != nil {
			machineFailure(w, rerr)
		} else {
			machineFailure(w, fail(500, snap.Error))
		}
		return
	}
	jsonResponse(w, 200, map[string]any{"approval": snap.Approval, "followup": snap.AssistantMsg})
}

func (web *Web) executeAIApprovalRun(
	run *aiActiveRun,
	session AISession,
	userID string,
	messageID string,
	ap AIApproval,
	systemArgs map[string]any,
	auth aiAuthSnapshot,
) {
	detachedReq := auth.request(run.ctx, false)
	now := time.Now().UTC().Format(time.RFC3339)
	targetID := session.TargetID

	failApproval := func(err error) {
		session.RunStatus = aiRunStatusError
		session.ActiveRunID = ""
		session.LastError = err.Error()
		run.finishError(session, err)
		web.runManager().completeRun(run, aiRunStatusError, err.Error())
	}

	if session.Scope == "system" || session.Scope == "apikey" {
		start := time.Now()
		var (
			out     string
			execErr error
		)
		if session.Scope == "apikey" {
			keyExec := &gatewayAPIKeyExecutor{web: web, req: detachedReq, sessionID: session.ID, keyID: session.TargetID, mode: "full"}
			out, execErr = keyExec.runAPIKeyTool(run.ctx, ap.ToolName, systemArgs)
		} else {
			cfg, _ := web.store.loadStoredAISettings(run.ctx)
			sysExec := &gatewaySystemExecutor{web: web, req: detachedReq, sessionID: session.ID, mode: "full", denyList: cfg.DenyList}
			out, execErr = sysExec.runSystemTool(run.ctx, ap.ToolName, systemArgs)
		}
		if execErr != nil {
			failApproval(execErr)
			return
		}
		ap.State = "approved"
		ap.DecidedAt = now
		ap.Output = out
		ap.PayloadEnc = ""
		updatedJSON, _ := json.Marshal(ap)
		dbCtx, dbCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer dbCancel()
		_, _ = web.store.db.ExecContext(dbCtx, `UPDATE ai_messages SET approval_json=? WHERE id=? AND session_id=?`, string(updatedJSON), messageID, session.ID)
		trace := AIToolTrace{
			Name:    ap.ToolName,
			Command: ap.Command,
			Status:  fmt.Sprintf("approved · %dms", time.Since(start).Milliseconds()),
			Output:  out,
			Write:   true,
		}
		run.appendTool(trace)
		doneText := "已按你的批准完成系统配置操作，结果见上方工具详情。"
		if session.Scope == "apikey" {
			doneText = "已按你的批准完成 API Key 操作，结果见上方工具详情。"
		}
		followMsg, err := web.store.insertAIMessage(dbCtx, AIMessage{
			SessionID: session.ID,
			Role:      "assistant",
			Content:   doneText,
			Tools:     []AIToolTrace{trace},
		})
		if err != nil {
			failApproval(err)
			return
		}
		nextStatus := aiRunStatusIdle
		if web.store.sessionHasPendingApproval(dbCtx, session.ID) {
			nextStatus = aiRunStatusWaitingApproval
		}
		session.RunStatus = nextStatus
		session.ActiveRunID = ""
		session.LastError = ""
		session.UpdatedAt = followMsg.CreatedAt
		run.finishDone(session, &followMsg, &ap, "")
		web.runManager().completeRun(run, nextStatus, "")
		return
	}

	// Machine scope approval: execute via controlled SSH/VNC client with live permission checks.
	cfg, err := web.store.loadStoredAISettings(run.ctx)
	if err != nil {
		failApproval(err)
		return
	}
	authCopy := auth
	executor := &gatewayRemoteExecutor{
		web:      web,
		req:      detachedReq,
		auth:     &authCopy,
		targetID: targetID,
		mode:     "full",
		denyList: cfg.DenyList,
	}

	execTargetID := targetID
	isRemoteApproval := false
	if apTarget := strings.TrimSpace(ap.TargetID); apTarget != "" && apTarget != targetID {
		if !identifier.MatchString(apTarget) || !web.canAccess(detachedReq, apTarget) {
			failApproval(fail(403, "当前账号无权访问该目标服务器或授权已撤销"))
			return
		}
		execTargetID = apTarget
		isRemoteApproval = true
	}

	start := time.Now()
	var out string
	var redacted bool
	var traceImage *AIImage
	var execErr error
	srcIP := auth.sourceIP()
	switch ap.ToolName {
	case "remote_read_file":
		out, redacted, execErr = executor.readRemoteFile(run.ctx, execTargetID, ap.Command)
		web.store.logEvent(execTargetID, srcIP, "批准 AI 读取文件："+truncateAudit(ap.Command))
	case "remote_screenshot":
		out, traceImage, execErr = executor.captureDesktopScreenshot(run.ctx, execTargetID)
		web.store.logEvent(execTargetID, srcIP, "批准 AI 抓取远程桌面截图")
	case "remote_record_gif":
		var params struct {
			DurationSec int `json:"duration_sec"`
			FPS         int `json:"fps"`
		}
		_ = json.Unmarshal([]byte(ap.Command), &params)
		out, traceImage, execErr = executor.recordDesktopGIF(run.ctx, execTargetID, params.DurationSec, params.FPS)
		web.store.logEvent(execTargetID, srcIP, "批准 AI 录制远程桌面 GIF")
	case "remote_desktop_action":
		var act VNCAction
		if err := json.Unmarshal([]byte(ap.Command), &act); err != nil {
			failApproval(fail(400, "审批记录中的桌面操作参数无效"))
			return
		}
		out, execErr = executor.performDesktopAction(run.ctx, execTargetID, act)
		web.store.logEvent(execTargetID, srcIP, "批准 AI 操作远程桌面："+truncateAudit(summarizeVNCAction(act)))
	default:
		out, redacted, execErr = executor.runCommand(run.ctx, execTargetID, ap.Command)
		web.store.logEvent(execTargetID, srcIP, "批准 AI 执行命令："+truncateAudit(ap.Command))
	}
	if execErr != nil {
		failApproval(execErr)
		return
	}

	ap.State = "approved"
	ap.DecidedAt = now
	ap.Output = out
	updatedJSON, _ := json.Marshal(ap)
	dbCtx, dbCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer dbCancel()
	_, _ = web.store.db.ExecContext(dbCtx, `UPDATE ai_messages SET approval_json=? WHERE id=? AND session_id=?`, string(updatedJSON), messageID, session.ID)

	status := fmt.Sprintf("approved · %dms", time.Since(start).Milliseconds())
	if redacted {
		status += " · redacted"
	}
	trace := AIToolTrace{
		Name:     ap.ToolName,
		Command:  formatToolTargetCommand(ap.TargetName, isRemoteApproval, ap.Command),
		Status:   status,
		Output:   out,
		Write:    ap.Kind == "write",
		Redacted: redacted,
		Image:    traceImage,
	}
	run.appendTool(trace)

	followText := "已按你的批准在目标机执行完成，执行输出见上方折叠详情。"
	modelLabel := ""
	thinking := ""
	if !run.isStopRequested() {
		if resolvedModel, _, merr := web.store.resolveAIModel(run.ctx, session.ModelID); merr == nil {
			modelLabel = resolvedModel.Name
			thinking = session.Thinking
			if !resolvedModel.SupportsThinking {
				thinking = "off"
			}
			if targetRec, terr := web.store.Get(run.ctx, targetID); terr == nil {
				followExecutor := &gatewayRemoteExecutor{
					web:      web,
					req:      detachedReq,
					auth:     &authCopy,
					targetID: targetID,
					mode:     "readonly",
					denyList: cfg.DenyList,
				}
				fCtx, cancel := context.WithTimeout(run.ctx, 30*time.Second)
				summaryPrompt := fmt.Sprintf("The user approved and executed `%s`. Output:\n```\n%s\n```\nBriefly summarize the execution result and whether any follow-up verification is needed.", ap.Command, out)
				if res, rerr := runAIRuntime(fCtx, aiRunRequest{
					EngineMode:   cfg.EngineMode,
					PiPath:       cfg.PiPath,
					Model:        resolvedModel,
					Thinking:     thinking,
					SystemPrompt: buildMachineSystemPrompt(targetRec, "readonly", false),
					UserPrompt:   summaryPrompt,
					Executor:     followExecutor,
				}); rerr == nil && strings.TrimSpace(res.Text) != "" {
					followText = strings.TrimSpace(res.Text)
				}
				cancel()
			}
		}
	}

	followMsg, err := web.store.insertAIMessage(dbCtx, AIMessage{
		SessionID:  session.ID,
		Role:       "assistant",
		Content:    followText,
		ModelLabel: modelLabel,
		Thinking:   thinking,
		Tools:      []AIToolTrace{trace},
	})
	if err != nil {
		failApproval(err)
		return
	}
	nextStatus := aiRunStatusIdle
	if web.store.sessionHasPendingApproval(dbCtx, session.ID) {
		nextStatus = aiRunStatusWaitingApproval
	}
	session.RunStatus = nextStatus
	session.ActiveRunID = ""
	session.LastError = ""
	session.UpdatedAt = followMsg.CreatedAt
	run.finishDone(session, &followMsg, &ap, "")
	web.runManager().completeRun(run, nextStatus, "")
}

func parseAfterSeq(r *http.Request) int64 {
	raw := strings.TrimSpace(r.URL.Query().Get("after_seq"))
	if raw == "" {
		raw = strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	}
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func (web *Web) serveAIRunSSE(w http.ResponseWriter, r *http.Request, run *aiActiveRun, afterSeq int64) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	ctrl := http.NewResponseController(w)

	writeEvent := func(seq int64, event string, payload any) bool {
		raw, err := json.Marshal(payload)
		if err != nil {
			return true
		}
		var errW error
		if seq > 0 {
			_, errW = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", seq, event, raw)
		} else {
			_, errW = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw)
		}
		if errW != nil {
			return false
		}
		_ = ctrl.Flush()
		return true
	}

	snap, replay, needSnapshot, sub, unsub := run.subscribe(afterSeq)
	defer unsub()

	if needSnapshot {
		if !writeEvent(snap.Seq, "snapshot", snap) {
			return
		}
		if snap.Status != aiRunStatusRunning {
			// Also emit terminal event for unified client handling.
			switch snap.Status {
			case aiRunStatusDone:
				writeEvent(snap.Seq, "done", map[string]any{
					"run_id":        snap.RunID,
					"session":       snap.Session,
					"user_message":  snap.UserMessage,
					"assistant_msg": snap.AssistantMsg,
					"approval":      snap.Approval,
					"approval_id":   snap.ApprovalMsgID,
					"engine":        snap.Engine,
				})
			case aiRunStatusStopped:
				writeEvent(snap.Seq, "stopped", map[string]any{
					"run_id":        snap.RunID,
					"session":       snap.Session,
					"user_message":  snap.UserMessage,
					"assistant_msg": snap.AssistantMsg,
				})
			case aiRunStatusError:
				writeEvent(snap.Seq, "error", map[string]any{
					"run_id":  snap.RunID,
					"session": snap.Session,
					"error":   snap.Error,
				})
			}
			return
		}
	} else {
		for _, ev := range replay {
			if !writeEvent(ev.Seq, ev.Type, ev.Data) {
				return
			}
			if ev.Type == "done" || ev.Type == "stopped" || ev.Type == "error" {
				return
			}
		}
	}
	if sub == nil {
		return
	}

	lastSent := snap.Seq
	if !needSnapshot && len(replay) > 0 {
		lastSent = replay[len(replay)-1].Seq
	} else if !needSnapshot {
		lastSent = afterSeq
	}

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()

	for {
		select {
		case <-r.Context().Done():
			// Client disconnected: NEVER cancel the server-side run.
			return
		case <-web.ctx.Done():
			return
		case ev := <-sub.ch:
			if ev.Seq <= lastSent {
				continue
			}
			lastSent = ev.Seq
			if !writeEvent(ev.Seq, ev.Type, ev.Data) {
				return
			}
			if ev.Type == "done" || ev.Type == "stopped" || ev.Type == "error" {
				return
			}
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			_ = ctrl.Flush()
		}
	}
}

func (web *Web) streamAIRunEventsCore(w http.ResponseWriter, r *http.Request, session AISession, userID string) {
	run := web.runManager().getRun(session.ID, userID)
	if run == nil {
		web.hydrateAISession(r.Context(), &session, userID)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		raw, _ := json.Marshal(map[string]any{
			"session_id": session.ID,
			"run_status": session.RunStatus,
			"last_error": session.LastError,
		})
		_, _ = fmt.Fprintf(w, "event: idle\ndata: %s\n\n", raw)
		_ = http.NewResponseController(w).Flush()
		return
	}
	web.serveAIRunSSE(w, r, run, parseAfterSeq(r))
}

func (web *Web) streamUnifiedAIRunEvents(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	session, err := web.store.getAISessionByID(r.Context(), sessionID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if err := web.authorizeAISession(r, session); err != nil {
		machineFailure(w, err)
		return
	}
	web.streamAIRunEventsCore(w, r, session, userID)
}

func (web *Web) streamAIRunEvents(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	session, err := web.store.getAISession(r.Context(), sessionID, targetID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.streamAIRunEventsCore(w, r, session, userID)
}

func (web *Web) getAIRunCore(w http.ResponseWriter, r *http.Request, session AISession, userID string) {
	web.hydrateAISession(r.Context(), &session, userID)
	resp := map[string]any{"session": session}
	if run := web.runManager().getRun(session.ID, userID); run != nil {
		resp["run"] = run.snapshot()
	}
	jsonResponse(w, 200, resp)
}

func (web *Web) getUnifiedAIRun(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	session, err := web.store.getAISessionByID(r.Context(), sessionID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if err := web.authorizeAISession(r, session); err != nil {
		machineFailure(w, err)
		return
	}
	web.getAIRunCore(w, r, session, userID)
}

func (web *Web) getAIRun(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	session, err := web.store.getAISession(r.Context(), sessionID, targetID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.getAIRunCore(w, r, session, userID)
}

func (web *Web) stopAIRunCore(w http.ResponseWriter, r *http.Request, session AISession, userID string) {
	run, ok := web.runManager().stopSession(session.ID, userID)
	if !ok {
		web.hydrateAISession(r.Context(), &session, userID)
		jsonResponse(w, 200, map[string]any{"ok": true, "stopped": false, "session": session})
		return
	}
	select {
	case <-run.doneCh:
	case <-time.After(3 * time.Second):
	case <-r.Context().Done():
	}
	snap := run.snapshot()
	jsonResponse(w, 200, map[string]any{
		"ok":            true,
		"stopped":       true,
		"run":           snap,
		"session":       snap.Session,
		"assistant_msg": snap.AssistantMsg,
	})
}

func (web *Web) stopUnifiedAIRun(w http.ResponseWriter, r *http.Request) {
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	session, err := web.store.getAISessionByID(r.Context(), sessionID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	if err := web.authorizeAISession(r, session); err != nil {
		machineFailure(w, err)
		return
	}
	web.stopAIRunCore(w, r, session, userID)
}

func (web *Web) stopAIRun(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	sessionID := r.PathValue("sessionId")
	userID := web.sessionID(r)
	session, err := web.store.getAISession(r.Context(), sessionID, targetID, userID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.stopAIRunCore(w, r, session, userID)
}

func (web *Web) streamAISessionStatuses(w http.ResponseWriter, r *http.Request) {
	userID := web.sessionID(r)
	sub, unsub := web.runManager().subscribeStatus(userID)
	defer unsub()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	ctrl := http.NewResponseController(w)
	_, _ = fmt.Fprint(w, ": connected\n\n")
	_ = ctrl.Flush()

	keepalive := time.NewTicker(25 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-web.ctx.Done():
			return
		case ev := <-sub.ch:
			raw, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: status\ndata: %s\n\n", raw); err != nil {
				return
			}
			_ = ctrl.Flush()
		case <-keepalive.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			_ = ctrl.Flush()
		}
	}
}
