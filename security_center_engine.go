package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const securityLinuxProbeCommand = `uname -s; printf '\n__SG_SEC_OS__\n'; cat /etc/os-release 2>/dev/null; printf '\n__SG_SEC_KERNEL__\n'; uname -r; printf '\n__SG_SEC_PKG_MGR__\n'; if command -v dpkg-query >/dev/null 2>&1; then echo dpkg; dpkg-query -W -f='${Package}\t${Version}\t${db:Status-Abbrev}\n' 2>/dev/null; printf '\n__SG_SEC_UPGRADES__\n'; LC_ALL=C apt-get -s upgrade 2>/dev/null | grep '^Inst ' || true; elif command -v apk >/dev/null 2>&1; then echo apk; apk info -v 2>/dev/null; printf '\n__SG_SEC_UPGRADES__\n'; apk version -l '<' 2>/dev/null || true; elif command -v rpm >/dev/null 2>&1; then echo rpm; rpm -qa --qf '%{NAME}\t%{EPOCHNUM}:%{VERSION}-%{RELEASE}\n' 2>/dev/null; printf '\n__SG_SEC_UPGRADES__\n'; (dnf -q check-update 2>/dev/null || yum -q check-update 2>/dev/null || true) | head -n 400; fi; printf '\n__SG_SEC_SSHD__\n'; grep -Ehv '^\s*(#|$)' /etc/ssh/sshd_config /etc/ssh/sshd_config.d/*.conf 2>/dev/null || true; printf '\n__SG_SEC_USERS__\n'; awk -F: '($3 == 0 && $1 != "root") {print "UID0:" $1}' /etc/passwd 2>/dev/null || true; awk -F: '($2 == "" ) {print "EMPTY_PASS:" $1}' /etc/shadow 2>/dev/null || true; printf '\n__SG_SEC_PORTS__\n'; (ss -tuln 2>/dev/null || netstat -tuln 2>/dev/null || true) | head -n 120; printf '\n__SG_SEC_META__\n'; if [ -r /etc/ssh/sshd_config ]; then echo 'READABLE_SSHD=1'; else echo 'READABLE_SSHD=0'; fi; if [ -r /etc/shadow ]; then echo 'READABLE_SHADOW=1'; else echo 'READABLE_SHADOW=0'; fi; printf 'UID=%s\n' "$(id -u 2>/dev/null || echo unknown)"; printf '\n__SG_SEC_END__\n'`

const securityWindowsProbeScript = `$ErrorActionPreference='SilentlyContinue'
[Console]::OutputEncoding=[System.Text.UTF8Encoding]::new($false)
$os=Get-CimInstance Win32_OperatingSystem
Write-Output 'Windows'
Write-Output '__SG_SEC_OS__'
if($os){Write-Output ("Caption=" + $os.Caption); Write-Output ("Version=" + $os.Version); Write-Output ("Build=" + $os.BuildNumber)}
Write-Output '__SG_SEC_WIN_FW__'
Get-NetFirewallProfile | ForEach-Object { Write-Output ($_.Name + "=" + $_.Enabled) }
Write-Output '__SG_SEC_WIN_SMB1__'
$smb=Get-WindowsOptionalFeature -Online -FeatureName SMB1Protocol
if($smb){Write-Output ("SMB1=" + $smb.State)}
Write-Output '__SG_SEC_USERS__'
$guest=Get-LocalUser -Name 'Guest'
if($guest){Write-Output ("GUEST_ENABLED=" + $guest.Enabled)}
Write-Output '__SG_SEC_PORTS__'
Get-NetTCPConnection -State Listen | Select-Object -First 80 | ForEach-Object { Write-Output ($_.LocalAddress + ":" + $_.LocalPort) }
Write-Output '__SG_SEC_END__'`

var securityWindowsProbeCommand = encodePowerShellCommand(securityWindowsProbeScript)

var safePkgNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.+_-]{0,127}$`)

var prioritySecurityPackages = map[string]bool{
	"openssh-server": true, "openssh-client": true, "openssh": true,
	"openssl": true, "libssl3": true, "libssl1.1": true,
	"sudo": true, "glibc": true, "libc6": true, "musl": true,
	"curl": true, "libcurl4": true, "wget": true,
	"nginx": true, "apache2": true, "httpd": true, "haproxy": true,
	"docker-ce": true, "docker.io": true, "containerd": true, "runc": true,
	"systemd": true, "bash": true, "xz-utils": true, "liblzma5": true,
	"git": true, "expat": true, "libexpat1": true, "python3": true,
	"redis-server": true, "postgresql": true, "mysql-server": true, "mariadb-server": true,
}

type hostSecuritySnapshot struct {
	IsWindows          bool
	DistroID           string
	DistroVersion      string
	DistroPretty       string
	Kernel             string
	PkgManager         string
	Packages           []installedPackage
	PackageMap         map[string]installedPackage
	OSReleaseRaw       string
	SSHDRaw            string
	SSHDDirectives     map[string]string
	UsersRaw           string
	ExtraUID0Users     []string
	EmptyPasswordUsers []string
	PortsRaw           string
	WinFirewallOff     []string
	WinSMB1Enabled     bool
	WinGuestEnabled    bool
	LoginUser          string
	LoginAuthType      string
	MetaSeen           bool
	SSHDReadable       bool
	ShadowReadable     bool
	EffectiveUID       string
}

func (sc *SecurityCenterManager) startScheduler(web *Web) {
	sc.schedulerOnce.Do(func() {
		sc.workers.Add(1)
		go func() {
			defer sc.workers.Done()
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-sc.ctx.Done():
					return
				case <-ticker.C:
					web.CheckDueSecurityPolicies(sc.ctx)
				}
			}
		}()
	})
}

// CheckDueSecurityPolicies checks and executes any due scheduled inspection policies.
func (web *Web) CheckDueSecurityPolicies(ctx context.Context) {
	if web.store.MasterPasswordStatus().Locked {
		return
	}
	sc := web.store.securityCenter(web.ctx)
	if sc.isRunning() {
		return
	}
	policies, err := web.store.ListSecurityPolicies(ctx)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for _, p := range policies {
		if !p.Enabled || p.NextRunAt == "" {
			continue
		}
		due, err := time.Parse(time.RFC3339, p.NextRunAt)
		if err != nil || now.Before(due) {
			continue
		}
		// Auto-refresh stale external feeds (> 24h) before scheduled run.
		sources, _ := web.store.ListSecuritySources(ctx)
		for _, src := range sources {
			if !src.Enabled || (src.Kind != "cisa_kev" && src.Kind != "custom_url") {
				continue
			}
			stale := src.LastSyncAt == ""
			if !stale {
				if last, parseErr := time.Parse(time.RFC3339, src.LastSyncAt); parseErr == nil && now.Sub(last) > 24*time.Hour {
					stale = true
				}
			}
			if stale {
				_, _ = sc.SyncSource(ctx, src.ID)
			}
		}
		_, _ = web.RunSecurityInspection(ctx, "scheduled", p, "scheduler")
		return
	}
}

type InspectRequest struct {
	PolicyID       string              `json:"policy_id,omitempty"`
	IncludeGateway *bool               `json:"include_gateway,omitempty"`
	TargetMode     string              `json:"target_mode,omitempty"`
	TargetTags     []string            `json:"target_tags,omitempty"`
	TargetIDs      []string            `json:"target_ids,omitempty"`
	TunnelMode     string              `json:"tunnel_mode,omitempty"`
	TunnelIDs      []string            `json:"tunnel_ids,omitempty"`
	CheckScope     *SecurityCheckScope `json:"check_scope,omitempty"`
	AIAssist       *bool               `json:"ai_assist,omitempty"`
	AIModelID      string              `json:"ai_model_id,omitempty"`
}

func (web *Web) RunSecurityInspection(ctx context.Context, triggerType string, policy SecurityPolicy, actorSource string) (SecurityRun, error) {
	savedScope, _ := web.store.GetSecurityInspectionScope(ctx)
	return web.runSecurityInspectionWithScope(ctx, triggerType, policy, savedScope.CheckScope, actorSource)
}

func (web *Web) runSecurityInspectionWithScope(ctx context.Context, triggerType string, policy SecurityPolicy, checkScope SecurityCheckScope, actorSource string) (SecurityRun, error) {
	if web.store.MasterPasswordStatus().Locked {
		return SecurityRun{}, ErrMasterLocked
	}
	if checkScope.MinSeverity == "" {
		checkScope = defaultSecurityCheckScope()
	}
	sc := web.store.securityCenter(web.ctx)
	sc.mu.Lock()
	if sc.closed {
		sc.mu.Unlock()
		return SecurityRun{}, fail(503, "安全中心正在关闭")
	}
	if sc.running {
		sc.mu.Unlock()
		return SecurityRun{}, fail(409, "已有安全巡检任务正在执行，请稍候")
	}
	sc.running = true
	sc.mu.Unlock()
	defer func() {
		sc.mu.Lock()
		sc.running = false
		sc.mu.Unlock()
	}()

	run, err := web.store.createSecurityRun(ctx, policy.ID, policy.Name, triggerType)
	if err != nil {
		return SecurityRun{}, err
	}
	sc.initProgress(run.ID, policy.Name, triggerType, 0)

	sources, err := web.store.ListSecuritySources(ctx)
	if err != nil {
		run.Status = "failed"
		run.Summary = "读取安全源失败：" + err.Error()
		_ = web.store.finishSecurityRun(ctx, run)
		sc.finishProgress(run.Summary, 0, 1, 0, 0)
		return run, err
	}

	// Auto-refresh stale external intelligence feeds (>24h or never synced) so every inspection uses fresh intel.
	syncNow := time.Now().UTC()
	refreshedAny := false
	for _, src := range sources {
		if !src.Enabled {
			continue
		}
		if src.Kind == "cisa_kev" && !checkScope.CISAKEV {
			continue
		}
		if src.Kind == "custom_url" && !checkScope.CustomRules {
			continue
		}
		if src.Kind != "cisa_kev" && src.Kind != "custom_url" {
			continue
		}
		stale := src.LastSyncAt == ""
		if !stale {
			if last, parseErr := time.Parse(time.RFC3339, src.LastSyncAt); parseErr == nil && syncNow.Sub(last) > 24*time.Hour {
				stale = true
			}
		}
		if stale {
			sc.updateProgress("preparing", src.Name, "正在同步最新漏洞情报源："+src.Name, 0, 0, 0, "自动同步最新情报源："+src.Name)
			if _, syncErr := sc.SyncSource(ctx, src.ID); syncErr == nil {
				refreshedAny = true
			}
		}
	}
	if refreshedAny {
		if updated, listErr := web.store.ListSecuritySources(ctx); listErr == nil {
			sources = updated
		}
	}
	var osvSource *SecuritySource
	var customSources []SecuritySource
	kevEnabled := false
	for i := range sources {
		if !sources[i].Enabled {
			continue
		}
		switch sources[i].Kind {
		case "osv":
			if checkScope.OSVPackages {
				sCopy := sources[i]
				osvSource = &sCopy
			}
		case "cisa_kev":
			if checkScope.CISAKEV {
				kevEnabled = true
			}
		case "custom_url", "custom_json":
			if checkScope.CustomRules {
				customSources = append(customSources, sources[i])
			}
		}
	}

	var kevMap map[string]SecurityKEVEntry
	if kevEnabled {
		kevMap, _ = web.store.loadKEVMap(ctx)
	}

	// Pre-resolve enabled assets so progress bar knows exact total from the start.
	var enabledTargets []Target
	var targetListErr error
	if policy.TargetMode != "none" {
		var selected []Target
		selected, targetListErr = web.selectTargetsForPolicy(ctx, policy)
		for _, t := range selected {
			if t.Enabled {
				enabledTargets = append(enabledTargets, t)
			}
		}
	}
	var onlineTunnels []Tunnel
	var tunnelListErr error
	if policy.TunnelMode != "none" {
		var selected []Tunnel
		selected, tunnelListErr = web.selectTunnelsForPolicy(ctx, policy)
		for _, tun := range selected {
			if tun.Enabled && tun.Online {
				onlineTunnels = append(onlineTunnels, tun)
			}
		}
	}
	runGateway := policy.IncludeGateway && checkScope.GatewayBaseline
	totalAssets := len(enabledTargets) + len(onlineTunnels)
	if runGateway {
		totalAssets++
	}
	sc.setProgressTotal(totalAssets)

	var inspectedAssets int
	var failedAssets []string
	var allFindings []SecurityFinding
	var assetAudits []SecurityAssetAudit
	totalCustomRules := 0
	for _, src := range customSources {
		totalCustomRules += len(src.Rules)
	}

	// 1. Gateway self-baseline inspection
	if runGateway {
		sc.updateProgress("gateway", "SSH Gateway 网关自身", "正在检查网关自身安全基线（主密码、HTTPS、来源限制、Legacy SSH）...", inspectedAssets, len(failedAssets), len(allFindings), "正在检查：SSH Gateway 网关自身基线")
		gwFindings, gwAudit, gwErr := web.inspectGatewayBaseline(ctx)
		if gwErr != nil {
			failedAssets = append(failedAssets, "网关基线: "+gwErr.Error())
			assetAudits = append(assetAudits, SecurityAssetAudit{
				AssetType: "gateway",
				AssetID:   "gateway",
				AssetName: "SSH Gateway 网关自身",
				Status:    "failed",
				OSDistro:  "SSH Gateway",
				Error:     gwErr.Error(),
			})
			sc.updateProgress("gateway", "SSH Gateway 网关自身", "网关基线检查失败", inspectedAssets, len(failedAssets), len(allFindings), "网关基线检查失败："+gwErr.Error())
		} else {
			gwFindings = filterFindingsByCheckScope(gwFindings, checkScope)
			gwAudit.FindingCount = len(gwFindings)
			assetAudits = append(assetAudits, gwAudit)
			inspectedAssets++
			_ = web.store.upsertAssetFindings(ctx, run.ID, "gateway", "gateway", gwFindings)
			allFindings = append(allFindings, gwFindings...)
			sc.updateProgress("gateway", "SSH Gateway 网关自身", fmt.Sprintf("网关基线完成，检出 %d 项", len(gwFindings)), inspectedAssets, len(failedAssets), len(allFindings), fmt.Sprintf("已完成：SSH Gateway 网关自身（检出 %d 项）", len(gwFindings)))
		}
	}

	// 2 & 3. Concurrent SSH Targets & Reverse Tunnels inspection using configured concurrency
	type remoteInspectJob struct {
		assetType string
		assetID   string
		assetName string
		phase     string
		label     string
	}
	var remoteJobs []remoteInspectJob
	if policy.TargetMode != "none" {
		if targetListErr != nil {
			failedAssets = append(failedAssets, "读取目标列表: "+targetListErr.Error())
		} else {
			for _, target := range enabledTargets {
				remoteJobs = append(remoteJobs, remoteInspectJob{
					assetType: "target",
					assetID:   target.ID,
					assetName: target.Name,
					phase:     "targets",
					label:     "SSH 服务器",
				})
			}
		}
	}
	if policy.TunnelMode != "none" {
		if tunnelListErr != nil {
			failedAssets = append(failedAssets, "读取反连通道: "+tunnelListErr.Error())
		} else {
			for _, tun := range onlineTunnels {
				remoteJobs = append(remoteJobs, remoteInspectJob{
					assetType: "tunnel",
					assetID:   tun.ID,
					assetName: tun.Name,
					phase:     "tunnels",
					label:     "反连通道",
				})
			}
		}
	}

	if len(remoteJobs) > 0 {
		savedScope, _ := web.store.GetSecurityInspectionScope(ctx)
		workers := normalizeSecurityConcurrency(savedScope.Concurrency)
		if workers > len(remoteJobs) {
			workers = len(remoteJobs)
		}
		sc.updateProgress(remoteJobs[0].phase, "", fmt.Sprintf("正在并发巡检 %d 项远程资产（并发数 %d）...", len(remoteJobs), workers), inspectedAssets, len(failedAssets), len(allFindings), fmt.Sprintf("开始并发巡检 %d 项资产（并发 %d 路）", len(remoteJobs), workers))

		var resMu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, workers)

		for _, job := range remoteJobs {
			job := job
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					resMu.Lock()
					failedAssets = append(failedAssets, fmt.Sprintf("%s: 巡检已取消", job.assetName))
					resMu.Unlock()
					return
				}

				resMu.Lock()
				curDone, curFail, curFind := inspectedAssets, len(failedAssets), len(allFindings)
				resMu.Unlock()
				sc.updateProgress(job.phase, job.assetName, fmt.Sprintf("并发 %d 路巡检中：%s", workers, job.assetName), curDone, curFail, curFind, fmt.Sprintf("正在巡检%s：%s", job.label, job.assetName))

				itemFindings, itemAudit, itemErr := web.inspectSSHAsset(ctx, sc, job.assetType, job.assetID, job.assetName, osvSource, customSources, kevMap, checkScope)

				resMu.Lock()
				if itemErr != nil {
					errPrefix := job.assetName
					if job.assetType == "tunnel" {
						errPrefix = "通道 " + job.assetName
					}
					failedAssets = append(failedAssets, fmt.Sprintf("%s: %s", errPrefix, itemErr.Error()))
					assetAudits = append(assetAudits, SecurityAssetAudit{
						AssetType: job.assetType,
						AssetID:   job.assetID,
						AssetName: job.assetName,
						Status:    "failed",
						Error:     itemErr.Error(),
					})
					doneNow, failNow, findNow := inspectedAssets, len(failedAssets), len(allFindings)
					resMu.Unlock()
					sc.updateProgress(job.phase, job.assetName, fmt.Sprintf("连接或采集失败：%s", job.assetName), doneNow, failNow, findNow, fmt.Sprintf("%s巡检失败：%s（%s）", job.label, job.assetName, itemErr.Error()))
					return
				}
				inspectedAssets++
				assetAudits = append(assetAudits, itemAudit)
				_ = web.store.upsertAssetFindings(ctx, run.ID, job.assetType, job.assetID, itemFindings)
				allFindings = append(allFindings, itemFindings...)
				doneNow, failNow, findNow := inspectedAssets, len(failedAssets), len(allFindings)
				resMu.Unlock()
				sc.updateProgress(job.phase, job.assetName, fmt.Sprintf("已完成 %s，检出 %d 项风险（并发 %d 路）", job.assetName, len(itemFindings), workers), doneNow, failNow, findNow, fmt.Sprintf("已完成%s：%s（检出 %d 项）", job.label, job.assetName, len(itemFindings)))
			}()
		}
		wg.Wait()
	}

	// Optional AI triage on high/critical findings when policy.AIAssist is enabled
	if policy.AIAssist && len(allFindings) > 0 {
		sc.updateProgress("ai_triage", "", "正在调用内置 AI 研判高危与 KEV 风险项...", inspectedAssets, len(failedAssets), len(allFindings), "正在进行 AI 辅助风险研判")
		web.autoAssessTopFindingsWithAI(ctx, policy.AIModelID)
	}

	run.AssetCount = inspectedAssets
	run.FindingCount = len(allFindings)
	for _, f := range allFindings {
		if f.IsKEV {
			run.KEVCount++
		}
		switch normalizeSecuritySeverity(f.Severity) {
		case "critical":
			run.CriticalCount++
		case "high":
			run.HighCount++
		case "medium":
			run.MediumCount++
		default:
			run.LowCount++
		}
	}

	sort.Slice(assetAudits, func(i, j int) bool {
		if assetAudits[i].AssetType == "gateway" && assetAudits[j].AssetType != "gateway" {
			return true
		}
		if assetAudits[i].AssetType != "gateway" && assetAudits[j].AssetType == "gateway" {
			return false
		}
		return assetAudits[i].AssetName < assetAudits[j].AssetName
	})

	totalWarnings := 0
	for _, a := range assetAudits {
		totalWarnings += a.WarningCount
	}
	report := &SecurityRunReport{
		PackageScope:  checkScope.PackageScope,
		MinSeverity:   checkScope.MinSeverity,
		KEVOnly:       checkScope.KEVOnly,
		KEVCatalogLen: len(kevMap),
		OSVEnabled:    osvSource != nil,
		CustomRules:   totalCustomRules,
		WarningCount:  totalWarnings,
		Assets:        assetAudits,
	}
	run.WarningCount = totalWarnings
	run.HasReport = true
	run.Report = report

	switch {
	case len(failedAssets) > 0 && inspectedAssets == 0:
		run.Status = "failed"
	case len(failedAssets) > 0:
		run.Status = "partial"
	default:
		run.Status = "completed"
	}

	summaryParts := []string{fmt.Sprintf("已巡检 %d 项资产，检出 %d 个风险项", inspectedAssets, len(allFindings))}
	if totalWarnings > 0 {
		summaryParts = append(summaryParts, fmt.Sprintf("含 %d 项未完整核验", totalWarnings))
	}
	if len(failedAssets) > 0 {
		limit := len(failedAssets)
		if limit > 3 {
			limit = 3
		}
		summaryParts = append(summaryParts, "部分未完成："+strings.Join(failedAssets[:limit], "；"))
	}
	run.Summary = strings.Join(summaryParts, " · ")
	finishedAt := time.Now().UTC()
	run.FinishedAt = finishedAt.Format(time.RFC3339)
	_ = web.store.finishSecurityRun(ctx, run)
	if policy.ID != "" {
		_ = web.store.markSecurityPolicyRun(ctx, policy.ID, run.ID, finishedAt)
	}
	web.store.logEvent("security-center", actorSource, fmt.Sprintf("安全巡检完成（%s）：%s", triggerType, run.Summary))
	sc.updateProgress("notifying", "", "正在评估告警去重策略与通知推送...", inspectedAssets, len(failedAssets), len(allFindings), "")
	web.evaluateAndSendInspectionNotifications(ctx, run, policy, failedAssets)
	sc.finishProgress(run.Summary, inspectedAssets, len(failedAssets), len(allFindings), totalWarnings)
	return run, nil
}

func (web *Web) selectTargetsForPolicy(ctx context.Context, policy SecurityPolicy) ([]Target, error) {
	all, err := web.store.List(ctx)
	if err != nil {
		return nil, err
	}
	switch policy.TargetMode {
	case "none":
		return nil, nil
	case "tags":
		tagSet := make(map[string]bool, len(policy.TargetTags))
		for _, t := range policy.TargetTags {
			tagSet[strings.TrimSpace(t)] = true
		}
		var matched []Target
		for _, item := range all {
			for _, tag := range item.Tags {
				if tagSet[strings.TrimSpace(tag)] {
					matched = append(matched, item)
					break
				}
			}
		}
		return matched, nil
	case "ids":
		idSet := make(map[string]bool, len(policy.TargetIDs))
		for _, id := range policy.TargetIDs {
			idSet[strings.TrimSpace(id)] = true
		}
		var matched []Target
		for _, item := range all {
			if idSet[item.ID] {
				matched = append(matched, item)
			}
		}
		return matched, nil
	default:
		return all, nil
	}
}

func (web *Web) selectTunnelsForPolicy(ctx context.Context, policy SecurityPolicy) ([]Tunnel, error) {
	all, err := web.store.ListTunnels(ctx)
	if err != nil {
		return nil, err
	}
	switch policy.TunnelMode {
	case "none":
		return nil, nil
	case "ids":
		idSet := make(map[string]bool, len(policy.TunnelIDs))
		for _, id := range policy.TunnelIDs {
			idSet[strings.TrimSpace(id)] = true
		}
		var matched []Tunnel
		for _, item := range all {
			if idSet[item.ID] {
				matched = append(matched, item)
			}
		}
		return matched, nil
	default:
		return all, nil
	}
}

func (web *Web) inspectGatewayBaseline(ctx context.Context) ([]SecurityFinding, SecurityAssetAudit, error) {
	var findings []SecurityFinding
	audit := SecurityAssetAudit{
		AssetType: "gateway",
		AssetID:   "gateway",
		AssetName: "SSH Gateway 网关自身",
		Status:    "verified",
		OSDistro:  "SSH Gateway",
	}

	mp := web.store.MasterPasswordStatus()
	if !mp.Enabled {
		findings = append(findings, SecurityFinding{
			Fingerprint:    "gateway:self:baseline:GW-BASE-MASTER-PWD",
			AssetType:      "gateway",
			AssetID:        "gateway",
			AssetName:      "SSH Gateway 网关自身",
			OSDistro:       "SSH Gateway",
			Category:       "baseline",
			SourceID:       "builtin-baseline",
			VulnID:         "GW-BASE-MASTER-PWD",
			Severity:       "medium",
			Title:          "网关尚未启用主密码保护（Master Password）",
			Description:    "未启用主密码时，数据密钥以文件权限保护存储在本地磁盘；启用主密码可在进程重启后锁定所有托管私钥、密码与通道令牌。",
			Evidence:       "master_password.enabled = false",
			FixKind:        "gateway_setting",
			FixExplanation: "请在网关安全设置或 CLI 中启用主密码加密保护托管凭据。",
		})
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:          "gw_master_pwd",
			Status:       "finding",
			FindingCount: 1,
			DetailCode:   "gw_master_pwd_off",
			Detail:       "master_password.enabled = false",
		})
	} else {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "gw_master_pwd",
			Status:     "passed",
			DetailCode: "gw_master_pwd_on",
			Detail:     "master_password.enabled = true",
		})
	}

	httpOriginFinding := false
	if web.publicOrigin != nil && web.publicOrigin.Scheme == "http" {
		host := web.publicOrigin.Hostname()
		if host != "localhost" && host != "127.0.0.1" && host != "::1" {
			httpOriginFinding = true
			findings = append(findings, SecurityFinding{
				Fingerprint:    "gateway:self:baseline:GW-BASE-HTTP-ORIGIN",
				AssetType:      "gateway",
				AssetID:        "gateway",
				AssetName:      "SSH Gateway 网关自身",
				OSDistro:       "SSH Gateway",
				Category:       "baseline",
				SourceID:       "builtin-baseline",
				VulnID:         "GW-BASE-HTTP-ORIGIN",
				Severity:       "high",
				Title:          "网关外部访问源（Public Origin）使用明文 HTTP",
				Description:    "公网或跨网段管理网关时使用明文 HTTP 会导致会话与管理操作面临窃听风险，建议通过 TLS 反向代理启用 HTTPS。",
				Evidence:       "public_origin = " + web.publicOrigin.String(),
				FixKind:        "gateway_setting",
				FixExplanation: "配置 HTTPS 反向代理并将网关外部来源更新为 https:// 地址。",
			})
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:          "gw_public_origin",
				Status:       "finding",
				FindingCount: 1,
				DetailCode:   "gw_origin_http",
				Args:         []string{web.publicOrigin.String()},
				Detail:       "public_origin = " + web.publicOrigin.String(),
			})
		}
	}
	if !httpOriginFinding {
		originStr := "localhost"
		if web.publicOrigin != nil && web.publicOrigin.String() != "" {
			originStr = web.publicOrigin.String()
		}
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "gw_public_origin",
			Status:     "passed",
			DetailCode: "gw_origin_ok",
			Args:       []string{originStr},
			Detail:     "public_origin = " + originStr,
		})
	}

	targets, err := web.store.List(ctx)
	if err == nil {
		globalIPs, _ := web.store.ListGlobalIPs(ctx)
		now := time.Now()
		activeGlobal := 0
		for _, g := range globalIPs {
			if g.ExpiresAt.After(now) {
				activeGlobal++
			}
		}
		enabledCount := 0
		var unrestrictedNames []string
		var legacyTargets []string
		for _, t := range targets {
			if !t.Enabled {
				continue
			}
			enabledCount++
			if t.SourceMode != "private" && len(t.AllowedSources) == 0 && activeGlobal == 0 {
				unrestrictedNames = append(unrestrictedNames, t.Name)
			} else {
				for _, cidr := range t.AllowedSources {
					c := strings.TrimSpace(cidr)
					if c == "0.0.0.0/0" || c == "::/0" {
						unrestrictedNames = append(unrestrictedNames, t.Name)
						break
					}
				}
			}
			if t.LegacySSH {
				legacyTargets = append(legacyTargets, t.Name)
			}
		}
		if len(unrestrictedNames) > 0 {
			findings = append(findings, SecurityFinding{
				Fingerprint:    "gateway:self:baseline:GW-BASE-OPEN-SOURCES",
				AssetType:      "gateway",
				AssetID:        "gateway",
				AssetName:      "SSH Gateway 网关自身",
				OSDistro:       "SSH Gateway",
				Category:       "baseline",
				SourceID:       "builtin-baseline",
				VulnID:         "GW-BASE-OPEN-SOURCES",
				Severity:       "medium",
				Title:          fmt.Sprintf("%d 台目标服务器允许任意公网来源 IP 中转访问", len(unrestrictedNames)),
				Description:    "目标服务器未限制来源网段（或包含 0.0.0.0/0），任何获知中转凭据的外部 IP 均可尝试登录中转端口。",
				Evidence:       "未限制来源的目标：" + strings.Join(unrestrictedNames, ", "),
				FixKind:        "command",
				FixCommand:     "gateway:restrict-private-sources",
				FixExplanation: "确认后将未限制来源网段的目标服务器批量收敛为“仅内网/回环网段（private）”访问模式。",
			})
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:          "gw_open_sources",
				Status:       "finding",
				FindingCount: 1,
				DetailCode:   "gw_sources_open",
				Args:         []string{strconv.Itoa(len(unrestrictedNames)), strconv.Itoa(enabledCount)},
				Detail:       strings.Join(unrestrictedNames, ", "),
			})
		} else {
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:        "gw_open_sources",
				Status:     "passed",
				DetailCode: "gw_sources_ok",
				Args:       []string{strconv.Itoa(enabledCount)},
				Detail:     fmt.Sprintf("checked %d enabled targets", enabledCount),
			})
		}
		if len(legacyTargets) > 0 {
			findings = append(findings, SecurityFinding{
				Fingerprint:    "gateway:self:baseline:GW-BASE-LEGACY-SSH",
				AssetType:      "gateway",
				AssetID:        "gateway",
				AssetName:      "SSH Gateway 网关自身",
				OSDistro:       "SSH Gateway",
				Category:       "baseline",
				SourceID:       "builtin-baseline",
				VulnID:         "GW-BASE-LEGACY-SSH",
				Severity:       "low",
				Title:          fmt.Sprintf("%d 台目标服务器开启了旧版兼容 SSH 算法（Legacy SSH）", len(legacyTargets)),
				Description:    "旧版 SSH 密钥交换与签名算法强度较低，仅建议在老旧网络设备上临时开启。",
				Evidence:       "开启 Legacy SSH 的目标：" + strings.Join(legacyTargets, ", "),
				FixKind:        "gateway_setting",
				FixExplanation: "升级目标主机 OpenSSH 后，在目标服务器编辑页关闭“兼容旧版 SSH 算法”。",
			})
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:          "gw_legacy_ssh",
				Status:       "finding",
				FindingCount: 1,
				DetailCode:   "gw_legacy_found",
				Args:         []string{strconv.Itoa(len(legacyTargets)), strconv.Itoa(enabledCount)},
				Detail:       strings.Join(legacyTargets, ", "),
			})
		} else {
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:        "gw_legacy_ssh",
				Status:     "passed",
				DetailCode: "gw_legacy_ok",
				Args:       []string{strconv.Itoa(enabledCount)},
				Detail:     fmt.Sprintf("checked %d enabled targets", enabledCount),
			})
		}
	}

	audit.FindingCount = len(findings)
	return findings, audit, nil
}

func (web *Web) dialSecurityAssetSSH(ctx context.Context, assetType, assetID string) (*ssh.Client, bool, string, string, error) {
	switch assetType {
	case "target":
		rec, err := web.store.connectionRecord(ctx, assetID, "")
		if err != nil {
			return nil, false, "", "", err
		}
		if !rec.Enabled {
			return nil, false, "", "", fail(400, "目标服务器已禁用")
		}
		client, err := web.store.dial(ctx, rec)
		if err != nil {
			return nil, false, "", "", err
		}
		isWin := strings.EqualFold(strings.TrimSpace(rec.OSType), "windows") ||
			strings.Contains(strings.ToLower(string(client.ServerVersion())), "windows")
		if !isWin && rec.TunnelID != "" && strings.EqualFold(strings.TrimSpace(rec.Host), TunnelAgentSSHHost) {
			if tun, tErr := web.store.GetTunnel(ctx, rec.TunnelID); tErr == nil {
				if strings.EqualFold(tun.OSType, "windows") || strings.EqualFold(tun.OS, "windows") {
					isWin = true
				}
			}
		}
		return client, isWin, rec.User, rec.AuthType, nil

	case "tunnel":
		tun, err := web.store.GetTunnel(ctx, assetID)
		if err != nil {
			return nil, false, "", "", err
		}
		if !tun.Enabled {
			return nil, false, "", "", fail(400, "反连通道已禁用")
		}
		if !tun.Online {
			return nil, false, "", "", errTunnelOffline
		}
		token, err := web.store.RevealTunnelToken(ctx, assetID)
		if err != nil {
			return nil, false, "", "", err
		}
		sshAddr := net.JoinHostPort(TunnelAgentSSHHost, strconv.Itoa(TunnelAgentSSHPort))
		rawConn, err := web.store.dialTunnelTCP(ctx, assetID, sshAddr)
		if err != nil {
			return nil, false, "", "", fmt.Errorf("连接通道内置 SSH 失败：%w", err)
		}
		stopDial := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
		isWin := strings.EqualFold(tun.OSType, "windows") || strings.EqualFold(tun.OS, "windows")
		sshUser := "linux"
		if isWin {
			sshUser = "windows"
		}
		clientCfg := &ssh.ClientConfig{
			User:            sshUser,
			Auth:            []ssh.AuthMethod{ssh.Password(token)},
			HostKeyCallback: ssh.InsecureIgnoreHostKey(),
			Timeout:         15 * time.Second,
		}
		cc, chans, reqs, err := ssh.NewClientConn(rawConn, sshAddr, clientCfg)
		stopDial()
		if err != nil {
			_ = rawConn.Close()
			return nil, false, "", "", fmt.Errorf("通道内置 SSH 认证失败：%w", err)
		}
		client := ssh.NewClient(cc, chans, reqs)
		if !isWin && strings.Contains(strings.ToLower(string(client.ServerVersion())), "windows") {
			isWin = true
		}
		return client, isWin, sshUser, "token", nil

	default:
		return nil, false, "", "", fail(400, "不支持的资产类型")
	}
}

func runSSHCommand(ctx context.Context, client *ssh.Client, command string, maxBytes int) (string, error) {
	sess, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	stop := context.AfterFunc(ctx, func() { _ = sess.Close() })
	defer stop()

	out, execErr := sess.CombinedOutput(command)
	if len(out) > maxBytes {
		out = out[:maxBytes]
	}
	return string(out), execErr
}

func filterPackagesByCheckScope(pkgs []installedPackage, scope SecurityCheckScope) []installedPackage {
	switch scope.PackageScope {
	case "all":
		return pkgs
	case "custom":
		allow := make(map[string]bool, len(scope.PackageNames))
		for _, n := range scope.PackageNames {
			allow[strings.ToLower(strings.TrimSpace(n))] = true
		}
		var out []installedPackage
		for _, p := range pkgs {
			if allow[strings.ToLower(p.Name)] {
				out = append(out, p)
			}
		}
		return out
	default: // "priority"
		var out []installedPackage
		for _, p := range pkgs {
			if p.SecurityRepo || prioritySecurityPackages[strings.ToLower(p.Name)] {
				out = append(out, p)
			}
		}
		if len(out) == 0 && len(pkgs) > 0 {
			limit := len(pkgs)
			if limit > 80 {
				limit = 80
			}
			return pkgs[:limit]
		}
		return out
	}
}

func filterFindingsByCheckScope(findings []SecurityFinding, scope SecurityCheckScope) []SecurityFinding {
	minRank := securitySeverityRank(scope.MinSeverity)
	out := make([]SecurityFinding, 0, len(findings))
	for _, f := range findings {
		if scope.KEVOnly && !f.IsKEV {
			continue
		}
		if securitySeverityRank(f.Severity) < minRank {
			continue
		}
		out = append(out, f)
	}
	return out
}

func (web *Web) inspectSSHAsset(
	ctx context.Context,
	sc *SecurityCenterManager,
	assetType, assetID, assetName string,
	osvSource *SecuritySource,
	customSources []SecuritySource,
	kevMap map[string]SecurityKEVEntry,
	checkScope SecurityCheckScope,
) ([]SecurityFinding, SecurityAssetAudit, error) {
	opCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	client, isWin, loginUser, loginAuthType, err := web.dialSecurityAssetSSH(opCtx, assetType, assetID)
	if err != nil {
		return nil, SecurityAssetAudit{}, err
	}
	defer client.Close()

	probeCmd := securityLinuxProbeCommand
	if isWin {
		probeCmd = securityWindowsProbeCommand
	}
	rawOut, err := runSSHCommand(opCtx, client, probeCmd, 2<<20)
	if err != nil && strings.TrimSpace(rawOut) == "" {
		return nil, SecurityAssetAudit{}, fmt.Errorf("执行主机安全采集失败：%w", err)
	}

	snap := parseHostSecuritySnapshot(rawOut, isWin)
	snap.LoginUser = loginUser
	snap.LoginAuthType = loginAuthType

	if sc != nil && sc.isRunning() {
		sc.updateProgress("", assetName, fmt.Sprintf("已采集 %s（%d 个软件包），正在比对漏洞库与基线...", assetName, len(snap.Packages)), -1, -1, -1, "")
	}

	audit := SecurityAssetAudit{
		AssetType:         assetType,
		AssetID:           assetID,
		AssetName:         assetName,
		Status:            "verified",
		OSDistro:          snap.DistroPretty,
		Kernel:            snap.Kernel,
		PkgManager:        snap.PkgManager,
		LoginUser:         loginUser,
		CollectedPackages: len(snap.Packages),
	}

	var findings []SecurityFinding

	// 1. Deterministic Host Baseline Checks
	if checkScope.HostBaseline {
		baseFindings := evaluateHostBaseline(assetType, assetID, assetName, snap)
		findings = append(findings, baseFindings...)
		if snap.IsWindows {
			if len(baseFindings) > 0 {
				audit.Checks = append(audit.Checks, SecurityAuditCheck{
					Key:          "win_baseline",
					Status:       "finding",
					FindingCount: len(baseFindings),
					DetailCode:   "win_baseline_findings",
					Args:         []string{strconv.Itoa(len(baseFindings))},
				})
			} else {
				audit.Checks = append(audit.Checks, SecurityAuditCheck{
					Key:        "win_baseline",
					Status:     "passed",
					DetailCode: "win_baseline_passed",
				})
			}
		} else {
			sshdReadable := snap.SSHDReadable
			shadowReadable := snap.ShadowReadable
			if !snap.MetaSeen {
				sshdReadable = strings.TrimSpace(snap.SSHDRaw) != ""
				shadowReadable = strings.EqualFold(loginUser, "root")
			}
			sshFindings := 0
			acctFindings := 0
			for _, f := range baseFindings {
				if strings.HasPrefix(f.VulnID, "SSH-BASE-") {
					sshFindings++
				} else if strings.HasPrefix(f.VulnID, "HOST-BASE-") {
					acctFindings++
				}
			}
			if !sshdReadable {
				audit.Checks = append(audit.Checks, SecurityAuditCheck{
					Key:        "ssh_baseline",
					Status:     "warning",
					DetailCode: "sshd_unreadable",
					Args:       []string{defaultIfEmpty(loginUser, "unknown")},
					Detail:     "unable to read /etc/ssh/sshd_config",
				})
			} else if sshFindings > 0 {
				audit.Checks = append(audit.Checks, SecurityAuditCheck{
					Key:          "ssh_baseline",
					Status:       "finding",
					FindingCount: sshFindings,
					DetailCode:   "sshd_findings",
					Args:         []string{strconv.Itoa(sshFindings)},
				})
			} else {
				audit.Checks = append(audit.Checks, SecurityAuditCheck{
					Key:        "ssh_baseline",
					Status:     "passed",
					DetailCode: "sshd_passed",
				})
			}

			if acctFindings > 0 {
				audit.Checks = append(audit.Checks, SecurityAuditCheck{
					Key:          "account_baseline",
					Status:       "finding",
					FindingCount: acctFindings,
					DetailCode:   "accounts_findings",
					Args:         []string{strconv.Itoa(acctFindings)},
				})
			} else if !shadowReadable {
				audit.Checks = append(audit.Checks, SecurityAuditCheck{
					Key:        "account_baseline",
					Status:     "warning",
					DetailCode: "shadow_unreadable",
					Args:       []string{defaultIfEmpty(loginUser, "unknown")},
					Detail:     "unable to read /etc/shadow without root privileges",
				})
			} else {
				audit.Checks = append(audit.Checks, SecurityAuditCheck{
					Key:        "account_baseline",
					Status:     "passed",
					DetailCode: "accounts_passed",
				})
			}
		}
	} else {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "host_baseline",
			Status:     "skipped",
			DetailCode: "check_disabled",
		})
	}

	// 2. OSV.dev Package Vulnerability Matching (Linux distros)
	if snap.IsWindows {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "osv_packages",
			Status:     "skipped",
			DetailCode: "osv_windows_na",
		})
	} else if !checkScope.OSVPackages || osvSource == nil {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "osv_packages",
			Status:     "skipped",
			DetailCode: "osv_disabled",
		})
	} else if len(snap.Packages) == 0 {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "osv_packages",
			Status:     "warning",
			DetailCode: "osv_no_packages",
			Detail:     "no installed packages collected from dpkg/rpm/apk",
		})
	} else {
		eco := osvEcosystemForDistro(snap.DistroID, snap.DistroVersion, snap.DistroPretty)
		audit.OSVEcosystem = eco
		scopedPkgs := filterPackagesByCheckScope(snap.Packages, checkScope)
		if eco == "" {
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:        "osv_packages",
				Status:     "warning",
				DetailCode: "osv_unsupported_distro",
				Args:       []string{defaultIfEmpty(snap.DistroPretty, "Linux")},
				Detail:     "distro not mapped to an OSV ecosystem",
			})
		} else if len(scopedPkgs) == 0 {
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:        "osv_packages",
				Status:     "warning",
				DetailCode: "osv_no_matched_pkgs",
				Args:       []string{strconv.Itoa(len(snap.Packages))},
				Detail:     "no packages matched configured package_scope",
			})
		} else {
			audit.AnalyzedPackages = len(scopedPkgs)
			osvVulns, osvErr := sc.queryOSVForPackages(opCtx, osvSource.URL, eco, scopedPkgs)
			if osvErr != nil {
				audit.Checks = append(audit.Checks, SecurityAuditCheck{
					Key:        "osv_packages",
					Status:     "warning",
					DetailCode: "osv_query_failed",
					Args:       []string{truncateString(osvErr.Error(), 180)},
					Detail:     osvErr.Error(),
				})
			} else {
				osvCount := 0
				for pkgName, vulns := range osvVulns {
					pkgInfo := snap.PackageMap[pkgName]
					for _, v := range vulns {
						if v.NotAffectedForEco {
							continue
						}
						fixedVer := v.FixedVersion
						// If OSV fixed version is known and installed >= fixed, skip false positive!
						if fixedVer != "" && comparePkgVersion(pkgInfo.Version, fixedVer) >= 0 {
							continue
						}
						if fixedVer == "" && pkgInfo.CandidateVer != "" {
							fixedVer = pkgInfo.CandidateVer
						}
						title := v.Summary
						if title == "" {
							title = fmt.Sprintf("软件包 %s 存在已知安全漏洞（%s）", pkgName, v.ID)
						}
						fixCmd, fixExp := buildPackageUpgradeCommand(snap.PkgManager, pkgName, fixedVer)
						fixKind := "manual"
						if fixCmd != "" {
							fixKind = "package_upgrade"
						}
						fp := fmt.Sprintf("%s:%s:pkg:%s:%s", assetType, assetID, pkgName, v.ID)
						finding := SecurityFinding{
							Fingerprint:      fp,
							AssetType:        assetType,
							AssetID:          assetID,
							AssetName:        assetName,
							OSDistro:         snap.DistroPretty,
							Category:         "package_vuln",
							SourceID:         osvSource.ID,
							VulnID:           v.ID,
							CVEIDs:           v.Aliases,
							Severity:         v.Severity,
							Title:            title,
							Description:      truncateString(v.Details, 1200),
							PackageName:      pkgName,
							InstalledVersion: pkgInfo.Version,
							FixedVersion:     fixedVer,
							Evidence:         fmt.Sprintf("%s = %s (%s)", pkgName, pkgInfo.Version, eco),
							FixKind:          fixKind,
							FixCommand:       fixCmd,
							FixExplanation:   fixExp,
						}
						if checkScope.CISAKEV {
							enrichFindingWithKEV(&finding, kevMap)
						}
						// Filter out distro-ignored/unfixed historical OSV records (introduced:0 with no fixed version
						// and no distro package candidate upgrade) unless the CVE is actively exploited (CISA KEV).
						if fixedVer == "" && !finding.IsKEV {
							continue
						}
						findings = append(findings, finding)
						osvCount++
					}
				}
				if osvCount > 0 {
					audit.Checks = append(audit.Checks, SecurityAuditCheck{
						Key:          "osv_packages",
						Status:       "finding",
						FindingCount: osvCount,
						DetailCode:   "osv_findings",
						Args:         []string{strconv.Itoa(len(scopedPkgs)), strconv.Itoa(len(snap.Packages)), eco, strconv.Itoa(osvCount)},
					})
				} else {
					audit.Checks = append(audit.Checks, SecurityAuditCheck{
						Key:        "osv_packages",
						Status:     "passed",
						DetailCode: "osv_passed",
						Args:       []string{strconv.Itoa(len(scopedPkgs)), strconv.Itoa(len(snap.Packages)), eco},
					})
				}
			}
		}
	}

	// 3. Pending distro security-pocket upgrades not already covered by OSV
	if snap.IsWindows || !checkScope.DistroUpgrades {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "distro_upgrades",
			Status:     "skipped",
			DetailCode: "check_disabled",
		})
	} else if snap.PkgManager == "" {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "distro_upgrades",
			Status:     "warning",
			DetailCode: "upgrades_no_pkg_mgr",
			Detail:     "no supported package manager found",
		})
	} else {
		coveredPkgs := make(map[string]bool)
		for _, f := range findings {
			if f.PackageName != "" {
				coveredPkgs[f.PackageName] = true
			}
		}
		customAllow := map[string]bool{}
		if checkScope.PackageScope == "custom" {
			for _, n := range checkScope.PackageNames {
				customAllow[strings.ToLower(strings.TrimSpace(n))] = true
			}
		}
		upgradeCount := 0
		for _, p := range snap.Packages {
			if !p.SecurityRepo || p.CandidateVer == "" || coveredPkgs[p.Name] {
				continue
			}
			if checkScope.PackageScope == "custom" && !customAllow[strings.ToLower(p.Name)] {
				continue
			}
			fixCmd, fixExp := buildPackageUpgradeCommand(snap.PkgManager, p.Name, p.CandidateVer)
			fixKind := "manual"
			if fixCmd != "" {
				fixKind = "package_upgrade"
			}
			vulnID := "SEC-UPGRADE-" + strings.ToUpper(p.Name)
			findings = append(findings, SecurityFinding{
				Fingerprint:      fmt.Sprintf("%s:%s:secup:%s", assetType, assetID, p.Name),
				AssetType:        assetType,
				AssetID:          assetID,
				AssetName:        assetName,
				OSDistro:         snap.DistroPretty,
				Category:         "package_vuln",
				SourceID:         "distro-security",
				VulnID:           vulnID,
				Severity:         "high",
				Title:            fmt.Sprintf("发行版安全仓库提供 %s 安全更新（%s → %s）", p.Name, p.Version, p.CandidateVer),
				Description:      "系统包管理器检测到来自官方 security 安全仓库的待安装补丁版本。",
				PackageName:      p.Name,
				InstalledVersion: p.Version,
				FixedVersion:     p.CandidateVer,
				Evidence:         fmt.Sprintf("installed=%s, security_candidate=%s", p.Version, p.CandidateVer),
				FixKind:          fixKind,
				FixCommand:       fixCmd,
				FixExplanation:   fixExp,
			})
			upgradeCount++
		}
		if upgradeCount > 0 {
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:          "distro_upgrades",
				Status:       "finding",
				FindingCount: upgradeCount,
				DetailCode:   "upgrades_findings",
				Args:         []string{snap.PkgManager, strconv.Itoa(upgradeCount)},
			})
		} else {
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:        "distro_upgrades",
				Status:     "passed",
				DetailCode: "upgrades_passed",
				Args:       []string{snap.PkgManager},
			})
		}
	}

	// 4. Custom Security Sources (URL & Inline JSON Rules)
	totalCustomRules := 0
	for _, src := range customSources {
		totalCustomRules += len(src.Rules)
	}
	if !checkScope.CustomRules {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "custom_rules",
			Status:     "skipped",
			DetailCode: "check_disabled",
		})
	} else if totalCustomRules == 0 {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "custom_rules",
			Status:     "skipped",
			DetailCode: "custom_no_rules",
		})
	} else {
		customCount := 0
		for _, src := range customSources {
			for _, rule := range src.Rules {
				if matched, finding := evaluateCustomRule(assetType, assetID, assetName, src.ID, rule, snap); matched {
					if checkScope.CISAKEV {
						enrichFindingWithKEV(&finding, kevMap)
					}
					findings = append(findings, finding)
					customCount++
				}
			}
		}
		if customCount > 0 {
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:          "custom_rules",
				Status:       "finding",
				FindingCount: customCount,
				DetailCode:   "custom_findings",
				Args:         []string{strconv.Itoa(totalCustomRules), strconv.Itoa(customCount)},
			})
		} else {
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:        "custom_rules",
				Status:     "passed",
				DetailCode: "custom_passed",
				Args:       []string{strconv.Itoa(totalCustomRules)},
			})
		}
	}

	// 5. CISA KEV Cross-Reference Check
	if !checkScope.CISAKEV {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "cisa_kev",
			Status:     "skipped",
			DetailCode: "check_disabled",
		})
	} else if len(kevMap) == 0 {
		audit.Checks = append(audit.Checks, SecurityAuditCheck{
			Key:        "cisa_kev",
			Status:     "warning",
			DetailCode: "kev_catalog_empty",
			Detail:     "local CISA KEV catalog is empty; sync the CISA KEV feed first",
		})
	} else {
		kevHits := 0
		for _, f := range findings {
			if f.IsKEV {
				kevHits++
			}
		}
		if kevHits > 0 {
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:          "cisa_kev",
				Status:       "finding",
				FindingCount: kevHits,
				DetailCode:   "kev_findings",
				Args:         []string{strconv.Itoa(kevHits), strconv.Itoa(len(kevMap))},
			})
		} else {
			audit.Checks = append(audit.Checks, SecurityAuditCheck{
				Key:        "cisa_kev",
				Status:     "passed",
				DetailCode: "kev_passed",
				Args:       []string{strconv.Itoa(len(kevMap))},
			})
		}
	}

	filtered := filterFindingsByCheckScope(findings, checkScope)
	audit.FindingCount = len(filtered)
	for _, ch := range audit.Checks {
		if ch.Status == "warning" {
			audit.WarningCount++
		}
	}
	if audit.WarningCount > 0 {
		audit.Status = "partial"
	}
	return filtered, audit, nil
}

func enrichFindingWithKEV(f *SecurityFinding, kevMap map[string]SecurityKEVEntry) {
	if len(kevMap) == 0 {
		return
	}
	candidates := append([]string{strings.ToUpper(f.VulnID)}, f.CVEIDs...)
	for _, cve := range candidates {
		cve = strings.ToUpper(strings.TrimSpace(cve))
		if entry, ok := kevMap[cve]; ok {
			f.IsKEV = true
			f.KEVDueDate = entry.DueDate
			f.Severity = "critical"
			if entry.RequiredAction != "" && !strings.Contains(f.Description, entry.RequiredAction) {
				if f.Description != "" {
					f.Description += "\n"
				}
				f.Description += "[CISA KEV 在野利用高危漏洞] 处置要求：" + entry.RequiredAction
			}
			return
		}
	}
}

func parseHostSecuritySnapshot(raw string, isWinHint bool) hostSecuritySnapshot {
	snap := hostSecuritySnapshot{
		IsWindows:      isWinHint,
		PackageMap:     make(map[string]installedPackage),
		SSHDDirectives: make(map[string]string),
	}

	var rawPkgLines []string
	var rawUpgradeLines []string
	var osLines, sshdLines, userLines, portLines []string

	section := "header"
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(strings.TrimRight(rawLine, "\r"))
		if strings.HasPrefix(line, "__SG_SEC_") && strings.HasSuffix(line, "__") {
			section = line
			continue
		}
		if line == "" {
			continue
		}
		switch section {
		case "header":
			if strings.EqualFold(line, "Windows") {
				snap.IsWindows = true
			}
		case "__SG_SEC_OS__":
			osLines = append(osLines, line)
		case "__SG_SEC_KERNEL__":
			if snap.Kernel == "" {
				snap.Kernel = line
			}
		case "__SG_SEC_PKG_MGR__":
			if snap.PkgManager == "" && (line == "dpkg" || line == "apk" || line == "rpm") {
				snap.PkgManager = line
			} else {
				rawPkgLines = append(rawPkgLines, line)
			}
		case "__SG_SEC_UPGRADES__":
			rawUpgradeLines = append(rawUpgradeLines, line)
		case "__SG_SEC_SSHD__":
			sshdLines = append(sshdLines, line)
		case "__SG_SEC_USERS__":
			userLines = append(userLines, line)
		case "__SG_SEC_PORTS__":
			portLines = append(portLines, line)
		case "__SG_SEC_WIN_FW__":
			if k, v, ok := strings.Cut(line, "="); ok {
				if strings.EqualFold(strings.TrimSpace(v), "False") || strings.TrimSpace(v) == "0" {
					snap.WinFirewallOff = append(snap.WinFirewallOff, strings.TrimSpace(k))
				}
			}
		case "__SG_SEC_WIN_SMB1__":
			if strings.Contains(strings.ToLower(line), "enabled") {
				snap.WinSMB1Enabled = true
			}
		case "__SG_SEC_META__":
			snap.MetaSeen = true
			if k, v, ok := strings.Cut(line, "="); ok {
				switch strings.TrimSpace(k) {
				case "READABLE_SSHD":
					snap.SSHDReadable = strings.TrimSpace(v) == "1"
				case "READABLE_SHADOW":
					snap.ShadowReadable = strings.TrimSpace(v) == "1"
				case "UID":
					snap.EffectiveUID = strings.TrimSpace(v)
				}
			}
		}
	}

	snap.OSReleaseRaw = strings.Join(osLines, "\n")
	snap.SSHDRaw = strings.Join(sshdLines, "\n")
	snap.UsersRaw = strings.Join(userLines, "\n")
	snap.PortsRaw = strings.Join(portLines, "\n")

	if snap.IsWindows {
		for _, l := range osLines {
			if k, v, ok := strings.Cut(l, "="); ok {
				switch strings.TrimSpace(k) {
				case "Caption":
					snap.DistroPretty = strings.TrimSpace(v)
				case "Version":
					snap.DistroVersion = strings.TrimSpace(v)
				}
			}
		}
		if snap.DistroPretty == "" {
			snap.DistroPretty = "Windows"
		}
		snap.DistroID = "windows"
		for _, u := range userLines {
			if strings.EqualFold(u, "GUEST_ENABLED=True") {
				snap.WinGuestEnabled = true
			}
		}
		return snap
	}

	// Parse /etc/os-release
	for _, l := range osLines {
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		switch strings.TrimSpace(k) {
		case "ID":
			snap.DistroID = strings.ToLower(val)
		case "VERSION_ID":
			snap.DistroVersion = val
		case "PRETTY_NAME":
			snap.DistroPretty = val
		}
	}
	if snap.DistroPretty == "" {
		if snap.DistroID != "" {
			snap.DistroPretty = strings.TrimSpace(snap.DistroID + " " + snap.DistroVersion)
		} else {
			snap.DistroPretty = "Linux"
		}
	}

	// Parse installed packages
	switch snap.PkgManager {
	case "dpkg":
		for _, l := range rawPkgLines {
			parts := strings.Split(l, "\t")
			if len(parts) < 2 {
				continue
			}
			if len(parts) >= 3 && !strings.HasPrefix(strings.TrimSpace(parts[2]), "ii") {
				continue
			}
			name := strings.TrimSpace(parts[0])
			if idx := strings.IndexByte(name, ':'); idx > 0 {
				name = name[:idx]
			}
			ver := strings.TrimSpace(parts[1])
			if name != "" && ver != "" {
				snap.PackageMap[name] = installedPackage{Name: name, Version: ver}
			}
		}
		// Parse `Inst pkg [old] (new repo [arch])`
		for _, l := range rawUpgradeLines {
			if !strings.HasPrefix(l, "Inst ") {
				continue
			}
			fields := strings.Fields(l)
			if len(fields) < 3 {
				continue
			}
			name := fields[1]
			if idx := strings.IndexByte(name, ':'); idx > 0 {
				name = name[:idx]
			}
			var cand string
			secRepo := strings.Contains(strings.ToLower(l), "-security") || strings.Contains(strings.ToLower(l), "debian-security")
			if openParen := strings.IndexByte(l, '('); openParen > 0 {
				rest := strings.Fields(l[openParen+1:])
				if len(rest) > 0 {
					cand = strings.TrimRight(rest[0], ")")
				}
			}
			if existing, ok := snap.PackageMap[name]; ok && cand != "" {
				existing.CandidateVer = cand
				existing.SecurityRepo = secRepo
				snap.PackageMap[name] = existing
			}
		}

	case "apk":
		for _, l := range rawPkgLines {
			name, ver := splitApkNameVersion(l)
			if name != "" && ver != "" {
				snap.PackageMap[name] = installedPackage{Name: name, Version: ver}
			}
		}
		for _, l := range rawUpgradeLines {
			// Format: `openssl-3.1.4-r2 < 3.1.4-r5`
			if left, right, ok := strings.Cut(l, "<"); ok {
				name, _ := splitApkNameVersion(strings.TrimSpace(left))
				cand := strings.Fields(strings.TrimSpace(right))
				if existing, exists := snap.PackageMap[name]; exists && len(cand) > 0 {
					existing.CandidateVer = cand[0]
					snap.PackageMap[name] = existing
				}
			}
		}

	case "rpm":
		for _, l := range rawPkgLines {
			parts := strings.Split(l, "\t")
			if len(parts) < 2 {
				continue
			}
			name := strings.TrimSpace(parts[0])
			ver := strings.TrimPrefix(strings.TrimSpace(parts[1]), "0:")
			ver = strings.TrimPrefix(ver, "(none):")
			if name != "" && ver != "" {
				snap.PackageMap[name] = installedPackage{Name: name, Version: ver}
			}
		}
		for _, l := range rawUpgradeLines {
			fields := strings.Fields(l)
			if len(fields) >= 3 {
				name := fields[0]
				if dot := strings.LastIndexByte(name, '.'); dot > 0 {
					name = name[:dot]
				}
				if existing, exists := snap.PackageMap[name]; exists {
					existing.CandidateVer = fields[1]
					if strings.Contains(strings.ToLower(fields[2]), "security") || strings.Contains(strings.ToLower(fields[2]), "updates") {
						existing.SecurityRepo = strings.Contains(strings.ToLower(fields[2]), "security")
					}
					snap.PackageMap[name] = existing
				}
			}
		}
	}

	pkgs := make([]installedPackage, 0, len(snap.PackageMap))
	for _, p := range snap.PackageMap {
		pkgs = append(pkgs, p)
	}
	sort.Slice(pkgs, func(i, j int) bool {
		pi, pj := pkgs[i], pkgs[j]
		if pi.SecurityRepo != pj.SecurityRepo {
			return pi.SecurityRepo
		}
		if (pi.CandidateVer != "") != (pj.CandidateVer != "") {
			return pi.CandidateVer != ""
		}
		priI, priJ := prioritySecurityPackages[pi.Name], prioritySecurityPackages[pj.Name]
		if priI != priJ {
			return priI
		}
		return pi.Name < pj.Name
	})
	snap.Packages = pkgs

	// Parse sshd_config directives (first match wins in OpenSSH sshd_config, except Include overrides earlier; keep first occurrence if unset)
	for _, l := range sshdLines {
		fields := strings.Fields(l)
		if len(fields) < 2 {
			continue
		}
		key := strings.ToLower(fields[0])
		if key == "match" {
			// Stop global directive parsing once a Match block starts.
			break
		}
		if _, exists := snap.SSHDDirectives[key]; !exists {
			snap.SSHDDirectives[key] = strings.ToLower(strings.Join(fields[1:], " "))
		}
	}

	for _, u := range userLines {
		if name, ok := strings.CutPrefix(u, "UID0:"); ok && strings.TrimSpace(name) != "" {
			snap.ExtraUID0Users = append(snap.ExtraUID0Users, strings.TrimSpace(name))
		}
		if name, ok := strings.CutPrefix(u, "EMPTY_PASS:"); ok && strings.TrimSpace(name) != "" {
			snap.EmptyPasswordUsers = append(snap.EmptyPasswordUsers, strings.TrimSpace(name))
		}
	}

	return snap
}

func splitApkNameVersion(pkgVer string) (string, string) {
	// e.g. "openssl-3.1.4-r2" -> name="openssl", ver="3.1.4-r2"
	parts := strings.Split(strings.TrimSpace(pkgVer), "-")
	if len(parts) < 2 {
		return "", ""
	}
	verIdx := -1
	for i := len(parts) - 1; i >= 1; i-- {
		if len(parts[i]) > 0 && isASCIIDigit(parts[i][0]) {
			verIdx = i
			break
		}
	}
	if verIdx <= 0 {
		return "", ""
	}
	return strings.Join(parts[:verIdx], "-"), strings.Join(parts[verIdx:], "-")
}

func evaluateHostBaseline(assetType, assetID, assetName string, snap hostSecuritySnapshot) []SecurityFinding {
	var out []SecurityFinding

	if snap.IsWindows {
		if len(snap.WinFirewallOff) > 0 {
			out = append(out, SecurityFinding{
				Fingerprint:    fmt.Sprintf("%s:%s:baseline:WIN-BASE-FIREWALL", assetType, assetID),
				AssetType:      assetType,
				AssetID:        assetID,
				AssetName:      assetName,
				OSDistro:       snap.DistroPretty,
				Category:       "baseline",
				SourceID:       "builtin-baseline",
				VulnID:         "WIN-BASE-FIREWALL",
				Severity:       "high",
				Title:          "Windows 系统防火墙存在未启用的网络配置文件",
				Description:    "关闭 Windows 防火墙会导致主机内部端口直接暴露在所在网段。",
				Evidence:       "未启用的防火墙配置文件：" + strings.Join(snap.WinFirewallOff, ", "),
				FixKind:        "command",
				FixCommand:     encodePowerShellCommand(`Set-NetFirewallProfile -Profile Domain,Public,Private -Enabled True`),
				FixExplanation: "确认后通过 PowerShell 启用 Domain、Private 与 Public 防火墙配置文件。",
			})
		}
		if snap.WinSMB1Enabled {
			out = append(out, SecurityFinding{
				Fingerprint:    fmt.Sprintf("%s:%s:baseline:WIN-BASE-SMB1", assetType, assetID),
				AssetType:      assetType,
				AssetID:        assetID,
				AssetName:      assetName,
				OSDistro:       snap.DistroPretty,
				Category:       "baseline",
				SourceID:       "builtin-baseline",
				VulnID:         "WIN-BASE-SMB1",
				Severity:       "critical",
				Title:          "Windows 主机启用了高危的 SMBv1 协议",
				Description:    "SMBv1 存在永恒之蓝（MS17-010）等严重远程代码执行风险，官方建议彻底禁用。",
				Evidence:       "SMB1Protocol = Enabled",
				FixKind:        "command",
				FixCommand:     encodePowerShellCommand(`Disable-WindowsOptionalFeature -Online -FeatureName SMB1Protocol -NoRestart`),
				FixExplanation: "确认后在线禁用 SMB1Protocol 功能（不强制立即重启主机）。",
			})
		}
		if snap.WinGuestEnabled {
			out = append(out, SecurityFinding{
				Fingerprint:    fmt.Sprintf("%s:%s:baseline:WIN-BASE-GUEST", assetType, assetID),
				AssetType:      assetType,
				AssetID:        assetID,
				AssetName:      assetName,
				OSDistro:       snap.DistroPretty,
				Category:       "baseline",
				SourceID:       "builtin-baseline",
				VulnID:         "WIN-BASE-GUEST",
				Severity:       "medium",
				Title:          "Windows 来宾帐户（Guest）处于启用状态",
				Description:    "启用内置 Guest 帐户可能允许匿名或低权限横向访问。",
				Evidence:       "Guest.Enabled = True",
				FixKind:        "command",
				FixCommand:     encodePowerShellCommand(`Disable-LocalUser -Name 'Guest'`),
				FixExplanation: "确认后禁用本地 Guest 来宾帐户。",
			})
		}
		return out
	}

	// Linux SSHD & Account Baselines
	if snap.SSHDDirectives["permitemptypasswords"] == "yes" {
		fixCmd := `run_root() { if [ "$(id -u)" -eq 0 ]; then sh -c "$1"; else sudo -n sh -c "$1"; fi; }; run_root 'cp /etc/ssh/sshd_config /etc/ssh/sshd_config.sg.bak && sed -i -E "s/^[[:space:]]*PermitEmptyPasswords[[:space:]]+yes/PermitEmptyPasswords no/I" /etc/ssh/sshd_config && rm -f /etc/ssh/sshd_config.d/*emptypass* 2>/dev/null || true; sshd -t && (systemctl reload sshd 2>/dev/null || systemctl reload ssh 2>/dev/null || service ssh reload 2>/dev/null || true)'`
		out = append(out, SecurityFinding{
			Fingerprint:    fmt.Sprintf("%s:%s:baseline:SSH-BASE-EMPTY-PASS", assetType, assetID),
			AssetType:      assetType,
			AssetID:        assetID,
			AssetName:      assetName,
			OSDistro:       snap.DistroPretty,
			Category:       "baseline",
			SourceID:       "builtin-baseline",
			VulnID:         "SSH-BASE-EMPTY-PASS",
			Severity:       "critical",
			Title:          "SSH 服务允许空密码登录（PermitEmptyPasswords yes）",
			Description:    "sshd_config 启用了 PermitEmptyPasswords yes，任何无密码系统账户均可被远程直接登录。",
			Evidence:       "PermitEmptyPasswords yes",
			FixKind:        "command",
			FixCommand:     fixCmd,
			FixExplanation: "备份 /etc/ssh/sshd_config，将 PermitEmptyPasswords 设为 no，通过 sshd -t 语法校验后平滑重载 SSH 服务。",
		})
	}

	if snap.SSHDDirectives["permitrootlogin"] == "yes" && snap.SSHDDirectives["passwordauthentication"] != "no" {
		usingRootPassword := strings.EqualFold(snap.LoginUser, "root") && snap.LoginAuthType != "private_key" && snap.LoginAuthType != "key" && snap.LoginAuthType != "token"
		fixKind := "command"
		fixCmd := `run_root() { if [ "$(id -u)" -eq 0 ]; then sh -c "$1"; else sudo -n sh -c "$1"; fi; }; run_root 'cp /etc/ssh/sshd_config /etc/ssh/sshd_config.sg.bak && sed -i -E "s/^[[:space:]]*PermitRootLogin[[:space:]]+yes/PermitRootLogin prohibit-password/I" /etc/ssh/sshd_config && sshd -t && (systemctl reload sshd 2>/dev/null || systemctl reload ssh 2>/dev/null || service ssh reload 2>/dev/null || true)'`
		fixExp := "备份 sshd_config，将 PermitRootLogin 收敛为 prohibit-password（仅允许密钥登录 root），校验 sshd -t 后平滑重载。"
		if usingRootPassword {
			fixKind = "manual"
			fixCmd = ""
			fixExp = "注意：当前网关连接该主机正在使用 root + 密码认证！请先在网关为该主机配置 SSH 私钥登录并测试通过后，再将 PermitRootLogin 改为 prohibit-password，以免中断连接。"
		}
		out = append(out, SecurityFinding{
			Fingerprint:    fmt.Sprintf("%s:%s:baseline:SSH-BASE-ROOT-PASS", assetType, assetID),
			AssetType:      assetType,
			AssetID:        assetID,
			AssetName:      assetName,
			OSDistro:       snap.DistroPretty,
			Category:       "baseline",
			SourceID:       "builtin-baseline",
			VulnID:         "SSH-BASE-ROOT-PASS",
			Severity:       "high",
			Title:          "SSH 服务允许 root 账户直接使用密码远程登录",
			Description:    "同时开启 PermitRootLogin yes 与密码认证容易遭受高频暴力破解攻击，建议改为 prohibit-password 仅允许公钥认证。",
			Evidence:       "PermitRootLogin yes; PasswordAuthentication " + defaultIfEmpty(snap.SSHDDirectives["passwordauthentication"], "yes (default)"),
			FixKind:        fixKind,
			FixCommand:     fixCmd,
			FixExplanation: fixExp,
		})
	}

	if len(snap.ExtraUID0Users) > 0 {
		out = append(out, SecurityFinding{
			Fingerprint:    fmt.Sprintf("%s:%s:baseline:HOST-BASE-EXTRA-UID0", assetType, assetID),
			AssetType:      assetType,
			AssetID:        assetID,
			AssetName:      assetName,
			OSDistro:       snap.DistroPretty,
			Category:       "baseline",
			SourceID:       "builtin-baseline",
			VulnID:         "HOST-BASE-EXTRA-UID0",
			Severity:       "critical",
			Title:          "检测到除 root 外的非预期 UID 0 超级权限账户",
			Description:    "/etc/passwd 中存在其他 UID 为 0 的系统账户，可能是后门账户或违规提权配置。",
			Evidence:       "UID 0 账户：" + strings.Join(snap.ExtraUID0Users, ", "),
			FixKind:        "manual",
			FixExplanation: "请核实相关账户用途或使用 AI 生成针对性锁定/清理方案（避免误删业务维护账户）。",
		})
	}

	if len(snap.EmptyPasswordUsers) > 0 {
		out = append(out, SecurityFinding{
			Fingerprint:    fmt.Sprintf("%s:%s:baseline:HOST-BASE-SHADOW-EMPTY", assetType, assetID),
			AssetType:      assetType,
			AssetID:        assetID,
			AssetName:      assetName,
			OSDistro:       snap.DistroPretty,
			Category:       "baseline",
			SourceID:       "builtin-baseline",
			VulnID:         "HOST-BASE-SHADOW-EMPTY",
			Severity:       "critical",
			Title:          "/etc/shadow 中存在空口令字段的系统账户",
			Description:    "密码哈希为空的系统账户可在本地或允许空口令的服务上免密登录。",
			Evidence:       "空口令账户：" + strings.Join(snap.EmptyPasswordUsers, ", "),
			FixKind:        "manual",
			FixExplanation: "请确认账户用途并执行 passwd -l <user> 锁定密码登录。",
		})
	}

	return out
}

func evaluateCustomRule(assetType, assetID, assetName, sourceID string, rule SecurityCustomRule, snap hostSecuritySnapshot) (bool, SecurityFinding) {
	if rule.OS != "" {
		switch rule.OS {
		case "windows":
			if !snap.IsWindows {
				return false, SecurityFinding{}
			}
		case "linux":
			if snap.IsWindows {
				return false, SecurityFinding{}
			}
		default:
			if !strings.Contains(strings.ToLower(snap.DistroID+" "+snap.DistroPretty), rule.OS) {
				return false, SecurityFinding{}
			}
		}
	}

	var evidence string
	var pkgName, installedVer, fixedVer string
	matched := false

	if rule.Package != "" {
		pkg, exists := snap.PackageMap[rule.Package]
		if !exists {
			return false, SecurityFinding{}
		}
		if rule.VersionLT != "" {
			if comparePkgVersion(pkg.Version, rule.VersionLT) >= 0 {
				return false, SecurityFinding{}
			}
			fixedVer = rule.VersionLT
		}
		matched = true
		pkgName = pkg.Name
		installedVer = pkg.Version
		if fixedVer == "" && pkg.CandidateVer != "" {
			fixedVer = pkg.CandidateVer
		}
		evidence = fmt.Sprintf("%s = %s (要求 >= %s)", pkg.Name, pkg.Version, defaultIfEmpty(rule.VersionLT, "latest"))
	}

	if rule.TargetField != "" {
		var targetText string
		switch rule.TargetField {
		case "sshd_config":
			targetText = snap.SSHDRaw
		case "kernel":
			targetText = snap.Kernel
		case "ports":
			targetText = snap.PortsRaw
		case "os_release":
			targetText = snap.OSReleaseRaw
		case "users":
			targetText = snap.UsersRaw
		}
		if rule.MatchRegex != "" {
			re, err := regexp.Compile(rule.MatchRegex)
			if err != nil {
				return false, SecurityFinding{}
			}
			loc := re.FindString(targetText)
			if loc == "" {
				return false, SecurityFinding{}
			}
			matched = true
			if evidence == "" {
				evidence = fmt.Sprintf("%s 匹配: %s", rule.TargetField, truncateString(loc, 180))
			}
		}
		if rule.NotMatchRegex != "" {
			re, err := regexp.Compile(rule.NotMatchRegex)
			if err != nil || re.MatchString(targetText) {
				return false, SecurityFinding{}
			}
			matched = true
			if evidence == "" {
				evidence = fmt.Sprintf("%s 未满足基线正则: %s", rule.TargetField, rule.NotMatchRegex)
			}
		}
	}

	if !matched {
		return false, SecurityFinding{}
	}

	fixCmd := strings.TrimSpace(rule.FixCommand)
	fixExp := strings.TrimSpace(rule.FixExplanation)
	fixKind := "manual"
	if fixCmd != "" {
		fixKind = "command"
		if fixExp == "" {
			fixExp = "执行自定义安全源预设的修复脚本并在完成后自动复检。"
		}
	} else if pkgName != "" && !snap.IsWindows {
		autoCmd, autoExp := buildPackageUpgradeCommand(snap.PkgManager, pkgName, fixedVer)
		if autoCmd != "" {
			fixKind = "package_upgrade"
			fixCmd = autoCmd
			fixExp = autoExp
		}
	}

	var cves []string
	if rule.CVE != "" {
		cves = []string{rule.CVE}
	}

	return true, SecurityFinding{
		Fingerprint:      fmt.Sprintf("%s:%s:rule:%s:%s", assetType, assetID, sourceID, rule.ID),
		AssetType:        assetType,
		AssetID:          assetID,
		AssetName:        assetName,
		OSDistro:         snap.DistroPretty,
		Category:         "custom_rule",
		SourceID:         sourceID,
		VulnID:           rule.ID,
		CVEIDs:           cves,
		Severity:         rule.Severity,
		Title:            rule.Title,
		Description:      rule.Description,
		PackageName:      pkgName,
		InstalledVersion: installedVer,
		FixedVersion:     fixedVer,
		Evidence:         evidence,
		FixKind:          fixKind,
		FixCommand:       fixCmd,
		FixExplanation:   fixExp,
	}
}

func buildPackageUpgradeCommand(pkgManager, pkgName, fixedVer string) (string, string) {
	if !safePkgNameRe.MatchString(pkgName) {
		return "", ""
	}
	targetDesc := pkgName
	if fixedVer != "" {
		targetDesc = fmt.Sprintf("%s（目标修复版本 >= %s）", pkgName, fixedVer)
	}
	switch pkgManager {
	case "dpkg":
		cmd := fmt.Sprintf(`if [ "$(id -u)" -eq 0 ]; then DEBIAN_FRONTEND=noninteractive apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y %s; else sudo -n env DEBIAN_FRONTEND=noninteractive apt-get update -qq && sudo -n env DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y %s; fi`, pkgName, pkgName)
		return cmd, "通过 apt-get --only-upgrade 仅定向升级受影响软件包 " + targetDesc + "，不影响其他未指定包，并在升级后自动复检版本。"
	case "apk":
		cmd := fmt.Sprintf(`if [ "$(id -u)" -eq 0 ]; then apk update && apk add --upgrade %s; else sudo -n apk update && sudo -n apk add --upgrade %s; fi`, pkgName, pkgName)
		return cmd, "通过 apk add --upgrade 定向升级受影响软件包 " + targetDesc + " 并在升级后自动复检。"
	case "rpm":
		cmd := fmt.Sprintf(`if [ "$(id -u)" -eq 0 ]; then (dnf upgrade -y %s || yum update -y %s); else (sudo -n dnf upgrade -y %s || sudo -n yum update -y %s); fi`, pkgName, pkgName, pkgName, pkgName)
		return cmd, "通过 dnf/yum 定向升级受影响软件包 " + targetDesc + " 并在升级后自动复检。"
	default:
		return "", ""
	}
}

// RemediateSecurityFinding executes a human-confirmed remediation and immediately runs a verification check.
func (web *Web) RemediateSecurityFinding(ctx context.Context, actorSource, findingID, overrideCommand string, confirmed bool) (SecurityFinding, error) {
	if !confirmed {
		return SecurityFinding{}, fail(400, "自动修复必须经过人工明确确认")
	}
	if web.store.MasterPasswordStatus().Locked {
		return SecurityFinding{}, ErrMasterLocked
	}
	finding, err := web.store.GetSecurityFinding(ctx, findingID)
	if err != nil {
		return SecurityFinding{}, err
	}
	if finding.Status == "executing" {
		return SecurityFinding{}, fail(409, "该风险项正在执行修复中，请稍候")
	}

	cmdToRun := strings.TrimSpace(overrideCommand)
	if cmdToRun == "" {
		cmdToRun = strings.TrimSpace(finding.FixCommand)
	}
	if cmdToRun == "" {
		return SecurityFinding{}, fail(400, "当前风险项暂无可执行命令，请先使用“AI 生成修复方案”或填写修复命令")
	}

	nowStr := time.Now().UTC().Format(time.RFC3339)
	_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='executing', fix_command=?, last_exec_at=? WHERE id=?`, cmdToRun, nowStr, finding.ID)

	// Gateway local automated remediation action
	if finding.AssetType == "gateway" {
		return web.remediateGatewayFinding(ctx, actorSource, finding, cmdToRun)
	}

	execCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()

	client, _, _, _, dialErr := web.dialSecurityAssetSSH(execCtx, finding.AssetType, finding.AssetID)
	if dialErr != nil {
		errOut := "连接资产失败：" + dialErr.Error()
		_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='failed', last_exec_output=?, last_exec_at=? WHERE id=?`, errOut, nowStr, finding.ID)
		return web.store.GetSecurityFinding(ctx, finding.ID)
	}
	rawOut, execErr := runSSHCommand(execCtx, client, cmdToRun, 16<<10)
	client.Close()

	cleanOut, _ := redactSensitiveText(strings.TrimSpace(rawOut))
	web.store.logEvent(finding.AssetID, actorSource, fmt.Sprintf("安全中心已确认并执行修复：%s (%s)", finding.Title, finding.VulnID))

	if execErr != nil {
		failLog := fmt.Sprintf("执行修复命令返回错误：%v\n%s", execErr, cleanOut)
		_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='failed', last_exec_output=?, last_exec_at=? WHERE id=?`, strings.TrimSpace(failLog), nowStr, finding.ID)
		return web.store.GetSecurityFinding(ctx, finding.ID)
	}

	// Automatic Re-Verification (自动复检)
	sc := web.store.securityCenter(web.ctx)
	sources, _ := web.store.ListSecuritySources(ctx)
	var osvSource *SecuritySource
	var customSources []SecuritySource
	kevEnabled := false
	for i := range sources {
		if !sources[i].Enabled {
			continue
		}
		switch sources[i].Kind {
		case "osv":
			sCopy := sources[i]
			osvSource = &sCopy
		case "cisa_kev":
			kevEnabled = true
		case "custom_url", "custom_json":
			customSources = append(customSources, sources[i])
		}
	}
	var kevMap map[string]SecurityKEVEntry
	if kevEnabled {
		kevMap, _ = web.store.loadKEVMap(ctx)
	}

	verifyFindings, _, verifyErr := web.inspectSSHAsset(ctx, sc, finding.AssetType, finding.AssetID, finding.AssetName, osvSource, customSources, kevMap, defaultSecurityCheckScope())
	verifyAt := time.Now().UTC().Format(time.RFC3339)
	if verifyErr != nil {
		outLog := strings.TrimSpace(cleanOut + "\n\n[自动复检提示] 修复命令已执行成功，但二次复检采集未完成：" + verifyErr.Error())
		_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='failed', last_exec_output=?, last_exec_at=? WHERE id=?`, outLog, verifyAt, finding.ID)
		return web.store.GetSecurityFinding(ctx, finding.ID)
	}

	stillPresent := false
	for _, vf := range verifyFindings {
		if vf.Fingerprint == finding.Fingerprint {
			stillPresent = true
			break
		}
	}
	// Sync the fresh asset findings state so sibling resolved issues also get marked fixed.
	_ = web.store.upsertAssetFindings(ctx, finding.RunID, finding.AssetType, finding.AssetID, verifyFindings)

	if stillPresent {
		outLog := strings.TrimSpace(cleanOut + "\n\n[自动复检未通过] 修复命令已执行完毕，但复检仍检测到该风险项，请检查软件源版本或服务重载状态。")
		_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='failed', last_exec_output=?, last_exec_at=? WHERE id=?`, outLog, verifyAt, finding.ID)
	} else {
		outLog := strings.TrimSpace(cleanOut + "\n\n[自动复检通过] 二次采集验证确认该漏洞/风险项已消除。")
		_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='fixed', last_exec_output=?, last_exec_at=?, verified_at=? WHERE id=?`, outLog, verifyAt, verifyAt, finding.ID)
		web.store.deleteNotifyState(ctx, "finding:"+finding.Fingerprint)
	}
	return web.store.GetSecurityFinding(ctx, finding.ID)
}

func (web *Web) remediateGatewayFinding(ctx context.Context, actorSource string, finding SecurityFinding, cmd string) (SecurityFinding, error) {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	if cmd != "gateway:restrict-private-sources" {
		_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='open', last_exec_output=? WHERE id=?`, "该网关基线项需在网关系统配置中手动调整。", finding.ID)
		return SecurityFinding{}, fail(400, "该网关配置基线不支持脚本自动修改，请按修复建议在网关设置中完成")
	}

	targets, err := web.store.List(ctx)
	if err != nil {
		_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='failed', last_exec_output=?, last_exec_at=? WHERE id=?`, err.Error(), nowStr, finding.ID)
		return web.store.GetSecurityFinding(ctx, finding.ID)
	}
	var updated []string
	for _, t := range targets {
		if !t.Enabled {
			continue
		}
		needsTighten := t.SourceMode != "private" && len(t.AllowedSources) == 0
		if !needsTighten {
			for _, cidr := range t.AllowedSources {
				c := strings.TrimSpace(cidr)
				if c == "0.0.0.0/0" || c == "::/0" {
					needsTighten = true
					break
				}
			}
		}
		if !needsTighten {
			continue
		}
		in := PutInput{Target: t}
		in.SourceMode = "private"
		in.AllowedSources = []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "fc00::/7", "::1/128"}
		if _, putErr := web.store.PutTarget(ctx, in); putErr == nil {
			updated = append(updated, t.Name)
		}
	}

	web.store.logEvent("gateway", actorSource, fmt.Sprintf("安全中心已收敛公网来源限制：%d 台目标设为仅内网访问", len(updated)))
	gwFindings, _, _ := web.inspectGatewayBaseline(ctx)
	_ = web.store.upsertAssetFindings(ctx, finding.RunID, "gateway", "gateway", gwFindings)
	stillOpen := false
	for _, gf := range gwFindings {
		if gf.Fingerprint == finding.Fingerprint {
			stillOpen = true
			break
		}
	}
	if stillOpen {
		logText := "部分目标未能更新来源限制，请手动检查。"
		_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='failed', last_exec_output=?, last_exec_at=? WHERE id=?`, logText, nowStr, finding.ID)
	} else {
		logText := fmt.Sprintf("已将 %d 台目标服务器（%s）更新为仅内网/回环网段可访问。\n\n[自动复检通过] 网关来源限制基线已达标。", len(updated), strings.Join(updated, ", "))
		_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='fixed', last_exec_output=?, last_exec_at=?, verified_at=? WHERE id=?`, logText, nowStr, nowStr, finding.ID)
		web.store.deleteNotifyState(ctx, "finding:"+finding.Fingerprint)
	}
	return web.store.GetSecurityFinding(ctx, finding.ID)
}

func (web *Web) AnalyzeSecurityFindingWithAI(ctx context.Context, findingID, modelID string) (SecurityFinding, error) {
	return web.analyzeSecurityFindingWithAI(ctx, findingID, modelID, false)
}

func (web *Web) analyzeSecurityFindingWithAI(ctx context.Context, findingID, modelID string, force bool) (SecurityFinding, error) {
	if web.store.MasterPasswordStatus().Locked {
		return SecurityFinding{}, ErrMasterLocked
	}
	finding, err := web.store.GetSecurityFinding(ctx, findingID)
	if err != nil {
		return SecurityFinding{}, err
	}
	// Reuse shared AI analysis for identical vulnerability (VulnID / CVE) across all hosts unless force=true.
	if !force {
		if cached := web.store.lookupSharedAIAssessment(ctx, finding); cached != "" {
			if err := web.store.saveSharedAIAssessment(ctx, finding, cached); err != nil {
				return SecurityFinding{}, err
			}
			return web.store.GetSecurityFinding(ctx, finding.ID)
		}
	}
	model, cfg, err := web.store.resolveAIModel(ctx, strings.TrimSpace(modelID))
	if err != nil {
		return SecurityFinding{}, err
	}

	aiCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	prompt := fmt.Sprintf(`请对以下巡检发现的安全风险进行研判：
- 资产：%s（类型：%s，系统：%s）
- 编号：%s（CVE：%s，CISA KEV 在野利用：%v）
- 级别：%s
- 标题：%s
- 软件包：%s（当前版本：%s，修复版本：%s）
- 采集证据：%s
- 描述：%s

请用简洁中文输出（控制在 250 字以内）：
1. 实际利用条件与真实危害评估；
2. 修复优先级建议；
3. 修复注意事项（如是否影响在线业务或 SSH 会话）。`,
		finding.AssetName, finding.AssetType, finding.OSDistro,
		finding.VulnID, strings.Join(finding.CVEIDs, ","), finding.IsKEV,
		finding.Severity, finding.Title,
		defaultIfEmpty(finding.PackageName, "无"), defaultIfEmpty(finding.InstalledVersion, "-"), defaultIfEmpty(finding.FixedVersion, "-"),
		finding.Evidence, finding.Description,
	)

	res, err := runAIRuntime(aiCtx, aiRunRequest{
		EngineMode:   cfg.EngineMode,
		PiPath:       cfg.PiPath,
		Model:        model,
		Thinking:     "off",
		SystemPrompt: "你是资深主机安全与 Linux/Windows 运维专家。只输出客观、准确、简明的安全研判结论，不输出无关客套话，严禁泄露或编造敏感凭据。",
		UserPrompt:   prompt,
	})
	if err != nil {
		return SecurityFinding{}, fail(502, "调用 AI 研判失败："+err.Error())
	}
	cleanText, _ := redactSensitiveText(strings.TrimSpace(res.Text))
	if cleanText == "" {
		return SecurityFinding{}, fail(502, "AI 未返回有效研判内容")
	}
	if err := web.store.saveSharedAIAssessment(ctx, finding, cleanText); err != nil {
		return SecurityFinding{}, err
	}
	return web.store.GetSecurityFinding(ctx, finding.ID)
}

func (web *Web) GenerateSecurityFixWithAI(ctx context.Context, findingID, modelID string) (SecurityFinding, error) {
	if web.store.MasterPasswordStatus().Locked {
		return SecurityFinding{}, ErrMasterLocked
	}
	finding, err := web.store.GetSecurityFinding(ctx, findingID)
	if err != nil {
		return SecurityFinding{}, err
	}
	if finding.AssetType == "gateway" {
		return SecurityFinding{}, fail(400, "网关自身配置项请直接在系统设置或目标配置中修改")
	}
	model, cfg, err := web.store.resolveAIModel(ctx, strings.TrimSpace(modelID))
	if err != nil {
		return SecurityFinding{}, err
	}

	aiCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()

	prompt := fmt.Sprintf(`请为以下主机安全问题生成一条安全、幂等、非交互式（无需人工输入回车/密码）的自动修复命令（该命令将在管理员人工确认后通过 SSH 执行）：
- 资产：%s（系统：%s）
- 漏洞/基线编号：%s
- 标题：%s
- 软件包：%s（当前：%s，目标修复版本：%s）
- 证据：%s
- 现有参考命令：%s

严格只输出一个 JSON 对象（不要包裹 markdown 代码块以外的多余解释），格式如下：
{"command": "单行或分号连接的幂等修复命令", "explanation": "简明中文说明该命令执行的操作、影响及回滚方式"}`,
		finding.AssetName, finding.OSDistro,
		finding.VulnID, finding.Title,
		finding.PackageName, finding.InstalledVersion, finding.FixedVersion,
		finding.Evidence, finding.FixCommand,
	)

	res, err := runAIRuntime(aiCtx, aiRunRequest{
		EngineMode:   cfg.EngineMode,
		PiPath:       cfg.PiPath,
		Model:        model,
		Thinking:     "off",
		SystemPrompt: "你是资深 Linux/Windows 安全加固专家。生成的修复命令必须非交互、最小化变更范围、先备份关键配置并做语法检查（如 sshd -t），严禁破坏现有 SSH 连接。严格返回 JSON 对象。",
		UserPrompt:   prompt,
	})
	if err != nil {
		return SecurityFinding{}, fail(502, "调用 AI 生成修复方案失败："+err.Error())
	}

	cmd, explanation, parseErr := parseAIFixProposal(res.Text)
	if parseErr != nil || strings.TrimSpace(cmd) == "" {
		return SecurityFinding{}, fail(502, "解析 AI 生成的修复方案失败，请重试")
	}
	cleanExp, _ := redactSensitiveText(strings.TrimSpace(explanation))
	_, err = web.store.db.ExecContext(ctx, `UPDATE security_findings SET fix_kind='ai_command', fix_command=?, fix_explanation=? WHERE id=?`,
		strings.TrimSpace(cmd), cleanExp, finding.ID)
	if err != nil {
		return SecurityFinding{}, err
	}
	return web.store.GetSecurityFinding(ctx, finding.ID)
}

func parseAIFixProposal(raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if start := strings.IndexByte(trimmed, '{'); start >= 0 {
		if end := strings.LastIndexByte(trimmed, '}'); end > start {
			trimmed = trimmed[start : end+1]
		}
	}
	var parsed struct {
		Command     string `json:"command"`
		Explanation string `json:"explanation"`
	}
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return "", "", err
	}
	return parsed.Command, parsed.Explanation, nil
}

func (web *Web) autoAssessTopFindingsWithAI(ctx context.Context, modelID string) {
	if _, _, err := web.store.resolveAIModel(ctx, modelID); err != nil {
		return
	}
	openItems, err := web.store.ListSecurityFindings(ctx, SecurityFindingFilter{Status: "open"})
	if err != nil {
		return
	}
	assessed := 0
	for _, f := range openItems {
		if assessed >= 3 {
			break
		}
		if f.AIAssessment != "" {
			continue
		}
		if !f.IsKEV && f.Severity != "critical" && f.Severity != "high" {
			continue
		}
		if _, err := web.AnalyzeSecurityFindingWithAI(ctx, f.ID, modelID); err == nil {
			assessed++
		}
	}
}

func defaultIfEmpty(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}

// HTTP Routes for Security Center (Administrator Only)

func (web *Web) securityCenterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/security-center/overview", web.administrator(web.getSecurityOverview))
	mux.HandleFunc("GET /api/security-center/sources", web.administrator(web.listSecuritySources))
	mux.HandleFunc("POST /api/security-center/sources", web.administrator(web.saveSecuritySource))
	mux.HandleFunc("PUT /api/security-center/sources/{id}", web.administrator(web.saveSecuritySource))
	mux.HandleFunc("DELETE /api/security-center/sources/{id}", web.administrator(web.deleteSecuritySource))
	mux.HandleFunc("POST /api/security-center/sources/{id}/sync", web.administrator(web.syncSecuritySource))

	mux.HandleFunc("GET /api/security-center/policies", web.administrator(web.listSecurityPolicies))
	mux.HandleFunc("POST /api/security-center/policies", web.administrator(web.saveSecurityPolicy))
	mux.HandleFunc("PUT /api/security-center/policies/{id}", web.administrator(web.saveSecurityPolicy))
	mux.HandleFunc("DELETE /api/security-center/policies/{id}", web.administrator(web.deleteSecurityPolicy))
	mux.HandleFunc("POST /api/security-center/policies/{id}/run", web.administrator(web.runSecurityPolicyNow))

	mux.HandleFunc("POST /api/security-center/inspect", web.administrator(web.runAdhocSecurityInspection))
	mux.HandleFunc("GET /api/security-center/runs", web.administrator(web.listSecurityRuns))
	mux.HandleFunc("GET /api/security-center/runs/{id}", web.administrator(web.getSecurityRun))

	mux.HandleFunc("GET /api/security-center/findings", web.administrator(web.listSecurityFindings))
	mux.HandleFunc("DELETE /api/security-center/findings", web.administrator(web.clearSecurityFindingsHandler))
	mux.HandleFunc("GET /api/security-center/findings/{id}", web.administrator(web.getSecurityFinding))
	mux.HandleFunc("PATCH /api/security-center/findings/{id}", web.administrator(web.patchSecurityFindingStatus))
	mux.HandleFunc("POST /api/security-center/findings/{id}/ai-analyze", web.administrator(web.aiAnalyzeSecurityFinding))
	mux.HandleFunc("POST /api/security-center/findings/{id}/ai-plan", web.administrator(web.aiPlanSecurityFinding))
	mux.HandleFunc("POST /api/security-center/findings/{id}/remediate", web.administrator(web.remediateSecurityFindingHandler))
	mux.HandleFunc("POST /api/security-center/findings/batch-remediate", web.administrator(web.batchRemediateSecurityFindingsHandler))
	mux.HandleFunc("POST /api/security-center/remediation-plan", web.administrator(web.securityRemediationPlanHandler))

	mux.HandleFunc("GET /api/security-center/notifications", web.administrator(web.getSecurityNotificationsConfigHandler))
	mux.HandleFunc("PUT /api/security-center/notifications", web.administrator(web.saveSecurityNotificationsConfigHandler))
	mux.HandleFunc("POST /api/security-center/notifications/test", web.administrator(web.testSecurityNotificationHandler))

	mux.HandleFunc("GET /api/security-center/scope", web.administrator(web.getSecurityScopeHandler))
	mux.HandleFunc("PUT /api/security-center/scope", web.administrator(web.saveSecurityScopeHandler))
	mux.HandleFunc("GET /api/security-center/progress", web.administrator(web.getSecurityProgressHandler))
	mux.HandleFunc("GET /api/security-center/intel", web.administrator(web.listSecurityIntelHandler))
	mux.HandleFunc("POST /api/security-center/intel/ai-translate", web.administrator(web.aiTranslateSecurityIntelHandler))
}

func (web *Web) getSecurityOverview(w http.ResponseWriter, r *http.Request) {
	sc := web.store.securityCenter(web.ctx)
	ov, err := web.store.GetSecurityOverview(r.Context(), sc.isRunning())
	if err != nil {
		machineFailure(w, err)
		return
	}
	prog := sc.getProgress()
	if prog.RunID != "" || prog.Running {
		ov.Progress = &prog
	}
	jsonResponse(w, 200, ov)
}

func (web *Web) listSecuritySources(w http.ResponseWriter, r *http.Request) {
	items, err := web.store.ListSecuritySources(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": items})
}

func (web *Web) saveSecuritySource(w http.ResponseWriter, r *http.Request) {
	var in SecuritySourceInput
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	if id := r.PathValue("id"); id != "" {
		in.ID = id
	}
	item, err := web.store.SaveSecuritySource(r.Context(), in)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("security-center", sourceIP(r), "安全漏洞源已保存："+item.Name)
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) deleteSecuritySource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := web.store.DeleteSecuritySource(r.Context(), id); err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("security-center", sourceIP(r), "安全漏洞源已删除："+id)
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func (web *Web) syncSecuritySource(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sc := web.store.securityCenter(web.ctx)
	item, err := sc.SyncSource(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("security-center", sourceIP(r), fmt.Sprintf("安全漏洞源已同步：%s（条目 %d）", item.Name, item.ItemCount))
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) listSecurityPolicies(w http.ResponseWriter, r *http.Request) {
	items, err := web.store.ListSecurityPolicies(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": items})
}

func (web *Web) saveSecurityPolicy(w http.ResponseWriter, r *http.Request) {
	var in SecurityPolicyInput
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	if id := r.PathValue("id"); id != "" {
		in.ID = id
	}
	item, err := web.store.SaveSecurityPolicy(r.Context(), in)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("security-center", sourceIP(r), "安全巡检策略已保存："+item.Name)
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) deleteSecurityPolicy(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := web.store.DeleteSecurityPolicy(r.Context(), id); err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("security-center", sourceIP(r), "安全巡检策略已删除："+id)
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func (web *Web) runSecurityPolicyNow(w http.ResponseWriter, r *http.Request) {
	policy, err := web.store.GetSecurityPolicy(r.Context(), r.PathValue("id"))
	if err != nil {
		machineFailure(w, err)
		return
	}
	run, err := web.RunSecurityInspection(r.Context(), "manual", policy, sourceIP(r))
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"run": run})
}

func (web *Web) runAdhocSecurityInspection(w http.ResponseWriter, r *http.Request) {
	var in InspectRequest
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &in); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	if in.PolicyID != "" {
		policy, err := web.store.GetSecurityPolicy(r.Context(), in.PolicyID)
		if err != nil {
			machineFailure(w, err)
			return
		}
		run, err := web.RunSecurityInspection(r.Context(), "manual", policy, sourceIP(r))
		if err != nil {
			machineFailure(w, err)
			return
		}
		jsonResponse(w, 200, map[string]any{"run": run})
		return
	}

	savedScope, _ := web.store.GetSecurityInspectionScope(r.Context())
	explicitTargets := in.IncludeGateway != nil || strings.TrimSpace(in.TargetMode) != "" || strings.TrimSpace(in.TunnelMode) != ""

	var incGW bool
	var tMode, tunMode string
	var tTags, tIDs, tunIDs []string
	checkScope := savedScope.CheckScope

	if !explicitTargets {
		if !savedScope.Configured {
			apiError(w, 400, "尚未设置巡检目标范围，请先手动指定要巡检的资产范围")
			return
		}
		incGW = savedScope.IncludeGateway
		tMode = savedScope.TargetMode
		tTags = savedScope.TargetTags
		tIDs = savedScope.TargetIDs
		tunMode = savedScope.TunnelMode
		tunIDs = savedScope.TunnelIDs
	} else {
		incGW = true
		if in.IncludeGateway != nil {
			incGW = *in.IncludeGateway
		}
		tMode = strings.TrimSpace(in.TargetMode)
		if tMode == "" {
			tMode = "none"
		}
		tunMode = strings.TrimSpace(in.TunnelMode)
		if tunMode == "" {
			tunMode = "none"
		}
		tTags = in.TargetTags
		tIDs = in.TargetIDs
		tunIDs = in.TunnelIDs
	}
	if in.CheckScope != nil {
		norm, err := normalizeSecurityCheckScope(*in.CheckScope)
		if err != nil {
			machineFailure(w, err)
			return
		}
		checkScope = norm
	}

	aiAssist := false
	if in.AIAssist != nil {
		aiAssist = *in.AIAssist
	}
	adhoc := SecurityPolicy{
		Name:           "手动即时安全巡检",
		IncludeGateway: incGW,
		TargetMode:     tMode,
		TargetTags:     tTags,
		TargetIDs:      tIDs,
		TunnelMode:     tunMode,
		TunnelIDs:      tunIDs,
		AIAssist:       aiAssist,
		AIModelID:      in.AIModelID,
	}
	run, err := web.runSecurityInspectionWithScope(r.Context(), "manual", adhoc, checkScope, sourceIP(r))
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"run": run})
}

func (web *Web) listSecurityRuns(w http.ResponseWriter, r *http.Request) {
	items, err := web.store.ListSecurityRuns(r.Context(), 30)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": items})
}

func (web *Web) getSecurityRun(w http.ResponseWriter, r *http.Request) {
	run, err := web.store.GetSecurityRun(r.Context(), r.PathValue("id"))
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"run": run})
}

func (web *Web) listSecurityFindings(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("page_size"))
	if page < 1 {
		page = 1
	}
	if pageSize > 200 {
		pageSize = 200
	}
	filter := SecurityFindingFilter{
		Status:    q.Get("status"),
		Severity:  q.Get("severity"),
		Category:  q.Get("category"),
		AssetType: q.Get("asset_type"),
		AssetID:   q.Get("asset_id"),
		KEVOnly:   q.Get("kev") == "1" || q.Get("kev") == "true",
		Query:     q.Get("q"),
		Page:      page,
		PageSize:  pageSize,
	}
	items, total, err := web.store.ListSecurityFindingsPaged(r.Context(), filter)
	if err != nil {
		machineFailure(w, err)
		return
	}
	effectiveSize := pageSize
	if effectiveSize <= 0 {
		effectiveSize = total
	}
	jsonResponse(w, 200, map[string]any{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": effectiveSize,
	})
}

func (web *Web) getSecurityFinding(w http.ResponseWriter, r *http.Request) {
	item, err := web.store.GetSecurityFinding(r.Context(), r.PathValue("id"))
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) patchSecurityFindingStatus(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Status string `json:"status"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	item, err := web.store.UpdateSecurityFindingStatus(r.Context(), r.PathValue("id"), strings.TrimSpace(in.Status))
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) aiAnalyzeSecurityFinding(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ModelID string `json:"model_id"`
		Force   bool   `json:"force,omitempty"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &in); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	item, err := web.analyzeSecurityFindingWithAI(r.Context(), r.PathValue("id"), in.ModelID, in.Force)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) aiPlanSecurityFinding(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ModelID string `json:"model_id"`
	}
	if r.ContentLength > 0 {
		if err := decodeJSON(w, r, &in); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	item, err := web.GenerateSecurityFixWithAI(r.Context(), r.PathValue("id"), in.ModelID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) remediateSecurityFindingHandler(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Confirmed bool   `json:"confirmed"`
		Command   string `json:"command,omitempty"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	item, err := web.RemediateSecurityFinding(r.Context(), sourceIP(r), r.PathValue("id"), in.Command, in.Confirmed)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.NotifySecurityRemediation(r.Context(), []SecurityFinding{item})
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) batchRemediateSecurityFindingsHandler(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Confirmed        bool              `json:"confirmed"`
		IDs              []string          `json:"ids"`
		CommandOverrides map[string]string `json:"command_overrides"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	res, err := web.ExecuteConsolidatedRemediation(r.Context(), sourceIP(r), in.IDs, in.CommandOverrides, in.Confirmed)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, res)
}

func (web *Web) clearSecurityFindingsHandler(w http.ResponseWriter, r *http.Request) {
	sc := web.store.securityCenter(web.ctx)
	sc.mu.Lock()
	running := sc.running
	sc.mu.Unlock()
	if running {
		apiError(w, 409, "当前有安全巡检正在运行，请等待巡检完成后再清空清单")
		return
	}
	assetID := strings.TrimSpace(r.URL.Query().Get("asset_id"))
	deleted, err := web.store.ClearSecurityFindings(r.Context(), assetID)
	if err != nil {
		apiError(w, 500, err.Error())
		return
	}
	if assetID != "" {
		web.store.logEvent(assetID, sourceIP(r), fmt.Sprintf("安全中心已清空该资产风险清单（共 %d 项）", deleted))
	} else {
		web.store.logEvent("security-center", sourceIP(r), fmt.Sprintf("安全中心已清空全部风险清单（共 %d 项）", deleted))
	}
	jsonResponse(w, 200, map[string]any{"deleted": deleted})
}
