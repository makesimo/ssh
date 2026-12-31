package gateway

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// SecurityPackageGroup aggregates multiple vulnerabilities affecting the same package on the same asset.
type SecurityPackageGroup struct {
	GroupKey            string            `json:"group_key"`
	AssetType           string            `json:"asset_type"`
	AssetID             string            `json:"asset_id"`
	AssetName           string            `json:"asset_name"`
	OSDistro            string            `json:"os_distro,omitempty"`
	PackageName         string            `json:"package_name"`
	PkgManager          string            `json:"pkg_manager,omitempty"`
	CurrentVersion      string            `json:"current_version,omitempty"`
	TargetVersion       string            `json:"target_version,omitempty"`
	HighestSeverity     string            `json:"highest_severity"`
	HasKEV              bool              `json:"has_kev"`
	FindingCount        int               `json:"finding_count"`
	FindingIDs          []string          `json:"finding_ids"`
	VulnIDs             []string          `json:"vuln_ids"`
	CVEIDs              []string          `json:"cve_ids"`
	RepresentativeTitle string            `json:"representative_title"`
	SingleCommand       string            `json:"single_command,omitempty"`
	Findings            []SecurityFinding `json:"findings"`
}

// SecurityBaselineAction represents a non-package baseline or custom rule remediation on an asset.
type SecurityBaselineAction struct {
	FindingIDs     []string          `json:"finding_ids"`
	VulnID         string            `json:"vuln_id"`
	Title          string            `json:"title"`
	Severity       string            `json:"severity"`
	FixCommand     string            `json:"fix_command,omitempty"`
	FixExplanation string            `json:"fix_explanation,omitempty"`
	CanAutoFix     bool              `json:"can_auto_fix"`
	Findings       []SecurityFinding `json:"findings"`
}

// SecurityAssetRemediationPlan summarizes all pending or selected fixes for a single asset,
// combining all package upgrades into a single package-manager command.
type SecurityAssetRemediationPlan struct {
	AssetKey             string                   `json:"asset_key"`
	AssetType            string                   `json:"asset_type"`
	AssetID              string                   `json:"asset_id"`
	AssetName            string                   `json:"asset_name"`
	OSDistro             string                   `json:"os_distro,omitempty"`
	PkgManager           string                   `json:"pkg_manager,omitempty"`
	TotalFindings        int                      `json:"total_findings"`
	PkgFindings          int                      `json:"pkg_findings"`
	BaselineFindings     int                      `json:"baseline_findings"`
	HighestSeverity      string                   `json:"highest_severity"`
	HasKEV               bool                     `json:"has_kev"`
	PackageGroups        []SecurityPackageGroup   `json:"package_groups"`
	PackageNames         []string                 `json:"package_names"`
	MergedPkgCommand     string                   `json:"merged_pkg_command,omitempty"`
	MergedPkgExplanation string                   `json:"merged_pkg_explanation,omitempty"`
	BaselineActions      []SecurityBaselineAction `json:"baseline_actions"`
}

// SecurityRemediationPlan provides a global or selection-scoped consolidated remediation summary.
type SecurityRemediationPlan struct {
	TotalFindings          int                            `json:"total_findings"`
	TotalAssets            int                            `json:"total_assets"`
	TotalPackageGroups     int                            `json:"total_package_groups"`
	TotalBaselineItems     int                            `json:"total_baseline_items"`
	ResolvableByPkgUpgrade int                            `json:"resolvable_by_pkg_upgrade"`
	MergedCommandCount     int                            `json:"merged_command_count"`
	Assets                 []SecurityAssetRemediationPlan `json:"assets"`
}

// SecurityAssetExecutionResult reports the consolidated execution outcome for one asset.
type SecurityAssetExecutionResult struct {
	AssetKey         string `json:"asset_key"`
	AssetName        string `json:"asset_name"`
	ExecutedCommands int    `json:"executed_commands"`
	FixedCount       int    `json:"fixed_count"`
	FailedCount      int    `json:"failed_count"`
	Summary          string `json:"summary"`
}

// SecurityConsolidatedResult is returned by batch / consolidated remediation execution.
type SecurityConsolidatedResult struct {
	Items            []SecurityFinding              `json:"items"`
	FixedCount       int                            `json:"fixed_count"`
	FailedCount      int                            `json:"failed_count"`
	ExecutedCommands int                            `json:"executed_commands"`
	AssetResults     []SecurityAssetExecutionResult `json:"asset_results"`
}

func detectFindingPkgManager(f SecurityFinding) string {
	cmd := strings.ToLower(strings.TrimSpace(f.FixCommand))
	switch {
	case strings.Contains(cmd, "apt-get"):
		return "dpkg"
	case strings.Contains(cmd, "apk add") || strings.Contains(cmd, "apk upgrade"):
		return "apk"
	case strings.Contains(cmd, "dnf upgrade") || strings.Contains(cmd, "yum update"):
		return "rpm"
	}
	osLower := strings.ToLower(strings.TrimSpace(f.OSDistro))
	switch {
	case strings.Contains(osLower, "ubuntu") || strings.Contains(osLower, "debian"):
		return "dpkg"
	case strings.Contains(osLower, "alpine"):
		return "apk"
	case strings.Contains(osLower, "centos") || strings.Contains(osLower, "rhel") ||
		strings.Contains(osLower, "red hat") || strings.Contains(osLower, "rocky") ||
		strings.Contains(osLower, "alma") || strings.Contains(osLower, "fedora") ||
		strings.Contains(osLower, "opencloudos") || strings.Contains(osLower, "anolis") ||
		strings.Contains(osLower, "euler") || strings.Contains(osLower, "amazon linux"):
		return "rpm"
	default:
		return ""
	}
}

func buildBatchPackageUpgradeCommand(pkgManager string, rawPkgs []string) (string, string) {
	seen := make(map[string]struct{}, len(rawPkgs))
	var pkgs []string
	for _, p := range rawPkgs {
		p = strings.TrimSpace(p)
		if p == "" || !safePkgNameRe.MatchString(p) {
			continue
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		pkgs = append(pkgs, p)
	}
	if len(pkgs) == 0 {
		return "", ""
	}
	sort.Strings(pkgs)
	pkgArgs := strings.Join(pkgs, " ")
	switch pkgManager {
	case "dpkg":
		cmd := fmt.Sprintf(`if [ "$(id -u)" -eq 0 ]; then DEBIAN_FRONTEND=noninteractive apt-get update -qq && DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y %s; else sudo -n env DEBIAN_FRONTEND=noninteractive apt-get update -qq && sudo -n env DEBIAN_FRONTEND=noninteractive apt-get install --only-upgrade -y %s; fi`, pkgArgs, pkgArgs)
		return cmd, fmt.Sprintf("合并升级 %d 个软件包（%s），单次执行 apt-get --only-upgrade 后统一采集复检。", len(pkgs), strings.Join(pkgs, ", "))
	case "apk":
		cmd := fmt.Sprintf(`if [ "$(id -u)" -eq 0 ]; then apk update && apk add --upgrade %s; else sudo -n apk update && sudo -n apk add --upgrade %s; fi`, pkgArgs, pkgArgs)
		return cmd, fmt.Sprintf("合并升级 %d 个软件包（%s），单次执行 apk add --upgrade 后统一采集复检。", len(pkgs), strings.Join(pkgs, ", "))
	case "rpm":
		cmd := fmt.Sprintf(`if [ "$(id -u)" -eq 0 ]; then (dnf upgrade -y %s || yum update -y %s); else (sudo -n dnf upgrade -y %s || sudo -n yum update -y %s); fi`, pkgArgs, pkgArgs, pkgArgs, pkgArgs)
		return cmd, fmt.Sprintf("合并升级 %d 个软件包（%s），单次执行 dnf/yum upgrade 后统一采集复检。", len(pkgs), strings.Join(pkgs, ", "))
	default:
		return "", ""
	}
}

func higherSeverity(a, b string) string {
	if securitySeverityRank(b) > securitySeverityRank(a) {
		return b
	}
	if strings.TrimSpace(a) == "" {
		return b
	}
	return a
}

// BuildSecurityRemediationPlan aggregates findings by asset and package to produce
// a consolidated remediation summary and merged per-asset upgrade commands.
func (web *Web) BuildSecurityRemediationPlan(ctx context.Context, filter SecurityFindingFilter, findingIDs []string) (SecurityRemediationPlan, error) {
	var findings []SecurityFinding
	if len(findingIDs) > 0 {
		seenIDs := make(map[string]struct{}, len(findingIDs))
		for _, id := range findingIDs {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if _, ok := seenIDs[id]; ok {
				continue
			}
			seenIDs[id] = struct{}{}
			f, err := web.store.GetSecurityFinding(ctx, id)
			if err != nil {
				continue
			}
			findings = append(findings, f)
		}
	} else {
		if filter.Status == "" {
			filter.Status = "open"
		}
		all, err := web.store.ListSecurityFindings(ctx, filter)
		if err != nil {
			return SecurityRemediationPlan{}, err
		}
		for _, f := range all {
			if filter.Status == "open" && f.Status != "open" && f.Status != "failed" {
				continue
			}
			findings = append(findings, f)
		}
	}

	type assetBucket struct {
		plan         SecurityAssetRemediationPlan
		pkgMap       map[string]*SecurityPackageGroup
		baselineMap  map[string]*SecurityBaselineAction
		baselineList []*SecurityBaselineAction
	}

	buckets := make(map[string]*assetBucket)
	for _, f := range findings {
		assetKey := f.AssetType + ":" + f.AssetID
		b, ok := buckets[assetKey]
		if !ok {
			b = &assetBucket{
				plan: SecurityAssetRemediationPlan{
					AssetKey:        assetKey,
					AssetType:       f.AssetType,
					AssetID:         f.AssetID,
					AssetName:       f.AssetName,
					OSDistro:        f.OSDistro,
					HighestSeverity: f.Severity,
					PackageGroups:   []SecurityPackageGroup{},
					PackageNames:    []string{},
					BaselineActions: []SecurityBaselineAction{},
				},
				pkgMap:      make(map[string]*SecurityPackageGroup),
				baselineMap: make(map[string]*SecurityBaselineAction),
			}
			buckets[assetKey] = b
		}
		b.plan.TotalFindings++
		b.plan.HighestSeverity = higherSeverity(b.plan.HighestSeverity, f.Severity)
		if f.IsKEV {
			b.plan.HasKEV = true
		}
		if b.plan.OSDistro == "" && f.OSDistro != "" {
			b.plan.OSDistro = f.OSDistro
		}

		pkgName := strings.TrimSpace(f.PackageName)
		if f.Category == "package_vuln" && pkgName != "" {
			b.plan.PkgFindings++
			pm := detectFindingPkgManager(f)
			if b.plan.PkgManager == "" && pm != "" {
				b.plan.PkgManager = pm
			}
			pg, exists := b.pkgMap[pkgName]
			if !exists {
				pg = &SecurityPackageGroup{
					GroupKey:            assetKey + ":pkg:" + pkgName,
					AssetType:           f.AssetType,
					AssetID:             f.AssetID,
					AssetName:           f.AssetName,
					OSDistro:            f.OSDistro,
					PackageName:         pkgName,
					PkgManager:          pm,
					CurrentVersion:      f.InstalledVersion,
					TargetVersion:       f.FixedVersion,
					HighestSeverity:     f.Severity,
					HasKEV:              f.IsKEV,
					RepresentativeTitle: f.Title,
					SingleCommand:       f.FixCommand,
					FindingIDs:          []string{},
					VulnIDs:             []string{},
					CVEIDs:              []string{},
					Findings:            []SecurityFinding{},
				}
				b.pkgMap[pkgName] = pg
			}
			pg.FindingCount++
			pg.FindingIDs = append(pg.FindingIDs, f.ID)
			pg.Findings = append(pg.Findings, f)
			if securitySeverityRank(f.Severity) > securitySeverityRank(pg.HighestSeverity) {
				pg.HighestSeverity = f.Severity
				pg.RepresentativeTitle = f.Title
			}
			if f.IsKEV {
				if !pg.HasKEV {
					pg.RepresentativeTitle = f.Title
				}
				pg.HasKEV = true
			}
			if pg.CurrentVersion == "" && f.InstalledVersion != "" {
				pg.CurrentVersion = f.InstalledVersion
			}
			if f.FixedVersion != "" {
				if pg.TargetVersion == "" || comparePkgVersion(f.FixedVersion, pg.TargetVersion) > 0 {
					pg.TargetVersion = f.FixedVersion
				}
			}
			if pg.PkgManager == "" && pm != "" {
				pg.PkgManager = pm
			}
			if pg.SingleCommand == "" && strings.TrimSpace(f.FixCommand) != "" {
				pg.SingleCommand = strings.TrimSpace(f.FixCommand)
			}
			if f.VulnID != "" {
				pg.VulnIDs = append(pg.VulnIDs, f.VulnID)
			}
			if strings.HasPrefix(strings.ToUpper(f.VulnID), "CVE-") {
				pg.CVEIDs = append(pg.CVEIDs, strings.ToUpper(f.VulnID))
			}
			for _, alias := range f.CVEIDs {
				if strings.HasPrefix(strings.ToUpper(alias), "CVE-") {
					pg.CVEIDs = append(pg.CVEIDs, strings.ToUpper(alias))
				}
			}
		} else {
			b.plan.BaselineFindings++
			cmdTrim := strings.TrimSpace(f.FixCommand)
			dedupKey := "finding:" + f.ID
			if cmdTrim != "" {
				dedupKey = "cmd:" + cmdTrim
			}
			ba, exists := b.baselineMap[dedupKey]
			if !exists {
				ba = &SecurityBaselineAction{
					FindingIDs:     []string{f.ID},
					VulnID:         f.VulnID,
					Title:          f.Title,
					Severity:       f.Severity,
					FixCommand:     cmdTrim,
					FixExplanation: f.FixExplanation,
					CanAutoFix:     cmdTrim != "",
					Findings:       []SecurityFinding{f},
				}
				b.baselineMap[dedupKey] = ba
				b.baselineList = append(b.baselineList, ba)
			} else {
				ba.FindingIDs = append(ba.FindingIDs, f.ID)
				ba.Findings = append(ba.Findings, f)
				ba.Severity = higherSeverity(ba.Severity, f.Severity)
			}
		}
	}

	result := SecurityRemediationPlan{
		Assets: []SecurityAssetRemediationPlan{},
	}
	for _, b := range buckets {
		var pkgNames []string
		for _, pg := range b.pkgMap {
			pg.VulnIDs = cleanStringList(pg.VulnIDs)
			pg.CVEIDs = cleanStringList(pg.CVEIDs)
			sort.Slice(pg.Findings, func(i, j int) bool {
				if pg.Findings[i].IsKEV != pg.Findings[j].IsKEV {
					return pg.Findings[i].IsKEV
				}
				ri, rj := securitySeverityRank(pg.Findings[i].Severity), securitySeverityRank(pg.Findings[j].Severity)
				if ri != rj {
					return ri > rj
				}
				return pg.Findings[i].VulnID < pg.Findings[j].VulnID
			})
			if pg.PkgManager == "" {
				pg.PkgManager = b.plan.PkgManager
			}
			if pg.SingleCommand == "" && pg.PkgManager != "" {
				pg.SingleCommand, _ = buildPackageUpgradeCommand(pg.PkgManager, pg.PackageName, pg.TargetVersion)
			}
			b.plan.PackageGroups = append(b.plan.PackageGroups, *pg)
			pkgNames = append(pkgNames, pg.PackageName)
		}
		sort.Slice(b.plan.PackageGroups, func(i, j int) bool {
			a, c := b.plan.PackageGroups[i], b.plan.PackageGroups[j]
			if a.HasKEV != c.HasKEV {
				return a.HasKEV
			}
			ra, rc := securitySeverityRank(a.HighestSeverity), securitySeverityRank(c.HighestSeverity)
			if ra != rc {
				return ra > rc
			}
			if a.FindingCount != c.FindingCount {
				return a.FindingCount > c.FindingCount
			}
			return a.PackageName < c.PackageName
		})
		sort.Strings(pkgNames)
		b.plan.PackageNames = pkgNames
		if len(pkgNames) > 0 && b.plan.PkgManager != "" {
			b.plan.MergedPkgCommand, b.plan.MergedPkgExplanation = buildBatchPackageUpgradeCommand(b.plan.PkgManager, pkgNames)
		} else if len(b.plan.PackageGroups) == 1 && b.plan.PackageGroups[0].SingleCommand != "" {
			b.plan.MergedPkgCommand = b.plan.PackageGroups[0].SingleCommand
		}
		for _, ba := range b.baselineList {
			b.plan.BaselineActions = append(b.plan.BaselineActions, *ba)
		}
		sort.Slice(b.plan.BaselineActions, func(i, j int) bool {
			return securitySeverityRank(b.plan.BaselineActions[i].Severity) > securitySeverityRank(b.plan.BaselineActions[j].Severity)
		})

		result.TotalFindings += b.plan.TotalFindings
		result.TotalPackageGroups += len(b.plan.PackageGroups)
		result.TotalBaselineItems += b.plan.BaselineFindings
		if b.plan.MergedPkgCommand != "" {
			result.ResolvableByPkgUpgrade += b.plan.PkgFindings
			result.MergedCommandCount++
		}
		for _, ba := range b.plan.BaselineActions {
			if ba.CanAutoFix {
				result.MergedCommandCount++
			}
		}
		result.Assets = append(result.Assets, b.plan)
	}
	result.TotalAssets = len(result.Assets)
	sort.Slice(result.Assets, func(i, j int) bool {
		a, c := result.Assets[i], result.Assets[j]
		if a.HasKEV != c.HasKEV {
			return a.HasKEV
		}
		ra, rc := securitySeverityRank(a.HighestSeverity), securitySeverityRank(c.HighestSeverity)
		if ra != rc {
			return ra > rc
		}
		if a.TotalFindings != c.TotalFindings {
			return a.TotalFindings > c.TotalFindings
		}
		return a.AssetName < c.AssetName
	})
	return result, nil
}

// ExecuteConsolidatedRemediation executes human-confirmed remediations grouped by asset:
// all selected package vulnerabilities on the same machine are upgraded in ONE package-manager
// command followed by ONE SSH re-verification pass that closes all resolved CVEs together.
func (web *Web) ExecuteConsolidatedRemediation(ctx context.Context, actorSource string, findingIDs []string, commandOverrides map[string]string, confirmed bool) (SecurityConsolidatedResult, error) {
	if !confirmed {
		return SecurityConsolidatedResult{}, fail(400, "批量自动修复必须经过人工明确确认")
	}
	if web.store.MasterPasswordStatus().Locked {
		return SecurityConsolidatedResult{}, ErrMasterLocked
	}
	ids := cleanStringList(findingIDs)
	if len(ids) == 0 || len(ids) > 200 {
		return SecurityConsolidatedResult{}, fail(400, "单次合并修复请选择 1～200 项风险")
	}

	plan, err := web.BuildSecurityRemediationPlan(ctx, SecurityFindingFilter{}, ids)
	if err != nil {
		return SecurityConsolidatedResult{}, err
	}
	if len(plan.Assets) == 0 {
		return SecurityConsolidatedResult{}, fail(404, "未找到待修复的风险记录")
	}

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

	out := SecurityConsolidatedResult{
		Items:        []SecurityFinding{},
		AssetResults: []SecurityAssetExecutionResult{},
	}

	for _, asset := range plan.Assets {
		assetRes := SecurityAssetExecutionResult{
			AssetKey:  asset.AssetKey,
			AssetName: asset.AssetName,
		}
		var summaryParts []string

		// 1. Consolidated package upgrade (ONE SSH command + ONE re-verify for all selected packages on this asset)
		if len(asset.PackageGroups) > 0 {
			cmdToRun := strings.TrimSpace(commandOverrides[asset.AssetKey])
			if cmdToRun == "" {
				cmdToRun = strings.TrimSpace(asset.MergedPkgCommand)
			}
			var pkgFindings []SecurityFinding
			for _, pg := range asset.PackageGroups {
				pkgFindings = append(pkgFindings, pg.Findings...)
			}
			nowStr := time.Now().UTC().Format(time.RFC3339)
			if cmdToRun == "" {
				for _, pf := range pkgFindings {
					assetRes.FailedCount++
					out.FailedCount++
					out.Items = append(out.Items, pf)
				}
				summaryParts = append(summaryParts, "未能生成软件包合并升级命令")
			} else {
				for _, pf := range pkgFindings {
					_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='executing', last_exec_at=? WHERE id=?`, nowStr, pf.ID)
				}
				execCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
				client, _, _, _, dialErr := web.dialSecurityAssetSSH(execCtx, asset.AssetType, asset.AssetID)
				assetRes.ExecutedCommands++
				out.ExecutedCommands++

				if dialErr != nil {
					cancel()
					errOut := "连接资产失败：" + dialErr.Error()
					for _, pf := range pkgFindings {
						_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='failed', last_exec_output=?, last_exec_at=? WHERE id=?`, errOut, nowStr, pf.ID)
						if cur, getErr := web.store.GetSecurityFinding(ctx, pf.ID); getErr == nil {
							out.Items = append(out.Items, cur)
						}
						assetRes.FailedCount++
						out.FailedCount++
					}
					summaryParts = append(summaryParts, errOut)
				} else {
					rawOut, execErr := runSSHCommand(execCtx, client, cmdToRun, 32<<10)
					client.Close()
					cancel()

					cleanOut, _ := redactSensitiveText(strings.TrimSpace(rawOut))
					web.store.logEvent(asset.AssetID, actorSource, fmt.Sprintf("安全中心合并升级 %d 个软件包（%s），覆盖 %d 项漏洞", len(asset.PackageNames), strings.Join(asset.PackageNames, ", "), len(pkgFindings)))

					if execErr != nil {
						failLog := strings.TrimSpace(fmt.Sprintf("[合并升级命令失败] %v\n命令：%s\n%s", execErr, cmdToRun, cleanOut))
						for _, pf := range pkgFindings {
							_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='failed', last_exec_output=?, last_exec_at=? WHERE id=?`, failLog, nowStr, pf.ID)
							if cur, getErr := web.store.GetSecurityFinding(ctx, pf.ID); getErr == nil {
								out.Items = append(out.Items, cur)
							}
							assetRes.FailedCount++
							out.FailedCount++
						}
						summaryParts = append(summaryParts, fmt.Sprintf("合并升级失败：%v", execErr))
					} else {
						// Single re-verification pass for the entire asset!
						verifyFindings, _, verifyErr := web.inspectSSHAsset(ctx, sc, asset.AssetType, asset.AssetID, asset.AssetName, osvSource, customSources, kevMap, defaultSecurityCheckScope())
						verifyAt := time.Now().UTC().Format(time.RFC3339)
						if verifyErr != nil {
							warnLog := strings.TrimSpace(cleanOut + "\n\n[合并复检提示] 合并升级命令已执行成功，但统一复检采集未完成：" + verifyErr.Error())
							for _, pf := range pkgFindings {
								_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='failed', last_exec_output=?, last_exec_at=? WHERE id=?`, warnLog, verifyAt, pf.ID)
								if cur, getErr := web.store.GetSecurityFinding(ctx, pf.ID); getErr == nil {
									out.Items = append(out.Items, cur)
								}
								assetRes.FailedCount++
								out.FailedCount++
							}
							summaryParts = append(summaryParts, "合并升级已执行但复检失败")
						} else {
							presentFP := make(map[string]struct{}, len(verifyFindings))
							for _, vf := range verifyFindings {
								presentFP[vf.Fingerprint] = struct{}{}
							}
							runID := pkgFindings[0].RunID
							// Sync entire asset findings so sibling CVEs of the upgraded packages also close automatically!
							_ = web.store.upsertAssetFindings(ctx, runID, asset.AssetType, asset.AssetID, verifyFindings)

							pkgFixed, pkgFailed := 0, 0
							for _, pf := range pkgFindings {
								if _, still := presentFP[pf.Fingerprint]; still {
									failLog := strings.TrimSpace(cleanOut + "\n\n[合并复检未通过] 合并升级执行完毕，但复检仍检测到该漏洞，请确认软件源是否已提供修复版本。")
									_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='failed', last_exec_output=?, last_exec_at=? WHERE id=?`, failLog, verifyAt, pf.ID)
									pkgFailed++
									assetRes.FailedCount++
									out.FailedCount++
								} else {
									passLog := strings.TrimSpace(fmt.Sprintf("[合并升级 %d 个软件包：%s]\n%s\n\n[自动复检通过] 单次统一采集验证确认该漏洞已消除。", len(asset.PackageNames), strings.Join(asset.PackageNames, ", "), cleanOut))
									_, _ = web.store.db.ExecContext(ctx, `UPDATE security_findings SET status='fixed', last_exec_output=?, last_exec_at=?, verified_at=? WHERE id=?`, passLog, verifyAt, verifyAt, pf.ID)
									web.store.deleteNotifyState(ctx, "finding:"+pf.Fingerprint)
									pkgFixed++
									assetRes.FixedCount++
									out.FixedCount++
								}
								if cur, getErr := web.store.GetSecurityFinding(ctx, pf.ID); getErr == nil {
									out.Items = append(out.Items, cur)
								}
							}
							summaryParts = append(summaryParts, fmt.Sprintf("1 次合并升级（%s）：修复 %d 项，未通过 %d 项", strings.Join(asset.PackageNames, ", "), pkgFixed, pkgFailed))
						}
					}
				}
			}
		}

		// 2. Deduplicated baseline / custom actions on this asset
		for _, ba := range asset.BaselineActions {
			if len(ba.FindingIDs) == 0 {
				continue
			}
			primaryID := ba.FindingIDs[0]
			assetRes.ExecutedCommands++
			out.ExecutedCommands++
			item, remErr := web.RemediateSecurityFinding(ctx, actorSource, primaryID, ba.FixCommand, true)
			if remErr != nil {
				for _, fid := range ba.FindingIDs {
					assetRes.FailedCount++
					out.FailedCount++
					if cur, getErr := web.store.GetSecurityFinding(ctx, fid); getErr == nil {
						out.Items = append(out.Items, cur)
					}
				}
				continue
			}
			for _, fid := range ba.FindingIDs {
				cur := item
				if fid != primaryID {
					if fetched, getErr := web.store.GetSecurityFinding(ctx, fid); getErr == nil {
						cur = fetched
					}
				}
				if cur.Status == "fixed" {
					assetRes.FixedCount++
					out.FixedCount++
				} else {
					assetRes.FailedCount++
					out.FailedCount++
				}
				out.Items = append(out.Items, cur)
			}
			summaryParts = append(summaryParts, fmt.Sprintf("基线项 %s：%s", ba.VulnID, item.Status))
		}

		assetRes.Summary = strings.Join(summaryParts, "；")
		out.AssetResults = append(out.AssetResults, assetRes)
	}

	web.NotifySecurityRemediation(ctx, out.Items)
	return out, nil
}

func (web *Web) securityRemediationPlanHandler(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs       []string `json:"ids"`
		Status    string   `json:"status"`
		Severity  string   `json:"severity"`
		Category  string   `json:"category"`
		AssetType string   `json:"asset_type"`
		AssetID   string   `json:"asset_id"`
		KEVOnly   bool     `json:"kev_only"`
		Query     string   `json:"query"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(w, r, &in); err != nil {
			apiError(w, 400, err.Error())
			return
		}
	}
	filter := SecurityFindingFilter{
		Status:    strings.TrimSpace(in.Status),
		Severity:  strings.TrimSpace(in.Severity),
		Category:  strings.TrimSpace(in.Category),
		AssetType: strings.TrimSpace(in.AssetType),
		AssetID:   strings.TrimSpace(in.AssetID),
		KEVOnly:   in.KEVOnly,
		Query:     strings.TrimSpace(in.Query),
	}
	plan, err := web.BuildSecurityRemediationPlan(r.Context(), filter, in.IDs)
	if err != nil {
		apiError(w, 500, err.Error())
		return
	}
	jsonResponse(w, 200, plan)
}
