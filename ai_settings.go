package gateway

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"
)

const aiSettingsKey = "ai_settings_v1"

var defaultAIDenyList = []string{"~/.ssh/id_*", "/etc/shadow", "*.pem", "*.key", ".env"}

type storedAIModel struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Protocol         string `json:"protocol"`
	Model            string `json:"model"`
	APIURL           string `json:"api_url"`
	SupportsThinking bool   `json:"supports_thinking"`
	APIKeyEnc        string `json:"api_key_enc,omitempty"`
	MaskedAPIKey     string `json:"masked_api_key,omitempty"`
}

type storedAISettings struct {
	EngineMode string          `json:"engine_mode,omitempty"`
	PiPath     string          `json:"pi_path"`
	DenyList   []string        `json:"deny_list"`
	Models     []storedAIModel `json:"models"`
}

func normalizeAIEngineMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "pi":
		return "pi"
	case "builtin":
		return "builtin"
	default:
		return "auto"
	}
}

// AIModelView 是管理员在全局设置页看到的模型配置（不含明文 Key）。
type AIModelView struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Protocol         string `json:"protocol"`
	Model            string `json:"model"`
	APIURL           string `json:"api_url"`
	SupportsThinking bool   `json:"supports_thinking"`
	HasAPIKey        bool   `json:"has_api_key"`
	MaskedAPIKey     string `json:"masked_api_key,omitempty"`
}

// AIModelInput 是保存全局 AI 设置时的模型输入。
type AIModelInput struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Protocol         string `json:"protocol"`
	Model            string `json:"model"`
	APIURL           string `json:"api_url"`
	SupportsThinking bool   `json:"supports_thinking"`
	APIKey           string `json:"api_key,omitempty"`
	ClearAPIKey      bool   `json:"clear_api_key,omitempty"`
}

// AISettingsView 是管理员获取的全局 AI 设置视图。
type AISettingsView struct {
	EngineMode string        `json:"engine_mode"`
	PiPath     string        `json:"pi_path"`
	PiDetected bool          `json:"pi_detected"`
	PiVersion  string        `json:"pi_version,omitempty"`
	DenyList   []string      `json:"deny_list"`
	Models     []AIModelView `json:"models"`
}

// AISettingsInput 是管理员更新全局 AI 设置的请求载荷。
type AISettingsInput struct {
	EngineMode string         `json:"engine_mode,omitempty"`
	PiPath     string         `json:"pi_path"`
	DenyList   []string       `json:"deny_list"`
	Models     []AIModelInput `json:"models"`
}

// AIModelOption 是普通用户和管理员在单机对话框底部可选的模型摘要，不含 URL 和密钥。
type AIModelOption struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Protocol         string `json:"protocol"`
	Model            string `json:"model"`
	SupportsThinking bool   `json:"supports_thinking"`
	Ready            bool   `json:"ready"`
}

// AIModelCatalog 是单机页拉取的可用模型清单。
type AIModelCatalog struct {
	PiDetected bool            `json:"pi_detected"`
	Models     []AIModelOption `json:"models"`
}

type resolvedAIModel struct {
	ID               string
	Name             string
	Protocol         string
	Model            string
	APIURL           string
	SupportsThinking bool
	APIKey           string
}

func (s *Store) migrateAI() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS ai_sessions (
 id TEXT PRIMARY KEY,
 scope TEXT NOT NULL DEFAULT 'machine',
 target_id TEXT NOT NULL,
 user_id TEXT NOT NULL,
 title TEXT NOT NULL,
 model_id TEXT NOT NULL DEFAULT '',
 thinking TEXT NOT NULL DEFAULT 'medium',
 mode TEXT NOT NULL DEFAULT 'readonly',
 genui_enabled INTEGER NOT NULL DEFAULT 1,
 input_tokens INTEGER NOT NULL DEFAULT 0,
 output_tokens INTEGER NOT NULL DEFAULT 0,
 total_tokens INTEGER NOT NULL DEFAULT 0,
 context_tokens INTEGER NOT NULL DEFAULT 0,
 context_summary TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS ai_sessions_user_target ON ai_sessions(user_id, target_id, updated_at DESC);
CREATE TRIGGER IF NOT EXISTS delete_target_ai_sessions AFTER DELETE ON targets
 BEGIN DELETE FROM ai_sessions WHERE target_id=OLD.id; END;
CREATE TRIGGER IF NOT EXISTS delete_user_ai_sessions AFTER DELETE ON users
 BEGIN DELETE FROM ai_sessions WHERE user_id=OLD.id; END;
CREATE TABLE IF NOT EXISTS ai_messages (
 id TEXT PRIMARY KEY,
 session_id TEXT NOT NULL,
 role TEXT NOT NULL,
 content TEXT NOT NULL,
 model_label TEXT NOT NULL DEFAULT '',
 thinking TEXT NOT NULL DEFAULT '',
 tools_json TEXT NOT NULL DEFAULT '[]',
 approval_json TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS ai_messages_session ON ai_messages(session_id, created_at, id);
CREATE TRIGGER IF NOT EXISTS delete_ai_session_messages AFTER DELETE ON ai_sessions
 BEGIN DELETE FROM ai_messages WHERE session_id=OLD.id; END;`)
	if err != nil {
		return err
	}
	sessRows, err := s.db.Query(`PRAGMA table_info(ai_sessions)`)
	if err != nil {
		return err
	}
	hasScope, hasGenUI, hasInputTokens, hasOutputTokens, hasTotalTokens, hasContextTokens, hasContextSummary := false, false, false, false, false, false, false
	for sessRows.Next() {
		var cid, notnull, pk int
		var name, colType string
		var def any
		if err = sessRows.Scan(&cid, &name, &colType, &notnull, &def, &pk); err != nil {
			sessRows.Close()
			return err
		}
		switch name {
		case "scope":
			hasScope = true
		case "genui_enabled":
			hasGenUI = true
		case "input_tokens":
			hasInputTokens = true
		case "output_tokens":
			hasOutputTokens = true
		case "total_tokens":
			hasTotalTokens = true
		case "context_tokens":
			hasContextTokens = true
		case "context_summary":
			hasContextSummary = true
		}
	}
	err = sessRows.Err()
	sessRows.Close()
	if err != nil {
		return err
	}
	if !hasScope {
		if _, err = s.db.Exec(`ALTER TABLE ai_sessions ADD COLUMN scope TEXT NOT NULL DEFAULT 'machine'`); err != nil {
			return err
		}
	}
	if _, err = s.db.Exec(`CREATE INDEX IF NOT EXISTS ai_sessions_user_scope ON ai_sessions(user_id, scope, updated_at DESC)`); err != nil {
		return err
	}
	if !hasGenUI {
		if _, err = s.db.Exec(`ALTER TABLE ai_sessions ADD COLUMN genui_enabled INTEGER NOT NULL DEFAULT 1`); err != nil {
			return err
		}
	}
	if !hasInputTokens {
		if _, err = s.db.Exec(`ALTER TABLE ai_sessions ADD COLUMN input_tokens INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !hasOutputTokens {
		if _, err = s.db.Exec(`ALTER TABLE ai_sessions ADD COLUMN output_tokens INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !hasTotalTokens {
		if _, err = s.db.Exec(`ALTER TABLE ai_sessions ADD COLUMN total_tokens INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !hasContextTokens {
		if _, err = s.db.Exec(`ALTER TABLE ai_sessions ADD COLUMN context_tokens INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !hasContextSummary {
		if _, err = s.db.Exec(`ALTER TABLE ai_sessions ADD COLUMN context_summary TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	rows, err := s.db.Query(`PRAGMA table_info(ai_messages)`)
	if err != nil {
		return err
	}
	hasImages, hasBlocks := false, false
	for rows.Next() {
		var cid, notnull, pk int
		var name, colType string
		var def any
		if err = rows.Scan(&cid, &name, &colType, &notnull, &def, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "images_json" {
			hasImages = true
		}
		if name == "blocks_json" {
			hasBlocks = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !hasImages {
		if _, err = s.db.Exec(`ALTER TABLE ai_messages ADD COLUMN images_json TEXT NOT NULL DEFAULT '[]'`); err != nil {
			return err
		}
	}
	if !hasBlocks {
		if _, err = s.db.Exec(`ALTER TABLE ai_messages ADD COLUMN blocks_json TEXT NOT NULL DEFAULT '[]'`); err != nil {
			return err
		}
	}
	return nil
}

func validAIProtocol(protocol string) bool {
	switch protocol {
	case "openai-compat", "anthropic-compat", "gemini-compat":
		return true
	default:
		return false
	}
}

func cleanAIURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > 512 || !utf8.ValidString(raw) {
		return "", fail(400, "API URL 无效")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return "", fail(400, "API URL 必须为有效的 HTTP 或 HTTPS 地址")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

func cleanAIDenyList(list []string) ([]string, error) {
	if len(list) == 0 {
		return append([]string(nil), defaultAIDenyList...), nil
	}
	if len(list) > 64 {
		return nil, fail(400, "高敏路径拦截规则最多 64 条")
	}
	out := make([]string, 0, len(list))
	seen := make(map[string]struct{}, len(list))
	for _, raw := range list {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if len(item) > 256 || !utf8.ValidString(item) || strings.ContainsFunc(item, func(c rune) bool { return c < 32 || c == 127 }) {
			return nil, fail(400, "高敏路径拦截规则无效")
		}
		if _, dup := seen[item]; dup {
			continue
		}
		seen[item] = struct{}{}
		out = append(out, item)
	}
	return out, nil
}

func (s *Store) encryptAIKey(modelID, plain string) (string, error) {
	aead, err := s.credentialCipher()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := aead.Seal(nonce, nonce, []byte(plain), []byte("ai_model:"+modelID))
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (s *Store) decryptAIKey(modelID, encoded string) (string, error) {
	if encoded == "" {
		return "", nil
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return "", err
	}
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", fmt.Errorf("AI API Key 数据损坏")
	}
	n := aead.NonceSize()
	if len(raw) < n {
		return "", fmt.Errorf("AI API Key 数据损坏")
	}
	plain, err := aead.Open(nil, raw[:n], raw[n:], []byte("ai_model:"+modelID))
	if err != nil {
		return "", fmt.Errorf("无法解密 AI API Key")
	}
	defer clear(plain)
	return string(plain), nil
}

func (s *Store) loadStoredAISettings(ctx context.Context) (storedAISettings, error) {
	out := storedAISettings{
		DenyList: append([]string(nil), defaultAIDenyList...),
		Models:   []storedAIModel{},
	}
	var raw []byte
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE name=?`, aiSettingsKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("AI 全局配置损坏")
	}
	if out.Models == nil {
		out.Models = []storedAIModel{}
	}
	if len(out.DenyList) == 0 {
		out.DenyList = append([]string(nil), defaultAIDenyList...)
	}
	return out, nil
}

func (s *Store) saveStoredAISettings(ctx context.Context, in AISettingsInput) (storedAISettings, error) {
	current, err := s.loadStoredAISettings(ctx)
	if err != nil {
		return storedAISettings{}, err
	}
	existingByID := make(map[string]storedAIModel, len(current.Models))
	for _, m := range current.Models {
		existingByID[m.ID] = m
	}

	piPath := strings.TrimSpace(in.PiPath)
	if len(piPath) > 512 || !utf8.ValidString(piPath) || strings.ContainsFunc(piPath, func(c rune) bool { return c < 32 || c == 127 }) {
		return storedAISettings{}, fail(400, "pi 路径无效")
	}
	denyList, err := cleanAIDenyList(in.DenyList)
	if err != nil {
		return storedAISettings{}, err
	}
	if len(in.Models) > 32 {
		return storedAISettings{}, fail(400, "全局模型最多配置 32 个")
	}

	models := make([]storedAIModel, 0, len(in.Models))
	seenIDs := make(map[string]struct{}, len(in.Models))
	for _, item := range in.Models {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			id = uuid.NewString()
		}
		if len(id) > 64 || strings.ContainsFunc(id, func(c rune) bool { return c < 32 || c == 127 }) {
			return storedAISettings{}, fail(400, "模型配置标识无效")
		}
		if _, dup := seenIDs[id]; dup {
			return storedAISettings{}, fail(400, "存在重复的模型配置标识")
		}
		seenIDs[id] = struct{}{}

		modelID := strings.TrimSpace(item.Model)
		if modelID == "" || len(utf16.Encode([]rune(modelID))) > 128 || !utf8.ValidString(modelID) || strings.ContainsFunc(modelID, func(c rune) bool { return c < 32 || c == 127 }) {
			return storedAISettings{}, fail(400, "模型 ID 需为 1～128 字的有效文本")
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = modelID
		}
		if len(utf16.Encode([]rune(name))) > 48 || !utf8.ValidString(name) || strings.ContainsFunc(name, func(c rune) bool { return c < 32 || c == 127 }) {
			return storedAISettings{}, fail(400, "模型显示名称需为 1～48 字的有效文本")
		}
		protocol := strings.TrimSpace(item.Protocol)
		if !validAIProtocol(protocol) {
			return storedAISettings{}, fail(400, "接口协议仅支持 OpenAI 兼容、Anthropic 兼容或 Gemini 兼容")
		}
		apiURL, err := cleanAIURL(item.APIURL)
		if err != nil {
			return storedAISettings{}, err
		}

		encKey := ""
		maskedKey := ""
		if prev, ok := existingByID[id]; ok && !item.ClearAPIKey {
			encKey = prev.APIKeyEnc
			maskedKey = prev.MaskedAPIKey
		}
		if key := strings.TrimSpace(item.APIKey); key != "" {
			if len(key) > 2048 || !utf8.ValidString(key) {
				return storedAISettings{}, fail(400, "API Key 长度无效")
			}
			encKey, err = s.encryptAIKey(id, key)
			if err != nil {
				return storedAISettings{}, err
			}
			maskedKey = maskAPIKeyValue(key)
		}

		models = append(models, storedAIModel{
			ID:               id,
			Name:             name,
			Protocol:         protocol,
			Model:            modelID,
			APIURL:           apiURL,
			SupportsThinking: item.SupportsThinking,
			APIKeyEnc:        encKey,
			MaskedAPIKey:     maskedKey,
		})
	}

	next := storedAISettings{
		EngineMode: normalizeAIEngineMode(in.EngineMode),
		PiPath:     piPath,
		DenyList:   denyList,
		Models:     models,
	}
	encoded, err := json.Marshal(next)
	if err != nil {
		return storedAISettings{}, err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO settings(name,value) VALUES(?,?) ON CONFLICT(name) DO UPDATE SET value=excluded.value`, aiSettingsKey, encoded); err != nil {
		return storedAISettings{}, err
	}
	return next, nil
}

func (s *Store) resolveAIModel(ctx context.Context, modelConfigID string) (resolvedAIModel, storedAISettings, error) {
	cfg, err := s.loadStoredAISettings(ctx)
	if err != nil {
		return resolvedAIModel{}, cfg, err
	}
	if len(cfg.Models) == 0 {
		return resolvedAIModel{}, cfg, fail(400, "尚未在系统全局设置中配置 AI 模型")
	}
	var chosen *storedAIModel
	if modelConfigID != "" {
		for i := range cfg.Models {
			if cfg.Models[i].ID == modelConfigID {
				chosen = &cfg.Models[i]
				break
			}
		}
	}
	if chosen == nil {
		chosen = &cfg.Models[0]
	}
	apiKey, err := s.decryptAIKey(chosen.ID, chosen.APIKeyEnc)
	if err != nil {
		return resolvedAIModel{}, cfg, err
	}
	return resolvedAIModel{
		ID:               chosen.ID,
		Name:             chosen.Name,
		Protocol:         chosen.Protocol,
		Model:            chosen.Model,
		APIURL:           chosen.APIURL,
		SupportsThinking: chosen.SupportsThinking,
		APIKey:           apiKey,
	}, cfg, nil
}

type piDetectCacheEntry struct {
	path      string
	detected  bool
	version   string
	expiresAt time.Time
}

const (
	piDetectHitTTL  = 30 * time.Second
	piDetectMissTTL = 5 * time.Second
)

var (
	piDetectCacheMu sync.Mutex
	piDetectCache   = map[string]piDetectCacheEntry{}
)

func detectPiBinary(configured string) (string, bool, string) {
	return detectPiBinaryWithRefresh(configured, false)
}

func detectPiBinaryFresh(configured string) (string, bool, string) {
	return detectPiBinaryWithRefresh(configured, true)
}

func detectPiBinaryWithRefresh(configured string, forceRefresh bool) (string, bool, string) {
	candidate := strings.TrimSpace(configured)
	cacheKey := candidate
	if candidate == "" {
		candidate = "pi"
	}

	now := time.Now()
	if !forceRefresh {
		piDetectCacheMu.Lock()
		entry, ok := piDetectCache[cacheKey]
		piDetectCacheMu.Unlock()
		if ok && now.Before(entry.expiresAt) {
			if !entry.detected {
				return "", false, ""
			}
			if info, err := os.Stat(entry.path); err == nil && !info.IsDir() {
				return entry.path, true, entry.version
			}
		}
	}

	path, err := exec.LookPath(candidate)
	if err != nil {
		piDetectCacheMu.Lock()
		piDetectCache[cacheKey] = piDetectCacheEntry{
			expiresAt: time.Now().Add(piDetectMissTTL),
		}
		piDetectCacheMu.Unlock()
		return "", false, ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "--version")
	configureHiddenCmd(cmd)
	out, err := cmd.CombinedOutput()
	ver := ""
	if err == nil {
		ver = strings.TrimSpace(string(out))
		if nl := strings.IndexByte(ver, '\n'); nl >= 0 {
			ver = strings.TrimSpace(ver[:nl])
		}
		if len(ver) > 64 {
			ver = ver[:64]
		}
	}
	piDetectCacheMu.Lock()
	piDetectCache[cacheKey] = piDetectCacheEntry{
		path:      path,
		detected:  true,
		version:   ver,
		expiresAt: time.Now().Add(piDetectHitTTL),
	}
	piDetectCacheMu.Unlock()
	return path, true, ver
}

func buildAISettingsView(cfg storedAISettings) AISettingsView {
	_, detected, version := detectPiBinary(cfg.PiPath)
	models := make([]AIModelView, 0, len(cfg.Models))
	for _, m := range cfg.Models {
		models = append(models, AIModelView{
			ID:               m.ID,
			Name:             m.Name,
			Protocol:         m.Protocol,
			Model:            m.Model,
			APIURL:           m.APIURL,
			SupportsThinking: m.SupportsThinking,
			HasAPIKey:        m.APIKeyEnc != "",
			MaskedAPIKey:     m.MaskedAPIKey,
		})
	}
	return AISettingsView{
		EngineMode: normalizeAIEngineMode(cfg.EngineMode),
		PiPath:     cfg.PiPath,
		PiDetected: detected,
		PiVersion:  version,
		DenyList:   cfg.DenyList,
		Models:     models,
	}
}

func (web *Web) aiSettingsRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/ai/settings", web.administrator(web.getAISettings))
	mux.HandleFunc("PUT /api/ai/settings", web.administrator(web.putAISettings))
	mux.HandleFunc("POST /api/ai/test", web.administrator(web.testAISettings))
	mux.HandleFunc("GET /api/ai/models", web.protected(web.listAIModels))
}

func (web *Web) getAISettings(w http.ResponseWriter, r *http.Request) {
	cfg, err := web.store.loadStoredAISettings(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, buildAISettingsView(cfg))
}

func (web *Web) putAISettings(w http.ResponseWriter, r *http.Request) {
	var in AISettingsInput
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	cfg, err := web.store.saveStoredAISettings(r.Context(), in)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("", sourceIP(r), fmt.Sprintf("更新全局 AI 模型配置（共 %d 个模型）", len(cfg.Models)))
	detectPiBinaryFresh(cfg.PiPath)
	jsonResponse(w, 200, buildAISettingsView(cfg))
}

func (web *Web) listAIModels(w http.ResponseWriter, r *http.Request) {
	cfg, err := web.store.loadStoredAISettings(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	_, detected, _ := detectPiBinary(cfg.PiPath)
	models := make([]AIModelOption, 0, len(cfg.Models))
	for _, m := range cfg.Models {
		models = append(models, AIModelOption{
			ID:               m.ID,
			Name:             m.Name,
			Protocol:         m.Protocol,
			Model:            m.Model,
			SupportsThinking: m.SupportsThinking,
			Ready:            m.APIKeyEnc != "" || m.APIURL != "",
		})
	}
	jsonResponse(w, 200, AIModelCatalog{
		PiDetected: detected,
		Models:     models,
	})
}

type aiTestRequest struct {
	PiPath   string `json:"pi_path"`
	Protocol string `json:"protocol"`
	Model    string `json:"model"`
	APIURL   string `json:"api_url"`
	EngineMode string `json:"engine_mode"`
	APIKey     string `json:"api_key"`
	ModelID    string `json:"model_id"`
}

func (web *Web) testAISettings(w http.ResponseWriter, r *http.Request) {
	var in aiTestRequest
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	cfg, err := web.store.loadStoredAISettings(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	piPath := strings.TrimSpace(in.PiPath)
	if piPath == "" {
		piPath = cfg.PiPath
	}
	resolvedPi, piDetected, piVersion := detectPiBinaryFresh(piPath)

	protocol := strings.TrimSpace(in.Protocol)
	model := strings.TrimSpace(in.Model)
	apiURL := strings.TrimSpace(in.APIURL)
	apiKey := strings.TrimSpace(in.APIKey)

	if in.ModelID != "" {
		for _, m := range cfg.Models {
			if m.ID == in.ModelID {
				if protocol == "" {
					protocol = m.Protocol
				}
				if model == "" {
					model = m.Model
				}
				if apiURL == "" {
					apiURL = m.APIURL
				}
				if apiKey == "" && m.APIKeyEnc != "" {
					if dec, derr := web.store.decryptAIKey(m.ID, m.APIKeyEnc); derr == nil {
						apiKey = dec
					}
				}
				break
			}
		}
	}
	if protocol != "" && !validAIProtocol(protocol) {
		apiError(w, 400, "接口协议仅支持 OpenAI 兼容、Anthropic 兼容或 Gemini 兼容")
		return
	}
	cleanedURL, err := cleanAIURL(apiURL)
	if err != nil {
		machineFailure(w, err)
		return
	}
	engineMode := normalizeAIEngineMode(in.EngineMode)
	if strings.TrimSpace(in.EngineMode) == "" {
		engineMode = normalizeAIEngineMode(cfg.EngineMode)
	}
	engine := "builtin"
	if engineMode == "pi" && (!piDetected || resolvedPi == "") {
		apiError(w, 400, "当前已选择仅使用 pi，但未检测到 pi 可执行文件；请先安装 pi 或切换为自动/内置引擎")
		return
	}
	if engineMode != "builtin" && piDetected && resolvedPi != "" {
		engine = "pi-rpc"
	}
	if model != "" && apiKey == "" && cleanedURL == "" {
		apiError(w, 400, "请填写 API Key 或自定义 API URL")
		return
	}
	if model != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		probeModel := resolvedAIModel{
			Name:     model,
			Protocol: protocol,
			Model:    model,
			APIURL:   cleanedURL,
			APIKey:   apiKey,
		}
		if probeModel.Protocol == "" {
			probeModel.Protocol = "openai-compat"
		}
		if err := pingAIModel(ctx, probeModel); err != nil {
			apiError(w, 502, err.Error())
			return
		}
	}
	jsonResponse(w, 200, map[string]any{
		"ok":          true,
		"engine":      engine,
		"pi_detected": piDetected,
		"pi_version":  piVersion,
	})
}

func (web *Web) requestSource(r *http.Request) string {
	if r == nil {
		return "local"
	}
	if r.RemoteAddr == "" {
		return "local"
	}
	return r.RemoteAddr
}
