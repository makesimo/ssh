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
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/pkg/sftp"
)

type AISession struct {
	ID        string `json:"id"`
	TargetID  string `json:"target_id"`
	Title     string `json:"title"`
	ModelID   string `json:"model_id"`
	Thinking  string `json:"thinking"`
	Mode      string `json:"mode"`
	GenUI     bool   `json:"genui"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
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
	mux.HandleFunc("GET /api/targets/{id}/ai/sessions", web.machineProtected(web.listAISessions))
	mux.HandleFunc("POST /api/targets/{id}/ai/sessions", web.machineProtected(web.createAISession))
	mux.HandleFunc("PATCH /api/targets/{id}/ai/sessions/{sessionId}", web.machineProtected(web.updateAISession))
	mux.HandleFunc("DELETE /api/targets/{id}/ai/sessions/{sessionId}", web.machineProtected(web.deleteAISession))
	mux.HandleFunc("GET /api/targets/{id}/ai/sessions/{sessionId}/messages", web.machineProtected(web.listAIMessages))
	mux.HandleFunc("POST /api/targets/{id}/ai/sessions/{sessionId}/messages", web.machineProtected(web.sendAIMessage))
	mux.HandleFunc("POST /api/targets/{id}/ai/sessions/{sessionId}/approvals/{messageId}", web.machineProtected(web.decideAIApproval))
}

func (s *Store) getAISession(ctx context.Context, sessionID, targetID, userID string) (AISession, error) {
	var item AISession
	var genuiInt int
	err := s.db.QueryRowContext(ctx,
		`SELECT id, target_id, title, model_id, thinking, mode, genui_enabled, created_at, updated_at
		 FROM ai_sessions WHERE id=? AND target_id=? AND user_id=?`,
		sessionID, targetID, userID,
	).Scan(&item.ID, &item.TargetID, &item.Title, &item.ModelID, &item.Thinking, &item.Mode, &genuiInt, &item.CreatedAt, &item.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return item, fail(404, "AI 会话不存在")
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

func (web *Web) listAISessions(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	userID := web.sessionID(r)
	rows, err := web.store.db.QueryContext(r.Context(),
		`SELECT id, target_id, title, model_id, thinking, mode, genui_enabled, created_at, updated_at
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
		if err := rows.Scan(&item.ID, &item.TargetID, &item.Title, &item.ModelID, &item.Thinking, &item.Mode, &genuiInt, &item.CreatedAt, &item.UpdatedAt); err != nil {
			machineFailure(w, err)
			return
		}
		item.GenUI = genuiInt != 0
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": items})
}

type aiSessionInput struct {
	Title    string `json:"title"`
	ModelID  string `json:"model_id"`
	Thinking string `json:"thinking"`
	Mode     string `json:"mode"`
	GenUI    *bool  `json:"genui,omitempty"`
}

func (web *Web) createAISession(w http.ResponseWriter, r *http.Request) {
	targetID := r.PathValue("id")
	userID := web.sessionID(r)
	var in aiSessionInput
	if r.Body != nil {
		if err := decodeJSON(w, r, &in); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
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
		title = "新会话"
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
		ID:        uuid.NewString(),
		TargetID:  targetID,
		Title:     title,
		ModelID:   modelID,
		Thinking:  thinking,
		Mode:      mode,
		GenUI:     genui,
		CreatedAt: now,
		UpdatedAt: now,
	}
	_, err := web.store.db.ExecContext(r.Context(),
		`INSERT INTO ai_sessions(id, target_id, user_id, title, model_id, thinking, mode, genui_enabled, created_at, updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?)`,
		item.ID, item.TargetID, userID, item.Title, item.ModelID, item.Thinking, item.Mode, aiBoolInt(item.GenUI), item.CreatedAt, item.UpdatedAt,
	)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, item)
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
	_, err = web.store.db.ExecContext(r.Context(),
		`UPDATE ai_sessions SET title=?, model_id=?, thinking=?, mode=?, genui_enabled=?, updated_at=? WHERE id=? AND target_id=? AND user_id=?`,
		current.Title, current.ModelID, current.Thinking, current.Mode, aiBoolInt(current.GenUI), current.UpdatedAt, current.ID, targetID, userID,
	)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, current)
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
	jsonResponse(w, 200, map[string]bool{"ok": true})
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
	messages, err := web.store.listAIMessagesForSession(r.Context(), session.ID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"session": session, "items": messages})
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
	targetID string
	mode     string
	denyList []string
}

func (e *gatewayRemoteExecutor) runCommand(ctx context.Context, cmd string) (string, bool, error) {
	client, opCtx, done, err := e.web.machineClient(e.req.WithContext(ctx), 25*time.Second)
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

func (e *gatewayRemoteExecutor) readRemoteFile(ctx context.Context, rawPath string) (string, bool, error) {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return "", false, fail(400, "文件路径不能为空")
	}
	if isDeniedRemotePath(p, e.denyList) {
		return "", false, fail(403, "该路径命中高敏拦截策略，禁止读取："+p)
	}
	client, opCtx, done, err := e.web.machineClient(e.req.WithContext(ctx), 20*time.Second)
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
	case "remote_inspect":
		cmd := strArg("command")
		if cmd == "" {
			return "", AIToolTrace{}, nil, fmt.Errorf("command is required")
		}
		if e.mode == "ask" {
			ap := &AIApproval{
				Kind:     "readonly",
				State:    "pending",
				Title:    "申请执行只读检查命令",
				Impact:   "当前为每步确认模式，批准后在目标机执行该只读检查。",
				ToolName: "remote_inspect",
				Command:  cmd,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		if e.mode == "readonly" && isLikelyWriteCommand(cmd) {
			ap := &AIApproval{
				Kind:     "write",
				State:    "pending",
				Title:    "检测到潜在修改操作，需管理员确认",
				Impact:   "当前为只读模式，已拦截可能的写入/重启命令；批准后执行，或可填入终端手动操作。",
				ToolName: "remote_exec",
				Command:  cmd,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		start := time.Now()
		out, redacted, err := e.runCommand(ctx, cmd)
		e.web.store.logEvent(e.targetID, sourceIP(e.req), "AI 只读检查："+truncateAudit(cmd))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: cmd, Status: "error", Output: err.Error()}, nil, err
		}
		status := fmt.Sprintf("readonly · %dms", time.Since(start).Milliseconds())
		if redacted {
			status += " · redacted"
		}
		return out, AIToolTrace{Name: toolName, Command: cmd, Status: status, Output: out, Redacted: redacted}, nil, nil

	case "remote_read_file":
		p := strArg("path")
		if p == "" {
			return "", AIToolTrace{}, nil, fmt.Errorf("path is required")
		}
		if isDeniedRemotePath(p, e.denyList) {
			msg := "该路径命中高敏拦截策略，已禁止读取：" + p
			e.web.store.logEvent(e.targetID, sourceIP(e.req), "AI 读取高敏文件已拦截："+truncateAudit(p))
			return msg, AIToolTrace{Name: toolName, Command: p, Status: "blocked", Output: msg, Redacted: true}, nil, nil
		}
		if e.mode == "ask" {
			ap := &AIApproval{
				Kind:     "readonly",
				State:    "pending",
				Title:    "申请读取目标机文件",
				Impact:   "当前为每步确认模式，批准后只读获取该文件内容（自动脱敏）。",
				ToolName: "remote_read_file",
				Command:  p,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		out, redacted, err := e.readRemoteFile(ctx, p)
		e.web.store.logEvent(e.targetID, sourceIP(e.req), "AI 读取文件："+truncateAudit(p))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: p, Status: "error", Output: err.Error()}, nil, err
		}
		status := "readonly"
		if redacted {
			status = "readonly · redacted"
		}
		return out, AIToolTrace{Name: toolName, Command: p, Status: status, Output: out, Redacted: redacted}, nil, nil

	case "remote_exec":
		cmd := strArg("command")
		if cmd == "" {
			return "", AIToolTrace{}, nil, fmt.Errorf("command is required")
		}
		title := strArg("title")
		if title == "" {
			title = "申请在目标机执行变更命令"
		}
		impact := strArg("impact")
		if impact == "" {
			impact = "将直接修改目标机状态，请确认命令内容与影响范围。"
		}
		if e.mode != "full" {
			ap := &AIApproval{
				Kind:     "write",
				State:    "pending",
				Title:    title,
				Impact:   impact,
				ToolName: "remote_exec",
				Command:  cmd,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		start := time.Now()
		out, redacted, err := e.runCommand(ctx, cmd)
		e.web.store.logEvent(e.targetID, sourceIP(e.req), "AI 全放开模式执行命令："+truncateAudit(cmd))
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: cmd, Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		status := fmt.Sprintf("full · %dms", time.Since(start).Milliseconds())
		if redacted {
			status += " · redacted"
		}
		return out, AIToolTrace{Name: toolName, Command: cmd, Status: status, Output: out, Write: true, Redacted: redacted}, nil, nil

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

DSL syntax: one statement per line. ` + "`$x = 10`" + ` declares reactive local state; ` + "`name = expr`" + ` binds a value; ` + "`f = (a, b) => expr`" + ` defines a helper; bare expressions render. JS expressions (` + "`?: ?? ?. ...spread`" + `, array/string methods, ` + "`Math.*`" + `, ` + "`round(x, d)`" + `, ` + "`fmt(x, d)`" + `, ` + "`sum(list)`" + `) are supported; no ` + "`if`" + `, ` + "`for`" + `, or reassignment. Named arguments go last, e.g. ` + "`Slider($n, 1, 100, label: \"Workers\")`" + `.
Components (tone: neutral|good|warn|bad|info):
- Layout: Card(title, children) · Row(children) · Stack(children) · Grid(children, columns?) · Tabs(labels, children) · Details(title, children, open?) · Divider()
- Content: Text(text, tone?) · Callout(text, tone?, title?) · Metric(label, value, note?, tone?) · Badge(text, tone?) · KeyValue(pairs) · List(items)
- Data: Table(columns, rows) · Chart(type: "bar"|"line"|"area"|"pie", labels, series, unit?, stacked?) · Sparkline(values, tone?) · Progress(value, max?, label?, tone?) · Gauge(value, min?, max?, label?, tone?) · SegmentedBar(parts, unit?) · Steps(items) · Timeline(items) · Code(code, language?) · Logs(output, command?, exit?) · Findings(items, title?) · Status(items) · Plan(steps, submit?)
- Inputs: Slider($v, min, max, step?, label?) · Toggle($v, label) · Choice($v, options, label?) · Select($v, options, label?) · Checklist($v, options, label?) · Input($v, label?, placeholder?) · TextArea($v, label?, placeholder?) · Button(label, action?, variant: "primary"|"secondary"|"destructive"?) · Form(children, submit?) · FollowUps(prompts)
Actions: Send(text) · FillTerminal(command) · Set($state, value) · Copy(text) — an array runs in order. FillTerminal(command) fills the WebSSH terminal input for user review without auto-executing.`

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
	if genui {
		b.WriteString("\n")
		b.WriteString(aiGenUISystemPrompt)
	}
	return b.String()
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
	if session.Title == "新会话" || session.Title == "New chat" {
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
		`UPDATE ai_sessions SET title=?, model_id=?, thinking=?, mode=?, genui_enabled=?, updated_at=? WHERE id=? AND target_id=? AND user_id=?`,
		session.Title, session.ModelID, session.Thinking, session.Mode, aiBoolInt(session.GenUI), session.UpdatedAt, session.ID, targetID, userID,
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
	history := make([]aiTurnMessage, 0, len(prevMessages))
	startIdx := 0
	if len(prevMessages) > 16 {
		startIdx = len(prevMessages) - 16
	}
	for _, m := range prevMessages[startIdx:] {
		if m.Role == "user" || m.Role == "assistant" {
			history = append(history, aiTurnMessage{Role: m.Role, Content: m.Content})
		}
	}

	userMsg, err := web.store.insertAIMessage(r.Context(), AIMessage{
		SessionID: session.ID,
		Role:      "user",
		Content:   displayUserContent,
		Images:    images,
	})
	if err != nil {
		machineFailure(w, err)
		return
	}

	targetRecord, err := web.store.Get(r.Context(), targetID)
	if err != nil {
		machineFailure(w, err)
		return
	}

	var executor aiToolExecutor
	if session.Mode != "chat" {
		executor = &gatewayRemoteExecutor{
			web:      web,
			req:      r,
			targetID: targetID,
			mode:     session.Mode,
			denyList: cfg.DenyList,
		}
	}

	wantsStream := strings.Contains(r.Header.Get("Accept"), "text/event-stream") || r.URL.Query().Get("stream") == "1"
	var (
		sseMu   sync.Mutex
		sseCtrl *http.ResponseController
	)
	writeSSE := func(event string, payload any) {
		if !wantsStream {
			return
		}
		raw, err := json.Marshal(payload)
		if err != nil {
			return
		}
		sseMu.Lock()
		defer sseMu.Unlock()
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw)
		if sseCtrl != nil {
			_ = sseCtrl.Flush()
		}
	}
	if wantsStream {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		sseCtrl = http.NewResponseController(w)
		writeSSE("user", map[string]any{
			"session":      session,
			"user_message": userMsg,
		})
	}

	runCtx, cancel := context.WithTimeout(r.Context(), 180*time.Second)
	defer cancel()
	runReq := aiRunRequest{
		PiPath:       cfg.PiPath,
		Model:        resolvedModel,
		Thinking:     effectiveThinking,
		SystemPrompt: buildMachineSystemPrompt(targetRecord, session.Mode, session.GenUI),
		History:      history,
		UserPrompt:   promptForModel,
		Images:       images,
		Executor:     executor,
	}
	if wantsStream {
		runReq.OnDelta = func(delta string) {
			writeSSE("delta", map[string]string{"delta": delta})
		}
		runReq.OnTool = func(trace AIToolTrace) {
			writeSSE("tool", trace)
		}
	}
	result, runErr := runAIRuntime(runCtx, runReq)
	if runErr != nil {
		if r.Context().Err() != nil {
			return
		}
		if wantsStream {
			writeSSE("error", map[string]string{"error": runErr.Error()})
			return
		}
		machineFailure(w, fail(502, runErr.Error()))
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
			if wantsStream {
				writeSSE("error", map[string]string{"error": errMsg})
				return
			}
			machineFailure(w, fail(502, errMsg))
			return
		}
	}

	assistantMsg, err := web.store.insertAIMessage(r.Context(), AIMessage{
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
		if wantsStream {
			writeSSE("error", map[string]string{"error": err.Error()})
			return
		}
		machineFailure(w, err)
		return
	}

	donePayload := map[string]any{
		"session":       session,
		"user_message":  userMsg,
		"assistant_msg": assistantMsg,
		"engine":        result.Engine,
	}
	if wantsStream {
		writeSSE("done", donePayload)
		return
	}
	jsonResponse(w, 200, donePayload)
}

type aiApprovalDecisionInput struct {
	Decision string `json:"decision"` // "approve" | "reject"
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
	err = web.store.db.QueryRowContext(r.Context(),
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

	now := time.Now().UTC().Format(time.RFC3339)
	if in.Decision == "reject" {
		ap.State = "rejected"
		ap.DecidedAt = now
		updatedJSON, _ := json.Marshal(ap)
		_, _ = web.store.db.ExecContext(r.Context(), `UPDATE ai_messages SET approval_json=? WHERE id=? AND session_id=?`, string(updatedJSON), messageID, session.ID)
		web.store.logEvent(targetID, sourceIP(r), "拒绝 AI 建议操作："+truncateAudit(ap.Command))
		followMsg, err := web.store.insertAIMessage(r.Context(), AIMessage{
			SessionID: session.ID,
			Role:      "assistant",
			Content:   "已取消该操作，不会对目标机器进行任何修改。",
		})
		if err != nil {
			machineFailure(w, err)
			return
		}
		jsonResponse(w, 200, map[string]any{"approval": ap, "followup": followMsg})
		return
	}

	// approve: execute via controlled SSH client with live permission & host-key verification
	cfg, err := web.store.loadStoredAISettings(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	executor := &gatewayRemoteExecutor{
		web:      web,
		req:      r,
		targetID: targetID,
		mode:     "full",
		denyList: cfg.DenyList,
	}

	start := time.Now()
	var out string
	var redacted bool
	var execErr error
	if ap.ToolName == "remote_read_file" {
		out, redacted, execErr = executor.readRemoteFile(r.Context(), ap.Command)
		web.store.logEvent(targetID, sourceIP(r), "批准 AI 读取文件："+truncateAudit(ap.Command))
	} else {
		out, redacted, execErr = executor.runCommand(r.Context(), ap.Command)
		web.store.logEvent(targetID, sourceIP(r), "批准 AI 执行命令："+truncateAudit(ap.Command))
	}
	if execErr != nil {
		machineFailure(w, execErr)
		return
	}

	ap.State = "approved"
	ap.DecidedAt = now
	ap.Output = out
	updatedJSON, _ := json.Marshal(ap)
	_, _ = web.store.db.ExecContext(r.Context(), `UPDATE ai_messages SET approval_json=? WHERE id=? AND session_id=?`, string(updatedJSON), messageID, session.ID)

	status := fmt.Sprintf("approved · %dms", time.Since(start).Milliseconds())
	if redacted {
		status += " · redacted"
	}
	trace := AIToolTrace{
		Name:     ap.ToolName,
		Command:  ap.Command,
		Status:   status,
		Output:   out,
		Write:    ap.Kind == "write",
		Redacted: redacted,
	}

	followText := "已按你的批准在目标机执行完成，执行输出见上方折叠详情。"
	modelLabel := ""
	thinking := ""
	if resolvedModel, _, merr := web.store.resolveAIModel(r.Context(), session.ModelID); merr == nil {
		modelLabel = resolvedModel.Name
		thinking = session.Thinking
		if !resolvedModel.SupportsThinking {
			thinking = "off"
		}
		if targetRec, terr := web.store.Get(r.Context(), targetID); terr == nil {
			followExecutor := &gatewayRemoteExecutor{
				web:      web,
				req:      r,
				targetID: targetID,
				mode:     "readonly",
				denyList: cfg.DenyList,
			}
			fCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			defer cancel()
			summaryPrompt := fmt.Sprintf("The user approved and executed `%s`. Output:\n```\n%s\n```\nBriefly summarize the execution result and whether any follow-up verification is needed.", ap.Command, out)
			if res, rerr := runAIRuntime(fCtx, aiRunRequest{
				PiPath:       cfg.PiPath,
				Model:        resolvedModel,
				Thinking:     thinking,
				SystemPrompt: buildMachineSystemPrompt(targetRec, "readonly", false),
				UserPrompt:   summaryPrompt,
				Executor:     followExecutor,
			}); rerr == nil && strings.TrimSpace(res.Text) != "" {
				followText = strings.TrimSpace(res.Text)
			}
		}
	}

	followMsg, err := web.store.insertAIMessage(r.Context(), AIMessage{
		SessionID:  session.ID,
		Role:       "assistant",
		Content:    followText,
		ModelLabel: modelLabel,
		Thinking:   thinking,
		Tools:      []AIToolTrace{trace},
	})
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"approval": ap, "followup": followMsg})
}
