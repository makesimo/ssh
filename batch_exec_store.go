package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	maxBatchScriptBytes      = 256 * 1024
	maxBatchItemOutputBytes  = 256 * 1024
	defaultBatchTimeoutSec   = 60
	minBatchTimeoutSec       = 5
	maxBatchTimeoutSec       = 3600
	defaultBatchConcurrency  = 5
	minBatchConcurrency      = 1
	maxBatchConcurrency      = 50
	defaultBatchIntervalVal  = 60
	defaultBatchIntervalUnit = "minute"
)

type BatchJob struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Description    string   `json:"description,omitempty"`
	ScriptType     string   `json:"script_type"` // "sh" | "python" | "powershell"
	ScriptContent  string   `json:"script_content"`
	TargetMode     string   `json:"target_mode"` // "none" | "all" | "tags" | "ids"
	TargetTags     []string `json:"target_tags"`
	TargetIDs      []string `json:"target_ids"`
	TunnelMode     string   `json:"tunnel_mode"` // "none" | "all" | "ids"
	TunnelIDs      []string `json:"tunnel_ids"`
	RepeatEnabled  bool     `json:"repeat_enabled"`
	ScheduleKind   string   `json:"schedule_kind"` // "interval" | "cron"
	IntervalValue  int      `json:"interval_value"`
	IntervalUnit   string   `json:"interval_unit"` // "minute" | "hour" | "day"
	CronExpr       string   `json:"cron_expr,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds"`
	MaxConcurrency int      `json:"max_concurrency"`
	Enabled        bool     `json:"enabled"`
	LastRunID      string   `json:"last_run_id,omitempty"`
	LastRunStatus  string   `json:"last_run_status,omitempty"`
	LastRunAt      string   `json:"last_run_at,omitempty"`
	NextRunAt      string   `json:"next_run_at,omitempty"`
	CreatedAt      string   `json:"created_at"`
	UpdatedAt      string   `json:"updated_at"`
}

type BatchJobInput struct {
	ID             string   `json:"id,omitempty"`
	Name           string   `json:"name"`
	Description    string   `json:"description,omitempty"`
	ScriptType     string   `json:"script_type"`
	ScriptContent  string   `json:"script_content"`
	TargetMode     string   `json:"target_mode"`
	TargetTags     []string `json:"target_tags,omitempty"`
	TargetIDs      []string `json:"target_ids,omitempty"`
	TunnelMode     string   `json:"tunnel_mode"`
	TunnelIDs      []string `json:"tunnel_ids,omitempty"`
	RepeatEnabled  bool     `json:"repeat_enabled"`
	ScheduleKind   string   `json:"schedule_kind,omitempty"`
	IntervalValue  int      `json:"interval_value,omitempty"`
	IntervalUnit   string   `json:"interval_unit,omitempty"`
	CronExpr       string   `json:"cron_expr,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
	MaxConcurrency int      `json:"max_concurrency,omitempty"`
	Enabled        *bool    `json:"enabled,omitempty"`
}

type BatchRun struct {
	ID             string         `json:"id"`
	JobID          string         `json:"job_id,omitempty"`
	JobName        string         `json:"job_name"`
	ScriptType     string         `json:"script_type"`
	ScriptContent  string         `json:"script_content,omitempty"`
	TriggerType    string         `json:"trigger_type"` // "manual" | "scheduled"
	TriggeredBy    string         `json:"triggered_by,omitempty"`
	Status         string         `json:"status"` // "running" | "completed" | "partial" | "failed" | "canceled"
	TotalCount     int            `json:"total_count"`
	PendingCount   int            `json:"pending_count"`
	RunningCount   int            `json:"running_count"`
	SuccessCount   int            `json:"success_count"`
	FailedCount    int            `json:"failed_count"`
	CanceledCount  int            `json:"canceled_count"`
	TimeoutSeconds int            `json:"timeout_seconds"`
	MaxConcurrency int            `json:"max_concurrency"`
	Summary        string         `json:"summary,omitempty"`
	StartedAt      string         `json:"started_at"`
	FinishedAt     string         `json:"finished_at,omitempty"`
	Items          []BatchRunItem `json:"items,omitempty"`
}

type BatchRunItem struct {
	ID           string `json:"id"`
	RunID        string `json:"run_id"`
	AssetType    string `json:"asset_type"` // "target" | "tunnel"
	AssetID      string `json:"asset_id"`
	AssetName    string `json:"asset_name"`
	AssetHost    string `json:"asset_host,omitempty"`
	AssetOS      string `json:"asset_os,omitempty"` // "linux" | "windows" | ""
	Status       string `json:"status"`             // "pending" | "running" | "success" | "failed" | "timeout" | "canceled"
	ExitCode     *int   `json:"exit_code,omitempty"`
	Output       string `json:"output"`
	ErrorMessage string `json:"error_message,omitempty"`
	DurationMS   int64  `json:"duration_ms"`
	StartedAt    string `json:"started_at,omitempty"`
	FinishedAt   string `json:"finished_at,omitempty"`
}

type BatchExecSummary struct {
	TotalJobs        int `json:"total_jobs"`
	ScheduledJobs    int `json:"scheduled_jobs"`
	RunningRuns      int `json:"running_runs"`
	TotalRuns        int `json:"total_runs"`
	RecentFailedRuns int `json:"recent_failed_runs"`
}

type activeBatchItem struct {
	mu           sync.Mutex
	status       string
	assetOS      string
	exitCode     *int
	output       string
	truncated    bool
	errorMessage string
	startedAt    time.Time
	finishedAt   time.Time
	durationMS   int64
}

type activeBatchRun struct {
	id         string
	jobID      string
	cancel     context.CancelFunc
	mu         sync.RWMutex
	items      map[string]*activeBatchItem
	itemOrder  []string
	status     string
	startedAt  time.Time
	canceledBy string
}

type BatchExecManager struct {
	store         *Store
	ctx           context.Context
	cancel        context.CancelFunc
	mu            sync.Mutex
	closed        bool
	activeRuns    map[string]*activeBatchRun
	schedulerOnce sync.Once
	workers       sync.WaitGroup
}

func (s *Store) batchExecManager(ctx context.Context) *BatchExecManager {
	s.batchExecMu.Lock()
	defer s.batchExecMu.Unlock()
	if s.batchExec != nil {
		return s.batchExec
	}
	if ctx == nil {
		ctx = context.Background()
	}
	mCtx, cancel := context.WithCancel(ctx)
	s.batchExec = &BatchExecManager{
		store:      s,
		ctx:        mCtx,
		cancel:     cancel,
		activeRuns: make(map[string]*activeBatchRun),
	}
	return s.batchExec
}

func (m *BatchExecManager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	cancels := make([]context.CancelFunc, 0, len(m.activeRuns))
	for _, r := range m.activeRuns {
		if r.cancel != nil {
			cancels = append(cancels, r.cancel)
		}
	}
	m.mu.Unlock()
	for _, c := range cancels {
		c()
	}
	m.cancel()
	m.workers.Wait()
}

func (s *Store) migrateBatchExec() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS batch_jobs (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  script_type TEXT NOT NULL DEFAULT 'sh',
  script_content TEXT NOT NULL,
  target_mode TEXT NOT NULL DEFAULT 'all',
  target_tags TEXT NOT NULL DEFAULT '[]',
  target_ids TEXT NOT NULL DEFAULT '[]',
  tunnel_mode TEXT NOT NULL DEFAULT 'none',
  tunnel_ids TEXT NOT NULL DEFAULT '[]',
  repeat_enabled INTEGER NOT NULL DEFAULT 0,
  schedule_kind TEXT NOT NULL DEFAULT 'interval',
  interval_value INTEGER NOT NULL DEFAULT 60,
  interval_unit TEXT NOT NULL DEFAULT 'minute',
  cron_expr TEXT NOT NULL DEFAULT '',
  timeout_seconds INTEGER NOT NULL DEFAULT 60,
  max_concurrency INTEGER NOT NULL DEFAULT 5,
  enabled INTEGER NOT NULL DEFAULT 1,
  last_run_id TEXT NOT NULL DEFAULT '',
  last_run_status TEXT NOT NULL DEFAULT '',
  last_run_at TEXT NOT NULL DEFAULT '',
  next_run_at TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_batch_jobs_next_run ON batch_jobs(enabled, repeat_enabled, next_run_at);

CREATE TABLE IF NOT EXISTS batch_runs (
  id TEXT PRIMARY KEY,
  job_id TEXT NOT NULL DEFAULT '',
  job_name TEXT NOT NULL,
  script_type TEXT NOT NULL DEFAULT 'sh',
  script_content TEXT NOT NULL DEFAULT '',
  trigger_type TEXT NOT NULL DEFAULT 'manual',
  triggered_by TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'running',
  total_count INTEGER NOT NULL DEFAULT 0,
  pending_count INTEGER NOT NULL DEFAULT 0,
  running_count INTEGER NOT NULL DEFAULT 0,
  success_count INTEGER NOT NULL DEFAULT 0,
  failed_count INTEGER NOT NULL DEFAULT 0,
  canceled_count INTEGER NOT NULL DEFAULT 0,
  timeout_seconds INTEGER NOT NULL DEFAULT 60,
  max_concurrency INTEGER NOT NULL DEFAULT 5,
  summary TEXT NOT NULL DEFAULT '',
  started_at TEXT NOT NULL,
  finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_batch_runs_started ON batch_runs(started_at DESC);
CREATE INDEX IF NOT EXISTS idx_batch_runs_job ON batch_runs(job_id, started_at DESC);
CREATE INDEX IF NOT EXISTS idx_batch_runs_status ON batch_runs(status, started_at DESC);

CREATE TABLE IF NOT EXISTS batch_run_items (
  id TEXT PRIMARY KEY,
  run_id TEXT NOT NULL,
  asset_type TEXT NOT NULL,
  asset_id TEXT NOT NULL,
  asset_name TEXT NOT NULL,
  asset_host TEXT NOT NULL DEFAULT '',
  asset_os TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'pending',
  exit_code INTEGER,
  output TEXT NOT NULL DEFAULT '',
  error_message TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0,
  started_at TEXT NOT NULL DEFAULT '',
  finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_batch_run_items_run ON batch_run_items(run_id);
CREATE TRIGGER IF NOT EXISTS delete_batch_run_items AFTER DELETE ON batch_runs
  BEGIN DELETE FROM batch_run_items WHERE run_id = OLD.id; END;
`)
	if err != nil {
		return err
	}

	// Recover any orphaned running tasks from an unclean restart.
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = s.db.Exec(`
UPDATE batch_run_items
SET status = CASE WHEN status = 'pending' THEN 'canceled' ELSE 'failed' END,
    error_message = CASE WHEN error_message = '' THEN '服务重启，执行已中断' ELSE error_message END,
    finished_at = CASE WHEN finished_at = '' THEN ? ELSE finished_at END
WHERE run_id IN (SELECT id FROM batch_runs WHERE status = 'running')
  AND status IN ('pending', 'running')`, now)
	_, _ = s.db.Exec(`
UPDATE batch_runs
SET status = 'failed',
    pending_count = 0,
    running_count = 0,
    failed_count = (SELECT COUNT(*) FROM batch_run_items i WHERE i.run_id = batch_runs.id AND i.status IN ('failed', 'timeout')),
    canceled_count = (SELECT COUNT(*) FROM batch_run_items i WHERE i.run_id = batch_runs.id AND i.status = 'canceled'),
    summary = CASE WHEN summary = '' THEN '服务重启，执行已中断' ELSE summary END,
    finished_at = ?
WHERE status = 'running'`, now)
	_, _ = s.db.Exec(`UPDATE batch_jobs SET last_run_status = 'failed' WHERE last_run_status = 'running'`)
	return nil
}

func cleanBatchStringSlice(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func normalizeBatchJobInput(in BatchJobInput, existing *BatchJob, now time.Time) (BatchJob, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return BatchJob{}, fail(400, "批量任务名称不能为空")
	}
	if utf8.RuneCountInString(name) > 120 {
		return BatchJob{}, fail(400, "批量任务名称不能超过 120 个字符")
	}
	desc := strings.TrimSpace(in.Description)
	if utf8.RuneCountInString(desc) > 500 {
		return BatchJob{}, fail(400, "批量任务说明不能超过 500 个字符")
	}

	scriptType := strings.ToLower(strings.TrimSpace(in.ScriptType))
	if scriptType == "" {
		scriptType = "sh"
	}
	switch scriptType {
	case "sh", "python", "powershell":
	default:
		return BatchJob{}, fail(400, "脚本类型仅支持 sh、python 或 powershell")
	}

	scriptContent := strings.ReplaceAll(in.ScriptContent, "\r\n", "\n")
	if strings.TrimSpace(scriptContent) == "" {
		return BatchJob{}, fail(400, "执行脚本内容不能为空")
	}
	if len(scriptContent) > maxBatchScriptBytes {
		return BatchJob{}, fail(400, "执行脚本内容不能超过 256 KB")
	}

	targetMode := strings.ToLower(strings.TrimSpace(in.TargetMode))
	if targetMode == "" {
		targetMode = "none"
	}
	switch targetMode {
	case "none", "all", "tags", "ids":
	default:
		return BatchJob{}, fail(400, "目标机器范围无效")
	}
	targetTags := cleanBatchStringSlice(in.TargetTags)
	targetIDs := cleanBatchStringSlice(in.TargetIDs)
	if targetMode != "tags" {
		targetTags = []string{}
	}
	if targetMode != "ids" {
		targetIDs = []string{}
	}
	if targetMode == "tags" && len(targetTags) == 0 {
		return BatchJob{}, fail(400, "按标签执行时请至少选择一个标签")
	}
	if targetMode == "ids" && len(targetIDs) == 0 {
		return BatchJob{}, fail(400, "按指定机器执行时请至少选择一台机器")
	}

	tunnelMode := strings.ToLower(strings.TrimSpace(in.TunnelMode))
	if tunnelMode == "" {
		tunnelMode = "none"
	}
	switch tunnelMode {
	case "none", "all", "ids":
	default:
		return BatchJob{}, fail(400, "反连通道范围无效")
	}
	tunnelIDs := cleanBatchStringSlice(in.TunnelIDs)
	if tunnelMode != "ids" {
		tunnelIDs = []string{}
	}
	if tunnelMode == "ids" && len(tunnelIDs) == 0 {
		return BatchJob{}, fail(400, "按指定通道执行时请至少选择一个反连通道")
	}
	if targetMode == "none" && tunnelMode == "none" {
		return BatchJob{}, fail(400, "请至少选择目标机器或反连通道")
	}

	scheduleKind := strings.ToLower(strings.TrimSpace(in.ScheduleKind))
	if scheduleKind == "" {
		scheduleKind = "interval"
	}
	switch scheduleKind {
	case "interval", "cron":
	default:
		return BatchJob{}, fail(400, "重复调度方式无效")
	}

	intervalValue := in.IntervalValue
	intervalUnit := strings.ToLower(strings.TrimSpace(in.IntervalUnit))
	if intervalValue <= 0 {
		intervalValue = defaultBatchIntervalVal
	}
	if intervalUnit == "" {
		intervalUnit = defaultBatchIntervalUnit
	}
	cronExpr := strings.TrimSpace(in.CronExpr)

	if in.RepeatEnabled {
		if scheduleKind == "cron" {
			if cronExpr == "" {
				return BatchJob{}, fail(400, "请输入 Cron 表达式")
			}
			if _, err := parseCronSpec(cronExpr); err != nil {
				return BatchJob{}, fail(400, err.Error())
			}
		} else {
			if _, err := batchIntervalDuration(intervalValue, intervalUnit); err != nil {
				return BatchJob{}, fail(400, err.Error())
			}
		}
	} else {
		// Validate intervalUnit cleanly even when repeat is off.
		if intervalUnit != "minute" && intervalUnit != "hour" && intervalUnit != "day" {
			intervalUnit = defaultBatchIntervalUnit
		}
		if cronExpr != "" {
			if _, err := parseCronSpec(cronExpr); err != nil {
				return BatchJob{}, fail(400, err.Error())
			}
		}
	}

	timeoutSec := in.TimeoutSeconds
	if timeoutSec == 0 {
		timeoutSec = defaultBatchTimeoutSec
	}
	if timeoutSec < minBatchTimeoutSec || timeoutSec > maxBatchTimeoutSec {
		return BatchJob{}, fail(400, "单机超时时间需在 5 到 3600 秒之间")
	}

	maxConc := in.MaxConcurrency
	if maxConc == 0 {
		maxConc = defaultBatchConcurrency
	}
	if maxConc < minBatchConcurrency || maxConc > maxBatchConcurrency {
		return BatchJob{}, fail(400, "最大并发数需在 1 到 50 之间")
	}

	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	} else if existing != nil {
		enabled = existing.Enabled
	}

	nowStr := now.UTC().Format(time.RFC3339)
	job := BatchJob{
		ID:             strings.TrimSpace(in.ID),
		Name:           name,
		Description:    desc,
		ScriptType:     scriptType,
		ScriptContent:  scriptContent,
		TargetMode:     targetMode,
		TargetTags:     targetTags,
		TargetIDs:      targetIDs,
		TunnelMode:     tunnelMode,
		TunnelIDs:      tunnelIDs,
		RepeatEnabled:  in.RepeatEnabled,
		ScheduleKind:   scheduleKind,
		IntervalValue:  intervalValue,
		IntervalUnit:   intervalUnit,
		CronExpr:       cronExpr,
		TimeoutSeconds: timeoutSec,
		MaxConcurrency: maxConc,
		Enabled:        enabled,
		CreatedAt:      nowStr,
		UpdatedAt:      nowStr,
	}
	if existing != nil {
		job.ID = existing.ID
		job.CreatedAt = existing.CreatedAt
		job.LastRunID = existing.LastRunID
		job.LastRunStatus = existing.LastRunStatus
		job.LastRunAt = existing.LastRunAt
	} else if job.ID == "" {
		job.ID = uuid.NewString()
	}

	nextRunAt, err := computeNextBatchRunAt(job, now)
	if err != nil {
		return BatchJob{}, fail(400, err.Error())
	}
	job.NextRunAt = nextRunAt
	return job, nil
}

func scanBatchJob(scanner interface{ Scan(...any) error }) (BatchJob, error) {
	var job BatchJob
	var tagsRaw, idsRaw, tunnelIDsRaw string
	var repeatInt, enabledInt int
	err := scanner.Scan(
		&job.ID, &job.Name, &job.Description,
		&job.ScriptType, &job.ScriptContent,
		&job.TargetMode, &tagsRaw, &idsRaw,
		&job.TunnelMode, &tunnelIDsRaw,
		&repeatInt, &job.ScheduleKind, &job.IntervalValue, &job.IntervalUnit, &job.CronExpr,
		&job.TimeoutSeconds, &job.MaxConcurrency, &enabledInt,
		&job.LastRunID, &job.LastRunStatus, &job.LastRunAt, &job.NextRunAt,
		&job.CreatedAt, &job.UpdatedAt,
	)
	if err != nil {
		return job, err
	}
	job.RepeatEnabled = repeatInt != 0
	job.Enabled = enabledInt != 0
	_ = json.Unmarshal([]byte(tagsRaw), &job.TargetTags)
	_ = json.Unmarshal([]byte(idsRaw), &job.TargetIDs)
	_ = json.Unmarshal([]byte(tunnelIDsRaw), &job.TunnelIDs)
	if job.TargetTags == nil {
		job.TargetTags = []string{}
	}
	if job.TargetIDs == nil {
		job.TargetIDs = []string{}
	}
	if job.TunnelIDs == nil {
		job.TunnelIDs = []string{}
	}
	return job, nil
}

const batchJobSelectCols = `id, name, description, script_type, script_content, target_mode, target_tags, target_ids, tunnel_mode, tunnel_ids, repeat_enabled, schedule_kind, interval_value, interval_unit, cron_expr, timeout_seconds, max_concurrency, enabled, last_run_id, last_run_status, last_run_at, next_run_at, created_at, updated_at`

func (s *Store) GetBatchJob(ctx context.Context, id string) (BatchJob, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+batchJobSelectCols+` FROM batch_jobs WHERE id = ?`, strings.TrimSpace(id))
	job, err := scanBatchJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return BatchJob{}, fail(404, "批量任务不存在")
	}
	return job, err
}

func (s *Store) ListBatchJobs(ctx context.Context) ([]BatchJob, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+batchJobSelectCols+` FROM batch_jobs ORDER BY updated_at DESC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BatchJob{}
	for rows.Next() {
		job, scanErr := scanBatchJob(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, job)
	}
	return out, rows.Err()
}

func (s *Store) SaveBatchJob(ctx context.Context, in BatchJobInput) (BatchJob, error) {
	var existing *BatchJob
	if id := strings.TrimSpace(in.ID); id != "" {
		found, err := s.GetBatchJob(ctx, id)
		if err != nil {
			return BatchJob{}, err
		}
		existing = &found
	}
	job, err := normalizeBatchJobInput(in, existing, time.Now())
	if err != nil {
		return BatchJob{}, err
	}
	tagsJSON, _ := json.Marshal(job.TargetTags)
	idsJSON, _ := json.Marshal(job.TargetIDs)
	tunnelIDsJSON, _ := json.Marshal(job.TunnelIDs)
	repeatInt := 0
	if job.RepeatEnabled {
		repeatInt = 1
	}
	enabledInt := 0
	if job.Enabled {
		enabledInt = 1
	}
	_, err = s.db.ExecContext(ctx, `
INSERT INTO batch_jobs (
  id, name, description, script_type, script_content,
  target_mode, target_tags, target_ids, tunnel_mode, tunnel_ids,
  repeat_enabled, schedule_kind, interval_value, interval_unit, cron_expr,
  timeout_seconds, max_concurrency, enabled,
  last_run_id, last_run_status, last_run_at, next_run_at,
  created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  name = excluded.name,
  description = excluded.description,
  script_type = excluded.script_type,
  script_content = excluded.script_content,
  target_mode = excluded.target_mode,
  target_tags = excluded.target_tags,
  target_ids = excluded.target_ids,
  tunnel_mode = excluded.tunnel_mode,
  tunnel_ids = excluded.tunnel_ids,
  repeat_enabled = excluded.repeat_enabled,
  schedule_kind = excluded.schedule_kind,
  interval_value = excluded.interval_value,
  interval_unit = excluded.interval_unit,
  cron_expr = excluded.cron_expr,
  timeout_seconds = excluded.timeout_seconds,
  max_concurrency = excluded.max_concurrency,
  enabled = excluded.enabled,
  next_run_at = excluded.next_run_at,
  updated_at = excluded.updated_at`,
		job.ID, job.Name, job.Description, job.ScriptType, job.ScriptContent,
		job.TargetMode, string(tagsJSON), string(idsJSON), job.TunnelMode, string(tunnelIDsJSON),
		repeatInt, job.ScheduleKind, job.IntervalValue, job.IntervalUnit, job.CronExpr,
		job.TimeoutSeconds, job.MaxConcurrency, enabledInt,
		job.LastRunID, job.LastRunStatus, job.LastRunAt, job.NextRunAt,
		job.CreatedAt, job.UpdatedAt,
	)
	if err != nil {
		return BatchJob{}, err
	}
	return job, nil
}

func (s *Store) SetBatchJobEnabled(ctx context.Context, id string, enabled bool) (BatchJob, error) {
	job, err := s.GetBatchJob(ctx, id)
	if err != nil {
		return BatchJob{}, err
	}
	job.Enabled = enabled
	now := time.Now()
	nextRunAt, err := computeNextBatchRunAt(job, now)
	if err != nil {
		return BatchJob{}, fail(400, err.Error())
	}
	job.NextRunAt = nextRunAt
	job.UpdatedAt = now.UTC().Format(time.RFC3339)
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	_, err = s.db.ExecContext(ctx, `UPDATE batch_jobs SET enabled = ?, next_run_at = ?, updated_at = ? WHERE id = ?`,
		enabledInt, job.NextRunAt, job.UpdatedAt, job.ID)
	if err != nil {
		return BatchJob{}, err
	}
	return job, nil
}

func (s *Store) DeleteBatchJob(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM batch_jobs WHERE id = ?`, strings.TrimSpace(id))
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fail(404, "批量任务不存在")
	}
	return nil
}

func (s *Store) updateBatchJobRunState(ctx context.Context, jobID, runID, status, runAt, nextRunAt string, updateNext bool) error {
	if strings.TrimSpace(jobID) == "" {
		return nil
	}
	if updateNext {
		_, err := s.db.ExecContext(ctx, `
UPDATE batch_jobs
SET last_run_id = ?, last_run_status = ?, last_run_at = ?, next_run_at = ?
WHERE id = ?`, runID, status, runAt, nextRunAt, jobID)
		return err
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE batch_jobs
SET last_run_id = ?, last_run_status = ?, last_run_at = CASE WHEN ? <> '' THEN ? ELSE last_run_at END
WHERE id = ?`, runID, status, runAt, runAt, jobID)
	return err
}

func (s *Store) createBatchRun(ctx context.Context, run BatchRun, items []BatchRunItem) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `
INSERT INTO batch_runs (
  id, job_id, job_name, script_type, script_content,
  trigger_type, triggered_by, status,
  total_count, pending_count, running_count, success_count, failed_count, canceled_count,
  timeout_seconds, max_concurrency, summary, started_at, finished_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		run.ID, run.JobID, run.JobName, run.ScriptType, run.ScriptContent,
		run.TriggerType, run.TriggeredBy, run.Status,
		run.TotalCount, run.PendingCount, run.RunningCount, run.SuccessCount, run.FailedCount, run.CanceledCount,
		run.TimeoutSeconds, run.MaxConcurrency, run.Summary, run.StartedAt, run.FinishedAt,
	)
	if err != nil {
		return err
	}
	for _, item := range items {
		var exitVal any
		if item.ExitCode != nil {
			exitVal = *item.ExitCode
		}
		_, err = tx.ExecContext(ctx, `
INSERT INTO batch_run_items (
  id, run_id, asset_type, asset_id, asset_name, asset_host, asset_os,
  status, exit_code, output, error_message, duration_ms, started_at, finished_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			item.ID, run.ID, item.AssetType, item.AssetID, item.AssetName, item.AssetHost, item.AssetOS,
			item.Status, exitVal, item.Output, item.ErrorMessage, item.DurationMS, item.StartedAt, item.FinishedAt,
		)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) updateBatchRunItem(ctx context.Context, item BatchRunItem) error {
	var exitVal any
	if item.ExitCode != nil {
		exitVal = *item.ExitCode
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE batch_run_items
SET asset_os = ?, status = ?, exit_code = ?, output = ?, error_message = ?, duration_ms = ?, started_at = ?, finished_at = ?
WHERE id = ?`,
		item.AssetOS, item.Status, exitVal, item.Output, item.ErrorMessage, item.DurationMS, item.StartedAt, item.FinishedAt, item.ID,
	)
	return err
}

func (s *Store) updateBatchRunCounts(ctx context.Context, run BatchRun) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE batch_runs
SET status = ?, pending_count = ?, running_count = ?, success_count = ?, failed_count = ?, canceled_count = ?, summary = ?, finished_at = ?
WHERE id = ?`,
		run.Status, run.PendingCount, run.RunningCount, run.SuccessCount, run.FailedCount, run.CanceledCount, run.Summary, run.FinishedAt, run.ID,
	)
	return err
}

const batchRunSelectCols = `id, job_id, job_name, script_type, trigger_type, triggered_by, status, total_count, pending_count, running_count, success_count, failed_count, canceled_count, timeout_seconds, max_concurrency, summary, started_at, finished_at`

func scanBatchRunSummary(scanner interface{ Scan(...any) error }) (BatchRun, error) {
	var r BatchRun
	err := scanner.Scan(
		&r.ID, &r.JobID, &r.JobName, &r.ScriptType,
		&r.TriggerType, &r.TriggeredBy, &r.Status,
		&r.TotalCount, &r.PendingCount, &r.RunningCount, &r.SuccessCount, &r.FailedCount, &r.CanceledCount,
		&r.TimeoutSeconds, &r.MaxConcurrency, &r.Summary, &r.StartedAt, &r.FinishedAt,
	)
	return r, err
}

func scanBatchRunItem(scanner interface{ Scan(...any) error }) (BatchRunItem, error) {
	var item BatchRunItem
	var exitCode sql.NullInt64
	err := scanner.Scan(
		&item.ID, &item.RunID, &item.AssetType, &item.AssetID, &item.AssetName, &item.AssetHost, &item.AssetOS,
		&item.Status, &exitCode, &item.Output, &item.ErrorMessage, &item.DurationMS, &item.StartedAt, &item.FinishedAt,
	)
	if err != nil {
		return item, err
	}
	if exitCode.Valid {
		v := int(exitCode.Int64)
		item.ExitCode = &v
	}
	return item, nil
}

func (s *Store) GetBatchRun(ctx context.Context, id string) (BatchRun, error) {
	var r BatchRun
	err := s.db.QueryRowContext(ctx, `
SELECT id, job_id, job_name, script_type, script_content, trigger_type, triggered_by, status,
       total_count, pending_count, running_count, success_count, failed_count, canceled_count,
       timeout_seconds, max_concurrency, summary, started_at, finished_at
FROM batch_runs WHERE id = ?`, strings.TrimSpace(id)).Scan(
		&r.ID, &r.JobID, &r.JobName, &r.ScriptType, &r.ScriptContent,
		&r.TriggerType, &r.TriggeredBy, &r.Status,
		&r.TotalCount, &r.PendingCount, &r.RunningCount, &r.SuccessCount, &r.FailedCount, &r.CanceledCount,
		&r.TimeoutSeconds, &r.MaxConcurrency, &r.Summary, &r.StartedAt, &r.FinishedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return BatchRun{}, fail(404, "批量执行记录不存在")
	}
	if err != nil {
		return BatchRun{}, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT id, run_id, asset_type, asset_id, asset_name, asset_host, asset_os,
       status, exit_code, output, error_message, duration_ms, started_at, finished_at
FROM batch_run_items WHERE run_id = ? ORDER BY rowid ASC`, r.ID)
	if err != nil {
		return BatchRun{}, err
	}
	defer rows.Close()
	r.Items = []BatchRunItem{}
	for rows.Next() {
		item, scanErr := scanBatchRunItem(rows)
		if scanErr != nil {
			return BatchRun{}, scanErr
		}
		r.Items = append(r.Items, item)
	}
	if err := rows.Err(); err != nil {
		return BatchRun{}, err
	}
	return r, nil
}

func (s *Store) DeleteBatchRun(ctx context.Context, id string) error {
	var status string
	err := s.db.QueryRowContext(ctx, `SELECT status FROM batch_runs WHERE id = ?`, strings.TrimSpace(id)).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return fail(404, "批量执行记录不存在")
	}
	if err != nil {
		return err
	}
	if status == "running" {
		return fail(409, "正在执行中的记录不能删除，请先中止执行")
	}
	_, err = s.db.ExecContext(ctx, `DELETE FROM batch_runs WHERE id = ?`, strings.TrimSpace(id))
	return err
}

func (s *Store) GetBatchExecSummary(ctx context.Context) (BatchExecSummary, error) {
	var sum BatchExecSummary
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN enabled = 1 AND repeat_enabled = 1 THEN 1 ELSE 0 END), 0) FROM batch_jobs`).Scan(&sum.TotalJobs, &sum.ScheduledJobs)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN status = 'running' THEN 1 ELSE 0 END), 0) FROM batch_runs`).Scan(&sum.TotalRuns, &sum.RunningRuns)
	since := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM batch_runs WHERE started_at >= ? AND status IN ('failed', 'partial')`, since).Scan(&sum.RecentFailedRuns)
	return sum, nil
}

func (s *Store) pruneOldBatchRuns(ctx context.Context, maxKeep int) {
	if maxKeep <= 0 {
		maxKeep = 200
	}
	_, _ = s.db.ExecContext(ctx, `
DELETE FROM batch_runs
WHERE status <> 'running'
  AND id NOT IN (SELECT id FROM batch_runs ORDER BY started_at DESC LIMIT ?)`, maxKeep)
}

func formatBatchSummary(total, success, failed, canceled int) string {
	if total == 0 {
		return "无可执行主机"
	}
	if canceled > 0 {
		return fmt.Sprintf("成功 %d / 失败 %d / 已中止 %d（共 %d 台）", success, failed, canceled, total)
	}
	if failed > 0 {
		return fmt.Sprintf("成功 %d / 失败 %d（共 %d 台）", success, failed, total)
	}
	return fmt.Sprintf("全部成功（共 %d 台）", total)
}
