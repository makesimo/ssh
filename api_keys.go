package gateway

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/google/uuid"
)

type apiKeySecrets struct {
	Key    string            `json:"key,omitempty"`
	Secret string            `json:"secret,omitempty"`
	Extra  map[string]string `json:"extra,omitempty"`
}

type APIKeyItem struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Tag         string   `json:"tag"`
	BaseURL     string   `json:"base_url"`
	Remark      string   `json:"remark"`
	MaskedKey   string   `json:"masked_key"`
	HasKey      bool     `json:"has_key"`
	HasSecret   bool     `json:"has_secret"`
	ExtraKeys   []string `json:"extra_keys"`
	NoteVersion string   `json:"note_version"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

type apiKeyInput struct {
	Name        string            `json:"name"`
	Tag         string            `json:"tag"`
	BaseURL     string            `json:"base_url"`
	Remark      string            `json:"remark"`
	Key         string            `json:"key"`
	Secret      string            `json:"secret"`
	ClearSecret bool              `json:"clear_secret"`
	Extra       map[string]string `json:"extra"`
	Notes       *string           `json:"notes,omitempty"`
	Locale      string            `json:"locale,omitempty"`
}

func (s *Store) migrateAPIKeys() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS api_keys (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL,
 tag TEXT NOT NULL DEFAULT '',
 base_url TEXT NOT NULL DEFAULT '',
 remark TEXT NOT NULL DEFAULT '',
 masked_key TEXT NOT NULL DEFAULT '',
 has_secret INTEGER NOT NULL DEFAULT 0,
 extra_keys TEXT NOT NULL DEFAULT '[]',
 secrets_enc BLOB NOT NULL,
 notes TEXT NOT NULL DEFAULT '',
 created_at TEXT NOT NULL,
 updated_at TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS delete_api_key_ai_sessions AFTER DELETE ON api_keys
 BEGIN DELETE FROM ai_sessions WHERE scope='apikey' AND target_id=OLD.id; END;
CREATE TABLE IF NOT EXISTS user_api_keys (
 user_id TEXT NOT NULL,
 key_id TEXT NOT NULL,
 PRIMARY KEY(user_id, key_id)
);
CREATE TRIGGER IF NOT EXISTS delete_user_api_key_grants AFTER DELETE ON users
 BEGIN DELETE FROM user_api_keys WHERE user_id=OLD.id; END;
CREATE TRIGGER IF NOT EXISTS delete_api_key_grants AFTER DELETE ON api_keys
 BEGIN DELETE FROM user_api_keys WHERE key_id=OLD.id; END;`)
	return err
}

func maskAPIKeyValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	runes := []rune(raw)
	if len(runes) <= 8 {
		return "****"
	}
	return string(runes[:4]) + "****" + string(runes[len(runes)-4:])
}

func normalizeAPIKeyExtra(in map[string]string) (map[string]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > 32 {
		return nil, fail(400, "扩展字段数量不能超过 32 个")
	}
	out := make(map[string]string, len(in))
	for rawK, v := range in {
		k := strings.TrimSpace(rawK)
		if k == "" || len(k) > 64 {
			return nil, fail(400, "扩展字段名无效")
		}
		for _, r := range k {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
				return nil, fail(400, "扩展字段名仅支持字母、数字、下划线和短横线")
			}
		}
		if len(v) > 8192 || !utf8.ValidString(v) {
			return nil, fail(400, "扩展字段值无效")
		}
		if v != "" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func sortedSecretKeys(m map[string]string) []string {
	if len(m) == 0 {
		return []string{}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func validateAPIKeyBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > 512 {
		return "", fail(400, "服务地址过长")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return "", fail(400, "服务地址必须是有效的 HTTP 或 HTTPS URL")
	}
	return strings.TrimRight(raw, "/"), nil
}

func (s *Store) encryptAPIKeySecrets(id string, sec apiKeySecrets) ([]byte, error) {
	aead, err := s.credentialCipher()
	if err != nil {
		return nil, err
	}
	plain, err := json.Marshal(sec)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, plain, []byte("api_key:"+id)), nil
}

func (s *Store) decryptAPIKeySecrets(id string, blob []byte) (apiKeySecrets, error) {
	var sec apiKeySecrets
	if len(blob) == 0 {
		return sec, nil
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return sec, err
	}
	n := aead.NonceSize()
	if len(blob) < n {
		return sec, fmt.Errorf("API Key 加密数据损坏")
	}
	plain, err := aead.Open(nil, blob[:n], blob[n:], []byte("api_key:"+id))
	if err != nil {
		return sec, fmt.Errorf("API Key 解密失败")
	}
	defer clear(plain)
	if err := json.Unmarshal(plain, &sec); err != nil {
		return sec, fmt.Errorf("API Key 数据格式损坏")
	}
	return sec, nil
}

func (s *Store) listAPIKeys(ctx context.Context) ([]APIKeyItem, error) {
	return s.listAPIKeysForUser(ctx, "")
}

func (s *Store) listAPIKeysForUser(ctx context.Context, userID string) ([]APIKeyItem, error) {
	var (
		rows *sql.Rows
		err  error
	)
	if userID == "" {
		rows, err = s.db.QueryContext(ctx,
			`SELECT id, name, tag, base_url, remark, masked_key, has_secret, extra_keys, notes, created_at, updated_at
			 FROM api_keys ORDER BY updated_at DESC, rowid DESC`,
		)
	} else {
		rows, err = s.db.QueryContext(ctx,
			`SELECT k.id, k.name, k.tag, k.base_url, k.remark, k.masked_key, k.has_secret, k.extra_keys, k.notes, k.created_at, k.updated_at
			 FROM api_keys k
			 JOIN user_api_keys g ON g.key_id=k.id
			 JOIN users u ON u.id=g.user_id
			 WHERE u.id=? AND u.enabled=1
			 ORDER BY k.updated_at DESC, k.rowid DESC`,
			userID,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]APIKeyItem, 0)
	for rows.Next() {
		var (
			item         APIKeyItem
			hasSecretInt int
			extraJSON    string
			notes        string
		)
		if err := rows.Scan(&item.ID, &item.Name, &item.Tag, &item.BaseURL, &item.Remark, &item.MaskedKey, &hasSecretInt, &extraJSON, &notes, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		item.HasKey = item.MaskedKey != ""
		item.HasSecret = hasSecretInt != 0
		item.ExtraKeys = []string{}
		_ = json.Unmarshal([]byte(extraJSON), &item.ExtraKeys)
		item.NoteVersion = version([]byte(notes))
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) getAPIKeyItem(ctx context.Context, id string) (APIKeyItem, error) {
	var (
		item         APIKeyItem
		hasSecretInt int
		extraJSON    string
		notes        string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, tag, base_url, remark, masked_key, has_secret, extra_keys, notes, created_at, updated_at
		 FROM api_keys WHERE id=?`, id,
	).Scan(&item.ID, &item.Name, &item.Tag, &item.BaseURL, &item.Remark, &item.MaskedKey, &hasSecretInt, &extraJSON, &notes, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return APIKeyItem{}, fail(404, "Key 不存在")
		}
		return APIKeyItem{}, err
	}
	item.HasKey = item.MaskedKey != ""
	item.HasSecret = hasSecretInt != 0
	item.ExtraKeys = []string{}
	_ = json.Unmarshal([]byte(extraJSON), &item.ExtraKeys)
	item.NoteVersion = version([]byte(notes))
	return item, nil
}

func (s *Store) loadAPIKeyWithSecrets(ctx context.Context, id string) (APIKeyItem, apiKeySecrets, string, error) {
	var (
		item         APIKeyItem
		hasSecretInt int
		extraJSON    string
		blob         []byte
		notes        string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, name, tag, base_url, remark, masked_key, has_secret, extra_keys, secrets_enc, notes, created_at, updated_at
		 FROM api_keys WHERE id=?`, id,
	).Scan(&item.ID, &item.Name, &item.Tag, &item.BaseURL, &item.Remark, &item.MaskedKey, &hasSecretInt, &extraJSON, &blob, &notes, &item.CreatedAt, &item.UpdatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return APIKeyItem{}, apiKeySecrets{}, "", fail(404, "Key 不存在")
		}
		return APIKeyItem{}, apiKeySecrets{}, "", err
	}
	sec, err := s.decryptAPIKeySecrets(id, blob)
	if err != nil {
		return APIKeyItem{}, apiKeySecrets{}, "", err
	}
	item.HasKey = sec.Key != ""
	item.HasSecret = sec.Secret != ""
	item.ExtraKeys = sortedSecretKeys(sec.Extra)
	item.NoteVersion = version([]byte(notes))
	return item, sec, notes, nil
}

func (s *Store) saveAPIKey(ctx context.Context, id string, in apiKeyInput) (APIKeyItem, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || !utf8.ValidString(name) || len(utf16.Encode([]rune(name))) > 80 {
		return APIKeyItem{}, fail(400, "Key 名称不能为空且不超过 80 字")
	}
	tag := strings.TrimSpace(in.Tag)
	if !utf8.ValidString(tag) || len(utf16.Encode([]rune(tag))) > 32 {
		return APIKeyItem{}, fail(400, "标签不能超过 32 字")
	}
	baseURL, err := validateAPIKeyBaseURL(in.BaseURL)
	if err != nil {
		return APIKeyItem{}, err
	}
	remark := strings.TrimSpace(in.Remark)
	if !utf8.ValidString(remark) || len(utf16.Encode([]rune(remark))) > 500 {
		return APIKeyItem{}, fail(400, "备注不能超过 500 字")
	}
	if len(in.Key) > 16384 || !utf8.ValidString(in.Key) || len(in.Secret) > 16384 || !utf8.ValidString(in.Secret) {
		return APIKeyItem{}, fail(400, "凭证内容无效或过长")
	}

	now := time.Now().UTC().Format(time.RFC3339Nano)
	isCreate := id == ""
	var (
		sec       apiKeySecrets
		notes     string
		createdAt string
	)
	if isCreate {
		id = "key_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
		createdAt = now
		if in.Notes != nil {
			if len(*in.Notes) > noteLimit || !utf8.ValidString(*in.Notes) {
				return APIKeyItem{}, fail(413, "看板内容必须是 2 MiB 以内的 UTF-8 文本")
			}
			notes = *in.Notes
		} else {
			notes = defaultAPIKeyNoteForLocale(name, in.Locale)
		}
		sec.Key = strings.TrimSpace(in.Key)
		sec.Secret = strings.TrimSpace(in.Secret)
		extra, err := normalizeAPIKeyExtra(in.Extra)
		if err != nil {
			return APIKeyItem{}, err
		}
		sec.Extra = extra
	} else {
		existingItem, existingSec, existingNotes, err := s.loadAPIKeyWithSecrets(ctx, id)
		if err != nil {
			return APIKeyItem{}, err
		}
		createdAt = existingItem.CreatedAt
		notes = existingNotes
		sec = existingSec
		if strings.TrimSpace(in.Key) != "" {
			sec.Key = strings.TrimSpace(in.Key)
		}
		if in.ClearSecret {
			sec.Secret = ""
		} else if strings.TrimSpace(in.Secret) != "" {
			sec.Secret = strings.TrimSpace(in.Secret)
		}
		if in.Extra != nil {
			extra, err := normalizeAPIKeyExtra(in.Extra)
			if err != nil {
				return APIKeyItem{}, err
			}
			sec.Extra = extra
		}
	}

	blob, err := s.encryptAPIKeySecrets(id, sec)
	if err != nil {
		return APIKeyItem{}, err
	}
	masked := maskAPIKeyValue(sec.Key)
	hasSecretInt := aiBoolInt(sec.Secret != "")
	extraKeys := sortedSecretKeys(sec.Extra)
	extraJSON, _ := json.Marshal(extraKeys)

	if isCreate {
		_, err = s.db.ExecContext(ctx,
			`INSERT INTO api_keys(id, name, tag, base_url, remark, masked_key, has_secret, extra_keys, secrets_enc, notes, created_at, updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
			id, name, tag, baseURL, remark, masked, hasSecretInt, string(extraJSON), blob, notes, createdAt, now,
		)
	} else {
		_, err = s.db.ExecContext(ctx,
			`UPDATE api_keys SET name=?, tag=?, base_url=?, remark=?, masked_key=?, has_secret=?, extra_keys=?, secrets_enc=?, updated_at=? WHERE id=?`,
			name, tag, baseURL, remark, masked, hasSecretInt, string(extraJSON), blob, now, id,
		)
	}
	if err != nil {
		return APIKeyItem{}, err
	}
	return APIKeyItem{
		ID:          id,
		Name:        name,
		Tag:         tag,
		BaseURL:     baseURL,
		Remark:      remark,
		MaskedKey:   masked,
		HasKey:      sec.Key != "",
		HasSecret:   sec.Secret != "",
		ExtraKeys:   extraKeys,
		NoteVersion: version([]byte(notes)),
		CreatedAt:   createdAt,
		UpdatedAt:   now,
	}, nil
}

func (s *Store) deleteAPIKey(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM api_keys WHERE id=?`, id)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fail(404, "Key 不存在")
	}
	return nil
}

func defaultAPIKeyNote(name string) string {
	return defaultAPIKeyNoteForLocale(name, "")
}

func defaultAPIKeyNoteForLocale(name, locale string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "en") {
		return fmt.Sprintf(`Card(%s, [
  Row([
    Metric("Connectivity", "Pending", note: "Gateway host IP", tone: "neutral"),
    Metric("Resources", "0", note: "Not synced")
  ]),
  Tabs(
    ["Overview", "Resources (0)", "API & Config"],
    [
      Stack([
        Callout("Status has not been synced yet. Use the button below to let the AI assistant inspect current status and update this tabbed dashboard in place.", tone: "info")
      ]),
      Stack([
        Callout("No resource entries yet. After syncing, resources will be grouped by category and count.", tone: "neutral")
      ]),
      Stack([
        KeyValue({"Outbound IP": "SSH Gateway host IP", "Credential placeholders": "{{key}} / {{secret}} / {{base_url}}"})
      ])
    ]
  ),
  Row([
    Button("Sync status", Send("Read the current API Key info and dashboard, query its current service status, quota, and resources from this gateway IP, record only the latest state (without troubleshooting logs), and update the dashboard using Tabs grouped by category and count."), variant: "primary"),
    Button("Test connectivity", Send("Run a read-only connectivity check with the current API Key to verify whether this gateway outbound IP is allowed, and update the latest connectivity status in the dashboard in place."), variant: "secondary")
  ])
])
`, strconv.Quote(name))
	}
	return fmt.Sprintf(`Card(%s, [
  Row([
    Metric("连通状态", "待检测", note: "本机 IP 出网", tone: "neutral"),
    Metric("资源统计", "0", note: "待同步")
  ]),
  Tabs(
    ["概览", "资源 (0)", "接口与配置"],
    [
      Stack([
        Callout("尚未同步系统状态。点击下方按钮让右侧 AI 助手查询当前状态，并以 Tabs 状态看板形式原地更新。", tone: "info")
      ]),
      Stack([
        Callout("暂无资源明细。同步状态后将按类别与数量自动分栏展示。", tone: "neutral")
      ]),
      Stack([
        KeyValue({"出网方式": "SSH Gateway 本机 IP", "凭证注入": "{{key}} / {{secret}} / {{base_url}}"})
      ])
    ]
  ),
  Row([
    Button("同步当前状态", Send("请先读取当前 Key 信息和看板，通过本系统 IP 查询其当前服务状态、额度与资源情况，仅记录最新系统状态（不记排查过程），并用 Tabs 按分类与数量更新到看板中。"), variant: "primary"),
    Button("测接口连通性", Send("请使用当前 Key 发起一次只读连通性测试，确认本系统出口 IP 是否已放行，并将最新连通状态原地更新到状态看板中。"), variant: "secondary")
  ])
])
`, strconv.Quote(name))
}

func (s *Store) recordAPIKeyNote(ctx context.Context, id, op, content, expected string, overwrite bool) (map[string]string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var current string
	if err = tx.QueryRowContext(ctx, `SELECT notes FROM api_keys WHERE id=?`, id).Scan(&current); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fail(404, "Key 不存在")
		}
		return nil, err
	}
	if op == "write" {
		if !overwrite && expected != version([]byte(current)) {
			return nil, fail(409, "看板已修改，请刷新或确认覆盖")
		}
		now := time.Now().UTC().Format(time.RFC3339Nano)
		if _, err = tx.ExecContext(ctx, `UPDATE api_keys SET notes=?, updated_at=? WHERE id=?`, content, now, id); err != nil {
			return nil, err
		}
		current = content
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return map[string]string{"content": current, "version": version([]byte(current))}, nil
}

func (web *Web) apiKeyRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/keys", web.protected(web.listAPIKeys))
	mux.HandleFunc("POST /api/keys", web.administrator(web.createAPIKey))
	mux.HandleFunc("GET /api/keys/{id}", web.apiKeyProtected(web.getAPIKey))
	mux.HandleFunc("PUT /api/keys/{id}", web.administrator(web.updateAPIKey))
	mux.HandleFunc("DELETE /api/keys/{id}", web.administrator(web.deleteAPIKey))
	mux.HandleFunc("POST /api/keys/{id}/notes", web.apiKeyProtected(web.apiKeyNotes))
}

func (web *Web) listAPIKeys(w http.ResponseWriter, r *http.Request) {
	items, err := web.store.listAPIKeysForUser(r.Context(), web.sessionID(r))
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": items})
}

func (web *Web) getAPIKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !identifier.MatchString(id) {
		apiError(w, 400, "Key ID 无效")
		return
	}
	item, err := web.store.getAPIKeyItem(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, item)
}

func (web *Web) createAPIKey(w http.ResponseWriter, r *http.Request) {
	var in apiKeyInput
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	item, err := web.store.saveAPIKey(r.Context(), "", in)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(item.ID, sourceIP(r), "新增 API Key："+item.Name)
	jsonResponse(w, 201, item)
}

func (web *Web) updateAPIKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !identifier.MatchString(id) {
		apiError(w, 400, "Key ID 无效")
		return
	}
	var in apiKeyInput
	if err := decodeJSON(w, r, &in); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	item, err := web.store.saveAPIKey(r.Context(), id, in)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(item.ID, sourceIP(r), "更新 API Key："+item.Name)
	jsonResponse(w, 200, item)
}

func (web *Web) deleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !identifier.MatchString(id) {
		apiError(w, 400, "Key ID 无效")
		return
	}
	if err := web.store.deleteAPIKey(r.Context(), id); err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(id, sourceIP(r), "删除 API Key")
	jsonResponse(w, 200, map[string]bool{"deleted": true})
}

func (web *Web) apiKeyNotes(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !identifier.MatchString(id) {
		apiError(w, 400, "Key ID 无效")
		return
	}
	var in struct {
		Op        string `json:"op"`
		Content   string `json:"content"`
		Version   string `json:"version"`
		Overwrite bool   `json:"overwrite"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 12<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil || dec.Decode(new(any)) != io.EOF {
		apiError(w, 400, "看板请求无效")
		return
	}
	if in.Op != "read" && in.Op != "write" {
		apiError(w, 400, "未知看板操作")
		return
	}
	if len(in.Content) > noteLimit || !utf8.ValidString(in.Content) {
		apiError(w, 413, "看板内容必须是 2 MiB 以内的 UTF-8 文本")
		return
	}
	if !web.canAccessAPIKey(r, id) {
		apiError(w, 403, "登录已失效或 Key 授权已撤销")
		return
	}
	result, err := web.store.recordAPIKeyNote(r.Context(), id, in.Op, in.Content, in.Version, in.Overwrite)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, result)
}
