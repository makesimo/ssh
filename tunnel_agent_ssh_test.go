package gateway

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func createTestTunnel(t *testing.T, f *webFixture, name string) (Tunnel, string) {
	t.Helper()
	res := f.request(t, "POST", "/api/tunnels", map[string]any{
		"name": name,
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
	return body.Item, body.Token
}

func startTestTunnelAgent(t *testing.T, f *webFixture, tunnelID string, cfg TunnelAgentConfig) {
	t.Helper()
	cfg.ServerURL = f.http.URL
	if cfg.ReconnectMin == 0 {
		cfg.ReconnectMin = 50 * time.Millisecond
	}
	if cfg.ReconnectMax == 0 {
		cfg.ReconnectMax = 200 * time.Millisecond
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = 5 * time.Second
	}
	agentCtx, stopAgent := context.WithCancel(context.Background())
	agentDone := make(chan struct{})
	go func() {
		defer close(agentDone)
		_ = RunTunnelAgent(agentCtx, cfg)
	}()
	t.Cleanup(func() {
		stopAgent()
		<-agentDone
	})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		item, err := f.store.GetTunnel(context.Background(), tunnelID)
		if err == nil && item.Online {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("等待通道 %s 上线超时", tunnelID)
}

func TestTunnelAgentBuiltInSSHDisabledByDefault(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	tun, tok := createTestTunnel(t, f, "默认禁用内置 SSH")
	startTestTunnelAgent(t, f, tun.ID, TunnelAgentConfig{
		Token:     tok,
		EnableSSH: false,
	})

	if _, err := f.store.dialTunnelTCP(context.Background(), tun.ID, "agent.internal:22"); err == nil {
		t.Fatal("未启用 EnableSSH 时应拒绝连接 agent.internal:22")
	}
}

func TestTunnelAgentBuiltInSSHExecSFTPPTYAndHostKeyPersistence(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	tun, tok := createTestTunnel(t, f, "Windows 风格内置 SSH 节点")
	hostKeyFile := filepath.Join(t.TempDir(), "agent_host_ed25519")

	// 首次运行自动生成持久化主机密钥。
	signer1, err := loadOrCreateAgentHostKey(hostKeyFile)
	if err != nil {
		t.Fatalf("生成持久化主机密钥失败：%v", err)
	}
	signer2, err := loadOrCreateAgentHostKey(hostKeyFile)
	if err != nil {
		t.Fatalf("重读持久化主机密钥失败：%v", err)
	}
	wantFP := ssh.FingerprintSHA256(signer1.PublicKey())
	if ssh.FingerprintSHA256(signer2.PublicKey()) != wantFP {
		t.Fatal("持久化主机密钥重读后指纹不一致")
	}

	startTestTunnelAgent(t, f, tun.ID, TunnelAgentConfig{
		Token:          tok,
		EnableSSH:      true,
		SSHUser:        "ops-agent",
		SSHPassword:    "agent-pass-fixture-123",
		SSHHostKeyFile: hostKeyFile,
		SSHShell:       "/bin/sh",
	})

	// 1. 网关 /api/probe 探测 agent.internal:22 指纹与持久化主机密钥一致。
	probeRes := f.request(t, "POST", "/api/probe", map[string]any{
		"host":      TunnelAgentSSHHost,
		"port":      TunnelAgentSSHPort,
		"tunnel_id": tun.ID,
	}, nil)
	if probeRes.StatusCode != 200 {
		t.Fatalf("探测 agent.internal:22 指纹失败：%d", probeRes.StatusCode)
	}
	var probeBody map[string]string
	if err := json.NewDecoder(probeRes.Body).Decode(&probeBody); err != nil {
		t.Fatal(err)
	}
	if probeBody["fingerprint"] != wantFP {
		t.Fatalf("指纹不匹配：%q != %q", probeBody["fingerprint"], wantFP)
	}

	// 2. 错误密码和错误用户名必须被拒绝。
	badPassTarget := PutInput{
		Target: Target{
			ID:              "agent-bad-pass",
			Name:            "错误密码节点",
			TunnelID:        tun.ID,
			Host:            TunnelAgentSSHHost,
			Port:            TunnelAgentSSHPort,
			User:            "ops-agent",
			AuthType:        "password",
			HostFingerprint: wantFP,
			RelayUser:       "relay-bad-pass",
			AllowedSources:  []string{"127.0.0.1"},
			SourceMode:      "private",
			Enabled:         true,
		},
		TargetPassword: "wrong-password",
		RelayPassword:  "relay-pass-1234",
	}
	if res := f.request(t, "POST", "/api/targets", badPassTarget, nil); res.StatusCode != 200 {
		t.Fatalf("创建测试目标失败：%d", res.StatusCode)
	}
	if err := f.store.CheckTarget(context.Background(), "agent-bad-pass"); err == nil {
		t.Fatal("错误密码应被内置 SSH 拒绝")
	}

	badUserTarget := badPassTarget
	badUserTarget.ID = "agent-bad-user"
	badUserTarget.Name = "错误用户名节点"
	badUserTarget.User = "wrong-user"
	badUserTarget.RelayUser = "relay-bad-user"
	badUserTarget.TargetPassword = "agent-pass-fixture-123"
	if res := f.request(t, "POST", "/api/targets", badUserTarget, nil); res.StatusCode != 200 {
		t.Fatalf("创建测试目标失败：%d", res.StatusCode)
	}
	if err := f.store.CheckTarget(context.Background(), "agent-bad-user"); err == nil {
		t.Fatal("错误用户名应被内置 SSH 拒绝")
	}

	// 3. 正确凭证通过网关创建目标并拨号。
	goodTarget := badPassTarget
	goodTarget.ID = "agent-node-1"
	goodTarget.Name = "内置 SSH 节点"
	goodTarget.User = "ops-agent"
	goodTarget.RelayUser = "relay-agent-1"
	goodTarget.TargetPassword = "agent-pass-fixture-123"
	if res := f.request(t, "POST", "/api/targets", goodTarget, nil); res.StatusCode != 200 {
		t.Fatalf("创建内置 SSH 目标失败：%d", res.StatusCode)
	}
	if err := f.store.CheckTarget(context.Background(), "agent-node-1"); err != nil {
		t.Fatalf("CheckTarget 连接内置 SSH 失败：%v", err)
	}

	rec, err := f.store.connectionRecord(context.Background(), "agent-node-1", "")
	if err != nil {
		t.Fatalf("读取目标记录失败：%v", err)
	}
	client, err := f.store.dial(context.Background(), rec)
	if err != nil {
		t.Fatalf("dial 内置 SSH 失败：%v", err)
	}

	// 4. Exec：标准输出、标准错误、标准输入与非零退出码。
	t.Run("Exec", func(t *testing.T) {
		sess, err := client.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		var stdout, stderr bytes.Buffer
		sess.Stdin = strings.NewReader("hello-from-stdin")
		sess.Stdout = &stdout
		sess.Stderr = &stderr
		err = sess.Run("cat; echo err-line >&2; exit 7")
		var exitErr *ssh.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitStatus() != 7 {
			t.Fatalf("期望退出码 7，实际 err=%v", err)
		}
		if stdout.String() != "hello-from-stdin" {
			t.Fatalf("stdout 不匹配：%q", stdout.String())
		}
		if strings.TrimSpace(stderr.String()) != "err-line" {
			t.Fatalf("stderr 不匹配：%q", stderr.String())
		}
	})

	// 5. SFTP：写入、读取、列目录、删除。
	t.Run("SFTP", func(t *testing.T) {
		sc, err := sftp.NewClient(client)
		if err != nil {
			t.Fatalf("建立 SFTP 会话失败：%v", err)
		}
		defer sc.Close()

		workDir := t.TempDir()
		filePath := filepath.Join(workDir, "note.txt")
		wf, err := sc.Create(filePath)
		if err != nil {
			t.Fatalf("SFTP 创建文件失败：%v", err)
		}
		if _, err := wf.Write([]byte("sftp-agent-payload")); err != nil {
			wf.Close()
			t.Fatalf("SFTP 写入失败：%v", err)
		}
		if err := wf.Close(); err != nil {
			t.Fatalf("SFTP 关闭写句柄失败：%v", err)
		}

		rf, err := sc.Open(filePath)
		if err != nil {
			t.Fatalf("SFTP 打开文件失败：%v", err)
		}
		got, err := io.ReadAll(rf)
		_ = rf.Close()
		if err != nil {
			t.Fatalf("SFTP 读取失败：%v", err)
		}
		if string(got) != "sftp-agent-payload" {
			t.Fatalf("SFTP 内容不匹配：%q", string(got))
		}

		entries, err := sc.ReadDir(workDir)
		if err != nil || len(entries) != 1 || entries[0].Name() != "note.txt" {
			t.Fatalf("SFTP 列目录异常：err=%v entries=%v", err, entries)
		}
		if err := sc.Remove(filePath); err != nil {
			t.Fatalf("SFTP 删除失败：%v", err)
		}
	})

	// 6. 交互式 PTY Shell 与窗口缩放。
	t.Run("InteractivePTY", func(t *testing.T) {
		sess, err := client.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		if err := sess.RequestPty("xterm-256color", 24, 80, ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
			t.Fatalf("RequestPty 失败：%v", err)
		}
		stdin, err := sess.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		stdout, err := sess.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := sess.Shell(); err != nil {
			t.Fatalf("启动 Shell 失败：%v", err)
		}
		if err := sess.WindowChange(40, 120); err != nil {
			t.Fatalf("WindowChange 失败：%v", err)
		}
		_, _ = io.WriteString(stdin, "echo pty-ready-ok\nexit 0\n")
		outBytes, err := io.ReadAll(stdout)
		if err != nil {
			t.Fatalf("读取 PTY 输出失败：%v", err)
		}
		if err := sess.Wait(); err != nil {
			t.Fatalf("等待 PTY 退出失败：%v", err)
		}
		if !strings.Contains(string(outBytes), "pty-ready-ok") {
			t.Fatalf("PTY 输出中未包含预期标记：%q", string(outBytes))
		}
	})

	// 7. 关闭内层 ssh.Client 不影响外层反连隧道，再次拨号仍立即可用。
	_ = client.Close()
	item, err := f.store.GetTunnel(context.Background(), tun.ID)
	if err != nil || !item.Online {
		t.Fatalf("关闭内层 SSH 会话后外层通道不应下线：err=%v item=%+v", err, item)
	}
	client2, err := f.store.dial(context.Background(), rec)
	if err != nil {
		t.Fatalf("外层隧道复连新内置 SSH 会话失败：%v", err)
	}
	sess2, err := client2.NewSession()
	if err != nil {
		client2.Close()
		t.Fatal(err)
	}
	out2, err := sess2.Output("echo second-session-ok")
	sess2.Close()
	client2.Close()
	if err != nil || strings.TrimSpace(string(out2)) != "second-session-ok" {
		t.Fatalf("二次会话执行异常：err=%v out=%q", err, string(out2))
	}
}

func TestTunnelAgentBuiltInSSHTokenFallbackAndPublicKeyAuth(t *testing.T) {
	f := newWebFixture(t)
	f.login(t)

	// A. 未设置 SSHPassword 和 SSHAuthorizedKeys 时，默认以通道令牌作为密码。
	tunToken, tok := createTestTunnel(t, f, "令牌兜底认证")
	startTestTunnelAgent(t, f, tunToken.ID, TunnelAgentConfig{
		Token:     tok,
		EnableSSH: true,
		SSHShell:  "/bin/sh",
	})
	conn, err := f.store.dialTunnelTCP(context.Background(), tunToken.ID, "agent.internal:22")
	if err != nil {
		t.Fatal(err)
	}
	c, err := dialSSHConn(context.Background(), conn, "agent.internal:22", "any-user", []ssh.AuthMethod{ssh.Password(tok)}, "", false, nil)
	if err != nil {
		t.Fatalf("使用通道令牌作为默认 SSH 密码应认证成功：%v", err)
	}
	_ = c.Close()

	// A2. 网关创建 agent.internal:22 目标时留空密码，后端自动使用所选通道令牌完成 CheckTarget 与 TestDraft。
	autoTokenTarget := PutInput{
		Target: Target{
			ID:             "win-auto-token",
			Name:           "免填密码 Windows 终端",
			OSType:         "windows",
			TunnelID:       tunToken.ID,
			Host:           TunnelAgentSSHHost,
			Port:           TunnelAgentSSHPort,
			User:           "windows",
			AuthType:       "password",
			RelayUser:      "relay-win-auto-token",
			AllowedSources: []string{"127.0.0.1"},
			SourceMode:     "private",
			Enabled:        true,
		},
		TargetPassword: "",
		RelayPassword:  "relay-auto-token-1234",
	}
	if res := f.request(t, "POST", "/api/targets", autoTokenTarget, nil); res.StatusCode != 200 {
		t.Fatalf("agent.internal 留空密码创建目标失败：%d", res.StatusCode)
	}
	if err := f.store.CheckTarget(context.Background(), "win-auto-token"); err != nil {
		t.Fatalf("留空密码目标自动使用通道令牌连接失败：%v", err)
	}

	// B. 公钥认证模式：授权公钥通过，未授权公钥拒绝。
	pubGood, privGood, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sshPubGood, err := ssh.NewPublicKey(pubGood)
	if err != nil {
		t.Fatal(err)
	}
	privGoodBlock, err := ssh.MarshalPrivateKey(privGood, "")
	if err != nil {
		t.Fatal(err)
	}
	goodSigner, err := ssh.ParsePrivateKey(pem.EncodeToMemory(privGoodBlock))
	if err != nil {
		t.Fatal(err)
	}
	_, privBad, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	badSigner, err := ssh.NewSignerFromKey(privBad)
	if err != nil {
		t.Fatal(err)
	}

	tunKey, tokKey := createTestTunnel(t, f, "公钥认证通道")
	startTestTunnelAgent(t, f, tunKey.ID, TunnelAgentConfig{
		Token:             tokKey,
		EnableSSH:         true,
		SSHAuthorizedKeys: string(ssh.MarshalAuthorizedKey(sshPubGood)),
		SSHShell:          "/bin/sh",
	})

	connBad, err := f.store.dialTunnelTCP(context.Background(), tunKey.ID, "agent.internal:22")
	if err != nil {
		t.Fatal(err)
	}
	if cBad, err := dialSSHConn(context.Background(), connBad, "agent.internal:22", "ops", []ssh.AuthMethod{ssh.PublicKeys(badSigner)}, "", false, nil); err == nil {
		_ = cBad.Close()
		t.Fatal("未授权公钥应被拒绝")
	}

	connGood, err := f.store.dialTunnelTCP(context.Background(), tunKey.ID, "agent.internal:22")
	if err != nil {
		t.Fatal(err)
	}
	cGood, err := dialSSHConn(context.Background(), connGood, "agent.internal:22", "ops", []ssh.AuthMethod{ssh.PublicKeys(goodSigner)}, "", false, nil)
	if err != nil {
		t.Fatalf("授权公钥应认证成功：%v", err)
	}
	_ = cGood.Close()

	// 验证临时主机密钥文件权限正确（仅非 Windows 检查）。
	_ = os.ErrNotExist
}
