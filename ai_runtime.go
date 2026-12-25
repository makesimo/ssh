package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	aiMaxToolOutputBytes = 24 * 1024
	aiMaxToolRounds      = 6
	aiMaxImagesPerMsg    = 4
	aiMaxImageBytes      = 4 << 20
)

type AIImage struct {
	Name     string `json:"name,omitempty"`
	MimeType string `json:"mime_type"`
	Data     string `json:"data"`
}

func validateAIImages(inputs []AIImage) ([]AIImage, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	if len(inputs) > aiMaxImagesPerMsg {
		return nil, fail(400, "单次最多上传 4 张图片")
	}
	out := make([]AIImage, 0, len(inputs))
	for _, img := range inputs {
		rawB64 := strings.TrimSpace(img.Data)
		if strings.HasPrefix(rawB64, "data:") {
			if comma := strings.IndexByte(rawB64, ','); comma > 0 {
				rawB64 = rawB64[comma+1:]
			}
		}
		if rawB64 == "" {
			return nil, fail(400, "图片数据不能为空")
		}
		decoded, err := base64.StdEncoding.DecodeString(rawB64)
		if err != nil {
			return nil, fail(400, "图片 Base64 数据无效")
		}
		if len(decoded) == 0 || len(decoded) > aiMaxImageBytes {
			return nil, fail(400, "单张图片大小不能超过 4 MiB")
		}
		detected := http.DetectContentType(decoded)
		switch detected {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
		default:
			return nil, fail(400, "仅支持 PNG、JPEG、WebP 或 GIF 图片")
		}
		name := strings.TrimSpace(img.Name)
		if len(name) > 120 {
			name = name[:120]
		}
		out = append(out, AIImage{
			Name:     name,
			MimeType: detected,
			Data:     base64.StdEncoding.EncodeToString(decoded),
		})
	}
	return out, nil
}

type AIToolTrace struct {
	Name     string   `json:"name"`
	Command  string   `json:"command"`
	Status   string   `json:"status"`
	Output   string   `json:"output"`
	Write    bool     `json:"write,omitempty"`
	Redacted bool     `json:"redacted,omitempty"`
	Image    *AIImage `json:"image,omitempty"`
}

type AIBlock struct {
	Type string       `json:"type"` // "text" | "thinking" | "tool"
	Text string       `json:"text,omitempty"`
	Tool *AIToolTrace `json:"tool,omitempty"`
}

func appendTextBlock(blocks *[]AIBlock, delta string) {
	if delta == "" {
		return
	}
	if n := len(*blocks); n > 0 && (*blocks)[n-1].Type == "text" {
		(*blocks)[n-1].Text += delta
		return
	}
	*blocks = append(*blocks, AIBlock{Type: "text", Text: delta})
}

func appendThinkingBlock(blocks *[]AIBlock, delta string) {
	if delta == "" {
		return
	}
	if n := len(*blocks); n > 0 && (*blocks)[n-1].Type == "thinking" {
		(*blocks)[n-1].Text += delta
		return
	}
	*blocks = append(*blocks, AIBlock{Type: "thinking", Text: delta})
}

func appendToolBlock(blocks *[]AIBlock, trace AIToolTrace) {
	if trace.Name == "" {
		return
	}
	cp := trace
	*blocks = append(*blocks, AIBlock{Type: "tool", Tool: &cp})
}

type AIApproval struct {
	Kind       string `json:"kind"`      // "readonly" | "write"
	State      string `json:"state"`     // "pending" | "approved" | "rejected"
	Title      string `json:"title"`
	Impact     string `json:"impact"`
	ToolName   string `json:"tool_name"`
	Command    string `json:"command"`
	PayloadEnc string `json:"payload_enc,omitempty"`
	TargetID   string `json:"target_id,omitempty"`
	TargetName string `json:"target_name,omitempty"`
	Output     string `json:"output,omitempty"`
	DecidedAt  string `json:"decided_at,omitempty"`
}

type aiTurnMessage struct {
	Role    string
	Content string
	Images  []AIImage
}

type aiToolExecutor interface {
	Execute(ctx context.Context, toolName string, args map[string]any) (output string, trace AIToolTrace, pending *AIApproval, err error)
}

type aiRunRequest struct {
	EngineMode   string
	PiPath       string
	Model        resolvedAIModel
	Thinking     string
	ToolScope    string
	SystemPrompt string
	History      []aiTurnMessage
	UserPrompt   string
	Images       []AIImage
	Executor     aiToolExecutor
	OnDelta      func(delta string)
	OnThinking   func(delta string)
	OnTool       func(trace AIToolTrace)
}

type AITokenUsage struct {
	InputTokens   int64 `json:"input_tokens"`
	OutputTokens  int64 `json:"output_tokens"`
	TotalTokens   int64 `json:"total_tokens"`
	ContextTokens int64 `json:"context_tokens"`
}

func (u *AITokenUsage) Add(in, out, total int64) {
	if in < 0 {
		in = 0
	}
	if out < 0 {
		out = 0
	}
	if total <= 0 && (in > 0 || out > 0) {
		total = in + out
	}
	u.InputTokens += in
	u.OutputTokens += out
	u.TotalTokens += total
	if total > 0 {
		u.ContextTokens = total
	}
}

func jsonInt64(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch n := v.(type) {
			case float64:
				if n > 0 {
					return int64(n)
				}
			case int64:
				if n > 0 {
					return n
				}
			case int:
				if n > 0 {
					return int64(n)
				}
			}
		}
	}
	return 0
}

func extractPiMsgUsage(m map[string]any) AITokenUsage {
	var u AITokenUsage
	if m == nil {
		return u
	}
	raw, ok := m["usage"].(map[string]any)
	if !ok || raw == nil {
		return u
	}
	in := jsonInt64(raw, "input", "inputTokens", "input_tokens", "prompt_tokens", "promptTokenCount")
	cacheRead := jsonInt64(raw, "cacheRead", "cache_read_input_tokens", "cacheReadInputTokens")
	cacheWrite := jsonInt64(raw, "cacheWrite", "cache_creation_input_tokens", "cacheCreationInputTokens")
	out := jsonInt64(raw, "output", "outputTokens", "output_tokens", "completion_tokens", "candidatesTokenCount")
	total := jsonInt64(raw, "totalTokens", "total_tokens", "totalTokenCount")
	effectiveIn := in + cacheRead + cacheWrite
	if total <= 0 {
		total = effectiveIn + out
	}
	u.Add(effectiveIn, out, total)
	return u
}

type aiRunResult struct {
	Text     string
	Tools    []AIToolTrace
	Blocks   []AIBlock
	Approval *AIApproval
	Engine   string
	Usage    AITokenUsage
}

var (
	rePrivateKeyBlock = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reBearerToken     = regexp.MustCompile(`(?i)(authorization\s*[:=]\s*bearer\s+)[^\s"']+`)
	reSecretAssign    = regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:PASSWORD|PASSWD|SECRET|TOKEN|API_KEY|APIKEY|PRIVATE_KEY|ACCESS_KEY)[A-Z0-9_]*)\s*([:=]\s*)(?:"[^"\n]*"|'[^'\n]*'|[^\s#;,]+)`)
	reKnownKeyPrefix  = regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{16,}|ghp_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16})\b`)
)

func redactSensitiveText(raw string) (string, bool) {
	if raw == "" {
		return "", false
	}
	redacted := false
	out := rePrivateKeyBlock.ReplaceAllStringFunc(raw, func(_ string) string {
		redacted = true
		return "[REDACTED_PRIVATE_KEY]"
	})
	out = reBearerToken.ReplaceAllStringFunc(out, func(m string) string {
		redacted = true
		sub := reBearerToken.FindStringSubmatch(m)
		if len(sub) >= 2 {
			return sub[1] + "[REDACTED]"
		}
		return "[REDACTED]"
	})
	out = reSecretAssign.ReplaceAllStringFunc(out, func(m string) string {
		sub := reSecretAssign.FindStringSubmatch(m)
		if len(sub) >= 3 {
			redacted = true
			return sub[1] + sub[2] + "[REDACTED]"
		}
		return m
	})
	out = reKnownKeyPrefix.ReplaceAllStringFunc(out, func(_ string) string {
		redacted = true
		return "[REDACTED_KEY]"
	})
	if len(out) > aiMaxToolOutputBytes {
		out = out[:aiMaxToolOutputBytes] + "\n...[output truncated]"
	}
	return out, redacted
}

func isDeniedRemotePath(remotePath string, denyList []string) bool {
	p := strings.TrimSpace(remotePath)
	if p == "" {
		return false
	}
	cleaned := path.Clean(p)
	base := path.Base(cleaned)
	lowerCleaned := strings.ToLower(cleaned)
	lowerBase := strings.ToLower(base)

	for _, rawPattern := range denyList {
		pat := strings.TrimSpace(rawPattern)
		if pat == "" {
			continue
		}
		lowerPat := strings.ToLower(pat)
		if strings.HasPrefix(lowerPat, "~/") {
			suffix := strings.TrimPrefix(lowerPat, "~/")
			if strings.Contains(lowerCleaned, "/"+suffix) {
				return true
			}
			if ok, _ := path.Match(path.Base(suffix), lowerBase); ok && strings.Contains(lowerCleaned, "/.ssh/") {
				return true
			}
			if strings.HasPrefix(lowerCleaned, lowerPat) {
				return true
			}
			if ok, _ := path.Match("*/"+suffix, lowerCleaned); ok {
				return true
			}
			continue
		}
		if strings.Contains(lowerPat, "/") {
			if ok, _ := path.Match(lowerPat, lowerCleaned); ok || lowerCleaned == lowerPat {
				return true
			}
		} else {
			if ok, _ := path.Match(lowerPat, lowerBase); ok || lowerBase == lowerPat {
				return true
			}
		}
	}
	return false
}

var writeCommandPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?(rm|mv|cp|chmod|chown|chgrp|ln|mkdir|rmdir|touch|truncate|dd|mkfs|mount|umount|kill|pkill|killall|reboot|shutdown|poweroff|halt|useradd|usermod|userdel|groupadd|passwd|chpasswd|crontab|visudo|iptables|ip6tables|ufw|nft|firewall-cmd)\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?(apt|apt-get|dpkg|yum|dnf|rpm|apk|pacman|zypper|pip|pip3|npm|yarn|pnpm)\s+(install|remove|purge|upgrade|dist-upgrade|autoremove|update|uninstall|add|del|-i|-U|-e)\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?systemctl\s+(start|stop|restart|reload|enable|disable|mask|unmask|daemon-reload)\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?service\s+\S+\s+(start|stop|restart|reload)\b`),
	regexp.MustCompile(`(?i)(^|[;&|]\s*)(sudo\s+)?docker\s+(run|exec|rm|rmi|stop|start|restart|kill|pull|build|compose)\b`),
	regexp.MustCompile(`(?i)\bsed\s+[^\n]*-i`),
	regexp.MustCompile(`(?i)\btee\b`),
	regexp.MustCompile(`(^|[^0-9&])>>?\s*[^&]`),
	regexp.MustCompile(`(?i)\|\s*(sh|bash|zsh|dash)\b`),
}

func isLikelyWriteCommand(cmd string) bool {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return false
	}
	for _, re := range writeCommandPatterns {
		if re.MatchString(trimmed) {
			return true
		}
	}
	return false
}

func defaultAPIURL(protocol string) string {
	switch protocol {
	case "anthropic-compat":
		return "https://api.anthropic.com"
	case "gemini-compat":
		return "https://generativelanguage.googleapis.com"
	default:
		return "https://api.openai.com/v1"
	}
}

func runAIRuntime(ctx context.Context, req aiRunRequest) (aiRunResult, error) {
	mode := normalizeAIEngineMode(req.EngineMode)
	if mode == "builtin" {
		return runBuiltinCompatRuntime(ctx, req)
	}
	if piBin, ok, _ := detectPiBinary(req.PiPath); ok && piBin != "" {
		return runPiRPCRuntime(ctx, piBin, req)
	}
	if mode == "pi" {
		return aiRunResult{}, fmt.Errorf("未检测到 pi 可执行文件，请先安装 pi 或切换为自动/内置引擎")
	}
	return runBuiltinCompatRuntime(ctx, req)
}

// runPiRPCRuntime 启动隔离的 `pi --mode rpc` 子进程，彻底禁用宿主机默认工具，
// 只通过临时扩展暴露代理到目标机器的 remote_* 工具。
func runPiRPCRuntime(ctx context.Context, piBin string, req aiRunRequest) (aiRunResult, error) {
	tmpDir, err := os.MkdirTemp("", "ssh-gateway-pi-*")
	if err != nil {
		return aiRunResult{}, err
	}
	defer os.RemoveAll(tmpDir)
	_ = os.Chmod(tmpDir, 0700)

	var (
		mu       sync.Mutex
		traces   []AIToolTrace
		blocks   []AIBlock
		approval *AIApproval
	)

	var (
		extPath       string
		callbackURL   string
		callbackToken string
	)
	if req.Executor != nil {
		tokenBytes := make([]byte, 32)
		if _, err := rand.Read(tokenBytes); err != nil {
			return aiRunResult{}, err
		}
		callbackToken = hex.EncodeToString(tokenBytes)

		cbMux := http.NewServeMux()
		cbMux.HandleFunc("POST /tool", func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+callbackToken {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			var payload struct {
				Name string         `json:"name"`
				Args map[string]any `json:"args"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512<<10)).Decode(&payload); err != nil {
				http.Error(w, "invalid payload", http.StatusBadRequest)
				return
			}
			output, trace, pending, execErr := req.Executor.Execute(r.Context(), payload.Name, payload.Args)
			mu.Lock()
			if trace.Name != "" {
				traces = append(traces, trace)
				appendToolBlock(&blocks, trace)
			}
			if pending != nil && approval == nil {
				approval = pending
			}
			mu.Unlock()
			if trace.Name != "" && req.OnTool != nil {
				req.OnTool(trace)
			}
			resp := map[string]any{
				"output":  output,
				"pending": pending != nil,
			}
			if execErr != nil {
				resp["error"] = execErr.Error()
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		})

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return aiRunResult{}, err
		}
		cbServer := &http.Server{Handler: cbMux, ReadHeaderTimeout: 5 * time.Second}
		go cbServer.Serve(ln)
		callbackURL = "http://" + ln.Addr().String() + "/tool"
		defer func() {
			shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = cbServer.Shutdown(shutCtx)
		}()

		extPath = filepath.Join(tmpDir, "gateway-remote.mjs")
		var extSource string
		if req.ToolScope == "system" || req.ToolScope == "apikey" {
			toolsJSON := systemPiToolsJSON()
			pendingHint := "This system action requires administrator approval before execution. Stop calling further tools and briefly explain what change is awaiting approval."
			if req.ToolScope == "apikey" {
				toolsJSON = apiKeyPiToolsJSON()
				pendingHint = "This API Key action requires administrator approval before execution. Stop calling further tools and briefly explain what request or script is awaiting approval."
			}
			extSource = fmt.Sprintf(`export default function (pi) {
  const endpoint = %q;
  const token = %q;
  async function callGateway(name, args) {
    const res = await fetch(endpoint, {
      method: "POST",
      headers: { "Content-Type": "application/json", "Authorization": "Bearer " + token },
      body: JSON.stringify({ name, args })
    });
    const data = await res.json();
    if (data.error) throw new Error(data.error);
    const outText = data.pending
      ? %q
      : (data.output || "");
    return { content: [{ type: "text", text: outText }], details: data };
  }
  const tools = %s;
  for (const tool of tools) {
    pi.registerTool({ ...tool, async execute(_id, params) { return callGateway(tool.name, params || {}); } });
  }
}
`, callbackURL, callbackToken, pendingHint, toolsJSON)
		} else {
			extSource = fmt.Sprintf(`export default function (pi) {
  const endpoint = %q;
  const token = %q;
  async function callGateway(name, args) {
    const res = await fetch(endpoint, {
      method: "POST",
      headers: { "Content-Type": "application/json", "Authorization": "Bearer " + token },
      body: JSON.stringify({ name, args })
    });
    const data = await res.json();
    if (data.error) throw new Error(data.error);
    const outText = data.pending
      ? "This action requires administrator approval before execution. Stop calling further tools and briefly explain what command is awaiting approval."
      : (data.output || "");
    return { content: [{ type: "text", text: outText }], details: data };
  }
  const tools = [
    {
      name: "list_authorized_targets",
      label: "List Authorized Servers",
      description: "List SSH target servers authorized for the current account in SSH Gateway (returns id, seq, name, host, port, user, tags, remark, enabled, current). Use target_id from this list with remote_* or machine_note_* tools to inspect or coordinate across multiple servers.",
      parameters: { type: "object", properties: { query: { type: "string", description: "Optional keyword filter on name, host, remark, tags, or id" }, tag: { type: "string", description: "Optional exact tag filter" } } }
    },
    {
      name: "remote_inspect",
      label: "Remote Read-Only Inspect",
      description: "Run a read-only diagnostic command on the current or another authorized Linux host via SSH Gateway. Always provide a concise Chinese purpose explaining what the command does.",
      parameters: { type: "object", properties: { command: { type: "string" }, purpose: { type: "string", description: "Short explanation of what this command checks or does" }, target_id: { type: "string", description: "Optional authorized target server ID (defaults to current machine)" } }, required: ["command"] }
    },
    {
      name: "remote_read_file",
      label: "Remote Read File",
      description: "Read a text file from the current or another authorized host (sensitive paths blocked, secrets redacted).",
      parameters: { type: "object", properties: { path: { type: "string" }, purpose: { type: "string", description: "Short explanation of why this file is being read" }, target_id: { type: "string", description: "Optional authorized target server ID (defaults to current machine)" } }, required: ["path"] }
    },
    {
      name: "remote_exec",
      label: "Remote Execute Action",
      description: "Execute or propose a modifying command on the current or another authorized host (requires approval unless full mode). Always provide title (what it does) and impact.",
      parameters: { type: "object", properties: { command: { type: "string" }, title: { type: "string", description: "Clear summary of what this command does" }, impact: { type: "string", description: "Expected impact and rollback notes" }, target_id: { type: "string", description: "Optional authorized target server ID (defaults to current machine)" } }, required: ["command"] }
    },
    {
      name: "machine_note_read",
      label: "Read Machine Dashboard",
      description: "Read the persistent System State Dashboard (GenUI DSL) bound to the current or another authorized machine in SSH Gateway.",
      parameters: { type: "object", properties: { target_id: { type: "string", description: "Optional authorized target server ID (defaults to current machine)" } } }
    },
    {
      name: "machine_note_write",
      label: "Write Machine Dashboard",
      description: "ONLY call when the user explicitly asks to record, organize, or update a machine dashboard (NEVER auto-write during normal Q&A, checks, troubleshooting, or after server changes). Update the persistent System State Dashboard (raw GenUI DSL without Markdown or ` + "```ui" + ` fences) for the current or another authorized machine. Record current server state ONLY (OS/resources, services/ports, mounts, containers/runtimes, config paths, security posture, active alerts, sync time); NEVER write troubleshooting steps, command logs, or timelines. Organize multi-category state with Tabs(labels, children) including item counts in tab labels. Always read first with machine_note_read and overwrite merged state via mode='replace'.",
      parameters: { type: "object", properties: { content: { type: "string", description: "Pure GenUI state dashboard DSL (no Markdown, no ` + "```ui" + ` fences, state-only without timelines/steps/logs; use Tabs to separate categories and counts)" }, mode: { type: "string", enum: ["replace", "append"], description: "replace (default, strongly recommended) overwrites the full merged state dashboard; avoid append" }, target_id: { type: "string", description: "Optional authorized target server ID (defaults to current machine)" } }, required: ["content"] }
    }
  ];
  for (const tool of tools) {
    pi.registerTool({ ...tool, async execute(_id, params) { return callGateway(tool.name, params || {}); } });
  }
}
`, "http://"+ln.Addr().String()+"/tool", callbackToken)
		}
		if err := os.WriteFile(extPath, []byte(extSource), 0600); err != nil {
			return aiRunResult{}, err
		}
	}

	agentDir := filepath.Join(tmpDir, "agent")
	if err := os.MkdirAll(agentDir, 0700); err != nil {
		return aiRunResult{}, err
	}

	piAPI := "openai-completions"
	switch req.Model.Protocol {
	case "anthropic-compat":
		piAPI = "anthropic-messages"
	case "gemini-compat":
		piAPI = "google-generative-ai"
	}
	baseURL := strings.TrimRight(strings.TrimSpace(req.Model.APIURL), "/")
	if baseURL == "" {
		baseURL = defaultAPIURL(req.Model.Protocol)
	}
	if req.Model.Protocol == "openai-compat" {
		baseURL = strings.TrimSuffix(baseURL, "/chat/completions")
	} else if req.Model.Protocol == "anthropic-compat" {
		baseURL = strings.TrimSuffix(baseURL, "/v1/messages")
		baseURL = strings.TrimSuffix(baseURL, "/messages")
	}
	modelEntry := map[string]any{
		"id":            req.Model.Model,
		"name":          req.Model.Name,
		"reasoning":     req.Model.SupportsThinking,
		"contextWindow": aiDefaultContextWindow,
		"input":         []string{"text", "image"},
	}
	if req.Model.Protocol == "openai-compat" {
		lowerURL := strings.ToLower(baseURL)
		lowerModel := strings.ToLower(req.Model.Model)
		if !strings.Contains(lowerURL, "api.openai.com") {
			compat := map[string]any{
				"supportsStore":         false,
				"supportsDeveloperRole": false,
				"maxTokensField":        "max_tokens",
			}
			if strings.Contains(lowerURL, "deepseek") || strings.Contains(lowerModel, "deepseek") {
				compat["supportsReasoningEffort"] = false
				if req.Model.SupportsThinking && !strings.Contains(lowerModel, "reasoner") {
					modelEntry["samplingParamsByThinkingLevel"] = map[string]any{
						"off":    map[string]any{"thinking": map[string]any{"type": "disabled"}},
						"low":    map[string]any{"thinking": map[string]any{"type": "enabled"}},
						"medium": map[string]any{"thinking": map[string]any{"type": "enabled"}},
						"high":   map[string]any{"thinking": map[string]any{"type": "enabled"}},
					}
				}
			}
			modelEntry["compat"] = compat
		}
	}
	// Pass the resolved API key directly inside the ephemeral 0600 models.json
	// (removed on return) instead of "$GATEWAY_AI_API_KEY", because upstream
	// @mariozechner/pi-coding-agent resolves bare env var names without "$"
	// while forks resolve "$NAME"; a literal key works across both variants.
	piAPIKey := req.Model.APIKey
	if piAPIKey == "" {
		piAPIKey = "not-required"
	}
	modelsJSON := map[string]any{
		"providers": map[string]any{
			"gateway": map[string]any{
				"baseUrl": baseURL,
				"api":     piAPI,
				"apiKey":  piAPIKey,
				"models":  []map[string]any{modelEntry},
			},
		},
	}
	rawModels, err := json.MarshalIndent(modelsJSON, "", "  ")
	if err != nil {
		return aiRunResult{}, err
	}
	if err := os.WriteFile(filepath.Join(agentDir, "models.json"), rawModels, 0600); err != nil {
		return aiRunResult{}, err
	}

	sysPath := filepath.Join(tmpDir, "system.txt")
	if err := os.WriteFile(sysPath, []byte(req.SystemPrompt), 0600); err != nil {
		return aiRunResult{}, err
	}

	args := []string{
		"--mode", "rpc",
		"--no-session",
		"--no-builtin-tools",
		"--no-extensions",
		"--no-skills",
		"--no-prompt-templates",
		"--no-themes",
		"--no-context-files",
		"--offline",
	}
	if extPath != "" {
		args = append(args, "--extension", extPath)
	}
	args = append(args,
		"--provider", "gateway",
		"--model", req.Model.Model,
		"--system-prompt", sysPath,
	)
	if req.Model.SupportsThinking && req.Thinking != "" {
		args = append(args, "--thinking", req.Thinking)
	}

	cmd := exec.CommandContext(ctx, piBin, args...)
	configureHiddenCmd(cmd)
	cmd.Dir = tmpDir
	cmd.Env = append(os.Environ(),
		"PI_CODING_AGENT_DIR="+agentDir,
		"GATEWAY_AI_PROTOCOL="+req.Model.Protocol,
		"GATEWAY_AI_API_URL="+baseURL,
	)
	if callbackURL != "" {
		cmd.Env = append(cmd.Env,
			"GATEWAY_AI_CALLBACK_URL="+callbackURL,
			"GATEWAY_AI_CALLBACK_TOKEN="+callbackToken,
		)
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return aiRunResult{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return aiRunResult{}, err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return aiRunResult{}, fmt.Errorf("无法启动 pi 进程：%w", err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	var fullPrompt strings.Builder
	if len(req.History) > 0 {
		fullPrompt.WriteString("Conversation history:\n")
		for _, h := range req.History {
			fullPrompt.WriteString(h.Role)
			fullPrompt.WriteString(": ")
			fullPrompt.WriteString(h.Content)
			fullPrompt.WriteString("\n")
		}
		fullPrompt.WriteString("\nCurrent request:\n")
	}
	fullPrompt.WriteString(req.UserPrompt)

	promptPayload := map[string]any{
		"type":    "prompt",
		"message": fullPrompt.String(),
	}
	if len(req.Images) > 0 {
		piImages := make([]map[string]any, 0, len(req.Images))
		for _, img := range req.Images {
			piImages = append(piImages, map[string]any{
				"type":     "image",
				"data":     img.Data,
				"mimeType": img.MimeType,
			})
		}
		promptPayload["images"] = piImages
	}
	promptCmd, _ := json.Marshal(promptPayload)
	defer stdin.Close()
	if _, err := stdin.Write(append(promptCmd, '\n')); err != nil {
		return aiRunResult{}, fmt.Errorf("无法发送提示给 pi：%w", err)
	}

	extractPiMsgError := func(m map[string]any) string {
		if m == nil {
			return ""
		}
		if sr, _ := m["stopReason"].(string); sr == "error" {
			if em, _ := m["errorMessage"].(string); strings.TrimSpace(em) != "" {
				return strings.TrimSpace(em)
			}
			return "模型请求失败"
		}
		return ""
	}

	var textOut strings.Builder
	var thinkingSeen bool
	var lastError string
	var msgEndUsage AITokenUsage
	var agentEndUsage AITokenUsage
	hasAgentEndUsage := false
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	doneReading := false
	for !doneReading && scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		evType, _ := ev["type"].(string)
		switch evType {
		case "message_update":
			if ame, ok := ev["assistantMessageEvent"].(map[string]any); ok {
				switch ame["type"] {
				case "text_delta":
					if delta, ok := ame["delta"].(string); ok && delta != "" {
						textOut.WriteString(delta)
						mu.Lock()
						appendTextBlock(&blocks, delta)
						mu.Unlock()
						if req.OnDelta != nil {
							req.OnDelta(delta)
						}
					}
				case "thinking_delta":
					if delta, ok := ame["delta"].(string); ok && delta != "" {
						thinkingSeen = true
						mu.Lock()
						appendThinkingBlock(&blocks, delta)
						mu.Unlock()
						if req.OnThinking != nil {
							req.OnThinking(delta)
						}
					}
				}
			}
		case "thinking_delta":
			if delta, ok := ev["delta"].(string); ok && delta != "" {
				thinkingSeen = true
				mu.Lock()
				appendThinkingBlock(&blocks, delta)
				mu.Unlock()
				if req.OnThinking != nil {
					req.OnThinking(delta)
				}
			}
		case "text_delta":
			if delta, ok := ev["delta"].(string); ok && delta != "" {
				textOut.WriteString(delta)
				mu.Lock()
				appendTextBlock(&blocks, delta)
				mu.Unlock()
				if req.OnDelta != nil {
					req.OnDelta(delta)
				}
			}
		case "message_end", "turn_end":
			if m, ok := ev["message"].(map[string]any); ok {
				if em := extractPiMsgError(m); em != "" {
					lastError = em
				}
				if evType == "message_end" && m["role"] == "assistant" {
					u := extractPiMsgUsage(m)
					msgEndUsage.Add(u.InputTokens, u.OutputTokens, u.TotalTokens)
				}
			}
		case "response":
			if success, ok := ev["success"].(bool); ok && !success {
				if msg, ok := ev["error"].(string); ok && msg != "" {
					lastError = msg
				} else {
					lastError = "pi 返回失败响应"
				}
				_ = stdin.Close()
				doneReading = true
			}
			if data, ok := ev["data"].(map[string]any); ok {
				if text, ok := data["text"].(string); ok && text != "" && textOut.Len() == 0 {
					textOut.WriteString(text)
				}
			}
		case "agent_end":
			if msgs, ok := ev["messages"].([]any); ok {
				for _, item := range msgs {
					m, ok := item.(map[string]any)
					if !ok || m["role"] != "assistant" {
						continue
					}
					u := extractPiMsgUsage(m)
					if u.TotalTokens > 0 || u.InputTokens > 0 || u.OutputTokens > 0 {
						agentEndUsage.Add(u.InputTokens, u.OutputTokens, u.TotalTokens)
						hasAgentEndUsage = true
					}
				}
				for i := len(msgs) - 1; i >= 0; i-- {
					m, ok := msgs[i].(map[string]any)
					if !ok || m["role"] != "assistant" {
						continue
					}
					if em := extractPiMsgError(m); em != "" && lastError == "" {
						lastError = em
					}
					if !thinkingSeen {
						if parts, ok := m["content"].([]any); ok {
							var thinkBuf strings.Builder
							for _, part := range parts {
								if pm, ok := part.(map[string]any); ok && pm["type"] == "thinking" {
									if th, ok := pm["thinking"].(string); ok && th != "" {
										thinkBuf.WriteString(th)
									} else if th, ok := pm["text"].(string); ok && th != "" {
										thinkBuf.WriteString(th)
									}
								}
							}
							if thinkBuf.Len() > 0 {
								thinkingSeen = true
								mu.Lock()
								appendThinkingBlock(&blocks, thinkBuf.String())
								mu.Unlock()
							}
						}
					}
					if textOut.Len() == 0 {
						var extracted strings.Builder
						if s, ok := m["content"].(string); ok && s != "" {
							extracted.WriteString(s)
						} else if parts, ok := m["content"].([]any); ok {
							for _, part := range parts {
								if pm, ok := part.(map[string]any); ok && pm["type"] == "text" {
									if t, ok := pm["text"].(string); ok {
										extracted.WriteString(t)
									}
								}
							}
						}
						if extracted.Len() > 0 {
							textOut.WriteString(extracted.String())
							mu.Lock()
							appendTextBlock(&blocks, extracted.String())
							mu.Unlock()
						}
					}
					break
				}
			}
			_ = stdin.Close()
			doneReading = true
		}
	}

	waitErr := cmd.Wait()
	if lastError != "" {
		return aiRunResult{}, errors.New(lastError)
	}
	mu.Lock()
	defer mu.Unlock()
	if waitErr != nil && textOut.Len() == 0 && approval == nil {
		detail := strings.TrimSpace(stderrBuf.String())
		if len(detail) > 240 {
			detail = detail[:240]
		}
		if detail != "" {
			return aiRunResult{}, fmt.Errorf("pi 执行失败：%s", detail)
		}
		return aiRunResult{}, fmt.Errorf("pi 执行失败：%w", waitErr)
	}
	finalUsage := msgEndUsage
	if hasAgentEndUsage {
		finalUsage = agentEndUsage
	}
	return aiRunResult{
		Text:     strings.TrimSpace(textOut.String()),
		Tools:    traces,
		Blocks:   blocks,
		Approval: approval,
		Engine:   "pi-rpc",
		Usage:    finalUsage,
	}, nil
}

type builtinToolCall struct {
	ID   string
	Name string
	Args map[string]any
}

type builtinStepResult struct {
	Text      string
	ToolCalls []builtinToolCall
}

func runBuiltinCompatRuntime(ctx context.Context, req aiRunRequest) (aiRunResult, error) {
	var (
		traces   []AIToolTrace
		approval *AIApproval
	)
	switch req.Model.Protocol {
	case "anthropic-compat":
		return runAnthropicCompat(ctx, req)
	case "gemini-compat":
		return runGeminiCompat(ctx, req)
	default:
		text, tr, blks, ap, usage, err := runOpenAICompat(ctx, req)
		traces, approval = tr, ap
		return aiRunResult{Text: text, Tools: traces, Blocks: blks, Approval: approval, Engine: "builtin", Usage: usage}, err
	}
}

func aiHTTPClient() *http.Client {
	return &http.Client{Timeout: 60 * time.Second}
}

func openAIToolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"type": "function",
			"function": map[string]any{
				"name":        "list_authorized_targets",
				"description": "List SSH target servers authorized for the current account in SSH Gateway (id, seq, name, host, port, user, tags, remark, enabled, current).",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string", "description": "Optional keyword filter on name, host, remark, tags, or id"},
						"tag":   map[string]any{"type": "string", "description": "Optional exact tag filter"},
					},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "remote_inspect",
				"description": "Run a read-only diagnostic shell command on the current or another authorized Linux host via SSH Gateway. Provide a concise purpose explaining what the command does.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"command":   map[string]any{"type": "string", "description": "Read-only command to execute"},
						"purpose":   map[string]any{"type": "string", "description": "Short explanation of what this command checks or does"},
						"target_id": map[string]any{"type": "string", "description": "Optional authorized target server ID (defaults to current machine)"},
					},
					"required": []string{"command"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "remote_read_file",
				"description": "Read a text file on the current or another authorized host via SFTP (sensitive files are blocked and secrets redacted).",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":      map[string]any{"type": "string", "description": "Absolute or ~/ file path"},
						"purpose":   map[string]any{"type": "string", "description": "Short explanation of why this file is being read"},
						"target_id": map[string]any{"type": "string", "description": "Optional authorized target server ID (defaults to current machine)"},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "remote_exec",
				"description": "Execute or propose a modifying/remediation command on the current or another authorized host.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"command":   map[string]any{"type": "string", "description": "Shell command to run"},
						"title":     map[string]any{"type": "string", "description": "Short human-readable summary"},
						"impact":    map[string]any{"type": "string", "description": "Expected impact and rollback notes"},
						"target_id": map[string]any{"type": "string", "description": "Optional authorized target server ID (defaults to current machine)"},
					},
					"required": []string{"command"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "machine_note_read",
				"description": "Read the persistent System State Dashboard (GenUI DSL) bound to the current or another authorized machine in SSH Gateway.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"target_id": map[string]any{"type": "string", "description": "Optional authorized target server ID (defaults to current machine)"},
					},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "machine_note_write",
				"description": "ONLY call when the user explicitly asks to record, organize, or update a machine dashboard (NEVER auto-write during normal Q&A, checks, troubleshooting, or after server changes). Update the persistent System State Dashboard (raw GenUI DSL without Markdown or ```ui fences) for the current or another authorized machine. Record current server state ONLY (OS/resources, services/ports, mounts, containers/runtimes, config paths, security posture, active alerts, sync time); NEVER write troubleshooting steps, command logs, or timelines. Organize multi-category state with Tabs(labels, children) including item counts in tab labels. Always read first with machine_note_read and overwrite merged state via mode=\"replace\".",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"content":   map[string]any{"type": "string", "description": "Pure GenUI state dashboard DSL (no Markdown, no ```ui fences, state-only without timelines/steps/logs; use Tabs to separate categories and counts)"},
						"mode":      map[string]any{"type": "string", "enum": []string{"replace", "append"}, "description": "replace (default, strongly recommended) overwrites the full merged state dashboard; avoid append"},
						"target_id": map[string]any{"type": "string", "description": "Optional authorized target server ID (defaults to current machine)"},
					},
					"required": []string{"content"},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "remote_screenshot",
				"description": "Capture a live desktop screenshot via VNC from the current or another authorized machine (read-only). Requires VNC to be enabled on the target.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"purpose":   map[string]any{"type": "string", "description": "Short Chinese explanation of why the screenshot is needed"},
						"target_id": map[string]any{"type": "string", "description": "Optional authorized target server ID (defaults to current machine)"},
					},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "remote_record_gif",
				"description": "Record a short animated GIF (1-15s, 1-6 FPS) of the remote desktop via VNC (read-only) to observe dynamic changes or progress.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"duration_sec": map[string]any{"type": "integer", "description": "Recording duration in seconds (1-15, default 5)"},
						"fps":          map[string]any{"type": "integer", "description": "Frames per second (1-6, default 3)"},
						"purpose":      map[string]any{"type": "string", "description": "Short Chinese explanation of why the recording is needed"},
						"target_id":    map[string]any{"type": "string", "description": "Optional authorized target server ID (defaults to current machine)"},
					},
				},
			},
		},
		{
			"type": "function",
			"function": map[string]any{
				"name":        "remote_desktop_action",
				"description": "Perform or propose a GUI action (click, move, scroll, type text, or key combo) on a VNC-enabled remote desktop. Modifying operation: asks user approval in readonly/ask modes.",
				"parameters": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"action":     map[string]any{"type": "string", "enum": []string{"click", "move", "scroll", "type", "key"}, "description": "Desktop action type"},
						"x":          map[string]any{"type": "integer", "description": "X coordinate in pixels (for click/move/scroll)"},
						"y":          map[string]any{"type": "integer", "description": "Y coordinate in pixels (for click/move/scroll)"},
						"button":     map[string]any{"type": "string", "enum": []string{"left", "right", "middle"}, "description": "Mouse button for click (default left)"},
						"double":     map[string]any{"type": "boolean", "description": "Double-click when true"},
						"delta":      map[string]any{"type": "integer", "description": "Scroll ticks (+up, -down)"},
						"text":       map[string]any{"type": "string", "description": "Text to type when action is type"},
						"keys":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Key names for key combo, e.g. [\"ctrl\",\"s\"] or [\"enter\"]"},
						"ref_width":  map[string]any{"type": "integer", "description": "Screenshot width used to pick x/y (for auto scaling)"},
						"ref_height": map[string]any{"type": "integer", "description": "Screenshot height used to pick x/y (for auto scaling)"},
						"purpose":    map[string]any{"type": "string", "description": "Short Chinese explanation shown on the approval card"},
						"target_id":  map[string]any{"type": "string", "description": "Optional authorized target server ID (defaults to current machine)"},
					},
					"required": []string{"action"},
				},
			},
		},
	}
}

func runOpenAICompat(ctx context.Context, req aiRunRequest) (string, []AIToolTrace, []AIBlock, *AIApproval, AITokenUsage, error) {
	baseURL := req.Model.APIURL
	if baseURL == "" {
		baseURL = defaultAPIURL("openai-compat")
	}
	endpoint := baseURL
	if !strings.HasSuffix(endpoint, "/chat/completions") {
		endpoint += "/chat/completions"
	}

	messages := []map[string]any{
		{"role": "system", "content": req.SystemPrompt},
	}
	for _, h := range req.History {
		messages = append(messages, map[string]any{"role": h.Role, "content": h.Content})
	}
	if len(req.Images) > 0 {
		parts := []map[string]any{{"type": "text", "text": req.UserPrompt}}
		for _, img := range req.Images {
			parts = append(parts, map[string]any{
				"type": "image_url",
				"image_url": map[string]any{
					"url": "data:" + img.MimeType + ";base64," + img.Data,
				},
			})
		}
		messages = append(messages, map[string]any{"role": "user", "content": parts})
	} else {
		messages = append(messages, map[string]any{"role": "user", "content": req.UserPrompt})
	}

	var traces []AIToolTrace
	var blocks []AIBlock
	var approval *AIApproval
	var usage AITokenUsage
	client := aiHTTPClient()

	for round := 0; round < aiMaxToolRounds; round++ {
		body := map[string]any{
			"model":    req.Model.Model,
			"messages": messages,
		}
		if req.Executor != nil {
			switch req.ToolScope {
			case "system":
				body["tools"] = systemOpenAITools()
			case "apikey":
				body["tools"] = apiKeyOpenAITools()
			default:
				body["tools"] = openAIToolDefinitions()
			}
		}
		if req.OnDelta != nil {
			body["stream"] = true
			body["stream_options"] = map[string]any{"include_usage": true}
		}
		isDeepSeek := strings.Contains(strings.ToLower(baseURL), "deepseek") || strings.Contains(strings.ToLower(req.Model.Model), "deepseek")
		if req.Model.SupportsThinking {
			if isDeepSeek {
				if !strings.Contains(strings.ToLower(req.Model.Model), "reasoner") {
					if req.Thinking != "" && req.Thinking != "off" {
						body["thinking"] = map[string]any{"type": "enabled"}
					} else {
						body["thinking"] = map[string]any{"type": "disabled"}
					}
				}
			} else if req.Thinking != "" && req.Thinking != "off" {
				body["reasoning_effort"] = req.Thinking
			}
		}
		rawBody, _ := json.Marshal(body)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return "", traces, blocks, approval, usage, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		if req.Model.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+req.Model.APIKey)
		}
		resp, err := client.Do(httpReq)
		if err != nil {
			return "", traces, blocks, approval, usage, fmt.Errorf("调用 AI 接口失败：%w", err)
		}
		if resp.StatusCode >= 400 {
			respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			return "", traces, blocks, approval, usage, fmt.Errorf("AI 接口返回错误（%d）：%s", resp.StatusCode, compactAPIError(respBody))
		}
		type openAIToolCall struct {
			ID       string `json:"id"`
			Type     string `json:"type"`
			Function struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			} `json:"function"`
		}
		var (
			msgText          string
			reasoningContent string
			toolCalls        []openAIToolCall
		)
		if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
			var textBuf, reasonBuf strings.Builder
			tcMap := map[int]*openAIToolCall{}
			tcOrder := []int{}
			sc := bufio.NewScanner(resp.Body)
			sc.Buffer(make([]byte, 32*1024), 4*1024*1024)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if !strings.HasPrefix(line, "data:") {
					continue
				}
				data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if data == "" || data == "[DONE]" {
					continue
				}
				var chunk struct {
					Usage *struct {
						PromptTokens     int64 `json:"prompt_tokens"`
						CompletionTokens int64 `json:"completion_tokens"`
						TotalTokens      int64 `json:"total_tokens"`
					} `json:"usage"`
					Choices []struct {
						Delta struct {
							Content          string `json:"content"`
							ReasoningContent string `json:"reasoning_content"`
							ToolCalls        []struct {
								Index    int    `json:"index"`
								ID       string `json:"id"`
								Type     string `json:"type"`
								Function struct {
									Name      string `json:"name"`
									Arguments string `json:"arguments"`
								} `json:"function"`
							} `json:"tool_calls"`
						} `json:"delta"`
					} `json:"choices"`
				}
				if err := json.Unmarshal([]byte(data), &chunk); err != nil {
					continue
				}
				if chunk.Usage != nil {
					usage.Add(chunk.Usage.PromptTokens, chunk.Usage.CompletionTokens, chunk.Usage.TotalTokens)
				}
				if len(chunk.Choices) == 0 {
					continue
				}
				d := chunk.Choices[0].Delta
				if d.Content != "" {
					textBuf.WriteString(d.Content)
					if req.OnDelta != nil {
						req.OnDelta(d.Content)
					}
				}
				if d.ReasoningContent != "" {
					reasonBuf.WriteString(d.ReasoningContent)
					appendThinkingBlock(&blocks, d.ReasoningContent)
					if req.OnThinking != nil {
						req.OnThinking(d.ReasoningContent)
					}
				}
				for _, tc := range d.ToolCalls {
					existing, ok := tcMap[tc.Index]
					if !ok {
						existing = &openAIToolCall{Type: "function"}
						tcMap[tc.Index] = existing
						tcOrder = append(tcOrder, tc.Index)
					}
					if tc.ID != "" {
						existing.ID = tc.ID
					}
					if tc.Type != "" {
						existing.Type = tc.Type
					}
					if tc.Function.Name != "" {
						existing.Function.Name += tc.Function.Name
					}
					if tc.Function.Arguments != "" {
						existing.Function.Arguments += tc.Function.Arguments
					}
				}
			}
			resp.Body.Close()
			msgText = strings.TrimSpace(textBuf.String())
			reasoningContent = strings.TrimSpace(reasonBuf.String())
			for _, idx := range tcOrder {
				toolCalls = append(toolCalls, *tcMap[idx])
			}
		} else {
			respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			resp.Body.Close()
			var parsed struct {
				Usage *struct {
					PromptTokens     int64 `json:"prompt_tokens"`
					CompletionTokens int64 `json:"completion_tokens"`
					TotalTokens      int64 `json:"total_tokens"`
				} `json:"usage"`
				Choices []struct {
					Message struct {
						Role             string           `json:"role"`
						Content          any              `json:"content"`
						ReasoningContent string           `json:"reasoning_content"`
						ToolCalls        []openAIToolCall `json:"tool_calls"`
					} `json:"message"`
				} `json:"choices"`
			}
			if err := json.Unmarshal(respBody, &parsed); err != nil || len(parsed.Choices) == 0 {
				return "", traces, blocks, approval, usage, fmt.Errorf("AI 接口返回格式无法解析")
			}
			if parsed.Usage != nil {
				usage.Add(parsed.Usage.PromptTokens, parsed.Usage.CompletionTokens, parsed.Usage.TotalTokens)
			}
			msg := parsed.Choices[0].Message
			msgText = extractOpenAIContentText(msg.Content)
			reasoningContent = strings.TrimSpace(msg.ReasoningContent)
			toolCalls = msg.ToolCalls
			if reasoningContent != "" {
				appendThinkingBlock(&blocks, reasoningContent)
				if req.OnThinking != nil {
					req.OnThinking(reasoningContent)
				}
			}
			if msgText != "" && req.OnDelta != nil {
				req.OnDelta(msgText)
			}
		}
		if msgText == "" && reasoningContent != "" && len(toolCalls) == 0 {
			msgText = reasoningContent
			if req.OnDelta != nil {
				req.OnDelta(msgText)
			}
		}
		if msgText != "" {
			appendTextBlock(&blocks, msgText)
		}
		if len(toolCalls) == 0 || req.Executor == nil {
			return msgText, traces, blocks, approval, usage, nil
		}

		assistantMsg := map[string]any{"role": "assistant", "content": msgText, "tool_calls": toolCalls}
		if reasoningContent != "" {
			assistantMsg["reasoning_content"] = reasoningContent
		}
		messages = append(messages, assistantMsg)

		stopForApproval := false
		var pendingToolImages []AIImage
		for _, tc := range toolCalls {
			args := map[string]any{}
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
			out, trace, pending, execErr := req.Executor.Execute(ctx, tc.Function.Name, args)
			if trace.Name != "" {
				traces = append(traces, trace)
				appendToolBlock(&blocks, trace)
				if req.OnTool != nil {
					req.OnTool(trace)
				}
				if trace.Image != nil && trace.Image.Data != "" {
					pendingToolImages = append(pendingToolImages, *trace.Image)
				}
			}
			if pending != nil && approval == nil {
				approval = pending
				stopForApproval = true
			}
			if execErr != nil {
				out = "Error: " + execErr.Error()
			}
			messages = append(messages, map[string]any{
				"role":         "tool",
				"tool_call_id": tc.ID,
				"content":      out,
			})
		}
		if len(pendingToolImages) > 0 && !stopForApproval {
			parts := make([]map[string]any, 0, len(pendingToolImages)+1)
			parts = append(parts, map[string]any{"type": "text", "text": "[Desktop screenshot(s) captured by tool]"})
			for _, img := range pendingToolImages {
				parts = append(parts, map[string]any{
					"type":      "image_url",
					"image_url": map[string]any{"url": fmt.Sprintf("data:%s;base64,%s", img.MimeType, img.Data)},
				})
			}
			messages = append(messages, map[string]any{"role": "user", "content": parts})
		}
		if stopForApproval {
			if msgText != "" {
				return msgText, traces, blocks, approval, usage, nil
			}
			return "该操作需要你的确认后才会执行，请核对下方命令预览。", traces, blocks, approval, usage, nil
		}
	}
	return "已完成本轮工具分析，请查看工具输出详情。", traces, blocks, approval, usage, nil
}

func runAnthropicCompat(ctx context.Context, req aiRunRequest) (aiRunResult, error) {
	baseURL := req.Model.APIURL
	if baseURL == "" {
		baseURL = defaultAPIURL("anthropic-compat")
	}
	endpoint := baseURL
	if !strings.HasSuffix(endpoint, "/v1/messages") {
		if strings.HasSuffix(endpoint, "/v1") {
			endpoint += "/messages"
		} else {
			endpoint += "/v1/messages"
		}
	}

	messages := make([]map[string]any, 0, len(req.History)+1)
	for _, h := range req.History {
		messages = append(messages, map[string]any{"role": h.Role, "content": h.Content})
	}
	if len(req.Images) > 0 {
		blocks := make([]map[string]any, 0, len(req.Images)+1)
		for _, img := range req.Images {
			blocks = append(blocks, map[string]any{
				"type": "image",
				"source": map[string]any{
					"type":       "base64",
					"media_type": img.MimeType,
					"data":       img.Data,
				},
			})
		}
		blocks = append(blocks, map[string]any{"type": "text", "text": req.UserPrompt})
		messages = append(messages, map[string]any{"role": "user", "content": blocks})
	} else {
		messages = append(messages, map[string]any{"role": "user", "content": req.UserPrompt})
	}

	tools := []map[string]any{
		{
			"name":         "list_authorized_targets",
			"description":  "List SSH target servers authorized for the current account in SSH Gateway.",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}, "tag": map[string]any{"type": "string"}}},
		},
		{
			"name":         "remote_inspect",
			"description":  "Run a read-only diagnostic shell command on the current or another authorized Linux host via SSH Gateway.",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}, "purpose": map[string]any{"type": "string"}, "target_id": map[string]any{"type": "string"}}, "required": []string{"command"}},
		},
		{
			"name":         "remote_read_file",
			"description":  "Read a text file on the current or another authorized host via SFTP (sensitive files blocked, secrets redacted).",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}, "purpose": map[string]any{"type": "string"}, "target_id": map[string]any{"type": "string"}}, "required": []string{"path"}},
		},
		{
			"name":         "remote_exec",
			"description":  "Execute or propose a modifying command on the current or another authorized host.",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}, "title": map[string]any{"type": "string"}, "impact": map[string]any{"type": "string"}, "target_id": map[string]any{"type": "string"}}, "required": []string{"command"}},
		},
		{
			"name":         "machine_note_read",
			"description":  "Read the persistent System State Dashboard (GenUI DSL) bound to the current or another authorized machine in SSH Gateway.",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"target_id": map[string]any{"type": "string"}}},
		},
		{
			"name":         "machine_note_write",
			"description":  "ONLY call when the user explicitly asks to record, organize, or update a machine dashboard (NEVER auto-write during normal Q&A, checks, troubleshooting, or after server changes). Update the persistent System State Dashboard (raw GenUI DSL without Markdown or ```ui fences): record current server state ONLY without troubleshooting steps, command logs, or timelines; organize categories and counts with Tabs(labels, children); always read first and save merged state via mode=\"replace\".",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"content": map[string]any{"type": "string"}, "mode": map[string]any{"type": "string", "enum": []string{"replace", "append"}}, "target_id": map[string]any{"type": "string"}}, "required": []string{"content"}},
		},
		{
			"name":         "remote_screenshot",
			"description":  "Capture a live desktop screenshot via VNC from the current or another authorized machine (read-only).",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"purpose": map[string]any{"type": "string"}, "target_id": map[string]any{"type": "string"}}},
		},
		{
			"name":         "remote_record_gif",
			"description":  "Record a short animated GIF (1-15s, 1-6 FPS) of the remote desktop via VNC (read-only).",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"duration_sec": map[string]any{"type": "integer"}, "fps": map[string]any{"type": "integer"}, "purpose": map[string]any{"type": "string"}, "target_id": map[string]any{"type": "string"}}},
		},
		{
			"name":         "remote_desktop_action",
			"description":  "Perform or propose a GUI action (click, move, scroll, type, or key combo) on a VNC-enabled remote desktop.",
			"input_schema": map[string]any{"type": "object", "properties": map[string]any{"action": map[string]any{"type": "string", "enum": []string{"click", "move", "scroll", "type", "key"}}, "x": map[string]any{"type": "integer"}, "y": map[string]any{"type": "integer"}, "button": map[string]any{"type": "string"}, "double": map[string]any{"type": "boolean"}, "delta": map[string]any{"type": "integer"}, "text": map[string]any{"type": "string"}, "keys": map[string]any{"type": "array", "items": map[string]any{"type": "string"}}, "ref_width": map[string]any{"type": "integer"}, "ref_height": map[string]any{"type": "integer"}, "purpose": map[string]any{"type": "string"}, "target_id": map[string]any{"type": "string"}}, "required": []string{"action"}},
		},
	}
	switch req.ToolScope {
	case "system":
		tools = systemAnthropicTools()
	case "apikey":
		tools = apiKeyAnthropicTools()
	}

	var traces []AIToolTrace
	var blocks []AIBlock
	var approval *AIApproval
	var usage AITokenUsage
	client := aiHTTPClient()

	for round := 0; round < aiMaxToolRounds; round++ {
		body := map[string]any{
			"model":      req.Model.Model,
			"max_tokens": 4096,
			"system":     req.SystemPrompt,
			"messages":   messages,
		}
		if req.Executor != nil {
			body["tools"] = tools
		}
		if req.Model.SupportsThinking && req.Thinking != "" && req.Thinking != "off" {
			budget := map[string]int{"low": 1024, "medium": 2048, "high": 4096}[req.Thinking]
			if budget > 0 {
				body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
				body["max_tokens"] = budget + 4096
			}
		}
		rawBody, _ := json.Marshal(body)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return aiRunResult{Tools: traces, Approval: approval, Engine: "builtin"}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("anthropic-version", "2023-06-01")
		if req.Model.APIKey != "" {
			httpReq.Header.Set("x-api-key", req.Model.APIKey)
		}
		resp, err := client.Do(httpReq)
		if err != nil {
			return aiRunResult{Tools: traces, Approval: approval, Engine: "builtin"}, fmt.Errorf("调用 AI 接口失败：%w", err)
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			return aiRunResult{Tools: traces, Approval: approval, Engine: "builtin"}, fmt.Errorf("AI 接口返回错误（%d）：%s", resp.StatusCode, compactAPIError(respBody))
		}
		var parsed struct {
			Usage *struct {
				InputTokens  int64 `json:"input_tokens"`
				OutputTokens int64 `json:"output_tokens"`
			} `json:"usage"`
			Content []struct {
				Type  string         `json:"type"`
				Text  string         `json:"text"`
				ID    string         `json:"id"`
				Name  string         `json:"name"`
				Input map[string]any `json:"input"`
			} `json:"content"`
		}
		if err := json.Unmarshal(respBody, &parsed); err != nil {
			return aiRunResult{Tools: traces, Approval: approval, Engine: "builtin", Usage: usage}, fmt.Errorf("AI 接口返回格式无法解析")
		}
		if parsed.Usage != nil {
			usage.Add(parsed.Usage.InputTokens, parsed.Usage.OutputTokens, 0)
		}
		var textParts []string
		var toolUses []struct {
			ID    string
			Name  string
			Input map[string]any
		}
		for _, block := range parsed.Content {
			switch block.Type {
			case "text":
				if block.Text != "" {
					textParts = append(textParts, block.Text)
				}
			case "tool_use":
				toolUses = append(toolUses, struct {
					ID    string
					Name  string
					Input map[string]any
				}{ID: block.ID, Name: block.Name, Input: block.Input})
			}
		}
		roundText := strings.TrimSpace(strings.Join(textParts, "\n"))
		if roundText != "" {
			appendTextBlock(&blocks, roundText)
			if req.OnDelta != nil {
				req.OnDelta(roundText)
			}
		}
		if len(toolUses) == 0 || req.Executor == nil {
			return aiRunResult{Text: roundText, Tools: traces, Blocks: blocks, Approval: approval, Engine: "builtin", Usage: usage}, nil
		}

		messages = append(messages, map[string]any{"role": "assistant", "content": parsed.Content})
		results := make([]map[string]any, 0, len(toolUses))
		stopForApproval := false
		for _, tu := range toolUses {
			out, trace, pending, execErr := req.Executor.Execute(ctx, tu.Name, tu.Input)
			if trace.Name != "" {
				traces = append(traces, trace)
				appendToolBlock(&blocks, trace)
				if req.OnTool != nil {
					req.OnTool(trace)
				}
			}
			if pending != nil && approval == nil {
				approval = pending
				stopForApproval = true
			}
			if execErr != nil {
				out = "Error: " + execErr.Error()
			}
			var toolContent any = out
			if trace.Image != nil && trace.Image.Data != "" {
				toolContent = []map[string]any{
					{"type": "text", "text": out},
					{
						"type": "image",
						"source": map[string]any{
							"type":       "base64",
							"media_type": trace.Image.MimeType,
							"data":       trace.Image.Data,
						},
					},
				}
			}
			results = append(results, map[string]any{
				"type":        "tool_result",
				"tool_use_id": tu.ID,
				"content":     toolContent,
			})
		}
		messages = append(messages, map[string]any{"role": "user", "content": results})
		if stopForApproval {
			text := roundText
			if text == "" {
				text = "该操作需要你的确认后才会执行，请核对下方命令预览。"
			}
			return aiRunResult{Text: text, Tools: traces, Blocks: blocks, Approval: approval, Engine: "builtin", Usage: usage}, nil
		}
	}
	return aiRunResult{Text: "已完成本轮工具分析，请查看工具输出详情。", Tools: traces, Blocks: blocks, Approval: approval, Engine: "builtin", Usage: usage}, nil
}

func runGeminiCompat(ctx context.Context, req aiRunRequest) (aiRunResult, error) {
	baseURL := req.Model.APIURL
	if baseURL == "" {
		baseURL = defaultAPIURL("gemini-compat")
	}
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", baseURL, req.Model.Model)
	if req.Model.APIKey != "" {
		endpoint += "?key=" + req.Model.APIKey
	}

	contents := make([]map[string]any, 0, len(req.History)+1)
	for _, h := range req.History {
		role := "user"
		if h.Role == "assistant" {
			role = "model"
		}
		contents = append(contents, map[string]any{"role": role, "parts": []map[string]any{{"text": h.Content}}})
	}
	userParts := make([]map[string]any, 0, len(req.Images)+1)
	for _, img := range req.Images {
		userParts = append(userParts, map[string]any{
			"inlineData": map[string]any{
				"mimeType": img.MimeType,
				"data":     img.Data,
			},
		})
	}
	userParts = append(userParts, map[string]any{"text": req.UserPrompt})
	contents = append(contents, map[string]any{"role": "user", "parts": userParts})

	toolDecls := []map[string]any{
		{
			"name":        "list_authorized_targets",
			"description": "List SSH target servers authorized for the current account in SSH Gateway.",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{"query": map[string]any{"type": "STRING"}, "tag": map[string]any{"type": "STRING"}}},
		},
		{
			"name":        "remote_inspect",
			"description": "Run a read-only diagnostic shell command on the current or another authorized Linux host.",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{"command": map[string]any{"type": "STRING"}, "purpose": map[string]any{"type": "STRING"}, "target_id": map[string]any{"type": "STRING"}}, "required": []string{"command"}},
		},
		{
			"name":        "remote_read_file",
			"description": "Read a text file on the current or another authorized host (sensitive files blocked, secrets redacted).",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{"path": map[string]any{"type": "STRING"}, "purpose": map[string]any{"type": "STRING"}, "target_id": map[string]any{"type": "STRING"}}, "required": []string{"path"}},
		},
		{
			"name":        "remote_exec",
			"description": "Execute or propose a modifying command on the current or another authorized host.",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{"command": map[string]any{"type": "STRING"}, "title": map[string]any{"type": "STRING"}, "impact": map[string]any{"type": "STRING"}, "target_id": map[string]any{"type": "STRING"}}, "required": []string{"command"}},
		},
		{
			"name":        "machine_note_read",
			"description": "Read the persistent System State Dashboard (GenUI DSL) bound to the current or another authorized machine in SSH Gateway.",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{"target_id": map[string]any{"type": "STRING"}}},
		},
		{
			"name":        "machine_note_write",
			"description": "ONLY call when the user explicitly asks to record, organize, or update a machine dashboard (NEVER auto-write during normal Q&A, checks, troubleshooting, or after server changes). Update the persistent System State Dashboard (raw GenUI DSL without Markdown or ```ui fences): record current server state ONLY without troubleshooting steps, command logs, or timelines; organize categories and counts with Tabs(labels, children); always read first and save merged state via mode=\"replace\".",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{"content": map[string]any{"type": "STRING"}, "mode": map[string]any{"type": "STRING"}, "target_id": map[string]any{"type": "STRING"}}, "required": []string{"content"}},
		},
		{
			"name":        "remote_screenshot",
			"description": "Capture a live desktop screenshot via VNC from the current or another authorized machine (read-only).",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{"purpose": map[string]any{"type": "STRING"}, "target_id": map[string]any{"type": "STRING"}}},
		},
		{
			"name":        "remote_record_gif",
			"description": "Record a short animated GIF (1-15s, 1-6 FPS) of the remote desktop via VNC (read-only).",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{"duration_sec": map[string]any{"type": "INTEGER"}, "fps": map[string]any{"type": "INTEGER"}, "purpose": map[string]any{"type": "STRING"}, "target_id": map[string]any{"type": "STRING"}}},
		},
		{
			"name":        "remote_desktop_action",
			"description": "Perform or propose a GUI action (click, move, scroll, type, or key combo) on a VNC-enabled remote desktop.",
			"parameters":  map[string]any{"type": "OBJECT", "properties": map[string]any{"action": map[string]any{"type": "STRING"}, "x": map[string]any{"type": "INTEGER"}, "y": map[string]any{"type": "INTEGER"}, "button": map[string]any{"type": "STRING"}, "double": map[string]any{"type": "BOOLEAN"}, "delta": map[string]any{"type": "INTEGER"}, "text": map[string]any{"type": "STRING"}, "keys": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}}, "ref_width": map[string]any{"type": "INTEGER"}, "ref_height": map[string]any{"type": "INTEGER"}, "purpose": map[string]any{"type": "STRING"}, "target_id": map[string]any{"type": "STRING"}}, "required": []string{"action"}},
		},
	}
	switch req.ToolScope {
	case "system":
		toolDecls = systemGeminiTools()
	case "apikey":
		toolDecls = apiKeyGeminiTools()
	}

	var traces []AIToolTrace
	var blocks []AIBlock
	var approval *AIApproval
	var usage AITokenUsage
	client := aiHTTPClient()

	for round := 0; round < aiMaxToolRounds; round++ {
		body := map[string]any{
			"systemInstruction": map[string]any{"parts": []map[string]any{{"text": req.SystemPrompt}}},
			"contents":          contents,
		}
		if req.Executor != nil {
			body["tools"] = []map[string]any{{"functionDeclarations": toolDecls}}
		}
		if req.Model.SupportsThinking && req.Thinking != "" && req.Thinking != "off" {
			budget := map[string]int{"low": 1024, "medium": 2048, "high": 4096}[req.Thinking]
			if budget > 0 {
				body["generationConfig"] = map[string]any{
					"thinkingConfig": map[string]any{"thinkingBudget": budget},
				}
			}
		}
		rawBody, _ := json.Marshal(body)
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBody))
		if err != nil {
			return aiRunResult{Tools: traces, Approval: approval, Engine: "builtin"}, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(httpReq)
		if err != nil {
			return aiRunResult{Tools: traces, Approval: approval, Engine: "builtin"}, fmt.Errorf("调用 AI 接口失败：%w", err)
		}
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode >= 400 {
			return aiRunResult{Tools: traces, Approval: approval, Engine: "builtin"}, fmt.Errorf("AI 接口返回错误（%d）：%s", resp.StatusCode, compactAPIError(respBody))
		}
		var parsed struct {
			UsageMetadata *struct {
				PromptTokenCount     int64 `json:"promptTokenCount"`
				CandidatesTokenCount int64 `json:"candidatesTokenCount"`
				TotalTokenCount      int64 `json:"totalTokenCount"`
			} `json:"usageMetadata"`
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text         string `json:"text"`
						FunctionCall *struct {
							Name string         `json:"name"`
							Args map[string]any `json:"args"`
						} `json:"functionCall"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}
		if err := json.Unmarshal(respBody, &parsed); err != nil || len(parsed.Candidates) == 0 {
			return aiRunResult{Tools: traces, Approval: approval, Engine: "builtin", Usage: usage}, fmt.Errorf("AI 接口返回格式无法解析")
		}
		if parsed.UsageMetadata != nil {
			usage.Add(parsed.UsageMetadata.PromptTokenCount, parsed.UsageMetadata.CandidatesTokenCount, parsed.UsageMetadata.TotalTokenCount)
		}
		var textParts []string
		var calls []builtinToolCall
		for _, p := range parsed.Candidates[0].Content.Parts {
			if p.Text != "" {
				textParts = append(textParts, p.Text)
			}
			if p.FunctionCall != nil {
				calls = append(calls, builtinToolCall{Name: p.FunctionCall.Name, Args: p.FunctionCall.Args})
			}
		}
		roundText := strings.TrimSpace(strings.Join(textParts, "\n"))
		if roundText != "" {
			appendTextBlock(&blocks, roundText)
			if req.OnDelta != nil {
				req.OnDelta(roundText)
			}
		}
		if len(calls) == 0 || req.Executor == nil {
			return aiRunResult{Text: roundText, Tools: traces, Blocks: blocks, Approval: approval, Engine: "builtin", Usage: usage}, nil
		}

		contents = append(contents, map[string]any{"role": "model", "parts": parsed.Candidates[0].Content.Parts})
		fnRespParts := make([]map[string]any, 0, len(calls))
		stopForApproval := false
		for _, c := range calls {
			out, trace, pending, execErr := req.Executor.Execute(ctx, c.Name, c.Args)
			if trace.Name != "" {
				traces = append(traces, trace)
				appendToolBlock(&blocks, trace)
				if req.OnTool != nil {
					req.OnTool(trace)
				}
			}
			if pending != nil && approval == nil {
				approval = pending
				stopForApproval = true
			}
			if execErr != nil {
				out = "Error: " + execErr.Error()
			}
			fnRespParts = append(fnRespParts, map[string]any{
				"functionResponse": map[string]any{
					"name":     c.Name,
					"response": map[string]any{"output": out},
				},
			})
			if trace.Image != nil && trace.Image.Data != "" {
				fnRespParts = append(fnRespParts, map[string]any{
					"inlineData": map[string]any{
						"mimeType": trace.Image.MimeType,
						"data":     trace.Image.Data,
					},
				})
			}
		}
		contents = append(contents, map[string]any{"role": "user", "parts": fnRespParts})
		if stopForApproval {
			text := roundText
			if text == "" {
				text = "该操作需要你的确认后才会执行，请核对下方命令预览。"
			}
			return aiRunResult{Text: text, Tools: traces, Blocks: blocks, Approval: approval, Engine: "builtin", Usage: usage}, nil
		}
	}
	return aiRunResult{Text: "已完成本轮工具分析，请查看工具输出详情。", Tools: traces, Blocks: blocks, Approval: approval, Engine: "builtin", Usage: usage}, nil
}

func pingAIModel(ctx context.Context, model resolvedAIModel) error {
	baseURL := model.APIURL
	if baseURL == "" {
		baseURL = defaultAPIURL(model.Protocol)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	var httpReq *http.Request
	var err error
	switch model.Protocol {
	case "anthropic-compat":
		endpoint := baseURL
		if !strings.HasSuffix(endpoint, "/v1/messages") {
			if strings.HasSuffix(endpoint, "/v1") {
				endpoint += "/messages"
			} else {
				endpoint += "/v1/messages"
			}
		}
		payload, _ := json.Marshal(map[string]any{
			"model":      model.Model,
			"max_tokens": 8,
			"messages":   []map[string]any{{"role": "user", "content": "ping"}},
		})
		httpReq, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err == nil {
			httpReq.Header.Set("Content-Type", "application/json")
			httpReq.Header.Set("anthropic-version", "2023-06-01")
			if model.APIKey != "" {
				httpReq.Header.Set("x-api-key", model.APIKey)
			}
		}
	case "gemini-compat":
		endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", baseURL, model.Model)
		if model.APIKey != "" {
			endpoint += "?key=" + model.APIKey
		}
		payload, _ := json.Marshal(map[string]any{
			"contents": []map[string]any{{"role": "user", "parts": []map[string]any{{"text": "ping"}}}},
		})
		httpReq, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err == nil {
			httpReq.Header.Set("Content-Type", "application/json")
		}
	default:
		endpoint := baseURL
		if !strings.HasSuffix(endpoint, "/chat/completions") {
			endpoint += "/chat/completions"
		}
		payload, _ := json.Marshal(map[string]any{
			"model":      model.Model,
			"max_tokens": 8,
			"messages":   []map[string]any{{"role": "user", "content": "ping"}},
		})
		httpReq, err = http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err == nil {
			httpReq.Header.Set("Content-Type", "application/json")
			if model.APIKey != "" {
				httpReq.Header.Set("Authorization", "Bearer "+model.APIKey)
			}
		}
	}
	if err != nil {
		return err
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("无法连接 AI 接口：%w", err)
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("AI 接口连通测试失败（%d）：%s", resp.StatusCode, compactAPIError(respBody))
	}
	return nil
}

func extractOpenAIContentText(v any) string {
	switch c := v.(type) {
	case string:
		return strings.TrimSpace(c)
	case []any:
		var parts []string
		for _, item := range c {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if t, ok := m["text"].(string); ok && strings.TrimSpace(t) != "" {
				parts = append(parts, t)
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	default:
		return ""
	}
}

func compactAPIError(body []byte) string {
	s := strings.TrimSpace(string(body))
	s, _ = redactSensitiveText(s)
	if len(s) > 180 {
		s = s[:180] + "..."
	}
	if s == "" {
		return "upstream error"
	}
	return s
}
