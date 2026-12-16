package main

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"
	gateway "ssh-gateway"
)

func TestDesktopLazyLocalInitAndRemoteSwitching(t *testing.T) {
	// Start a remote SSH Gateway test server.
	remoteDir := t.TempDir()
	remoteStore, err := gateway.OpenStore(remoteDir)
	if err != nil {
		t.Fatalf("OpenStore remote: %v", err)
	}
	defer remoteStore.Close()
	if err := remoteStore.SetAdminPassword(context.Background(), "remote-secret-pass-123"); err != nil {
		t.Fatalf("SetAdminPassword: %v", err)
	}
	signer, err := gateway.LoadHostKey(remoteDir)
	if err != nil {
		t.Fatalf("LoadHostKey: %v", err)
	}
	srv := httptest.NewServer(gateway.NewWeb(context.Background(), remoteStore, signer, "").Handler())
	defer srv.Close()

	// Create App pointing to a non-existent local data directory.
	localDir := filepath.Join(t.TempDir(), "lazy-local-data")
	prefFile := filepath.Join(t.TempDir(), "servers.json")
	app := &App{dir: localDir, serverPrefPath: prefFile}
	if err := app.ServiceStartup(context.Background(), application.ServiceOptions{}); err != nil {
		t.Fatalf("ServiceStartup: %v", err)
	}
	defer app.ServiceShutdown()

	// Uninitialized startup must not create local data directory or database.
	if _, err := os.Stat(localDir); !os.IsNotExist(err) {
		t.Fatalf("expected localDir not created on uninitialized startup, stat err=%v", err)
	}
	info := app.Info()
	if !info.Ready || !info.NeedsSetup || info.LocalInitialized || info.Mode != "local" {
		t.Fatalf("unexpected initial info: %+v", info)
	}
	// GET /me and /security must not trigger local DB creation.
	reply, err := app.Call("GET", "/me", "")
	if err != nil || reply.Status != 401 {
		t.Fatalf("GET /me uninitialized: status=%d err=%v", reply.Status, err)
	}
	reply, err = app.Call("GET", "/security", "")
	if err != nil || reply.Status != 200 {
		t.Fatalf("GET /security uninitialized: status=%d err=%v", reply.Status, err)
	}
	if _, err := os.Stat(localDir); !os.IsNotExist(err) {
		t.Fatalf("expected localDir still not created after /me and /security")
	}

	// Switch to remote server and log in.
	if err := app.UseRemoteServer(srv.URL, "Office Gateway", false); err != nil {
		t.Fatalf("UseRemoteServer: %v", err)
	}
	info = app.Info()
	if info.Mode != "remote" || info.ServerURL != srv.URL || info.ServerLabel != "Office Gateway" || info.NeedsSetup || !info.Ready {
		t.Fatalf("unexpected remote info: %+v", info)
	}
	if len(info.RecentServers) != 1 || info.RecentServers[0].URL != srv.URL {
		t.Fatalf("unexpected recent servers: %+v", info.RecentServers)
	}
	reply, err = app.Call("POST", "/login", `{"username":"ssh-admin","password":"remote-secret-pass-123"}`)
	if err != nil || reply.Status != 200 {
		t.Fatalf("remote login failed: status=%d err=%v data=%s", reply.Status, err, string(reply.Data))
	}
	// Still no local directory created while using pure client mode.
	if _, err := os.Stat(localDir); !os.IsNotExist(err) {
		t.Fatalf("expected localDir still not created in remote mode")
	}

	// Switch back to local and initialize it on demand.
	if err := app.UseLocalServer(); err != nil {
		t.Fatalf("UseLocalServer: %v", err)
	}
	reply, err = app.Call("POST", "/desktop/setup", `{"password":"local-secret-pass-123"}`)
	if err != nil || reply.Status != 200 {
		t.Fatalf("local setup failed: status=%d err=%v data=%s", reply.Status, err, string(reply.Data))
	}
	info = app.Info()
	if !info.LocalInitialized || info.NeedsSetup || info.Mode != "local" {
		t.Fatalf("unexpected info after local setup: %+v", info)
	}

	// Switching to remote now must keep the initialized local gateway running in the background.
	if err := app.UseRemoteServer(srv.URL, "Office Gateway", false); err != nil {
		t.Fatalf("UseRemoteServer after local setup: %v", err)
	}
	if app.core == nil {
		t.Fatal("expected initialized local gateway to stay running in background")
	}
	info = app.Info()
	if !info.LocalInitialized || info.Mode != "remote" {
		t.Fatalf("unexpected info in remote mode with local initialized: %+v", info)
	}

	// Remove recent server entry.
	if err := app.RemoveRecentServer(srv.URL); err != nil {
		t.Fatalf("RemoveRecentServer: %v", err)
	}
	if len(app.Info().RecentServers) != 0 {
		t.Fatalf("expected empty recent servers after removal, got %+v", app.Info().RecentServers)
	}
}
