package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestTunnelLifecycleHeartbeatDialProbeAndRevocation(t *testing.T) {
	f := newWebFixture(t)
	f.store.tunnelHeartbeatInterval = 120 * time.Millisecond
	f.store.tunnelHeartbeatTimeout = 2 * time.Second

	// Prepare a mock agent binary directory for download endpoint verification.
	agentsDir := t.TempDir()
	fakeBinary := []byte("#!/bin/sh\necho tunnel-agent-fixture\n")
	if err := os.WriteFile(filepath.Join(agentsDir, "ssh-gateway-tunnel-linux-amd64"), fakeBinary, 0755); err != nil {
		t.Fatal(err)
	}
	f.web.SetTunnelAgentsDir(agentsDir)
	f.login(t)

	// 1. Create two tunnels and verify each gets a distinct token.
	createTunnel := func(name, remark string) (Tunnel, string) {
		res := f.request(t, "POST", "/api/tunnels", map[string]any{
			"name":   name,
			"remark": remark,
		}, nil)
		if res.StatusCode != 200 {
			t.Fatalf("创建通道失败：%d", res.StatusCode)
		}
		var body struct {
			Item  Tunnel `json:"item"`
			Token string `json:"token"`
		}
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(body.Token, tunnelTokenPrefix) {
			t.Fatalf("令牌前缀无效：%q", body.Token)
		}
		if body.Item.Status != "pending" || body.Item.Online {
			t.Fatalf("新建通道初始状态应为 pending：%+v", body.Item)
		}
		return body.Item, body.Token
	}

	tunA, tokA := createTunnel("办公室局域网通道", "B1 机房")
	tunB, tokB := createTunnel("家庭测试通道", "")
	if tokA == tokB || tunA.ID == tunB.ID {
		t.Fatal("不同通道必须生成不同的 ID 和令牌")
	}

	// Reveal returns the exact saved token.
	revealRes := f.request(t, "POST", "/api/tunnels/"+tunA.ID+"/reveal", map[string]any{}, nil)
	if revealRes.StatusCode != 200 {
		t.Fatalf("查看令牌失败：%d", revealRes.StatusCode)
	}
	var revealBody map[string]string
	json.NewDecoder(revealRes.Body).Decode(&revealBody)
	if revealBody["token"] != tokA {
		t.Fatalf("查看令牌不匹配")
	}

	// 2. Unauthenticated requests to install/download/connect are rejected.
	for _, path := range []string{"/api/tunnels/install.sh", "/api/tunnels/agent/linux/amd64", "/api/tunnels/connect"} {
		resp, err := http.Get(f.http.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != 401 {
			t.Fatalf("未授权访问 %s 应返回 401，实际 %d", path, resp.StatusCode)
		}
	}

	// 3. Authenticated install script & binary download work with SHA256 header.
	reqInstall, _ := http.NewRequest("GET", f.http.URL+"/api/tunnels/install.sh", nil)
	reqInstall.Header.Set("Authorization", "Bearer "+tokA)
	resInstall, err := http.DefaultClient.Do(reqInstall)
	if err != nil {
		t.Fatal(err)
	}
	scriptBytes, _ := io.ReadAll(resInstall.Body)
	resInstall.Body.Close()
	if resInstall.StatusCode != 200 || !strings.Contains(string(scriptBytes), "/api/public/tunnels/agent/linux/") {
		t.Fatalf("安装脚本响应异常：%d", resInstall.StatusCode)
	}

	reqBin, _ := http.NewRequest("GET", f.http.URL+"/api/tunnels/agent/linux/amd64", nil)
	reqBin.Header.Set("Authorization", "Bearer "+tokA)
	resBin, err := http.DefaultClient.Do(reqBin)
	if err != nil {
		t.Fatal(err)
	}
	gotBin, _ := io.ReadAll(resBin.Body)
	resBin.Body.Close()
	wantSum := sha256.Sum256(fakeBinary)
	if resBin.StatusCode != 200 || string(gotBin) != string(fakeBinary) || resBin.Header.Get("X-Agent-SHA256") != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("下载通道程序或校验头异常：status=%d sha=%q", resBin.StatusCode, resBin.Header.Get("X-Agent-SHA256"))
	}

	// 4. Start real tunnel agent and wait for online + heartbeat advancement.
	agentCtx, stopAgent := context.WithCancel(context.Background())
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		_ = RunTunnelAgent(agentCtx, TunnelAgentConfig{
			ServerURL:    f.http.URL,
			Token:        tokA,
			Hostname:     "lan-gw-01",
			LocalIPs:     []string{"192.168.50.10", "10.0.0.5"},
			Version:      "0.2.0",
			ReconnectMin: 50 * time.Millisecond,
			ReconnectMax: 200 * time.Millisecond,
			IdleTimeout:  3 * time.Second,
		})
	}()
	t.Cleanup(func() {
		stopAgent()
		<-agentDone
	})

	waitForTunnel := func(wantOnline bool) Tunnel {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			item, err := f.store.GetTunnel(context.Background(), tunA.ID)
			if err == nil && item.Online == wantOnline {
				return item
			}
			time.Sleep(30 * time.Millisecond)
		}
		item, _ := f.store.GetTunnel(context.Background(), tunA.ID)
		t.Fatalf("等待通道状态 online=%v 超时，当前：%+v", wantOnline, item)
		return Tunnel{}
	}

	onlineA := waitForTunnel(true)
	if onlineA.Status != "online" || onlineA.Hostname != "lan-gw-01" || onlineA.LastHeartbeatAt == nil {
		t.Fatalf("上线后通道信息不完整：%+v", onlineA)
	}
	if len(onlineA.LocalIPs) != 2 || onlineA.LocalIPs[0] != "192.168.50.10" || onlineA.LocalIPs[1] != "10.0.0.5" {
		t.Fatalf("未正确上报通道本机内网 IP：%+v", onlineA.LocalIPs)
	}
	firstHB := *onlineA.LastHeartbeatAt
	// Wait for periodic heartbeat to tick forward.
	deadline := time.Now().Add(3 * time.Second)
	advanced := false
	for time.Now().Before(deadline) {
		cur, _ := f.store.GetTunnel(context.Background(), tunA.ID)
		if cur.LastHeartbeatAt != nil && cur.LastHeartbeatAt.After(firstHB) {
			advanced = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !advanced {
		t.Fatal("定时心跳未更新 last_heartbeat_at")
	}

	// 5. Start two internal SSH backends behind the tunnel (simulating agent host + LAN host).
	lan1Addr, lan1Signer, lan1Auth := startBackend(t)
	lan1Host, lan1PortText, _ := net.SplitHostPort(lan1Addr.String())
	lan1Port, _ := strconv.Atoi(lan1PortText)
	lan1FP := ssh.FingerprintSHA256(lan1Signer.PublicKey())

	lan2Addr, lan2Signer, lan2Auth := startBackend(t)
	lan2Host, lan2PortText, _ := net.SplitHostPort(lan2Addr.String())
	lan2Port, _ := strconv.Atoi(lan2PortText)
	lan2FP := ssh.FingerprintSHA256(lan2Signer.PublicKey())

	// Fingerprint probe via tunnel succeeds.
	probeRes := f.request(t, "POST", "/api/probe", map[string]any{
		"host":      lan1Host,
		"port":      lan1Port,
		"tunnel_id": tunA.ID,
	}, nil)
	if probeRes.StatusCode != 200 {
		t.Fatalf("通过反连通道读取指纹失败：%d", probeRes.StatusCode)
	}
	var probeBody map[string]string
	json.NewDecoder(probeRes.Body).Decode(&probeBody)
	if probeBody["fingerprint"] != lan1FP {
		t.Fatalf("指纹不匹配：%q != %q", probeBody["fingerprint"], lan1FP)
	}

	// Create two machines selecting the same tunnel.
	makeTarget := func(id, name, host string, port int, fp, relayUser string) PutInput {
		return PutInput{
			Target: Target{
				ID:              id,
				Name:            name,
				TunnelID:        tunA.ID,
				Host:            host,
				Port:            port,
				User:            "target-user",
				AuthType:        "password",
				HostFingerprint: fp,
				RelayUser:       relayUser,
				AllowedSources:  []string{"127.0.0.1"},
				SourceMode:      "private",
				Enabled:         true,
			},
			TargetPassword: "target-secret-value",
			RelayPassword:  "tunnel-relay-pass-1234",
		}
	}
	for _, in := range []PutInput{
		makeTarget("lan-node-1", "内网主机 1", lan1Host, lan1Port, lan1FP, "relay-lan-1"),
		makeTarget("lan-node-2", "内网主机 2", lan2Host, lan2Port, lan2FP, "relay-lan-2"),
	} {
		res := f.request(t, "POST", "/api/targets", in, nil)
		if res.StatusCode != 200 {
			t.Fatalf("创建通道机器 %s 失败：%d", in.ID, res.StatusCode)
		}
	}

	// Both machines connect cleanly through the single tunnel.
	if err := f.store.CheckTarget(context.Background(), "lan-node-1"); err != nil {
		t.Fatalf("通过反连通道连接内网主机 1 失败：%v", err)
	}
	if err := f.store.CheckTarget(context.Background(), "lan-node-2"); err != nil {
		t.Fatalf("通过反连通道连接内网主机 2 失败：%v", err)
	}
	if lan1Auth.Load() == 0 || lan2Auth.Load() == 0 {
		t.Fatal("目标 SSH 后端未被实际认证")
	}

	// Validation: tunnel_id and jump_target_id cannot be used together.
	badConflict := makeTarget("conflict-node", "冲突机器", lan1Host, lan1Port, lan1FP, "relay-conflict")
	badConflict.JumpTargetID = "test"
	if res := f.request(t, "POST", "/api/targets", badConflict, nil); res.StatusCode != 400 {
		t.Fatalf("同时设置通道和中转连接应返回 400，实际 %d", res.StatusCode)
	}

	// Diagnostics through tunnel succeeds.
	diagRes := f.request(t, "POST", "/api/targets/lan-node-1/diagnostics", map[string]string{"connection": "server:default"}, nil)
	if diagRes.StatusCode != 202 {
		t.Fatalf("启动通道诊断失败：%d", diagRes.StatusCode)
	}
	var diagStart map[string]string
	json.NewDecoder(diagRes.Body).Decode(&diagStart)
	var report DiagnosticReport
	diagDeadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(diagDeadline) {
		poll := f.request(t, "GET", "/api/diagnostics/"+diagStart["id"], nil, nil)
		json.NewDecoder(poll.Body).Decode(&report)
		if report.Done {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if !report.Done {
		t.Fatal("通道机器诊断未在预期内完成")
	}
	for _, step := range report.Steps {
		if step.Status != "passed" {
			t.Fatalf("通道机器诊断步骤失败：%+v", report.Steps)
		}
	}

	// 6. Deleting a tunnel still referenced by machines is blocked (409).
	if res := f.request(t, "DELETE", "/api/tunnels/"+tunA.ID, map[string]any{}, nil); res.StatusCode != 409 {
		t.Fatalf("删除被机器引用的通道应返回 409，实际 %d", res.StatusCode)
	}

	// 7. Disabling tunnel immediately kicks the live connection and invalidates unchanged() check.
	recBefore, err := f.store.get(context.Background(), "id", "lan-node-1")
	if err != nil {
		t.Fatal(err)
	}
	srcAddr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 12345}
	srv := NewServer(f.store, nil)
	if !srv.unchanged(context.Background(), recBefore, srcAddr) {
		t.Fatal("通道正常时 unchanged 应为 true")
	}

	curA, _ := f.store.GetTunnel(context.Background(), tunA.ID)
	disableRes := f.request(t, "PUT", "/api/tunnels/"+tunA.ID, map[string]any{
		"name":     curA.Name,
		"remark":   curA.Remark,
		"enabled":  false,
		"revision": curA.Revision,
	}, nil)
	if disableRes.StatusCode != 200 {
		t.Fatalf("禁用通道失败：%d", disableRes.StatusCode)
	}
	waitForTunnel(false)
	if srv.unchanged(context.Background(), recBefore, srcAddr) {
		t.Fatal("禁用通道后 unchanged 必须返回 false 以断开已有会话")
	}
	if err := f.store.CheckTarget(context.Background(), "lan-node-1"); err == nil {
		t.Fatal("通道禁用后不应允许继续拨号")
	}

	// Re-enable and rotate token: old agent token must fail to reconnect.
	curA, _ = f.store.GetTunnel(context.Background(), tunA.ID)
	f.request(t, "PUT", "/api/tunnels/"+tunA.ID, map[string]any{
		"name":     curA.Name,
		"remark":   curA.Remark,
		"enabled":  true,
		"revision": curA.Revision,
	}, nil)
	waitForTunnel(true)

	rotateRes := f.request(t, "POST", "/api/tunnels/"+tunA.ID+"/rotate", map[string]any{}, nil)
	if rotateRes.StatusCode != 200 {
		t.Fatalf("重置通道令牌失败：%d", rotateRes.StatusCode)
	}
	var rotateBody struct {
		Item  Tunnel `json:"item"`
		Token string `json:"token"`
	}
	json.NewDecoder(rotateRes.Body).Decode(&rotateBody)
	if rotateBody.Token == tokA {
		t.Fatal("重置后的令牌必须与原令牌不同")
	}
	waitForTunnel(false)
	// Give the old agent a moment to attempt reconnect; it must remain offline.
	time.Sleep(180 * time.Millisecond)
	afterRotate, _ := f.store.GetTunnel(context.Background(), tunA.ID)
	if afterRotate.Online {
		t.Fatal("旧令牌不应能重新连上")
	}
	stopAgent()
	<-agentDone

	// 8. Non-admin authorization boundary check.
	f.request(t, "POST", "/api/users", map[string]any{
		"username":   "normal-user",
		"password":   "normal-user-pass-123",
		"enabled":    true,
		"target_ids": []string{"lan-node-1"},
		"tags":       []string{},
	}, nil)
	f.request(t, "POST", "/api/logout", map[string]any{}, nil)
	f.cookie = nil
	userLogin := f.request(t, "POST", "/api/login", map[string]any{
		"username": "normal-user",
		"password": "normal-user-pass-123",
	}, nil)
	if userLogin.StatusCode != 200 || len(userLogin.Cookies()) != 1 {
		t.Fatalf("普通用户登录失败：%d", userLogin.StatusCode)
	}
	f.cookie = userLogin.Cookies()[0]
	if res := f.request(t, "GET", "/api/tunnels", nil, nil); res.StatusCode != 403 {
		t.Fatalf("普通用户不应访问管理员通道接口，实际 %d", res.StatusCode)
	}
	if res := f.request(t, "GET", "/api/tunnels/options", nil, nil); res.StatusCode != 200 {
		t.Fatalf("普通用户应能读取通道状态摘要，实际 %d", res.StatusCode)
	}
}

func TestTunnelAgentLANPolicy(t *testing.T) {
	if !isAllowedTunnelTargetIP(netip.MustParseAddr("127.0.0.1"), false, nil) {
		t.Fatal("应允许回环地址")
	}
	if !isAllowedTunnelTargetIP(netip.MustParseAddr("192.168.10.25"), false, nil) {
		t.Fatal("应允许局域网私有地址")
	}
	if !isAllowedTunnelTargetIP(netip.MustParseAddr("10.0.1.8"), false, nil) {
		t.Fatal("应允许 10/8 局域网地址")
	}
	if isAllowedTunnelTargetIP(netip.MustParseAddr("8.8.8.8"), false, nil) {
		t.Fatal("默认模式不应允许公网地址")
	}
	if !isAllowedTunnelTargetIP(netip.MustParseAddr("8.8.8.8"), true, nil) {
		t.Fatal("allowAll 模式应允许公网地址")
	}
	extra, err := parseExtraTunnelPrefixes([]string{"203.0.113.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	if !isAllowedTunnelTargetIP(netip.MustParseAddr("203.0.113.42"), false, extra) {
		t.Fatal("额外允许网段应放行")
	}
}

func startGatewayEchoServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 1024)
				for {
					n, err := conn.Read(buf)
					if n > 0 {
						_, _ = conn.Write(append([]byte("echo:"), buf[:n]...))
					}
					if err != nil {
						return
					}
				}
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func reserveFreeLocalPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func TestTunnelForwardDynamicSyncTrafficAndRevocation(t *testing.T) {
	f := newWebFixture(t)
	f.store.tunnelHeartbeatInterval = 120 * time.Millisecond
	f.store.tunnelHeartbeatTimeout = 2 * time.Second
	f.login(t)

	serverPort := startGatewayEchoServer(t)
	agentListenPort := reserveFreeLocalPort(t)

	// Create tunnel.
	res := f.request(t, "POST", "/api/tunnels", map[string]any{"name": "下发端口测试通道"}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("创建通道失败：%d", res.StatusCode)
	}
	var created struct {
		Item  Tunnel `json:"item"`
		Token string `json:"token"`
	}
	json.NewDecoder(res.Body).Decode(&created)

	// Start real agent.
	agentCtx, stopAgent := context.WithCancel(context.Background())
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		_ = RunTunnelAgent(agentCtx, TunnelAgentConfig{
			ServerURL:    f.http.URL,
			Token:        created.Token,
			Hostname:     "lan-forward-box",
			ReconnectMin: 50 * time.Millisecond,
			ReconnectMax: 200 * time.Millisecond,
			IdleTimeout:  3 * time.Second,
		})
	}()
	t.Cleanup(func() {
		stopAgent()
		<-agentDone
	})

	// Wait for tunnel online.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		item, err := f.store.GetTunnel(context.Background(), created.Item.ID)
		if err == nil && item.Online {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}

	// 1. Dynamically create forward rule while agent is online.
	fwdRes := f.request(t, "POST", "/api/tunnels/"+created.Item.ID+"/forwards", map[string]any{
		"name":         "网关回显服务",
		"remote_host":  "127.0.0.1",
		"remote_port":  serverPort,
		"listen_scope": "local",
		"listen_port":  agentListenPort,
		"enabled":      true,
	}, nil)
	if fwdRes.StatusCode != 200 {
		t.Fatalf("创建下发端口失败：%d", fwdRes.StatusCode)
	}
	var fwdBody struct {
		Item TunnelForward `json:"item"`
	}
	json.NewDecoder(fwdRes.Body).Decode(&fwdBody)
	if fwdBody.Item.Status != "running" || fwdBody.Item.ListenHost != "127.0.0.1" {
		t.Fatalf("下发端口创建后应立即运行：%+v", fwdBody.Item)
	}

	// Duplicate listen port on same tunnel is rejected with 409.
	dupRes := f.request(t, "POST", "/api/tunnels/"+created.Item.ID+"/forwards", map[string]any{
		"name":         "重复端口",
		"remote_host":  "127.0.0.1",
		"remote_port":  serverPort,
		"listen_scope": "lan",
		"listen_port":  agentListenPort,
		"enabled":      true,
	}, nil)
	if dupRes.StatusCode != 409 {
		t.Fatalf("重复监听端口应返回 409，实际 %d", dupRes.StatusCode)
	}

	// 2. Verify real TCP traffic flows from agent's local port to gateway server port.
	verifyEcho := func(port int) {
		t.Helper()
		conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 2*time.Second)
		if err != nil {
			t.Fatalf("连接通道本地监听端口 %d 失败：%v", port, err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := conn.Write([]byte("ping-down")); err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 64)
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatalf("读取回显数据失败：%v", err)
		}
		if string(buf[:n]) != "echo:ping-down" {
			t.Fatalf("回显内容不符：%q", string(buf[:n]))
		}
	}
	verifyEcho(agentListenPort)

	// 3. Hold an active connection, then disable the rule: active connection must be cut & listener closed.
	held, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(agentListenPort)), 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	_ = held.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := held.Write([]byte("hold")); err != nil {
		t.Fatal(err)
	}
	tmp := make([]byte, 32)
	if _, err := held.Read(tmp); err != nil {
		t.Fatal(err)
	}

	disableRes := f.request(t, "PUT", "/api/tunnels/"+created.Item.ID+"/forwards/"+fwdBody.Item.ID, map[string]any{
		"name":         fwdBody.Item.Name,
		"remote_host":  "127.0.0.1",
		"remote_port":  serverPort,
		"listen_scope": "local",
		"listen_port":  agentListenPort,
		"enabled":      false,
		"revision":     fwdBody.Item.Revision,
	}, nil)
	if disableRes.StatusCode != 200 {
		t.Fatalf("停用下发端口失败：%d", disableRes.StatusCode)
	}
	var disabledBody struct {
		Item TunnelForward `json:"item"`
	}
	json.NewDecoder(disableRes.Body).Decode(&disabledBody)
	if disabledBody.Item.Status != "stopped" {
		t.Fatalf("停用后状态应为 stopped：%+v", disabledBody.Item)
	}
	// Held connection must close immediately.
	if _, err := held.Read(tmp); err == nil {
		t.Fatal("停用规则后活跃连接应立即断开")
	}
	// New connections must be refused.
	if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(agentListenPort)), 300*time.Millisecond); err == nil {
		c.Close()
		t.Fatal("停用规则后不应继续监听本地端口")
	}

	// 4. Re-enable with listen_scope=lan, then disconnect and verify auto-restore on reconnect.
	enableRes := f.request(t, "PUT", "/api/tunnels/"+created.Item.ID+"/forwards/"+fwdBody.Item.ID, map[string]any{
		"name":         fwdBody.Item.Name,
		"remote_host":  "127.0.0.1",
		"remote_port":  serverPort,
		"listen_scope": "lan",
		"listen_port":  agentListenPort,
		"enabled":      true,
		"revision":     disabledBody.Item.Revision,
	}, nil)
	if enableRes.StatusCode != 200 {
		t.Fatalf("重新启用失败：%d", enableRes.StatusCode)
	}
	var enabledBody struct {
		Item TunnelForward `json:"item"`
	}
	json.NewDecoder(enableRes.Body).Decode(&enabledBody)
	if enabledBody.Item.Status != "running" || enabledBody.Item.ListenHost != "0.0.0.0" {
		t.Fatalf("启用 lan 监听后状态异常：%+v", enabledBody.Item)
	}
	verifyEcho(agentListenPort)

	// Force disconnect tunnel; agent auto-reconnects and gateway auto-resyncs forwards.
	f.request(t, "POST", "/api/tunnels/"+created.Item.ID+"/disconnect", map[string]any{}, nil)
	restored := false
	restoreDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(restoreDeadline) {
		item, err := f.store.GetTunnelForward(context.Background(), created.Item.ID, fwdBody.Item.ID)
		if err == nil && item.Status == "running" {
			restored = true
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if !restored {
		t.Fatal("通道重连后未自动恢复下发端口监听")
	}
	verifyEcho(agentListenPort)

	// 5. Delete rule stops listener.
	delRes := f.request(t, "DELETE", "/api/tunnels/"+created.Item.ID+"/forwards/"+fwdBody.Item.ID, map[string]any{}, nil)
	if delRes.StatusCode != 200 {
		t.Fatalf("删除下发端口失败：%d", delRes.StatusCode)
	}
	if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(agentListenPort)), 300*time.Millisecond); err == nil {
		c.Close()
		t.Fatal("删除规则后不应继续监听本地端口")
	}
}

func TestDeleteTunnelAllowsDisabledTargetReference(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)
	res := f.request(t, "POST", "/api/tunnels", map[string]any{"name": "未启用终端解绑测试通道"}, nil)
	if res.StatusCode != 200 {
		t.Fatalf("创建通道失败：%d", res.StatusCode)
	}
	var created struct {
		Item  Tunnel `json:"item"`
		Token string `json:"token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	res.Body.Close()

	targetInput := PutInput{
		Target: Target{
			ID:             "disabled-tunnel-target",
			Name:           "未启用测试终端",
			TunnelID:       created.Item.ID,
			Host:           "127.0.0.1",
			Port:           22,
			User:           "ops",
			AuthType:       "password",
			RelayUser:      "relay-disabled-tunnel-target",
			AllowedSources: []string{"127.0.0.1"},
			SourceMode:     "private",
			Enabled:        true,
		},
		TargetPassword: "secret-password",
		RelayPassword:  "relay-disabled-1234",
	}
	if res := f.request(t, "POST", "/api/targets", targetInput, nil); res.StatusCode != 200 {
		t.Fatalf("创建绑定终端失败：%d", res.StatusCode)
	}

	// 1. 终端已启用时：计入关联数且拒绝删除通道。
	item, err := f.store.GetTunnel(context.Background(), created.Item.ID)
	if err != nil {
		t.Fatalf("读取通道失败：%v", err)
	}
	if item.TargetCount != 1 {
		t.Fatalf("已启用终端应计入关联数，期望 1，实际 %d", item.TargetCount)
	}
	if res := f.request(t, "DELETE", "/api/tunnels/"+created.Item.ID, nil, nil); res.StatusCode != 409 {
		t.Fatalf("已启用终端关联通道时删除期望 409，实际 %d", res.StatusCode)
	}

	// 2. 停用终端后：不计入关联数，允许删除通道，并自动清理悬空 tunnel_id。
	cur, err := f.store.Get(context.Background(), targetInput.ID)
	if err != nil {
		t.Fatalf("读取绑定终端失败：%v", err)
	}
	updateInput := PutInput{Target: cur}
	updateInput.Enabled = false
	if res := f.request(t, "PUT", "/api/targets/"+targetInput.ID, updateInput, nil); res.StatusCode != 200 {
		body, _ := io.ReadAll(res.Body)
		t.Fatalf("停用终端失败：%d %s", res.StatusCode, string(body))
	}
	item, err = f.store.GetTunnel(context.Background(), created.Item.ID)
	if err != nil {
		t.Fatalf("读取通道失败：%v", err)
	}
	if item.TargetCount != 0 {
		t.Fatalf("未启用终端不应计入关联数，期望 0，实际 %d", item.TargetCount)
	}
	if res := f.request(t, "DELETE", "/api/tunnels/"+created.Item.ID, nil, nil); res.StatusCode != 200 {
		t.Fatalf("仅被未启用终端引用时应允许删除通道，实际 %d", res.StatusCode)
	}

	// 3. 删除后，原未启用终端的 tunnel_id 应已被清空。
	rec, err := f.store.Get(context.Background(), targetInput.ID)
	if err != nil {
		t.Fatalf("读取停用终端失败：%v", err)
	}
	if rec.TunnelID != "" {
		t.Fatalf("删除通道后停用终端的 tunnel_id 应已清空，实际=%q", rec.TunnelID)
	}
}
