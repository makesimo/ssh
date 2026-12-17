package gateway

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ssh-gateway/updater"
)

type updateTransport func(*http.Request) (*http.Response, error)

func (f updateTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWebProgramVersionAndUpdate(t *testing.T) {
	f := newWebFixture(t)
	response := f.request(t, "GET", "/api/version", nil, nil)
	var version map[string]string
	if err := json.NewDecoder(response.Body).Decode(&version); err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 || version["version"] != updater.Version {
		t.Fatalf("版本响应错误：%v", version)
	}
	if got := f.request(t, "GET", "/api/update", nil, nil).StatusCode; got != 401 {
		t.Fatalf("未登录不应触发更新检查：%d", got)
	}
	f.web.updateClient = updater.New("owner/repo", "0.2.0")
	calls := 0
	f.web.updateClient.HTTP.Transport = updateTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"tag_name":"v0.3.0","body":"更新说明"}`))}, nil
	})
	f.login(t)
	for range 2 {
		response = f.request(t, "GET", "/api/update", nil, nil)
		var info updater.Info
		if err := json.NewDecoder(response.Body).Decode(&info); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != 200 || !info.Available || info.Version != "0.3.0" {
			t.Fatalf("更新提示错误：%+v", info)
		}
	}
	if calls != 1 {
		t.Fatalf("未复用更新缓存：%d", calls)
	}
}

func TestWebDesktopPackageInfo(t *testing.T) {
	f := newWebFixture(t)
	if got := f.request(t, "GET", "/api/update/package", nil, nil).StatusCode; got != 401 {
		t.Fatalf("未登录不应读取安装包信息：%d", got)
	}
	f.web.distDir = t.TempDir()
	f.login(t)

	resp := f.request(t, "GET", "/api/update/package", nil, nil)
	var info DesktopPackageInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || info.Available || info.Filename != DefaultDesktopWindowsZip || info.PackageType != "zip" || !strings.HasSuffix(info.DownloadURL, "/downloads/"+DefaultDesktopWindowsZip) {
		t.Fatalf("缺失安装包时响应异常：%+v", info)
	}

	exePayload := append([]byte("MZ"), []byte("test-desktop-binary-payload")...)
	if err := os.WriteFile(filepath.Join(f.web.distDir, DefaultDesktopWindowsExe), exePayload, 0644); err != nil {
		t.Fatal(err)
	}
	exeSum := sha256.Sum256(exePayload)
	resp = f.request(t, "GET", "/api/update/package", nil, nil)
	info = DesktopPackageInfo{}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || !info.Available || info.Filename != DefaultDesktopWindowsExe || info.PackageType != "exe" || info.Size != int64(len(exePayload)) || info.SHA256 != hex.EncodeToString(exeSum[:]) {
		t.Fatalf("仅存在 EXE 时回退响应异常：%+v", info)
	}

	zipPayload := append([]byte("PK\x03\x04"), []byte("test-desktop-zip-payload")...)
	if err := os.WriteFile(filepath.Join(f.web.distDir, DefaultDesktopWindowsZip), zipPayload, 0644); err != nil {
		t.Fatal(err)
	}
	zipSum := sha256.Sum256(zipPayload)
	resp = f.request(t, "GET", "/api/update/package", nil, nil)
	info = DesktopPackageInfo{}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 || !info.Available || info.Filename != DefaultDesktopWindowsZip || info.PackageType != "zip" || info.Size != int64(len(zipPayload)) || info.SHA256 != hex.EncodeToString(zipSum[:]) {
		t.Fatalf("ZIP 安装包优先元数据异常：%+v", info)
	}
}
