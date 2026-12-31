package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	defaultOSVQueryBatchURL = "https://api.osv.dev/v1/querybatch"
	defaultCISAKEVFeedURL   = "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"
)

type SecuritySource struct {
	ID         string               `json:"id"`
	Name       string               `json:"name"`
	Kind       string               `json:"kind"` // "osv" | "cisa_kev" | "custom_url" | "custom_json"
	URL        string               `json:"url"`
	Rules      []SecurityCustomRule `json:"rules,omitempty"`
	Enabled    bool                 `json:"enabled"`
	Builtin    bool                 `json:"builtin"`
	LastSyncAt   string               `json:"last_sync_at,omitempty"`
	LastError    string               `json:"last_error,omitempty"`
	ItemCount    int                  `json:"item_count"`
	DailyAdded   int                  `json:"daily_added"`
	MonthlyAdded int                  `json:"monthly_added"`
	CreatedAt    string               `json:"created_at"`
	UpdatedAt    string               `json:"updated_at"`
}

type SecuritySourceInput struct {
	ID      string               `json:"id,omitempty"`
	Name    string               `json:"name"`
	Kind    string               `json:"kind"`
	URL     string               `json:"url,omitempty"`
	Rules   []SecurityCustomRule `json:"rules,omitempty"`
	Enabled *bool                `json:"enabled,omitempty"`
}

type SecurityCustomRule struct {
	ID             string `json:"id"`
	CVE            string `json:"cve,omitempty"`
	Title          string `json:"title"`
	Severity       string `json:"severity"` // "critical" | "high" | "medium" | "low"
	Description    string `json:"description,omitempty"`
	OS             string `json:"os,omitempty"`      // "" | "linux" | "windows" | distro substring (e.g. "ubuntu", "debian", "alpine")
	Package        string `json:"package,omitempty"` // package name to match
	VersionLT      string `json:"version_lt,omitempty"`
	TargetField    string `json:"target_field,omitempty"` // "sshd_config" | "kernel" | "ports" | "os_release" | "users"
	MatchRegex     string `json:"match_regex,omitempty"`
	NotMatchRegex  string `json:"not_match_regex,omitempty"`
	FixCommand     string `json:"fix_command,omitempty"`
	FixExplanation string `json:"fix_explanation,omitempty"`
	DateAdded      string `json:"date_added,omitempty"`
}

type SecurityKEVEntry struct {
	CVEID          string `json:"cve_id"`
	Vendor         string `json:"vendor"`
	Product        string `json:"product"`
	Name           string `json:"name"`
	Description    string `json:"description"`
	RequiredAction string `json:"required_action"`
	DateAdded      string `json:"date_added"`
	DueDate        string `json:"due_date"`
	RansomwareUse  string `json:"ransomware_use"`
}

type SecurityPolicy struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Enabled         bool     `json:"enabled"`
	IntervalMinutes int      `json:"interval_minutes"`
	IncludeGateway  bool     `json:"include_gateway"`
	TargetMode      string   `json:"target_mode"` // "none" | "all" | "tags" | "ids"
	TargetTags      []string `json:"target_tags"`
	TargetIDs       []string `json:"target_ids"`
	TunnelMode      string   `json:"tunnel_mode"` // "none" | "all" | "ids"
	TunnelIDs       []string `json:"tunnel_ids"`
	AIAssist        bool     `json:"ai_assist"`
	AIModelID       string   `json:"ai_model_id,omitempty"`
	LastRunAt       string   `json:"last_run_at,omitempty"`
	NextRunAt       string   `json:"next_run_at,omitempty"`
	LastRunID       string   `json:"last_run_id,omitempty"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
}

type SecurityPolicyInput struct {
	ID              string   `json:"id,omitempty"`
	Name            string   `json:"name"`
	Enabled         bool     `json:"enabled"`
	IntervalMinutes int      `json:"interval_minutes"`
	IncludeGateway  bool     `json:"include_gateway"`
	TargetMode      string   `json:"target_mode"`
	TargetTags      []string `json:"target_tags,omitempty"`
	TargetIDs       []string `json:"target_ids,omitempty"`
	TunnelMode      string   `json:"tunnel_mode"`
	TunnelIDs       []string `json:"tunnel_ids,omitempty"`
	AIAssist        bool     `json:"ai_assist"`
	AIModelID       string   `json:"ai_model_id,omitempty"`
}

type SecurityAuditCheck struct {
	Key          string   `json:"key"`
	Status       string   `json:"status"` // "passed" | "finding" | "warning" | "skipped"
	FindingCount int      `json:"finding_count,omitempty"`
	DetailCode   string   `json:"detail_code,omitempty"`
	Args         []string `json:"args,omitempty"`
	Detail       string   `json:"detail,omitempty"`
}

type SecurityAssetAudit struct {
	AssetType         string               `json:"asset_type"` // "gateway" | "target" | "tunnel"
	AssetID           string               `json:"asset_id"`
	AssetName         string               `json:"asset_name"`
	Status            string               `json:"status"` // "verified" | "partial" | "failed"
	OSDistro          string               `json:"os_distro,omitempty"`
	Kernel            string               `json:"kernel,omitempty"`
	PkgManager        string               `json:"pkg_manager,omitempty"`
	OSVEcosystem      string               `json:"osv_ecosystem,omitempty"`
	LoginUser         string               `json:"login_user,omitempty"`
	CollectedPackages int                  `json:"collected_packages,omitempty"`
	AnalyzedPackages  int                  `json:"analyzed_packages,omitempty"`
	FindingCount      int                  `json:"finding_count"`
	WarningCount      int                  `json:"warning_count"`
	Error             string               `json:"error,omitempty"`
	Checks            []SecurityAuditCheck `json:"checks"`
}

type SecurityRunReport struct {
	PackageScope  string               `json:"package_scope,omitempty"`
	MinSeverity   string               `json:"min_severity,omitempty"`
	KEVOnly       bool                 `json:"kev_only,omitempty"`
	KEVCatalogLen int                  `json:"kev_catalog_len"`
	OSVEnabled    bool                 `json:"osv_enabled"`
	CustomRules   int                  `json:"custom_rules"`
	WarningCount  int                  `json:"warning_count"`
	Assets        []SecurityAssetAudit `json:"assets"`
}

type SecurityRun struct {
	ID            string             `json:"id"`
	PolicyID      string             `json:"policy_id,omitempty"`
	PolicyName    string             `json:"policy_name,omitempty"`
	TriggerType   string             `json:"trigger_type"` // "manual" | "scheduled"
	Status        string             `json:"status"`       // "running" | "completed" | "partial" | "failed"
	AssetCount    int                `json:"asset_count"`
	FindingCount  int                `json:"finding_count"`
	WarningCount  int                `json:"warning_count"`
	CriticalCount int                `json:"critical_count"`
	HighCount     int                `json:"high_count"`
	MediumCount   int                `json:"medium_count"`
	LowCount      int                `json:"low_count"`
	KEVCount      int                `json:"kev_count"`
	Summary       string             `json:"summary,omitempty"`
	HasReport     bool               `json:"has_report"`
	Report        *SecurityRunReport `json:"report,omitempty"`
	StartedAt     string             `json:"started_at"`
	FinishedAt    string             `json:"finished_at,omitempty"`
}

type SecurityFinding struct {
	ID               string   `json:"id"`
	Fingerprint      string   `json:"fingerprint"`
	RunID            string   `json:"run_id,omitempty"`
	AssetType        string   `json:"asset_type"` // "target" | "tunnel" | "gateway"
	AssetID          string   `json:"asset_id"`
	AssetName        string   `json:"asset_name"`
	OSDistro         string   `json:"os_distro,omitempty"`
	Category         string   `json:"category"` // "package_vuln" | "baseline" | "custom_rule"
	SourceID         string   `json:"source_id,omitempty"`
	VulnID           string   `json:"vuln_id"`
	CVEIDs           []string `json:"cve_ids"`
	IsKEV            bool     `json:"is_kev"`
	KEVDueDate       string   `json:"kev_due_date,omitempty"`
	Severity         string   `json:"severity"` // "critical" | "high" | "medium" | "low"
	Title            string   `json:"title"`
	Description      string   `json:"description,omitempty"`
	PackageName      string   `json:"package_name,omitempty"`
	InstalledVersion string   `json:"installed_version,omitempty"`
	FixedVersion     string   `json:"fixed_version,omitempty"`
	Evidence         string   `json:"evidence,omitempty"`
	FixKind          string   `json:"fix_kind"` // "package_upgrade" | "command" | "ai_command" | "gateway_setting" | "manual"
	FixCommand       string   `json:"fix_command,omitempty"`
	FixExplanation   string   `json:"fix_explanation,omitempty"`
	AIAssessment     string   `json:"ai_assessment,omitempty"`
	Status           string   `json:"status"` // "open" | "executing" | "fixed" | "failed" | "ignored"
	LastExecOutput   string   `json:"last_exec_output,omitempty"`
	LastExecAt       string   `json:"last_exec_at,omitempty"`
	VerifiedAt       string   `json:"verified_at,omitempty"`
	FirstSeenAt      string   `json:"first_seen_at"`
	LastSeenAt       string   `json:"last_seen_at"`
}

type SecurityFindingFilter struct {
	Status    string
	Severity  string
	Category  string
	AssetType string
	AssetID   string
	KEVOnly   bool
	Query     string
	Page      int
	PageSize  int
}

type SecurityAssetSummary struct {
	AssetType    string `json:"asset_type"`
	AssetID      string `json:"asset_id"`
	AssetName    string `json:"asset_name"`
	OSDistro     string `json:"os_distro,omitempty"`
	OpenTotal    int    `json:"open_total"`
	CriticalOpen int    `json:"critical_open"`
	HighOpen     int    `json:"high_open"`
	MediumOpen   int    `json:"medium_open"`
	LowOpen      int    `json:"low_open"`
	KEVOpen      int    `json:"kev_open"`
	PkgVulnOpen  int    `json:"pkg_vuln_open"`
	BaselineOpen int    `json:"baseline_open"`
	CustomOpen   int    `json:"custom_open"`
	FixedTotal   int    `json:"fixed_total"`
}

type SecurityOverview struct {
	OpenTotal         int                      `json:"open_total"`
	CriticalOpen      int                      `json:"critical_open"`
	HighOpen          int                      `json:"high_open"`
	MediumOpen        int                      `json:"medium_open"`
	LowOpen           int                      `json:"low_open"`
	KEVOpen           int                      `json:"kev_open"`
	FixedTotal        int                      `json:"fixed_total"`
	FailedTotal       int                      `json:"failed_total"`
	IgnoredTotal      int                      `json:"ignored_total"`
	EnabledFeeds      int                      `json:"enabled_feeds"`
	KEVCatalogLen     int                      `json:"kev_catalog_len"`
	IntelTotal        int                      `json:"intel_total"`
	IntelDailyAdded   int                      `json:"intel_daily_added"`
	IntelMonthlyAdded int                      `json:"intel_monthly_added"`
	ActivePolicies    int                      `json:"active_policies"`
	NotifyChannels    int                      `json:"notify_channels"`
	ScopeConfigured   bool                     `json:"scope_configured"`
	Scope             *SecurityInspectionScope `json:"scope,omitempty"`
	Progress          *SecurityInspectProgress `json:"progress,omitempty"`
	AssetSummaries    []SecurityAssetSummary   `json:"asset_summaries,omitempty"`
	Running           bool                     `json:"running"`
	LastRun           *SecurityRun             `json:"last_run,omitempty"`
}

type SecurityCenterManager struct {
	store         *Store
	ctx           context.Context
	cancel        context.CancelFunc
	workers       sync.WaitGroup
	schedulerOnce sync.Once
	mu            sync.Mutex
	running       bool
	closed        bool
	progress      SecurityInspectProgress
	osvCache      map[string]osvVulnDetail
	osvMu         sync.RWMutex
	httpFetch     func(ctx context.Context, method, rawURL string, body []byte) ([]byte, int, error)
}

func (s *Store) migrateSecurityCenter() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS security_sources (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL,
 kind TEXT NOT NULL,
 url TEXT NOT NULL DEFAULT '',
 rules_json TEXT NOT NULL DEFAULT '[]',
 enabled INTEGER NOT NULL DEFAULT 1,
 builtin INTEGER NOT NULL DEFAULT 0,
 last_sync_at TEXT NOT NULL DEFAULT '',
 last_error TEXT NOT NULL DEFAULT '',
 item_count INTEGER NOT NULL DEFAULT 0,
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS security_kev_cache (
 cve_id TEXT PRIMARY KEY,
 vendor TEXT NOT NULL DEFAULT '',
 product TEXT NOT NULL DEFAULT '',
 name TEXT NOT NULL DEFAULT '',
 description TEXT NOT NULL DEFAULT '',
 required_action TEXT NOT NULL DEFAULT '',
 date_added TEXT NOT NULL DEFAULT '',
 due_date TEXT NOT NULL DEFAULT '',
 ransomware_use TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS security_policies (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL,
 enabled INTEGER NOT NULL DEFAULT 0,
 interval_minutes INTEGER NOT NULL DEFAULT 720,
 include_gateway INTEGER NOT NULL DEFAULT 1,
 target_mode TEXT NOT NULL DEFAULT 'all',
 target_tags_json TEXT NOT NULL DEFAULT '[]',
 target_ids_json TEXT NOT NULL DEFAULT '[]',
 tunnel_mode TEXT NOT NULL DEFAULT 'all',
 tunnel_ids_json TEXT NOT NULL DEFAULT '[]',
 ai_assist INTEGER NOT NULL DEFAULT 0,
 ai_model_id TEXT NOT NULL DEFAULT '',
 last_run_at TEXT NOT NULL DEFAULT '',
 next_run_at TEXT NOT NULL DEFAULT '',
 last_run_id TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS security_runs (
 id TEXT PRIMARY KEY,
 policy_id TEXT NOT NULL DEFAULT '',
 policy_name TEXT NOT NULL DEFAULT '',
 trigger_type TEXT NOT NULL,
 status TEXT NOT NULL,
 asset_count INTEGER NOT NULL DEFAULT 0,
 finding_count INTEGER NOT NULL DEFAULT 0,
 warning_count INTEGER NOT NULL DEFAULT 0,
 critical_count INTEGER NOT NULL DEFAULT 0,
 high_count INTEGER NOT NULL DEFAULT 0,
 medium_count INTEGER NOT NULL DEFAULT 0,
 low_count INTEGER NOT NULL DEFAULT 0,
 kev_count INTEGER NOT NULL DEFAULT 0,
 summary TEXT NOT NULL DEFAULT '',
 report_json TEXT NOT NULL DEFAULT '',
 started_at TEXT NOT NULL,
 finished_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_security_runs_started ON security_runs(started_at DESC);
CREATE TABLE IF NOT EXISTS security_findings (
 id TEXT PRIMARY KEY,
 fingerprint TEXT NOT NULL UNIQUE,
 run_id TEXT NOT NULL DEFAULT '',
 asset_type TEXT NOT NULL,
 asset_id TEXT NOT NULL,
 asset_name TEXT NOT NULL,
 os_distro TEXT NOT NULL DEFAULT '',
 category TEXT NOT NULL,
 source_id TEXT NOT NULL DEFAULT '',
 vuln_id TEXT NOT NULL,
 cve_ids_json TEXT NOT NULL DEFAULT '[]',
 is_kev INTEGER NOT NULL DEFAULT 0,
 kev_due_date TEXT NOT NULL DEFAULT '',
 severity TEXT NOT NULL,
 title TEXT NOT NULL,
 description TEXT NOT NULL DEFAULT '',
 package_name TEXT NOT NULL DEFAULT '',
 installed_version TEXT NOT NULL DEFAULT '',
 fixed_version TEXT NOT NULL DEFAULT '',
 evidence TEXT NOT NULL DEFAULT '',
 fix_kind TEXT NOT NULL DEFAULT 'manual',
 fix_command TEXT NOT NULL DEFAULT '',
 fix_explanation TEXT NOT NULL DEFAULT '',
 ai_assessment TEXT NOT NULL DEFAULT '',
 status TEXT NOT NULL DEFAULT 'open',
 last_exec_output TEXT NOT NULL DEFAULT '',
 last_exec_at TEXT NOT NULL DEFAULT '',
 verified_at TEXT NOT NULL DEFAULT '',
 first_seen_at TEXT NOT NULL,
 last_seen_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_security_findings_status ON security_findings(status, severity);
CREATE INDEX IF NOT EXISTS idx_security_findings_asset ON security_findings(asset_type, asset_id);
CREATE TABLE IF NOT EXISTS security_notify_states (
 state_key TEXT PRIMARY KEY,
 state_value TEXT NOT NULL DEFAULT '',
 updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS security_notifications (
 id TEXT PRIMARY KEY,
 event_type TEXT NOT NULL,
 channel TEXT NOT NULL,
 status TEXT NOT NULL,
 title TEXT NOT NULL,
 summary TEXT NOT NULL DEFAULT '',
 error TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_security_notifications_created ON security_notifications(created_at DESC);
CREATE TABLE IF NOT EXISTS security_intel_items (
 source_id TEXT NOT NULL,
 item_id TEXT NOT NULL,
 cve_id TEXT NOT NULL DEFAULT '',
 title TEXT NOT NULL,
 severity TEXT NOT NULL DEFAULT 'medium',
 product TEXT NOT NULL DEFAULT '',
 description TEXT NOT NULL DEFAULT '',
 remediation TEXT NOT NULL DEFAULT '',
 is_kev INTEGER NOT NULL DEFAULT 0,
 published_date TEXT NOT NULL DEFAULT '',
 due_date TEXT NOT NULL DEFAULT '',
 first_seen_at TEXT NOT NULL,
 updated_at TEXT NOT NULL,
 PRIMARY KEY (source_id, item_id)
);
CREATE INDEX IF NOT EXISTS idx_security_intel_source_pub ON security_intel_items(source_id, published_date DESC, first_seen_at DESC);
CREATE TABLE IF NOT EXISTS security_ai_cache (
 vuln_key TEXT PRIMARY KEY,
 ai_assessment TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
`)
	if err != nil {
		return err
	}
	if err := s.ensureSecurityRunColumns(); err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.Exec(`INSERT OR IGNORE INTO security_sources(id, name, kind, url, rules_json, enabled, builtin, item_count, created_at, updated_at)
VALUES
 ('osv', 'OSV.dev 系统包漏洞库', 'osv', ?, '[]', 1, 1, 0, ?, ?),
 ('cisa-kev', 'CISA KEV 高危在野利用目录', 'cisa_kev', ?, '[]', 1, 1, 0, ?, ?)`,
		defaultOSVQueryBatchURL, now, now,
		defaultCISAKEVFeedURL, now, now,
	)
	if err != nil {
		return err
	}
	var policyCount int
	if err := s.db.QueryRow(`SELECT count(*) FROM security_policies`).Scan(&policyCount); err != nil {
		return err
	}
	if policyCount == 0 {
		_, err = s.db.Exec(`INSERT INTO security_policies(id, name, enabled, interval_minutes, include_gateway, target_mode, target_tags_json, target_ids_json, tunnel_mode, tunnel_ids_json, ai_assist, ai_model_id, created_at, updated_at)
VALUES('default-policy', '默认全量安全巡检策略', 0, 720, 1, 'all', '[]', '[]', 'all', '[]', 0, '', ?, ?)`, now, now)
		if err != nil {
			return err
		}
	}
	s.backfillSecurityIntelItems(context.Background())
	return nil
}

func (s *Store) backfillSecurityIntelItems(ctx context.Context) {
	// 1. Backfill CISA KEV items if security_kev_cache has entries but security_intel_items has none for cisa-kev.
	var kevIntelCnt, kevCacheCnt int
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM security_intel_items WHERE source_id='cisa-kev'`).Scan(&kevIntelCnt)
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM security_kev_cache`).Scan(&kevCacheCnt)
	if kevIntelCnt == 0 && kevCacheCnt > 0 {
		if kevMap, err := s.loadKEVMap(ctx); err == nil && len(kevMap) > 0 {
			items := make([]SecurityIntelItem, 0, len(kevMap))
			for _, item := range kevMap {
				prod := strings.TrimSpace(item.Vendor + " " + item.Product)
				items = append(items, SecurityIntelItem{
					SourceID:      "cisa-kev",
					ItemID:        item.CVEID,
					CVEID:         item.CVEID,
					Title:         defaultIfEmpty(item.Name, item.CVEID),
					Severity:      "critical",
					Product:       prod,
					Description:   item.Description,
					Remediation:   item.RequiredAction,
					IsKEV:         true,
					PublishedDate: item.DateAdded,
					DueDate:       item.DueDate,
				})
			}
			_ = s.replaceSourceIntelItems(ctx, "cisa-kev", items)
		}
	}

	// 2. Backfill custom_url / custom_json rules if missing in security_intel_items.
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, rules_json FROM security_sources WHERE kind IN ('custom_url', 'custom_json') AND rules_json != '[]'`)
	if err == nil {
		type srcRow struct {
			id, kind, rulesJSON string
		}
		var list []srcRow
		for rows.Next() {
			var r srcRow
			if rows.Scan(&r.id, &r.kind, &r.rulesJSON) == nil {
				list = append(list, r)
			}
		}
		rows.Close()
		for _, r := range list {
			var cnt int
			_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM security_intel_items WHERE source_id=?`, r.id).Scan(&cnt)
			if cnt == 0 {
				var rules []SecurityCustomRule
				if json.Unmarshal([]byte(r.rulesJSON), &rules) == nil && len(rules) > 0 {
					_ = s.replaceSourceIntelItems(ctx, r.id, customRulesToIntelItems(r.id, rules))
				}
			}
		}
	}

	// 3. Backfill OSV items from existing security_findings if osv intel table is empty.
	var osvIntelCnt int
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM security_intel_items WHERE source_id='osv'`).Scan(&osvIntelCnt)
	if osvIntelCnt == 0 {
		fRows, fErr := s.db.QueryContext(ctx, `SELECT DISTINCT vuln_id, cve_ids_json, title, severity, package_name, fixed_version, description, is_kev FROM security_findings WHERE source_id='osv'`)
		if fErr == nil {
			var osvItems []SecurityIntelItem
			for fRows.Next() {
				var vulnID, cvesJSON, title, sev, pkg, fixedVer, desc string
				var isKEV int
				if fRows.Scan(&vulnID, &cvesJSON, &title, &sev, &pkg, &fixedVer, &desc, &isKEV) == nil && vulnID != "" {
					var cves []string
					_ = json.Unmarshal([]byte(cvesJSON), &cves)
					cve := ""
					if len(cves) > 0 {
						cve = cves[0]
					}
					rem := ""
					if fixedVer != "" {
						rem = "升级至修复版本：" + fixedVer
					}
					osvItems = append(osvItems, SecurityIntelItem{
						SourceID:    "osv",
						ItemID:      vulnID,
						CVEID:       cve,
						Title:       defaultIfEmpty(title, vulnID),
						Severity:    sev,
						Product:     pkg,
						Description: desc,
						Remediation: rem,
						IsKEV:       isKEV != 0,
					})
				}
			}
			fRows.Close()
			if len(osvItems) > 0 {
				_, _ = s.upsertSourceIntelItems(ctx, "osv", osvItems)
			}
		}
	}
}

func findingAIKeys(f SecurityFinding) []string {
	var keys []string
	if v := strings.ToUpper(strings.TrimSpace(f.VulnID)); v != "" {
		keys = append(keys, "vuln:"+v)
	}
	for _, cve := range f.CVEIDs {
		if c := strings.ToUpper(strings.TrimSpace(cve)); c != "" {
			keys = append(keys, "cve:"+c)
		}
	}
	return cleanStringList(keys)
}

func (s *Store) lookupSharedAIAssessment(ctx context.Context, f SecurityFinding) string {
	for _, k := range findingAIKeys(f) {
		var text string
		if err := s.db.QueryRowContext(ctx, `SELECT ai_assessment FROM security_ai_cache WHERE vuln_key=?`, k).Scan(&text); err == nil && strings.TrimSpace(text) != "" {
			return text
		}
	}
	// Fallback: check existing findings with the same vuln_id that already have AI assessment
	if v := strings.TrimSpace(f.VulnID); v != "" {
		var text string
		if err := s.db.QueryRowContext(ctx, `SELECT ai_assessment FROM security_findings WHERE vuln_id=? AND ai_assessment != '' LIMIT 1`, v).Scan(&text); err == nil && strings.TrimSpace(text) != "" {
			return text
		}
	}
	return ""
}

func (s *Store) saveSharedAIAssessment(ctx context.Context, f SecurityFinding, assessment string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	keys := findingAIKeys(f)
	for _, k := range keys {
		_, _ = s.db.ExecContext(ctx, `INSERT INTO security_ai_cache(vuln_key, ai_assessment, updated_at)
VALUES(?, ?, ?) ON CONFLICT(vuln_key) DO UPDATE SET ai_assessment=excluded.ai_assessment, updated_at=excluded.updated_at`, k, assessment, now)
	}
	// Propagate to the finding itself and all sibling findings with the same vuln_id
	if _, err := s.db.ExecContext(ctx, `UPDATE security_findings SET ai_assessment=? WHERE id=? OR vuln_id=?`, assessment, f.ID, f.VulnID); err != nil {
		return err
	}
	// Also propagate to sibling findings sharing the same primary CVE (e.g. Ubuntu vs Debian advisory for same CVE)
	for _, cve := range f.CVEIDs {
		c := strings.ToUpper(strings.TrimSpace(cve))
		if c == "" {
			continue
		}
		_, _ = s.db.ExecContext(ctx, `UPDATE security_findings SET ai_assessment=? WHERE upper(cve_ids_json) LIKE ? AND ai_assessment = ''`, assessment, "%\""+c+"\"%")
	}
	return nil
}

func normalizeSecuritySeverity(sev string) string {
	switch strings.ToLower(strings.TrimSpace(sev)) {
	case "critical":
		return "critical"
	case "high":
		return "high"
	case "medium":
		return "medium"
	case "low":
		return "low"
	default:
		return "medium"
	}
}

func securitySeverityRank(sev string) int {
	switch normalizeSecuritySeverity(sev) {
	case "critical":
		return 4
	case "high":
		return 3
	case "medium":
		return 2
	default:
		return 1
	}
}

func validateSecurityFeedURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fail(400, "安全源 URL 不能为空")
	}
	if len(raw) > 1024 || !utf8.ValidString(raw) {
		return "", fail(400, "安全源 URL 长度或编码无效")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return "", fail(400, "安全源 URL 必须为不含认证信息的 HTTP 或 HTTPS 地址")
	}
	return u.String(), nil
}

func validateCustomRules(rules []SecurityCustomRule) ([]SecurityCustomRule, error) {
	if len(rules) > 500 {
		return nil, fail(400, "单个安全源规则数量不能超过 500 条")
	}
	out := make([]SecurityCustomRule, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for i, rule := range rules {
		rule.ID = strings.TrimSpace(rule.ID)
		if rule.ID == "" {
			rule.ID = fmt.Sprintf("CUSTOM-RULE-%03d", i+1)
		}
		if len(rule.ID) > 96 || !utf8.ValidString(rule.ID) {
			return nil, fail(400, "自定义规则 ID 无效")
		}
		if _, dup := seen[rule.ID]; dup {
			return nil, fail(400, "存在重复的自定义规则 ID："+rule.ID)
		}
		seen[rule.ID] = struct{}{}
		rule.Title = strings.TrimSpace(rule.Title)
		if rule.Title == "" || len(rule.Title) > 240 {
			return nil, fail(400, "自定义规则标题不能为空且不超过 240 字节")
		}
		rule.CVE = strings.ToUpper(strings.TrimSpace(rule.CVE))
		rule.Severity = normalizeSecuritySeverity(rule.Severity)
		rule.Description = strings.TrimSpace(rule.Description)
		rule.OS = strings.ToLower(strings.TrimSpace(rule.OS))
		rule.Package = strings.TrimSpace(rule.Package)
		rule.VersionLT = strings.TrimSpace(rule.VersionLT)
		rule.TargetField = strings.ToLower(strings.TrimSpace(rule.TargetField))
		rule.MatchRegex = strings.TrimSpace(rule.MatchRegex)
		rule.NotMatchRegex = strings.TrimSpace(rule.NotMatchRegex)
		rule.FixCommand = strings.TrimSpace(rule.FixCommand)
		rule.FixExplanation = strings.TrimSpace(rule.FixExplanation)

		if rule.Package == "" && rule.TargetField == "" {
			return nil, fail(400, "自定义规则必须指定软件包名（package）或检测字段（target_field）")
		}
		if rule.TargetField != "" {
			switch rule.TargetField {
			case "sshd_config", "kernel", "ports", "os_release", "users":
			default:
				return nil, fail(400, "自定义规则 target_field 仅支持 sshd_config、kernel、ports、os_release 或 users")
			}
			if rule.MatchRegex == "" && rule.NotMatchRegex == "" {
				return nil, fail(400, "基于字段匹配的规则必须提供 match_regex 或 not_match_regex")
			}
		}
		out = append(out, rule)
	}
	return out, nil
}

func (s *Store) ListSecuritySources(ctx context.Context) ([]SecuritySource, error) {
	stats := s.computeSourceIntelStats(ctx)
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, kind, url, rules_json, enabled, builtin, last_sync_at, last_error, item_count, created_at, updated_at
FROM security_sources ORDER BY builtin DESC, created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SecuritySource{}
	for rows.Next() {
		src, err := scanSecuritySource(rows)
		if err != nil {
			return nil, err
		}
		if st, ok := stats[src.ID]; ok {
			if st[0] > 0 || src.Kind == "osv" {
				src.ItemCount = st[0]
			}
			src.DailyAdded = st[1]
			src.MonthlyAdded = st[2]
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

func (s *Store) GetSecuritySource(ctx context.Context, id string) (SecuritySource, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, name, kind, url, rules_json, enabled, builtin, last_sync_at, last_error, item_count, created_at, updated_at
FROM security_sources WHERE id = ?`, strings.TrimSpace(id))
	src, err := scanSecuritySource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return SecuritySource{}, fail(404, "安全漏洞源不存在")
	}
	if err == nil {
		stats := s.computeSourceIntelStats(ctx)
		if st, ok := stats[src.ID]; ok {
			if st[0] > 0 || src.Kind == "osv" {
				src.ItemCount = st[0]
			}
			src.DailyAdded = st[1]
			src.MonthlyAdded = st[2]
		}
	}
	return src, err
}

type sqlScanner interface {
	Scan(dest ...any) error
}

func scanSecuritySource(row sqlScanner) (SecuritySource, error) {
	var src SecuritySource
	var rulesJSON string
	var enabled, builtin int
	if err := row.Scan(
		&src.ID, &src.Name, &src.Kind, &src.URL, &rulesJSON,
		&enabled, &builtin, &src.LastSyncAt, &src.LastError, &src.ItemCount,
		&src.CreatedAt, &src.UpdatedAt,
	); err != nil {
		return SecuritySource{}, err
	}
	src.Enabled = enabled != 0
	src.Builtin = builtin != 0
	if rulesJSON != "" && rulesJSON != "[]" {
		_ = json.Unmarshal([]byte(rulesJSON), &src.Rules)
	}
	return src, nil
}

func (s *Store) SaveSecuritySource(ctx context.Context, in SecuritySourceInput) (SecuritySource, error) {
	id := strings.TrimSpace(in.ID)
	now := time.Now().UTC().Format(time.RFC3339)

	var existing *SecuritySource
	if id != "" {
		cur, err := s.GetSecuritySource(ctx, id)
		if err != nil {
			return SecuritySource{}, err
		}
		existing = &cur
	} else {
		id = "src-" + uuid.NewString()[:8]
	}

	name := strings.TrimSpace(in.Name)
	if existing != nil && existing.Builtin && name == "" {
		name = existing.Name
	}
	if name == "" || len(name) > 120 || !utf8.ValidString(name) {
		return SecuritySource{}, fail(400, "安全漏洞源名称需为 1～120 字节的有效文本")
	}

	kind := strings.TrimSpace(in.Kind)
	if existing != nil && existing.Builtin {
		kind = existing.Kind
	}
	switch kind {
	case "osv", "cisa_kev", "custom_url", "custom_json":
	default:
		return SecuritySource{}, fail(400, "安全源类型仅支持 osv、cisa_kev、custom_url 或 custom_json")
	}
	if (existing == nil || !existing.Builtin) && (kind == "osv" || kind == "cisa_kev") {
		return SecuritySource{}, fail(400, "自定义安全源仅支持 URL 订阅（custom_url）或 JSON 规则（custom_json）")
	}

	enabled := true
	if existing != nil {
		enabled = existing.Enabled
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}

	feedURL := strings.TrimSpace(in.URL)
	var rules []SecurityCustomRule
	var err error
	switch kind {
	case "osv":
		if feedURL == "" {
			feedURL = defaultOSVQueryBatchURL
		}
		if feedURL, err = validateSecurityFeedURL(feedURL); err != nil {
			return SecuritySource{}, err
		}
	case "cisa_kev":
		if feedURL == "" {
			feedURL = defaultCISAKEVFeedURL
		}
		if feedURL, err = validateSecurityFeedURL(feedURL); err != nil {
			return SecuritySource{}, err
		}
	case "custom_url":
		if feedURL, err = validateSecurityFeedURL(feedURL); err != nil {
			return SecuritySource{}, err
		}
		if existing != nil {
			rules = existing.Rules
		}
	case "custom_json":
		feedURL = ""
		rules, err = validateCustomRules(in.Rules)
		if err != nil {
			return SecuritySource{}, err
		}
	}

	rulesBytes, err := json.Marshal(rules)
	if err != nil {
		return SecuritySource{}, err
	}
	itemCount := len(rules)
	if existing != nil && kind != "custom_json" {
		itemCount = existing.ItemCount
	}

	if existing == nil {
		_, err = s.db.ExecContext(ctx, `INSERT INTO security_sources(id, name, kind, url, rules_json, enabled, builtin, item_count, created_at, updated_at)
VALUES(?, ?, ?, ?, ?, ?, 0, ?, ?, ?)`,
			id, name, kind, feedURL, string(rulesBytes), aiBoolInt(enabled), itemCount, now, now)
	} else {
		_, err = s.db.ExecContext(ctx, `UPDATE security_sources SET name=?, kind=?, url=?, rules_json=?, enabled=?, item_count=?, updated_at=? WHERE id=?`,
			name, kind, feedURL, string(rulesBytes), aiBoolInt(enabled), itemCount, now, id)
	}
	if err != nil {
		return SecuritySource{}, err
	}
	if kind == "custom_json" {
		_ = s.replaceSourceIntelItems(ctx, id, customRulesToIntelItems(id, rules))
	}
	return s.GetSecuritySource(ctx, id)
}

func (s *Store) DeleteSecuritySource(ctx context.Context, id string) error {
	cur, err := s.GetSecuritySource(ctx, id)
	if err != nil {
		return err
	}
	if cur.Builtin {
		return fail(400, "内置安全漏洞源不支持删除，可将其停用")
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM security_intel_items WHERE source_id = ?`, cur.ID)
	_, err = s.db.ExecContext(ctx, `DELETE FROM security_sources WHERE id = ?`, cur.ID)
	return err
}

func (s *Store) updateSecuritySourceSyncState(ctx context.Context, id string, itemCount int, rules []SecurityCustomRule, syncErr error) error {
	now := time.Now().UTC().Format(time.RFC3339)
	errText := ""
	if syncErr != nil {
		errText = syncErr.Error()
		if len(errText) > 500 {
			errText = errText[:500]
		}
		_, err := s.db.ExecContext(ctx, `UPDATE security_sources SET last_error=?, updated_at=? WHERE id=?`, errText, now, id)
		return err
	}
	if rules != nil {
		raw, err := json.Marshal(rules)
		if err != nil {
			return err
		}
		if err := s.replaceSourceIntelItems(ctx, id, customRulesToIntelItems(id, rules)); err != nil {
			return err
		}
		_, err = s.db.ExecContext(ctx, `UPDATE security_sources SET rules_json=?, item_count=?, last_sync_at=?, last_error='', updated_at=? WHERE id=?`,
			string(raw), itemCount, now, now, id)
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE security_sources SET item_count=?, last_sync_at=?, last_error='', updated_at=? WHERE id=?`,
		itemCount, now, now, id)
	return err
}

func (s *Store) replaceKEVCache(ctx context.Context, entries []SecurityKEVEntry) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM security_kev_cache`); err != nil {
		return err
	}
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO security_kev_cache(cve_id, vendor, product, name, description, required_action, date_added, due_date, ransomware_use)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	intelItems := make([]SecurityIntelItem, 0, len(entries))
	for _, item := range entries {
		cve := strings.ToUpper(strings.TrimSpace(item.CVEID))
		if cve == "" {
			continue
		}
		if _, err := stmt.ExecContext(ctx, cve, item.Vendor, item.Product, item.Name, item.Description, item.RequiredAction, item.DateAdded, item.DueDate, item.RansomwareUse); err != nil {
			return err
		}
		prod := strings.TrimSpace(item.Vendor + " " + item.Product)
		intelItems = append(intelItems, SecurityIntelItem{
			SourceID:      "cisa-kev",
			ItemID:        cve,
			CVEID:         cve,
			Title:         defaultIfEmpty(item.Name, cve),
			Severity:      "critical",
			Product:       prod,
			Description:   item.Description,
			Remediation:   item.RequiredAction,
			IsKEV:         true,
			PublishedDate: item.DateAdded,
			DueDate:       item.DueDate,
		})
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.replaceSourceIntelItems(ctx, "cisa-kev", intelItems)
}

func (s *Store) loadKEVMap(ctx context.Context) (map[string]SecurityKEVEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT cve_id, vendor, product, name, description, required_action, date_added, due_date, ransomware_use FROM security_kev_cache`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]SecurityKEVEntry)
	for rows.Next() {
		var e SecurityKEVEntry
		if err := rows.Scan(&e.CVEID, &e.Vendor, &e.Product, &e.Name, &e.Description, &e.RequiredAction, &e.DateAdded, &e.DueDate, &e.RansomwareUse); err != nil {
			return nil, err
		}
		out[strings.ToUpper(e.CVEID)] = e
	}
	return out, rows.Err()
}

func cleanStringList(items []string) []string {
	if len(items) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for _, raw := range items {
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

func (s *Store) ListSecurityPolicies(ctx context.Context) ([]SecurityPolicy, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, enabled, interval_minutes, include_gateway, target_mode, target_tags_json, target_ids_json, tunnel_mode, tunnel_ids_json, ai_assist, ai_model_id, last_run_at, next_run_at, last_run_id, created_at, updated_at
FROM security_policies ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SecurityPolicy{}
	for rows.Next() {
		p, err := scanSecurityPolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) GetSecurityPolicy(ctx context.Context, id string) (SecurityPolicy, error) {
	row := s.db.QueryRowContext(ctx, `SELECT id, name, enabled, interval_minutes, include_gateway, target_mode, target_tags_json, target_ids_json, tunnel_mode, tunnel_ids_json, ai_assist, ai_model_id, last_run_at, next_run_at, last_run_id, created_at, updated_at
FROM security_policies WHERE id = ?`, strings.TrimSpace(id))
	p, err := scanSecurityPolicy(row)
	if errors.Is(err, sql.ErrNoRows) {
		return SecurityPolicy{}, fail(404, "巡检策略不存在")
	}
	return p, err
}

func scanSecurityPolicy(row sqlScanner) (SecurityPolicy, error) {
	var p SecurityPolicy
	var enabled, includeGW, aiAssist int
	var tagsJSON, targetIDsJSON, tunnelIDsJSON string
	if err := row.Scan(
		&p.ID, &p.Name, &enabled, &p.IntervalMinutes, &includeGW,
		&p.TargetMode, &tagsJSON, &targetIDsJSON, &p.TunnelMode, &tunnelIDsJSON,
		&aiAssist, &p.AIModelID, &p.LastRunAt, &p.NextRunAt, &p.LastRunID,
		&p.CreatedAt, &p.UpdatedAt,
	); err != nil {
		return SecurityPolicy{}, err
	}
	p.Enabled = enabled != 0
	p.IncludeGateway = includeGW != 0
	p.AIAssist = aiAssist != 0
	p.TargetTags = []string{}
	p.TargetIDs = []string{}
	p.TunnelIDs = []string{}
	_ = json.Unmarshal([]byte(tagsJSON), &p.TargetTags)
	_ = json.Unmarshal([]byte(targetIDsJSON), &p.TargetIDs)
	_ = json.Unmarshal([]byte(tunnelIDsJSON), &p.TunnelIDs)
	return p, nil
}

func (s *Store) SaveSecurityPolicy(ctx context.Context, in SecurityPolicyInput) (SecurityPolicy, error) {
	id := strings.TrimSpace(in.ID)
	var existing *SecurityPolicy
	if id != "" {
		cur, err := s.GetSecurityPolicy(ctx, id)
		if err != nil {
			return SecurityPolicy{}, err
		}
		existing = &cur
	} else {
		id = "pol-" + uuid.NewString()[:8]
	}

	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 120 || !utf8.ValidString(name) {
		return SecurityPolicy{}, fail(400, "巡检策略名称需为 1～120 字节的有效文本")
	}
	if in.IntervalMinutes < 5 || in.IntervalMinutes > 43200 {
		return SecurityPolicy{}, fail(400, "巡检间隔需在 5 分钟至 30 天（43200 分钟）之间")
	}

	targetMode := strings.TrimSpace(in.TargetMode)
	if targetMode == "" {
		targetMode = "all"
	}
	switch targetMode {
	case "none", "all", "tags", "ids":
	default:
		return SecurityPolicy{}, fail(400, "SSH 目标巡检范围无效")
	}

	tunnelMode := strings.TrimSpace(in.TunnelMode)
	if tunnelMode == "" {
		tunnelMode = "all"
	}
	switch tunnelMode {
	case "none", "all", "ids":
	default:
		return SecurityPolicy{}, fail(400, "反连通道巡检范围无效")
	}

	if !in.IncludeGateway && targetMode == "none" && tunnelMode == "none" {
		return SecurityPolicy{}, fail(400, "巡检策略至少需要覆盖一种资产范围")
	}

	targetTags := cleanStringList(in.TargetTags)
	targetIDs := cleanStringList(in.TargetIDs)
	tunnelIDs := cleanStringList(in.TunnelIDs)
	if targetMode == "tags" && len(targetTags) == 0 {
		return SecurityPolicy{}, fail(400, "按分组/标签巡检时请至少选择一个标签")
	}
	if targetMode == "ids" && len(targetIDs) == 0 {
		return SecurityPolicy{}, fail(400, "按指定服务器巡检时请至少选择一台服务器")
	}
	if tunnelMode == "ids" && len(tunnelIDs) == 0 {
		return SecurityPolicy{}, fail(400, "按指定反连通道巡检时请至少选择一个通道")
	}

	tagsBytes, _ := json.Marshal(targetTags)
	targetIDsBytes, _ := json.Marshal(targetIDs)
	tunnelIDsBytes, _ := json.Marshal(tunnelIDs)

	nowTime := time.Now().UTC()
	now := nowTime.Format(time.RFC3339)
	nextRun := ""
	if in.Enabled {
		base := nowTime
		if existing != nil && existing.LastRunAt != "" {
			if parsed, err := time.Parse(time.RFC3339, existing.LastRunAt); err == nil {
				candidate := parsed.Add(time.Duration(in.IntervalMinutes) * time.Minute)
				if candidate.After(nowTime) {
					base = candidate
				} else {
					base = nowTime.Add(15 * time.Second)
				}
			}
		} else {
			base = nowTime.Add(time.Duration(in.IntervalMinutes) * time.Minute)
		}
		nextRun = base.UTC().Format(time.RFC3339)
	}

	if existing == nil {
		_, err := s.db.ExecContext(ctx, `INSERT INTO security_policies(id, name, enabled, interval_minutes, include_gateway, target_mode, target_tags_json, target_ids_json, tunnel_mode, tunnel_ids_json, ai_assist, ai_model_id, last_run_at, next_run_at, last_run_id, created_at, updated_at)
VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, '', ?, ?)`,
			id, name, aiBoolInt(in.Enabled), in.IntervalMinutes, aiBoolInt(in.IncludeGateway),
			targetMode, string(tagsBytes), string(targetIDsBytes), tunnelMode, string(tunnelIDsBytes),
			aiBoolInt(in.AIAssist), strings.TrimSpace(in.AIModelID), nextRun, now, now)
		if err != nil {
			return SecurityPolicy{}, err
		}
	} else {
		_, err := s.db.ExecContext(ctx, `UPDATE security_policies SET name=?, enabled=?, interval_minutes=?, include_gateway=?, target_mode=?, target_tags_json=?, target_ids_json=?, tunnel_mode=?, tunnel_ids_json=?, ai_assist=?, ai_model_id=?, next_run_at=?, updated_at=? WHERE id=?`,
			name, aiBoolInt(in.Enabled), in.IntervalMinutes, aiBoolInt(in.IncludeGateway),
			targetMode, string(tagsBytes), string(targetIDsBytes), tunnelMode, string(tunnelIDsBytes),
			aiBoolInt(in.AIAssist), strings.TrimSpace(in.AIModelID), nextRun, now, id)
		if err != nil {
			return SecurityPolicy{}, err
		}
	}
	return s.GetSecurityPolicy(ctx, id)
}

func (s *Store) DeleteSecurityPolicy(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "default-policy" {
		return fail(400, "默认巡检策略不支持删除，可修改或停用")
	}
	if _, err := s.GetSecurityPolicy(ctx, id); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM security_policies WHERE id = ?`, id)
	return err
}

func (s *Store) markSecurityPolicyRun(ctx context.Context, policyID, runID string, finishedAt time.Time) error {
	if policyID == "" {
		return nil
	}
	p, err := s.GetSecurityPolicy(ctx, policyID)
	if err != nil {
		return nil
	}
	nowStr := finishedAt.UTC().Format(time.RFC3339)
	nextRun := ""
	if p.Enabled {
		nextRun = finishedAt.UTC().Add(time.Duration(p.IntervalMinutes) * time.Minute).Format(time.RFC3339)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE security_policies SET last_run_at=?, next_run_at=?, last_run_id=?, updated_at=? WHERE id=?`,
		nowStr, nextRun, runID, nowStr, policyID)
	return err
}

func (s *Store) createSecurityRun(ctx context.Context, policyID, policyName, triggerType string) (SecurityRun, error) {
	run := SecurityRun{
		ID:          "run-" + uuid.NewString()[:12],
		PolicyID:    policyID,
		PolicyName:  policyName,
		TriggerType: triggerType,
		Status:      "running",
		StartedAt:   time.Now().UTC().Format(time.RFC3339),
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO security_runs(id, policy_id, policy_name, trigger_type, status, started_at)
VALUES(?, ?, ?, ?, ?, ?)`, run.ID, run.PolicyID, run.PolicyName, run.TriggerType, run.Status, run.StartedAt)
	return run, err
}

func (s *Store) ensureSecurityRunColumns() error {
	rows, err := s.db.Query(`PRAGMA table_info(security_runs)`)
	if err != nil {
		return err
	}
	cols := map[string]bool{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err == nil {
			cols[strings.ToLower(name)] = true
		}
	}
	rows.Close()
	if !cols["warning_count"] {
		if _, err := s.db.Exec(`ALTER TABLE security_runs ADD COLUMN warning_count INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !cols["report_json"] {
		if _, err := s.db.Exec(`ALTER TABLE security_runs ADD COLUMN report_json TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) finishSecurityRun(ctx context.Context, run SecurityRun) error {
	if run.FinishedAt == "" {
		run.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	}
	reportJSON := ""
	if run.Report != nil {
		if b, err := json.Marshal(run.Report); err == nil {
			reportJSON = string(b)
		}
	}
	_, err := s.db.ExecContext(ctx, `UPDATE security_runs SET status=?, asset_count=?, finding_count=?, warning_count=?, critical_count=?, high_count=?, medium_count=?, low_count=?, kev_count=?, summary=?, report_json=?, finished_at=? WHERE id=?`,
		run.Status, run.AssetCount, run.FindingCount, run.WarningCount, run.CriticalCount, run.HighCount, run.MediumCount, run.LowCount, run.KEVCount, run.Summary, reportJSON, run.FinishedAt, run.ID)
	return err
}

func (s *Store) ListSecurityRuns(ctx context.Context, limit int) ([]SecurityRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, policy_id, policy_name, trigger_type, status, asset_count, finding_count, warning_count, critical_count, high_count, medium_count, low_count, kev_count, summary, CASE WHEN report_json <> '' THEN 1 ELSE 0 END, started_at, finished_at
FROM security_runs ORDER BY started_at DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SecurityRun{}
	for rows.Next() {
		var r SecurityRun
		var hasReport int
		if err := rows.Scan(&r.ID, &r.PolicyID, &r.PolicyName, &r.TriggerType, &r.Status, &r.AssetCount, &r.FindingCount, &r.WarningCount, &r.CriticalCount, &r.HighCount, &r.MediumCount, &r.LowCount, &r.KEVCount, &r.Summary, &hasReport, &r.StartedAt, &r.FinishedAt); err != nil {
			return nil, err
		}
		r.HasReport = hasReport != 0
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetSecurityRun(ctx context.Context, id string) (SecurityRun, error) {
	var r SecurityRun
	var reportJSON string
	err := s.db.QueryRowContext(ctx, `SELECT id, policy_id, policy_name, trigger_type, status, asset_count, finding_count, warning_count, critical_count, high_count, medium_count, low_count, kev_count, summary, report_json, started_at, finished_at
FROM security_runs WHERE id = ?`, strings.TrimSpace(id)).
		Scan(&r.ID, &r.PolicyID, &r.PolicyName, &r.TriggerType, &r.Status, &r.AssetCount, &r.FindingCount, &r.WarningCount, &r.CriticalCount, &r.HighCount, &r.MediumCount, &r.LowCount, &r.KEVCount, &r.Summary, &reportJSON, &r.StartedAt, &r.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return SecurityRun{}, fail(404, "巡检记录不存在")
	}
	if err != nil {
		return SecurityRun{}, err
	}
	if strings.TrimSpace(reportJSON) != "" {
		var rep SecurityRunReport
		if err := json.Unmarshal([]byte(reportJSON), &rep); err == nil {
			r.HasReport = true
			r.Report = &rep
		}
	}
	return r, nil
}

func (s *Store) upsertAssetFindings(ctx context.Context, runID, assetType, assetID string, assetFindings []SecurityFinding) error {
	// Pre-resolve shared AI assessments before opening the write transaction (SQLite single-connection safe).
	sharedAIByFP := make(map[string]string, len(assetFindings))
	for _, f := range assetFindings {
		if f.AIAssessment == "" {
			if cached := s.lookupSharedAIAssessment(ctx, f); cached != "" {
				sharedAIByFP[f.Fingerprint] = cached
			}
		}
	}

	now := time.Now().UTC().Format(time.RFC3339)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	seenFingerprints := make(map[string]struct{}, len(assetFindings))
	for _, f := range assetFindings {
		seenFingerprints[f.Fingerprint] = struct{}{}
		cvesBytes, _ := json.Marshal(cleanStringList(f.CVEIDs))
		if f.AIAssessment == "" {
			f.AIAssessment = sharedAIByFP[f.Fingerprint]
		}

		var existingID, existingStatus, existingFixKind, existingFixCmd, existingFixExp, existingAI string
		err := tx.QueryRowContext(ctx, `SELECT id, status, fix_kind, fix_command, fix_explanation, ai_assessment FROM security_findings WHERE fingerprint = ?`, f.Fingerprint).
			Scan(&existingID, &existingStatus, &existingFixKind, &existingFixCmd, &existingFixExp, &existingAI)
		if errors.Is(err, sql.ErrNoRows) {
			id := f.ID
			if id == "" {
				id = "fnd-" + uuid.NewString()[:12]
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO security_findings(
 id, fingerprint, run_id, asset_type, asset_id, asset_name, os_distro, category, source_id, vuln_id,
 cve_ids_json, is_kev, kev_due_date, severity, title, description, package_name, installed_version, fixed_version,
 evidence, fix_kind, fix_command, fix_explanation, ai_assessment, status, first_seen_at, last_seen_at
) VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'open', ?, ?)`,
				id, f.Fingerprint, runID, assetType, assetID, f.AssetName, f.OSDistro, f.Category, f.SourceID, f.VulnID,
				string(cvesBytes), aiBoolInt(f.IsKEV), f.KEVDueDate, normalizeSecuritySeverity(f.Severity),
				f.Title, f.Description, f.PackageName, f.InstalledVersion, f.FixedVersion,
				f.Evidence, f.FixKind, f.FixCommand, f.FixExplanation, f.AIAssessment, now, now,
			)
			if err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}

		nextStatus := existingStatus
		if existingStatus == "fixed" {
			// Regression: vulnerability re-appeared during inspection.
			nextStatus = "open"
		} else if existingStatus != "ignored" && existingStatus != "executing" {
			nextStatus = "open"
		}
		fixKind := f.FixKind
		fixCmd := f.FixCommand
		fixExp := f.FixExplanation
		if existingFixKind == "ai_command" && existingFixCmd != "" {
			fixKind = existingFixKind
			fixCmd = existingFixCmd
			if existingFixExp != "" {
				fixExp = existingFixExp
			}
		}
		aiText := f.AIAssessment
		if aiText == "" {
			aiText = existingAI
		}

		_, err = tx.ExecContext(ctx, `UPDATE security_findings SET
 run_id=?, asset_name=?, os_distro=?, source_id=?, cve_ids_json=?, is_kev=?, kev_due_date=?, severity=?,
 title=?, description=?, installed_version=?, fixed_version=?, evidence=?,
 fix_kind=?, fix_command=?, fix_explanation=?, ai_assessment=?, status=?, last_seen_at=?
WHERE id=?`,
			runID, f.AssetName, f.OSDistro, f.SourceID, string(cvesBytes), aiBoolInt(f.IsKEV), f.KEVDueDate, normalizeSecuritySeverity(f.Severity),
			f.Title, f.Description, f.InstalledVersion, f.FixedVersion, f.Evidence,
			fixKind, fixCmd, fixExp, aiText, nextStatus, now, existingID,
		)
		if err != nil {
			return err
		}
	}

	// Any previously open/failed finding for this successfully scanned asset that is no longer present is now verified fixed!
	rows, err := tx.QueryContext(ctx, `SELECT id, fingerprint FROM security_findings WHERE asset_type=? AND asset_id=? AND status IN ('open', 'failed')`, assetType, assetID)
	if err != nil {
		return err
	}
	var resolvedIDs []string
	var resolvedFingerprints []string
	for rows.Next() {
		var id, fp string
		if err := rows.Scan(&id, &fp); err != nil {
			rows.Close()
			return err
		}
		if _, stillOpen := seenFingerprints[fp]; !stillOpen {
			resolvedIDs = append(resolvedIDs, id)
			resolvedFingerprints = append(resolvedFingerprints, fp)
		}
	}
	rows.Close()
	for i, id := range resolvedIDs {
		if _, err := tx.ExecContext(ctx, `UPDATE security_findings SET status='fixed', verified_at=?, last_seen_at=? WHERE id=?`, now, now, id); err != nil {
			return err
		}
		_, _ = tx.ExecContext(ctx, `DELETE FROM security_notify_states WHERE state_key=?`, "finding:"+resolvedFingerprints[i])
	}

	return tx.Commit()
}

func scanSecurityFinding(row sqlScanner) (SecurityFinding, error) {
	var f SecurityFinding
	var cvesJSON string
	var isKEV int
	if err := row.Scan(
		&f.ID, &f.Fingerprint, &f.RunID, &f.AssetType, &f.AssetID, &f.AssetName, &f.OSDistro,
		&f.Category, &f.SourceID, &f.VulnID, &cvesJSON, &isKEV, &f.KEVDueDate, &f.Severity,
		&f.Title, &f.Description, &f.PackageName, &f.InstalledVersion, &f.FixedVersion, &f.Evidence,
		&f.FixKind, &f.FixCommand, &f.FixExplanation, &f.AIAssessment, &f.Status,
		&f.LastExecOutput, &f.LastExecAt, &f.VerifiedAt, &f.FirstSeenAt, &f.LastSeenAt,
	); err != nil {
		return SecurityFinding{}, err
	}
	f.IsKEV = isKEV != 0
	f.CVEIDs = []string{}
	_ = json.Unmarshal([]byte(cvesJSON), &f.CVEIDs)
	return f, nil
}

func (s *Store) GetSecurityFinding(ctx context.Context, id string) (SecurityFinding, error) {
	row := s.db.QueryRowContext(ctx, `SELECT
 id, fingerprint, run_id, asset_type, asset_id, asset_name, os_distro,
 category, source_id, vuln_id, cve_ids_json, is_kev, kev_due_date, severity,
 title, description, package_name, installed_version, fixed_version, evidence,
 fix_kind, fix_command, fix_explanation, ai_assessment, status,
 last_exec_output, last_exec_at, verified_at, first_seen_at, last_seen_at
FROM security_findings WHERE id = ?`, strings.TrimSpace(id))
	f, err := scanSecurityFinding(row)
	if errors.Is(err, sql.ErrNoRows) {
		return SecurityFinding{}, fail(404, "安全风险项不存在")
	}
	return f, err
}

func (s *Store) ListSecurityFindings(ctx context.Context, filter SecurityFindingFilter) ([]SecurityFinding, error) {
	items, _, err := s.ListSecurityFindingsPaged(ctx, filter)
	return items, err
}

func (s *Store) ListSecurityFindingsPaged(ctx context.Context, filter SecurityFindingFilter) ([]SecurityFinding, int, error) {
	var where []string
	var args []any

	if st := strings.TrimSpace(filter.Status); st != "" && st != "all" {
		where = append(where, "status = ?")
		args = append(args, st)
	}
	if sev := strings.TrimSpace(filter.Severity); sev != "" && sev != "all" {
		where = append(where, "severity = ?")
		args = append(args, sev)
	}
	if cat := strings.TrimSpace(filter.Category); cat != "" && cat != "all" {
		where = append(where, "category = ?")
		args = append(args, cat)
	}
	if at := strings.TrimSpace(filter.AssetType); at != "" && at != "all" {
		where = append(where, "asset_type = ?")
		args = append(args, at)
	}
	if aid := strings.TrimSpace(filter.AssetID); aid != "" {
		where = append(where, "asset_id = ?")
		args = append(args, aid)
	}
	if filter.KEVOnly {
		where = append(where, "is_kev = 1")
	}
	if q := strings.TrimSpace(filter.Query); q != "" {
		like := "%" + strings.ToLower(q) + "%"
		where = append(where, "(lower(title) LIKE ? OR lower(vuln_id) LIKE ? OR lower(cve_ids_json) LIKE ? OR lower(package_name) LIKE ? OR lower(asset_name) LIKE ?)")
		args = append(args, like, like, like, like, like)
	}

	query := `SELECT
 id, fingerprint, run_id, asset_type, asset_id, asset_name, os_distro,
 category, source_id, vuln_id, cve_ids_json, is_kev, kev_due_date, severity,
 title, description, package_name, installed_version, fixed_version, evidence,
 fix_kind, fix_command, fix_explanation, ai_assessment, status,
 last_exec_output, last_exec_at, verified_at, first_seen_at, last_seen_at
FROM security_findings`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY is_kev DESC, last_seen_at DESC LIMIT 2000"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []SecurityFinding{}
	for rows.Next() {
		f, err := scanSecurityFinding(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Status != out[j].Status {
			rank := func(st string) int {
				switch st {
				case "open", "failed", "executing":
					return 3
				case "fixed":
					return 2
				default:
					return 1
				}
			}
			ri, rj := rank(out[i].Status), rank(out[j].Status)
			if ri != rj {
				return ri > rj
			}
		}
		if out[i].IsKEV != out[j].IsKEV {
			return out[i].IsKEV
		}
		si, sj := securitySeverityRank(out[i].Severity), securitySeverityRank(out[j].Severity)
		if si != sj {
			return si > sj
		}
		return out[i].LastSeenAt > out[j].LastSeenAt
	})

	total := len(out)
	if filter.PageSize > 0 {
		page := filter.Page
		if page < 1 {
			page = 1
		}
		start := (page - 1) * filter.PageSize
		if start >= total {
			return []SecurityFinding{}, total, nil
		}
		end := start + filter.PageSize
		if end > total {
			end = total
		}
		return out[start:end], total, nil
	}
	return out, total, nil
}

func (s *Store) UpdateSecurityFindingStatus(ctx context.Context, id, status string) (SecurityFinding, error) {
	switch status {
	case "open", "ignored":
	default:
		return SecurityFinding{}, fail(400, "风险状态仅支持设为待处理（open）或已忽略（ignored）")
	}
	existing, err := s.GetSecurityFinding(ctx, id)
	if err != nil {
		return SecurityFinding{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = s.db.ExecContext(ctx, `UPDATE security_findings SET status=?, last_seen_at=? WHERE id=?`, status, now, strings.TrimSpace(id))
	if err != nil {
		return SecurityFinding{}, err
	}
	if status == "ignored" {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM security_notify_states WHERE state_key=?`, "finding:"+existing.Fingerprint)
	}
	return s.GetSecurityFinding(ctx, id)
}

func (s *Store) GetSecurityOverview(ctx context.Context, running bool) (SecurityOverview, error) {
	var ov SecurityOverview
	ov.Running = running

	rows, err := s.db.QueryContext(ctx, `SELECT status, severity, is_kev, count(*) FROM security_findings GROUP BY status, severity, is_kev`)
	if err != nil {
		return ov, err
	}
	for rows.Next() {
		var status, sev string
		var isKEV, cnt int
		if err := rows.Scan(&status, &sev, &isKEV, &cnt); err != nil {
			rows.Close()
			return ov, err
		}
		switch status {
		case "open", "executing":
			ov.OpenTotal += cnt
			if isKEV != 0 {
				ov.KEVOpen += cnt
			}
			switch sev {
			case "critical":
				ov.CriticalOpen += cnt
			case "high":
				ov.HighOpen += cnt
			case "medium":
				ov.MediumOpen += cnt
			default:
				ov.LowOpen += cnt
			}
		case "failed":
			ov.FailedTotal += cnt
			ov.OpenTotal += cnt
			if isKEV != 0 {
				ov.KEVOpen += cnt
			}
			switch sev {
			case "critical":
				ov.CriticalOpen += cnt
			case "high":
				ov.HighOpen += cnt
			case "medium":
				ov.MediumOpen += cnt
			default:
				ov.LowOpen += cnt
			}
		case "fixed":
			ov.FixedTotal += cnt
		case "ignored":
			ov.IgnoredTotal += cnt
		}
	}
	rows.Close()

	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM security_sources WHERE enabled = 1`).Scan(&ov.EnabledFeeds)
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM security_kev_cache`).Scan(&ov.KEVCatalogLen)
	_ = s.db.QueryRowContext(ctx, `SELECT count(*) FROM security_policies WHERE enabled = 1`).Scan(&ov.ActivePolicies)
	ov.NotifyChannels = s.countEnabledSecurityNotifyChannels(ctx)

	intelStats := s.computeSourceIntelStats(ctx)
	for _, st := range intelStats {
		ov.IntelTotal += st[0]
		ov.IntelDailyAdded += st[1]
		ov.IntelMonthlyAdded += st[2]
	}

	if scope, err := s.GetSecurityInspectionScope(ctx); err == nil {
		ov.ScopeConfigured = scope.Configured
		ov.Scope = &scope
	}

	// Per-asset risk breakdown (grouped by asset + category + severity)
	assetRows, aErr := s.db.QueryContext(ctx, `SELECT asset_type, asset_id, asset_name, os_distro, status, severity, category, is_kev, count(*)
FROM security_findings
GROUP BY asset_type, asset_id, asset_name, os_distro, status, severity, category, is_kev`)
	if aErr == nil {
		byAsset := make(map[string]*SecurityAssetSummary)
		for assetRows.Next() {
			var aType, aID, aName, osDistro, st, sev, cat string
			var isKEV, cnt int
			if assetRows.Scan(&aType, &aID, &aName, &osDistro, &st, &sev, &cat, &isKEV, &cnt) != nil {
				continue
			}
			key := aType + ":" + aID
			cur, ok := byAsset[key]
			if !ok {
				cur = &SecurityAssetSummary{
					AssetType: aType,
					AssetID:   aID,
					AssetName: aName,
					OSDistro:  osDistro,
				}
				byAsset[key] = cur
			}
			if cur.OSDistro == "" && osDistro != "" {
				cur.OSDistro = osDistro
			}
			switch st {
			case "open", "failed", "executing":
				cur.OpenTotal += cnt
				if isKEV != 0 {
					cur.KEVOpen += cnt
				}
				switch sev {
				case "critical":
					cur.CriticalOpen += cnt
				case "high":
					cur.HighOpen += cnt
				case "medium":
					cur.MediumOpen += cnt
				default:
					cur.LowOpen += cnt
				}
				switch cat {
				case "package_vuln":
					cur.PkgVulnOpen += cnt
				case "baseline":
					cur.BaselineOpen += cnt
				case "custom_rule":
					cur.CustomOpen += cnt
				}
			case "fixed":
				cur.FixedTotal += cnt
			}
		}
		assetRows.Close()
		summaries := make([]SecurityAssetSummary, 0, len(byAsset))
		for _, v := range byAsset {
			summaries = append(summaries, *v)
		}
		sort.SliceStable(summaries, func(i, j int) bool {
			if summaries[i].KEVOpen != summaries[j].KEVOpen {
				return summaries[i].KEVOpen > summaries[j].KEVOpen
			}
			if summaries[i].CriticalOpen != summaries[j].CriticalOpen {
				return summaries[i].CriticalOpen > summaries[j].CriticalOpen
			}
			if summaries[i].HighOpen != summaries[j].HighOpen {
				return summaries[i].HighOpen > summaries[j].HighOpen
			}
			if summaries[i].OpenTotal != summaries[j].OpenTotal {
				return summaries[i].OpenTotal > summaries[j].OpenTotal
			}
			return summaries[i].AssetName < summaries[j].AssetName
		})
		ov.AssetSummaries = summaries
	}

	runs, err := s.ListSecurityRuns(ctx, 1)
	if err == nil && len(runs) > 0 {
		last := runs[0]
		ov.LastRun = &last
	}
	return ov, nil
}

// ClearSecurityFindings deletes all findings (or only those belonging to assetID if non-empty)
// and resets corresponding notification dedup states so future scans alert cleanly.
func (s *Store) ClearSecurityFindings(ctx context.Context, assetID string) (int64, error) {
	assetID = strings.TrimSpace(assetID)
	if assetID == "" {
		res, err := s.db.ExecContext(ctx, `DELETE FROM security_findings`)
		if err != nil {
			return 0, err
		}
		deleted, _ := res.RowsAffected()
		_, _ = s.db.ExecContext(ctx, `DELETE FROM security_notify_states WHERE key LIKE 'finding:%'`)
		return deleted, nil
	}

	var fps []string
	rows, err := s.db.QueryContext(ctx, `SELECT fingerprint FROM security_findings WHERE asset_id=?`, assetID)
	if err == nil {
		for rows.Next() {
			var fp string
			if rows.Scan(&fp) == nil && fp != "" {
				fps = append(fps, fp)
			}
		}
		rows.Close()
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM security_findings WHERE asset_id=?`, assetID)
	if err != nil {
		return 0, err
	}
	deleted, _ := res.RowsAffected()
	for _, fp := range fps {
		s.deleteNotifyState(ctx, "finding:"+fp)
	}
	return deleted, nil
}
