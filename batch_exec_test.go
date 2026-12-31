package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

type batchMockSSHRecord struct {
	Command string
	Stdin   string
}

type batchMockSSHServer struct {
	host        string
	port        int
	fingerprint string
	mu          sync.Mutex
	records     []batchMockSSHRecord
	closeFn     func()
}

func startBatchMockSSHServer(
	t *testing.T,
	serverVersion string,
	handler func(ctx context.Context, command, stdin string, out io.Writer) int,
) *batchMockSSHServer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	cfg := &ssh.ServerConfig{
		ServerVersion: serverVersion,
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) == "batch-secret" {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("bad password")
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	srv := &batchMockSSHServer{
		host:        "127.0.0.1",
		port:        ln.Addr().(*net.TCPAddr).Port,
		fingerprint: ssh.FingerprintSHA256(signer.PublicKey()),
		closeFn: func() {
			cancel()
			_ = ln.Close()
		},
	}
	t.Cleanup(srv.closeFn)

	go func() {
		for {
			rawConn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				sshConn, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				defer sshConn.Close()
				go ssh.DiscardRequests(reqs)
				for newChan := range chans {
					if newChan.ChannelType() != "session" {
						_ = newChan.Reject(ssh.UnknownChannelType, "unknown")
						continue
					}
					ch, requests, err := newChan.Accept()
					if err != nil {
						continue
					}
					go func(channel ssh.Channel, in <-chan *ssh.Request) {
						defer channel.Close()
						for req := range in {
							if req.Type != "exec" {
								if req.WantReply {
									_ = req.Reply(false, nil)
								}
								continue
							}
							var payload struct{ Command string }
							_ = ssh.Unmarshal(req.Payload, &payload)
							if req.WantReply {
								_ = req.Reply(true, nil)
							}
							stdinBytes, _ := io.ReadAll(channel)
							srv.mu.Lock()
							srv.records = append(srv.records, batchMockSSHRecord{
								Command: payload.Command,
								Stdin:   string(stdinBytes),
							})
							srv.mu.Unlock()

							execCtx, execCancel := context.WithCancel(ctx)
							code := handler(execCtx, payload.Command, string(stdinBytes), channel)
							execCancel()

							var statusPayload [4]byte
							binary.BigEndian.PutUint32(statusPayload[:], uint32(code))
							_, _ = channel.SendRequest("exit-status", false, statusPayload[:])
							_ = channel.CloseWrite()
							return
						}
					}(ch, requests)
				}
			}(rawConn)
		}
	}()
	return srv
}

func (s *batchMockSSHServer) Records() []batchMockSSHRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]batchMockSSHRecord, len(s.records))
	copy(out, s.records)
	return out
}

func addBatchTestTarget(t *testing.T, store *Store, name, osType string, tags []string, srv *batchMockSSHServer, enabled bool) Target {
	t.Helper()
	res, err := store.PutTarget(context.Background(), PutInput{
		Target: Target{
			Name:            name,
			Host:            srv.host,
			Port:            srv.port,
			User:            "ops",
			AuthType:        "password",
			HostFingerprint: srv.fingerprint,
			Tags:            tags,
			Enabled:         enabled,
			OSType:          osType,
			AllowedSources:  []string{"127.0.0.1/32"},
			SourceMode:      "custom",
		},
		TargetPassword: "batch-secret",
	})
	if err != nil {
		t.Fatalf("add target %s: %v", name, err)
	}
	got, err := store.Get(context.Background(), res.ID)
	if err != nil {
		t.Fatalf("get target %s: %v", name, err)
	}
	return got
}

func waitForBatchRunDone(t *testing.T, f *webFixture, runID string, timeout time.Duration) BatchRun {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res := f.request(t, "GET", "/api/batch-exec/runs/"+runID, nil, nil)
		if res.StatusCode != 200 {
			b, _ := io.ReadAll(res.Body)
			t.Fatalf("get run %s failed %d: %s", runID, res.StatusCode, b)
		}
		var run BatchRun
		if err := json.NewDecoder(res.Body).Decode(&run); err != nil {
			t.Fatalf("decode run: %v", err)
		}
		if run.Status != "running" {
			return run
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for batch run %s to finish", runID)
	return BatchRun{}
}

func TestBatchExecCronParser(t *testing.T) {
	base := time.Date(2026, 3, 15, 10, 20, 30, 0, time.UTC)

	cases := []struct {
		expr string
		want time.Time
	}{
		{"*/15 * * * *", time.Date(2026, 3, 15, 10, 30, 0, 0, time.UTC)},
		{"0 2 * * *", time.Date(2026, 3, 16, 2, 0, 0, 0, time.UTC)},
		{"30 10 * * 0", time.Date(2026, 3, 15, 10, 30, 0, 0, time.UTC)}, // 2026-03-15 is Sunday (0)
		{"30 10 * * 7", time.Date(2026, 3, 15, 10, 30, 0, 0, time.UTC)}, // 7 == Sunday
		{"0 0 1 1 *", time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)},
		{"@hourly", time.Date(2026, 3, 15, 11, 0, 0, 0, time.UTC)},
		{"@daily", time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC)},
		{"@weekly", time.Date(2026, 3, 22, 0, 0, 0, 0, time.UTC)},
		{"@monthly", time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)},
	}
	for _, tc := range cases {
		got, err := nextCronTime(tc.expr, base)
		if err != nil {
			t.Fatalf("nextCronTime(%q) error: %v", tc.expr, err)
		}
		if !got.Equal(tc.want) {
			t.Fatalf("nextCronTime(%q) = %s, want %s", tc.expr, got.Format(time.RFC3339), tc.want.Format(time.RFC3339))
		}
	}

	invalid := []string{"", "* * *", "60 * * * *", "* 24 * * *", "* * 0 * *", "*/0 * * * *", "10-5 * * * *"}
	for _, expr := range invalid {
		if _, err := parseCronSpec(expr); err == nil {
			t.Fatalf("expected parseCronSpec(%q) to fail", expr)
		}
	}

	preview, err := previewCronSchedule("0 * * * *", base, 3)
	if err != nil || len(preview) != 3 {
		t.Fatalf("previewCronSchedule failed: err=%v preview=%v", err, preview)
	}
}

func TestBatchExecAuthAndCRUD(t *testing.T) {
	f := newWebFixture(t)

	// Unauthenticated gets 401
	res := f.request(t, "GET", "/api/batch-exec/jobs", nil, nil)
	if res.StatusCode != 401 {
		t.Fatalf("expected 401 unauthenticated, got %d", res.StatusCode)
	}

	// Non-admin user gets 403
	_, err := f.store.saveAccount(context.Background(), "", accountInput{
		Username: "operator",
		Password: "operator-password-123",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("create non-admin: %v", err)
	}
	loginRes := f.request(t, "POST", "/api/login", map[string]string{
		"username": "operator",
		"password": "operator-password-123",
	}, nil)
	if loginRes.StatusCode != 200 {
		t.Fatalf("operator login failed: %d", loginRes.StatusCode)
	}
	f.cookie = loginRes.Cookies()[0]
	for _, ep := range []struct{ method, path string }{
		{"GET", "/api/batch-exec/jobs"},
		{"GET", "/api/batch-exec/runs"},
		{"GET", "/api/batch-exec/summary"},
		{"POST", "/api/batch-exec/jobs"},
	} {
		r := f.request(t, ep.method, ep.path, map[string]any{}, nil)
		if r.StatusCode != 403 {
			t.Fatalf("expected 403 for non-admin on %s %s, got %d", ep.method, ep.path, r.StatusCode)
		}
	}

	// Switch to admin
	f.cookie = nil
	f.login(t)

	// Validation: empty script or no targets rejected
	badRes := f.request(t, "POST", "/api/batch-exec/jobs", BatchJobInput{
		Name:          "Invalid",
		ScriptType:    "sh",
		ScriptContent: "echo hi",
		TargetMode:    "none",
		TunnelMode:    "none",
	}, nil)
	if badRes.StatusCode != 400 {
		t.Fatalf("expected 400 for empty targets, got %d", badRes.StatusCode)
	}

	// Create repeating cron job
	createRes := f.request(t, "POST", "/api/batch-exec/jobs", BatchJobInput{
		Name:           "Nightly Health Check",
		Description:    "Collect uptime and disk usage",
		ScriptType:     "sh",
		ScriptContent:  "uptime\ndf -h /",
		TargetMode:     "tags",
		TargetTags:     []string{"prod"},
		TunnelMode:     "none",
		RepeatEnabled:  true,
		ScheduleKind:   "cron",
		CronExpr:       "0 2 * * *",
		TimeoutSeconds: 45,
		MaxConcurrency: 4,
	}, nil)
	if createRes.StatusCode != 200 {
		b, _ := io.ReadAll(createRes.Body)
		t.Fatalf("create job failed %d: %s", createRes.StatusCode, b)
	}
	var job BatchJob
	if err := json.NewDecoder(createRes.Body).Decode(&job); err != nil {
		t.Fatalf("decode job: %v", err)
	}
	if job.ID == "" || job.NextRunAt == "" || !job.RepeatEnabled || !job.Enabled {
		t.Fatalf("unexpected created job: %+v", job)
	}

	// Cron preview endpoint
	prevRes := f.request(t, "POST", "/api/batch-exec/cron-preview", map[string]string{"cron_expr": "*/30 * * * *"}, nil)
	if prevRes.StatusCode != 200 {
		t.Fatalf("cron-preview failed: %d", prevRes.StatusCode)
	}
	var prevOut struct {
		NextRuns []string `json:"next_runs"`
	}
	_ = json.NewDecoder(prevRes.Body).Decode(&prevOut)
	if len(prevOut.NextRuns) != 3 {
		t.Fatalf("expected 3 preview timestamps, got %+v", prevOut.NextRuns)
	}

	// Toggle disabled -> next_run_at cleared
	togRes := f.request(t, "PATCH", "/api/batch-exec/jobs/"+job.ID+"/enabled", map[string]bool{"enabled": false}, nil)
	if togRes.StatusCode != 200 {
		t.Fatalf("toggle enabled failed: %d", togRes.StatusCode)
	}
	var toggled BatchJob
	_ = json.NewDecoder(togRes.Body).Decode(&toggled)
	if toggled.Enabled || toggled.NextRunAt != "" {
		t.Fatalf("expected disabled job with empty next_run_at, got %+v", toggled)
	}

	// Update job
	en := true
	updRes := f.request(t, "PUT", "/api/batch-exec/jobs/"+job.ID, BatchJobInput{
		Name:           "Updated Job",
		ScriptType:     "python",
		ScriptContent:  "print('ok')",
		TargetMode:     "all",
		TunnelMode:     "none",
		RepeatEnabled:  true,
		ScheduleKind:   "interval",
		IntervalValue:  15,
		IntervalUnit:   "minute",
		TimeoutSeconds: 30,
		MaxConcurrency: 2,
		Enabled:        &en,
	}, nil)
	if updRes.StatusCode != 200 {
		b, _ := io.ReadAll(updRes.Body)
		t.Fatalf("update job failed %d: %s", updRes.StatusCode, b)
	}
	var updated BatchJob
	_ = json.NewDecoder(updRes.Body).Decode(&updated)
	if updated.Name != "Updated Job" || updated.ScriptType != "python" || updated.NextRunAt == "" {
		t.Fatalf("unexpected updated job: %+v", updated)
	}

	// List jobs page
	listRes := f.request(t, "GET", "/api/batch-exec/jobs?q=Updated", nil, nil)
	if listRes.StatusCode != 200 {
		t.Fatalf("list jobs failed: %d", listRes.StatusCode)
	}
	var listPage pageResult[BatchJob]
	_ = json.NewDecoder(listRes.Body).Decode(&listPage)
	if listPage.Total != 1 || len(listPage.Items) != 1 || listPage.Items[0].ID != job.ID {
		t.Fatalf("unexpected list page: %+v", listPage)
	}

	// Delete job
	delRes := f.request(t, "DELETE", "/api/batch-exec/jobs/"+job.ID, nil, nil)
	if delRes.StatusCode != 200 {
		t.Fatalf("delete job failed: %d", delRes.StatusCode)
	}
}

func TestBatchExecMultiHostShPythonWindowsAndCancel(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	linuxOK := startBatchMockSSHServer(t, "SSH-2.0-OpenSSH_9.6p1 Ubuntu", func(ctx context.Context, cmd, stdin string, out io.Writer) int {
		_, _ = fmt.Fprintf(out, "LINUX_OK cmd=%s stdin=%s", cmd, strings.TrimSpace(stdin))
		return 0
	})
	linuxFail := startBatchMockSSHServer(t, "SSH-2.0-OpenSSH_9.6p1 Debian", func(ctx context.Context, cmd, stdin string, out io.Writer) int {
		_, _ = fmt.Fprint(out, "disk check failed\n")
		return 2
	})
	winHost := startBatchMockSSHServer(t, "SSH-2.0-OpenSSH_for_Windows_9.5", func(ctx context.Context, cmd, stdin string, out io.Writer) int {
		_, _ = fmt.Fprintf(out, "WIN_OK cmd_prefix=%s stdin=%s", strings.SplitN(cmd, " ", 2)[0], strings.TrimSpace(stdin))
		return 0
	})

	tLinux1 := addBatchTestTarget(t, f.store, "web-01", "linux", []string{"prod", "web"}, linuxOK, true)
	tLinux2 := addBatchTestTarget(t, f.store, "web-02", "linux", []string{"prod", "web"}, linuxFail, true)
	tWin := addBatchTestTarget(t, f.store, "win-01", "windows", []string{"win"}, winHost, true)
	_ = tLinux1
	_ = tLinux2

	// 1. Tag-based SH execution across Linux targets (1 success, 1 exit code 2 -> partial)
	createSh := f.request(t, "POST", "/api/batch-exec/jobs", BatchJobInput{
		Name:           "Check Prod",
		ScriptType:     "sh",
		ScriptContent:  "echo hello-prod",
		TargetMode:     "tags",
		TargetTags:     []string{"prod"},
		TunnelMode:     "none",
		RepeatEnabled:  false,
		TimeoutSeconds: 20,
		MaxConcurrency: 2,
	}, nil)
	if createSh.StatusCode != 200 {
		b, _ := io.ReadAll(createSh.Body)
		t.Fatalf("create sh job failed %d: %s", createSh.StatusCode, b)
	}
	var shJob BatchJob
	_ = json.NewDecoder(createSh.Body).Decode(&shJob)

	runRes := f.request(t, "POST", "/api/batch-exec/jobs/"+shJob.ID+"/run", map[string]any{}, nil)
	if runRes.StatusCode != 200 {
		b, _ := io.ReadAll(runRes.Body)
		t.Fatalf("run sh job failed %d: %s", runRes.StatusCode, b)
	}
	var startedRun BatchRun
	_ = json.NewDecoder(runRes.Body).Decode(&startedRun)

	doneRun := waitForBatchRunDone(t, f, startedRun.ID, 10*time.Second)
	if doneRun.Status != "partial" || doneRun.TotalCount != 2 || doneRun.SuccessCount != 1 || doneRun.FailedCount != 1 {
		t.Fatalf("expected partial 1/2 run, got %+v", doneRun)
	}
	var foundOK, foundFail bool
	for _, it := range doneRun.Items {
		if it.AssetName == "web-01" {
			foundOK = true
			if it.Status != "success" || it.ExitCode == nil || *it.ExitCode != 0 || !strings.Contains(it.Output, "LINUX_OK") || !strings.Contains(it.Output, "echo hello-prod") {
				t.Fatalf("unexpected web-01 item: %+v", it)
			}
		}
		if it.AssetName == "web-02" {
			foundFail = true
			if it.Status != "failed" || it.ExitCode == nil || *it.ExitCode != 2 || !strings.Contains(it.Output, "disk check failed") {
				t.Fatalf("unexpected web-02 item: %+v", it)
			}
		}
	}
	if !foundOK || !foundFail {
		t.Fatalf("missing expected items: %+v", doneRun.Items)
	}

	// 2. Python script across BOTH Linux and Windows targets!
	createPy := f.request(t, "POST", "/api/batch-exec/jobs", BatchJobInput{
		Name:           "Cross-OS Python",
		ScriptType:     "python",
		ScriptContent:  "import platform; print(platform.system())",
		TargetMode:     "ids",
		TargetIDs:      []string{tLinux1.ID, tWin.ID},
		TunnelMode:     "none",
		RepeatEnabled:  false,
		TimeoutSeconds: 20,
		MaxConcurrency: 2,
	}, nil)
	var pyJob BatchJob
	_ = json.NewDecoder(createPy.Body).Decode(&pyJob)
	pyRunRes := f.request(t, "POST", "/api/batch-exec/jobs/"+pyJob.ID+"/run", map[string]any{}, nil)
	var pyStarted BatchRun
	_ = json.NewDecoder(pyRunRes.Body).Decode(&pyStarted)
	pyDone := waitForBatchRunDone(t, f, pyStarted.ID, 10*time.Second)
	if pyDone.Status != "completed" || pyDone.SuccessCount != 2 {
		t.Fatalf("expected completed python cross-os run, got %+v", pyDone)
	}
	winRecs := winHost.Records()
	if len(winRecs) != 1 || !strings.HasPrefix(winRecs[0].Command, "powershell -NoProfile -NonInteractive -EncodedCommand ") || !strings.Contains(winRecs[0].Stdin, "platform.system()") {
		t.Fatalf("unexpected windows python exec record: %+v", winRecs)
	}

	// 3. PowerShell script on Windows target, and sh script rejected cleanly on Windows target
	createPS := f.request(t, "POST", "/api/batch-exec/jobs", BatchJobInput{
		Name:           "Win PowerShell",
		ScriptType:     "powershell",
		ScriptContent:  "Write-Output 'hello-win'",
		TargetMode:     "ids",
		TargetIDs:      []string{tWin.ID},
		TunnelMode:     "none",
		RepeatEnabled:  false,
		TimeoutSeconds: 20,
		MaxConcurrency: 1,
	}, nil)
	var psJob BatchJob
	_ = json.NewDecoder(createPS.Body).Decode(&psJob)
	psRunRes := f.request(t, "POST", "/api/batch-exec/jobs/"+psJob.ID+"/run", map[string]any{}, nil)
	var psStarted BatchRun
	_ = json.NewDecoder(psRunRes.Body).Decode(&psStarted)
	psDone := waitForBatchRunDone(t, f, psStarted.ID, 10*time.Second)
	if psDone.Status != "completed" || len(psDone.Items) != 1 || psDone.Items[0].AssetOS != "windows" {
		t.Fatalf("expected windows powershell run completed, got %+v", psDone)
	}

	createShOnWin := f.request(t, "POST", "/api/batch-exec/jobs", BatchJobInput{
		Name:           "SH on Windows",
		ScriptType:     "sh",
		ScriptContent:  "uname -a",
		TargetMode:     "ids",
		TargetIDs:      []string{tWin.ID},
		TunnelMode:     "none",
		RepeatEnabled:  false,
		TimeoutSeconds: 20,
		MaxConcurrency: 1,
	}, nil)
	var shWinJob BatchJob
	_ = json.NewDecoder(createShOnWin.Body).Decode(&shWinJob)
	shWinRes := f.request(t, "POST", "/api/batch-exec/jobs/"+shWinJob.ID+"/run", map[string]any{}, nil)
	var shWinStarted BatchRun
	_ = json.NewDecoder(shWinRes.Body).Decode(&shWinStarted)
	shWinDone := waitForBatchRunDone(t, f, shWinStarted.ID, 10*time.Second)
	if shWinDone.Status != "failed" || len(shWinDone.Items) != 1 || !strings.Contains(shWinDone.Items[0].ErrorMessage, "Windows") {
		t.Fatalf("expected sh on windows to fail cleanly, got %+v", shWinDone)
	}

	// 4. Slow host cancellation test
	slowStarted := make(chan struct{}, 2)
	slowHost := startBatchMockSSHServer(t, "SSH-2.0-OpenSSH_9.6p1 Ubuntu", func(ctx context.Context, cmd, stdin string, out io.Writer) int {
		_, _ = fmt.Fprint(out, "starting slow job...\n")
		select {
		case slowStarted <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return 130
		case <-time.After(15 * time.Second):
			return 0
		}
	})
	tSlow := addBatchTestTarget(t, f.store, "slow-01", "linux", []string{"slow"}, slowHost, true)

	createSlow := f.request(t, "POST", "/api/batch-exec/jobs", BatchJobInput{
		Name:           "Slow Cancel Job",
		ScriptType:     "sh",
		ScriptContent:  "sleep 30",
		TargetMode:     "ids",
		TargetIDs:      []string{tSlow.ID},
		TunnelMode:     "none",
		RepeatEnabled:  false,
		TimeoutSeconds: 30,
		MaxConcurrency: 1,
	}, nil)
	var slowJob BatchJob
	_ = json.NewDecoder(createSlow.Body).Decode(&slowJob)
	slowRunRes := f.request(t, "POST", "/api/batch-exec/jobs/"+slowJob.ID+"/run", map[string]any{}, nil)
	var slowRun BatchRun
	_ = json.NewDecoder(slowRunRes.Body).Decode(&slowRun)

	select {
	case <-slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("slow host never started")
	}

	// Deleting a running record must return 409
	delRunning := f.request(t, "DELETE", "/api/batch-exec/runs/"+slowRun.ID, nil, nil)
	if delRunning.StatusCode != 409 {
		t.Fatalf("expected 409 deleting running run, got %d", delRunning.StatusCode)
	}

	// Cancel running job
	cancelRes := f.request(t, "POST", "/api/batch-exec/runs/"+slowRun.ID+"/cancel", map[string]any{}, nil)
	if cancelRes.StatusCode != 200 {
		b, _ := io.ReadAll(cancelRes.Body)
		t.Fatalf("cancel failed %d: %s", cancelRes.StatusCode, b)
	}
	canceledRun := waitForBatchRunDone(t, f, slowRun.ID, 5*time.Second)
	if canceledRun.Status != "canceled" || canceledRun.CanceledCount != 1 {
		t.Fatalf("expected canceled run, got %+v", canceledRun)
	}

	// Delete finished run succeeds
	delDone := f.request(t, "DELETE", "/api/batch-exec/runs/"+canceledRun.ID, nil, nil)
	if delDone.StatusCode != 200 {
		t.Fatalf("delete finished run failed: %d", delDone.StatusCode)
	}
}

func TestBatchExecSchedulerTrigger(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	host := startBatchMockSSHServer(t, "SSH-2.0-OpenSSH_9.6p1 Ubuntu", func(ctx context.Context, cmd, stdin string, out io.Writer) int {
		_, _ = fmt.Fprint(out, "scheduled-ok\n")
		return 0
	})
	addBatchTestTarget(t, f.store, "sched-01", "linux", []string{"auto"}, host, true)

	job, err := f.store.SaveBatchJob(context.Background(), BatchJobInput{
		Name:           "Every 5 Min",
		ScriptType:     "sh",
		ScriptContent:  "echo scheduled",
		TargetMode:     "tags",
		TargetTags:     []string{"auto"},
		TunnelMode:     "none",
		RepeatEnabled:  true,
		ScheduleKind:   "interval",
		IntervalValue:  5,
		IntervalUnit:   "minute",
		TimeoutSeconds: 20,
		MaxConcurrency: 2,
	})
	if err != nil {
		t.Fatalf("save job: %v", err)
	}

	// Force next_run_at into the past to simulate due time.
	past := time.Now().UTC().Add(-1 * time.Minute).Format(time.RFC3339)
	_, err = f.store.db.Exec(`UPDATE batch_jobs SET next_run_at = ? WHERE id = ?`, past, job.ID)
	if err != nil {
		t.Fatalf("backdate next_run_at: %v", err)
	}

	f.web.CheckDueBatchJobs(context.Background())

	// Wait for scheduled run to appear and complete.
	deadline := time.Now().Add(5 * time.Second)
	var schedRun BatchRun
	for time.Now().Before(deadline) {
		res := f.request(t, "GET", "/api/batch-exec/runs?job_id="+job.ID, nil, nil)
		var page pageResult[BatchRun]
		_ = json.NewDecoder(res.Body).Decode(&page)
		if len(page.Items) > 0 && page.Items[0].Status != "running" {
			schedRun = page.Items[0]
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if schedRun.ID == "" || schedRun.TriggerType != "scheduled" || schedRun.Status != "completed" || schedRun.SuccessCount != 1 {
		t.Fatalf("expected completed scheduled run, got %+v", schedRun)
	}

	updatedJob, err := f.store.GetBatchJob(context.Background(), job.ID)
	if err != nil {
		t.Fatalf("get updated job: %v", err)
	}
	nextTime, err := time.Parse(time.RFC3339, updatedJob.NextRunAt)
	if err != nil || !nextTime.After(time.Now().UTC()) {
		t.Fatalf("expected next_run_at advanced into future, got %q (err=%v)", updatedJob.NextRunAt, err)
	}
}
