package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"ssh-gateway/updater"
)

func buildTestPortableZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDesktopUpdateConfigAndPersistence(t *testing.T) {
	dir := t.TempDir()
	prefPath := filepath.Join(dir, "servers.json")
	exePath := filepath.Join(dir, "ssh-gateway-desktop-windows.exe")
	if err := os.WriteFile(exePath, []byte("MZ-old-binary"), 0755); err != nil {
		t.Fatal(err)
	}

	app := &App{
		ctx:            context.Background(),
		dir:            dir,
		serverPrefPath: prefPath,
		mode:           "remote",
		serverURL:      "https://gw.example.com:8080",
	}
	app.updates.exePath = exePath

	cfg := app.GetUpdateConfig()
	wantDefault := updater.DefaultUpdateURL
	if cfg.DefaultURL != wantDefault || cfg.EffectiveURL != wantDefault || cfg.CustomURL != "" {
		t.Fatalf("默认更新配置错误：%+v", cfg)
	}
	if cfg.CurrentSHA256 == "" {
		t.Fatalf("应计算当前程序 SHA256")
	}

	custom := "https://cdn.example.com/downloads/ssh-gateway-windows-amd64.zip"
	saved, err := app.SaveUpdateURL(custom)
	if err != nil {
		t.Fatalf("SaveUpdateURL 失败：%v", err)
	}
	if saved.CustomURL != custom || saved.EffectiveURL != custom {
		t.Fatalf("保存自定义地址后结果错误：%+v", saved)
	}

	reloaded := readServerPreference(prefPath)
	if reloaded.UpdateURL != custom {
		t.Fatalf("自定义更新地址未持久化：%q", reloaded.UpdateURL)
	}

	if _, err := app.SaveUpdateURL("ftp://invalid.example.com/app.zip"); err == nil {
		t.Fatalf("应拒绝非 http/https 地址")
	}

	cleared, err := app.SaveUpdateURL("")
	if err != nil || cleared.CustomURL != "" || cleared.EffectiveURL != wantDefault {
		t.Fatalf("清空自定义地址应恢复默认：%+v err=%v", cleared, err)
	}
}

func TestDesktopProbeAndApplyManualUpdateZip(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "ssh-gateway-desktop-windows.exe")
	oldBytes := []byte("MZ-old-binary-content")
	newExeBytes := []byte("MZ-new-desktop-exe-v2")
	newAgentBytes := []byte("MZ-new-agent-exe-v2")
	portableTxt := []byte("portable readme v2")
	if err := os.WriteFile(exePath, oldBytes, 0755); err != nil {
		t.Fatal(err)
	}

	zipBytes := buildTestPortableZip(t, map[string][]byte{
		"ssh-gateway-desktop-windows.exe": newExeBytes,
		"agents/ssh-ai-agent.exe":         newAgentBytes,
		"PORTABLE.txt":                    portableTxt,
	})
	zipSum := sha256.Sum256(zipBytes)
	zipSHA := hex.EncodeToString(zipSum[:])

	modTime := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downloads/ssh-gateway-windows-amd64.zip":
			w.Header().Set("Last-Modified", modTime.Format(http.TimeFormat))
			http.ServeContent(w, r, "ssh-gateway-windows-amd64.zip", modTime, bytes.NewReader(zipBytes))
		case "/downloads/ssh-gateway-windows-amd64.zip.sha256":
			_, _ = w.Write([]byte(zipSHA + "  ssh-gateway-windows-amd64.zip\n"))
		case "/downloads/bad.zip":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>not a zip</html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prefPath := filepath.Join(dir, "servers.json")
	app := &App{
		ctx:            context.Background(),
		dir:            dir,
		serverPrefPath: prefPath,
	}
	app.updates.exePath = exePath

	zipURL := srv.URL + "/downloads/ssh-gateway-windows-amd64.zip"
	probe, err := app.ProbeUpdate(zipURL)
	if err != nil {
		t.Fatalf("ProbeUpdate ZIP 失败：%v", err)
	}
	if !probe.Available || probe.PackageType != "zip" || probe.Size != int64(len(zipBytes)) || probe.SHA256 != zipSHA || probe.UpToDate {
		t.Fatalf("ProbeUpdate ZIP 结果异常：%+v", probe)
	}

	if err := app.ApplyManualUpdate(srv.URL + "/downloads/bad.zip"); err == nil {
		t.Fatalf("应拒绝非法 ZIP 内容")
	}

	var relaunchedPath string
	quitCalled := false
	app.updates.relaunch = func(exe, _ string) error {
		relaunchedPath = exe
		return nil
	}
	app.updates.quit = func() { quitCalled = true }

	if err := app.ApplyManualUpdate(zipURL); err != nil {
		t.Fatalf("ApplyManualUpdate ZIP 失败：%v", err)
	}
	gotExe, err := os.ReadFile(exePath)
	if err != nil || !bytes.Equal(gotExe, newExeBytes) {
		t.Fatalf("主程序未替换为 ZIP 内新版本：got=%q", string(gotExe))
	}
	gotAgent, err := os.ReadFile(filepath.Join(dir, "agents", "ssh-ai-agent.exe"))
	if err != nil || !bytes.Equal(gotAgent, newAgentBytes) {
		t.Fatalf("附属 agent 未同步更新：got=%q err=%v", string(gotAgent), err)
	}
	gotPortable, err := os.ReadFile(filepath.Join(dir, "PORTABLE.txt"))
	if err != nil || !bytes.Equal(gotPortable, portableTxt) {
		t.Fatalf("PORTABLE.txt 未同步更新：got=%q err=%v", string(gotPortable), err)
	}
	if relaunchedPath != exePath || !quitCalled {
		t.Fatalf("未触发重启与退出：relaunch=%q quit=%v", relaunchedPath, quitCalled)
	}

	// Subsequent probe should report UpToDate because last_update_sha256 was persisted.
	probeAfter, err := app.ProbeUpdate(zipURL)
	if err != nil || !probeAfter.UpToDate {
		t.Fatalf("更新后再次检查应显示已是最新：%+v err=%v", probeAfter, err)
	}
}

func TestDesktopProbeAndApplyManualUpdateExe(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "ssh-gateway-desktop-windows.exe")
	oldBytes := []byte("MZ-old-binary-content")
	newBytes := []byte("MZ-new-binary-content-v2")
	if err := os.WriteFile(exePath, oldBytes, 0755); err != nil {
		t.Fatal(err)
	}

	modTime := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downloads/ssh-gateway-desktop-windows.exe":
			w.Header().Set("Last-Modified", modTime.Format(http.TimeFormat))
			http.ServeContent(w, r, "ssh-gateway-desktop-windows.exe", modTime, bytes.NewReader(newBytes))
		case "/downloads/bad.exe":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<html>not an exe</html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	app := &App{
		ctx:            context.Background(),
		dir:            dir,
		serverPrefPath: filepath.Join(dir, "servers.json"),
	}
	app.updates.exePath = exePath

	if err := app.ApplyManualUpdate(srv.URL + "/downloads/bad.exe"); err == nil {
		t.Fatalf("应拒绝非 Windows 可执行文件")
	}
	gotAfterBad, err := os.ReadFile(exePath)
	if err != nil || !bytes.Equal(gotAfterBad, oldBytes) {
		t.Fatalf("校验失败后不应覆盖原程序")
	}

	app.updates.relaunch = func(_, _ string) error { return nil }
	app.updates.quit = func() {}
	if err := app.ApplyManualUpdate(srv.URL + "/downloads/ssh-gateway-desktop-windows.exe"); err != nil {
		t.Fatalf("ApplyManualUpdate EXE 失败：%v", err)
	}
	got, err := os.ReadFile(exePath)
	if err != nil || !bytes.Equal(got, newBytes) {
		t.Fatalf("程序未替换为新版本：got=%q", string(got))
	}
}

func TestDesktopProbeAndApplyManualUpdateFromDirectoryFeed(t *testing.T) {
	dir := t.TempDir()
	exePath := filepath.Join(dir, "ssh-gateway-desktop-windows.exe")
	if err := os.WriteFile(exePath, []byte("MZ-old"), 0755); err != nil {
		t.Fatal(err)
	}
	newExeBytes := []byte("MZ-feed-exe-20261217")
	zipBytes := buildTestPortableZip(t, map[string][]byte{
		"ssh-gateway-desktop-windows.exe": newExeBytes,
		"agents/ssh-ai-agent.exe":         []byte("MZ-agent-20261217"),
	})
	sum := sha256.Sum256(zipBytes)
	zipSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/downloads/ssh-gateway-latest.json":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"available":   true,
				"name":        "ssh-gateway-windows-amd64-20261217.zip",
				"title":       "SSH Gateway Windows 便携版",
				"description": "修复远程登录与局域网接入",
				"version":     "0.1.0-20261217",
				"size":        len(zipBytes),
				"sha256":      zipSHA,
				"updatedAt":   "2026-12-17T12:17:00Z",
				"url":         "/downloads/ssh-gateway-windows-amd64-20261217.zip",
			})
		case "/downloads/ssh-gateway-windows-amd64-20261217.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	app := &App{
		ctx:            context.Background(),
		dir:            dir,
		serverPrefPath: filepath.Join(dir, "servers.json"),
	}
	app.updates.exePath = exePath
	app.updates.relaunch = func(_, _ string) error { return nil }
	app.updates.quit = func() {}

	probe, err := app.ProbeUpdate(srv.URL + "/downloads/")
	if err != nil {
		t.Fatalf("ProbeUpdate 目录源失败：%v", err)
	}
	wantDownload := srv.URL + "/downloads/ssh-gateway-windows-amd64-20261217.zip"
	if !probe.Available || probe.URL != wantDownload || probe.ServerVersion != "0.1.0-20261217" || probe.Notes != "修复远程登录与局域网接入" || probe.SHA256 != zipSHA {
		t.Fatalf("目录源 Probe 结果异常：%+v", probe)
	}

	if err := app.ApplyManualUpdate(srv.URL + "/downloads/"); err != nil {
		t.Fatalf("ApplyManualUpdate 目录源失败：%v", err)
	}
	got, err := os.ReadFile(exePath)
	if err != nil || !bytes.Equal(got, newExeBytes) {
		t.Fatalf("主程序未更新：got=%q", string(got))
	}
}
