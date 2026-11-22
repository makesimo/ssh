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

type automationConnectionReply struct {
	Target     automationTarget  `json:"target"`
	Relay      automationRelay   `json:"relay"`
	Password   string            `json:"password"`
	Gateway    automationGateway `json:"gateway"`
	SSHCommand string            `json:"ssh_command"`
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
	if response.StatusCode != 200 || strings.Contains(string(data), f.input.TargetPassword) || strings.Contains(string(data), f.input.RelayPassword) {
		t.Fatalf("target list failed or leaked secrets: %d", response.StatusCode)
	}
	var list struct {
		Gateway automationGateway  `json:"gateway"`
		Items   []automationTarget `json:"items"`
		Total   int                `json:"total"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	_, sshPort, _ := net.SplitHostPort(f.address)
	if list.Total != 1 || list.Items[0].ID != f.input.ID || !list.Items[0].SourceAllowed || len(list.Items[0].Relays) != 1 ||
		list.Items[0].Relays[0].Username != f.input.RelayUser || list.Items[0].Relays[0].LoginUser != f.input.User || !list.Items[0].Relays[0].Active ||
		list.Gateway.Port != sshPort || list.Gateway.KnownHosts == "" || !strings.HasPrefix(list.Gateway.HostFingerprint, "SHA256:") {
		t.Fatal("unexpected target list metadata")
	}
	if got := decodeBody[struct{ Total int }](t, f.request(t, "GET", "/api/v1/targets?tag=missing", nil, bearer(token)).Body); got.Total != 0 {
		t.Fatal("tag filter ignored")
	}
	if got := f.request(t, "GET", "/api/v1/targets/"+f.input.ID, nil, bearer(token)).StatusCode; got != 200 {
		t.Fatalf("target detail: %d", got)
	}
	response = f.request(t, "GET", "/api/v1/targets/"+f.input.ID+"/connection", nil, bearer(token))
	if response.StatusCode != 200 {
		t.Fatalf("connection: %d", response.StatusCode)
	}
	connection := decodeBody[automationConnectionReply](t, response.Body)
	if connection.Password != f.input.RelayPassword || connection.Relay.Username != f.input.RelayUser || connection.SSHCommand != "ssh -p "+sshPort+" "+f.input.RelayUser+"@"+connection.Gateway.Host {
		t.Fatal("unexpected connection metadata or relay password")
	}
	client, err := f.dial(connection.Relay.Username, connection.Password)
	if err != nil {
		t.Fatalf("relay connection returned by the API does not work: %v", err)
	}
	client.Close()
	for path, status := range map[string]int{"/api/v1/targets/missing/connection": 404, "/api/v1/targets/" + f.input.ID + "/connection?relay=missing": 404} {
		if got := f.request(t, "GET", path, nil, bearer(token)).StatusCode; got != status {
			t.Fatalf("%s: %d", path, got)
		}
	}
	if info := decodeBody[map[string]any](t, f.request(t, "GET", "/api/v1/token", nil, bearer(token)).Body); info["name"] != "AI 修复" || info["is_admin"] != true {
		t.Fatalf("token info: %v", info)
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
	if len(items) != 1 || items[0].Active || items[0].LastUsedAt == nil {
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
	userToken := decodeBody[struct{ Token string }](t, f.request(t, "POST", "/api/access-tokens", map[string]any{"name": "user", "months": 1}, nil).Body).Token
	f.cookie = nil
	if got := decodeBody[struct{ Total int }](t, f.request(t, "GET", "/api/v1/targets", nil, bearer(userToken)).Body); got.Total != 0 {
		t.Fatal("user token sees unauthorized machines")
	}
	if got := f.request(t, "GET", "/api/v1/targets/"+f.input.ID+"/connection", nil, bearer(userToken)).StatusCode; got != 404 {
		t.Fatalf("user token read an unauthorized connection: %d", got)
	}
	f.cookie = admin
	userInput["enabled"], userInput["password"], userInput["target_ids"] = true, "", []string{f.input.ID}
	f.request(t, "PUT", "/api/users/"+user["id"], userInput, nil)
	if got := f.request(t, "GET", "/api/v1/targets/"+f.input.ID+"/connection", nil, bearer(userToken)).StatusCode; got != 200 {
		t.Fatalf("granted user token rejected: %d", got)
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

	if got := f.request(t, "DELETE", "/api/access-tokens/"+created.Item.ID, nil, nil).StatusCode; got != 200 {
		t.Fatalf("revoke: %d", got)
	}
	revokedResp := f.request(t, "GET", "/api/v1/targets", nil, bearer(token))
	revokedBody := decodeBody[map[string]any](t, revokedResp.Body)
	if revokedResp.StatusCode != 401 || revokedBody["message_key"] != "token.errInvalid" {
		t.Fatalf("revoked token accepted or missing localization: %d %v", revokedResp.StatusCode, revokedBody)
	}
	data, _ = io.ReadAll(f.request(t, "GET", "/api/events", nil, nil).Body)
	if strings.Contains(string(data), token) || strings.Contains(string(data), userToken) || !strings.Contains(string(data), "访问令牌读取中转连接") {
		t.Fatal("events missing or leaking tokens")
	}
}
