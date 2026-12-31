package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	securityInspectScopeKey           = "security_inspect_scope_v1"
	defaultSecurityInspectConcurrency = 4
	maxSecurityInspectConcurrency     = 20
)

func normalizeSecurityConcurrency(n int) int {
	if n <= 0 {
		return defaultSecurityInspectConcurrency
	}
	if n > maxSecurityInspectConcurrency {
		return maxSecurityInspectConcurrency
	}
	return n
}

// SecurityCheckScope defines what categories, severity threshold, and package scope an inspection checks.
type SecurityCheckScope struct {
	OSVPackages     bool     `json:"osv_packages"`
	CISAKEV         bool     `json:"cisa_kev"`
	DistroUpgrades  bool     `json:"distro_upgrades"`
	HostBaseline    bool     `json:"host_baseline"`
	GatewayBaseline bool     `json:"gateway_baseline"`
	CustomRules     bool     `json:"custom_rules"`
	MinSeverity     string   `json:"min_severity"` // "low" | "medium" | "high" | "critical"
	KEVOnly         bool     `json:"kev_only"`
	PackageScope    string   `json:"package_scope"` // "priority" | "all" | "custom"
	PackageNames    []string `json:"package_names"`
}

// SecurityInspectionScope stores the administrator's explicit target & vulnerability check scope.
type SecurityInspectionScope struct {
	Configured     bool               `json:"configured"`
	IncludeGateway bool               `json:"include_gateway"`
	TargetMode     string             `json:"target_mode"` // "none" | "all" | "tags" | "ids"
	TargetTags     []string           `json:"target_tags"`
	TargetIDs      []string           `json:"target_ids"`
	TunnelMode     string             `json:"tunnel_mode"` // "none" | "all" | "ids"
	TunnelIDs      []string           `json:"tunnel_ids"`
	Concurrency    int                `json:"concurrency"` // 1..20, default 4
	CheckScope     SecurityCheckScope `json:"check_scope"`
	UpdatedAt      string             `json:"updated_at,omitempty"`
}

// SecurityInspectProgress reports live progress of an active or recently finished inspection.
type SecurityInspectProgress struct {
	Running         bool     `json:"running"`
	RunID           string   `json:"run_id,omitempty"`
	PolicyName      string   `json:"policy_name,omitempty"`
	TriggerType     string   `json:"trigger_type,omitempty"`
	Phase           string   `json:"phase,omitempty"` // "preparing" | "gateway" | "targets" | "tunnels" | "ai_triage" | "notifying" | "completed"
	CurrentAsset    string   `json:"current_asset,omitempty"`
	CurrentStep     string   `json:"current_step,omitempty"`
	TotalAssets     int      `json:"total_assets"`
	CompletedAssets int      `json:"completed_assets"`
	FailedAssets    int      `json:"failed_assets"`
	FindingsSoFar   int      `json:"findings_so_far"`
	WarningCount    int      `json:"warning_count"`
	StartedAt       string   `json:"started_at,omitempty"`
	FinishedAt      string   `json:"finished_at,omitempty"`
	Logs            []string `json:"logs,omitempty"`
}

// SecurityIntelItem is a browsable vulnerability / rule entry inside a vulnerability feed.
type SecurityIntelItem struct {
	SourceID      string `json:"source_id"`
	SourceName    string `json:"source_name,omitempty"`
	SourceKind    string `json:"source_kind,omitempty"`
	ItemID        string `json:"item_id"`
	CVEID         string `json:"cve_id,omitempty"`
	Title         string `json:"title"`
	Severity      string `json:"severity"`
	Product       string `json:"product,omitempty"`
	Description   string `json:"description,omitempty"`
	Remediation   string `json:"remediation,omitempty"`
	IsKEV         bool   `json:"is_kev"`
	PublishedDate string `json:"published_date,omitempty"`
	DueDate       string `json:"due_date,omitempty"`
	AIAssessment  string `json:"ai_assessment,omitempty"`
	FirstSeenAt   string `json:"first_seen_at"`
	UpdatedAt     string `json:"updated_at"`
}

type SecurityIntelFilter struct {
	SourceID string
	Query    string
	Window   string // "all" | "daily" | "monthly"
	Page     int
	PageSize int
}

type SecurityIntelPage struct {
	Items        []SecurityIntelItem `json:"items"`
	Total        int                 `json:"total"`
	Page         int                 `json:"page"`
	PageSize     int                 `json:"page_size"`
	DailyAdded   int                 `json:"daily_added"`
	MonthlyAdded int                 `json:"monthly_added"`
}

func defaultSecurityCheckScope() SecurityCheckScope {
	return SecurityCheckScope{
		OSVPackages:     true,
		CISAKEV:         true,
		DistroUpgrades:  true,
		HostBaseline:    true,
		GatewayBaseline: true,
		CustomRules:     true,
		MinSeverity:     "low",
		KEVOnly:         false,
		PackageScope:    "priority",
		PackageNames:    []string{},
	}
}

func defaultSecurityInspectionScope() SecurityInspectionScope {
	return SecurityInspectionScope{
		Configured:     false,
		IncludeGateway: false,
		TargetMode:     "none",
		TargetTags:     []string{},
		TargetIDs:      []string{},
		TunnelMode:     "none",
		TunnelIDs:      []string{},
		Concurrency:    defaultSecurityInspectConcurrency,
		CheckScope:     defaultSecurityCheckScope(),
	}
}

func normalizeSecurityCheckScope(in SecurityCheckScope) (SecurityCheckScope, error) {
	out := in
	if !out.OSVPackages && !out.CISAKEV && !out.DistroUpgrades && !out.HostBaseline && !out.GatewayBaseline && !out.CustomRules {
		return SecurityCheckScope{}, fail(400, "漏洞检测范围至少需要勾选一项检测类别")
	}
	switch strings.ToLower(strings.TrimSpace(out.MinSeverity)) {
	case "", "low":
		out.MinSeverity = "low"
	case "medium":
		out.MinSeverity = "medium"
	case "high":
		out.MinSeverity = "high"
	case "critical":
		out.MinSeverity = "critical"
	default:
		return SecurityCheckScope{}, fail(400, "最低风险级别设置无效")
	}
	switch strings.ToLower(strings.TrimSpace(out.PackageScope)) {
	case "", "priority":
		out.PackageScope = "priority"
	case "all":
		out.PackageScope = "all"
	case "custom":
		out.PackageScope = "custom"
	default:
		return SecurityCheckScope{}, fail(400, "软件包检测范围无效")
	}
	out.PackageNames = cleanStringList(out.PackageNames)
	if out.PackageScope == "custom" && len(out.PackageNames) == 0 {
		return SecurityCheckScope{}, fail(400, "自定义软件包检测范围时请至少填写一个软件包名称")
	}
	return out, nil
}

func (s *Store) GetSecurityInspectionScope(ctx context.Context) (SecurityInspectionScope, error) {
	out := defaultSecurityInspectionScope()
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name=?`, securityInspectScopeKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return defaultSecurityInspectionScope(), nil
	}
	if out.TargetTags == nil {
		out.TargetTags = []string{}
	}
	if out.TargetIDs == nil {
		out.TargetIDs = []string{}
	}
	if out.TunnelIDs == nil {
		out.TunnelIDs = []string{}
	}
	if out.CheckScope.PackageNames == nil {
		out.CheckScope.PackageNames = []string{}
	}
	if out.CheckScope.MinSeverity == "" {
		out.CheckScope = defaultSecurityCheckScope()
	}
	out.Concurrency = normalizeSecurityConcurrency(out.Concurrency)
	return out, nil
}

func (s *Store) SaveSecurityInspectionScope(ctx context.Context, in SecurityInspectionScope) (SecurityInspectionScope, error) {
	targetMode := strings.TrimSpace(in.TargetMode)
	if targetMode == "" {
		targetMode = "none"
	}
	switch targetMode {
	case "none", "all", "tags", "ids":
	default:
		return SecurityInspectionScope{}, fail(400, "SSH 目标巡检范围无效")
	}

	tunnelMode := strings.TrimSpace(in.TunnelMode)
	if tunnelMode == "" {
		tunnelMode = "none"
	}
	switch tunnelMode {
	case "none", "all", "ids":
	default:
		return SecurityInspectionScope{}, fail(400, "反连通道巡检范围无效")
	}

	if !in.IncludeGateway && targetMode == "none" && tunnelMode == "none" {
		return SecurityInspectionScope{}, fail(400, "请至少指定一种巡检目标范围（SSH 服务器、反连通道或网关自身基线）")
	}

	targetTags := cleanStringList(in.TargetTags)
	targetIDs := cleanStringList(in.TargetIDs)
	tunnelIDs := cleanStringList(in.TunnelIDs)
	if targetMode == "tags" && len(targetTags) == 0 {
		return SecurityInspectionScope{}, fail(400, "按分组/标签巡检时请至少选择一个标签")
	}
	if targetMode == "ids" && len(targetIDs) == 0 {
		return SecurityInspectionScope{}, fail(400, "按指定服务器巡检时请至少选择一台服务器")
	}
	if tunnelMode == "ids" && len(tunnelIDs) == 0 {
		return SecurityInspectionScope{}, fail(400, "按指定反连通道巡检时请至少选择一个通道")
	}

	checkScope, err := normalizeSecurityCheckScope(in.CheckScope)
	if err != nil {
		return SecurityInspectionScope{}, err
	}

	next := SecurityInspectionScope{
		Configured:     true,
		IncludeGateway: in.IncludeGateway,
		TargetMode:     targetMode,
		TargetTags:     targetTags,
		TargetIDs:      targetIDs,
		TunnelMode:     tunnelMode,
		TunnelIDs:      tunnelIDs,
		Concurrency:    normalizeSecurityConcurrency(in.Concurrency),
		CheckScope:     checkScope,
		UpdatedAt:      time.Now().UTC().Format(time.RFC3339),
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return SecurityInspectionScope{}, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings(name, value) VALUES(?, ?)
ON CONFLICT(name) DO UPDATE SET value=excluded.value`, securityInspectScopeKey, raw)
	if err != nil {
		return SecurityInspectionScope{}, err
	}
	return next, nil
}

// Progress tracking helpers on SecurityCenterManager

func (sc *SecurityCenterManager) getProgress() SecurityInspectProgress {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	p := sc.progress
	if len(sc.progress.Logs) > 0 {
		p.Logs = append([]string(nil), sc.progress.Logs...)
	}
	return p
}

func (sc *SecurityCenterManager) initProgress(runID, policyName, triggerType string, totalAssets int) {
	now := time.Now().UTC()
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.progress = SecurityInspectProgress{
		Running:     true,
		RunID:       runID,
		PolicyName:  policyName,
		TriggerType: triggerType,
		Phase:       "preparing",
		CurrentStep: "正在加载漏洞情报源与待巡检资产清单...",
		TotalAssets: totalAssets,
		StartedAt:   now.Format(time.RFC3339),
		Logs:        []string{fmt.Sprintf("[%s] 开始执行安全巡检：%s", now.Format("15:04:05"), defaultIfEmpty(policyName, "安全巡检"))},
	}
}

func (sc *SecurityCenterManager) setProgressTotal(total int) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.progress.TotalAssets = total
}

func (sc *SecurityCenterManager) updateProgress(phase, currentAsset, currentStep string, completed, failed, findingsSoFar int, logLine string) {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if phase != "" {
		sc.progress.Phase = phase
	}
	sc.progress.CurrentAsset = currentAsset
	sc.progress.CurrentStep = currentStep
	if completed >= 0 {
		sc.progress.CompletedAssets = completed
	}
	if failed >= 0 {
		sc.progress.FailedAssets = failed
	}
	if findingsSoFar >= 0 {
		sc.progress.FindingsSoFar = findingsSoFar
	}
	if logLine != "" {
		ts := time.Now().UTC().Format("15:04:05")
		sc.progress.Logs = append(sc.progress.Logs, fmt.Sprintf("[%s] %s", ts, logLine))
		if len(sc.progress.Logs) > 25 {
			sc.progress.Logs = sc.progress.Logs[len(sc.progress.Logs)-25:]
		}
	}
}

func (sc *SecurityCenterManager) finishProgress(summary string, completed, failed, findingsTotal, warningsTotal int) {
	now := time.Now().UTC()
	sc.mu.Lock()
	defer sc.mu.Unlock()
	sc.progress.Running = false
	sc.progress.Phase = "completed"
	sc.progress.CurrentAsset = ""
	sc.progress.CurrentStep = summary
	sc.progress.CompletedAssets = completed
	sc.progress.FailedAssets = failed
	sc.progress.FindingsSoFar = findingsTotal
	sc.progress.WarningCount = warningsTotal
	sc.progress.FinishedAt = now.Format(time.RFC3339)
	if summary != "" {
		sc.progress.Logs = append(sc.progress.Logs, fmt.Sprintf("[%s] 巡检完成：%s", now.Format("15:04:05"), summary))
		if len(sc.progress.Logs) > 25 {
			sc.progress.Logs = sc.progress.Logs[len(sc.progress.Logs)-25:]
		}
	}
}

// Vulnerability Intelligence Catalog Storage & Daily / Monthly Stats

func normalizePublishedDate(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= 10 {
		cand := s[:10]
		if _, err := time.Parse("2006-01-02", cand); err == nil {
			return cand
		}
	}
	return ""
}

func (s *Store) replaceSourceIntelItems(ctx context.Context, sourceID string, items []SecurityIntelItem) error {
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	existingFirstSeen := make(map[string]string)
	rows, err := tx.QueryContext(ctx, `SELECT item_id, first_seen_at FROM security_intel_items WHERE source_id=?`, sourceID)
	if err == nil {
		for rows.Next() {
			var itemID, fs string
			if rows.Scan(&itemID, &fs) == nil {
				existingFirstSeen[itemID] = fs
			}
		}
		rows.Close()
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM security_intel_items WHERE source_id=?`, sourceID); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO security_intel_items(
 source_id, item_id, cve_id, title, severity, product, description, remediation, is_kev, published_date, due_date, first_seen_at, updated_at
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, it := range items {
		itemID := strings.TrimSpace(it.ItemID)
		if itemID == "" {
			continue
		}
		fs := existingFirstSeen[itemID]
		if fs == "" {
			fs = now
		}
		pub := normalizePublishedDate(it.PublishedDate)
		if _, err := stmt.ExecContext(ctx,
			sourceID, itemID, strings.ToUpper(strings.TrimSpace(it.CVEID)),
			truncateString(strings.TrimSpace(it.Title), 240),
			normalizeSecuritySeverity(it.Severity),
			truncateString(strings.TrimSpace(it.Product), 180),
			truncateString(strings.TrimSpace(it.Description), 800),
			truncateString(strings.TrimSpace(it.Remediation), 400),
			aiBoolInt(it.IsKEV), pub, strings.TrimSpace(it.DueDate), fs, now,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) upsertSourceIntelItems(ctx context.Context, sourceID string, items []SecurityIntelItem) (int, error) {
	if len(items) == 0 {
		var total int
		_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM security_intel_items WHERE source_id=?`, sourceID).Scan(&total)
		return total, nil
	}
	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `INSERT INTO security_intel_items(
 source_id, item_id, cve_id, title, severity, product, description, remediation, is_kev, published_date, due_date, first_seen_at, updated_at
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(source_id, item_id) DO UPDATE SET
 cve_id=excluded.cve_id,
 title=excluded.title,
 severity=excluded.severity,
 product=CASE WHEN excluded.product != '' THEN excluded.product ELSE security_intel_items.product END,
 description=CASE WHEN excluded.description != '' THEN excluded.description ELSE security_intel_items.description END,
 remediation=CASE WHEN excluded.remediation != '' THEN excluded.remediation ELSE security_intel_items.remediation END,
 is_kev=CASE WHEN excluded.is_kev != 0 THEN 1 ELSE security_intel_items.is_kev END,
 published_date=CASE WHEN excluded.published_date != '' THEN excluded.published_date ELSE security_intel_items.published_date END,
 due_date=CASE WHEN excluded.due_date != '' THEN excluded.due_date ELSE security_intel_items.due_date END,
 updated_at=excluded.updated_at`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()

	for _, it := range items {
		itemID := strings.TrimSpace(it.ItemID)
		if itemID == "" {
			continue
		}
		pub := normalizePublishedDate(it.PublishedDate)
		if _, err := stmt.ExecContext(ctx,
			sourceID, itemID, strings.ToUpper(strings.TrimSpace(it.CVEID)),
			truncateString(strings.TrimSpace(it.Title), 240),
			normalizeSecuritySeverity(it.Severity),
			truncateString(strings.TrimSpace(it.Product), 180),
			truncateString(strings.TrimSpace(it.Description), 800),
			truncateString(strings.TrimSpace(it.Remediation), 400),
			aiBoolInt(it.IsKEV), pub, strings.TrimSpace(it.DueDate), now, now,
		); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	var total int
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM security_intel_items WHERE source_id=?`, sourceID).Scan(&total)
	return total, nil
}

func intelCutoffs(now time.Time) (dayDate, monthDate, dayRFC, monthRFC string) {
	u := now.UTC()
	dayDate = u.Add(-24 * time.Hour).Format("2006-01-02")
	monthDate = u.AddDate(0, 0, -30).Format("2006-01-02")
	dayRFC = u.Add(-24 * time.Hour).Format(time.RFC3339)
	monthRFC = u.AddDate(0, 0, -30).Format(time.RFC3339)
	return
}

func (s *Store) computeSourceIntelStats(ctx context.Context) map[string][3]int {
	dayDate, monthDate, dayRFC, monthRFC := intelCutoffs(time.Now())
	rows, err := s.db.QueryContext(ctx, `SELECT
 source_id,
 count(*),
 sum(CASE WHEN (published_date != '' AND published_date >= ?) OR (published_date = '' AND first_seen_at >= ?) THEN 1 ELSE 0 END),
 sum(CASE WHEN (published_date != '' AND published_date >= ?) OR (published_date = '' AND first_seen_at >= ?) THEN 1 ELSE 0 END)
FROM security_intel_items
GROUP BY source_id`, dayDate, dayRFC, monthDate, monthRFC)
	out := make(map[string][3]int)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var sid string
		var total, daily, monthly sql.NullInt64
		if rows.Scan(&sid, &total, &daily, &monthly) == nil {
			out[sid] = [3]int{int(total.Int64), int(daily.Int64), int(monthly.Int64)}
		}
	}
	return out
}

func (s *Store) ListSecurityIntelItems(ctx context.Context, filter SecurityIntelFilter) (SecurityIntelPage, error) {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize <= 0 || pageSize > 100 {
		pageSize = 20
	}
	dayDate, monthDate, dayRFC, monthRFC := intelCutoffs(time.Now())

	var where []string
	var args []any
	if sid := strings.TrimSpace(filter.SourceID); sid != "" && sid != "all" {
		where = append(where, "i.source_id = ?")
		args = append(args, sid)
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		where = append(where, "(lower(i.item_id) LIKE ? OR lower(i.cve_id) LIKE ? OR lower(i.title) LIKE ? OR lower(i.product) LIKE ? OR lower(i.description) LIKE ?)")
		args = append(args, like, like, like, like, like)
	}

	// Compute daily / monthly counts for the current source/query filter (before applying window filter).
	baseWhere := ""
	if len(where) > 0 {
		baseWhere = " WHERE " + strings.Join(where, " AND ")
	}
	var dailyCnt, monthlyCnt sql.NullInt64
	statArgs := append([]any{dayDate, dayRFC, monthDate, monthRFC}, args...)
	_ = s.db.QueryRowContext(ctx, `SELECT
 sum(CASE WHEN (i.published_date != '' AND i.published_date >= ?) OR (i.published_date = '' AND i.first_seen_at >= ?) THEN 1 ELSE 0 END),
 sum(CASE WHEN (i.published_date != '' AND i.published_date >= ?) OR (i.published_date = '' AND i.first_seen_at >= ?) THEN 1 ELSE 0 END)
FROM security_intel_items i`+baseWhere, statArgs...).Scan(&dailyCnt, &monthlyCnt)

	switch strings.ToLower(strings.TrimSpace(filter.Window)) {
	case "daily":
		where = append(where, "((i.published_date != '' AND i.published_date >= ?) OR (i.published_date = '' AND i.first_seen_at >= ?))")
		args = append(args, dayDate, dayRFC)
	case "monthly":
		where = append(where, "((i.published_date != '' AND i.published_date >= ?) OR (i.published_date = '' AND i.first_seen_at >= ?))")
		args = append(args, monthDate, monthRFC)
	}

	fullWhere := ""
	if len(where) > 0 {
		fullWhere = " WHERE " + strings.Join(where, " AND ")
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM security_intel_items i`+fullWhere, args...).Scan(&total); err != nil {
		return SecurityIntelPage{}, err
	}

	offset := (page - 1) * pageSize
	queryArgs := append(append([]any(nil), args...), pageSize, offset)
	rows, err := s.db.QueryContext(ctx, `SELECT
 i.source_id, COALESCE(s.name, i.source_id), COALESCE(s.kind, ''),
 i.item_id, i.cve_id, i.title, i.severity, i.product, i.description, i.remediation,
 i.is_kev, i.published_date, i.due_date, i.first_seen_at, i.updated_at
FROM security_intel_items i
LEFT JOIN security_sources s ON s.id = i.source_id`+fullWhere+`
ORDER BY CASE WHEN i.published_date != '' THEN i.published_date ELSE substr(i.first_seen_at, 1, 10) END DESC, i.first_seen_at DESC, i.item_id ASC
LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return SecurityIntelPage{}, err
	}
	defer rows.Close()

	items := []SecurityIntelItem{}
	for rows.Next() {
		var it SecurityIntelItem
		var isKEV int
		if err := rows.Scan(
			&it.SourceID, &it.SourceName, &it.SourceKind,
			&it.ItemID, &it.CVEID, &it.Title, &it.Severity, &it.Product, &it.Description, &it.Remediation,
			&isKEV, &it.PublishedDate, &it.DueDate, &it.FirstSeenAt, &it.UpdatedAt,
		); err != nil {
			return SecurityIntelPage{}, err
		}
		it.IsKEV = isKEV != 0
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return SecurityIntelPage{}, err
	}
	// Enrich items with shared AI Chinese translation/assessment cache if available.
	for idx := range items {
		dummy := SecurityFinding{VulnID: items[idx].ItemID}
		if items[idx].CVEID != "" {
			dummy.CVEIDs = []string{items[idx].CVEID}
		}
		items[idx].AIAssessment = s.lookupSharedAIAssessment(ctx, dummy)
	}
	return SecurityIntelPage{
		Items:        items,
		Total:        total,
		Page:         page,
		PageSize:     pageSize,
		DailyAdded:   int(dailyCnt.Int64),
		MonthlyAdded: int(monthlyCnt.Int64),
	}, nil
}

func (s *Store) GetSecurityIntelItem(ctx context.Context, sourceID, itemID string) (SecurityIntelItem, error) {
	row := s.db.QueryRowContext(ctx, `SELECT
 i.source_id, COALESCE(s.name, i.source_id), COALESCE(s.kind, ''),
 i.item_id, i.cve_id, i.title, i.severity, i.product, i.description, i.remediation,
 i.is_kev, i.published_date, i.due_date, i.first_seen_at, i.updated_at
FROM security_intel_items i
LEFT JOIN security_sources s ON s.id = i.source_id
WHERE i.source_id = ? AND i.item_id = ?`, strings.TrimSpace(sourceID), strings.TrimSpace(itemID))
	var it SecurityIntelItem
	var isKEV int
	if err := row.Scan(
		&it.SourceID, &it.SourceName, &it.SourceKind,
		&it.ItemID, &it.CVEID, &it.Title, &it.Severity, &it.Product, &it.Description, &it.Remediation,
		&isKEV, &it.PublishedDate, &it.DueDate, &it.FirstSeenAt, &it.UpdatedAt,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return SecurityIntelItem{}, fail(404, "漏洞情报条目不存在")
		}
		return SecurityIntelItem{}, err
	}
	it.IsKEV = isKEV != 0
	dummy := SecurityFinding{VulnID: it.ItemID}
	if it.CVEID != "" {
		dummy.CVEIDs = []string{it.CVEID}
	}
	it.AIAssessment = s.lookupSharedAIAssessment(ctx, dummy)
	return it, nil
}

func customRulesToIntelItems(sourceID string, rules []SecurityCustomRule) []SecurityIntelItem {
	items := make([]SecurityIntelItem, 0, len(rules))
	for _, r := range rules {
		prod := r.Package
		if prod == "" {
			prod = r.TargetField
		}
		if r.OS != "" {
			if prod != "" {
				prod = r.OS + " / " + prod
			} else {
				prod = r.OS
			}
		}
		rem := r.FixExplanation
		if rem == "" {
			rem = r.FixCommand
		}
		items = append(items, SecurityIntelItem{
			SourceID:      sourceID,
			ItemID:        r.ID,
			CVEID:         r.CVE,
			Title:         r.Title,
			Severity:      r.Severity,
			Product:       prod,
			Description:   r.Description,
			Remediation:   rem,
			PublishedDate: r.DateAdded,
		})
	}
	return items
}

// HTTP Handlers for Scope, Live Progress, and Vulnerability Intel Catalog

func (web *Web) getSecurityScopeHandler(w http.ResponseWriter, r *http.Request) {
	scope, err := web.store.GetSecurityInspectionScope(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"scope": scope})
}

func (web *Web) saveSecurityScopeHandler(w http.ResponseWriter, r *http.Request) {
	var in SecurityInspectionScope
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	scope, err := web.store.SaveSecurityInspectionScope(r.Context(), in)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("security-center", sourceIP(r), "安全巡检目标与漏洞检测范围已更新")
	jsonResponse(w, 200, map[string]any{"scope": scope})
}

func (web *Web) getSecurityProgressHandler(w http.ResponseWriter, r *http.Request) {
	sc := web.store.securityCenter(web.ctx)
	jsonResponse(w, 200, map[string]any{"progress": sc.getProgress()})
}

func (web *Web) listSecurityIntelHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	pageSize, _ := strconv.Atoi(q.Get("page_size"))
	res, err := web.store.ListSecurityIntelItems(r.Context(), SecurityIntelFilter{
		SourceID: q.Get("source_id"),
		Query:    q.Get("q"),
		Window:   q.Get("window"),
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, res)
}

func (web *Web) aiTranslateSecurityIntelHandler(w http.ResponseWriter, r *http.Request) {
	if web.store.MasterPasswordStatus().Locked {
		machineFailure(w, ErrMasterLocked)
		return
	}
	var in struct {
		SourceID string `json:"source_id"`
		ItemID   string `json:"item_id"`
		ModelID  string `json:"model_id,omitempty"`
		Force    bool   `json:"force,omitempty"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	item, err := web.store.GetSecurityIntelItem(r.Context(), in.SourceID, in.ItemID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	dummy := SecurityFinding{VulnID: item.ItemID}
	if item.CVEID != "" {
		dummy.CVEIDs = []string{item.CVEID}
	}
	if !in.Force && item.AIAssessment != "" {
		jsonResponse(w, 200, map[string]any{"item": item})
		return
	}

	model, cfg, err := web.store.resolveAIModel(r.Context(), strings.TrimSpace(in.ModelID))
	if err != nil {
		machineFailure(w, err)
		return
	}
	aiCtx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()

	prompt := fmt.Sprintf(`请将以下安全漏洞情报翻译并整理为简明中文说明（250 字以内）：
- 编号：%s（CVE：%s，CISA KEV 在野利用：%v）
- 级别：%s
- 受影响产品/组件：%s
- 原文标题：%s
- 原文描述：%s
- 处置要求：%s

请按以下结构输出：
1. 中文概述与漏洞成因；
2. 危害与利用风险；
3. 推荐排查与修复动作。`,
		item.ItemID, defaultIfEmpty(item.CVEID, "无"), item.IsKEV,
		item.Severity, defaultIfEmpty(item.Product, "未知"),
		item.Title, defaultIfEmpty(item.Description, "无"), defaultIfEmpty(item.Remediation, "无"),
	)

	res, err := runAIRuntime(aiCtx, aiRunRequest{
		EngineMode:   cfg.EngineMode,
		PiPath:       cfg.PiPath,
		Model:        model,
		Thinking:     "off",
		SystemPrompt: "你是资深漏洞情报分析专家。请准确将英文漏洞情报翻译并归纳为专业、易懂的中文安全说明，不输出多余客套话。",
		UserPrompt:   prompt,
	})
	if err != nil {
		machineFailure(w, fail(502, "调用 AI 中文翻译失败："+err.Error()))
		return
	}
	cleanText, _ := redactSensitiveText(strings.TrimSpace(res.Text))
	if cleanText == "" {
		machineFailure(w, fail(502, "AI 未返回有效中文翻译内容"))
		return
	}
	_ = web.store.saveSharedAIAssessment(r.Context(), dummy, cleanText)
	item.AIAssessment = cleanText
	jsonResponse(w, 200, map[string]any{"item": item})
}
