package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const securityFeedMaxBytes = 16 << 20

var cveIDPattern = regexp.MustCompile(`(?i)^CVE-\d{4}-\d{4,}$`)

type osvVulnDetail struct {
	ID                string   `json:"id"`
	Summary           string   `json:"summary"`
	Details           string   `json:"details"`
	Aliases           []string `json:"aliases"`
	Severity          string   `json:"severity"`
	FixedVersion      string   `json:"fixed_version"`
	Published         string   `json:"published,omitempty"`
	NotAffectedForEco bool     `json:"not_affected_for_eco,omitempty"`
}

type osvQueryItem struct {
	Package struct {
		Name      string `json:"name"`
		Ecosystem string `json:"ecosystem"`
	} `json:"package"`
	Version string `json:"version"`
}

type osvRawVuln struct {
	ID        string   `json:"id"`
	Summary   string   `json:"summary"`
	Details   string   `json:"details"`
	Aliases   []string `json:"aliases"`
	Published string   `json:"published"`
	Modified  string   `json:"modified"`
	Severity []struct {
		Type  string `json:"type"`
		Score string `json:"score"`
	} `json:"severity"`
	DatabaseSpecific map[string]any `json:"database_specific"`
	Affected         []struct {
		Package struct {
			Name      string `json:"name"`
			Ecosystem string `json:"ecosystem"`
		} `json:"package"`
		EcosystemSpecific map[string]any `json:"ecosystem_specific"`
		Ranges            []struct {
			Type   string `json:"type"`
			Events []struct {
				Introduced string `json:"introduced,omitempty"`
				Fixed      string `json:"fixed,omitempty"`
			} `json:"events"`
		} `json:"ranges"`
	} `json:"affected"`
}

func (s *Store) securityCenter(ctx context.Context) *SecurityCenterManager {
	s.securityMu.Lock()
	defer s.securityMu.Unlock()
	if s.security != nil {
		return s.security
	}
	scCtx, cancel := context.WithCancel(ctx)
	sc := &SecurityCenterManager{
		store:    s,
		ctx:      scCtx,
		cancel:   cancel,
		osvCache: make(map[string]osvVulnDetail),
	}
	s.security = sc
	return sc
}

func (sc *SecurityCenterManager) Close() {
	if sc == nil {
		return
	}
	sc.mu.Lock()
	sc.closed = true
	sc.cancel()
	sc.mu.Unlock()
	sc.workers.Wait()
}

func (sc *SecurityCenterManager) isRunning() bool {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sc.running
}

func (sc *SecurityCenterManager) doHTTP(ctx context.Context, method, rawURL string, body []byte) ([]byte, int, error) {
	if sc != nil && sc.httpFetch != nil {
		return sc.httpFetch(ctx, method, rawURL, body)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(reqCtx, method, rawURL, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "SSH-Gateway-SecurityCenter/1.0")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	client := &http.Client{
		Timeout: 25 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("安全源重定向次数过多")
			}
			return nil
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, securityFeedMaxBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(data) > securityFeedMaxBytes {
		return nil, resp.StatusCode, fmt.Errorf("安全源响应超过 16 MiB 限制")
	}
	return data, resp.StatusCode, nil
}

func (sc *SecurityCenterManager) SyncSource(ctx context.Context, sourceID string) (SecuritySource, error) {
	src, err := sc.store.GetSecuritySource(ctx, sourceID)
	if err != nil {
		return SecuritySource{}, err
	}

	switch src.Kind {
	case "osv":
		probePayload, _ := json.Marshal(map[string]any{
			"queries": []map[string]any{
				{
					"package": map[string]string{"name": "openssl", "ecosystem": "Debian"},
					"version": "3.0.0",
				},
			},
		})
		data, code, fetchErr := sc.doHTTP(ctx, http.MethodPost, src.URL, probePayload)
		if fetchErr != nil {
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, fetchErr)
			return SecuritySource{}, fail(502, "连接 OSV 漏洞源失败："+fetchErr.Error())
		}
		if code < 200 || code >= 300 {
			syncErr := fmt.Errorf("OSV 接口返回 HTTP %d", code)
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, syncErr)
			return SecuritySource{}, fail(502, syncErr.Error())
		}
		var parsed struct {
			Results []struct {
				Vulns []osvRawVuln `json:"vulns"`
			} `json:"results"`
		}
		if err := json.Unmarshal(data, &parsed); err != nil {
			syncErr := fmt.Errorf("解析 OSV 响应失败：%w", err)
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, syncErr)
			return SecuritySource{}, fail(502, syncErr.Error())
		}
		var intelItems []SecurityIntelItem
		if len(parsed.Results) > 0 {
			for _, raw := range parsed.Results[0].Vulns {
				if raw.ID == "" {
					continue
				}
				d := parseOSVRawVuln(raw, "openssl", "Debian")
				intelItems = append(intelItems, osvDetailToIntelItem(src.ID, "Debian", "openssl", d))
			}
		}
		count, _ := sc.store.upsertSourceIntelItems(ctx, src.ID, intelItems)
		if err := sc.store.updateSecuritySourceSyncState(ctx, src.ID, count, nil, nil); err != nil {
			return SecuritySource{}, err
		}

	case "cisa_kev":
		data, code, fetchErr := sc.doHTTP(ctx, http.MethodGet, src.URL, nil)
		if fetchErr != nil {
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, fetchErr)
			return SecuritySource{}, fail(502, "拉取 CISA KEV 目录失败："+fetchErr.Error())
		}
		if code < 200 || code >= 300 {
			syncErr := fmt.Errorf("CISA KEV 接口返回 HTTP %d", code)
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, syncErr)
			return SecuritySource{}, fail(502, syncErr.Error())
		}
		var feed struct {
			Vulnerabilities []struct {
				CVEID                      string `json:"cveID"`
				VendorProject              string `json:"vendorProject"`
				Product                    string `json:"product"`
				VulnerabilityName          string `json:"vulnerabilityName"`
				ShortDescription           string `json:"shortDescription"`
				RequiredAction             string `json:"requiredAction"`
				DateAdded                  string `json:"dateAdded"`
				DueDate                    string `json:"dueDate"`
				KnownRansomwareCampaignUse string `json:"knownRansomwareCampaignUse"`
			} `json:"vulnerabilities"`
		}
		if err := json.Unmarshal(data, &feed); err != nil {
			syncErr := fmt.Errorf("解析 CISA KEV 数据失败：%w", err)
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, syncErr)
			return SecuritySource{}, fail(502, syncErr.Error())
		}
		entries := make([]SecurityKEVEntry, 0, len(feed.Vulnerabilities))
		for _, v := range feed.Vulnerabilities {
			cve := strings.ToUpper(strings.TrimSpace(v.CVEID))
			if cve == "" {
				continue
			}
			entries = append(entries, SecurityKEVEntry{
				CVEID:          cve,
				Vendor:         strings.TrimSpace(v.VendorProject),
				Product:        strings.TrimSpace(v.Product),
				Name:           strings.TrimSpace(v.VulnerabilityName),
				Description:    strings.TrimSpace(v.ShortDescription),
				RequiredAction: strings.TrimSpace(v.RequiredAction),
				DateAdded:      strings.TrimSpace(v.DateAdded),
				DueDate:        strings.TrimSpace(v.DueDate),
				RansomwareUse:  strings.TrimSpace(v.KnownRansomwareCampaignUse),
			})
		}
		if err := sc.store.replaceKEVCache(ctx, entries); err != nil {
			return SecuritySource{}, err
		}
		if err := sc.store.updateSecuritySourceSyncState(ctx, src.ID, len(entries), nil, nil); err != nil {
			return SecuritySource{}, err
		}

	case "custom_url":
		data, code, fetchErr := sc.doHTTP(ctx, http.MethodGet, src.URL, nil)
		if fetchErr != nil {
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, fetchErr)
			return SecuritySource{}, fail(502, "拉取自定义安全源失败："+fetchErr.Error())
		}
		if code < 200 || code >= 300 {
			syncErr := fmt.Errorf("自定义安全源返回 HTTP %d", code)
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, syncErr)
			return SecuritySource{}, fail(502, syncErr.Error())
		}
		rules, parseErr := parseCustomFeedPayload(data)
		if parseErr != nil {
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, parseErr)
			return SecuritySource{}, fail(400, "解析自定义安全源规则失败："+parseErr.Error())
		}
		validated, valErr := validateCustomRules(rules)
		if valErr != nil {
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, valErr)
			return SecuritySource{}, valErr
		}
		if err := sc.store.updateSecuritySourceSyncState(ctx, src.ID, len(validated), validated, nil); err != nil {
			return SecuritySource{}, err
		}

	case "custom_json":
		validated, valErr := validateCustomRules(src.Rules)
		if valErr != nil {
			_ = sc.store.updateSecuritySourceSyncState(ctx, src.ID, src.ItemCount, nil, valErr)
			return SecuritySource{}, valErr
		}
		if err := sc.store.updateSecuritySourceSyncState(ctx, src.ID, len(validated), validated, nil); err != nil {
			return SecuritySource{}, err
		}
	}

	return sc.store.GetSecuritySource(ctx, src.ID)
}

func parseCustomFeedPayload(data []byte) ([]SecurityCustomRule, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("响应内容为空")
	}
	if trimmed[0] == '[' {
		var list []SecurityCustomRule
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, err
		}
		return list, nil
	}
	var wrapper struct {
		Rules []SecurityCustomRule `json:"rules"`
	}
	if err := json.Unmarshal(trimmed, &wrapper); err != nil {
		return nil, err
	}
	return wrapper.Rules, nil
}

func osvEcosystemForDistro(distroID, distroVersion, distroPretty string) string {
	id := strings.ToLower(strings.TrimSpace(distroID))
	ver := strings.TrimSpace(strings.Trim(distroVersion, `"'`))
	pretty := strings.ToUpper(strings.TrimSpace(distroPretty))

	extractMajor := func(v string) string {
		v = strings.TrimPrefix(strings.ToLower(v), "v")
		parts := strings.SplitN(v, ".", 2)
		if len(parts) > 0 && parts[0] != "" {
			if _, err := strconv.Atoi(parts[0]); err == nil {
				return parts[0]
			}
		}
		return ""
	}
	extractMajorMinor := func(v string) string {
		v = strings.TrimPrefix(strings.ToLower(v), "v")
		parts := strings.Split(v, ".")
		if len(parts) >= 2 {
			if _, err1 := strconv.Atoi(parts[0]); err1 == nil {
				if _, err2 := strconv.Atoi(parts[1]); err2 == nil {
					return parts[0] + "." + parts[1]
				}
			}
		}
		return ""
	}

	switch id {
	case "ubuntu":
		mm := extractMajorMinor(ver)
		if mm == "" {
			return "Ubuntu"
		}
		isLTS := strings.Contains(pretty, "LTS")
		if !isLTS {
			parts := strings.Split(mm, ".")
			if len(parts) == 2 && parts[1] == "04" {
				if yr, err := strconv.Atoi(parts[0]); err == nil && yr%2 == 0 {
					isLTS = true
				}
			}
		}
		if isLTS {
			return "Ubuntu:" + mm + ":LTS"
		}
		return "Ubuntu:" + mm
	case "debian":
		if major := extractMajor(ver); major != "" {
			return "Debian:" + major
		}
		return "Debian"
	case "alpine":
		if mm := extractMajorMinor(ver); mm != "" {
			return "Alpine:v" + mm
		}
		return "Alpine"
	case "rocky":
		if major := extractMajor(ver); major != "" {
			return "Rocky Linux:" + major
		}
		return "Rocky Linux"
	case "almalinux":
		if major := extractMajor(ver); major != "" {
			return "AlmaLinux:" + major
		}
		return "AlmaLinux"
	case "rhel", "centos", "ol":
		return "Red Hat"
	default:
		return ""
	}
}

func osvEcosystemMatch(affEco, targetEco string) (exact bool, compatible bool) {
	a := strings.ToLower(strings.TrimSpace(affEco))
	t := strings.ToLower(strings.TrimSpace(targetEco))
	if t == "" || a == "" {
		return false, true
	}
	if a == t || strings.HasPrefix(a, t+":") {
		return true, true
	}
	baseT := strings.SplitN(t, ":", 2)[0]
	// Allow generic unversioned ecosystem (e.g. "Ubuntu") only as fallback when no release-specific entry matches.
	if a == baseT {
		return false, true
	}
	return false, false
}

func osvVulnDetailEndpoint(queryBatchURL, vulnID string) string {
	u, err := url.Parse(queryBatchURL)
	if err != nil {
		return ""
	}
	basePath := strings.TrimSuffix(u.Path, "/querybatch")
	basePath = strings.TrimRight(basePath, "/")
	u.Path = basePath + "/vulns/" + url.PathEscape(vulnID)
	u.RawQuery = ""
	return u.String()
}

func parseOSVRawVuln(raw osvRawVuln, pkgName, ecosystem string) osvVulnDetail {
	d := osvVulnDetail{
		ID:        strings.TrimSpace(raw.ID),
		Summary:   strings.TrimSpace(raw.Summary),
		Details:   strings.TrimSpace(raw.Details),
		Published: normalizePublishedDate(raw.Published),
	}
	if d.Published == "" {
		d.Published = normalizePublishedDate(raw.Modified)
	}
	var aliases []string
	if cveIDPattern.MatchString(d.ID) {
		aliases = append(aliases, strings.ToUpper(d.ID))
	}
	for _, a := range raw.Aliases {
		a = strings.TrimSpace(a)
		if cveIDPattern.MatchString(a) {
			aliases = append(aliases, strings.ToUpper(a))
		}
	}
	d.Aliases = cleanStringList(aliases)

	// Extract fixed version and ecosystem urgency, strictly preferring entries matching the host's exact distro release.
	var ecoSeverity string
	hasPkgEntries := false
	hasExactMatch := false
	hasCompatMatch := false
	for _, aff := range raw.Affected {
		if aff.Package.Name != "" && !strings.EqualFold(aff.Package.Name, pkgName) {
			continue
		}
		hasPkgEntries = true
		exact, compat := osvEcosystemMatch(aff.Package.Ecosystem, ecosystem)
		if exact {
			hasExactMatch = true
		}
		if compat {
			hasCompatMatch = true
		}
	}
	if hasPkgEntries && !hasExactMatch && !hasCompatMatch && ecosystem != "" {
		d.NotAffectedForEco = true
	}

	for _, aff := range raw.Affected {
		if aff.Package.Name != "" && !strings.EqualFold(aff.Package.Name, pkgName) {
			continue
		}
		exact, compat := osvEcosystemMatch(aff.Package.Ecosystem, ecosystem)
		if hasExactMatch && !exact {
			continue
		}
		if !hasExactMatch && !compat {
			continue
		}
		if aff.EcosystemSpecific != nil {
			if st, ok := aff.EcosystemSpecific["status"].(string); ok {
				stLower := strings.ToLower(strings.TrimSpace(st))
				if stLower == "not-affected" || stLower == "does-not-exist" || stLower == "ignored" {
					d.NotAffectedForEco = true
				}
			}
		}
		if d.FixedVersion == "" {
			for _, rng := range aff.Ranges {
				for _, ev := range rng.Events {
					if strings.TrimSpace(ev.Fixed) != "" {
						d.FixedVersion = strings.TrimSpace(ev.Fixed)
						break
					}
				}
				if d.FixedVersion != "" {
					break
				}
			}
		}
		if ecoSeverity == "" && aff.EcosystemSpecific != nil {
			for _, k := range []string{"ubuntu_priority", "urgency", "severity"} {
				if v, ok := aff.EcosystemSpecific[k].(string); ok && v != "" {
					ecoSeverity = v
					break
				}
			}
		}
	}
	if ecoSeverity == "" && raw.DatabaseSpecific != nil {
		for _, k := range []string{"ubuntu_priority", "urgency", "severity"} {
			if v, ok := raw.DatabaseSpecific[k].(string); ok && v != "" {
				ecoSeverity = v
				break
			}
		}
	}

	d.Severity = classifyOSVSeverity(raw.Severity, ecoSeverity)
	if d.Summary == "" && d.Details != "" {
		firstLine := strings.SplitN(d.Details, "\n", 2)[0]
		if len(firstLine) > 180 {
			firstLine = firstLine[:180] + "..."
		}
		d.Summary = strings.TrimSpace(firstLine)
	}
	return d
}

func classifyOSVSeverity(severities []struct {
	Type  string `json:"type"`
	Score string `json:"score"`
}, distroPriority string) string {
	// 1. Prefer explicit distro security team priority (e.g. Ubuntu ubuntu_priority / Debian urgency) when present,
	// as distro advisories reflect the actual impact of the packaged software in that distribution.
	if mapped, ok := mapDistroPrioritySeverity(distroPriority); ok {
		return mapped
	}
	// 2. Otherwise compute exact CVSS v3.x Base Score (or parse numeric CVSS score).
	for _, s := range severities {
		scoreStr := strings.TrimSpace(s.Score)
		if num, err := strconv.ParseFloat(scoreStr, 64); err == nil {
			return cvssToSeverity(num)
		}
		if score, ok := computeCVSS3BaseScore(scoreStr); ok {
			return cvssToSeverity(score)
		}
	}
	return "medium"
}

func mapDistroPrioritySeverity(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "critical":
		return "critical", true
	case "high", "important":
		return "high", true
	case "medium", "moderate":
		return "medium", true
	case "low", "unimportant", "negligible", "not yet assigned":
		return "low", true
	default:
		return "", false
	}
}

// computeCVSS3BaseScore implements the official FIRST CVSS v3.0 / v3.1 Base Score specification.
func computeCVSS3BaseScore(vector string) (float64, bool) {
	v := strings.ToUpper(strings.TrimSpace(vector))
	if !strings.HasPrefix(v, "CVSS:3.") {
		return 0, false
	}
	metrics := make(map[string]string)
	for _, part := range strings.Split(v, "/") {
		k, val, ok := strings.Cut(part, ":")
		if ok {
			metrics[k] = val
		}
	}
	avMap := map[string]float64{"N": 0.85, "A": 0.62, "L": 0.55, "P": 0.20}
	acMap := map[string]float64{"L": 0.77, "H": 0.44}
	uiMap := map[string]float64{"N": 0.85, "R": 0.62}
	ciaMap := map[string]float64{"H": 0.56, "L": 0.22, "N": 0.0}

	av, ok1 := avMap[metrics["AV"]]
	ac, ok2 := acMap[metrics["AC"]]
	ui, ok3 := uiMap[metrics["UI"]]
	c, ok4 := ciaMap[metrics["C"]]
	i, ok5 := ciaMap[metrics["I"]]
	a, ok6 := ciaMap[metrics["A"]]
	scope := metrics["S"]
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || (scope != "U" && scope != "C") {
		return 0, false
	}
	var pr float64
	switch metrics["PR"] {
	case "N":
		pr = 0.85
	case "L":
		if scope == "C" {
			pr = 0.68
		} else {
			pr = 0.62
		}
	case "H":
		if scope == "C" {
			pr = 0.50
		} else {
			pr = 0.27
		}
	default:
		return 0, false
	}

	iss := 1.0 - (1.0-c)*(1.0-i)*(1.0-a)
	if iss <= 0 {
		return 0, true
	}
	var impact float64
	if scope == "U" {
		impact = 6.42 * iss
	} else {
		impact = 7.52*(iss-0.029) - 3.25*math.Pow(iss-0.02, 15)
	}
	if impact <= 0 {
		return 0, true
	}
	exploitability := 8.22 * av * ac * pr * ui
	var rawScore float64
	if scope == "U" {
		rawScore = math.Min(impact+exploitability, 10.0)
	} else {
		rawScore = math.Min(1.08*(impact+exploitability), 10.0)
	}
	// CVSS v3.1 Roundup to 1 decimal place
	rounded := math.Ceil(rawScore*10.0-1e-9) / 10.0
	return rounded, true
}

func cvssToSeverity(score float64) string {
	switch {
	case score >= 9.0:
		return "critical"
	case score >= 7.0:
		return "high"
	case score >= 4.0:
		return "medium"
	default:
		return "low"
	}
}

type installedPackage struct {
	Name         string
	Version      string
	CandidateVer string
	SecurityRepo bool
}

func (sc *SecurityCenterManager) queryOSVForPackages(ctx context.Context, osvURL, ecosystem string, pkgs []installedPackage) (map[string][]osvVulnDetail, error) {
	if ecosystem == "" || len(pkgs) == 0 {
		return nil, nil
	}
	// Limit total packages queried per host to keep scans responsive (prioritize upgradable & core security packages first).
	maxPkgs := 600
	if len(pkgs) > maxPkgs {
		pkgs = pkgs[:maxPkgs]
	}

	out := make(map[string][]osvVulnDetail)
	const batchSize = 300
	var needDetail []struct {
		pkgName string
		vulnID  string
	}

	for start := 0; start < len(pkgs); start += batchSize {
		end := start + batchSize
		if end > len(pkgs) {
			end = len(pkgs)
		}
		chunk := pkgs[start:end]
		queries := make([]osvQueryItem, len(chunk))
		for i, p := range chunk {
			queries[i].Package.Name = p.Name
			queries[i].Package.Ecosystem = ecosystem
			queries[i].Version = p.Version
		}
		payload, err := json.Marshal(map[string]any{"queries": queries})
		if err != nil {
			return out, err
		}
		data, code, err := sc.doHTTP(ctx, http.MethodPost, osvURL, payload)
		if err != nil {
			return out, err
		}
		if code < 200 || code >= 300 {
			return out, fmt.Errorf("OSV querybatch HTTP %d", code)
		}
		var resp struct {
			Results []struct {
				Vulns []osvRawVuln `json:"vulns"`
			} `json:"results"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return out, err
		}
		for i, res := range resp.Results {
			if i >= len(chunk) || len(res.Vulns) == 0 {
				continue
			}
			pkgName := chunk[i].Name
			// Cap vulns per package so a single ancient package doesn't flood 200 rows.
			limit := len(res.Vulns)
			if limit > 8 {
				limit = 8
			}
			for _, v := range res.Vulns[:limit] {
				if v.ID == "" {
					continue
				}
				if v.Summary != "" || len(v.Aliases) > 0 || len(v.Affected) > 0 {
					detail := parseOSVRawVuln(v, pkgName, ecosystem)
					out[pkgName] = append(out[pkgName], detail)
					continue
				}
				cacheKey := v.ID + "::" + ecosystem + "::" + pkgName
				sc.osvMu.RLock()
				cached, ok := sc.osvCache[cacheKey]
				sc.osvMu.RUnlock()
				if ok {
					out[pkgName] = append(out[pkgName], cached)
				} else {
					needDetail = append(needDetail, struct {
						pkgName string
						vulnID  string
					}{pkgName: pkgName, vulnID: v.ID})
				}
			}
		}
	}

	if len(needDetail) > 40 {
		needDetail = needDetail[:40]
	}
	if len(needDetail) > 0 {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 6)
		var resMu sync.Mutex
		for _, item := range needDetail {
			item := item
			wg.Add(1)
			go func() {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				detailURL := osvVulnDetailEndpoint(osvURL, item.vulnID)
				if detailURL == "" {
					return
				}
				data, code, err := sc.doHTTP(ctx, http.MethodGet, detailURL, nil)
				var detail osvVulnDetail
				if err == nil && code >= 200 && code < 300 {
					var raw osvRawVuln
					if json.Unmarshal(data, &raw) == nil && raw.ID != "" {
						detail = parseOSVRawVuln(raw, item.pkgName, ecosystem)
					}
				}
				if detail.ID == "" {
					detail = osvVulnDetail{
						ID:       item.vulnID,
						Severity: "medium",
					}
					if cveIDPattern.MatchString(item.vulnID) {
						detail.Aliases = []string{strings.ToUpper(item.vulnID)}
					}
				}
				sc.osvMu.Lock()
				sc.osvCache[item.vulnID+"::"+ecosystem+"::"+item.pkgName] = detail
				sc.osvMu.Unlock()

				resMu.Lock()
				out[item.pkgName] = append(out[item.pkgName], detail)
				resMu.Unlock()
			}()
		}
		wg.Wait()
	}

	// Persist discovered OSV advisories into security_intel_items so admins can browse them & see daily/monthly growth.
	var intelItems []SecurityIntelItem
	for pkgName, details := range out {
		for _, d := range details {
			intelItems = append(intelItems, osvDetailToIntelItem("osv", ecosystem, pkgName, d))
		}
	}
	if len(intelItems) > 0 {
		if total, upErr := sc.store.upsertSourceIntelItems(ctx, "osv", intelItems); upErr == nil {
			_ = sc.store.updateSecuritySourceSyncState(ctx, "osv", total, nil, nil)
		}
	}

	return out, nil
}

func osvDetailToIntelItem(sourceID, ecosystem, pkgName string, d osvVulnDetail) SecurityIntelItem {
	cve := ""
	if len(d.Aliases) > 0 {
		cve = d.Aliases[0]
	} else if cveIDPattern.MatchString(d.ID) {
		cve = strings.ToUpper(d.ID)
	}
	title := d.Summary
	if title == "" {
		title = fmt.Sprintf("%s (%s)", d.ID, pkgName)
	}
	prod := pkgName
	if ecosystem != "" && pkgName != "" {
		prod = ecosystem + " / " + pkgName
	}
	rem := ""
	if d.FixedVersion != "" {
		rem = "升级至修复版本：" + d.FixedVersion
	}
	return SecurityIntelItem{
		SourceID:      sourceID,
		ItemID:        d.ID,
		CVEID:         cve,
		Title:         title,
		Severity:      d.Severity,
		Product:       prod,
		Description:   d.Details,
		Remediation:   rem,
		PublishedDate: d.Published,
	}
}

// comparePkgVersion compares Debian/RPM/Alpine package version strings (epoch:upstream-revision).
// Returns -1 if a < b, 0 if a == b, +1 if a > b.
func comparePkgVersion(a, b string) int {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == b {
		return 0
	}
	epochA, restA := splitVersionEpoch(a)
	epochB, restB := splitVersionEpoch(b)
	if epochA != epochB {
		if epochA < epochB {
			return -1
		}
		return 1
	}
	upA, revA := splitVersionRevision(restA)
	upB, revB := splitVersionRevision(restB)
	if cmp := compareVersionSegment(upA, upB); cmp != 0 {
		return cmp
	}
	return compareVersionSegment(revA, revB)
}

func splitVersionEpoch(v string) (int, string) {
	if idx := strings.IndexByte(v, ':'); idx > 0 {
		if ep, err := strconv.Atoi(v[:idx]); err == nil && ep >= 0 {
			return ep, v[idx+1:]
		}
	}
	return 0, v
}

func splitVersionRevision(v string) (string, string) {
	if idx := strings.LastIndexByte(v, '-'); idx >= 0 {
		return v[:idx], v[idx+1:]
	}
	return v, ""
}

func versionCharOrder(c byte) int {
	if c == '~' {
		return -1
	}
	if c == 0 {
		return 0
	}
	if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') {
		return int(c)
	}
	return int(c) + 256
}

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func compareVersionSegment(a, b string) int {
	ia, ib := 0, 0
	for ia < len(a) || ib < len(b) {
		for (ia < len(a) && !isASCIIDigit(a[ia])) || (ib < len(b) && !isASCIIDigit(b[ib])) {
			var ca, cb byte
			if ia < len(a) && !isASCIIDigit(a[ia]) {
				ca = a[ia]
				ia++
			}
			if ib < len(b) && !isASCIIDigit(b[ib]) {
				cb = b[ib]
				ib++
			}
			oa, ob := versionCharOrder(ca), versionCharOrder(cb)
			if oa != ob {
				if oa < ob {
					return -1
				}
				return 1
			}
		}
		for ia < len(a) && a[ia] == '0' {
			ia++
		}
		for ib < len(b) && b[ib] == '0' {
			ib++
		}
		startA := ia
		for ia < len(a) && isASCIIDigit(a[ia]) {
			ia++
		}
		startB := ib
		for ib < len(b) && isASCIIDigit(b[ib]) {
			ib++
		}
		lenA := ia - startA
		lenB := ib - startB
		if lenA != lenB {
			if lenA < lenB {
				return -1
			}
			return 1
		}
		if cmp := strings.Compare(a[startA:ia], b[startB:ib]); cmp != 0 {
			return cmp
		}
	}
	return 0
}
