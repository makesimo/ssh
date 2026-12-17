package gateway

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

func startLegacyOrInteractiveBackend(t *testing.T, legacyAlgos bool, keyboardInteractiveOnly bool) (net.Addr, ssh.PublicKey) {
	t.Helper()
	var hostSigner ssh.Signer
	if legacyAlgos {
		rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		rawSigner, err := ssh.NewSignerFromKey(rsaKey)
		if err != nil {
			t.Fatal(err)
		}
		algoSigner, ok := rawSigner.(ssh.AlgorithmSigner)
		if !ok {
			t.Fatal("RSA signer does not implement AlgorithmSigner")
		}
		hostSigner, err = ssh.NewSignerWithAlgorithms(algoSigner, []string{ssh.KeyAlgoRSA})
		if err != nil {
			t.Fatal(err)
		}
	} else {
		hostSigner = testSigner(t)
	}

	config := &ssh.ServerConfig{}
	if legacyAlgos {
		config.Config = ssh.Config{
			KeyExchanges: []string{"diffie-hellman-group14-sha1"},
			Ciphers:      []string{"aes128-cbc"},
			MACs:         []string{"hmac-sha1"},
		}
	}
	if keyboardInteractiveOnly {
		config.KeyboardInteractiveCallback = func(meta ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			if meta.User() != "switch-admin" {
				return nil, errors.New("用户名不匹配")
			}
			// 模拟部分网络设备先发送无问题的横幅/提示挑战，再请求密码。
			if _, err := client("Switch Banner", "Authorized access only", nil, nil); err != nil {
				return nil, err
			}
			answers, err := client("", "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if len(answers) != 1 || answers[0] != "switch-secret-pass" {
				return nil, errors.New("交互式密码不匹配")
			}
			return nil, nil
		}
	} else {
		config.PasswordCallback = func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if meta.User() != "switch-admin" || string(password) != "switch-secret-pass" {
				return nil, errors.New("密码不匹配")
			}
			return nil, nil
		}
	}
	config.AddHostKey(hostSigner)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		var workers sync.WaitGroup
		defer workers.Wait()
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer raw.Close()
				stop := context.AfterFunc(ctx, func() { raw.Close() })
				defer stop()
				conn, channels, requests, err := ssh.NewServerConn(raw, config)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(requests)
				for newChannel := range channels {
					_ = newChannel.Reject(ssh.Prohibited, "test only")
				}
			}()
		}
	}()
	t.Cleanup(func() {
		cancel()
		listener.Close()
		<-done
	})
	return listener.Addr(), hostSigner.PublicKey()
}

func TestLegacySSHAlgorithmsAndKeyboardInteractive(t *testing.T) {
	ctx := context.Background()
	addr, hostKey := startLegacyOrInteractiveBackend(t, true, true)
	tcpAddr := addr.(*net.TCPAddr)
	wantFP := ssh.FingerprintSHA256(hostKey)

	f := newWebFixture(t)
	f.login(t)

	// 1. 默认（未开启 legacy_ssh）时，指纹探测与草稿测试均应失败，保证默认安全策略。
	if _, err := f.store.ProbeFingerprintRouteWithOptions(ctx, "", "", addr.String(), false); err == nil {
		t.Fatal("未开启 legacy_ssh 时不应连接成功仅支持弱算法的设备")
	}
	if _, err := f.store.CheckTargetDraft(ctx, DraftTestInput{
		Host:           "127.0.0.1",
		Port:           tcpAddr.Port,
		User:           "switch-admin",
		AuthType:       "password",
		TargetPassword: "switch-secret-pass",
		LegacySSH:      false,
	}); err == nil {
		t.Fatal("未开启 legacy_ssh 时草稿测试不应通过")
	}

	// 2. 开启 legacy_ssh 后，/api/probe 与 /api/targets/test-draft 均应成功。
	probeRes := f.request(t, "POST", "/api/probe", map[string]any{
		"host":       "127.0.0.1",
		"port":       tcpAddr.Port,
		"legacy_ssh": true,
	}, nil)
	if probeRes.StatusCode != 200 {
		t.Fatalf("开启 legacy_ssh 后探测指纹失败：status=%d", probeRes.StatusCode)
	}
	var probeOut struct {
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.NewDecoder(probeRes.Body).Decode(&probeOut); err != nil || probeOut.Fingerprint != wantFP {
		t.Fatalf("探测到的指纹不匹配：got=%q want=%q err=%v", probeOut.Fingerprint, wantFP, err)
	}

	draftRes := f.request(t, "POST", "/api/targets/test-draft", DraftTestInput{
		Host:           "127.0.0.1",
		Port:           tcpAddr.Port,
		User:           "switch-admin",
		AuthType:       "password",
		TargetPassword: "switch-secret-pass",
		LegacySSH:      true,
	}, nil)
	if draftRes.StatusCode != 200 {
		t.Fatalf("开启 legacy_ssh 后草稿连接测试失败：status=%d", draftRes.StatusCode)
	}

	// 3. 保存带有 legacy_ssh=true 的目标，验证持久化与 CheckTarget 成功。
	in := PutInput{
		Target: Target{
			ID:              "legacy-switch-1",
			Name:            "核心交换机",
			Host:            "127.0.0.1",
			Port:            tcpAddr.Port,
			User:            "switch-admin",
			AuthType:        "password",
			HostFingerprint: wantFP,
			LegacySSH:       true,
			RelayUser:       "relay-legacy-switch",
			AllowedSources:  []string{"127.0.0.1"},
			SourceMode:      "private",
			Enabled:         true,
		},
		TargetPassword: "switch-secret-pass",
		RelayPassword:  "relay-secret-pass-123",
	}
	if _, err := f.store.Put(ctx, in); err != nil {
		t.Fatalf("保存 legacy_ssh 目标失败：%v", err)
	}
	targets, err := f.store.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var found *Target
	for i := range targets {
		if targets[i].ID == "legacy-switch-1" {
			found = &targets[i]
			break
		}
	}
	if found == nil || !found.LegacySSH {
		t.Fatalf("legacy_ssh 字段未正确持久化：%+v", found)
	}
	if err := f.store.CheckTarget(ctx, "legacy-switch-1"); err != nil {
		t.Fatalf("CheckTarget 连接老旧交换机失败：%v", err)
	}
}

func TestKeyboardInteractiveWorksWithModernAlgorithms(t *testing.T) {
	ctx := context.Background()
	addr, hostKey := startLegacyOrInteractiveBackend(t, false, true)
	tcpAddr := addr.(*net.TCPAddr)
	wantFP := ssh.FingerprintSHA256(hostKey)

	f := newWebFixture(t)
	f.login(t)

	// 现代算法 + 仅 keyboard-interactive：无需开启 legacy_ssh 即可认证通过。
	fp, err := f.store.CheckTargetDraft(ctx, DraftTestInput{
		Host:           "127.0.0.1",
		Port:           tcpAddr.Port,
		User:           "switch-admin",
		AuthType:       "password",
		TargetPassword: "switch-secret-pass",
		LegacySSH:      false,
	})
	if err != nil || fp != wantFP {
		t.Fatalf("keyboard-interactive 认证应通过：fp=%q want=%q err=%v", fp, wantFP, err)
	}

	// 错误密码应被拒绝。
	if _, err := f.store.CheckTargetDraft(ctx, DraftTestInput{
		Host:           "127.0.0.1",
		Port:           tcpAddr.Port,
		User:           "switch-admin",
		AuthType:       "password",
		TargetPassword: "wrong-password",
		LegacySSH:      false,
	}); err == nil {
		t.Fatal("错误密码的 keyboard-interactive 认证不应通过")
	}
}
