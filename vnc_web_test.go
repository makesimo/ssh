package gateway

import (
	"context"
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
