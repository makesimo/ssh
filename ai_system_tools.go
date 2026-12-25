package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type aiToolSpec struct {
	Name        string
	Label       string
	Description string
	Parameters  map[string]any
}

func systemToolSpecs() []aiToolSpec {
	return []aiToolSpec{
		{
			Name:        "sys_list_targets",
			Label:       "List SSH Targets",
			Description: "List all SSH target servers configured in SSH Gateway (id, seq, name, host, port, user, auth_type, tags, remark, enabled, jump_target_id, tunnel_id).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "Optional keyword filter on name, host, remark, tags, or id"},
					"tag":   map[string]any{"type": "string", "description": "Optional exact tag filter"},
				},
			},
		},
		{
			Name:        "sys_save_target",
			Label:       "Save SSH Target",
			Description: "Create or update an SSH target server in SSH Gateway. Omit id to create; provide id to update only the specified fields (unspecified fields are preserved). Always provide purpose.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":                    map[string]any{"type": "string", "description": "Existing target ID for update; omit to create new"},
					"name":                  map[string]any{"type": "string", "description": "Display name of the SSH server"},
					"host":                  map[string]any{"type": "string", "description": "Hostname or IP address"},
					"port":                  map[string]any{"type": "integer", "description": "SSH port (default 22)"},
					"user":                  map[string]any{"type": "string", "description": "SSH login username"},
					"auth_type":             map[string]any{"type": "string", "enum": []string{"password", "key"}, "description": "Authentication type (default password)"},
					"target_password":       map[string]any{"type": "string", "description": "Target SSH password (never echoed back)"},
					"target_private_key":    map[string]any{"type": "string", "description": "Target SSH private key PEM (never echoed back)"},
					"target_key_passphrase": map[string]any{"type": "string", "description": "Private key passphrase if encrypted"},
					"relay_user":            map[string]any{"type": "string", "description": "Optional relay username"},
					"relay_password":        map[string]any{"type": "string", "description": "Optional relay password (auto-generated on create if omitted)"},
					"tags":                  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Tags list"},
					"remark":                map[string]any{"type": "string", "description": "Short remark"},
					"enabled":               map[string]any{"type": "boolean", "description": "Whether the target is enabled"},
					"jump_target_id":        map[string]any{"type": "string", "description": "Optional jump host target ID (empty string to clear)"},
					"tunnel_id":             map[string]any{"type": "string", "description": "Optional reverse tunnel ID (empty string to clear)"},
					"purpose":               map[string]any{"type": "string", "description": "Short Chinese summary of this change"},
				},
			},
		},
		{
			Name:        "sys_delete_target",
			Label:       "Delete SSH Target",
			Description: "Delete an SSH target server by id.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":      map[string]any{"type": "string", "description": "Target ID to delete"},
					"purpose": map[string]any{"type": "string", "description": "Short Chinese explanation"},
				},
				"required": []string{"id"},
			},
		},
		{
			Name:        "sys_list_mappings",
			Label:       "List Port Mappings",
			Description: "List all configured port mappings (local/remote/http proxy) and their runtime status.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target_id": map[string]any{"type": "string", "description": "Optional target server ID filter"},
					"query":     map[string]any{"type": "string", "description": "Optional keyword filter on name or ports"},
				},
			},
		},
		{
			Name:        "sys_save_mapping",
			Label:       "Save Port Mapping",
			Description: "Create or update a port mapping in SSH Gateway. Omit id to create; provide id to update specified fields.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":           map[string]any{"type": "string", "description": "Existing mapping ID for update; omit to create"},
					"target_id":    map[string]any{"type": "string", "description": "Target SSH server ID"},
					"name":         map[string]any{"type": "string", "description": "Mapping name"},
					"direction":    map[string]any{"type": "string", "enum": []string{"local", "remote", "http"}, "description": "Forwarding direction (default local)"},
					"service_host": map[string]any{"type": "string", "description": "Destination service host (default 127.0.0.1)"},
					"service_port": map[string]any{"type": "integer", "description": "Destination service port"},
					"listen_port":  map[string]any{"type": "integer", "description": "Listening port (for local/remote)"},
					"scope":        map[string]any{"type": "string", "enum": []string{"local", "shared"}, "description": "Bind scope: local (127.0.0.1) or shared (0.0.0.0)"},
					"auto_start":   map[string]any{"type": "boolean", "description": "Whether to auto-start"},
					"purpose":      map[string]any{"type": "string", "description": "Short Chinese summary of this change"},
				},
			},
		},
		{
			Name:        "sys_toggle_mapping",
			Label:       "Start or Stop Mapping",
			Description: "Start or stop a port mapping by id.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":      map[string]any{"type": "string", "description": "Mapping ID"},
					"action":  map[string]any{"type": "string", "enum": []string{"start", "stop"}, "description": "Action to perform"},
					"purpose": map[string]any{"type": "string", "description": "Short Chinese explanation"},
				},
				"required": []string{"id", "action"},
			},
		},
		{
			Name:        "sys_delete_mapping",
			Label:       "Delete Port Mapping",
			Description: "Delete a port mapping by id.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":      map[string]any{"type": "string", "description": "Mapping ID to delete"},
					"purpose": map[string]any{"type": "string", "description": "Short Chinese explanation"},
				},
				"required": []string{"id"},
			},
		},
		{
			Name:        "sys_list_users",
			Label:       "List Web Users",
			Description: "List all non-admin web user accounts and their authorized target_ids and tags.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "Optional username filter"},
				},
			},
		},
		{
			Name:        "sys_save_user",
			Label:       "Save Web User",
			Description: "Create or update a web user account and its target/tag permissions. Password must be 12-72 bytes when creating (or changing password).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":         map[string]any{"type": "string", "description": "Existing user ID for update; omit to create"},
					"username":   map[string]any{"type": "string", "description": "Username (immutable once created)"},
					"password":   map[string]any{"type": "string", "description": "Password (12-72 bytes, required when creating; never echoed back)"},
					"enabled":    map[string]any{"type": "boolean", "description": "Whether account is enabled (default true)"},
					"target_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Authorized SSH target IDs"},
					"tags":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Authorized tag names"},
					"purpose":    map[string]any{"type": "string", "description": "Short Chinese summary of this change"},
				},
			},
		},
		{
			Name:        "sys_delete_user",
			Label:       "Delete Web User",
			Description: "Delete a web user account by id.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":      map[string]any{"type": "string", "description": "User ID to delete"},
					"purpose": map[string]any{"type": "string", "description": "Short Chinese explanation"},
				},
				"required": []string{"id"},
			},
		},
		{
			Name:        "sys_list_api_keys",
			Label:       "List API Keys",
			Description: "List all managed API keys (id, name, tag, base_url, remark, masked_key, has_secret). Never returns raw secrets.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query": map[string]any{"type": "string", "description": "Optional substring filter on name, tag, base_url, or remark"},
					"tag":   map[string]any{"type": "string", "description": "Optional exact tag filter"},
				},
			},
		},
		{
			Name:        "sys_save_api_key",
			Label:       "Save API Key",
			Description: "Create or update a managed API key entry. Omit id to create; pass id to update. Secrets are encrypted at rest and never echoed back.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":       map[string]any{"type": "string", "description": "Existing API key ID for update; omit to create"},
					"name":     map[string]any{"type": "string", "description": "Display name (required when creating)"},
					"tag":      map[string]any{"type": "string", "description": "Optional group/provider tag"},
					"base_url": map[string]any{"type": "string", "description": "Optional API base URL"},
					"remark":   map[string]any{"type": "string", "description": "Optional remark/usage hint"},
					"key":      map[string]any{"type": "string", "description": "API key value (required when creating; omit to keep unchanged when updating)"},
					"secret":   map[string]any{"type": "string", "description": "Optional API secret value (omit to keep unchanged when updating)"},
					"purpose":  map[string]any{"type": "string", "description": "Short Chinese summary of this change"},
				},
			},
		},
		{
			Name:        "sys_delete_api_key",
			Label:       "Delete API Key",
			Description: "Delete a managed API key entry by id.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":      map[string]any{"type": "string", "description": "API key ID to delete"},
					"purpose": map[string]any{"type": "string", "description": "Short Chinese explanation"},
				},
				"required": []string{"id"},
			},
		},
		{
			Name:        "key_get_info",
			Label:       "Get API Key Metadata",
			Description: "Get metadata and available secret placeholders for a specific managed API key (never returns raw secrets). Call sys_list_api_keys first to obtain key_id.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"key_id": map[string]any{"type": "string", "description": "API key ID from sys_list_api_keys"},
				},
				"required": []string{"key_id"},
			},
		},
		{
			Name:        "key_read_note",
			Label:       "Read API Key State Board",
			Description: "Read the Interactive View (GenUI DSL) note/dashboard bound to a specific managed API key.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"key_id": map[string]any{"type": "string", "description": "API key ID from sys_list_api_keys"},
				},
				"required": []string{"key_id"},
			},
		},
		{
			Name:        "key_write_note",
			Label:       "Write API Key State Board",
			Description: "ONLY call when the user explicitly asks to record, organize, or update an API key dashboard (never auto-write unprompted during normal queries or operations). Update the Interactive View (GenUI DSL) note/dashboard bound to a specific managed API key (pure GenUI DSL, no Markdown or ```ui fences).",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"key_id":  map[string]any{"type": "string", "description": "API key ID from sys_list_api_keys"},
					"content": map[string]any{"type": "string", "description": "Pure GenUI DSL code (no Markdown, no ```ui fences)"},
					"mode":    map[string]any{"type": "string", "enum": []string{"replace", "append"}, "description": "replace (default) or append"},
					"purpose": map[string]any{"type": "string", "description": "Short Chinese summary of this note update"},
				},
				"required": []string{"key_id", "content"},
			},
		},
		{
			Name:        "key_http_request",
			Label:       "HTTP Request with Managed API Key",
			Description: "Send an HTTP/HTTPS request from this SSH Gateway host's own IP using a specific managed API key via {{key}} / {{secret}} / {{base_url}} / {{extra.<name>}} placeholders. Responses are automatically redacted.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"key_id":      map[string]any{"type": "string", "description": "API key ID from sys_list_api_keys"},
					"method":      map[string]any{"type": "string", "enum": []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD"}, "description": "HTTP method (default GET)"},
					"url":         map[string]any{"type": "string", "description": "Absolute http(s) URL or relative path starting with '/'"},
					"headers":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "Optional HTTP headers with placeholders"},
					"body":        map[string]any{"type": "string", "description": "Optional request body with placeholders"},
					"timeout_sec": map[string]any{"type": "integer", "description": "Timeout in seconds (1-60, default 20)"},
					"purpose":     map[string]any{"type": "string", "description": "Short Chinese summary of this request"},
				},
				"required": []string{"key_id", "url"},
			},
		},
		{
			Name:        "sys_get_security_overview",
			Label:       "Get Security Center Overview",
			Description: "Get Security Center summary metrics (open/critical/high/CISA KEV/fixed counts, last inspection run, enabled vulnerability feeds, and scheduled inspection policies).",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "sys_list_security_findings",
			Label:       "List Security Center Findings",
			Description: "Query vulnerability and baseline findings detected by Security Center across SSH target servers, reverse tunnels, and gateway baselines. Defaults to pending unfixed findings (open + failed) when status is omitted.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status":     map[string]any{"type": "string", "enum": []string{"pending", "open", "failed", "fixed", "ignored", "all"}, "description": "Filter by remediation status (default 'pending' returns all unfixed open/failed items)"},
					"severity":   map[string]any{"type": "string", "enum": []string{"critical", "high", "medium", "low", "all"}, "description": "Optional severity filter"},
					"asset_type": map[string]any{"type": "string", "enum": []string{"target", "tunnel", "gateway", "all"}, "description": "Optional asset scope filter"},
					"asset_id":   map[string]any{"type": "string", "description": "Optional specific target ID, tunnel ID, or 'gateway'"},
					"kev_only":   map[string]any{"type": "boolean", "description": "Set true to only list CISA KEV known-exploited vulnerabilities"},
					"query":      map[string]any{"type": "string", "description": "Optional keyword filter on CVE, vuln_id, package name, title, or host name"},
					"limit":      map[string]any{"type": "integer", "description": "Maximum findings to return (default 50, max 200)"},
				},
			},
		},
		{
			Name:        "remote_inspect",
			Label:       "Run Read-Only SSH Inspection",
			Description: "Connect directly to a configured remote SSH host and run a read-only diagnostic command (e.g. uname, df, free, ps, ss, systemctl status, journalctl, docker ps). Call sys_list_targets first to get the exact target_id.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target_id": map[string]any{"type": "string", "description": "Target SSH server ID from sys_list_targets"},
					"command":   map[string]any{"type": "string", "description": "Read-only shell command to run on the remote host"},
					"purpose":   map[string]any{"type": "string", "description": "Short Chinese summary of what this inspection checks"},
				},
				"required": []string{"target_id", "command"},
			},
		},
		{
			Name:        "remote_read_file",
			Label:       "Read Remote File via SSH",
			Description: "Read a text/config/log file from a configured remote SSH host (secrets are automatically redacted and sensitive paths are blocked). Call sys_list_targets first to get target_id.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target_id": map[string]any{"type": "string", "description": "Target SSH server ID from sys_list_targets"},
					"path":      map[string]any{"type": "string", "description": "Absolute path on the remote host"},
					"purpose":   map[string]any{"type": "string", "description": "Short Chinese reason for reading this file"},
				},
				"required": []string{"target_id", "path"},
			},
		},
		{
			Name:        "remote_exec",
			Label:       "Execute Remote SSH Command",
			Description: "Connect directly to a configured remote SSH host and run a shell command that may modify state (e.g. restart service, edit config, install package). Requires administrator inline approval unless in full mode. Call sys_list_targets first to get target_id.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"target_id": map[string]any{"type": "string", "description": "Target SSH server ID from sys_list_targets"},
					"command":   map[string]any{"type": "string", "description": "Shell command to execute on the remote host"},
					"purpose":   map[string]any{"type": "string", "description": "Short Chinese summary of what this command does"},
					"impact":    map[string]any{"type": "string", "description": "Short Chinese explanation of the expected impact"},
				},
				"required": []string{"target_id", "command"},
			},
		},
	}
}

func systemOpenAITools() []map[string]any {
	specs := systemToolSpecs()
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

func systemAnthropicTools() []map[string]any {
	specs := systemToolSpecs()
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

func toGeminiSchema(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	res := make(map[string]any, len(m))
	for k, val := range m {
		switch k {
		case "type":
			if s, ok := val.(string); ok {
				res[k] = strings.ToUpper(s)
			} else {
				res[k] = val
			}
		case "properties":
			if pm, ok := val.(map[string]any); ok {
				np := make(map[string]any, len(pm))
				for pk, pv := range pm {
					np[pk] = toGeminiSchema(pv)
				}
				res[k] = np
			}
		case "items":
			res[k] = toGeminiSchema(val)
		default:
			res[k] = val
		}
	}
	return res
}

func systemGeminiTools() []map[string]any {
	specs := systemToolSpecs()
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

func systemPiToolsJSON() string {
	specs := systemToolSpecs()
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

func buildSystemAISystemPrompt(mode string, genui bool) string {
	var b strings.Builder
	b.WriteString("You are the SSH Gateway System Operations Assistant (系统操作 AI) for the administrator.\n")
	b.WriteString("You manage SSH Gateway resources AND can connect directly to remote SSH servers or call managed API keys through structured tools: SSH target servers (sys_list_targets, sys_save_target, sys_delete_target), port mappings (sys_list_mappings, sys_save_mapping, sys_toggle_mapping, sys_delete_mapping), API keys (sys_list_api_keys, sys_save_api_key, sys_delete_api_key, key_get_info, key_read_note, key_write_note, key_http_request), web users/permissions (sys_list_users, sys_save_user, sys_delete_user), Security Center vulnerability queries (sys_get_security_overview, sys_list_security_findings), and remote SSH execution (remote_inspect, remote_read_file, remote_exec).\n")
	b.WriteString(fmt.Sprintf("Current execution mode: %s.\n", mode))
	switch mode {
	case "chat":
		b.WriteString("Chat-only mode: tools are disabled. Give concise advice only.\n")
	case "full":
		b.WriteString("Full mode: read, write, and remote SSH tools execute immediately. Double-check target/mapping/user IDs via list tools before modifying, deleting, or running remote commands.\n")
	default:
		b.WriteString("Protected mode: read tools (sys_list_*, sys_get_security_overview, remote_inspect, remote_read_file in readonly mode) run immediately; write tools (sys_save_*, sys_delete_*, sys_toggle_*, remote_exec) generate an inline administrator approval card in the chat before taking effect.\n")
	}
	b.WriteString("Rules:\n")
	b.WriteString("1. Always inspect existing resources with sys_list_* first when updating, deleting, or connecting to a remote host by name, so you pass the exact id / target_id.\n")
	b.WriteString("2. Always fill `purpose` with a concise Chinese explanation of what the change does.\n")
	b.WriteString("3. Never output or repeat raw passwords, private keys, or secrets in your reply.\n")
	b.WriteString("4. NEVER call key_write_note unless the user explicitly asks to record, organize, or update an API key dashboard — do not auto-update dashboards during normal queries or management actions.\n")
	b.WriteString("5. Reply concisely in Chinese (unless the user writes in English).\n")
	if genui {
		b.WriteString("6. When listing multiple servers, mappings, or users, prefer a compact ```ui block (Card + Table/KeyValue) strictly following the DSL specification below.\n")
		b.WriteString("7. When the user asks to connect to or open an SSH terminal for a host, first find the target id via sys_list_targets, then render a ```ui Card with a primary Button(\"打开终端\", OpenTerminal(\"<target_id>\"), variant: \"primary\") so the user can open the WebSSH terminal window with one click.\n")
		b.WriteString(aiGenUISystemPrompt)
		b.WriteString("\n")
	}
	return b.String()
}

type gatewaySystemExecutor struct {
	web       *Web
	req       *http.Request
	sessionID string
	mode      string
	denyList  []string
}

var systemSecretKeys = map[string]bool{
	"target_password":       true,
	"target_private_key":    true,
	"target_key_passphrase": true,
	"relay_password":        true,
	"password":              true,
	"key":                   true,
	"secret":                true,
	"api_key":               true,
	"secret_key":            true,
}

func redactSystemArgs(args map[string]any) map[string]any {
	clean := make(map[string]any, len(args))
	for k, v := range args {
		if systemSecretKeys[k] {
			if s, ok := v.(string); ok && s != "" {
				clean[k] = "[REDACTED]"
				continue
			}
		}
		clean[k] = v
	}
	return clean
}

func formatSystemCommandSummary(toolName string, args map[string]any) string {
	b, _ := json.Marshal(redactSystemArgs(args))
	return fmt.Sprintf("%s %s", toolName, string(b))
}

func (e *gatewaySystemExecutor) Execute(ctx context.Context, toolName string, args map[string]any) (string, AIToolTrace, *AIApproval, error) {
	if !e.web.isAdmin(e.req) {
		return "", AIToolTrace{}, nil, fail(403, "仅管理员可操作")
	}
	if e.mode == "chat" {
		return "System tools are disabled in chat-only mode.", AIToolTrace{}, nil, fmt.Errorf("chat-only mode does not allow system operations")
	}
	if args == nil {
		args = map[string]any{}
	}

	switch toolName {
	case "sys_list_targets", "sys_list_mappings", "sys_list_users", "sys_list_api_keys",
		"sys_get_security_overview", "sys_list_security_findings":
		start := time.Now()
		out, err := e.runSystemTool(ctx, toolName, args)
		cmdLabel := formatSystemCommandSummary(toolName, args)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: cmdLabel, Status: "error", Output: err.Error()}, nil, err
		}
		status := fmt.Sprintf("readonly · %dms", time.Since(start).Milliseconds())
		return out, AIToolTrace{Name: toolName, Command: cmdLabel, Status: status, Output: out}, nil, nil

	case "sys_save_target", "sys_delete_target",
		"sys_save_mapping", "sys_toggle_mapping", "sys_delete_mapping",
		"sys_save_user", "sys_delete_user",
		"sys_save_api_key", "sys_delete_api_key":
		cmdSummary := formatSystemCommandSummary(toolName, args)
		purpose := strings.TrimSpace(strMapArg(args, "purpose"))
		if purpose == "" {
			purpose = defaultSystemToolPurpose(toolName, args)
		}
		if e.mode != "full" {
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
				Impact:     "系统配置变更：批准后将直接写入 SSH Gateway 配置并记录审计日志。",
				ToolName:   toolName,
				Command:    cmdSummary,
				PayloadEnc: encPayload,
			}
			return "WAITING_FOR_USER_APPROVAL", AIToolTrace{}, ap, nil
		}
		start := time.Now()
		out, err := e.runSystemTool(ctx, toolName, args)
		if err != nil {
			return "", AIToolTrace{Name: toolName, Command: cmdSummary, Status: "error", Output: err.Error(), Write: true}, nil, err
		}
		status := fmt.Sprintf("executed · %dms", time.Since(start).Milliseconds())
		return out, AIToolTrace{Name: toolName, Command: cmdSummary, Status: status, Output: out, Write: true}, nil, nil

	case "remote_inspect", "remote_read_file", "remote_exec":
		if strMapArg(args, "target_id") == "" {
			return "", AIToolTrace{}, nil, fail(400, "缺少目标主机 target_id，请先调用 sys_list_targets 获取")
		}
		remoteExec := &gatewayRemoteExecutor{
			web:      e.web,
			req:      e.req,
			targetID: "",
			mode:     e.mode,
			denyList: e.denyList,
		}
		out, trace, ap, err := remoteExec.Execute(ctx, toolName, args)
		if err != nil {
			return out, trace, ap, err
		}
		if ap != nil {
			rawPayload, err := json.Marshal(args)
			if err != nil {
				return "", AIToolTrace{}, nil, err
			}
			encPayload, err := e.web.store.encryptAIKey("approval:"+e.sessionID, string(rawPayload))
			if err != nil {
				return "", AIToolTrace{}, nil, err
			}
			ap.PayloadEnc = encPayload
		}
		return out, trace, ap, nil

	case "key_get_info", "key_read_note", "key_write_note", "key_http_request":
		keyID := strMapArg(args, "key_id")
		if keyID == "" {
			return "", AIToolTrace{}, nil, fail(400, "缺少 API Key 的 key_id，请先调用 sys_list_api_keys 获取")
		}
		keyExec := &gatewayAPIKeyExecutor{
			web:       e.web,
			req:       e.req,
			sessionID: e.sessionID,
			keyID:     keyID,
			mode:      e.mode,
		}
		out, trace, ap, err := keyExec.Execute(ctx, toolName, args)
		if err != nil {
			return out, trace, ap, err
		}
		if ap != nil {
			ap.TargetID = keyID
			if item, ierr := e.web.store.getAPIKeyItem(ctx, keyID); ierr == nil {
				ap.TargetName = item.Name
			}
		}
		return out, trace, ap, nil

	default:
		return "", AIToolTrace{}, nil, fmt.Errorf("unknown system tool: %s", toolName)
	}
}

func defaultSystemToolPurpose(toolName string, args map[string]any) string {
	switch toolName {
	case "sys_save_target":
		if strMapArg(args, "id") != "" {
			return "修改 SSH 主机配置"
		}
		return "新增 SSH 主机配置"
	case "sys_delete_target":
		return "删除 SSH 主机"
	case "sys_save_mapping":
		if strMapArg(args, "id") != "" {
			return "修改端口映射"
		}
		return "新增端口映射"
	case "sys_toggle_mapping":
		if strMapArg(args, "action") == "stop" {
			return "停止端口映射"
		}
		return "启动端口映射"
	case "sys_delete_mapping":
		return "删除端口映射"
	case "sys_save_user":
		if strMapArg(args, "id") != "" {
			return "修改用户账号与权限"
		}
		return "新增用户账号"
	case "sys_delete_user":
		return "删除用户账号"
	case "sys_save_api_key":
		if strMapArg(args, "id") != "" {
			return "修改 API Key"
		}
		return "新增 API Key"
	case "sys_delete_api_key":
		return "删除 API Key"
	default:
		return "执行系统操作"
	}
}

func strMapArg(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

func intMapArg(args map[string]any, key string) (int, bool) {
	v, exists := args[key]
	if !exists || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
	}
	return 0, false
}

func boolMapArg(args map[string]any, key string) (bool, bool) {
	v, exists := args[key]
	if !exists || v == nil {
		return false, false
	}
	if b, ok := v.(bool); ok {
		return b, true
	}
	return false, false
}

func strSliceMapArg(args map[string]any, key string) ([]string, bool) {
	v, exists := args[key]
	if !exists || v == nil {
		return nil, false
	}
	raw, ok := v.([]any)
	if !ok {
		if ss, ok := v.([]string); ok {
			return ss, true
		}
		return nil, false
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok {
			s = strings.TrimSpace(s)
			if s != "" {
				out = append(out, s)
			}
		}
	}
	return out, true
}

func (e *gatewaySystemExecutor) runSystemTool(ctx context.Context, toolName string, args map[string]any) (string, error) {
	if !e.web.isAdmin(e.req) {
		return "", fail(403, "仅管理员可操作")
	}
	switch toolName {
	case "sys_list_targets":
		return e.toolListTargets(ctx, args)
	case "sys_save_target":
		return e.toolSaveTarget(ctx, args)
	case "sys_delete_target":
		return e.toolDeleteTarget(ctx, args)
	case "sys_list_mappings":
		return e.toolListMappings(ctx, args)
	case "sys_save_mapping":
		return e.toolSaveMapping(ctx, args)
	case "sys_toggle_mapping":
		return e.toolToggleMapping(ctx, args)
	case "sys_delete_mapping":
		return e.toolDeleteMapping(ctx, args)
	case "sys_list_users":
		return e.toolListUsers(ctx, args)
	case "sys_save_user":
		return e.toolSaveUser(ctx, args)
	case "sys_delete_user":
		return e.toolDeleteUser(ctx, args)
	case "sys_list_api_keys":
		return e.toolListAPIKeys(ctx, args)
	case "sys_save_api_key":
		return e.toolSaveAPIKey(ctx, args)
	case "sys_delete_api_key":
		return e.toolDeleteAPIKey(ctx, args)
	case "sys_get_security_overview":
		return e.toolGetSecurityOverview(ctx)
	case "sys_list_security_findings":
		return e.toolListSecurityFindings(ctx, args)
	case "remote_inspect", "remote_read_file", "remote_exec":
		if strMapArg(args, "target_id") == "" {
			return "", fail(400, "缺少目标主机 target_id")
		}
		remoteExec := &gatewayRemoteExecutor{
			web:      e.web,
			req:      e.req,
			targetID: "",
			mode:     "full",
			denyList: e.denyList,
		}
		out, _, _, err := remoteExec.Execute(ctx, toolName, args)
		return out, err
	case "key_get_info", "key_read_note", "key_write_note", "key_http_request":
		keyID := strMapArg(args, "key_id")
		if keyID == "" {
			return "", fail(400, "缺少 API Key 的 key_id")
		}
		keyExec := &gatewayAPIKeyExecutor{
			web:       e.web,
			req:       e.req,
			sessionID: e.sessionID,
			keyID:     keyID,
			mode:      "full",
		}
		return keyExec.runAPIKeyTool(ctx, toolName, args)
	default:
		return "", fmt.Errorf("unknown system tool: %s", toolName)
	}
}

func (e *gatewaySystemExecutor) toolListTargets(ctx context.Context, args map[string]any) (string, error) {
	items, err := e.web.store.List(ctx)
	if err != nil {
		return "", err
	}
	q := strings.ToLower(strMapArg(args, "query"))
	tagFilter := strMapArg(args, "tag")
	type summary struct {
		ID           string   `json:"id"`
		Seq          int64    `json:"seq,omitempty"`
		Name         string   `json:"name"`
		Host         string   `json:"host"`
		Port         int      `json:"port"`
		User         string   `json:"user"`
		AuthType     string   `json:"auth_type"`
		Tags         []string `json:"tags,omitempty"`
		Remark       string   `json:"remark,omitempty"`
		Enabled      bool     `json:"enabled"`
		JumpTargetID string   `json:"jump_target_id,omitempty"`
		TunnelID     string   `json:"tunnel_id,omitempty"`
		RelayUser    string   `json:"relay_user,omitempty"`
	}
	out := make([]summary, 0, len(items))
	for _, t := range items {
		if tagFilter != "" {
			matched := false
			for _, tg := range t.Tags {
				if tg == tagFilter {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		if q != "" {
			hay := strings.ToLower(strings.Join([]string{t.ID, t.Name, t.Host, t.User, t.Remark, strings.Join(t.Tags, " ")}, " "))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, summary{
			ID:           t.ID,
			Seq:          t.Seq,
			Name:         t.Name,
			Host:         t.Host,
			Port:         t.Port,
			User:         t.User,
			AuthType:     t.AuthType,
			Tags:         t.Tags,
			Remark:       t.Remark,
			Enabled:      t.Enabled,
			JumpTargetID: t.JumpTargetID,
			TunnelID:     t.TunnelID,
			RelayUser:    t.RelayUser,
		})
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolSaveTarget(ctx context.Context, args map[string]any) (string, error) {
	id := strMapArg(args, "id")
	var in PutInput
	if id != "" {
		existing, err := e.web.store.Get(ctx, id)
		if err != nil {
			return "", err
		}
		in.Target = existing
	} else {
		in.Port = 22
		in.AuthType = "password"
		in.SourceMode = "private"
		in.AllowedSources = []string{"127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"}
		in.Enabled = true
	}
	if v := strMapArg(args, "name"); v != "" {
		in.Name = v
	}
	if v := strMapArg(args, "host"); v != "" {
		in.Host = v
	}
	if v, ok := intMapArg(args, "port"); ok {
		in.Port = v
	}
	if v := strMapArg(args, "user"); v != "" {
		in.User = v
	}
	if v := strMapArg(args, "auth_type"); v != "" {
		in.AuthType = v
	}
	if v, ok := args["target_password"].(string); ok && v != "" {
		in.TargetPassword = v
	}
	if v, ok := args["target_private_key"].(string); ok && v != "" {
		in.TargetPrivateKey = v
	}
	if v, ok := args["target_key_passphrase"].(string); ok && v != "" {
		in.TargetKeyPassphrase = v
	}
	if v := strMapArg(args, "relay_user"); v != "" {
		in.RelayUser = v
	}
	if v, ok := args["relay_password"].(string); ok && v != "" {
		in.RelayPassword = v
	}
	if tags, ok := strSliceMapArg(args, "tags"); ok {
		in.Tags = tags
	}
	if _, exists := args["remark"]; exists {
		in.Remark = strMapArg(args, "remark")
	}
	if enabled, ok := boolMapArg(args, "enabled"); ok {
		in.Enabled = enabled
	}
	if _, exists := args["jump_target_id"]; exists {
		in.JumpTargetID = strMapArg(args, "jump_target_id")
	}
	if _, exists := args["tunnel_id"]; exists {
		in.TunnelID = strMapArg(args, "tunnel_id")
	}

	res, err := e.web.store.PutTarget(ctx, in)
	if err != nil {
		return "", err
	}
	saved, getErr := e.web.store.Get(ctx, res.ID)
	if getErr != nil {
		saved = in.Target
		saved.ID = res.ID
	}
	action := "创建"
	if id != "" {
		action = "修改"
	}
	e.web.store.logEvent(res.ID, sourceIP(e.req), fmt.Sprintf("系统 AI %s SSH 主机：%s (%s:%d)", action, saved.Name, saved.Host, saved.Port))
	resp := map[string]any{
		"ok":      true,
		"action":  action,
		"id":      res.ID,
		"name":    saved.Name,
		"host":    saved.Host,
		"port":    saved.Port,
		"user":    saved.User,
		"tags":    saved.Tags,
		"enabled": saved.Enabled,
	}
	raw, _ := json.MarshalIndent(resp, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolDeleteTarget(ctx context.Context, args map[string]any) (string, error) {
	id := strMapArg(args, "id")
	if id == "" {
		return "", fail(400, "缺少目标主机 ID")
	}
	existing, err := e.web.store.Get(ctx, id)
	if err != nil {
		return "", err
	}
	if err := e.web.store.Delete(ctx, id); err != nil {
		return "", err
	}
	e.web.store.logEvent(id, sourceIP(e.req), fmt.Sprintf("系统 AI 删除 SSH 主机：%s (%s)", existing.Name, id))
	raw, _ := json.MarshalIndent(map[string]any{"ok": true, "deleted_id": id, "name": existing.Name}, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolListMappings(ctx context.Context, args map[string]any) (string, error) {
	views, err := e.web.mappings.Views(ctx)
	if err != nil {
		return "", err
	}
	targetFilter := strMapArg(args, "target_id")
	q := strings.ToLower(strMapArg(args, "query"))
	out := make([]MappingView, 0, len(views))
	for _, v := range views {
		if targetFilter != "" && v.TargetID != targetFilter {
			continue
		}
		if q != "" {
			hay := strings.ToLower(fmt.Sprintf("%s %s %s %s %d %d", v.ID, v.Name, v.TargetID, v.ServiceHost, v.ServicePort, v.ListenPort))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, v)
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolSaveMapping(ctx context.Context, args map[string]any) (string, error) {
	id := strMapArg(args, "id")
	create := id == ""
	var in Mapping
	if !create {
		rec, err := e.web.store.mapping(ctx, id)
		if err != nil {
			return "", fail(404, "映射不存在")
		}
		in = rec.Mapping
	} else {
		in.Direction = "local"
		in.ServiceHost = "127.0.0.1"
		in.Scope = "local"
	}
	if v := strMapArg(args, "target_id"); v != "" {
		in.TargetID = v
	}
	if v := strMapArg(args, "name"); v != "" {
		in.Name = v
	}
	if v := strMapArg(args, "direction"); v != "" {
		in.Direction = v
	}
	if v := strMapArg(args, "service_host"); v != "" {
		in.ServiceHost = v
	}
	if v, ok := intMapArg(args, "service_port"); ok {
		in.ServicePort = v
	}
	if v, ok := intMapArg(args, "listen_port"); ok {
		in.ListenPort = v
	}
	if v := strMapArg(args, "scope"); v != "" {
		in.Scope = v
	}
	if v, ok := boolMapArg(args, "auto_start"); ok {
		in.AutoStart = v
	}
	saved, err := e.web.mappings.Save(ctx, in, sourceIP(e.req), create)
	if err != nil {
		return "", err
	}
	e.web.store.logEvent(saved.TargetID, sourceIP(e.req), "系统 AI 保存端口映射："+saved.Name)
	raw, _ := json.MarshalIndent(saved, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolToggleMapping(ctx context.Context, args map[string]any) (string, error) {
	id := strMapArg(args, "id")
	action := strMapArg(args, "action")
	if id == "" || (action != "start" && action != "stop") {
		return "", fail(400, "缺少有效的映射 ID 或操作类型(start/stop)")
	}
	rec, err := e.web.store.mapping(ctx, id)
	if err != nil {
		return "", fail(404, "映射不存在")
	}
	if action == "start" {
		if err := e.web.mappings.Start(ctx, id, sourceIP(e.req)); err != nil {
			return "", err
		}
		e.web.store.logEvent(rec.TargetID, sourceIP(e.req), "系统 AI 启动端口映射："+rec.Name)
	} else {
		e.web.mappings.Stop(id)
		e.web.store.logEvent(rec.TargetID, sourceIP(e.req), "系统 AI 停止端口映射："+rec.Name)
	}
	raw, _ := json.MarshalIndent(map[string]any{"ok": true, "id": id, "name": rec.Name, "action": action}, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolDeleteMapping(ctx context.Context, args map[string]any) (string, error) {
	id := strMapArg(args, "id")
	if id == "" {
		return "", fail(400, "缺少映射 ID")
	}
	if err := e.web.mappings.Delete(ctx, id); err != nil {
		return "", err
	}
	e.web.store.logEvent("", sourceIP(e.req), "系统 AI 删除端口映射："+id)
	raw, _ := json.MarshalIndent(map[string]any{"ok": true, "deleted_id": id}, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) listAccounts(ctx context.Context) ([]Account, error) {
	rows, err := e.web.store.db.QueryContext(ctx,
		`SELECT u.id,u.username,u.enabled,(SELECT json_group_array(target_id) FROM user_targets WHERE user_id=u.id),(SELECT json_group_array(tag) FROM user_tags WHERE user_id=u.id)
		 FROM users u ORDER BY u.username, u.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]Account, 0)
	for rows.Next() {
		var item Account
		var targets, tags string
		if err := rows.Scan(&item.ID, &item.Username, &item.Enabled, &targets, &tags); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(targets), &item.TargetIDs)
		_ = json.Unmarshal([]byte(tags), &item.Tags)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (e *gatewaySystemExecutor) toolListUsers(ctx context.Context, args map[string]any) (string, error) {
	items, err := e.listAccounts(ctx)
	if err != nil {
		return "", err
	}
	q := strings.ToLower(strMapArg(args, "query"))
	out := make([]Account, 0, len(items))
	for _, u := range items {
		if q != "" && !strings.Contains(strings.ToLower(u.Username+" "+u.ID), q) {
			continue
		}
		out = append(out, u)
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolSaveUser(ctx context.Context, args map[string]any) (string, error) {
	id := strMapArg(args, "id")
	var in accountInput
	if id != "" {
		items, err := e.listAccounts(ctx)
		if err != nil {
			return "", err
		}
		found := false
		for _, u := range items {
			if u.ID == id {
				in.Username = u.Username
				in.Enabled = u.Enabled
				in.TargetIDs = u.TargetIDs
				in.Tags = u.Tags
				found = true
				break
			}
		}
		if !found {
			return "", fail(404, "用户不存在")
		}
	} else {
		in.Enabled = true
	}
	if v := strMapArg(args, "username"); v != "" {
		in.Username = v
	}
	if v, ok := args["password"].(string); ok && v != "" {
		in.Password = v
	}
	if v, ok := boolMapArg(args, "enabled"); ok {
		in.Enabled = v
	}
	if v, ok := strSliceMapArg(args, "target_ids"); ok {
		in.TargetIDs = v
	}
	if v, ok := strSliceMapArg(args, "tags"); ok {
		in.Tags = v
	}
	savedID, err := e.web.store.saveAccount(ctx, id, in)
	if err != nil {
		return "", err
	}
	e.web.store.logEvent("", sourceIP(e.req), "系统 AI 保存帐号："+in.Username)
	raw, _ := json.MarshalIndent(map[string]any{
		"ok":         true,
		"id":         savedID,
		"username":   in.Username,
		"enabled":    in.Enabled,
		"target_ids": in.TargetIDs,
		"tags":       in.Tags,
	}, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolDeleteUser(ctx context.Context, args map[string]any) (string, error) {
	id := strMapArg(args, "id")
	if id == "" {
		return "", fail(400, "缺少用户 ID")
	}
	result, err := e.web.store.db.ExecContext(ctx, `DELETE FROM users WHERE id=?`, id)
	if err != nil {
		return "", err
	}
	if n, _ := result.RowsAffected(); n == 0 {
		return "", fail(404, "用户不存在")
	}
	e.web.store.logEvent("", sourceIP(e.req), "系统 AI 删除帐号："+id)
	raw, _ := json.MarshalIndent(map[string]any{"ok": true, "deleted_id": id}, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolListAPIKeys(ctx context.Context, args map[string]any) (string, error) {
	items, err := e.web.store.listAPIKeys(ctx)
	if err != nil {
		return "", err
	}
	q := strings.ToLower(strMapArg(args, "query"))
	tagFilter := strMapArg(args, "tag")
	out := make([]APIKeyItem, 0, len(items))
	for _, item := range items {
		if tagFilter != "" && !strings.EqualFold(item.Tag, tagFilter) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(item.Name + " " + item.Tag + " " + item.BaseURL + " " + item.Remark + " " + item.ID)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, item)
	}
	raw, _ := json.MarshalIndent(out, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolSaveAPIKey(ctx context.Context, args map[string]any) (string, error) {
	id := strMapArg(args, "id")
	var in apiKeyInput
	if id != "" {
		existing, err := e.web.store.getAPIKeyItem(ctx, id)
		if err != nil {
			return "", err
		}
		in.Name = existing.Name
		in.Tag = existing.Tag
		in.BaseURL = existing.BaseURL
		in.Remark = existing.Remark
	}
	if v := strMapArg(args, "name"); v != "" {
		in.Name = v
	}
	if _, exists := args["tag"]; exists {
		in.Tag = strMapArg(args, "tag")
	}
	if _, exists := args["base_url"]; exists {
		in.BaseURL = strMapArg(args, "base_url")
	}
	if _, exists := args["remark"]; exists {
		in.Remark = strMapArg(args, "remark")
	}
	if v, ok := args["key"].(string); ok && strings.TrimSpace(v) != "" {
		in.Key = strings.TrimSpace(v)
	} else if v, ok := args["api_key"].(string); ok && strings.TrimSpace(v) != "" {
		in.Key = strings.TrimSpace(v)
	}
	if v, ok := args["secret"].(string); ok && strings.TrimSpace(v) != "" {
		in.Secret = strings.TrimSpace(v)
	} else if v, ok := args["secret_key"].(string); ok && strings.TrimSpace(v) != "" {
		in.Secret = strings.TrimSpace(v)
	}
	saved, err := e.web.store.saveAPIKey(ctx, id, in)
	if err != nil {
		return "", err
	}
	e.web.store.logEvent("", sourceIP(e.req), "系统 AI 保存 API Key："+saved.Name)
	raw, _ := json.MarshalIndent(map[string]any{
		"ok":         true,
		"id":         saved.ID,
		"name":       saved.Name,
		"tag":        saved.Tag,
		"base_url":   saved.BaseURL,
		"masked_key": saved.MaskedKey,
		"has_secret": saved.HasSecret,
	}, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolDeleteAPIKey(ctx context.Context, args map[string]any) (string, error) {
	id := strMapArg(args, "id")
	if id == "" {
		return "", fail(400, "缺少 API Key ID")
	}
	if err := e.web.store.deleteAPIKey(ctx, id); err != nil {
		return "", err
	}
	e.web.store.logEvent("", sourceIP(e.req), "系统 AI 删除 API Key："+id)
	raw, _ := json.MarshalIndent(map[string]any{"ok": true, "deleted_id": id}, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolGetSecurityOverview(ctx context.Context) (string, error) {
	sc := e.web.store.securityCenter(e.web.ctx)
	ov, err := e.web.store.GetSecurityOverview(ctx, sc.isRunning())
	if err != nil {
		return "", err
	}
	sources, _ := e.web.store.ListSecuritySources(ctx)
	type sourceBrief struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Kind       string `json:"kind"`
		Enabled    bool   `json:"enabled"`
		ItemCount  int    `json:"item_count"`
		LastSyncAt string `json:"last_sync_at,omitempty"`
		LastError  string `json:"last_error,omitempty"`
	}
	srcSummary := make([]sourceBrief, 0, len(sources))
	for _, s := range sources {
		srcSummary = append(srcSummary, sourceBrief{
			ID:         s.ID,
			Name:       s.Name,
			Kind:       s.Kind,
			Enabled:    s.Enabled,
			ItemCount:  s.ItemCount,
			LastSyncAt: s.LastSyncAt,
			LastError:  s.LastError,
		})
	}
	policies, _ := e.web.store.ListSecurityPolicies(ctx)
	type policyBrief struct {
		ID              string `json:"id"`
		Name            string `json:"name"`
		Enabled         bool   `json:"enabled"`
		IntervalMinutes int    `json:"interval_minutes"`
		LastRunAt       string `json:"last_run_at,omitempty"`
		NextRunAt       string `json:"next_run_at,omitempty"`
	}
	polSummary := make([]policyBrief, 0, len(policies))
	for _, p := range policies {
		polSummary = append(polSummary, policyBrief{
			ID:              p.ID,
			Name:            p.Name,
			Enabled:         p.Enabled,
			IntervalMinutes: p.IntervalMinutes,
			LastRunAt:       p.LastRunAt,
			NextRunAt:       p.NextRunAt,
		})
	}
	raw, _ := json.MarshalIndent(map[string]any{
		"overview": ov,
		"sources":  srcSummary,
		"policies": polSummary,
	}, "", "  ")
	return string(raw), nil
}

func (e *gatewaySystemExecutor) toolListSecurityFindings(ctx context.Context, args map[string]any) (string, error) {
	statusArg := strings.ToLower(strMapArg(args, "status"))
	if statusArg == "" {
		statusArg = "pending"
	}
	storeStatus := statusArg
	if statusArg == "pending" {
		storeStatus = "all"
	}
	kevOnly, _ := boolMapArg(args, "kev_only")
	limit, ok := intMapArg(args, "limit")
	if !ok || limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	items, err := e.web.store.ListSecurityFindings(ctx, SecurityFindingFilter{
		Status:    storeStatus,
		Severity:  strMapArg(args, "severity"),
		AssetType: strMapArg(args, "asset_type"),
		AssetID:   strMapArg(args, "asset_id"),
		KEVOnly:   kevOnly,
		Query:     strMapArg(args, "query"),
	})
	if err != nil {
		return "", err
	}
	if statusArg == "pending" {
		filtered := make([]SecurityFinding, 0, len(items))
		for _, item := range items {
			if item.Status == "open" || item.Status == "failed" || item.Status == "executing" {
				filtered = append(filtered, item)
			}
		}
		items = filtered
	}

	total := len(items)
	if len(items) > limit {
		items = items[:limit]
	}

	sc := e.web.store.securityCenter(e.web.ctx)
	ov, _ := e.web.store.GetSecurityOverview(ctx, sc.isRunning())

	raw, _ := json.MarshalIndent(map[string]any{
		"total_matched": total,
		"returned":      len(items),
		"status_filter": statusArg,
		"overview": map[string]any{
			"open_total":    ov.OpenTotal,
			"critical_open": ov.CriticalOpen,
			"high_open":     ov.HighOpen,
			"kev_open":      ov.KEVOpen,
			"fixed_total":   ov.FixedTotal,
		},
		"findings": items,
	}, "", "  ")
	return string(raw), nil
}
