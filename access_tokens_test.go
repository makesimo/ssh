package gateway

import (
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func decodeBody[T any](t *testing.T, body io.Reader) T {
	t.Helper()
	var value T
	if err := json.NewDecoder(body).Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestAccessTokenAutomationAPI(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)
	admin := f.cookie
	bearer := func(token string) map[string]string { return map[string]string{"Authorization": "Bearer " + token} }
	for _, input := range []map[string]any{{"name": "", "months": 1}, {"name": "AI", "months": 0}, {"name": "AI", "months": 13}, {"name": "a\nb", "months": 1}} {
		if got := f.request(t, "POST", "/api/access-tokens", input, nil).StatusCode; got != 400 {
			t.Fatalf("invalid token input accepted: %v %d", input, got)
		}
	}
	response := f.request(t, "POST", "/api/access-tokens", map[string]any{"name": "AI 修复", "months": 1}, nil)
	if response.StatusCode != 200 {
		t.Fatalf("create token: %d", response.StatusCode)
	}
	created := decodeBody[struct {
		Token string      `json:"token"`
		Item  AccessToken `json:"item"`
	}](t, response.Body)
	token := created.Token
	if !strings.HasPrefix(token, accessTokenPrefix) || !strings.HasPrefix(token, created.Item.Prefix) || created.Item.ExpiresAt.Before(time.Now().AddDate(0, 1, -1)) || created.Item.ExpiresAt.After(time.Now().AddDate(0, 1, 1)) {
		t.Fatalf("unexpected token: %+v", created.Item)
	}
	var stored string
	if err := f.store.db.QueryRow(`SELECT secret FROM access_tokens WHERE id=?`, created.Item.ID).Scan(&stored); err != nil || strings.Contains(stored, token) {
		t.Fatal("token must be stored encrypted")
	}
	if got := f.request(t, "GET", "/api/v1/targets", nil, nil).StatusCode; got != 401 {
		t.Fatalf("browser session must not authorize the token API: %d", got)
	}

	f.cookie = nil
	for _, header := range []map[string]string{nil, bearer("sgw_wrong"), {"Authorization": "Basic " + token}} {
		if got := f.request(t, "GET", "/api/v1/targets", nil, header).StatusCode; got != 401 {
			t.Fatalf("invalid authorization accepted: %d", got)
		}
	}
	response = f.request(t, "GET", "/api/v1/targets", nil, bearer(token))
	data, _ := io.ReadAll(response.Body)
	if response.StatusCode != 200 || strings.Contains(string(data), f.input.TargetPassword) ||
		strings.Contains(string(data), `"host_fingerprint"`) || strings.Contains(string(data), `"login_user"`) || strings.Contains(string(data), `"ssh_command"`) {
		t.Fatalf("target list failed or leaked extra fields: %d", response.StatusCode)
	}
	var list struct {
		Items []automationTarget `json:"items"`
		Total int                `json:"total"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	_, sshPort, _ := net.SplitHostPort(f.address)
	if list.Total != 1 || list.Items[0].ID != f.input.ID || !list.Items[0].Enabled || len(list.Items[0].Relays) != 1 {
		t.Fatal("unexpected target list metadata")
	}
	relay := list.Items[0].Relays[0]
	if !relay.Enabled || !relay.Active || relay.Username != f.input.RelayUser || relay.Password != f.input.RelayPassword ||
		relay.Host == "" || relay.Port != sshPort {
		t.Fatal("unexpected relay connection info in target list")
	}
	client, err := f.dial(relay.Username, relay.Password)
	if err != nil {
		t.Fatalf("relay connection returned by the API does not work: %v", err)
	}
	client.Close()
	if got := decodeBody[struct{ Total int }](t, f.request(t, "GET", "/api/v1/targets?tag=missing", nil, bearer(token)).Body); got.Total != 0 {
		t.Fatal("tag filter ignored")
	}

	// Per-key AI note read/write via Bearer token API and validation.
	initialNote := decodeBody[AccessTokenNote](t, f.request(t, "GET", "/api/v1/note", nil, bearer(token)).Body)
	if initialNote.Content != "" || initialNote.UpdatedAt != nil {
		t.Fatalf("new token note should be empty: %+v", initialNote)
	}
	if got := f.request(t, "PUT", "/api/v1/note", map[string]any{"unknown": "x"}, bearer(token)).StatusCode; got != 400 {
		t.Fatalf("unknown field in note accepted: %d", got)
	}
	if got := f.request(t, "PUT", "/api/v1/note", map[string]any{"content": strings.Repeat("a", editLimit+1)}, bearer(token)).StatusCode; got != 413 {
		t.Fatalf("oversized note accepted: %d", got)
	}
	escapedNote := strings.Repeat("<", editLimit)
	response = f.request(t, "PUT", "/api/v1/note", map[string]any{"content": escapedNote}, bearer(token))
	if response.StatusCode != 200 || decodeBody[AccessTokenNote](t, response.Body).Content != escapedNote {
		t.Fatalf("escaped note at the content limit did not round-trip: %d", response.StatusCode)
	}
	aiStatus := "prod-1: openssl patched\nprod-2: pending"
	savedNote := decodeBody[AccessTokenNote](t, f.request(t, "PUT", "/api/v1/note", map[string]any{"content": aiStatus}, bearer(token)).Body)
	if savedNote.Content != aiStatus || savedNote.UpdatedAt == nil {
		t.Fatalf("saved note mismatch: %+v", savedNote)
	}
	readBack := decodeBody[AccessTokenNote](t, f.request(t, "GET", "/api/v1/note", nil, bearer(token)).Body)
	if readBack.Content != aiStatus || readBack.UpdatedAt == nil {
		t.Fatalf("read note mismatch: %+v", readBack)
	}

	f.cookie = admin
	if got := decodeBody[AccessTokenNote](t, f.request(t, "GET", "/api/access-tokens/"+created.Item.ID+"/note", nil, nil).Body); got.Content != aiStatus {
		t.Fatalf("management note read mismatch: %+v", got)
	}
	updatedByAdmin := aiStatus + "\nnext: verify nginx"
	if got := f.request(t, "PUT", "/api/access-tokens/"+created.Item.ID+"/note", map[string]any{"content": updatedByAdmin}, nil); got.StatusCode != 200 {
		t.Fatalf("management note write: %d", got.StatusCode)
	}
	f.cookie = nil
	if got := decodeBody[AccessTokenNote](t, f.request(t, "GET", "/api/v1/note", nil, bearer(token)).Body); got.Content != updatedByAdmin {
		t.Fatalf("bearer note did not see admin update: %+v", got)
	}
	f.cookie = admin
	if got := decodeBody[map[string]string](t, f.request(t, "POST", "/api/access-tokens/"+created.Item.ID+"/reveal", map[string]any{}, nil).Body); got["token"] != token {
		t.Fatal("reveal returned a different token")
	}
	response = f.request(t, "POST", "/api/access-tokens/"+created.Item.ID+"/renew", map[string]any{"months": 1}, nil)
	renewed := decodeBody[AccessToken](t, response.Body)
	if response.StatusCode != 200 || !renewed.ExpiresAt.Equal(created.Item.ExpiresAt.AddDate(0, 1, 0)) {
		t.Fatalf("renew: %d %+v", response.StatusCode, renewed)
	}
	if got := f.request(t, "POST", "/api/access-tokens/"+created.Item.ID+"/renew", map[string]any{"months": 12}, nil).StatusCode; got != 400 {
		t.Fatalf("renewal beyond 12 months accepted: %d", got)
	}
	if _, err := f.store.db.Exec(`UPDATE access_tokens SET expires_at=? WHERE id=?`, time.Now().Add(-time.Second).Unix(), created.Item.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.request(t, "GET", "/api/v1/targets", nil, bearer(token)).StatusCode; got != 401 {
		t.Fatalf("expired token accepted: %d", got)
	}
	items := decodeBody[struct{ Items []AccessToken }](t, f.request(t, "GET", "/api/access-tokens", nil, nil).Body).Items
	if len(items) != 1 || items[0].Active || items[0].LastUsedAt == nil || !items[0].HasNote || items[0].NoteUpdatedAt == nil {
		t.Fatalf("token list: %+v", items)
	}
	if got := f.request(t, "POST", "/api/access-tokens/"+created.Item.ID+"/renew", map[string]any{"months": 1}, nil).StatusCode; got != 200 {
		t.Fatalf("renew expired token: %d", got)
	}
	if got := f.request(t, "GET", "/api/v1/targets", nil, bearer(token)).StatusCode; got != 200 {
		t.Fatalf("renewed token rejected: %d", got)
	}

	// A user's token only sees that user's machines and stops working when the account is disabled or removed.
	userInput := map[string]any{"username": "token-user", "password": "token-user-password", "enabled": true, "target_ids": []string{}, "tags": []string{}}
	user := decodeBody[map[string]string](t, f.request(t, "POST", "/api/users", userInput, nil).Body)
	f.cookie = nil
	response = f.request(t, "POST", "/api/login", map[string]string{"username": "token-user", "password": "token-user-password"}, nil)
	if response.StatusCode != 200 {
		t.Fatalf("user login: %d", response.StatusCode)
	}
	f.cookie = response.Cookies()[0]
	if got := f.request(t, "POST", "/api/access-tokens/"+created.Item.ID+"/reveal", map[string]any{}, nil).StatusCode; got != 404 {
		t.Fatalf("user revealed another account's token: %d", got)
	}
	if got := f.request(t, "GET", "/api/access-tokens/"+created.Item.ID+"/note", nil, nil).StatusCode; got != 404 {
		t.Fatalf("user read another account's token note: %d", got)
	}
	userToken := decodeBody[struct{ Token string }](t, f.request(t, "POST", "/api/access-tokens", map[string]any{"name": "user", "months": 1}, nil).Body).Token
	f.cookie = nil
	if got := decodeBody[AccessTokenNote](t, f.request(t, "GET", "/api/v1/note", nil, bearer(userToken)).Body); got.Content != "" {
		t.Fatalf("another key's note leaked across keys: %+v", got)
	}
	if got := decodeBody[struct{ Total int }](t, f.request(t, "GET", "/api/v1/targets", nil, bearer(userToken)).Body); got.Total != 0 {
		t.Fatal("user token sees unauthorized machines")
	}
	f.cookie = admin
	userInput["enabled"], userInput["password"], userInput["target_ids"] = true, "", []string{f.input.ID}
	f.request(t, "PUT", "/api/users/"+user["id"], userInput, nil)
	if got := decodeBody[struct{ Total int }](t, f.request(t, "GET", "/api/v1/targets", nil, bearer(userToken)).Body); got.Total != 1 {
		t.Fatalf("granted user token list: %+v", got)
	}
	userInput["enabled"] = false
	f.request(t, "PUT", "/api/users/"+user["id"], userInput, nil)
	if got := f.request(t, "GET", "/api/v1/targets", nil, bearer(userToken)).StatusCode; got != 401 {
		t.Fatalf("disabled user's token accepted: %d", got)
	}
	f.request(t, "DELETE", "/api/users/"+user["id"], nil, nil)
	var remaining int
	if f.store.db.QueryRow(`SELECT COUNT(*) FROM access_tokens WHERE user_id=?`, user["id"]).Scan(&remaining); remaining != 0 {
		t.Fatal("deleting a user must remove its tokens")
	}

	disabled := f.input
	disabled.ID, disabled.RelayUser, disabled.Enabled = "disabled-one", "relay-disabled", false
	if got := f.request(t, "POST", "/api/targets", disabled, nil).StatusCode; got != 200 {
		t.Fatalf("create disabled target: %d", got)
	}
	disabledList := decodeBody[struct{ Items []automationTarget }](t, f.request(t, "GET", "/api/v1/targets?q=disabled-one", nil, bearer(token)).Body)
	if len(disabledList.Items) != 1 || disabledList.Items[0].Enabled || disabledList.Items[0].Relays[0].Password != "" || disabledList.Items[0].Relays[0].Host != "" {
		t.Fatal("disabled target must not expose relay password or host")
	}

	if got := f.request(t, "DELETE", "/api/access-tokens/"+created.Item.ID, nil, nil).StatusCode; got != 200 {
		t.Fatalf("revoke: %d", got)
	}
	revokedResp := f.request(t, "GET", "/api/v1/targets", nil, bearer(token))
	revokedBody := decodeBody[map[string]any](t, revokedResp.Body)
	if revokedResp.StatusCode != 401 || revokedBody["message_key"] != "token.errInvalid" {
		t.Fatalf("revoked token accepted or missing localization: %d %v", revokedResp.StatusCode, revokedBody)
	}
	data, _ = io.ReadAll(f.request(t, "GET", "/api/events", nil, nil).Body)
	if strings.Contains(string(data), token) || strings.Contains(string(data), userToken) || strings.Contains(string(data), "openssl patched") ||
		!strings.Contains(string(data), "访问令牌读取中转列表") || !strings.Contains(string(data), "访问令牌更新 AI 笔记") {
		t.Fatal("events missing or leaking tokens/notes")
	}
}

func TestAccessTokenNoteMigration(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate an older database whose access_tokens table lacks note columns.
	if _, err := s.db.Exec(`DROP TABLE access_tokens; CREATE TABLE access_tokens (
 id TEXT PRIMARY KEY, user_id TEXT NOT NULL, name TEXT NOT NULL,
 token_hash BLOB NOT NULL UNIQUE, secret TEXT NOT NULL, prefix TEXT NOT NULL,
 created_at INTEGER NOT NULL, expires_at INTEGER NOT NULL, last_used_at INTEGER NOT NULL DEFAULT 0);`); err != nil {
		s.Close()
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	item, _, err := s.createAccessToken(t.Context(), "", "legacy-key", 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.writeAccessTokenNote(t.Context(), item.ID, nil, "migrated note"); err != nil {
		t.Fatal(err)
	}
	note, err := s.readAccessTokenNote(t.Context(), item.ID, nil)
	if err != nil || note.Content != "migrated note" {
		t.Fatalf("migrated note mismatch: %+v %v", note, err)
	}
}
