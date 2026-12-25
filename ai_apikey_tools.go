package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

const (
	apiKeyHTTPResponseCap   = 256 << 10
	apiKeyScriptOutputCap   = 128 << 10
	apiKeyDefaultTimeoutSec = 20
	apiKeyMaxTimeoutSec     = 60
)

func apiKeyToolSpecs() []aiToolSpec {
	return []aiToolSpec{
		{
			Name:        "key_get_info",
			Label:       "Get Key Info",
			Description: "Get metadata for the current API Key (id, name, tag, base_url, remark, masked_key, has_key, has_secret, available_placeholders). Never returns raw secrets.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "key_read_note",
			Label:       "Read Key Dashboard",
			Description: "Read the persistent System State Dashboard (GenUI DSL) bound to the current API Key.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "key_write_note",
			Label:       "Write Key Dashboard",
			Description: "ONLY call when the user explicitly asks to record, organize, or update the key dashboard (or clicks a dashboard refresh/sync button); NEVER call it unprompted during normal Q&A, status checks, troubleshooting, or write actions. Update the persistent System State Dashboard (GenUI DSL) bound to the current API Key. This is a standalone system-state dashboard — NOT a chat reply and NOT an activity/troubleshooting log. Record current system state only (health, quota/balance, active resources, verified non-secret endpoint/auth conventions, active alerts, last-synced time); NEVER write Markdown, ```ui fences, troubleshooting steps, command history, or timelines. Organize multi-category or multi-count state with Tabs(labels, children) including item counts in tab labels (e.g. \"运行中 (12)\", \"异常 (1)\"). Always read first with key_read_note and save the complete merged state via mode=\"replace\".",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"content": map[string]any{"type": "string", "description": "Pure GenUI state dashboard DSL (no Markdown, no ```ui fences, state-only without timelines/steps/logs; use Tabs to separate categories and counts)"},
					"mode":    map[string]any{"type": "string", "enum": []string{"replace", "append"}, "description": "replace (default, strongly recommended) overwrites the full state dashboard after merging with key_read_note; avoid append so old snapshots do not accumulate"},
					"purpose": map[string]any{"type": "string", "description": "Short Chinese summary of this dashboard update"},
				},
				"required": []string{"content"},
			},
		},
		{
			Name:        "key_http_request",
			Label:       "HTTP Request with Key",
			Description: "Send an HTTP/HTTPS request from this SSH Gateway host's own IP, injecting the current encrypted key via placeholders {{key}}, {{secret}}, {{base_url}}, or {{extra.<name>}} in url, headers, or body. Responses are automatically redacted.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"method":      map[string]any{"type": "string", "enum": []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"}, "description": "HTTP method (default GET)"},
					"url":         map[string]any{"type": "string", "description": "Absolute http(s) URL, or relative path starting with '/' resolved against base_url"},
					"headers":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Optional HTTP headers; may contain {{key}}, {{secret}}, {{extra.<name>}}"},
					"body":        map[string]any{"type": "string", "description": "Optional request body; may contain placeholders"},
					"timeout_sec": map[string]any{"type": "integer", "description": "Timeout in seconds (1-60, default 20)"},
					"purpose":     map[string]any{"type": "string", "description": "Short Chinese summary of this request"},
				},
				"required": []string{"url"},
			},
		},
		{
			Name:        "key_run_script",
			Label:       "Run Local Script with Key Env",
			Description: "Run a short local script from this SSH Gateway host's IP with the current key injected only into subprocess environment variables ($API_KEY, $API_SECRET, $API_BASE_URL, $API_EXTRA_*). Useful for signed cloud APIs (Aliyun, TencentCloud, AWS). Output is redacted.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"interpreter": map[string]any{"type": "string", "enum": []string{"sh", "bash", "python3"}, "description": "Script interpreter (default sh)"},
					"script":      map[string]any{"type": "string", "description": "Script source using $API_KEY / $API_SECRET / $API_BASE_URL"},
					"timeout_sec": map[string]any{"type": "integer", "description": "Timeout in seconds (1-60, default 30)"},
					"purpose":     map[string]any{"type": "string", "description": "Short Chinese summary of what the script does"},
				},
				"required": []string{"script"},
			},
		},
	}
}

func apiKeyOpenAITools() []map[string]any {
	specs := apiKeyToolSpecs()
	out := make([]map[string]any, 0, len(specs))
	for _, s := range specs {
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        s.Name,
				"description": s.Description,
				"parameters":  s.Parameters,
			},
		})
	}
	return out
}

func apiKeyAnthropicTools() []map[string]any {
	specs := apiKeyToolSpecs()
	out := make([]map[string]any, 0, len(specs))
	for _, s := range specs {
		out = append(out, map[string]any{
			"name":         s.Name,
			"description":  s.Description,
			"input_schema": s.Parameters,
		})
	}
	return out
}

func apiKeyGeminiTools() []map[string]any {
	specs := apiKeyToolSpecs()
	out := make([]map[string]any, 0, len(specs))
	for _, s := range specs {
		out = append(out, map[string]any{
			"name":        s.Name,
			"description": s.Description,
			"parameters":  toGeminiSchema(s.Parameters),
		})
	}
	return out
}

func apiKeyPiToolsJSON() string {
	specs := apiKeyToolSpecs()
	arr := make([]map[string]any, 0, len(specs))
	for _, s := range specs {
		arr = append(arr, map[string]any{
			"name":        s.Name,
			"label":       s.Label,
			"description": s.Description,
			"parameters":  s.Parameters,
		})
	}
	b, _ := json.Marshal(arr)
	return string(b)
}

const apiKeyNoteSystemPrompt = `
[API Key State Dashboard Specification — strictly for key_write_note, separate from chat replies]
The bound dashboard panel is a persistent System State Dashboard rendered strictly as raw GenUI DSL (Markdown is DISABLED; NEVER wrap key_write_note content in ` + "```ui" + ` fences).
STRICT TRIGGER RULE: ONLY call key_write_note when the user explicitly asks to record, organize, or update the dashboard (or triggers a dashboard refresh prompt). NEVER create, modify, or overwrite the dashboard unprompted during normal Q&A, status checks, troubleshooting, or write operations — simply reply in chat.

Content rules (Record System State ONLY, NEVER Process):
- Record ONLY the current, verified state of the system behind this key: connectivity/health, balance/quota/usage, current resource inventory (instances, domains, models, buckets, rules, keys, etc.), verified non-secret endpoint/auth conventions (base URL, header format, key paths, rate limits, IP allowlist status), active unresolved alerts, and the latest sync timestamp.
- NEVER record investigation steps, command/script execution process, trial-and-error attempts, historical check logs, or chronological activity narratives.
- Do NOT use process/chat components (Timeline, Steps, Logs, Plan, FillTerminal, FollowUps) in the key dashboard.
- Always call key_read_note first, merge new findings into existing verified facts by overwriting stale values in place (deduplicating and removing resolved alerts), and save the complete dashboard with key_write_note(mode="replace"). Never append historical snapshots.

Structure & Tabs rules (Use Tabs extensively to separate categories and counts):
- Wrap the entire dashboard in one top-level Card("<Key or Service Name>", [...]).
- Place a compact top summary Row([Metric(...), ...]) with 2-4 key KPIs (e.g. status, balance/quota, resource totals, last sync time), plus a single Callout(..., tone: "warn"|"bad") only when active alerts exist.
- Use Tabs(labels, children) as the primary body to partition distinct categories and item counts instead of dumping everything into one long flat view. Put item counts directly in tab labels when applicable, e.g. ["概览", "运行中 (12)", "已停止 (3)", "异常 (1)", "接口与配额"] or ["概览", "实例 (8)", "域名 (5)", "模型 (24)", "接口约定"].
- When a single category has multiple subsets or large counts (e.g. grouped by region, status, or resource type), use nested Tabs or local Choice($filter, [...]) state filtering inside that tab so each panel stays compact and scannable.
- Tabs syntax rule: labels and children MUST have the exact same length (1-to-1 match), and each entry in children MUST be a single container node (prefer Stack([...])).
- Keep actionable refresh buttons (Button(..., Send(...))) concise in a single footer Row or dedicated action section to re-sync all state or a specific tab.

Key Dashboard GenUI DSL syntax (function-call expressions only; NEVER YAML/indented blocks or Markdown):
- One statement per line; double-quote all strings; wrap children/rows in [...]; named arguments go last.
- Optional local reactive state: $filter = "all" · bindings: name = expr · helpers: f = (a) => expr · JS expressions (?: ?? ?. ...spread, array/string methods, Math.*, round(x, d), fmt(x, d), sum(list)); no if/for/reassignment.
- Allowed components (tone: neutral|good|warn|bad|info):
  * Layout: Card(title, children) · Tabs(labels, children) · Stack(children) · Row(children) · Grid(children, columns?) · Details(title, children, open?) · Divider()
  * State & Data: Metric(label, value, note?, tone?) · Badge(text, tone?) · KeyValue(pairs) · Table(columns, rows) · Progress(value, max?, label?, tone?) · Gauge(value, min?, max?, label?, tone?) · SegmentedBar(parts, unit?) · Chart(type: "bar"|"line"|"area"|"pie", labels, series, unit?, stacked?) · Callout(text, tone?, title?) · Text(text, tone?) · List(items) · Status(items) · Findings(items, title?)
  * Controls & Actions: Choice($v, options, label?) · Select($v, options, label?) · Button(label, action?, variant: "primary"|"secondary"|"destructive"?) · Send(text) · Set($state, value) · Copy(text)

State Dashboard Example (pass raw DSL below to key_write_note without fences):
Card("Cloud Prod Key", [
  Row([
    Metric("连通状态", "正常", note: "本机 IP 已放行", tone: "good"),
    Metric("可用余额", "$128.40", note: "配额 64%", tone: "info"),
    Metric("资源总数", "15", note: "异常 1", tone: "warn"),
    Metric("最近同步", "2026-12-20 10:00")
  ]),
  Tabs(
    ["概览", "运行中 (12)", "已停止 (3)", "异常 (1)", "接口与配置"],
    [
      Stack([
        Progress(64, 100, label: "月度配额使用率", tone: "info"),
        KeyValue({"服务类型": "Cloud API", "出口 IP 限制": "已放行", "限流": "60 req/min"})
      ]),
      Stack([
        Table(["名称", "地域", "规格", "状态"], [
          ["web-01", "ap-shanghai", "4C8G", Badge("运行中", tone: "good")]
        ])
      ]),
      Stack([
        Table(["名称", "地域", "状态"], [
          ["batch-02", "ap-beijing", Badge("已停止", tone: "neutral")]
        ])
      ]),
      Stack([
        Callout("实例 db-replica 磁盘使用率 91%", tone: "warn", title: "当前告警")
      ]),
      Stack([
        KeyValue({"Base URL": "https://api.example.com", "鉴权头": "Authorization: Bearer {{key}}", "健康检查": "GET /v1/status"})
      ])
    ]
  ),
  Row([
    Button("刷新全部状态", Send("请先读取当前 Key 看板，复核最新状态并原地更新状态看板（保持 Tabs 分栏结构，只记录当前状态）。"), variant: "primary"),
    Button("复查异常项", Send("请核对当前异常项的最新状态，已恢复则移除并更新各 Tab 计数。"), variant: "secondary")
  ])
])`

func buildAPIKeySystemPrompt(item APIKeyItem, mode string, genui bool, isAdmin bool) string {
	var b strings.Builder
	b.WriteString("You are the SSH Gateway API Key Assistant (Key 助手) working on a specific encrypted API Key.\n")
	b.WriteString(fmt.Sprintf("Current Key: name=%q, tag=%q, base_url=%q, masked_key=%q, has_key=%v, has_secret=%v.\n",
		item.Name, item.Tag, item.BaseURL, item.MaskedKey, item.HasKey, item.HasSecret))
	if item.Remark != "" {
		b.WriteString(fmt.Sprintf("Remark: %s\n", item.Remark))
	}
	if len(item.ExtraKeys) > 0 {
		b.WriteString(fmt.Sprintf("Extra secret fields available as {{extra.<name>}} or $API_EXTRA_<NAME>: %s\n", strings.Join(item.ExtraKeys, ", ")))
	}
	b.WriteString("All outbound requests run directly from this SSH Gateway host's own IP address.\n")
	if !isAdmin {
		b.WriteString("Current user is a delegated non-admin user: key_run_script is disabled; use key_get_info, key_read_note, key_write_note, and key_http_request only.\n")
	}
	b.WriteString(fmt.Sprintf("Current execution mode: %s.\n", mode))
	switch mode {
	case "chat":
		b.WriteString("Chat-only mode: tools are disabled. Give concise advice only.\n")
	case "full":
		b.WriteString("Full mode: all key tools (dashboard read/write, HTTP requests, scripts) execute immediately.\n")
	default:
		b.WriteString("Protected mode: key_get_info, key_read_note, key_write_note, and GET/HEAD key_http_request run immediately; non-GET HTTP requests and key_run_script generate an administrator approval card.\n")
	}
	b.WriteString("Rules:\n")
	b.WriteString("1. Never ask the user to paste the raw secret key if has_key is already true; use {{key}} / {{secret}} / {{base_url}} placeholders in key_http_request, or $API_KEY / $API_SECRET / $API_BASE_URL in key_run_script.\n")
	b.WriteString("2. NEVER call key_write_note unless the user explicitly asks to record, organize, or update the dashboard (or triggers a dashboard refresh prompt). Do NOT proactively or automatically update the dashboard after queries, checks, or write operations — answer in chat only. When explicitly requested, follow the standalone API Key State Dashboard Specification below (persistent System State Dashboard, raw GenUI DSL without fences, state-only without process/timelines, organized with Tabs by category and count).\n")
	b.WriteString("3. Never attempt to print, echo, or exfiltrate raw credentials.\n")
	b.WriteString("4. Reply concisely in Chinese (unless the user writes in English).\n")
	if genui {
		b.WriteString("5. Chat reply format: interactive chat cards (wrapped in ```ui fences) are enabled per the Chat Inline Interactive UI section below, strictly for chat messages — do NOT mix chat-only components (like Timeline/Steps/Logs/Plan) into key_write_note.\n")
	} else {
		b.WriteString("5. Chat reply format: keep chat replies in concise plain text only (do NOT emit ```ui blocks in chat replies). Use GenUI DSL strictly for key_write_note per the API Key State Dashboard Specification below.\n")
	}
	b.WriteString(apiKeyNoteSystemPrompt)
	b.WriteString("\n")
	if genui {
		b.WriteString(aiGenUISystemPrompt)
		b.WriteString("\n")
	}
	return b.String()
}

type gatewayAPIKeyExecutor struct {
	web       *Web
	req       *http.Request
	sessionID string
	keyID     string
	mode      string
}

func (e *gatewayAPIKeyExecutor) Execute(ctx context.Context, toolName string, args map[string]any) (string, AIToolTrace, *AIApproval, error) {
	if !e.web.canAccessAPIKey(e.req, e.keyID) {
		return "", AIToolTrace{}, nil, fail(403, "没有此 Key 的访问权限")
	}
	if e.mode == "chat" {
		return "Key tools are disabled in chat-only mode.", AIToolTrace{}, nil, fmt.Errorf("chat-only mode does not allow key tools")
	}
	if args == nil {
		args = map[string]any{}
	}

	switch toolName {
	case "key_get_info", "key_read_note":
		start := time.Now()
		out, err := e.runAPIKeyTool(ctx, toolName, args)
		cmdLabel := formatAPIKeyToolSummary(toolName, args)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: cmdLabel, Status: "error", Output: err.Error()}, nil, err
		}
		status := fmt.Sprintf("readonly · %dms", time.Since(start).Milliseconds())
		return out, AIToolTrace{Name: toolName, Command: cmdLabel, Status: status, Output: out}, nil, nil

	case "key_write_note":
		start := time.Now()
		out, err := e.runAPIKeyTool(ctx, toolName, args)
		cmdLabel := formatAPIKeyToolSummary(toolName, args)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: cmdLabel, Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		status := fmt.Sprintf("updated · %dms", time.Since(start).Milliseconds())
		return out, AIToolTrace{Name: toolName, Command: cmdLabel, Status: status, Output: out, Write: true}, nil, nil

	case "key_http_request":
		method := strings.ToUpper(strings.TrimSpace(strMapArg(args, "method")))
		if method == "" {
			method = http.MethodGet
		}
		isReadonly := method == http.MethodGet || method == http.MethodHead
		cmdSummary := formatAPIKeyToolSummary(toolName, args)
		if !isReadonly && e.mode != "full" {
			return e.requestApproval(toolName, args, cmdSummary, "对外发起非只读 HTTP 请求（经本机 IP 出口并注入当前 Key）。")
		}
		start := time.Now()
		out, err := e.runAPIKeyTool(ctx, toolName, args)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: cmdSummary, Status: "error", Output: err.Error(), Write: !isReadonly}, nil, err
		}
		label := "readonly"
		if !isReadonly {
			label = "executed"
		}
		status := fmt.Sprintf("%s · %dms", label, time.Since(start).Milliseconds())
		return out, AIToolTrace{Name: toolName, Command: cmdSummary, Status: status, Output: out, Write: !isReadonly}, nil, nil

	case "key_run_script":
		if !e.web.isAdmin(e.req) {
			return "", AIToolTrace{}, nil, fail(403, "仅管理员可执行本机脚本")
		}
		cmdSummary := formatAPIKeyToolSummary(toolName, args)
		if e.mode != "full" {
			return e.requestApproval(toolName, args, cmdSummary, "在本机执行脚本（环境变量注入当前 Key，输出自动脱敏）。")
		}
		start := time.Now()
		out, err := e.runAPIKeyTool(ctx, toolName, args)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: cmdSummary, Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		status := fmt.Sprintf("executed · %dms", time.Since(start).Milliseconds())
		return out, AIToolTrace{Name: toolName, Command: cmdSummary, Status: status, Output: out, Write: true}, nil, nil

	default:
		return "", AIToolTrace{}, nil, fmt.Errorf("unknown api key tool: %s", toolName)
	}
}

func (e *gatewayAPIKeyExecutor) requestApproval(toolName string, args map[string]any, cmdSummary, impact string) (string, AIToolTrace, *AIApproval, error) {
	purpose := strings.TrimSpace(strMapArg(args, "purpose"))
	if purpose == "" {
		if toolName == "key_run_script" {
			purpose = "运行带 Key 环境变量的本机脚本"
		} else {
			purpose = "使用当前 Key 发起 HTTP 请求"
		}
	}
	rawPayload, err := json.Marshal(args)
	if err != nil {
		return "", AIToolTrace{}, nil, err
	}
	encPayload, err := e.web.store.encryptAIKey("approval:"+e.sessionID, string(rawPayload))
	if err != nil {
		return "", AIToolTrace{}, nil, err
	}
	ap := &AIApproval{
		Kind:       "write",
		State:      "pending",
		Title:      purpose,
		Impact:     impact,
		ToolName:   toolName,
		Command:    cmdSummary,
		PayloadEnc: encPayload,
	}
	return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
}

func formatAPIKeyToolSummary(toolName string, args map[string]any) string {
	switch toolName {
	case "key_http_request":
		m := strings.ToUpper(strings.TrimSpace(strMapArg(args, "method")))
		if m == "" {
			m = "GET"
		}
		return fmt.Sprintf("key_http_request %s %s", m, strings.TrimSpace(strMapArg(args, "url")))
	case "key_write_note":
		mode := strings.TrimSpace(strMapArg(args, "mode"))
		if mode == "" {
			mode = "replace"
		}
		return fmt.Sprintf("key_write_note (%s, %d bytes)", mode, len(strMapArg(args, "content")))
	case "key_run_script":
		interp := strings.TrimSpace(strMapArg(args, "interpreter"))
		if interp == "" {
			interp = "sh"
		}
		return fmt.Sprintf("key_run_script (%s)", interp)
	default:
		return toolName
	}
}

func redactAPIKeyText(text string, sec apiKeySecrets) string {
	if text == "" {
		return text
	}
	secrets := make([]string, 0, 2+len(sec.Extra))
	if len(sec.Key) >= 4 {
		secrets = append(secrets, sec.Key)
	}
	if len(sec.Secret) >= 4 {
		secrets = append(secrets, sec.Secret)
	}
	for _, v := range sec.Extra {
		if len(v) >= 4 {
			secrets = append(secrets, v)
		}
	}
	// Replace longer secrets first to avoid partial overlaps.
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	out := text
	for _, s := range secrets {
		out = strings.ReplaceAll(out, s, "[REDACTED]")
		if enc := url.QueryEscape(s); enc != "" && enc != s {
			out = strings.ReplaceAll(out, enc, "[REDACTED]")
		}
	}
	return out
}

func expandAPIKeyPlaceholders(raw string, item APIKeyItem, sec apiKeySecrets) string {
	if raw == "" || !strings.Contains(raw, "{{") {
		return raw
	}
	out := strings.ReplaceAll(raw, "{{key}}", sec.Key)
	out = strings.ReplaceAll(out, "{{secret}}", sec.Secret)
	out = strings.ReplaceAll(out, "{{base_url}}", item.BaseURL)
	for k, v := range sec.Extra {
		out = strings.ReplaceAll(out, "{{extra."+k+"}}", v)
	}
	return out
}

func (e *gatewayAPIKeyExecutor) runAPIKeyTool(ctx context.Context, toolName string, args map[string]any) (string, error) {
	switch toolName {
	case "key_get_info":
		item, err := e.web.store.getAPIKeyItem(ctx, e.keyID)
		if err != nil {
			return "", err
		}
		placeholders := []string{}
		if item.HasKey {
			placeholders = append(placeholders, "{{key}}")
		}
		if item.HasSecret {
			placeholders = append(placeholders, "{{secret}}")
		}
		if item.BaseURL != "" {
			placeholders = append(placeholders, "{{base_url}}")
		}
		for _, k := range item.ExtraKeys {
			placeholders = append(placeholders, "{{extra."+k+"}}")
		}
		b, _ := json.MarshalIndent(map[string]any{
			"id":                     item.ID,
			"name":                   item.Name,
			"tag":                    item.Tag,
			"base_url":               item.BaseURL,
			"remark":                 item.Remark,
			"masked_key":             item.MaskedKey,
			"has_key":                item.HasKey,
			"has_secret":             item.HasSecret,
			"available_placeholders": placeholders,
			"updated_at":             item.UpdatedAt,
		}, "", "  ")
		return string(b), nil

	case "key_read_note":
		res, err := e.web.store.recordAPIKeyNote(ctx, e.keyID, "read", "", "", false)
		if err != nil {
			return "", err
		}
		b, _ := json.MarshalIndent(res, "", "  ")
		return string(b), nil

	case "key_write_note":
		content := stripGenUIFence(strMapArg(args, "content"))
		mode := strings.TrimSpace(strMapArg(args, "mode"))
		if mode == "" {
			mode = "replace"
		}
		if mode != "replace" && mode != "append" {
			return "", fmt.Errorf("mode 仅支持 replace 或 append")
		}
		finalContent := content
		if mode == "append" {
			cur, err := e.web.store.recordAPIKeyNote(ctx, e.keyID, "read", "", "", false)
			if err != nil {
				return "", err
			}
			existing := cur["content"]
			if existing != "" && !strings.HasSuffix(existing, "\n") {
				existing += "\n"
			}
			finalContent = existing + content
		}
		if len(finalContent) > noteLimit {
			return "", fail(413, "看板内容超过 2 MiB 限制")
		}
		res, err := e.web.store.recordAPIKeyNote(ctx, e.keyID, "write", finalContent, "", true)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("看板已保存（version=%s，共 %d 字节）", res["version"], len(finalContent)), nil

	case "key_http_request":
		item, sec, _, err := e.web.store.loadAPIKeyWithSecrets(ctx, e.keyID)
		if err != nil {
			return "", err
		}
		method := strings.ToUpper(strings.TrimSpace(strMapArg(args, "method")))
		if method == "" {
			method = http.MethodGet
		}
		switch method {
		case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead:
		default:
			return "", fmt.Errorf("不支持的 HTTP 方法: %s", method)
		}
		rawURL := strings.TrimSpace(strMapArg(args, "url"))
		if rawURL == "" {
			return "", fmt.Errorf("url 不能为空")
		}
		if strings.HasPrefix(rawURL, "/") {
			if item.BaseURL == "" {
				return "", fmt.Errorf("当前 Key 未配置 base_url，请提供完整 http(s) URL")
			}
			rawURL = item.BaseURL + rawURL
		}
		expandedURL := expandAPIKeyPlaceholders(rawURL, item, sec)
		parsed, err := url.Parse(expandedURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
			return "", fmt.Errorf("无效的 HTTP/HTTPS URL")
		}

		timeoutSec, _ := intMapArg(args, "timeout_sec")
		if timeoutSec <= 0 {
			timeoutSec = apiKeyDefaultTimeoutSec
		}
		if timeoutSec > apiKeyMaxTimeoutSec {
			timeoutSec = apiKeyMaxTimeoutSec
		}
		reqCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
		defer cancel()

		var bodyReader io.Reader
		if rawBody := strMapArg(args, "body"); rawBody != "" {
			bodyReader = strings.NewReader(expandAPIKeyPlaceholders(rawBody, item, sec))
		}
		httpReq, err := http.NewRequestWithContext(reqCtx, method, parsed.String(), bodyReader)
		if err != nil {
			return "", fmt.Errorf("构造请求失败: %s", redactAPIKeyText(err.Error(), sec))
		}
		if hm, ok := args["headers"].(map[string]any); ok {
			for hk, hv := range hm {
				name := strings.TrimSpace(hk)
				if name == "" {
					continue
				}
				val := expandAPIKeyPlaceholders(fmt.Sprint(hv), item, sec)
				httpReq.Header.Set(name, val)
			}
		}
		client := &http.Client{
			Timeout: time.Duration(timeoutSec) * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("重定向次数过多")
				}
				if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
					req.Header.Del("Authorization")
					req.Header.Del("X-API-Key")
					req.Header.Del("Api-Key")
				}
				return nil
			},
		}
		resp, err := client.Do(httpReq)
		if err != nil {
			return "", fmt.Errorf("请求失败: %s", redactAPIKeyText(err.Error(), sec))
		}
		defer resp.Body.Close()

		limited, err := io.ReadAll(io.LimitReader(resp.Body, apiKeyHTTPResponseCap+1))
		if err != nil {
			return "", fmt.Errorf("读取响应失败: %s", redactAPIKeyText(err.Error(), sec))
		}
		truncated := len(limited) > apiKeyHTTPResponseCap
		if truncated {
			limited = limited[:apiKeyHTTPResponseCap]
		}
		respHeaders := map[string]string{}
		for _, hk := range []string{"Content-Type", "X-Request-Id", "X-Ratelimit-Remaining", "Retry-After", "Date"} {
			if v := resp.Header.Get(hk); v != "" {
				respHeaders[hk] = redactAPIKeyText(v, sec)
			}
		}
		outObj := map[string]any{
			"status_code": resp.StatusCode,
			"status":      resp.Status,
			"headers":     respHeaders,
			"body":        redactAPIKeyText(string(limited), sec),
			"truncated":   truncated,
		}
		b, _ := json.MarshalIndent(outObj, "", "  ")
		return string(b), nil

	case "key_run_script":
		if !e.web.isAdmin(e.req) {
			return "", fail(403, "仅管理员可执行本机脚本")
		}
		item, sec, _, err := e.web.store.loadAPIKeyWithSecrets(ctx, e.keyID)
		if err != nil {
			return "", err
		}
		interp := strings.TrimSpace(strMapArg(args, "interpreter"))
		if interp == "" {
			interp = "sh"
		}
		var cmdArgs []string
		switch interp {
		case "sh":
			cmdArgs = []string{"-c"}
		case "bash":
			cmdArgs = []string{"-c"}
		case "python3":
			cmdArgs = []string{"-c"}
		default:
			return "", fmt.Errorf("不支持的脚本解释器: %s", interp)
		}
		script := strMapArg(args, "script")
		if strings.TrimSpace(script) == "" {
			return "", fmt.Errorf("script 不能为空")
		}
		timeoutSec, _ := intMapArg(args, "timeout_sec")
		if timeoutSec <= 0 {
			timeoutSec = 30
		}
		if timeoutSec > apiKeyMaxTimeoutSec {
			timeoutSec = apiKeyMaxTimeoutSec
		}
		runCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
		defer cancel()

		cmd := exec.CommandContext(runCtx, interp, append(cmdArgs, script)...)
		env := append([]string{}, os.Environ()...)
		env = append(env,
			"API_KEY="+sec.Key,
			"API_SECRET="+sec.Secret,
			"API_BASE_URL="+item.BaseURL,
		)
		for k, v := range sec.Extra {
			envName := "API_EXTRA_" + strings.ToUpper(strings.ReplaceAll(k, "-", "_"))
			env = append(env, envName+"="+v)
		}
		cmd.Env = env
		var buf bytes.Buffer
		lw := &limitedWriter{w: &buf, limit: apiKeyScriptOutputCap}
		cmd.Stdout = lw
		cmd.Stderr = lw
		runErr := cmd.Run()
		output := redactAPIKeyText(buf.String(), sec)
		if lw.truncated {
			output += "\n...[output truncated]"
		}
		if runErr != nil {
			if output != "" {
				return "", fmt.Errorf("%s\n%s", redactAPIKeyText(runErr.Error(), sec), output)
			}
			return "", fmt.Errorf("%s", redactAPIKeyText(runErr.Error(), sec))
		}
		if output == "" {
			output = "(no output)"
		}
		return output, nil

	default:
		return "", fmt.Errorf("unknown api key tool: %s", toolName)
	}
}

type limitedWriter struct {
	w         *bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.w.Len() >= l.limit {
		l.truncated = true
		return len(p), nil
	}
	remain := l.limit - l.w.Len()
	if len(p) > remain {
		l.truncated = true
		_, _ = l.w.Write(p[:remain])
		return len(p), nil
	}
	return l.w.Write(p)
}

func stripGenUIFence(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "```") {
		return raw
	}
	nl := strings.IndexByte(trimmed, '\n')
	if nl < 0 {
		return raw
	}
	firstLine := strings.TrimSpace(trimmed[3:nl])
	if firstLine != "" && !strings.EqualFold(firstLine, "ui") {
		return raw
	}
	rest := trimmed[nl+1:]
	if strings.HasSuffix(rest, "\n```") {
		return strings.TrimSpace(rest[:len(rest)-4]) + "\n"
	}
	if strings.HasSuffix(rest, "```") {
		return strings.TrimSpace(rest[:len(rest)-3]) + "\n"
	}
	return raw
}
