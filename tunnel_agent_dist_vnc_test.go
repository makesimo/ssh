package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestWindowsTunnelAgentDistributionAndInstallScript(t *testing.T) {
	f := newWebFixture(t)
	agentsDir := t.TempDir()
	fakeLinux := []byte("fake-linux-agent")
	fakeWindows := []byte("MZ-fake-windows-agent-binary")
	if err := os.WriteFile(filepath.Join(agentsDir, "ssh-gateway-tunnel-linux-amd64"), fakeLinux, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "ssh-gateway-tunnel-windows-amd64.exe"), fakeWindows, 0644); err != nil {
		t.Fatal(err)
	}
	f.web.SetTunnelAgentsDir(agentsDir)
	f.login(t)

	tun, tok := createTestTunnel(t, f, "Windows 分发测试通道")

	// 1. 列表接口返回 available_platforms 并保留 available_arches 兼容。
	listRes := f.request(t, "GET", "/api/tunnels", nil, nil)
	if listRes.StatusCode != 200 {
		t.Fatalf("获取通道列表失败：%d", listRes.StatusCode)
	}
	var listBody struct {
		AvailableArches    []string `json:"available_arches"`
		AvailablePlatforms []string `json:"available_platforms"`
	}
	if err := json.NewDecoder(listRes.Body).Decode(&listBody); err != nil {
		t.Fatal(err)
	}
	hasLinuxAMD64 := false
	for _, a := range listBody.AvailableArches {
		if a == "amd64" {
			hasLinuxAMD64 = true
		}
	}
	if !hasLinuxAMD64 {
		t.Fatalf("available_arches 缺少 amd64：%v", listBody.AvailableArches)
	}
	hasWin := false
	for _, p := range listBody.AvailablePlatforms {
		if p == "windows/amd64" {
			hasWin = true
		}
	}
	if !hasWin {
		t.Fatalf("available_platforms 缺少 windows/amd64：%v", listBody.AvailablePlatforms)
	}

	// 2. 未鉴权访问 install.ps1 与 windows/amd64 必须返回 401。
	for _, path := range []string{"/api/tunnels/install.ps1", "/api/tunnels/agent/windows/amd64"} {
		resp, err := http.Get(f.http.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("未鉴权访问 %s 期望 401，实际 %d", path, resp.StatusCode)
		}
	}

	// 3. 鉴权下载 install.ps1。
	reqPS, _ := http.NewRequest("GET", f.http.URL+"/api/tunnels/install.ps1", nil)
	reqPS.Header.Set("Authorization", "Bearer "+tok)
	resPS, err := http.DefaultClient.Do(reqPS)
	if err != nil {
		t.Fatal(err)
	}
	psBytes, _ := io.ReadAll(resPS.Body)
	resPS.Body.Close()
	psText := string(psBytes)
	if resPS.StatusCode != 200 ||
		!strings.Contains(psText, "/api/tunnels/agent/windows/$Arch") ||
		!strings.Contains(psText, "-service-install") ||
		!strings.Contains(psText, "Get-FileHash") ||
		!strings.Contains(psText, "LoopbackOnly") ||
		!strings.Contains(psText, "AllowLoopback") ||
		!strings.Contains(psText, "AcceptHttpConnections") {
		t.Fatalf("install.ps1 响应异常：status=%d", resPS.StatusCode)
	}

	// 4. 鉴权下载 windows/amd64 二进制，检查 .exe 文件名和 SHA256 校验头。
	reqBin, _ := http.NewRequest("GET", f.http.URL+"/api/tunnels/agent/windows/amd64", nil)
	reqBin.Header.Set("Authorization", "Bearer "+tok)
	resBin, err := http.DefaultClient.Do(reqBin)
	if err != nil {
		t.Fatal(err)
	}
	gotBin, _ := io.ReadAll(resBin.Body)
	resBin.Body.Close()
	wantSum := sha256.Sum256(fakeWindows)
	if resBin.StatusCode != 200 ||
		string(gotBin) != string(fakeWindows) ||
		resBin.Header.Get("X-Agent-SHA256") != hex.EncodeToString(wantSum[:]) ||
		!strings.Contains(resBin.Header.Get("Content-Disposition"), "ssh-gateway-tunnel-windows-amd64.exe") {
		t.Fatalf("下载 Windows Agent 异常：status=%d disp=%q sha=%q", resBin.StatusCode, resBin.Header.Get("Content-Disposition"), resBin.Header.Get("X-Agent-SHA256"))
	}
	_ = tun
}

func TestTunnelAgentVNCLoopbackRoutingAndSupervision(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// A. 未启用 EnableVNC 时，拒绝访问 agent.internal:5900。
	tunDisabled, tokDisabled := createTestTunnel(t, f, "未启用 VNC 通道")
	startTestTunnelAgent(t, f, tunDisabled.ID, TunnelAgentConfig{
		Token:     tokDisabled,
		EnableVNC: false,
	})
	if _, err := f.store.dialTunnelTCP(context.Background(), tunDisabled.ID, "agent.internal:5900"); err == nil {
		t.Fatal("未启用 EnableVNC 时应拒绝连接 agent.internal:5900")
	}

	// B. 启用 EnableVNC 后，agent.internal:5900 转发至本机回环自定义端口（模拟 RFB 握手）。
	vncListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer vncListener.Close()
	_, portText, _ := net.SplitHostPort(vncListener.Addr().String())
	vncPort, _ := strconv.Atoi(portText)

	go func() {
		conn, err := vncListener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "RFB 003.008\n")
		buf := make([]byte, 12)
		if _, err := io.ReadFull(conn, buf); err == nil {
			_, _ = conn.Write(buf)
		}
	}()

	tunVNC, tokVNC := createTestTunnel(t, f, "启用 VNC 通道")
	startTestTunnelAgent(t, f, tunVNC.ID, TunnelAgentConfig{
		Token:     tokVNC,
		EnableVNC: true,
		VNCPort:   vncPort,
	})

	conn, err := f.store.dialTunnelTCP(context.Background(), tunVNC.ID, "agent.internal:5900")
	if err != nil {
		t.Fatalf("经反连通道连接 agent.internal:5900 失败：%v", err)
	}
	defer conn.Close()

	banner := make([]byte, 12)
	if _, err := io.ReadFull(conn, banner); err != nil {
		t.Fatalf("读取模拟 VNC Banner 失败：%v", err)
	}
	if string(banner) != "RFB 003.008\n" {
		t.Fatalf("VNC Banner 不匹配：%q", string(banner))
	}
	if _, err := io.WriteString(conn, "RFB 003.008\n"); err != nil {
		t.Fatal(err)
	}
	echo := make([]byte, 12)
	if _, err := io.ReadFull(conn, echo); err != nil || string(echo) != "RFB 003.008\n" {
		t.Fatalf("VNC 双向转发异常：err=%v got=%q", err, string(echo))
	}

	// C. 验证 VNC 子进程托管循环：启动 -> 异常退出自动拉起 -> Close 优雅退出。
	markerFile := filepath.Join(t.TempDir(), "starts.log")
	helperScript := filepath.Join(t.TempDir(), "mock-vnc.sh")
	scriptContent := "#!/bin/sh\necho started >> " + markerFile + "\nexit 0\n"
	if err := os.WriteFile(helperScript, []byte(scriptContent), 0755); err != nil {
		t.Fatal(err)
	}
	unusedListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, unusedPortText, _ := net.SplitHostPort(unusedListener.Addr().String())
	unusedPort, _ := strconv.Atoi(unusedPortText)
	_ = unusedListener.Close()

	mgr, err := newAgentVNCManager(TunnelAgentConfig{
		EnableVNC:    true,
		VNCPort:      unusedPort,
		VNCBinary:    helperScript,
		ReconnectMin: 30 * time.Millisecond,
		ReconnectMax: 100 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr.Start(context.Background())

	deadline := time.Now().Add(3 * time.Second)
	restarted := false
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(markerFile)
		if err == nil && strings.Count(string(raw), "started") >= 2 {
			restarted = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	mgr.Close()
	if !restarted {
		t.Fatal("VNC 托管子进程退出后未按预期自动拉起")
	}
}
