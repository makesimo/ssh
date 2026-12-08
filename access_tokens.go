package gateway

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Access tokens let scripts and AI agents read the machines an account may access and
// fetch relay connections through /api/v1. They inherit the owner's machine permissions.
const (
	accessTokenPrefix    = "sgw_"
	accessTokenCipherAAD = "\x00access-token"
	maxAccessTokens      = 20
	maxAccessTokenMonths = 12
)

var (
	errAccessTokenInvalid  = fail(401, "访问令牌无效或已过期")
	errAccessTokenNotFound = fail(404, "访问令牌不存在")
)

// AccessToken is the management view; the token value is only returned by create and reveal.
type AccessToken struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Prefix        string     `json:"prefix"`
	CreatedAt     time.Time  `json:"created_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
	LastUsedAt    *time.Time `json:"last_used_at,omitempty"`
	Active        bool       `json:"active"`
	HasNote       bool       `json:"has_note"`
	NoteUpdatedAt *time.Time `json:"note_updated_at,omitempty"`
}

// AccessTokenNote is the per-key AI note read and written by AI agents or the key owner.
type AccessTokenNote struct {
	Content   string     `json:"content"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
}

type accessTokenSession struct {
	ID        string
	UserID    string
	Name      string
	ExpiresAt time.Time
}

func (s *Store) migrateAccessTokens() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`CREATE TABLE IF NOT EXISTS access_tokens (
 id TEXT PRIMARY KEY, user_id TEXT NOT NULL, name TEXT NOT NULL,
 token_hash BLOB NOT NULL UNIQUE, secret TEXT NOT NULL, prefix TEXT NOT NULL,
 created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, last_used_at INTEGER NOT NULL DEFAULT 0,
 note TEXT NOT NULL DEFAULT '', note_updated_at INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS access_tokens_user ON access_tokens(user_id,created_at);
CREATE TRIGGER IF NOT EXISTS delete_user_access_tokens AFTER DELETE ON users BEGIN
 DELETE FROM access_tokens WHERE user_id=OLD.id; END;`)
	if err != nil {
		return err
	}
	rows, err := tx.Query(`PRAGMA table_info(access_tokens)`)
	if err != nil {
		return err
	}
	columns := map[string]bool{}
	for rows.Next() {
		var cid, notnull, pk int
		var name, kind string
		var def any
		if err = rows.Scan(&cid, &name, &kind, &notnull, &def, &pk); err != nil {
			rows.Close()
			return err
		}
		columns[name] = true
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !columns["note"] {
		if _, err = tx.Exec(`ALTER TABLE access_tokens ADD COLUMN note TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !columns["note_updated_at"] {
		if _, err = tx.Exec(`ALTER TABLE access_tokens ADD COLUMN note_updated_at INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func accessTokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func sealAccessToken(aead cipher.AEAD, id, token string) (string, error) {
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(token), []byte(id+accessTokenCipherAAD))), nil
}

func openAccessToken(aead cipher.AEAD, id, sealed string) (string, error) {
	data, err := base64.RawStdEncoding.DecodeString(sealed)
	if err != nil || len(data) < aead.NonceSize() {
		return "", fail(500, "读取访问令牌失败")
	}
	plain, err := aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], []byte(id+accessTokenCipherAAD))
	if err != nil {
		return "", fail(500, "读取访问令牌失败")
	}
	return string(plain), nil
}

func cleanAccessTokenName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || strings.ContainsAny(name, "\r\n\x00") {
		return "", fail(400, "访问令牌名称必须为 1～64 个字符的单行文本")
	}
	return name, nil
}

func validAccessTokenMonths(months int) error {
	if months < 1 || months > maxAccessTokenMonths {
		return fail(400, "访问令牌有效期必须为 1～12 个月")
	}
	return nil
}

func (s *Store) createAccessToken(ctx context.Context, userID, name string, months int) (AccessToken, string, error) {
	name, err := cleanAccessTokenName(name)
	if err != nil {
		return AccessToken{}, "", err
	}
	if err := validAccessTokenMonths(months); err != nil {
		return AccessToken{}, "", err
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return AccessToken{}, "", err
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return AccessToken{}, "", err
	}
	token := accessTokenPrefix + base64.RawURLEncoding.EncodeToString(random)
	now := time.Now().UTC().Truncate(time.Second)
	item := AccessToken{ID: uuid.NewString(), Name: name, Prefix: token[:len(accessTokenPrefix)+6], CreatedAt: now, ExpiresAt: now.AddDate(0, months, 0), Active: true}
	sealed, err := sealAccessToken(aead, item.ID, token)
	if err != nil {
		return AccessToken{}, "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return AccessToken{}, "", err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM access_tokens WHERE user_id=?`, userID).Scan(&count); err != nil {
		return AccessToken{}, "", err
	}
	if count >= maxAccessTokens {
		return AccessToken{}, "", fail(409, "每个帐号最多 20 个访问令牌")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO access_tokens(id,user_id,name,token_hash,secret,prefix,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?)`,
		item.ID, userID, item.Name, accessTokenHash(token), sealed, item.Prefix, item.CreatedAt.Unix(), item.ExpiresAt.Unix()); err != nil {
		return AccessToken{}, "", err
	}
	return item, token, tx.Commit()
}

func scanAccessToken(row interface{ Scan(...any) error }) (AccessToken, error) {
	var item AccessToken
	var created, expires, used, noteUpdated int64
	if err := row.Scan(&item.ID, &item.Name, &item.Prefix, &created, &expires, &used, &item.HasNote, &noteUpdated); err != nil {
		return item, err
	}
	item.CreatedAt, item.ExpiresAt = time.Unix(created, 0).UTC(), time.Unix(expires, 0).UTC()
	if used > 0 {
		last := time.Unix(used, 0).UTC()
		item.LastUsedAt = &last
	}
	if noteUpdated > 0 {
		updated := time.Unix(noteUpdated, 0).UTC()
		item.NoteUpdatedAt = &updated
	}
	item.Active = time.Now().Before(item.ExpiresAt)
	return item, nil
}

const accessTokenColumns = `id,name,prefix,created_at,expires_at,last_used_at,note<>'',note_updated_at`

func (s *Store) listAccessTokens(ctx context.Context, userID string) ([]AccessToken, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+accessTokenColumns+` FROM access_tokens WHERE user_id=? ORDER BY created_at DESC,id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []AccessToken{}
	for rows.Next() {
		item, err := scanAccessToken(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) getAccessToken(ctx context.Context, userID, id string) (AccessToken, error) {
	item, err := scanAccessToken(s.db.QueryRowContext(ctx, `SELECT `+accessTokenColumns+` FROM access_tokens WHERE id=? AND user_id=?`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return item, errAccessTokenNotFound
	}
	return item, err
}

func (s *Store) revealAccessToken(ctx context.Context, userID, id string) (string, error) {
	var sealed string
	err := s.db.QueryRowContext(ctx, `SELECT secret FROM access_tokens WHERE id=? AND user_id=?`, id, userID).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errAccessTokenNotFound
	}
	if err != nil {
		return "", err
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return "", err
	}
	return openAccessToken(aead, id, sealed)
}

// renewAccessToken extends from the later of now and the current expiry, capped at 12 months ahead.
func (s *Store) renewAccessToken(ctx context.Context, userID, id string, months int) (AccessToken, error) {
	if err := validAccessTokenMonths(months); err != nil {
		return AccessToken{}, err
	}
	item, err := s.getAccessToken(ctx, userID, id)
	if err != nil {
		return item, err
	}
	now := time.Now().UTC().Truncate(time.Second)
	base := item.ExpiresAt
	if base.Before(now) {
		base = now
	}
	next := base.AddDate(0, months, 0)
	if next.After(now.AddDate(0, maxAccessTokenMonths, 0)) {
		return item, fail(400, "访问令牌有效期最长 12 个月")
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE access_tokens SET expires_at=? WHERE id=? AND user_id=?`, next.Unix(), id, userID); err != nil {
		return item, err
	}
	item.ExpiresAt, item.Active = next, true
	return item, nil
}

func (s *Store) deleteAccessToken(ctx context.Context, userID, id string) (string, error) {
	var name string
	err := s.db.QueryRowContext(ctx, `DELETE FROM access_tokens WHERE id=? AND user_id=? RETURNING name`, id, userID).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errAccessTokenNotFound
	}
	return name, err
}

func (s *Store) readAccessTokenNote(ctx context.Context, id string, userID *string) (AccessTokenNote, error) {
	var note AccessTokenNote
	var updated int64
	var err error
	if userID == nil {
		err = s.db.QueryRowContext(ctx, `SELECT note,note_updated_at FROM access_tokens WHERE id=?`, id).Scan(&note.Content, &updated)
	} else {
		err = s.db.QueryRowContext(ctx, `SELECT note,note_updated_at FROM access_tokens WHERE id=? AND user_id=?`, id, *userID).Scan(&note.Content, &updated)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return note, errAccessTokenNotFound
	}
	if err != nil {
		return note, err
	}
	if updated > 0 {
		ts := time.Unix(updated, 0).UTC()
		note.UpdatedAt = &ts
	}
	return note, nil
}

func (s *Store) writeAccessTokenNote(ctx context.Context, id string, userID *string, content string) (AccessTokenNote, string, error) {
	now := time.Now().UTC().Truncate(time.Second)
	var name string
	var err error
	if userID == nil {
		err = s.db.QueryRowContext(ctx, `UPDATE access_tokens SET note=?,note_updated_at=? WHERE id=? RETURNING name`, content, now.Unix(), id).Scan(&name)
	} else {
		err = s.db.QueryRowContext(ctx, `UPDATE access_tokens SET note=?,note_updated_at=? WHERE id=? AND user_id=? RETURNING name`, content, now.Unix(), id, *userID).Scan(&name)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return AccessTokenNote{}, "", errAccessTokenNotFound
	}
	if err != nil {
		return AccessTokenNote{}, "", err
	}
	return AccessTokenNote{Content: content, UpdatedAt: &now}, name, nil
}

func (s *Store) authenticateAccessToken(ctx context.Context, token string) (accessTokenSession, error) {
	var session accessTokenSession
	if !strings.HasPrefix(token, accessTokenPrefix) || len(token) > 128 {
		return session, errAccessTokenInvalid
	}
	var expires, used int64
	err := s.db.QueryRowContext(ctx, `SELECT id,user_id,name,expires_at,last_used_at FROM access_tokens WHERE token_hash=?`, accessTokenHash(token)).Scan(&session.ID, &session.UserID, &session.Name, &expires, &used)
	if err != nil {
		return session, errAccessTokenInvalid
	}
	now := time.Now()
	session.ExpiresAt = time.Unix(expires, 0).UTC()
	if !now.Before(session.ExpiresAt) {
		return session, errAccessTokenInvalid
	}
	if session.UserID != "" {
		if _, _, err := s.accountCredential(ctx, session.UserID); err != nil {
			return session, errAccessTokenInvalid
		}
	}
	if now.Unix()-used >= 60 {
		s.db.ExecContext(ctx, `UPDATE access_tokens SET last_used_at=? WHERE id=?`, now.Unix(), session.ID)
	}
	return session, nil
}

func (web *Web) accessTokenRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/access-tokens", web.protected(web.accessTokenList))
	mux.HandleFunc("POST /api/access-tokens", web.protected(web.accessTokenCreate))
	mux.HandleFunc("POST /api/access-tokens/{id}/reveal", web.protected(web.accessTokenReveal))
	mux.HandleFunc("POST /api/access-tokens/{id}/renew", web.protected(web.accessTokenRenew))
	mux.HandleFunc("GET /api/access-tokens/{id}/note", web.protected(web.accessTokenNoteGet))
	mux.HandleFunc("PUT /api/access-tokens/{id}/note", web.protected(web.accessTokenNotePut))
	mux.HandleFunc("DELETE /api/access-tokens/{id}", web.protected(web.accessTokenDelete))
	mux.HandleFunc("GET /api/v1/targets", web.tokenProtected(web.automationTargets))
	mux.HandleFunc("GET /api/v1/note", web.tokenProtected(web.automationNoteGet))
	mux.HandleFunc("PUT /api/v1/note", web.tokenProtected(web.automationNotePut))
}

func (web *Web) accessTokenList(w http.ResponseWriter, r *http.Request) {
	items, err := web.store.listAccessTokens(r.Context(), web.sessionID(r))
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": items})
}

func (web *Web) accessTokenCreate(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Name   string `json:"name"`
		Months int    `json:"months"`
	}
	if err := decodeJSON(w, r, &input); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	item, token, err := web.store.createAccessToken(r.Context(), web.sessionID(r), input.Name, input.Months)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("", sourceIP(r), "访问令牌已生成："+item.Name)
	jsonResponse(w, 200, map[string]any{"token": token, "item": item})
}

func (web *Web) accessTokenReveal(w http.ResponseWriter, r *http.Request) {
	token, err := web.store.revealAccessToken(r.Context(), web.sessionID(r), r.PathValue("id"))
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]string{"token": token})
}

func (web *Web) accessTokenRenew(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Months int `json:"months"`
	}
	if err := decodeJSON(w, r, &input); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	item, err := web.store.renewAccessToken(r.Context(), web.sessionID(r), r.PathValue("id"), input.Months)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("", sourceIP(r), "访问令牌已续期："+item.Name)
	jsonResponse(w, 200, item)
}

func (web *Web) accessTokenDelete(w http.ResponseWriter, r *http.Request) {
	name, err := web.store.deleteAccessToken(r.Context(), web.sessionID(r), r.PathValue("id"))
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("", sourceIP(r), "访问令牌已撤销："+name)
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func decodeAccessTokenNote(w http.ResponseWriter, r *http.Request) (string, error) {
	var input struct {
		Content string `json:"content"`
	}
	// JSON escapes can expand a single byte into six bytes.
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 6*noteLimit+1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&input); err != nil || dec.Decode(new(any)) != io.EOF {
		return "", fail(400, "笔记请求无效")
	}
	if len(input.Content) > noteLimit || !utf8.ValidString(input.Content) {
		return "", fail(413, "笔记必须是 2 MiB 以内的 UTF-8 文本")
	}
	return input.Content, nil
}

func (web *Web) accessTokenNoteGet(w http.ResponseWriter, r *http.Request) {
	uid := web.sessionID(r)
	note, err := web.store.readAccessTokenNote(r.Context(), r.PathValue("id"), &uid)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, note)
}

func (web *Web) accessTokenNotePut(w http.ResponseWriter, r *http.Request) {
	content, err := decodeAccessTokenNote(w, r)
	if err != nil {
		machineFailure(w, err)
		return
	}
	uid := web.sessionID(r)
	note, name, err := web.store.writeAccessTokenNote(r.Context(), r.PathValue("id"), &uid, content)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("", sourceIP(r), "访问令牌 AI 笔记已保存："+name)
	jsonResponse(w, 200, note)
}

func (web *Web) automationNoteGet(w http.ResponseWriter, r *http.Request, session accessTokenSession) {
	note, err := web.store.readAccessTokenNote(r.Context(), session.ID, nil)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, note)
}

func (web *Web) automationNotePut(w http.ResponseWriter, r *http.Request, session accessTokenSession) {
	content, err := decodeAccessTokenNote(w, r)
	if err != nil {
		machineFailure(w, err)
		return
	}
	note, _, err := web.store.writeAccessTokenNote(r.Context(), session.ID, nil, content)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent("", sourceIP(r), "访问令牌更新 AI 笔记："+session.Name)
	jsonResponse(w, 200, note)
}

// tokenProtected accepts only "Authorization: Bearer <token>"; browser cookies are ignored.
func (web *Web) tokenProtected(next func(http.ResponseWriter, *http.Request, accessTokenSession)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
		if !strings.EqualFold(scheme, "Bearer") {
			token = ""
		}
		session, err := web.store.authenticateAccessToken(r.Context(), strings.TrimSpace(token))
		if err != nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="ssh-gateway"`)
			machineFailure(w, err)
			return
		}
		next(w, r, session)
	}
}

type automationRelay struct {
	ID        string     `json:"id"`
	Enabled   bool       `json:"enabled"`
	Active    bool       `json:"active"`
	Host      string     `json:"host,omitempty"`
	Port      string     `json:"port,omitempty"`
	Username  string     `json:"username"`
	Password  string     `json:"password,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

type automationTarget struct {
	ID      string            `json:"id"`
	Name    string            `json:"name"`
	Slug    string            `json:"slug,omitempty"`
	Tags    []string          `json:"tags,omitempty"`
	Enabled bool              `json:"enabled"`
	Relays  []automationRelay `json:"relays"`
}

func (web *Web) automationGatewayEntry(r *http.Request) (RelayEntry, error) {
	entries, err := web.relayEntries(r)
	if err != nil {
		return RelayEntry{}, err
	}
	entry := entries[0]
	for _, item := range entries {
		if item.ID == "external" {
			entry = item
		}
	}
	return entry, nil
}

func automationHasLogin(target Target, relayID string) bool {
	if len(target.Relays) == 0 {
		return target.User != ""
	}
	for _, relay := range target.Relays {
		if relay.ID != relayID {
			continue
		}
		for _, login := range target.Logins {
			if login.ID == relay.LoginID && login.User != "" {
				return true
			}
		}
	}
	return false
}

func (web *Web) automationView(ctx context.Context, target Target, entry RelayEntry) (automationTarget, error) {
	relays := target.Relays
	if len(relays) == 0 {
		relays = []TargetRelay{{ID: "default", Username: target.RelayUser, LoginID: "default", Enabled: true, ExpiresAt: target.RelayExpiresAt}}
	}
	var passwords map[string]string
	if target.Enabled {
		var err error
		passwords, err = web.store.relayPasswords(ctx, target.ID)
		if err != nil {
			return automationTarget{}, err
		}
	}
	result := make([]automationRelay, 0, len(relays))
	for _, relay := range relays {
		active := relay.Active()
		item := automationRelay{ID: relay.ID, Enabled: relay.Enabled, Active: active, Username: relay.Username, ExpiresAt: relay.ExpiresAt}
		if target.Enabled && active && automationHasLogin(target, relay.ID) && passwords[relay.ID] != "" {
			item.Host, item.Port, item.Password = entry.Host, entry.Port, passwords[relay.ID]
		}
		result = append(result, item)
	}
	return automationTarget{ID: target.ID, Name: target.Name, Slug: target.Slug, Tags: target.Tags, Enabled: target.Enabled, Relays: result}, nil
}

func (web *Web) automationTargets(w http.ResponseWriter, r *http.Request, session accessTokenSession) {
	entry, err := web.automationGatewayEntry(r)
	if err != nil {
		apiError(w, 500, "读取中转访问设置失败")
		return
	}
	rows, err := web.store.db.QueryContext(r.Context(), `SELECT t.config,t.revision FROM targets t WHERE `+targetAccessSQL+` ORDER BY `+targetNameOrder, session.UserID, session.UserID)
	if err != nil {
		machineFailure(w, err)
		return
	}
	targets := []Target{}
	for rows.Next() {
		target, err := scanTarget(rows)
		if err != nil {
			rows.Close()
			machineFailure(w, err)
			return
		}
		targets = append(targets, target)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		machineFailure(w, err)
		return
	}
	query := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	tag := strings.TrimSpace(r.URL.Query().Get("tag"))
	items := []automationTarget{}
	for _, target := range targets {
		if tag != "" && !slices.Contains(target.Tags, tag) {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(target.Name+"\x00"+target.Slug+"\x00"+target.ID), query) {
			continue
		}
		view, err := web.automationView(r.Context(), target, entry)
		if err != nil {
			apiError(w, 500, "读取中转密码失败，请重试")
			return
		}
		items = append(items, view)
	}
	web.store.logEvent("", sourceIP(r), "访问令牌读取中转列表："+session.Name)
	jsonResponse(w, 200, map[string]any{"items": items, "total": len(items)})
}
