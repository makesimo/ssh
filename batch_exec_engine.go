package gateway

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

const batchWinPowerShellLoader = `$ErrorActionPreference = 'Continue'
[Console]::InputEncoding = [System.Text.UTF8Encoding]::new($false)
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$__sg_script = [Console]::In.ReadToEnd()
& ([ScriptBlock]::Create($__sg_script))
if ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { exit $LASTEXITCODE }`

const batchWinPythonLoader = `$ErrorActionPreference = 'Continue'
[Console]::InputEncoding = [System.Text.UTF8Encoding]::new($false)
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$OutputEncoding = [System.Text.UTF8Encoding]::new($false)
$env:PYTHONIOENCODING = 'utf-8'
$env:PYTHONUNBUFFERED = '1'
$__sg_code = [Console]::In.ReadToEnd()
$__sg_py = Get-Command python3 -ErrorAction SilentlyContinue
if (-not $__sg_py) { $__sg_py = Get-Command python -ErrorAction SilentlyContinue }
if ($__sg_py) {
  $__sg_code | & $__sg_py.Source -u -
  exit $LASTEXITCODE
}
$__sg_launcher = Get-Command py -ErrorAction SilentlyContinue
if ($__sg_launcher) {
  $__sg_code | & $__sg_launcher.Source -3 -u -
  exit $LASTEXITCODE
}
[Console]::Error.WriteLine('python3/python not found')
exit 127`

var (
	batchWinPowerShellCommand = encodePowerShellCommand(batchWinPowerShellLoader)
	batchWinPythonCommand     = encodePowerShellCommand(batchWinPythonLoader)
)

const (
	batchUnixShCommand         = "sh -s"
	batchUnixPythonCommand     = `if command -v python3 >/dev/null 2>&1; then PYTHONUNBUFFERED=1 exec python3 -u -; elif command -v python >/dev/null 2>&1; then PYTHONUNBUFFERED=1 exec python -u -; else echo "python3/python not found" >&2; exit 127; fi`
	batchUnixPowerShellCommand = `if command -v pwsh >/dev/null 2>&1; then exec pwsh -NoProfile -NonInteractive -Command -; else echo "pwsh not found" >&2; exit 127; fi`
)

func buildBatchExecCommand(scriptType string, isWin bool) (string, error) {
	switch scriptType {
	case "sh":
		if isWin {
			return "", fmt.Errorf("Windows 主机不支持 sh 脚本，请使用 PowerShell 或 Python 脚本")
		}
		return batchUnixShCommand, nil
	case "python":
		if isWin {
			return batchWinPythonCommand, nil
		}
		return batchUnixPythonCommand, nil
	case "powershell":
		if isWin {
			return batchWinPowerShellCommand, nil
		}
		return batchUnixPowerShellCommand, nil
	default:
		return "", fmt.Errorf("不支持的脚本类型：%s", scriptType)
	}
}

func (m *BatchExecManager) startScheduler(web *Web) {
	m.schedulerOnce.Do(func() {
		m.workers.Add(1)
		go func() {
			defer m.workers.Done()
			ticker := time.NewTicker(15 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-m.ctx.Done():
					return
				case <-ticker.C:
					web.CheckDueBatchJobs(m.ctx)
				}
			}
		}()
	})
}

func (m *BatchExecManager) isJobRunning(jobID string) bool {
	if strings.TrimSpace(jobID) == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.activeRuns {
		if r.jobID == jobID {
			return true
		}
	}
	return false
}

// CheckDueBatchJobs checks and launches any enabled repeating batch jobs whose next_run_at has arrived.
func (web *Web) CheckDueBatchJobs(ctx context.Context) {
	if web.store.MasterPasswordStatus().Locked {
		return
	}
	mgr := web.store.batchExecManager(web.ctx)
	jobs, err := web.store.ListBatchJobs(ctx)
	if err != nil {
		return
	}
	now := time.Now()
	nowUTC := now.UTC()
	for _, job := range jobs {
		if !job.Enabled || !job.RepeatEnabled || job.NextRunAt == "" {
			continue
		}
		due, parseErr := time.Parse(time.RFC3339, job.NextRunAt)
		if parseErr != nil || nowUTC.Before(due) {
			continue
		}
		nextRunAt, nextErr := computeNextBatchRunAt(job, now)
		if nextErr != nil {
			continue
		}
		if mgr.isJobRunning(job.ID) {
			// Skip overlapping scheduled tick and advance next_run_at cleanly.
			_ = web.store.updateBatchJobRunState(ctx, job.ID, job.LastRunID, job.LastRunStatus, job.LastRunAt, nextRunAt, true)
			continue
		}
		_ = web.store.updateBatchJobRunState(ctx, job.ID, job.LastRunID, job.LastRunStatus, job.LastRunAt, nextRunAt, true)
		_, _ = web.StartBatchJobRun(ctx, job, "scheduled", "scheduler")
	}
}

type batchAssetSpec struct {
	AssetType string
	AssetID   string
	AssetName string
	AssetHost string
	AssetOS   string
	PreError  string
}

func (web *Web) resolveBatchJobAssets(ctx context.Context, job BatchJob) ([]batchAssetSpec, error) {
	seen := make(map[string]struct{})
	assets := []batchAssetSpec{}
	addAsset := func(spec batchAssetSpec) {
		key := spec.AssetType + ":" + spec.AssetID
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		assets = append(assets, spec)
	}

	if job.TargetMode != "none" {
		allTargets, err := web.store.List(ctx)
		if err != nil {
			return nil, err
		}
		switch job.TargetMode {
		case "all":
			for _, t := range allTargets {
				if !t.Enabled {
					continue
				}
				addAsset(batchAssetSpec{
					AssetType: "target",
					AssetID:   t.ID,
					AssetName: t.Name,
					AssetHost: fmt.Sprintf("%s:%d", t.Host, t.Port),
					AssetOS:   strings.ToLower(strings.TrimSpace(t.OSType)),
				})
			}
		case "tags":
			tagSet := make(map[string]struct{}, len(job.TargetTags))
			for _, tag := range job.TargetTags {
				tagSet[strings.TrimSpace(tag)] = struct{}{}
			}
			for _, t := range allTargets {
				if !t.Enabled {
					continue
				}
				matched := false
				for _, tag := range t.Tags {
					if _, ok := tagSet[strings.TrimSpace(tag)]; ok {
						matched = true
						break
					}
				}
				if matched {
					addAsset(batchAssetSpec{
						AssetType: "target",
						AssetID:   t.ID,
						AssetName: t.Name,
						AssetHost: fmt.Sprintf("%s:%d", t.Host, t.Port),
						AssetOS:   strings.ToLower(strings.TrimSpace(t.OSType)),
					})
				}
			}
		case "ids":
			byID := make(map[string]Target, len(allTargets))
			for _, t := range allTargets {
				byID[t.ID] = t
			}
			for _, id := range job.TargetIDs {
				t, ok := byID[id]
				if !ok {
					continue
				}
				preErr := ""
				if !t.Enabled {
					preErr = "目标服务器已禁用"
				}
				addAsset(batchAssetSpec{
					AssetType: "target",
					AssetID:   t.ID,
					AssetName: t.Name,
					AssetHost: fmt.Sprintf("%s:%d", t.Host, t.Port),
					AssetOS:   strings.ToLower(strings.TrimSpace(t.OSType)),
					PreError:  preErr,
				})
			}
		}
	}

	if job.TunnelMode != "none" {
		allTunnels, err := web.store.ListTunnels(ctx)
		if err != nil {
			return nil, err
		}
		switch job.TunnelMode {
		case "all":
			for _, tun := range allTunnels {
				if !tun.Enabled || !tun.Online {
					continue
				}
				osKind := strings.ToLower(strings.TrimSpace(tun.OSType))
				if osKind == "" {
					osKind = strings.ToLower(strings.TrimSpace(tun.OS))
				}
				addAsset(batchAssetSpec{
					AssetType: "tunnel",
					AssetID:   tun.ID,
					AssetName: tun.Name,
					AssetHost: defaultIfEmpty(tun.RemoteAddr, TunnelAgentSSHHost),
					AssetOS:   osKind,
				})
			}
		case "ids":
			byID := make(map[string]Tunnel, len(allTunnels))
			for _, tun := range allTunnels {
				byID[tun.ID] = tun
			}
			for _, id := range job.TunnelIDs {
				tun, ok := byID[id]
				if !ok {
					continue
				}
				osKind := strings.ToLower(strings.TrimSpace(tun.OSType))
				if osKind == "" {
					osKind = strings.ToLower(strings.TrimSpace(tun.OS))
				}
				preErr := ""
				if !tun.Enabled {
					preErr = "反连通道已禁用"
				} else if !tun.Online {
					preErr = "反连通道离线"
				}
				addAsset(batchAssetSpec{
					AssetType: "tunnel",
					AssetID:   tun.ID,
					AssetName: tun.Name,
					AssetHost: defaultIfEmpty(tun.RemoteAddr, TunnelAgentSSHHost),
					AssetOS:   osKind,
					PreError:  preErr,
				})
			}
		}
	}

	return assets, nil
}

// StartBatchJobRun starts executing a batch job asynchronously and immediately returns the running BatchRun record.
func (web *Web) StartBatchJobRun(ctx context.Context, job BatchJob, triggerType, triggeredBy string) (BatchRun, error) {
	if web.store.MasterPasswordStatus().Locked {
		return BatchRun{}, ErrMasterLocked
	}
	mgr := web.store.batchExecManager(web.ctx)
	mgr.mu.Lock()
	if mgr.closed {
		mgr.mu.Unlock()
		return BatchRun{}, fail(503, "批量执行服务正在关闭")
	}
	mgr.mu.Unlock()

	assets, err := web.resolveBatchJobAssets(ctx, job)
	if err != nil {
		return BatchRun{}, err
	}
	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339)

	if len(assets) == 0 {
		if triggerType == "manual" {
			return BatchRun{}, fail(400, "当前筛选范围下没有可执行的主机")
		}
		// Record an empty failed scheduled run for audit visibility.
		run := BatchRun{
			ID:             uuid.NewString(),
			JobID:          job.ID,
			JobName:        job.Name,
			ScriptType:     job.ScriptType,
			ScriptContent:  job.ScriptContent,
			TriggerType:    triggerType,
			TriggeredBy:    triggeredBy,
			Status:         "failed",
			TotalCount:     0,
			TimeoutSeconds: job.TimeoutSeconds,
			MaxConcurrency: job.MaxConcurrency,
			Summary:        "无可执行主机",
			StartedAt:      nowStr,
			FinishedAt:     nowStr,
		}
		_ = web.store.createBatchRun(ctx, run, nil)
		_ = web.store.updateBatchJobRunState(ctx, job.ID, run.ID, run.Status, nowStr, "", false)
		return run, nil
	}

	runID := uuid.NewString()
	items := make([]BatchRunItem, 0, len(assets))
	activeItems := make(map[string]*activeBatchItem, len(assets))
	itemOrder := make([]string, 0, len(assets))
	for _, spec := range assets {
		itemID := uuid.NewString()
		item := BatchRunItem{
			ID:        itemID,
			RunID:     runID,
			AssetType: spec.AssetType,
			AssetID:   spec.AssetID,
			AssetName: spec.AssetName,
			AssetHost: spec.AssetHost,
			AssetOS:   spec.AssetOS,
			Status:    "pending",
		}
		items = append(items, item)
		activeItems[itemID] = &activeBatchItem{
			status:  "pending",
			assetOS: spec.AssetOS,
		}
		itemOrder = append(itemOrder, itemID)
	}

	run := BatchRun{
		ID:             runID,
		JobID:          job.ID,
		JobName:        job.Name,
		ScriptType:     job.ScriptType,
		ScriptContent:  job.ScriptContent,
		TriggerType:    triggerType,
		TriggeredBy:    triggeredBy,
		Status:         "running",
		TotalCount:     len(items),
		PendingCount:   len(items),
		TimeoutSeconds: job.TimeoutSeconds,
		MaxConcurrency: job.MaxConcurrency,
		StartedAt:      nowStr,
		Items:          items,
	}

	if err := web.store.createBatchRun(ctx, run, items); err != nil {
		return BatchRun{}, err
	}
	_ = web.store.updateBatchJobRunState(ctx, job.ID, run.ID, "running", nowStr, "", false)
	web.store.logEvent(job.Name, triggeredBy, fmt.Sprintf("开始批量执行（%s，共 %d 台主机）", triggerType, len(items)))

	runCtx, runCancel := context.WithCancel(mgr.ctx)
	activeRun := &activeBatchRun{
		id:        runID,
		jobID:     job.ID,
		cancel:    runCancel,
		items:     activeItems,
		itemOrder: itemOrder,
		status:    "running",
		startedAt: now,
	}

	mgr.mu.Lock()
	if mgr.closed {
		mgr.mu.Unlock()
		runCancel()
		return BatchRun{}, fail(503, "批量执行服务正在关闭")
	}
	mgr.activeRuns[runID] = activeRun
	mgr.workers.Add(1)
	mgr.mu.Unlock()

	go func() {
		defer mgr.workers.Done()
		defer runCancel()
		web.executeBatchRun(runCtx, activeRun, run, items, assets)
	}()

	return run, nil
}

type liveOutputWriter struct {
	item *activeBatchItem
}

func (w *liveOutputWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.item.mu.Lock()
	defer w.item.mu.Unlock()
	if !w.item.truncated {
		remaining := maxBatchItemOutputBytes - len(w.item.output)
		if remaining <= 0 {
			w.item.truncated = true
			w.item.output += "\n[输出已超过 256 KB 上限，后续内容已截断]\n"
		} else if len(p) <= remaining {
			w.item.output += string(p)
		} else {
			w.item.output += string(p[:remaining]) + "\n[输出已超过 256 KB 上限，后续内容已截断]\n"
			w.item.truncated = true
		}
	}
	return len(p), nil
}

func (web *Web) executeBatchRun(runCtx context.Context, active *activeBatchRun, run BatchRun, items []BatchRunItem, specs []batchAssetSpec) {
	mgr := web.store.batchExecManager(web.ctx)
	defer func() {
		mgr.mu.Lock()
		delete(mgr.activeRuns, run.ID)
		mgr.mu.Unlock()
	}()

	concurrency := run.MaxConcurrency
	if concurrency < 1 {
		concurrency = defaultBatchConcurrency
	}
	if concurrency > len(items) {
		concurrency = len(items)
	}

	idxCh := make(chan int, len(items))
	for i := range items {
		idxCh <- i
	}
	close(idxCh)

	var progressMu sync.Mutex
	flushProgress := func() {
		progressMu.Lock()
		defer progressMu.Unlock()
		counts := active.snapshotCounts()
		run.PendingCount = counts.pending
		run.RunningCount = counts.running
		run.SuccessCount = counts.success
		run.FailedCount = counts.failed
		run.CanceledCount = counts.canceled
		_ = web.store.updateBatchRunCounts(context.Background(), run)
	}

	var wg sync.WaitGroup
	for w := 0; w < concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range idxCh {
				item := items[idx]
				spec := specs[idx]
				live := active.items[item.ID]
				web.executeBatchItem(runCtx, run, &item, spec, live)
				_ = web.store.updateBatchRunItem(context.Background(), item)
				flushProgress()
			}
		}()
	}
	wg.Wait()

	counts := active.snapshotCounts()
	finishedAt := time.Now().UTC().Format(time.RFC3339)
	finalStatus := "completed"
	switch {
	case counts.canceled > 0:
		finalStatus = "canceled"
	case counts.failed == 0 && counts.success > 0:
		finalStatus = "completed"
	case counts.success > 0 && counts.failed > 0:
		finalStatus = "partial"
	default:
		finalStatus = "failed"
	}

	run.Status = finalStatus
	run.PendingCount = 0
	run.RunningCount = 0
	run.SuccessCount = counts.success
	run.FailedCount = counts.failed
	run.CanceledCount = counts.canceled
	run.Summary = formatBatchSummary(run.TotalCount, counts.success, counts.failed, counts.canceled)
	run.FinishedAt = finishedAt

	active.mu.Lock()
	active.status = finalStatus
	active.mu.Unlock()

	_ = web.store.updateBatchRunCounts(context.Background(), run)
	_ = web.store.updateBatchJobRunState(context.Background(), run.JobID, run.ID, finalStatus, "", "", false)
	web.store.pruneOldBatchRuns(context.Background(), 200)
	web.store.logEvent(run.JobName, run.TriggeredBy, fmt.Sprintf("批量执行完成：%s", run.Summary))
}

func (web *Web) executeBatchItem(runCtx context.Context, run BatchRun, item *BatchRunItem, spec batchAssetSpec, live *activeBatchItem) {
	if runCtx.Err() != nil {
		now := time.Now().UTC()
		live.mu.Lock()
		live.status = "canceled"
		live.errorMessage = "已手动中止"
		live.finishedAt = now
		live.mu.Unlock()
		item.Status = "canceled"
		item.ErrorMessage = "已手动中止"
		item.FinishedAt = now.Format(time.RFC3339)
		return
	}

	startedAt := time.Now().UTC()
	live.mu.Lock()
	live.status = "running"
	live.startedAt = startedAt
	live.mu.Unlock()
	item.Status = "running"
	item.StartedAt = startedAt.Format(time.RFC3339)
	_ = web.store.updateBatchRunItem(context.Background(), *item)

	finish := func(status string, exitCode *int, errMsg string) {
		endedAt := time.Now().UTC()
		durMS := endedAt.Sub(startedAt).Milliseconds()
		if durMS < 0 {
			durMS = 0
		}
		live.mu.Lock()
		live.status = status
		live.exitCode = exitCode
		live.errorMessage = errMsg
		live.finishedAt = endedAt
		live.durationMS = durMS
		output := live.output
		assetOS := live.assetOS
		live.mu.Unlock()

		item.AssetOS = assetOS
		item.Status = status
		item.ExitCode = exitCode
		item.Output = output
		item.ErrorMessage = errMsg
		item.DurationMS = durMS
		item.FinishedAt = endedAt.Format(time.RFC3339)
	}

	if spec.PreError != "" {
		finish("failed", nil, spec.PreError)
		return
	}

	timeout := time.Duration(run.TimeoutSeconds) * time.Second
	if timeout < time.Duration(minBatchTimeoutSec)*time.Second {
		timeout = time.Duration(defaultBatchTimeoutSec) * time.Second
	}
	itemCtx, itemCancel := context.WithTimeout(runCtx, timeout)
	defer itemCancel()

	client, isWin, _, _, err := web.dialSecurityAssetSSH(itemCtx, spec.AssetType, spec.AssetID)
	if err != nil {
		if errors.Is(runCtx.Err(), context.Canceled) {
			finish("canceled", nil, "已手动中止")
			return
		}
		if errors.Is(itemCtx.Err(), context.DeadlineExceeded) {
			finish("timeout", nil, fmt.Sprintf("连接或执行超时（超过 %d 秒）", run.TimeoutSeconds))
			return
		}
		finish("failed", nil, err.Error())
		return
	}
	defer client.Close()

	osLabel := "linux"
	if isWin {
		osLabel = "windows"
	}
	live.mu.Lock()
	live.assetOS = osLabel
	live.mu.Unlock()

	cmdStr, err := buildBatchExecCommand(run.ScriptType, isWin)
	if err != nil {
		finish("failed", nil, err.Error())
		return
	}

	sess, err := client.NewSession()
	if err != nil {
		if errors.Is(runCtx.Err(), context.Canceled) {
			finish("canceled", nil, "已手动中止")
			return
		}
		finish("failed", nil, fmt.Sprintf("创建 SSH 会话失败：%v", err))
		return
	}
	defer sess.Close()

	stop := context.AfterFunc(itemCtx, func() {
		_ = sess.Close()
		_ = client.Close()
	})
	defer stop()

	stdinScript := strings.ReplaceAll(run.ScriptContent, "\r\n", "\n")
	if !strings.HasSuffix(stdinScript, "\n") {
		stdinScript += "\n"
	}
	writer := &liveOutputWriter{item: live}
	sess.Stdin = strings.NewReader(stdinScript)
	sess.Stdout = writer
	sess.Stderr = writer

	execErr := sess.Run(cmdStr)
	if execErr == nil {
		zero := 0
		finish("success", &zero, "")
		return
	}
	if errors.Is(runCtx.Err(), context.Canceled) {
		finish("canceled", nil, "已手动中止")
		return
	}
	if errors.Is(itemCtx.Err(), context.DeadlineExceeded) {
		finish("timeout", nil, fmt.Sprintf("执行超时（超过 %d 秒）", run.TimeoutSeconds))
		return
	}
	var exitErr *ssh.ExitError
	if errors.As(execErr, &exitErr) {
		code := exitErr.ExitStatus()
		finish("failed", &code, fmt.Sprintf("进程退出码 %d", code))
		return
	}
	finish("failed", nil, execErr.Error())
}

type batchRunCounts struct {
	pending  int
	running  int
	success  int
	failed   int
	canceled int
}

func (a *activeBatchRun) snapshotCounts() batchRunCounts {
	var c batchRunCounts
	for _, id := range a.itemOrder {
		it := a.items[id]
		if it == nil {
			continue
		}
		it.mu.Lock()
		st := it.status
		it.mu.Unlock()
		switch st {
		case "pending":
			c.pending++
		case "running":
			c.running++
		case "success":
			c.success++
		case "failed", "timeout":
			c.failed++
		case "canceled":
			c.canceled++
		}
	}
	return c
}

func (web *Web) overlayLiveBatchRun(run *BatchRun) {
	if run == nil {
		return
	}
	mgr := web.store.batchExecManager(web.ctx)
	mgr.mu.Lock()
	active := mgr.activeRuns[run.ID]
	mgr.mu.Unlock()
	if active == nil {
		return
	}
	counts := active.snapshotCounts()
	run.PendingCount = counts.pending
	run.RunningCount = counts.running
	run.SuccessCount = counts.success
	run.FailedCount = counts.failed
	run.CanceledCount = counts.canceled
	now := time.Now().UTC()
	for i := range run.Items {
		live := active.items[run.Items[i].ID]
		if live == nil {
			continue
		}
		live.mu.Lock()
		run.Items[i].Status = live.status
		if live.assetOS != "" {
			run.Items[i].AssetOS = live.assetOS
		}
		run.Items[i].ExitCode = live.exitCode
		run.Items[i].Output = live.output
		run.Items[i].ErrorMessage = live.errorMessage
		if !live.startedAt.IsZero() {
			run.Items[i].StartedAt = live.startedAt.Format(time.RFC3339)
			if !live.finishedAt.IsZero() {
				run.Items[i].FinishedAt = live.finishedAt.Format(time.RFC3339)
				run.Items[i].DurationMS = live.durationMS
			} else {
				run.Items[i].DurationMS = now.Sub(live.startedAt).Milliseconds()
			}
		}
		live.mu.Unlock()
	}
}

func (web *Web) CancelBatchRun(ctx context.Context, runID, actor string) (BatchRun, error) {
	run, err := web.store.GetBatchRun(ctx, runID)
	if err != nil {
		return BatchRun{}, err
	}
	if run.Status != "running" {
		return BatchRun{}, fail(409, "该执行记录已结束，无需中止")
	}
	mgr := web.store.batchExecManager(web.ctx)
	mgr.mu.Lock()
	active := mgr.activeRuns[run.ID]
	mgr.mu.Unlock()
	if active == nil {
		return run, nil
	}
	active.mu.Lock()
	active.canceledBy = actor
	cancelFn := active.cancel
	active.mu.Unlock()
	if cancelFn != nil {
		cancelFn()
	}
	web.store.logEvent(run.JobName, actor, "手动中止批量执行")
	web.overlayLiveBatchRun(&run)
	return run, nil
}

func (web *Web) batchExecRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/batch-exec/summary", web.administrator(web.getBatchExecSummary))
	mux.HandleFunc("GET /api/batch-exec/jobs", web.administrator(web.listBatchJobsPage))
	mux.HandleFunc("POST /api/batch-exec/jobs", web.administrator(web.saveBatchJob))
	mux.HandleFunc("PUT /api/batch-exec/jobs/{id}", web.administrator(web.saveBatchJob))
	mux.HandleFunc("PATCH /api/batch-exec/jobs/{id}/enabled", web.administrator(web.toggleBatchJobEnabled))
	mux.HandleFunc("DELETE /api/batch-exec/jobs/{id}", web.administrator(web.deleteBatchJob))
	mux.HandleFunc("POST /api/batch-exec/jobs/{id}/run", web.administrator(web.runBatchJobNow))
	mux.HandleFunc("POST /api/batch-exec/cron-preview", web.administrator(web.previewBatchCron))
	mux.HandleFunc("GET /api/batch-exec/runs", web.administrator(web.listBatchRunsPage))
	mux.HandleFunc("GET /api/batch-exec/runs/{id}", web.administrator(web.getBatchRunDetail))
	mux.HandleFunc("POST /api/batch-exec/runs/{id}/cancel", web.administrator(web.cancelBatchRunHandler))
	mux.HandleFunc("DELETE /api/batch-exec/runs/{id}", web.administrator(web.deleteBatchRunHandler))
}

func (web *Web) getBatchExecSummary(w http.ResponseWriter, r *http.Request) {
	sum, err := web.store.GetBatchExecSummary(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, sum)
}

func (web *Web) listBatchJobsPage(w http.ResponseWriter, r *http.Request) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	args := []any{}
	from := "FROM batch_jobs WHERE 1=1"
	if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q"))); q != "" {
		from += ` AND instr(gateway_lower(name || ' ' || description || ' ' || script_content || ' ' || target_tags), ?) > 0`
		args = append(args, q)
	}
	if st := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("script_type"))); st != "" {
		from += ` AND script_type = ?`
		args = append(args, st)
	}
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("repeat"))) {
	case "repeat", "1", "true":
		from += ` AND repeat_enabled = 1`
	case "once", "0", "false":
		from += ` AND repeat_enabled = 0`
	}
	sqlPage(w, r, web.store, p, from, batchJobSelectCols, "updated_at DESC, id ASC", args, func(rows *sql.Rows) (BatchJob, error) {
		return scanBatchJob(rows)
	})
}

func (web *Web) saveBatchJob(w http.ResponseWriter, r *http.Request) {
	var in BatchJobInput
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	if pathID := strings.TrimSpace(r.PathValue("id")); pathID != "" {
		in.ID = pathID
	}
	job, err := web.store.SaveBatchJob(r.Context(), in)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, job)
}

func (web *Web) toggleBatchJobEnabled(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	job, err := web.store.SetBatchJobEnabled(r.Context(), r.PathValue("id"), body.Enabled)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, job)
}

func (web *Web) deleteBatchJob(w http.ResponseWriter, r *http.Request) {
	if err := web.store.DeleteBatchJob(r.Context(), r.PathValue("id")); err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func (web *Web) runBatchJobNow(w http.ResponseWriter, r *http.Request) {
	job, err := web.store.GetBatchJob(r.Context(), r.PathValue("id"))
	if err != nil {
		machineFailure(w, err)
		return
	}
	actor := defaultIfEmpty(sourceIP(r), "ssh-admin")
	run, err := web.StartBatchJobRun(r.Context(), job, "manual", actor)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, run)
}

func (web *Web) previewBatchCron(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CronExpr string `json:"cron_expr"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	nextRuns, err := previewCronSchedule(body.CronExpr, time.Now(), 3)
	if err != nil {
		apiError(w, 400, err.Error())
		return
	}
	jsonResponse(w, 200, map[string]any{"next_runs": nextRuns})
}

func (web *Web) listBatchRunsPage(w http.ResponseWriter, r *http.Request) {
	p, ok := readPage(w, r)
	if !ok {
		return
	}
	args := []any{}
	from := "FROM batch_runs WHERE 1=1"
	if jobID := strings.TrimSpace(r.URL.Query().Get("job_id")); jobID != "" {
		from += ` AND job_id = ?`
		args = append(args, jobID)
	}
	if status := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("status"))); status != "" {
		from += ` AND status = ?`
		args = append(args, status)
	}
	if q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q"))); q != "" {
		from += ` AND instr(gateway_lower(job_name || ' ' || summary || ' ' || triggered_by), ?) > 0`
		args = append(args, q)
	}
	sqlPage(w, r, web.store, p, from, batchRunSelectCols, "started_at DESC, id DESC", args, func(rows *sql.Rows) (BatchRun, error) {
		run, err := scanBatchRunSummary(rows)
		if err == nil && run.Status == "running" {
			web.overlayLiveBatchRun(&run)
		}
		return run, err
	})
}

func (web *Web) getBatchRunDetail(w http.ResponseWriter, r *http.Request) {
	run, err := web.store.GetBatchRun(r.Context(), r.PathValue("id"))
	if err != nil {
		machineFailure(w, err)
		return
	}
	if run.Status == "running" {
		web.overlayLiveBatchRun(&run)
	}
	jsonResponse(w, 200, run)
}

func (web *Web) cancelBatchRunHandler(w http.ResponseWriter, r *http.Request) {
	actor := defaultIfEmpty(sourceIP(r), "ssh-admin")
	run, err := web.CancelBatchRun(r.Context(), r.PathValue("id"), actor)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, run)
}

func (web *Web) deleteBatchRunHandler(w http.ResponseWriter, r *http.Request) {
	if err := web.store.DeleteBatchRun(r.Context(), r.PathValue("id")); err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]bool{"ok": true})
}
