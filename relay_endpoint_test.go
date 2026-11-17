package gateway

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestRelayEndpointSettings(t *testing.T) {
	f := newWebFixture(t)
	for _, method := range []string{"GET", "PUT"} {
		if got := f.request(t, method, "/api/relay-endpoint", RelayEndpoint{Host: "ssh.example.com", Port: 443}, nil).StatusCode; got != 401 {
			t.Fatalf("未登录请求未被拒绝：%d", got)
		}
	}
	f.login(t)
	host, port, err := f.web.relayAccessEndpoint(context.Background())
	if err != nil || host != "" || port == "" {
		t.Fatalf("默认地址错误：%q %q %v", host, port, err)
	}
	for _, endpoint := range []RelayEndpoint{{Host: "https://host", Port: 22}, {Host: "host:22", Port: 22}, {Host: "host", Port: 0}, {Port: 22}, {Host: "host", Port: 65536}, {Host: "-bad", Port: 22}} {
		if got := f.request(t, "PUT", "/api/relay-endpoint", endpoint, nil).StatusCode; got != 400 {
			t.Fatalf("无效地址被接受：%+v %d", endpoint, got)
		}
	}
	for _, endpoint := range []RelayEndpoint{{Host: "ssh.example.com", Port: 443}, {Host: "[2001:db8::1]", Port: 2223}} {
		if got := f.request(t, "PUT", "/api/relay-endpoint", endpoint, nil).StatusCode; got != 200 {
			t.Fatalf("保存失败：%d", got)
		}
		endpoint.validate()
		// 使用另一个数据库连接确认配置已持久化。
		reopened, err := OpenStore(f.store.dir)
		if err != nil {
			t.Fatal(err)
		}
		saved, err := reopened.relayEndpoint(context.Background())
		reopened.Close()
		if err != nil || saved != endpoint {
			t.Fatalf("配置未持久化：%+v %v", saved, err)
		}
		response := f.request(t, "POST", "/api/targets/test/relays/default/credentials", map[string]any{}, nil)
		var access relayAccess
		if err := json.NewDecoder(response.Body).Decode(&access); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != 200 || access.SSHHost != endpoint.Host {
			t.Fatalf("连接说明没有使用全局地址：%d %+v", response.StatusCode, access)
		}
	}
	if got := f.request(t, "PUT", "/api/relay-endpoint", RelayEndpoint{}, nil).StatusCode; got != 200 {
		t.Fatal(got)
	}
	resetHost, resetPort, err := f.web.relayAccessEndpoint(context.Background())
	if err != nil || resetHost != host || resetPort != port {
		t.Fatal("恢复自动识别失败")
	}
}

func TestRelayEntriesKeepLocalPortAndExternalAddressIndependent(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)
	ctx := context.Background()
	_, listenerPort, _ := net.SplitHostPort(f.web.sshAddress)
	read := func() []RelayEntry {
		t.Helper()
		response := f.request(t, "POST", "/api/targets/test/relays/default/credentials", map[string]any{}, nil)
		var access relayAccess
		if response.StatusCode != 200 || json.NewDecoder(response.Body).Decode(&access) != nil {
			t.Fatalf("credential request failed: %d", response.StatusCode)
		}
		return access.Entries
	}
	// Old settings remain the external entry; the local port is never the forwarded port.
	legacy := RelayEndpoint{Host: "ssh.example.com", Port: 443}
	requireStatus(t, f, "PUT", "/api/relay-endpoint", legacy, 200)
	if entries := read(); !reflect.DeepEqual(entries, []RelayEntry{{"local", "127.0.0.1", listenerPort}, {"external", "ssh.example.com", "443"}}) {
		t.Fatalf("unexpected entries: %+v", entries)
	}
	configured := RelayEndpoint{Host: "ssh.example.com", Port: 443, LANHost: " [fd00::10] "}
	requireStatus(t, f, "PUT", "/api/relay-endpoint", configured, 200)
	configured.LANHost = "fd00::10"
	if saved, err := f.store.relayEndpoint(ctx); err != nil || saved != configured {
		t.Fatal("LAN address was not normalized and persisted")
	}
	if entries := read(); entries[0] != (RelayEntry{"local", "fd00::10", listenerPort}) {
		t.Fatalf("unexpected local entry: %+v", entries[0])
	}
	for _, invalid := range []RelayEndpoint{
		{Host: "ssh.example.com", Port: 443, LANHost: "http://lan.example.com"},
		{Host: "ssh.example.com", Port: 443, LANHost: "0.0.0.0"},
		{Host: "ssh.example.com", Port: 443, LANHost: "::"},
		{Host: "0.0.0.0", Port: 443},
	} {
		requireStatus(t, f, "PUT", "/api/relay-endpoint", invalid, 400)
		if saved, err := f.store.relayEndpoint(ctx); err != nil || saved != configured {
			t.Fatal("invalid update changed the saved entries")
		}
	}
	// Desktop requests use the configured desktop connection address when LANHost is blank.
	requireStatus(t, f, "PUT", "/api/relay-endpoint", RelayEndpoint{}, 200)
	f.web.relayHost = "desktop.example.test"
	request := httptest.NewRequest("POST", "http://localhost/api/targets/test/relays/default/credentials", nil)
	entries, err := f.web.relayEntries(request)
	if err != nil || !reflect.DeepEqual(entries, []RelayEntry{{"local", "desktop.example.test", listenerPort}}) {
		t.Fatalf("unexpected desktop entry: %+v, %v", entries, err)
	}
	f.web.relayHost = ""

	// An authorized web user can read entries but cannot change either address.
	accountID := addTestAccount(t, f.store, accountInput{Username: "entry-reader", Enabled: true, TargetIDs: []string{f.input.ID}})
	userLogin(t, f, "entry-reader")
	if len(read()) != 1 {
		t.Fatal("clearing the external address did not remove the entry")
	}
	requireStatus(t, f, "GET", "/api/relay-endpoint", nil, 403)
	requireStatus(t, f, "PUT", "/api/relay-endpoint", legacy, 403)
	if _, err := f.store.saveAccount(ctx, accountID, accountInput{Username: "entry-reader", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, f, "POST", "/api/targets/test/relays/default/credentials", map[string]any{}, 403)
}
