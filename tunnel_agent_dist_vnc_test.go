package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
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

	// A. 未启用 EnableVNC 时，拒绝访问 agent.internal:5900，且上报 VNCInstalled=false。
	tunDisabled, tokDisabled := createTestTunnel(t, f, "未启用 VNC 通道")
	startTestTunnelAgent(t, f, tunDisabled.ID, TunnelAgentConfig{
		Token:     tokDisabled,
		EnableVNC: false,
	})
	if _, err := f.store.dialTunnelTCP(context.Background(), tunDisabled.ID, "agent.internal:5900"); err == nil {
		t.Fatal("未启用 EnableVNC 时应拒绝连接 agent.internal:5900")
	}
	gotDisabled, err := f.store.GetTunnel(context.Background(), tunDisabled.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotDisabled.VNCInstalled == nil || *gotDisabled.VNCInstalled {
		t.Fatalf("未安装/未启用 VNC 时应上报 VNCInstalled=false，实际=%v", gotDisabled.VNCInstalled)
	}

	// B. 启用 EnableVNC 后，agent.internal:5900 转发至本机回环自定义端口（模拟 RFB 握手），且上报 VNCInstalled=true。
	vncListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer vncListener.Close()
	_, portText, _ := net.SplitHostPort(vncListener.Addr().String())
	vncPort, _ := strconv.Atoi(portText)

	go func() {
		for {
			conn, err := vncListener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_, _ = io.WriteString(c, "RFB 003.008\n")
				buf := make([]byte, 12)
				if _, err := io.ReadFull(c, buf); err == nil {
					_, _ = c.Write(buf)
				}
			}(conn)
		}
	}()

	tunVNC, tokVNC := createTestTunnel(t, f, "启用 VNC 通道")
	startTestTunnelAgent(t, f, tunVNC.ID, TunnelAgentConfig{
		Token:     tokVNC,
		EnableVNC: true,
		VNCPort:   vncPort,
	})
	gotVNC, err := f.store.GetTunnel(context.Background(), tunVNC.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotVNC.VNCInstalled == nil || !*gotVNC.VNCInstalled {
		t.Fatalf("本机 VNC 已监听时应上报 VNCInstalled=true，实际=%v", gotVNC.VNCInstalled)
	}
	opts, err := f.store.ListTunnelOptions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	foundDisabledOpt, foundEnabledOpt := false, false
	for _, opt := range opts {
		if opt.ID == tunDisabled.ID && opt.VNCInstalled != nil && !*opt.VNCInstalled {
			foundDisabledOpt = true
		}
		if opt.ID == tunVNC.ID && opt.VNCInstalled != nil && *opt.VNCInstalled {
			foundEnabledOpt = true
		}
	}
	if !foundDisabledOpt || !foundEnabledOpt {
		t.Fatalf("ListTunnelOptions 应正确携带 VNCInstalled 状态：%+v", opts)
	}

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

func decodePowerShellUTF16LEForTest(t *testing.T, encoded string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		t.Fatalf("base64 解码失败：%v", err)
	}
	if len(raw)%2 != 0 {
		t.Fatalf("UTF-16LE 字节长度非偶数：%d", len(raw))
	}
	u16 := make([]uint16, len(raw)/2)
	for i := 0; i < len(u16); i++ {
		u16[i] = binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
	}
	return string(utf16.Decode(u16))
}

func TestWindowsTunnelUninstallScriptAndCleanupGeneration(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	_, tok := createTestTunnel(t, f, "Win 卸载脚本测试通道")
	reqPS, _ := http.NewRequest("GET", f.http.URL+"/api/public/tunnels/install.ps1", nil)
	reqPS.Header.Set("Authorization", "Bearer "+tok)
	resPS, err := http.DefaultClient.Do(reqPS)
	if err != nil {
		t.Fatal(err)
	}
	psBytes, _ := io.ReadAll(resPS.Body)
	resPS.Body.Close()
	psText := string(psBytes)

	for _, mustHave := range []string{
		"function Invoke-NativeTool",
		`reset= 0 actions= ""`,
		"ssh-gateway-tunnel",
		"taskkill.exe",
		"/F /IM ssh-ai-agent.exe",
		"foreach ($f in @($BinPath, $HostKeyFile, $EnvFile",
		"foreach ($f in @($binPath, $hostKeyFile, $envFile",
		"$s.Dispose()",
		"$script:ExitingForUninstall = $true",
		"[System.Windows.Forms.Application]::Exit()",
		"[switch]$UninstallVNC",
		"[switch]$KeepVNC",
		"param([switch]$KeepVNC)",
		"if (-not $KeepVNC)",
		"YesNoCancel",
	} {
		if !strings.Contains(psText, mustHave) {
			t.Fatalf("install.ps1 缺少关键卸载清理逻辑 %q", mustHave)
		}
	}
	if strings.Contains(psText, "/F /T /IM ssh-ai-agent.exe") {
		t.Fatal("不应使用 /F /T /IM ssh-ai-agent.exe 以免在子进程卸载场景下误杀卸载器自身")
	}

	cleanupPS := BuildWindowsTunnelCleanupPowerShell("ssh-ai-agent", `C:\ProgramData\SSHGatewayTunnel`, `C:\ProgramData\SSHGatewayTunnel\ssh-ai-agent.exe`, 4321)
	for _, mustHave := range []string{
		"$waitPid = 4321",
		`reset= 0 actions= ""`,
		"Wait-Process -Id $waitPid",
		"/F /IM ssh-ai-agent.exe",
		"ssh-gateway-tunnel",
		"SSHGatewayTunnel",
		"$removeVnc = $true",
		"if ($removeVnc)",
		"tvnserver",
	} {
		if !strings.Contains(cleanupPS, mustHave) {
			t.Fatalf("BuildWindowsTunnelCleanupPowerShell 缺少 %q", mustHave)
		}
	}
	cleanupPSKeepVNC := BuildWindowsTunnelCleanupPowerShellWithOptions("ssh-ai-agent", `C:\ProgramData\SSHGatewayTunnel`, `C:\ProgramData\SSHGatewayTunnel\ssh-ai-agent.exe`, 4321, false)
	if !strings.Contains(cleanupPSKeepVNC, "$removeVnc = $false") || !strings.Contains(cleanupPSKeepVNC, "if ($removeVnc)") {
		t.Fatal("保留 VNC 模式下 BuildWindowsTunnelCleanupPowerShellWithOptions 应设置 $removeVnc = $false 并跳过 tvnserver 卸载块")
	}

	batch := BuildWindowsTunnelCleanupBatch("ssh-ai-agent", "", `C:\Users\demo\Downloads\ssh-ai-agent.exe`, 4321)
	if !strings.Contains(batch, "\r\n") {
		t.Fatal("Windows .cmd 批处理必须使用 CRLF 换行")
	}
	for _, mustHave := range []string{
		`set "EXE=C:\Users\demo\Downloads\ssh-ai-agent.exe"`,
		`set "WAIT_PID=4321"`,
		`sc.exe failure "%%~S" reset= 0 actions= ""`,
		`taskkill.exe /F /IM ssh-ai-agent.exe`,
		`tvnserver`,
		`PATHS_FILE`,
		`del /f /q "%~f0"`,
	} {
		if !strings.Contains(batch, mustHave) {
			t.Fatalf("BuildWindowsTunnelCleanupBatch 缺少 %q", mustHave)
		}
	}
	batchKeepVNC := BuildWindowsTunnelCleanupBatchWithOptions("ssh-ai-agent", "", `C:\Users\demo\Downloads\ssh-ai-agent.exe`, 4321, false)
	if strings.Contains(batchKeepVNC, "tvnserver") {
		t.Fatal("保留 VNC 模式下 BuildWindowsTunnelCleanupBatchWithOptions 不应卸载 tvnserver")
	}

	extractCompactEncoded := func(cmd string) string {
		_, after, ok := strings.Cut(cmd, "-EncodedCommand ")
		if !ok {
			t.Fatalf("未找到 -EncodedCommand：%q", cmd)
		}
		return strings.TrimSuffix(after, `'"`)
	}
	compactRemoveVNC := buildCompactInlineWindowsUninstallCmd(true)
	if len(compactRemoveVNC) >= 4000 {
		t.Fatalf("内联兜底命令长度过长（必须远低于 Windows cmd.exe 8191 上限）：len=%d", len(compactRemoveVNC))
	}
	if !strings.Contains(decodePowerShellUTF16LEForTest(t, extractCompactEncoded(compactRemoveVNC)), "tvnserver") {
		t.Fatal("buildCompactInlineWindowsUninstallCmd(true) 解码后应包含 tvnserver 清理逻辑")
	}
	compactKeepVNC := buildCompactInlineWindowsUninstallCmd(false)
	if len(compactKeepVNC) >= 4000 {
		t.Fatalf("保留 VNC 内联兜底命令长度过长：len=%d", len(compactKeepVNC))
	}
	if strings.Contains(decodePowerShellUTF16LEForTest(t, extractCompactEncoded(compactKeepVNC)), "tvnserver") {
		t.Fatal("buildCompactInlineWindowsUninstallCmd(false) 解码后不应包含 tvnserver 清理逻辑")
	}
}

func TestUninstallTunnelAgentRequiredBeforeDeletingRecord(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	createRes := f.request(t, "POST", "/api/tunnels", map[string]any{
		"name":    "Win 先删进程再删记录通道",
		"os_type": "windows",
	}, nil)
	if createRes.StatusCode != 200 {
		t.Fatalf("创建通道失败：%d", createRes.StatusCode)
	}
	var created struct {
		Item  Tunnel `json:"item"`
		Token string `json:"token"`
	}
	if err := json.NewDecoder(createRes.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	createRes.Body.Close()

	if err := f.store.SetTunnelVNCPassword(context.Background(), created.Item.ID, "VncKeep1"); err != nil {
		t.Fatalf("预设托管 VNC 密码失败：%v", err)
	}

	var uninstallCount atomic.Int32
	var gotUninstallVNC atomic.Bool
	gotUninstallVNC.Store(true)
	agentCtx, agentCancel := context.WithCancel(context.Background())
	defer agentCancel()
	agentDone := make(chan error, 1)
	go func() {
		agentDone <- RunTunnelAgent(agentCtx, TunnelAgentConfig{
			ServerURL:    f.http.URL,
			Token:        created.Token,
			ReconnectMin: 50 * time.Millisecond,
			ReconnectMax: 150 * time.Millisecond,
			OnUninstallWithOptions: func(opts TunnelAgentUninstallOptions) {
				gotUninstallVNC.Store(opts.UninstallVNC)
				uninstallCount.Add(1)
			},
		})
	}()

	// 等待通道上线。
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if f.store.tunnelHub().get(created.Item.ID) != nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if f.store.tunnelHub().get(created.Item.ID) == nil {
		t.Fatal("通道未在预期时间内上线")
	}

	// 1. 客户端仍在线时（即使没有任何关联机器），直接 DELETE 整条通道记录必须返回 409 拒绝删除。
	onlineDelRes := f.request(t, "DELETE", "/api/tunnels/"+created.Item.ID, nil, nil)
	onlineDelBytes, _ := io.ReadAll(onlineDelRes.Body)
	onlineDelRes.Body.Close()
	if onlineDelRes.StatusCode != 409 || !strings.Contains(string(onlineDelBytes), "删除运行进程") {
		t.Fatalf("客户端在线时直接删除通道期望 409 并提示先删除运行进程，实际 status=%d body=%s", onlineDelRes.StatusCode, string(onlineDelBytes))
	}
	if uninstallCount.Load() != 0 {
		t.Fatalf("409 拦截时不应触发 OnUninstall，实际=%d", uninstallCount.Load())
	}

	// 2. 执行 POST /api/tunnels/{id}/uninstall-agent 并指定 uninstall_vnc=false（仅删除通道进程、保留 VNC）。
	uninstRes := f.request(t, "POST", "/api/tunnels/"+created.Item.ID+"/uninstall-agent", map[string]any{
		"uninstall_vnc": false,
	}, nil)
	if uninstRes.StatusCode != 200 {
		raw, _ := io.ReadAll(uninstRes.Body)
		uninstRes.Body.Close()
		t.Fatalf("删除运行进程接口返回失败：%d %s", uninstRes.StatusCode, string(raw))
	}
	var uninstBody tunnelUninstallAgentResponse
	if err := json.NewDecoder(uninstRes.Body).Decode(&uninstBody); err != nil {
		t.Fatal(err)
	}
	uninstRes.Body.Close()
	if !uninstBody.OK || !uninstBody.Offline || uninstBody.Method != "protocol" || uninstBody.Item.Online {
		t.Fatalf("删除运行进程返回状态不符合预期：%+v", uninstBody)
	}
	if uninstBody.UninstallVNC {
		t.Fatalf("指定 uninstall_vnc=false 时响应 UninstallVNC 应为 false：%+v", uninstBody)
	}
	if !uninstBody.Item.HasVNCPassword {
		t.Fatalf("保留 VNC 时不应清空托管 VNC 密码记录：%+v", uninstBody.Item)
	}

	select {
	case err := <-agentDone:
		if err != nil {
			t.Fatalf("RunTunnelAgent 自卸载退出应返回 nil，实际：%v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("执行删除运行进程后 RunTunnelAgent 未在预期时间内自动退出")
	}
	if uninstallCount.Load() != 1 {
		t.Fatalf("期望 OnUninstallWithOptions 触发 1 次，实际=%d", uninstallCount.Load())
	}
	if gotUninstallVNC.Load() {
		t.Fatal("期望客户端收到 UninstallVNC=false")
	}

	// 3. 已下线后再次调用 uninstall-agent 应返回 409 提示可直接删除通道记录。
	if res := f.request(t, "POST", "/api/tunnels/"+created.Item.ID+"/uninstall-agent", map[string]any{}, nil); res.StatusCode != 409 {
		t.Fatalf("离线通道调用 uninstall-agent 期望 409，实际 %d", res.StatusCode)
	}

	// 4. 客户端确认未连上后，DELETE 整条通道记录成功返回 200。
	if res := f.request(t, "DELETE", "/api/tunnels/"+created.Item.ID, nil, nil); res.StatusCode != 200 {
		t.Fatalf("客户端下线后删除整条通道记录期望 200，实际 %d", res.StatusCode)
	}
}

func TestUninstallLegacyWindowsTunnelAgentSSHFallback(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	createRes := f.request(t, "POST", "/api/tunnels", map[string]any{
		"name":    "旧版 Win 通道兼容删进程",
		"os_type": "windows",
	}, nil)
	if createRes.StatusCode != 200 {
		t.Fatalf("创建通道失败：%d", createRes.StatusCode)
	}
	var created struct {
		Item  Tunnel `json:"item"`
		Token string `json:"token"`
	}
	if err := json.NewDecoder(createRes.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	createRes.Body.Close()

	if err := f.store.SetTunnelVNCPassword(context.Background(), created.Item.ID, "VncDrop1"); err != nil {
		t.Fatalf("预设托管 VNC 密码失败：%v", err)
	}

	cmdLogFile := filepath.Join(t.TempDir(), "legacy-exec.txt")
	execSignal := make(chan struct{}, 1)
	fakeShell := filepath.Join(t.TempDir(), "capture-shell.sh")
	shellBody := "#!/bin/sh\nprintf '%s' \"$2\" > " + cmdLogFile + "\necho scheduled\n"
	if err := os.WriteFile(fakeShell, []byte(shellBody), 0755); err != nil {
		t.Fatal(err)
	}

	signer, err := generateEphemeralTunnelSigner()
	if err != nil {
		t.Fatal(err)
	}
	sshRuntime, err := newAgentSSHRuntime(TunnelAgentConfig{
		Token:     created.Token,
		EnableSSH: true,
		SSHShell:  fakeShell,
	}, signer, nil)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	wsURL, err := normalizeTunnelWebSocketURL(f.http.URL)
	if err != nil {
		t.Fatal(err)
	}
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+created.Token)
	headers.Set("X-Tunnel-Client-ID", "legacy-win-client-01")
	headers.Set("X-Tunnel-OS", "windows")
	headers.Set("X-Tunnel-Arch", "amd64")

	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatalf("模拟旧版客户端连接失败：%v", err)
	}
	defer ws.CloseNow()

	rawConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	srvCfg := &ssh.ServerConfig{NoClientAuth: true}
	srvCfg.AddHostKey(signer)
	sshConn, chans, reqs, err := ssh.NewServerConn(rawConn, srvCfg)
	if err != nil {
		t.Fatalf("模拟旧版客户端握手失败：%v", err)
	}
	defer sshConn.Close()

	// 模拟旧版 ssh-ai-agent.exe：仅认识 keepalive，对 uninstall-v3@ssh-gateway 返回 false。
	go func() {
		for req := range reqs {
			if req.Type == tunnelKeepaliveRequest {
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
				continue
			}
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}()
	go func() {
		for incoming := range chans {
			if incoming.ChannelType() != "direct-tcpip" {
				_ = incoming.Reject(ssh.Prohibited, "unsupported")
				continue
			}
			ch, chReqs, acceptErr := incoming.Accept()
			if acceptErr != nil {
				continue
			}
			go ssh.DiscardRequests(chReqs)
			go func(c ssh.Channel) {
				serveAgentSSHChannel(ctx, c, "gateway", sshRuntime)
				select {
				case execSignal <- struct{}{}:
				default:
				}
			}(ch)
		}
	}()
	// 模拟批处理脚本在 250ms 后结束旧版 ssh-ai-agent.exe 进程断开隧道连接。
	go func() {
		select {
		case <-ctx.Done():
		case <-execSignal:
			time.Sleep(250 * time.Millisecond)
			_ = sshConn.Close()
			_ = ws.CloseNow()
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if f.store.tunnelHub().get(created.Item.ID) != nil {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if f.store.tunnelHub().get(created.Item.ID) == nil {
		t.Fatal("模拟旧版通道未上线")
	}

	// 在线时直接删除记录应被 409 拦截。
	if res := f.request(t, "DELETE", "/api/tunnels/"+created.Item.ID, nil, nil); res.StatusCode != 409 {
		t.Fatalf("旧版客户端在线时直接删除通道期望 409，实际 %d", res.StatusCode)
	}

	// 调用「删除运行进程」接口（默认同时卸载 VNC）：通过 SFTP 投递批处理并在客户端断开后返回 offline=true 且清空托管 VNC 密码。
	uninstRes := f.request(t, "POST", "/api/tunnels/"+created.Item.ID+"/uninstall-agent", map[string]any{}, nil)
	if uninstRes.StatusCode != 200 {
		raw, _ := io.ReadAll(uninstRes.Body)
		uninstRes.Body.Close()
		t.Fatalf("旧版客户端删除运行进程失败：%d %s", uninstRes.StatusCode, string(raw))
	}
	var uninstBody tunnelUninstallAgentResponse
	if err := json.NewDecoder(uninstRes.Body).Decode(&uninstBody); err != nil {
		t.Fatal(err)
	}
	uninstRes.Body.Close()
	if !uninstBody.OK || !uninstBody.Offline || uninstBody.Method != "ssh_batch" || !uninstBody.UninstallVNC {
		t.Fatalf("旧版客户端删除运行进程响应异常：%+v", uninstBody)
	}
	if uninstBody.Item.HasVNCPassword {
		t.Fatalf("同时卸载 VNC 时应清空托管 VNC 密码记录：%+v", uninstBody.Item)
	}

	loggedBytes, err := os.ReadFile(cmdLogFile)
	if err != nil {
		t.Fatalf("未捕获到内置 SSH 投递的卸载命令：%v", err)
	}
	loggedCmd := string(loggedBytes)
	if len(loggedCmd) >= 2000 {
		t.Fatalf("远程卸载启动命令过长（len=%d），可能触发 Windows cmd.exe 长度限制", len(loggedCmd))
	}
	const fallbackMarker = ` || start "" /min cmd.exe /d /c "`
	markerIdx := strings.Index(loggedCmd, fallbackMarker)
	if markerIdx < 0 || !strings.HasSuffix(loggedCmd, `"`) {
		t.Fatalf("未检测到 SFTP 批处理启动回退片段：%q", loggedCmd)
	}
	uploadedBatchPath := loggedCmd[markerIdx+len(fallbackMarker) : len(loggedCmd)-1]
	t.Cleanup(func() { _ = os.Remove(uploadedBatchPath) })

	encodedPart := strings.TrimPrefix(loggedCmd[:markerIdx], "powershell.exe -NoProfile -NonInteractive -ExecutionPolicy Bypass -WindowStyle Hidden -EncodedCommand ")
	launcherPS := decodePowerShellUTF16LEForTest(t, encodedPart)
	if !strings.Contains(launcherPS, "Win32_Process") || !strings.Contains(launcherPS, "Start-Process -FilePath 'cmd.exe'") {
		t.Fatalf("脱钩启动器脚本内容异常：%q", launcherPS)
	}

	batchBytes, err := os.ReadFile(uploadedBatchPath)
	if err != nil {
		t.Fatalf("未读取到通过 SFTP 上传的 .cmd 卸载脚本（%s）：%v", uploadedBatchPath, err)
	}
	batchText := string(batchBytes)
	for _, want := range []string{
		`sc.exe failure "%%~S" reset= 0 actions= ""`,
		`taskkill.exe /F /IM ssh-ai-agent.exe`,
		`tvnserver`,
		`PATHS_FILE`,
		`del /f /q "%~f0"`,
	} {
		if !strings.Contains(batchText, want) {
			t.Fatalf("SFTP 上传的 .cmd 清理脚本缺少 %q", want)
		}
	}
	_ = os.Remove(uploadedBatchPath)

	// 客户端进程下线未连上后，现在允许删除整条通道记录。
	if res := f.request(t, "DELETE", "/api/tunnels/"+created.Item.ID, nil, nil); res.StatusCode != 200 {
		t.Fatalf("旧版客户端下线后删除整条记录失败：%d", res.StatusCode)
	}
}
