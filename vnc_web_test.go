package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestVNCWebSocketProxyViaTunnelAndRevocation(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// 启动模拟本机回环 VNC 服务（输出 RFB 握手并回显后续数据）。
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
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()

	tun, tok := createTestTunnel(t, f, "VNC 代理通道")
	startTestTunnelAgent(t, f, tun.ID, TunnelAgentConfig{
		Token:     tok,
		EnableSSH: true,
		EnableVNC: true,
		VNCPort:   vncPort,
		SSHShell:  "/bin/sh",
	})

	// 1. 先创建未启用 VNC 的目标，验证返回 400。
	targetInput := PutInput{
		Target: Target{
			ID:             "win-vnc-1",
			Name:           "Windows 桌面节点",
			TunnelID:       tun.ID,
			Host:           TunnelAgentSSHHost,
			Port:           TunnelAgentSSHPort,
			User:           "ops",
			AuthType:       "password",
			RelayUser:      "relay-win-vnc-1",
			AllowedSources: []string{"127.0.0.1"},
			SourceMode:     "private",
			Enabled:        true,
			VNCEnabled:     false,
		},
		TargetPassword: tok,
		RelayPassword:  "relay-vnc-pass-1234",
	}
	if res := f.request(t, "POST", "/api/targets", targetInput, nil); res.StatusCode != 200 {
		t.Fatalf("创建目标失败：%d", res.StatusCode)
	}
	if res := f.request(t, "GET", "/api/targets/win-vnc-1/vnc", nil, nil); res.StatusCode != 400 {
		t.Fatalf("未启用 VNC 应返回 400，实际 %d", res.StatusCode)
	}

	// 2. 启用 VNC 并保存。
	savedTarget, err := f.store.Get(context.Background(), "win-vnc-1")
	if err != nil {
		t.Fatal(err)
	}
	targetInput.Revision = savedTarget.Revision
	targetInput.VNCEnabled = true
	if res := f.request(t, "PUT", "/api/targets/win-vnc-1", targetInput, nil); res.StatusCode != 200 {
		t.Fatalf("开启 VNC 失败：%d", res.StatusCode)
	}

	// 3. 未登录请求返回 401。
	unauthResp, err := http.Get(f.http.URL + "/api/targets/win-vnc-1/vnc")
	if err != nil {
		t.Fatal(err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != 401 {
		t.Fatalf("未登录访问 VNC 应返回 401，实际 %d", unauthResp.StatusCode)
	}

	// 4. 鉴权后建立 WebSocket 连接（binary 子协议），验证 RFB 握手与双向透传。
	wsURL := "ws" + strings.TrimPrefix(f.http.URL, "http") + "/api/targets/win-vnc-1/vnc"
	headers := http.Header{}
	headers.Set("Origin", f.http.URL)
	headers.Set("Cookie", f.cookie.String())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader:   headers,
		Subprotocols: []string{"binary"},
	})
	if err != nil {
		t.Fatalf("连接 VNC WebSocket 失败：%v (resp=%v)", err, resp)
	}
	defer ws.CloseNow()

	wsConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	banner := make([]byte, 12)
	if _, err := io.ReadFull(wsConn, banner); err != nil {
		t.Fatalf("读取 VNC RFB Banner 失败：%v", err)
	}
	if string(banner) != "RFB 003.008\n" {
		t.Fatalf("RFB Banner 不匹配：%q", string(banner))
	}
	if _, err := io.WriteString(wsConn, "RFB 003.008\n"); err != nil {
		t.Fatalf("写入 RFB 握手失败：%v", err)
	}
	echo := make([]byte, 12)
	if _, err := io.ReadFull(wsConn, echo); err != nil || string(echo) != "RFB 003.008\n" {
		t.Fatalf("VNC WebSocket 双向转发异常：err=%v got=%q", err, string(echo))
	}

	// 5. 实时撤销：关闭该目标的 VNC 开关，已连接的 WebSocket 应在 3 秒内被服务端主动断开。
	curTarget, err := f.store.Get(context.Background(), "win-vnc-1")
	if err != nil {
		t.Fatal(err)
	}
	targetInput.Revision = curTarget.Revision
	targetInput.VNCEnabled = false
	if res := f.request(t, "PUT", "/api/targets/win-vnc-1", targetInput, nil); res.StatusCode != 200 {
		t.Fatalf("关闭 VNC 失败：%d", res.StatusCode)
	}

	readDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		_, rErr := wsConn.Read(buf)
		readDone <- rErr
	}()
	select {
	case rErr := <-readDone:
		if rErr == nil {
			t.Fatal("撤销 VNC 后连接应被断开")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("关闭 VNC 后已有 WebSocket 连接未在预期时间内断开")
	}
}

func TestTunnelDirectVNCWebSocketAndRevocation(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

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
				_, _ = io.Copy(c, c)
			}(conn)
		}
	}()

	tun, tok := createTestTunnel(t, f, "Win 直连 VNC 通道")

	// 1. 通道离线时，GET /api/tunnels/{id} 可查询，但 /vnc 应返回 400。
	if res := f.request(t, "GET", "/api/tunnels/"+tun.ID, nil, nil); res.StatusCode != 200 {
		t.Fatalf("查询通道详情失败：%d", res.StatusCode)
	}
	if res := f.request(t, "GET", "/api/tunnels/"+tun.ID+"/vnc", nil, nil); res.StatusCode != 400 {
		t.Fatalf("离线通道访问 VNC 应返回 400，实际 %d", res.StatusCode)
	}

	// 2. 启动通道 Agent，建立直连 VNC WebSocket 并校验 RFB 握手与双向转发。
	startTestTunnelAgent(t, f, tun.ID, TunnelAgentConfig{
		Token:     tok,
		EnableSSH: true,
		EnableVNC: true,
		VNCPort:   vncPort,
		SSHShell:  "/bin/sh",
	})

	wsURL := "ws" + strings.TrimPrefix(f.http.URL, "http") + "/api/tunnels/" + tun.ID + "/vnc"
	headers := http.Header{}
	headers.Set("Origin", f.http.URL)
	headers.Set("Cookie", f.cookie.String())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader:   headers,
		Subprotocols: []string{"binary"},
	})
	if err != nil {
		t.Fatalf("连接通道 VNC WebSocket 失败：%v (resp=%v)", err, resp)
	}
	defer ws.CloseNow()

	wsConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	banner := make([]byte, 12)
	if _, err := io.ReadFull(wsConn, banner); err != nil || string(banner) != "RFB 003.008\n" {
		t.Fatalf("读取通道 VNC RFB Banner 失败：err=%v got=%q", err, string(banner))
	}
	if _, err := io.WriteString(wsConn, "RFB 003.008\n"); err != nil {
		t.Fatalf("写入 RFB 握手失败：%v", err)
	}
	echo := make([]byte, 12)
	if _, err := io.ReadFull(wsConn, echo); err != nil || string(echo) != "RFB 003.008\n" {
		t.Fatalf("通道 VNC WebSocket 双向转发异常：err=%v got=%q", err, string(echo))
	}

	// 3. 停用通道后，已连接的 VNC WebSocket 应在预期时间内断开。
	cur, err := f.store.GetTunnel(context.Background(), tun.ID)
	if err != nil {
		t.Fatal(err)
	}
	disabled := false
	if res := f.request(t, "PUT", "/api/tunnels/"+tun.ID, TunnelInput{
		Name:     cur.Name,
		Remark:   cur.Remark,
		OSType:   cur.OSType,
		Enabled:  &disabled,
		Revision: cur.Revision,
	}, nil); res.StatusCode != 200 {
		t.Fatalf("停用通道失败：%d", res.StatusCode)
	}

	readDone := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		_, rErr := wsConn.Read(buf)
		readDone <- rErr
	}()
	select {
	case rErr := <-readDone:
		if rErr == nil {
			t.Fatal("停用通道后 VNC 连接应被断开")
		}
	case <-time.After(4 * time.Second):
		t.Fatal("停用通道后 VNC WebSocket 未在预期时间内断开")
	}
}

func TestVNCSavedPasswordAutoAuthProxy(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	const secret = "vnc-auto"
	challenge := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	expectedResp, err := vncEncryptChallenge(challenge, secret)
	if err != nil {
		t.Fatal(err)
	}

	// 启动模拟需要 VNCAuth 密码认证的 VNC 服务端。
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
				var ver [12]byte
				if _, err := io.ReadFull(c, ver[:]); err != nil {
					return
				}
				_, _ = c.Write([]byte{1, rfbSecVNCAuth})
				var sec [1]byte
				if _, err := io.ReadFull(c, sec[:]); err != nil || sec[0] != rfbSecVNCAuth {
					return
				}
				_, _ = c.Write(challenge)
				var resp [16]byte
				if _, err := io.ReadFull(c, resp[:]); err != nil {
					return
				}
				if string(resp[:]) != string(expectedResp) {
					_, _ = c.Write([]byte{0, 0, 0, 1})
					return
				}
				_, _ = c.Write([]byte{0, 0, 0, 0})
				// 认证完成后，读取 ClientInit(1B) 并返回 "OK!" 验证直通阶段。
				var clientInit [1]byte
				if _, err := io.ReadFull(c, clientInit[:]); err != nil {
					return
				}
				_, _ = io.WriteString(c, "OK!")
			}(conn)
		}
	}()

	tun, tok := createTestTunnel(t, f, "托管密码 VNC 通道")
	startTestTunnelAgent(t, f, tun.ID, TunnelAgentConfig{
		Token:     tok,
		EnableSSH: true,
		EnableVNC: true,
		VNCPort:   vncPort,
		SSHShell:  "/bin/sh",
	})

	targetInput := PutInput{
		Target: Target{
			ID:             "win-vnc-auto",
			Name:           "Windows 自动认证节点",
			TunnelID:       tun.ID,
			Host:           TunnelAgentSSHHost,
			Port:           TunnelAgentSSHPort,
			User:           "ops",
			AuthType:       "password",
			RelayUser:      "relay-win-vnc-auto",
			AllowedSources: []string{"127.0.0.1"},
			SourceMode:     "private",
			Enabled:        true,
			VNCEnabled:     true,
		},
		TargetPassword: tok,
		RelayPassword:  "relay-vnc-auto-1234",
		VNCPassword:    secret,
	}
	if res := f.request(t, "POST", "/api/targets", targetInput, nil); res.StatusCode != 200 {
		t.Fatalf("创建目标失败：%d", res.StatusCode)
	}

	wsURL := "ws" + strings.TrimPrefix(f.http.URL, "http") + "/api/targets/win-vnc-auto/vnc"
	headers := http.Header{}
	headers.Set("Origin", f.http.URL)
	headers.Set("Cookie", f.cookie.String())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader:   headers,
		Subprotocols: []string{"binary"},
	})
	if err != nil {
		t.Fatalf("连接 VNC WebSocket 失败：%v (resp=%v)", err, resp)
	}
	defer ws.CloseNow()

	wsConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	// 浏览器侧只看到 SecurityType=None（无密码），无需输入密码即可进入 ClientInit！
	banner := make([]byte, 12)
	if _, err := io.ReadFull(wsConn, banner); err != nil || string(banner) != "RFB 003.008\n" {
		t.Fatalf("读取浏览器侧 RFB Banner 失败：err=%v got=%q", err, string(banner))
	}
	if _, err := io.WriteString(wsConn, "RFB 003.008\n"); err != nil {
		t.Fatal(err)
	}
	secList := make([]byte, 2)
	if _, err := io.ReadFull(wsConn, secList); err != nil || secList[0] != 1 || secList[1] != rfbSecNone {
		t.Fatalf("托管密码模式下浏览器侧应收到 SecurityType=None，实际 %v err=%v", secList, err)
	}
	if _, err := wsConn.Write([]byte{rfbSecNone}); err != nil {
		t.Fatal(err)
	}
	secResult := make([]byte, 4)
	if _, err := io.ReadFull(wsConn, secResult); err != nil || string(secResult) != "\x00\x00\x00\x00" {
		t.Fatalf("SecurityResult 应为 0，实际 %v err=%v", secResult, err)
	}
	// 发送 ClientInit，确认后端已透传至目标 VNC 服务。
	if _, err := wsConn.Write([]byte{1}); err != nil {
		t.Fatal(err)
	}
	okBuf := make([]byte, 3)
	if _, err := io.ReadFull(wsConn, okBuf); err != nil || string(okBuf) != "OK!" {
		t.Fatalf("直通阶段应收到 OK!，实际 %q err=%v", string(okBuf), err)
	}
}

func TestBuildRemoteInstallTightVNCScriptRegistryAuth(t *testing.T) {
	noPass := buildRemoteInstallTightVNCScript(`C:\Temp\tightvnc.msi`, "abcdef", 5900, "")
	if !strings.Contains(noPass, `-Name "UseVncAuthentication" -Value 0`) {
		t.Fatalf("无密码安装脚本应强制写入 UseVncAuthentication=0")
	}
	if !strings.Contains(noPass, `-Name "LoopbackOnly" -Value 1`) {
		t.Fatalf("安装脚本应强制写入 LoopbackOnly=1")
	}
	withPass := buildRemoteInstallTightVNCScript(`C:\Temp\tightvnc.msi`, "abcdef", 5900, "secret12")
	if !strings.Contains(withPass, `-Name "UseVncAuthentication" -Value 1`) {
		t.Fatalf("有密码安装脚本应强制写入 UseVncAuthentication=1")
	}
	if !strings.Contains(withPass, `-Name "Password" -Value ([byte[]]@(`) {
		t.Fatalf("有密码安装脚本应写入注册表加密 Password 以兼容已安装 TightVNC")
	}
}

func TestWindowsInstallScriptAutoGeneratesAndAutoAuthsTunnelVNC(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	tun, tok := createTestTunnel(t, f, "自动托管 VNC 密码通道")

	// 1. 下载 install.ps1 自动生成并注入 8 位托管 VNC 密码，且重复下载保持一致。
	req1, err := http.NewRequest("GET", f.http.URL+"/api/public/tunnels/install.ps1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req1.Header.Set("Authorization", "Bearer "+tok)
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	scriptBytes, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	if resp1.StatusCode != 200 {
		t.Fatalf("下载 install.ps1 失败：%d", resp1.StatusCode)
	}
	managedPwd, err := f.store.TunnelVNCPassword(context.Background(), tun.ID)
	if err != nil || len(managedPwd) != 8 {
		t.Fatalf("应自动生成 8 位托管 VNC 密码：pwd=%q err=%v", managedPwd, err)
	}
	if !strings.Contains(string(scriptBytes), `[string]$VNCPassword = '`+managedPwd+`',`) {
		t.Fatalf("install.ps1 未注入托管 VNC 密码")
	}
	scriptText := string(scriptBytes)
	for _, want := range []string{
		"\xef\xbb\xbf",
		`[string]$DisplayName = '自动托管 VNC 密码通道',`,
		"System.Windows.Forms.NotifyIcon",
		"CreateShortcut($DesktopShortcut)",
		"HKLM:\\SOFTWARE\\Microsoft\\Windows\\CurrentVersion\\Run",
		"开启服务",
		"关闭服务",
		"卸载通道服务",
		"安装 VNC",
		"重装 VNC",
		"卸载 VNC",
		"/api/public/tunnels/vnc-password",
	} {
		if !strings.Contains(scriptText, want) {
			t.Fatalf("install.ps1 缺少预期内容：%q", want)
		}
	}

	// 验证通道同步 VNC 密码端点与管理员查看密码端点。
	syncReq, err := http.NewRequest("POST", f.http.URL+"/api/public/tunnels/vnc-password", strings.NewReader(`{"password":"Sync8Pwd"}`))
	if err != nil {
		t.Fatal(err)
	}
	syncReq.Header.Set("Authorization", "Bearer "+tok)
	syncReq.Header.Set("Content-Type", "application/json")
	syncResp, err := http.DefaultClient.Do(syncReq)
	if err != nil {
		t.Fatal(err)
	}
	syncResp.Body.Close()
	if syncResp.StatusCode != 200 {
		t.Fatalf("同步通道 VNC 密码失败：%d", syncResp.StatusCode)
	}

	revealRes := f.request(t, "POST", "/api/tunnels/"+tun.ID+"/reveal-vnc-password", map[string]any{}, nil)
	defer revealRes.Body.Close()
	var revealBody struct {
		Password string `json:"password"`
	}
	_ = json.NewDecoder(revealRes.Body).Decode(&revealBody)
	if revealRes.StatusCode != 200 || revealBody.Password != "Sync8Pwd" {
		t.Fatalf("管理员查看通道 VNC 密码失败：status=%d got=%q", revealRes.StatusCode, revealBody.Password)
	}
	// 恢复回原托管密码，继续后续自动认证测试。
	if err := f.store.SetTunnelVNCPassword(context.Background(), tun.ID, managedPwd); err != nil {
		t.Fatal(err)
	}

	// 2. 启动需要该托管密码的模拟 VNC 服务端，验证 /api/tunnels/{id}/vnc 与绑定该通道的 target 均可免密自动进入。
	challenge := []byte{16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}
	expectedResp, err := vncEncryptChallenge(challenge, managedPwd)
	if err != nil {
		t.Fatal(err)
	}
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
				var ver [12]byte
				if _, err := io.ReadFull(c, ver[:]); err != nil {
					return
				}
				_, _ = c.Write([]byte{1, rfbSecVNCAuth})
				var sec [1]byte
				if _, err := io.ReadFull(c, sec[:]); err != nil || sec[0] != rfbSecVNCAuth {
					return
				}
				_, _ = c.Write(challenge)
				var resp [16]byte
				if _, err := io.ReadFull(c, resp[:]); err != nil {
					return
				}
				if string(resp[:]) != string(expectedResp) {
					_, _ = c.Write([]byte{0, 0, 0, 1})
					return
				}
				_, _ = c.Write([]byte{0, 0, 0, 0})
				var clientInit [1]byte
				if _, err := io.ReadFull(c, clientInit[:]); err != nil {
					return
				}
				_, _ = io.WriteString(c, "OK!")
			}(conn)
		}
	}()

	startTestTunnelAgent(t, f, tun.ID, TunnelAgentConfig{
		Token:     tok,
		EnableSSH: true,
		EnableVNC: true,
		VNCPort:   vncPort,
		SSHShell:  "/bin/sh",
	})

	// 创建一个未单独填写 VNC 密码但绑定了该通道的目标，验证自动继承通道托管密码。
	if res := f.request(t, "POST", "/api/targets", PutInput{
		Target: Target{
			ID:             "win-inherit-vnc",
			Name:           "继承通道 VNC 密码",
			TunnelID:       tun.ID,
			Host:           TunnelAgentSSHHost,
			Port:           TunnelAgentSSHPort,
			User:           "windows",
			AuthType:       "password",
			RelayUser:      "relay-win-inherit-vnc",
			AllowedSources: []string{"127.0.0.1"},
			SourceMode:     "private",
			Enabled:        true,
			VNCEnabled:     true,
		},
		TargetPassword: tok,
		RelayPassword:  "relay-inherit-1234",
	}, nil); res.StatusCode != 200 {
		t.Fatalf("创建目标失败：%d", res.StatusCode)
	}

	verifyAutoAuth := func(path string) {
		t.Helper()
		wsURL := "ws" + strings.TrimPrefix(f.http.URL, "http") + path
		headers := http.Header{}
		headers.Set("Origin", f.http.URL)
		headers.Set("Cookie", f.cookie.String())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
			HTTPHeader:   headers,
			Subprotocols: []string{"binary"},
		})
		if err != nil {
			t.Fatalf("%s 连接失败：%v (resp=%v)", path, err, resp)
		}
		defer ws.CloseNow()

		wsConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
		banner := make([]byte, 12)
		if _, err := io.ReadFull(wsConn, banner); err != nil || string(banner) != "RFB 003.008\n" {
			t.Fatalf("%s Banner 异常：err=%v got=%q", path, err, string(banner))
		}
		_, _ = io.WriteString(wsConn, "RFB 003.008\n")
		secList := make([]byte, 2)
		if _, err := io.ReadFull(wsConn, secList); err != nil || secList[0] != 1 || secList[1] != rfbSecNone {
			t.Fatalf("%s 应免密进入：secList=%v err=%v", path, secList, err)
		}
		_, _ = wsConn.Write([]byte{rfbSecNone})
		secResult := make([]byte, 4)
		if _, err := io.ReadFull(wsConn, secResult); err != nil || string(secResult) != "\x00\x00\x00\x00" {
			t.Fatalf("%s SecurityResult 异常：%v err=%v", path, secResult, err)
		}
		_, _ = wsConn.Write([]byte{1})
		okBuf := make([]byte, 3)
		if _, err := io.ReadFull(wsConn, okBuf); err != nil || string(okBuf) != "OK!" {
			t.Fatalf("%s 直通数据异常：%q err=%v", path, string(okBuf), err)
		}
	}

	verifyAutoAuth("/api/tunnels/" + tun.ID + "/vnc")
	verifyAutoAuth("/api/targets/win-inherit-vnc/vnc")
}

func TestDesktopPublicTunnelListenerAndSuggestedOrigins(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// 1. 验证 PublicTunnelHandler 仅暴露 /api/public/tunnels/*，不暴露管理页面或 /api/targets。
	pubSrv := http.Server{Handler: f.web.PublicTunnelHandler()}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = pubSrv.Serve(ln) }()
	defer pubSrv.Close()
	pubBase := "http://" + ln.Addr().String()

	// 后台管理路由在公开通道监听端口上必须返回 404。
	for _, blocked := range []string{"/", "/api/targets", "/api/me", "/api/tunnels"} {
		resp, err := http.Get(pubBase + blocked)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 404 {
			t.Fatalf("PublicTunnelHandler 不应暴露 %s，实际状态码 %d", blocked, resp.StatusCode)
		}
	}

	// 公开通道端点强制校验 Bearer 令牌：无令牌返回 401，有效令牌返回 200。
	unauth, err := http.Get(pubBase + "/api/public/tunnels/install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	unauth.Body.Close()
	if unauth.StatusCode != 401 {
		t.Fatalf("无令牌访问公开通道端点应返回 401，实际 %d", unauth.StatusCode)
	}

	tun, tok := createTestTunnel(t, f, "桌面端公开通道测试")
	req, err := http.NewRequest("GET", pubBase+"/api/public/tunnels/install.ps1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+tok)
	okResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	okResp.Body.Close()
	if okResp.StatusCode != 200 {
		t.Fatalf("有效令牌访问公开通道端点应返回 200，实际 %d", okResp.StatusCode)
	}

	// 2. 验证 /api/tunnels 返回 suggested_origins 候选地址列表。
	listRes := f.request(t, "GET", "/api/tunnels", nil, nil)
	defer listRes.Body.Close()
	var listBody struct {
		ServerOrigin     string   `json:"server_origin"`
		SuggestedOrigins []string `json:"suggested_origins"`
	}
	if err := json.NewDecoder(listRes.Body).Decode(&listBody); err != nil {
		t.Fatal(err)
	}
	if listBody.ServerOrigin == "" || len(listBody.SuggestedOrigins) == 0 {
		t.Fatalf("期望返回非空的 server_origin 与 suggested_origins，实际 %+v (tun=%s)", listBody, tun.ID)
	}
}
