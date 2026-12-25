package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	aiRunStatusIdle            = "idle"
	aiRunStatusRunning         = "running"
	aiRunStatusWaitingApproval = "waiting_approval"
	aiRunStatusError           = "error"
	aiRunStatusDone            = "done"
	aiRunStatusStopped         = "stopped"

	aiMaxConcurrentRunsPerUser = 5
	aiMaxConcurrentRunsGlobal  = 32
	aiMaxRunBufferedEvents     = 4096
	aiFinishedRunRetention     = 2 * time.Minute
	aiRunTimeout               = 180 * time.Second
	aiApprovalRunTimeout       = 120 * time.Second
)

// aiAuthSnapshot captures the minimal immutable credentials & source metadata
// from the initiating HTTP request so background AI runs can execute after the
// client disconnects while STILL performing live session, authorization, and
// source-IP revocation checks on every tool call.
type aiAuthSnapshot struct {
	Method     string
	RawURL     string
	PathID     string
	RemoteAddr string
	CookieVal  string
}

func captureAIAuthSnapshot(r *http.Request) aiAuthSnapshot {
	var cookieVal string
	if c, err := r.Cookie(cookieName); err == nil {
		cookieVal = c.Value
	}
	rawURL := "/"
	if r.URL != nil {
		if uri := r.URL.RequestURI(); uri != "" {
			rawURL = uri
		}
	}
	return aiAuthSnapshot{
		Method:     r.Method,
		RawURL:     rawURL,
		PathID:     r.PathValue("id"),
		RemoteAddr: r.RemoteAddr,
		CookieVal:  cookieVal,
	}
}

func (a aiAuthSnapshot) request(ctx context.Context, stripShared bool) *http.Request {
	method := a.Method
	if method == "" {
		method = http.MethodPost
	}
	rawURL := a.RawURL
	if rawURL == "" {
		rawURL = "/"
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, nil)
	if err != nil {
		req, _ = http.NewRequestWithContext(ctx, method, "/", nil)
	}
	if stripShared && req.URL != nil {
		q := req.URL.Query()
		if q.Has("shared") {
			q.Del("shared")
			req.URL.RawQuery = q.Encode()
		}
	}
	req.RemoteAddr = a.RemoteAddr
	if a.PathID != "" {
		req.SetPathValue("id", a.PathID)
	}
	if a.CookieVal != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: a.CookieVal})
	}
	return req
}

func (a aiAuthSnapshot) sourceIP() string {
	return sourceIP(a.request(context.Background(), false))
}

type AIRunSnapshot struct {
	RunID         string        `json:"run_id"`
	SessionID     string        `json:"session_id"`
	Kind          string        `json:"kind"`   // "message" | "approval"
	Status        string        `json:"status"` // "running" | "done" | "stopped" | "error"
	Seq           int64         `json:"seq"`
	ModelLabel    string        `json:"model_label,omitempty"`
	Thinking      string        `json:"thinking,omitempty"`
	Content       string        `json:"content,omitempty"`
	Tools         []AIToolTrace `json:"tools,omitempty"`
	Blocks        []AIBlock     `json:"blocks,omitempty"`
	UserMessage   *AIMessage    `json:"user_message,omitempty"`
	AssistantMsg  *AIMessage    `json:"assistant_msg,omitempty"`
	Approval      *AIApproval   `json:"approval,omitempty"`
	ApprovalMsgID string        `json:"approval_message_id,omitempty"`
	Session       *AISession    `json:"session,omitempty"`
	Engine        string        `json:"engine,omitempty"`
	Error         string        `json:"error,omitempty"`
	StartedAt     string        `json:"started_at"`
	UpdatedAt     string        `json:"updated_at"`
	FinishedAt    string        `json:"finished_at,omitempty"`
}

type aiRunEvent struct {
	Seq  int64  `json:"seq"`
	Type string `json:"type"` // "snapshot" | "user" | "tool" | "thinking" | "delta" | "done" | "stopped" | "error"
	Data any    `json:"data"`
}

type aiSessionStatusEvent struct {
	SessionID   string `json:"session_id"`
	Scope       string `json:"scope"`
	TargetID    string `json:"target_id,omitempty"`
	RunStatus   string `json:"run_status"`
	ActiveRunID string `json:"active_run_id,omitempty"`
	LastError   string `json:"last_error,omitempty"`
	UpdatedAt   string `json:"updated_at"`
}

type aiRunSubscriber struct {
	ch chan aiRunEvent
}

type aiActiveRun struct {
	id            string
	sessionID     string
	userID        string
	scope         string
	targetID      string
	kind          string // "message" | "approval"
	approvalMsgID string
	startedAt     time.Time

	ctx    context.Context
	cancel context.CancelFunc
	doneCh chan struct{}

	mu            sync.Mutex
	status        string // "running" | "done" | "stopped" | "error"
	stopRequested bool
	seq           int64
	baseSeq       int64 // seq of events[0] - 1 when trimmed
	modelLabel    string
	thinking      string
	content       strings.Builder
	tools         []AIToolTrace
	blocks        []AIBlock
	userMessage   *AIMessage
	assistantMsg  *AIMessage
	approval      *AIApproval
	session       *AISession
	engine        string
	errText       string
	errObj        error
	updatedAt     time.Time
	finishedAt    time.Time
	events        []aiRunEvent
	subscribers   map[*aiRunSubscriber]struct{}
}

func (r *aiActiveRun) snapshotLocked() AIRunSnapshot {
	toolsCopy := make([]AIToolTrace, len(r.tools))
	copy(toolsCopy, r.tools)
	blocksCopy := make([]AIBlock, len(r.blocks))
	for i, b := range r.blocks {
		cp := b
		if b.Tool != nil {
			t := *b.Tool
			cp.Tool = &t
		}
		blocksCopy[i] = cp
	}
	snap := AIRunSnapshot{
		RunID:         r.id,
		SessionID:     r.sessionID,
		Kind:          r.kind,
		Status:        r.status,
		Seq:           r.seq,
		ModelLabel:    r.modelLabel,
		Thinking:      r.thinking,
		Content:       r.content.String(),
		Tools:         toolsCopy,
		Blocks:        blocksCopy,
		ApprovalMsgID: r.approvalMsgID,
		Engine:        r.engine,
		Error:         r.errText,
		StartedAt:     r.startedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:     r.updatedAt.UTC().Format(time.RFC3339Nano),
	}
	if !r.finishedAt.IsZero() {
		snap.FinishedAt = r.finishedAt.UTC().Format(time.RFC3339Nano)
	}
	if r.userMessage != nil {
		cp := *r.userMessage
		snap.UserMessage = &cp
	}
	if r.assistantMsg != nil {
		cp := *r.assistantMsg
		snap.AssistantMsg = &cp
	}
	if r.approval != nil {
		cp := *r.approval
		cp.PayloadEnc = ""
		snap.Approval = &cp
	}
	if r.session != nil {
		cp := *r.session
		snap.Session = &cp
	}
	return snap
}

func (r *aiActiveRun) snapshot() AIRunSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.snapshotLocked()
}

func (r *aiActiveRun) isStopRequested() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopRequested
}

func (r *aiActiveRun) pushEventLocked(evType string, data any) aiRunEvent {
	r.seq++
	r.updatedAt = time.Now()
	ev := aiRunEvent{
		Seq:  r.seq,
		Type: evType,
		Data: data,
	}
	r.events = append(r.events, ev)
	if len(r.events) > aiMaxRunBufferedEvents {
		drop := len(r.events) - aiMaxRunBufferedEvents
		r.baseSeq = r.events[drop-1].Seq
		r.events = append([]aiRunEvent(nil), r.events[drop:]...)
	}
	for sub := range r.subscribers {
		select {
		case sub.ch <- ev:
		default:
			// Slow subscriber will resync on reconnect via snapshot.
		}
	}
	return ev
}

func (r *aiActiveRun) setUserMessage(session AISession, userMsg AIMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sc := session
	sc.RunStatus = aiRunStatusRunning
	sc.ActiveRunID = r.id
	sc.LastError = ""
	r.session = &sc
	uc := userMsg
	r.userMessage = &uc
	r.pushEventLocked("user", map[string]any{
		"session":      sc,
		"user_message": uc,
	})
}

func (r *aiActiveRun) appendDelta(delta string) {
	if delta == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status != aiRunStatusRunning {
		return
	}
	r.content.WriteString(delta)
	appendTextBlock(&r.blocks, delta)
	r.pushEventLocked("delta", map[string]string{"delta": delta})
}

func (r *aiActiveRun) appendThinking(delta string) {
	if delta == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status != aiRunStatusRunning {
		return
	}
	appendThinkingBlock(&r.blocks, delta)
	r.pushEventLocked("thinking", map[string]string{"delta": delta})
}

func (r *aiActiveRun) appendTool(trace AIToolTrace) {
	if trace.Name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status != aiRunStatusRunning {
		return
	}
	r.tools = append(r.tools, trace)
	appendToolBlock(&r.blocks, trace)
	r.pushEventLocked("tool", trace)
}

func (r *aiActiveRun) partialState() (string, []AIToolTrace, []AIBlock) {
	r.mu.Lock()
	defer r.mu.Unlock()
	toolsCopy := make([]AIToolTrace, len(r.tools))
	copy(toolsCopy, r.tools)
	blocksCopy := make([]AIBlock, len(r.blocks))
	for i, b := range r.blocks {
		cp := b
		if b.Tool != nil {
			t := *b.Tool
			cp.Tool = &t
		}
		blocksCopy[i] = cp
	}
	return r.content.String(), toolsCopy, blocksCopy
}

func (r *aiActiveRun) subscribe(afterSeq int64) (AIRunSnapshot, []aiRunEvent, bool, *aiRunSubscriber, func()) {
	r.mu.Lock()
	defer r.mu.Unlock()
	snap := r.snapshotLocked()
	var replay []aiRunEvent
	needSnapshot := afterSeq <= 0 || afterSeq < r.baseSeq || afterSeq > r.seq
	if !needSnapshot {
		for _, ev := range r.events {
			if ev.Seq > afterSeq {
				replay = append(replay, ev)
			}
		}
	}
	if r.status != aiRunStatusRunning {
		return snap, replay, needSnapshot, nil, func() {}
	}
	sub := &aiRunSubscriber{ch: make(chan aiRunEvent, 256)}
	r.subscribers[sub] = struct{}{}
	unsub := func() {
		r.mu.Lock()
		delete(r.subscribers, sub)
		r.mu.Unlock()
	}
	return snap, replay, needSnapshot, sub, unsub
}

func (r *aiActiveRun) finishDone(session AISession, assistantMsg *AIMessage, approval *AIApproval, engine string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status != aiRunStatusRunning {
		return
	}
	now := time.Now()
	r.status = aiRunStatusDone
	r.finishedAt = now
	r.updatedAt = now
	r.engine = engine
	sc := session
	r.session = &sc
	if assistantMsg != nil {
		mc := *assistantMsg
		if mc.Approval != nil {
			ac := *mc.Approval
			ac.PayloadEnc = ""
			mc.Approval = &ac
		}
		r.assistantMsg = &mc
		r.content.Reset()
		r.content.WriteString(mc.Content)
		r.tools = mc.Tools
		r.blocks = mc.Blocks
	}
	if approval != nil {
		ac := *approval
		ac.PayloadEnc = ""
		r.approval = &ac
	}
	payload := map[string]any{
		"run_id":        r.id,
		"session":       r.session,
		"user_message":  r.userMessage,
		"assistant_msg": r.assistantMsg,
		"approval":      r.approval,
		"approval_id":   r.approvalMsgID,
		"engine":        r.engine,
	}
	r.pushEventLocked("done", payload)
	close(r.doneCh)
}

func (r *aiActiveRun) finishStopped(session AISession, assistantMsg *AIMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status != aiRunStatusRunning {
		return
	}
	now := time.Now()
	r.status = aiRunStatusStopped
	r.finishedAt = now
	r.updatedAt = now
	sc := session
	r.session = &sc
	if assistantMsg != nil {
		mc := *assistantMsg
		r.assistantMsg = &mc
	}
	payload := map[string]any{
		"run_id":        r.id,
		"session":       r.session,
		"user_message":  r.userMessage,
		"assistant_msg": r.assistantMsg,
	}
	r.pushEventLocked("stopped", payload)
	close(r.doneCh)
}

func (r *aiActiveRun) finishError(session AISession, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.status != aiRunStatusRunning {
		return
	}
	now := time.Now()
	r.status = aiRunStatusError
	r.finishedAt = now
	r.updatedAt = now
	r.errObj = err
	if err != nil {
		r.errText = err.Error()
	} else {
		r.errText = "AI 执行失败"
	}
	sc := session
	r.session = &sc
	r.pushEventLocked("error", map[string]any{
		"run_id":  r.id,
		"session": r.session,
		"error":   r.errText,
	})
	close(r.doneCh)
}

func (r *aiActiveRun) resultError() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.errObj
}

type aiStatusSubscriber struct {
	userID string
	ch     chan aiSessionStatusEvent
}

// AIRunManager coordinates server-side AI runs decoupled from individual HTTP
// connections so closing the browser, locking a phone screen, or switching
// sessions never aborts in-flight work.
type AIRunManager struct {
	rootCtx context.Context

	mu         sync.Mutex
	active     map[string]*aiActiveRun          // sessionID -> active run
	recent     map[string]*aiActiveRun          // sessionID -> latest finished run (retained briefly)
	lastErrors map[string]string                // sessionID -> last terminal error until next run
	statusSubs map[*aiStatusSubscriber]struct{} // global per-user session status streams
}

func newAIRunManager(ctx context.Context) *AIRunManager {
	if ctx == nil {
		ctx = context.Background()
	}
	return &AIRunManager{
		rootCtx:    ctx,
		active:     make(map[string]*aiActiveRun),
		recent:     make(map[string]*aiActiveRun),
		lastErrors: make(map[string]string),
		statusSubs: make(map[*aiStatusSubscriber]struct{}),
	}
}

func (m *AIRunManager) startRun(session AISession, userID, kind, modelLabel, thinking string, userMsg *AIMessage, approvalMsgID string, timeout time.Duration) (*aiActiveRun, error) {
	if timeout <= 0 {
		timeout = aiRunTimeout
	}
	m.mu.Lock()
	if existing, ok := m.active[session.ID]; ok && existing != nil {
		m.mu.Unlock()
		return nil, fail(409, "当前会话正在执行中，请等待完成或先停止")
	}
	if len(m.active) >= aiMaxConcurrentRunsGlobal {
		m.mu.Unlock()
		return nil, fail(429, "AI 并发任务过多，请稍后重试")
	}
	userActive := 0
	for _, run := range m.active {
		if run.userID == userID {
			userActive++
		}
	}
	if userActive >= aiMaxConcurrentRunsPerUser {
		m.mu.Unlock()
		return nil, fail(429, "当前账号同时运行的 AI 会话过多，请先等待部分任务完成")
	}

	now := time.Now()
	runCtx, cancel := context.WithTimeout(m.rootCtx, timeout)
	run := &aiActiveRun{
		id:            uuid.NewString(),
		sessionID:     session.ID,
		userID:        userID,
		scope:         session.Scope,
		targetID:      session.TargetID,
		kind:          kind,
		approvalMsgID: approvalMsgID,
		startedAt:     now,
		updatedAt:     now,
		ctx:           runCtx,
		cancel:        cancel,
		doneCh:        make(chan struct{}),
		status:        aiRunStatusRunning,
		modelLabel:    modelLabel,
		thinking:      thinking,
		subscribers:   make(map[*aiRunSubscriber]struct{}),
	}
	sc := session
	sc.RunStatus = aiRunStatusRunning
	sc.ActiveRunID = run.id
	sc.LastError = ""
	run.session = &sc
	if userMsg != nil {
		uc := *userMsg
		run.userMessage = &uc
		run.pushEventLocked("user", map[string]any{
			"session":      sc,
			"user_message": uc,
		})
	}
	m.active[session.ID] = run
	delete(m.recent, session.ID)
	delete(m.lastErrors, session.ID)
	m.mu.Unlock()

	m.broadcastStatus(userID, aiSessionStatusEvent{
		SessionID:   session.ID,
		Scope:       session.Scope,
		TargetID:    session.TargetID,
		RunStatus:   aiRunStatusRunning,
		ActiveRunID: run.id,
		UpdatedAt:   now.UTC().Format(time.RFC3339Nano),
	})
	return run, nil
}

func (m *AIRunManager) completeRun(run *aiActiveRun, nextSessionStatus, lastErr string) {
	run.cancel()
	m.mu.Lock()
	if cur, ok := m.active[run.sessionID]; ok && cur == run {
		delete(m.active, run.sessionID)
	}
	m.recent[run.sessionID] = run
	if lastErr != "" {
		m.lastErrors[run.sessionID] = lastErr
	} else {
		delete(m.lastErrors, run.sessionID)
	}
	m.mu.Unlock()

	m.broadcastStatus(run.userID, aiSessionStatusEvent{
		SessionID: run.sessionID,
		Scope:     run.scope,
		TargetID:  run.targetID,
		RunStatus: nextSessionStatus,
		LastError: lastErr,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	})

	time.AfterFunc(aiFinishedRunRetention, func() {
		m.mu.Lock()
		if cur, ok := m.recent[run.sessionID]; ok && cur == run {
			delete(m.recent, run.sessionID)
		}
		m.mu.Unlock()
	})
}

func (m *AIRunManager) stopSession(sessionID, userID string) (*aiActiveRun, bool) {
	m.mu.Lock()
	run, ok := m.active[sessionID]
	if !ok || run == nil || run.userID != userID {
		m.mu.Unlock()
		return nil, false
	}
	m.mu.Unlock()

	run.mu.Lock()
	run.stopRequested = true
	run.mu.Unlock()
	run.cancel()
	return run, true
}

func (m *AIRunManager) deleteSession(sessionID string) {
	m.mu.Lock()
	run := m.active[sessionID]
	delete(m.active, sessionID)
	delete(m.recent, sessionID)
	delete(m.lastErrors, sessionID)
	m.mu.Unlock()
	if run != nil {
		run.mu.Lock()
		run.stopRequested = true
		run.mu.Unlock()
		run.cancel()
	}
}

func (m *AIRunManager) clearLastError(sessionID string) {
	m.mu.Lock()
	delete(m.lastErrors, sessionID)
	m.mu.Unlock()
}

func (m *AIRunManager) getRun(sessionID, userID string) *aiActiveRun {
	m.mu.Lock()
	defer m.mu.Unlock()
	if run, ok := m.active[sessionID]; ok && run != nil && run.userID == userID {
		return run
	}
	if run, ok := m.recent[sessionID]; ok && run != nil && run.userID == userID {
		return run
	}
	return nil
}

func (m *AIRunManager) runtimeInfo(sessionID, userID string) (status, activeRunID, lastErr string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if run, ok := m.active[sessionID]; ok && run != nil && run.userID == userID {
		return aiRunStatusRunning, run.id, ""
	}
	if errText, ok := m.lastErrors[sessionID]; ok && errText != "" {
		return aiRunStatusError, "", errText
	}
	return "", "", ""
}

func (m *AIRunManager) subscribeStatus(userID string) (*aiStatusSubscriber, func()) {
	sub := &aiStatusSubscriber{
		userID: userID,
		ch:     make(chan aiSessionStatusEvent, 64),
	}
	m.mu.Lock()
	m.statusSubs[sub] = struct{}{}
	m.mu.Unlock()
	return sub, func() {
		m.mu.Lock()
		delete(m.statusSubs, sub)
		m.mu.Unlock()
	}
}

func (m *AIRunManager) broadcastStatus(userID string, ev aiSessionStatusEvent) {
	m.mu.Lock()
	subs := make([]*aiStatusSubscriber, 0, len(m.statusSubs))
	for sub := range m.statusSubs {
		if sub.userID == userID {
			subs = append(subs, sub)
		}
	}
	m.mu.Unlock()
	for _, sub := range subs {
		select {
		case sub.ch <- ev:
		default:
		}
	}
}

func (web *Web) runManager() *AIRunManager {
	if web.aiRuns != nil {
		return web.aiRuns
	}
	web.mu.Lock()
	defer web.mu.Unlock()
	if web.aiRuns == nil {
		web.aiRuns = newAIRunManager(web.ctx)
	}
	return web.aiRuns
}

func (web *Web) hydrateAISession(ctx context.Context, item *AISession, userID string) {
	if item == nil {
		return
	}
	if web.aiRuns != nil {
		if st, runID, lastErr := web.aiRuns.runtimeInfo(item.ID, userID); st != "" {
			item.RunStatus = st
			item.ActiveRunID = runID
			item.LastError = lastErr
			return
		}
	}
	item.ActiveRunID = ""
	item.LastError = ""
	if web.store.sessionHasPendingApproval(ctx, item.ID) {
		item.RunStatus = aiRunStatusWaitingApproval
		return
	}
	item.RunStatus = aiRunStatusIdle
}

func (web *Web) hydrateAISessions(ctx context.Context, items []AISession, userID string) {
	if len(items) == 0 {
		return
	}
	pendingSet := web.store.sessionsWithPendingApproval(ctx, items)
	for i := range items {
		if web.aiRuns != nil {
			if st, runID, lastErr := web.aiRuns.runtimeInfo(items[i].ID, userID); st != "" {
				items[i].RunStatus = st
				items[i].ActiveRunID = runID
				items[i].LastError = lastErr
				continue
			}
		}
		items[i].ActiveRunID = ""
		items[i].LastError = ""
		if pendingSet[items[i].ID] {
			items[i].RunStatus = aiRunStatusWaitingApproval
		} else {
			items[i].RunStatus = aiRunStatusIdle
		}
	}
}

func (s *Store) sessionHasPendingApproval(ctx context.Context, sessionID string) bool {
	if sessionID == "" {
		return false
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT approval_json FROM ai_messages WHERE session_id=? AND approval_json<>'' ORDER BY created_at DESC, rowid DESC LIMIT 10`,
		sessionID,
	)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var ap AIApproval
		if err := json.Unmarshal([]byte(raw), &ap); err == nil && ap.State == "pending" {
			return true
		}
	}
	return false
}

func (s *Store) sessionsWithPendingApproval(ctx context.Context, items []AISession) map[string]bool {
	out := make(map[string]bool)
	if len(items) == 0 {
		return out
	}
	placeholders := make([]string, len(items))
	args := make([]any, len(items))
	for i, it := range items {
		placeholders[i] = "?"
		args[i] = it.ID
	}
	query := `SELECT session_id, approval_json FROM ai_messages WHERE session_id IN (` + strings.Join(placeholders, ",") + `) AND approval_json<>''`
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var sid, raw string
		if err := rows.Scan(&sid, &raw); err != nil {
			continue
		}
		if out[sid] {
			continue
		}
		var ap AIApproval
		if err := json.Unmarshal([]byte(raw), &ap); err == nil && ap.State == "pending" {
			out[sid] = true
		}
	}
	return out
}

func isHTTPStatusError(err error, code int) bool {
	var fe *machineError
	return errors.As(err, &fe) && fe.code == code
}
