package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image/gif"
	"image/jpeg"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type recordedRFBEvent struct {
	Kind   string // "pointer" | "key"
	Mask   byte
	X, Y   uint16
	Down   bool
	Keysym uint32
}

type mockRFBServer struct {
	ln       net.Listener
	port     int
	password string
	width    uint16
	height   uint16
	mu       sync.Mutex
	events   []recordedRFBEvent
}

func startMockRFBServer(t *testing.T, width, height uint16, password string) *mockRFBServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	srv := &mockRFBServer{
		ln:       ln,
		port:     port,
		password: password,
		width:    width,
		height:   height,
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go srv.handleConn(c)
		}
	}()
	return srv
}

func (s *mockRFBServer) recordedEvents() []recordedRFBEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]recordedRFBEvent, len(s.events))
	copy(out, s.events)
	return out
}

func (s *mockRFBServer) handleConn(c net.Conn) {
	defer c.Close()
	_, _ = io.WriteString(c, "RFB 003.008\n")
	var clientVer [12]byte
	if _, err := io.ReadFull(c, clientVer[:]); err != nil {
		return
	}

	if s.password == "" {
		_, _ = c.Write([]byte{1, rfbSecNone})
	} else {
		_, _ = c.Write([]byte{1, rfbSecVNCAuth})
	}
	var chosen [1]byte
	if _, err := io.ReadFull(c, chosen[:]); err != nil {
		return
	}
	if s.password != "" {
		if chosen[0] != rfbSecVNCAuth {
			return
		}
		var challenge [16]byte
		_, _ = rand.Read(challenge[:])
		_, _ = c.Write(challenge[:])
		var resp [16]byte
		if _, err := io.ReadFull(c, resp[:]); err != nil {
			return
		}
		expected, err := vncEncryptChallenge(challenge[:], s.password)
		if err != nil || !bytes.Equal(resp[:], expected) {
			var failBuf [4]byte
			binary.BigEndian.PutUint32(failBuf[:], 1)
			_, _ = c.Write(failBuf[:])
			msg := "bad password"
			var lenBuf [4]byte
			binary.BigEndian.PutUint32(lenBuf[:], uint32(len(msg)))
			_, _ = c.Write(lenBuf[:])
			_, _ = io.WriteString(c, msg)
			return
		}
	}
	var okBuf [4]byte
	_, _ = c.Write(okBuf[:])

	var shared [1]byte
	if _, err := io.ReadFull(c, shared[:]); err != nil {
		return
	}

	name := "Mock-Win10-Desktop"
	initMsg := make([]byte, 24+len(name))
	binary.BigEndian.PutUint16(initMsg[0:2], s.width)
	binary.BigEndian.PutUint16(initMsg[2:4], s.height)
	initMsg[4] = 32
	initMsg[5] = 24
	initMsg[7] = 1
	binary.BigEndian.PutUint32(initMsg[20:24], uint32(len(name)))
	copy(initMsg[24:], name)
	_, _ = c.Write(initMsg)

	for {
		var msgType [1]byte
		if _, err := io.ReadFull(c, msgType[:]); err != nil {
			return
		}
		switch msgType[0] {
		case rfbMsgSetPixelFormat:
			var rest [19]byte
			if _, err := io.ReadFull(c, rest[:]); err != nil {
				return
			}
		case rfbMsgSetEncodings:
			var hdr [3]byte
			if _, err := io.ReadFull(c, hdr[:]); err != nil {
				return
			}
			count := int(binary.BigEndian.Uint16(hdr[1:3]))
			if _, err := io.CopyN(io.Discard, c, int64(count*4)); err != nil {
				return
			}
		case rfbMsgFramebufferUpdateRequest:
			var rest [9]byte
			if _, err := io.ReadFull(c, rest[:]); err != nil {
				return
			}
			// 发送一个 1-rect Raw 帧（左半边蓝色，右半边绿色）。
			var hdr [4]byte
			hdr[0] = rfbSrvFramebufferUpdate
			binary.BigEndian.PutUint16(hdr[2:4], 1)
			_, _ = c.Write(hdr[:])
			var rh [12]byte
			binary.BigEndian.PutUint16(rh[4:6], s.width)
			binary.BigEndian.PutUint16(rh[6:8], s.height)
			_, _ = c.Write(rh[:])
			pixels := make([]byte, int(s.width)*int(s.height)*4)
			for y := 0; y < int(s.height); y++ {
				for x := 0; x < int(s.width); x++ {
					off := (y*int(s.width) + x) * 4
					if x < int(s.width)/2 {
						pixels[off+2] = 240 // blue
					} else {
						pixels[off+1] = 220 // green
					}
				}
			}
			_, _ = c.Write(pixels)
		case rfbMsgKeyEvent:
			var rest [7]byte
			if _, err := io.ReadFull(c, rest[:]); err != nil {
				return
			}
			s.mu.Lock()
			s.events = append(s.events, recordedRFBEvent{
				Kind:   "key",
				Down:   rest[0] != 0,
				Keysym: binary.BigEndian.Uint32(rest[3:7]),
			})
			s.mu.Unlock()
		case rfbMsgPointerEvent:
			var rest [5]byte
			if _, err := io.ReadFull(c, rest[:]); err != nil {
				return
			}
			s.mu.Lock()
			s.events = append(s.events, recordedRFBEvent{
				Kind: "pointer",
				Mask: rest[0],
				X:    binary.BigEndian.Uint16(rest[1:3]),
				Y:    binary.BigEndian.Uint16(rest[3:5]),
			})
			s.mu.Unlock()
		default:
			return
		}
	}
}

func TestVNCCapturePasswordAuthAndAIExecutorTools(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// 1. 启动带 DES 密码认证的模拟 RFB 3.8 服务端（1600x900，测试自动缩放至 1280x720）。
	rfbSrv := startMockRFBServer(t, 1600, 900, "vncpass8")
	tun, tok := createTestTunnel(t, f, "AI 视觉桌面通道")
	startTestTunnelAgent(t, f, tun.ID, TunnelAgentConfig{
		Token:     tok,
		EnableSSH: true,
		EnableVNC: true,
		VNCPort:   rfbSrv.port,
		SSHShell:  "/bin/sh",
	})

	// 2. 创建目标并加密托管 VNC 密码，验证 GET /api/targets 不泄露明文且 has_vnc_password=true。
	targetInput := PutInput{
		Target: Target{
			ID:             "win-ai-vnc",
			Name:           "Windows AI 视觉节点",
			TunnelID:       tun.ID,
			Host:           TunnelAgentSSHHost,
			Port:           TunnelAgentSSHPort,
			User:           "ops",
			AuthType:       "password",
			RelayUser:      "relay-win-ai-vnc",
			AllowedSources: []string{"127.0.0.1"},
			SourceMode:     "private",
			Enabled:        true,
			VNCEnabled:     true,
		},
		TargetPassword: tok,
		VNCPassword:    "vncpass8",
		RelayPassword:  "relay-ai-vnc-pass-1234",
	}
	if res := f.request(t, "POST", "/api/targets", targetInput, nil); res.StatusCode != 200 {
		t.Fatalf("创建目标失败：%d", res.StatusCode)
	}
	getRes := f.request(t, "GET", "/api/targets/win-ai-vnc", nil, nil)
	rawBody, _ := io.ReadAll(getRes.Body)
	if strings.Contains(string(rawBody), "vncpass8") {
		t.Fatal("GET /api/targets 不得泄露 VNC 密码明文")
	}
	var saved Target
	if err := json.Unmarshal(rawBody, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.HasVNCPassword {
		t.Fatal("保存 VNC 密码后 has_vnc_password 应为 true")
	}

	// 构造带已登录 Cookie 的内部请求供 gatewayRemoteExecutor 使用。
	authedReq := httptest.NewRequest(http.MethodPost, "/api/targets/win-ai-vnc/ai/sessions/s1/messages", nil)
	authedReq.RemoteAddr = "127.0.0.1:45678"
	authedReq.AddCookie(f.cookie)
	authedReq.SetPathValue("id", "win-ai-vnc")

	// 3. 只读模式下调用 remote_screenshot：自动通过 DES 密码认证抓帧并缩放到 1280x720 JPEG。
	readonlyExec := &gatewayRemoteExecutor{
		web:      f.web,
		req:      authedReq,
		targetID: "win-ai-vnc",
		mode:     "readonly",
	}
	out, trace, pending, err := readonlyExec.Execute(context.Background(), "remote_screenshot", map[string]any{
		"purpose": "检查桌面窗口状态",
	})
	if err != nil || pending != nil {
		t.Fatalf("readonly 模式调用 remote_screenshot 失败：err=%v pending=%+v", err, pending)
	}
	if trace.Image == nil || trace.Image.MimeType != "image/jpeg" || trace.Image.Data == "" {
		t.Fatalf("remote_screenshot 应返回 JPEG 图片：%+v", trace)
	}
	jpegBytes, err := base64.StdEncoding.DecodeString(trace.Image.Data)
	if err != nil {
		t.Fatalf("截图 base64 解码失败：%v", err)
	}
	decoded, err := jpeg.Decode(bytes.NewReader(jpegBytes))
	if err != nil {
		t.Fatalf("截图 JPEG 解码失败：%v", err)
	}
	if decoded.Bounds().Dx() != 1280 || decoded.Bounds().Dy() != 720 {
		t.Fatalf("期望缩放分辨率 1280x720，实际 %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}
	if !strings.Contains(out, "Mock-Win10-Desktop") {
		t.Fatalf("截图摘要缺少桌面名：%q", out)
	}

	// 3b. 只读模式下调用 remote_record_gif：录制 1 秒 3fps 动图并验证可正常解码出多帧 GIF。
	gifOut, gifTrace, gifPending, err := readonlyExec.Execute(context.Background(), "remote_record_gif", map[string]any{
		"duration_sec": 1,
		"fps":          3,
		"purpose":      "观察界面变化",
	})
	if err != nil || gifPending != nil {
		t.Fatalf("readonly 模式调用 remote_record_gif 失败：err=%v pending=%+v", err, gifPending)
	}
	if gifTrace.Image == nil || gifTrace.Image.MimeType != "image/gif" || gifTrace.Image.Data == "" {
		t.Fatalf("remote_record_gif 应返回 GIF 动图：%+v", gifTrace)
	}
	gifBytes, err := base64.StdEncoding.DecodeString(gifTrace.Image.Data)
	if err != nil {
		t.Fatalf("GIF base64 解码失败：%v", err)
	}
	anim, err := gif.DecodeAll(bytes.NewReader(gifBytes))
	if err != nil {
		t.Fatalf("GIF 解码失败：%v", err)
	}
	if len(anim.Image) < 2 {
		t.Fatalf("期望多帧 GIF，实际帧数 %d", len(anim.Image))
	}
	if anim.Image[0].Bounds().Dx() != 800 || anim.Image[0].Bounds().Dy() != 450 {
		t.Fatalf("期望 GIF 缩放分辨率 800x450，实际 %dx%d", anim.Image[0].Bounds().Dx(), anim.Image[0].Bounds().Dy())
	}
	if !strings.Contains(gifOut, "Mock-Win10-Desktop") {
		t.Fatalf("GIF 摘要缺少桌面名：%q", gifOut)
	}

	// 4. 只读模式下调用 remote_desktop_action：必须拦截并返回写操作审批卡（AIApproval）。
	outAct, _, ap, err := readonlyExec.Execute(context.Background(), "remote_desktop_action", map[string]any{
		"action":     "click",
		"x":          640,
		"y":          360,
		"ref_width":  1280,
		"ref_height": 720,
		"purpose":    "点击确认按钮",
	})
	if err != nil || ap == nil || ap.Kind != "write" || ap.ToolName != "remote_desktop_action" || outAct != "WAITING_FOR_USER_APPROVAL" {
		t.Fatalf("readonly 模式调用 remote_desktop_action 应返回审批卡：out=%q ap=%+v err=%v", outAct, ap, err)
	}

	// 5. full 模式下执行点击与组合键，验证坐标自动还原为 800x450 并送达模拟 RFB 服务端。
	fullExec := &gatewayRemoteExecutor{
		web:      f.web,
		req:      authedReq,
		targetID: "win-ai-vnc",
		mode:     "full",
	}
	if _, _, _, err := fullExec.Execute(context.Background(), "remote_desktop_action", map[string]any{
		"action":     "click",
		"x":          640,
		"y":          360,
		"ref_width":  1280,
		"ref_height": 720,
	}); err != nil {
		t.Fatalf("full 模式点击失败：%v", err)
	}
	if _, _, _, err := fullExec.Execute(context.Background(), "remote_desktop_action", map[string]any{
		"action": "key",
		"keys":   []any{"ctrl", "s"},
	}); err != nil {
		t.Fatalf("full 模式按键失败：%v", err)
	}

	events := rfbSrv.recordedEvents()
	foundClick := false
	foundCtrlDown := false
	for _, ev := range events {
		if ev.Kind == "pointer" && ev.Mask == 1 && ev.X == 800 && ev.Y == 450 {
			foundClick = true
		}
		if ev.Kind == "key" && ev.Down && ev.Keysym == 0xFFE3 {
			foundCtrlDown = true
		}
	}
	if !foundClick {
		t.Fatalf("未收到按比例还原后的 800x450 左键点击事件：%v", events)
	}
	if !foundCtrlDown {
		t.Fatalf("未收到 Ctrl 按键事件：%v", events)
	}

	// 6. 清除 VNC 密码后，带密码的 RFB 服务端应拒绝无密码连接。
	targetInput.Revision = saved.Revision
	targetInput.VNCPassword = ""
	targetInput.ClearVNCPassword = true
	if res := f.request(t, "PUT", "/api/targets/win-ai-vnc", targetInput, nil); res.StatusCode != 200 {
		t.Fatalf("清除 VNC 密码失败：%d", res.StatusCode)
	}
	if _, _, _, err := readonlyExec.Execute(context.Background(), "remote_screenshot", map[string]any{}); err == nil {
		t.Fatal("清除 VNC 密码后连接需要密码的 VNC 应失败")
	}
}
