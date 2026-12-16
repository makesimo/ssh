package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeRemoteServerURL(t *testing.T) {
	valid := map[string]string{
		"http://127.0.0.1:8080":           "http://127.0.0.1:8080",
		"  HTTPS://gw.example.com:8443/ ": "https://gw.example.com:8443",
		"https://gw.example.com/sub/":     "https://gw.example.com/sub",
	}
	for input, want := range valid {
		got, err := NormalizeRemoteServerURL(input)
		if err != nil {
			t.Fatalf("NormalizeRemoteServerURL(%q) unexpected error: %v", input, err)
		}
		if got != want {
			t.Fatalf("NormalizeRemoteServerURL(%q) = %q, want %q", input, got, want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"ftp://example.com",
		"example.com:8080",
		"https://user:pass@example.com",
		"https://example.com/?a=1",
		"https://example.com/#frag",
		"http:///no-host",
	}
	for _, input := range invalid {
		if got, err := NormalizeRemoteServerURL(input); err == nil {
			t.Fatalf("NormalizeRemoteServerURL(%q) = %q, want error", input, got)
		}
	}
}

func TestIsLocalDataInitializedDoesNotCreateFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-created-yet")
	if IsLocalDataInitialized(dir) {
		t.Fatal("expected uninitialized for non-existent directory")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected directory not to be created, stat err = %v", err)
	}

	// An opened desktop without admin setup is still uninitialized.
	emptyDir := t.TempDir()
	d, err := OpenDesktop(context.Background(), emptyDir)
	if err != nil {
		t.Fatalf("OpenDesktop failed: %v", err)
	}
	if IsLocalDataInitialized(emptyDir) {
		d.Close()
		t.Fatal("expected uninitialized before /desktop/setup")
	}
	reply, err := d.Call("POST", "/desktop/setup", `{"password":"test-admin-password-123"}`)
	if err != nil || reply.Status != 200 {
		d.Close()
		t.Fatalf("setup failed: status=%d err=%v data=%s", reply.Status, err, string(reply.Data))
	}
	d.Close()

	if !IsLocalDataInitialized(emptyDir) {
		t.Fatal("expected initialized after /desktop/setup")
	}
}

func TestRemoteDesktopHTTPAndTLS(t *testing.T) {
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()
	if err := store.SetAdminPassword(context.Background(), "remote-admin-pass-123"); err != nil {
		t.Fatalf("SetAdminPassword: %v", err)
	}
	signer, err := LoadHostKey(dir)
	if err != nil {
		t.Fatalf("LoadHostKey: %v", err)
	}
	web := NewWeb(context.Background(), store, signer, "")
	handler := web.Handler()

	// 1. Plain HTTP remote server
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()

	remote, err := NewRemoteDesktop(context.Background(), httpServer.URL, false)
	if err != nil {
		t.Fatalf("NewRemoteDesktop: %v", err)
	}
	defer remote.Close()

	// Unauthenticated /me returns 401
	reply, err := remote.Call("GET", "/me", "")
	if err != nil || reply.Status != 401 {
		t.Fatalf("GET /me before login: status=%d err=%v", reply.Status, err)
	}

	// /desktop/* must be rejected in remote mode
	if _, err := remote.Call("POST", "/desktop/setup", `{"password":"x"}`); err == nil {
		t.Fatal("expected /desktop/setup to be rejected in remote mode")
	}

	// Login succeeds and stores cookie
	reply, err = remote.Call("POST", "/login", `{"username":"ssh-admin","password":"remote-admin-pass-123"}`)
	if err != nil || reply.Status != 200 {
		t.Fatalf("POST /login: status=%d err=%v data=%s", reply.Status, err, string(reply.Data))
	}

	reply, err = remote.Call("GET", "/me", "")
	if err != nil || reply.Status != 200 {
		t.Fatalf("GET /me after login: status=%d err=%v data=%s", reply.Status, err, string(reply.Data))
	}
	var me struct {
		Username string `json:"username"`
		IsAdmin  bool   `json:"is_admin"`
	}
	if err := json.Unmarshal(reply.Data, &me); err != nil || !me.IsAdmin {
		t.Fatalf("unexpected /me payload: %s", string(reply.Data))
	}

	// Detached machine window loopback proxy
	winURL, err := remote.MachineWindowURL("demo-target")
	if err != nil {
		t.Fatalf("MachineWindowURL: %v", err)
	}
	jar, _ := cookiejar.New(nil)
	winClient := &http.Client{
		Jar: jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	winResp, err := winClient.Get(winURL)
	if err != nil {
		t.Fatalf("GET window ticket: %v", err)
	}
	winResp.Body.Close()
	if winResp.StatusCode != http.StatusSeeOther {
		t.Fatalf("window ticket status = %d, want 303", winResp.StatusCode)
	}
	// Proxy /api/me through loopback window server should be authenticated
	meResp, err := winClient.Get("http://" + remote.windowAddress + "/api/me")
	if err != nil {
		t.Fatalf("GET proxied /api/me: %v", err)
	}
	meResp.Body.Close()
	if meResp.StatusCode != http.StatusOK {
		t.Fatalf("proxied /api/me status = %d, want 200", meResp.StatusCode)
	}

	// Logout clears cookies
	reply, err = remote.Call("POST", "/logout", `{}`)
	if err != nil || reply.Status != 200 {
		t.Fatalf("POST /logout: status=%d err=%v", reply.Status, err)
	}
	reply, err = remote.Call("GET", "/me", "")
	if err != nil || reply.Status != 401 {
		t.Fatalf("GET /me after logout: status=%d err=%v", reply.Status, err)
	}

	// 2. Self-signed HTTPS server: strict fails, insecureTLS succeeds
	tlsServer := httptest.NewTLSServer(handler)
	defer tlsServer.Close()

	strictRemote, err := NewRemoteDesktop(context.Background(), tlsServer.URL, false)
	if err != nil {
		t.Fatalf("NewRemoteDesktop strict TLS: %v", err)
	}
	defer strictRemote.Close()
	if _, err := strictRemote.Call("GET", "/me", ""); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("expected TLS certificate error for strict client, got: %v", err)
	}

	insecureRemote, err := NewRemoteDesktop(context.Background(), tlsServer.URL, true)
	if err != nil {
		t.Fatalf("NewRemoteDesktop insecure TLS: %v", err)
	}
	defer insecureRemote.Close()
	reply, err = insecureRemote.Call("POST", "/login", `{"username":"ssh-admin","password":"remote-admin-pass-123"}`)
	if err != nil || reply.Status != 200 {
		t.Fatalf("insecure TLS login failed: status=%d err=%v", reply.Status, err)
	}
}

func TestRemoteDesktopTransferMock(t *testing.T) {
	var uploaded []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/targets/t1/transfer" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPut {
			buf := new(bytes.Buffer)
			_, _ = buf.ReadFrom(r.Body)
			uploaded = buf.Bytes()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true}`))
			return
		}
		w.Header().Set("Content-Length", "11")
		_, _ = w.Write([]byte("hello world"))
	}))
	defer srv.Close()

	remote, err := NewRemoteDesktop(context.Background(), srv.URL, false)
	if err != nil {
		t.Fatalf("NewRemoteDesktop: %v", err)
	}
	defer remote.Close()

	if err := remote.Transfer(context.Background(), "t1", "/tmp/a.txt", true, true, strings.NewReader("upload-data"), nil); err != nil {
		t.Fatalf("upload failed: %v", err)
	}
	if string(uploaded) != "upload-data" {
		t.Fatalf("uploaded = %q, want %q", string(uploaded), "upload-data")
	}

	var downloaded bytes.Buffer
	if err := remote.Transfer(context.Background(), "t1", "/tmp/a.txt", false, false, nil, &downloaded); err != nil {
		t.Fatalf("download failed: %v", err)
	}
	if downloaded.String() != "hello world" {
		t.Fatalf("downloaded = %q, want %q", downloaded.String(), "hello world")
	}
}
