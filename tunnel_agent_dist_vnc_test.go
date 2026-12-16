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
	if err := os.WriteFile(filepath.Join(agentsDir, "ssh-ai-agent-linux-amd64"), fakeLinux, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "ssh-ai-agent.exe"), fakeWindows, 0644); err != nil {
		t.Fatal(err)
	}
	fakeMSI := []byte("fake-tightvnc-msi-installer-bytes")
	if err := os.WriteFile(filepath.Join(agentsDir, "tightvnc-windows-amd64.msi"), fakeMSI, 0644); err != nil {
		t.Fatal(err)
	}
	f.web.SetTunnelAgentsDir(agentsDir)
	f.login(t)

	tun, tok := createTestTunnel(t, f, "Windows 分发测试通道")
	winCreateRes := f.request(t, "POST", "/api/tunnels", map[string]any{
		"name":    "Windows 专用通道",
		"os_type": "windows",
	}, nil)
	if winCreateRes.StatusCode != 200 {
		t.Fatalf("创建 Windows 类型通道失败：%d", winCreateRes.StatusCode)
	}
	var winCreateBody struct {
		Item Tunnel `json:"item"`
	}
	if err := json.NewDecoder(winCreateRes.Body).Decode(&winCreateBody); err != nil || winCreateBody.Item.OSType != "windows" {
		t.Fatalf("Windows 通道 os_type 未正确保存：%+v err=%v", winCreateBody.Item, err)
	}

	// 1. 列表接口返回 available_platforms 并保留 available_arches 兼容。
	listRes := f.request(t, "GET", "/api/tunnels", nil, nil)
	if listRes.StatusCode != 200 {
		t.Fatalf("获取通道列表失败：%d", listRes.StatusCode)
	}
	var listBody struct {
		AvailableArches        []string `json:"available_arches"`
		AvailablePlatforms     []string `json:"available_platforms"`
		AvailableVNCInstallers []string `json:"available_vnc_installers"`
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
	if len(listBody.AvailableVNCInstallers) == 0 || listBody.AvailableVNCInstallers[0] != "windows/amd64" {
		t.Fatalf("available_vnc_installers 异常：%v", listBody.AvailableVNCInstallers)
	}

	// 2. 未鉴权访问 install.ps1、windows/amd64 与 VNC MSI（含 /api/public/tunnels 与兼容路径）必须返回 401。
	for _, path := range []string{
		"/api/public/tunnels/install.ps1",
		"/api/public/tunnels/agent/windows/amd64",
		"/api/public/tunnels/vnc/windows/amd64",
		"/api/tunnels/install.ps1",
		"/api/tunnels/agent/windows/amd64",
		"/api/tunnels/vnc/windows/amd64",
	} {
		resp, err := http.Get(f.http.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("未鉴权访问 %s 期望 401，实际 %d", path, resp.StatusCode)
		}
	}

	// 3. 鉴权下载 install.ps1（走统一 /api/public/tunnels 前缀）。
	reqPS, _ := http.NewRequest("GET", f.http.URL+"/api/public/tunnels/install.ps1", nil)
	reqPS.Header.Set("Authorization", "Bearer "+tok)
	resPS, err := http.DefaultClient.Do(reqPS)
	if err != nil {
		t.Fatal(err)
	}
	psBytes, _ := io.ReadAll(resPS.Body)
	resPS.Body.Close()
	psText := string(psBytes)
	if resPS.StatusCode != 200 ||
		!strings.Contains(psText, "/api/public/tunnels/agent/windows/$Arch") ||
		!strings.Contains(psText, "/api/public/tunnels/vnc/windows/$Arch") ||
		!strings.Contains(psText, "msiexec.exe") ||
		!strings.Contains(psText, "SERVER_REGISTER_AS_SERVICE=1") ||
		!strings.Contains(psText, "-service-install") ||
		!strings.Contains(psText, "Get-FileHash") ||
		!strings.Contains(psText, "LoopbackOnly") ||
		!strings.Contains(psText, "AllowLoopback") ||
		!strings.Contains(psText, "AcceptHttpConnections") {
		t.Fatalf("install.ps1 响应异常：status=%d", resPS.StatusCode)
	}

	// 3b. 鉴权下载网关托管的 TightVNC MSI，校验 SHA256 响应头。
	reqMSI, _ := http.NewRequest("GET", f.http.URL+"/api/public/tunnels/vnc/windows/amd64", nil)
	reqMSI.Header.Set("Authorization", "Bearer "+tok)
	resMSI, err := http.DefaultClient.Do(reqMSI)
	if err != nil {
		t.Fatal(err)
	}
	gotMSI, _ := io.ReadAll(resMSI.Body)
	resMSI.Body.Close()
	wantMSISum := sha256.Sum256(fakeMSI)
	if resMSI.StatusCode != 200 ||
		string(gotMSI) != string(fakeMSI) ||
		resMSI.Header.Get("X-Installer-SHA256") != hex.EncodeToString(wantMSISum[:]) {
		t.Fatalf("下载 TightVNC MSI 异常：status=%d sha=%q", resMSI.StatusCode, resMSI.Header.Get("X-Installer-SHA256"))
	}

	// 4. 鉴权下载 windows/amd64 二进制，检查 .exe 文件名和 SHA256 校验头。
	reqBin, _ := http.NewRequest("GET", f.http.URL+"/api/public/tunnels/agent/windows/amd64", nil)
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
		!strings.Contains(resBin.Header.Get("Content-Disposition"), "ssh-ai-agent.exe") {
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

func TestTunnelClientIDBindingExclusiveAndUnbind(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	tun, tok := createTestTunnel(t, f, "客户端绑定与独占测试")
	wsURL := "ws" + strings.TrimPrefix(f.http.URL, "http") + "/api/tunnels/connect"

	// 1. 客户端 A 首次连接，自动锁定 bound_client_id = client-a。
	ctxA, stopA := context.WithCancel(context.Background())
	doneA := make(chan struct{})
	go func() {
		defer close(doneA)
		_ = RunTunnelAgent(ctxA, TunnelAgentConfig{
			ServerURL:    f.http.URL,
			Token:        tok,
			ClientID:     "client-a",
			Hostname:     "win-host-a",
			ReconnectMin: 50 * time.Millisecond,
			ReconnectMax: 200 * time.Millisecond,
		})
	}()
	t.Cleanup(func() {
		stopA()
		<-doneA
	})

	deadline := time.Now().Add(5 * time.Second)
	var cur Tunnel
	for time.Now().Before(deadline) {
		var err error
		cur, err = f.store.GetTunnel(context.Background(), tun.ID)
		if err == nil && cur.Online && cur.BoundClientID == "client-a" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !cur.Online || cur.BoundClientID != "client-a" {
		t.Fatalf("客户端 A 上线后应自动绑定 client-a：%+v", cur)
	}

	dialRaw := func(clientID string) int {
		req, _ := http.NewRequest("GET", strings.Replace(wsURL, "ws://", "http://", 1), nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		if clientID != "" {
			req.Header.Set("X-Tunnel-Client-ID", clientID)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// 2. 缺失 ClientID 返回 400；不同客户端 B 返回 403；同客户端 A 在线重复接入返回 409。
	if code := dialRaw(""); code != 400 {
		t.Fatalf("缺少 X-Tunnel-Client-ID 期望 400，实际 %d", code)
	}
	if code := dialRaw("client-b"); code != 403 {
		t.Fatalf("未绑定客户端 B 期望 403，实际 %d", code)
	}
	if code := dialRaw("client-a"); code != 409 {
		t.Fatalf("同一客户端 A 在线重复接入期望 409，实际 %d", code)
	}

	// 3. 客户端 A 离线后，客户端 B 依然被 403 拒绝（已锁定）。
	stopA()
	<-doneA
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if item, err := f.store.GetTunnel(context.Background(), tun.ID); err == nil && !item.Online {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if code := dialRaw("client-b"); code != 403 {
		t.Fatalf("客户端 A 离线后未解绑时，客户端 B 仍应返回 403，实际 %d", code)
	}

	// 4. 管理员在后台调用 /api/tunnels/{id}/unbind 解绑后，客户端 B 可以成功上线并锁定为 client-b。
	unbindRes := f.request(t, "POST", "/api/tunnels/"+tun.ID+"/unbind", map[string]any{}, nil)
	if unbindRes.StatusCode != 200 {
		t.Fatalf("解除客户端绑定失败：%d", unbindRes.StatusCode)
	}
	afterUnbind, err := f.store.GetTunnel(context.Background(), tun.ID)
	if err != nil || afterUnbind.BoundClientID != "" {
		t.Fatalf("解绑后 bound_client_id 应清空：%+v", afterUnbind)
	}

	startTestTunnelAgent(t, f, tun.ID, TunnelAgentConfig{
		Token:    tok,
		ClientID: "client-b",
		Hostname: "win-host-b",
	})
	boundB, err := f.store.GetTunnel(context.Background(), tun.ID)
	if err != nil || !boundB.Online || boundB.BoundClientID != "client-b" {
		t.Fatalf("解绑后客户端 B 应上线并自动锁定为 client-b：%+v", boundB)
	}
}

func TestTunnelVNCInstallerWildcardAndRemoteInstallGuards(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	agentsDir := t.TempDir()
	f.web.tunnelAgentsDir = agentsDir

	// 1. 通配识别官方命名的 tightvnc-2.8.91-gpl-setup-64bit.msi。
	msiPayload := []byte("fake-tightvnc-2.8.91-64bit-msi")
	if err := os.WriteFile(filepath.Join(agentsDir, "tightvnc-2.8.91-gpl-setup-64bit.msi"), msiPayload, 0644); err != nil {
		t.Fatal(err)
	}
	foundPath, foundName, ok := f.web.findTunnelVNCInstaller("amd64")
	if !ok || foundName != "tightvnc-2.8.91-gpl-setup-64bit.msi" || !strings.HasSuffix(foundPath, foundName) {
		t.Fatalf("未通配识别 TightVNC MSI：ok=%v name=%q path=%q", ok, foundName, foundPath)
	}

	// 2. Linux 通道调用 /install-vnc 应返回 400。
	linuxTun, _ := createTestTunnel(t, f, "Linux 通道")
	res := f.request(t, "POST", "/api/tunnels/"+linuxTun.ID+"/install-vnc", map[string]any{}, nil)
	if res.StatusCode != 400 {
		t.Fatalf("Linux 通道远程安装 VNC 期望 400，实际 %d", res.StatusCode)
	}

	// 3. 离线 Windows 通道调用 /install-vnc 应返回 409。
	winCreateRes := f.request(t, "POST", "/api/tunnels", map[string]any{
		"name":    "Windows 离线通道",
		"os_type": "windows",
	}, nil)
	if winCreateRes.StatusCode != 200 {
		t.Fatalf("创建 Windows 通道失败：%d", winCreateRes.StatusCode)
	}
	var winCreated struct {
		Item Tunnel `json:"item"`
	}
	if err := json.NewDecoder(winCreateRes.Body).Decode(&winCreated); err != nil {
		t.Fatal(err)
	}
	winCreateRes.Body.Close()

	offlineRes := f.request(t, "POST", "/api/tunnels/"+winCreated.Item.ID+"/install-vnc", map[string]any{}, nil)
	if offlineRes.StatusCode != 409 {
		t.Fatalf("离线 Windows 通道远程安装 VNC 期望 409，实际 %d", offlineRes.StatusCode)
	}

	// 4. 脚本生成与 SFTP Windows 路径转换辅助函数校验。
	if drive := extractSFTPWindowsDrive("/c:/Windows/system32"); drive != "C" {
		t.Fatalf("extractSFTPWindowsDrive 异常：%q", drive)
	}
	if winPath := sftpPathToWindowsPath("/C:/Windows/Temp/test.msi"); winPath != `C:\Windows\Temp\test.msi` {
		t.Fatalf("sftpPathToWindowsPath 异常：%q", winPath)
	}
	ps := buildRemoteInstallTightVNCScript(`C:\Windows\Temp\test.msi`, "abcdef", 5900, "")
	for _, want := range []string{"VALUE_OF_LOOPBACKONLY=1", "VALUE_OF_ALLOWLOOPBACK=1", "VALUE_OF_USEVNCAUTHENTICATION=0", "tvnserver"} {
		if !strings.Contains(ps, want) {
			t.Fatalf("远程安装 PowerShell 脚本缺少 %q", want)
		}
	}
	if encoded := encodePowerShellUTF16LE("Write-Output 'ok'"); encoded == "" {
		t.Fatal("encodePowerShellUTF16LE 不应为空")
	}
}
