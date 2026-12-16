package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	// TunnelAgentSSHHost 是经由反连通道直达 Agent 内置 Go SSH 服务的虚拟主机名。
	TunnelAgentSSHHost = "agent.internal"
	// TunnelAgentSSHPort 是 Agent 内置 Go SSH 服务的虚拟端口。
	TunnelAgentSSHPort = 22
)

type agentSSHRuntime struct {
	serverConfig *ssh.ServerConfig
	hostKey      ssh.Signer
	shell        string
}

func newAgentSSHRuntime(cfg TunnelAgentConfig, fallbackHostKey ssh.Signer) (*agentSSHRuntime, error) {
	if !cfg.EnableSSH {
		return nil, nil
	}
	hostKey := fallbackHostKey
	if path := strings.TrimSpace(cfg.SSHHostKeyFile); path != "" {
		loaded, err := loadOrCreateAgentHostKey(path)
		if err != nil {
			return nil, fmt.Errorf("加载或生成内置 SSH 主机密钥失败：%w", err)
		}
		hostKey = loaded
	}
	if hostKey == nil {
		generated, err := generateEphemeralTunnelSigner()
		if err != nil {
			return nil, err
		}
		hostKey = generated
	}

	authorizedKeys, err := parseAgentAuthorizedKeys(cfg.SSHAuthorizedKeys)
	if err != nil {
		return nil, fmt.Errorf("解析内置 SSH 公钥列表失败：%w", err)
	}

	expectedUser := strings.TrimSpace(cfg.SSHUser)
	expectedPassword := cfg.SSHPassword
	// 安全兜底：未单独指定密码和公钥时，默认要求使用反连通道令牌作为密码，绝不开启免认证。
	if expectedPassword == "" && len(authorizedKeys) == 0 {
		expectedPassword = cfg.Token
	}

	var passwordHash [32]byte
	hasPassword := expectedPassword != ""
	if hasPassword {
		passwordHash = sha256.Sum256([]byte(expectedPassword))
	}

	serverCfg := &ssh.ServerConfig{}
	serverCfg.AddHostKey(hostKey)

	if hasPassword {
		serverCfg.PasswordCallback = func(conn ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if expectedUser != "" && conn.User() != expectedUser {
				return nil, fmt.Errorf("认证失败")
			}
			gotHash := sha256.Sum256(pass)
			if subtle.ConstantTimeCompare(gotHash[:], passwordHash[:]) != 1 {
				return nil, fmt.Errorf("认证失败")
			}
			return &ssh.Permissions{}, nil
		}
	}
	if len(authorizedKeys) > 0 {
		serverCfg.PublicKeyCallback = func(conn ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if expectedUser != "" && conn.User() != expectedUser {
				return nil, fmt.Errorf("认证失败")
			}
			got := key.Marshal()
			for _, allowed := range authorizedKeys {
				if subtle.ConstantTimeCompare(got, allowed.Marshal()) == 1 {
					return &ssh.Permissions{}, nil
				}
			}
			return nil, fmt.Errorf("认证失败")
		}
	}

	return &agentSSHRuntime{
		serverConfig: serverCfg,
		hostKey:      hostKey,
		shell:        strings.TrimSpace(cfg.SSHShell),
	}, nil
}

func (a *agentSSHRuntime) Fingerprint() string {
	if a == nil || a.hostKey == nil {
		return ""
	}
	return ssh.FingerprintSHA256(a.hostKey.PublicKey())
}

func loadOrCreateAgentHostKey(path string) (ssh.Signer, error) {
	if raw, err := os.ReadFile(path); err == nil {
		signer, parseErr := ssh.ParsePrivateKey(raw)
		if parseErr != nil {
			return nil, parseErr
		}
		return signer, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(priv, "ssh-gateway-tunnel host key")
	if err != nil {
		return nil, err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0600); err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(priv)
}

func parseAgentAuthorizedKeys(raw string) ([]ssh.PublicKey, error) {
	rest := []byte(strings.TrimSpace(raw))
	if len(rest) == 0 {
		return nil, nil
	}
	var keys []ssh.PublicKey
	for len(rest) > 0 {
		key, _, _, next, err := ssh.ParseAuthorizedKey(rest)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
		rest = []byte(strings.TrimSpace(string(next)))
	}
	return keys, nil
}

type channelAddr string

func (a channelAddr) Network() string { return "ssh-channel" }
func (a channelAddr) String() string  { return string(a) }

// channelNetConn 将外层隧道的 direct-tcpip ssh.Channel 直接适配为 net.Conn，
// 避免额外 net.Pipe 与双份 io.Copy；关闭单次内置 SSH 会话不会影响外层反连隧道。
type channelNetConn struct {
	ssh.Channel
	localAddr  net.Addr
	remoteAddr net.Addr
}

func newChannelNetConn(ch ssh.Channel, remoteAddr string) net.Conn {
	if remoteAddr == "" {
		remoteAddr = "gateway"
	}
	return &channelNetConn{
		Channel:    ch,
		localAddr:  channelAddr(fmt.Sprintf("%s:%d", TunnelAgentSSHHost, TunnelAgentSSHPort)),
		remoteAddr: channelAddr(remoteAddr),
	}
}

func (c *channelNetConn) LocalAddr() net.Addr                { return c.localAddr }
func (c *channelNetConn) RemoteAddr() net.Addr               { return c.remoteAddr }
func (c *channelNetConn) SetDeadline(t time.Time) error      { return nil }
func (c *channelNetConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *channelNetConn) SetWriteDeadline(t time.Time) error { return nil }

func serveAgentSSHChannel(ctx context.Context, ch ssh.Channel, remoteAddr string, runtimeCfg *agentSSHRuntime) {
	defer ch.Close()
	conn := newChannelNetConn(ch, remoteAddr)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	sshConn, chans, reqs, err := ssh.NewServerConn(conn, runtimeCfg.serverConfig)
	if err != nil {
		return
	}
	defer sshConn.Close()

	connCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	go func() {
		for req := range reqs {
			switch req.Type {
			case "keepalive@openssh.com", tunnelKeepaliveRequest:
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
			default:
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
			}
		}
	}()

	var wg sync.WaitGroup
	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.Prohibited, "only session channel is permitted")
			continue
		}
		sessionChan, requests, err := newChan.Accept()
		if err != nil {
			continue
		}
		wg.Add(1)
		go func(c ssh.Channel, in <-chan *ssh.Request) {
			defer wg.Done()
			handleAgentSSHSession(connCtx, c, in, runtimeCfg.shell)
		}(sessionChan, requests)
	}
	_ = sshConn.Wait()
	cancel()
	wg.Wait()
}

type agentPTYSession interface {
	io.ReadWriteCloser
	Resize(cols, rows uint32) error
	Wait() int
}

type ptyReqPayload struct {
	Term   string
	Cols   uint32
	Rows   uint32
	Width  uint32
	Height uint32
	Modes  string
}

type windowChangePayload struct {
	Cols   uint32
	Rows   uint32
	Width  uint32
	Height uint32
}

type execReqPayload struct {
	Command string
}

type subsystemReqPayload struct {
	Name string
}

type envReqPayload struct {
	Name  string
	Value string
}

func isAllowedAgentEnv(name string) bool {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if upper == "" {
		return false
	}
	switch {
	case strings.HasPrefix(upper, "LD_"),
		strings.HasPrefix(upper, "DYLD_"),
		upper == "PATH",
		upper == "IFS",
		upper == "BASH_ENV",
		upper == "ENV",
		upper == "COMSPEC",
		upper == "PATHEXT":
		return false
	default:
		return true
	}
}

func sendSSHExitStatus(ch ssh.Channel, code int) {
	if code < 0 {
		code = 1
	}
	var payload [4]byte
	binary.BigEndian.PutUint32(payload[:], uint32(code))
	_, _ = ch.SendRequest("exit-status", false, payload[:])
}

func handleAgentSSHSession(ctx context.Context, ch ssh.Channel, requests <-chan *ssh.Request, shellOverride string) {
	defer ch.Close()

	sessionCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		hasPTY   bool
		ptyTerm  = "xterm-256color"
		ptyCols  = uint32(80)
		ptyRows  = uint32(24)
		extraEnv []string

		activeMu  sync.Mutex
		activePTY agentPTYSession
		started   bool
		doneCh    chan struct{}
	)

	for req := range requests {
		switch req.Type {
		case "pty-req":
			var p ptyReqPayload
			if err := ssh.Unmarshal(req.Payload, &p); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			hasPTY = true
			if strings.TrimSpace(p.Term) != "" {
				ptyTerm = p.Term
			}
			if p.Cols > 0 {
				ptyCols = p.Cols
			}
			if p.Rows > 0 {
				ptyRows = p.Rows
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}

		case "window-change":
			var w windowChangePayload
			if err := ssh.Unmarshal(req.Payload, &w); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			if w.Cols > 0 {
				ptyCols = w.Cols
			}
			if w.Rows > 0 {
				ptyRows = w.Rows
			}
			activeMu.Lock()
			ptySess := activePTY
			activeMu.Unlock()
			if ptySess != nil && w.Cols > 0 && w.Rows > 0 {
				_ = ptySess.Resize(w.Cols, w.Rows)
			}
			if req.WantReply {
				_ = req.Reply(true, nil)
			}

		case "env":
			var e envReqPayload
			if err := ssh.Unmarshal(req.Payload, &e); err == nil && isAllowedAgentEnv(e.Name) {
				extraEnv = append(extraEnv, e.Name+"="+e.Value)
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
			} else if req.WantReply {
				_ = req.Reply(false, nil)
			}

		case "exec":
			if started {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			var p execReqPayload
			if err := ssh.Unmarshal(req.Payload, &p); err != nil {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			started = true
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			doneCh = make(chan struct{})
			go func(command string, env []string) {
				defer close(doneCh)
				defer ch.Close()
				code := runAgentExec(sessionCtx, ch, shellOverride, command, env)
				sendSSHExitStatus(ch, code)
			}(p.Command, append([]string(nil), extraEnv...))

		case "shell":
			if started {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			started = true
			ptySess, err := startAgentPTYSession(sessionCtx, shellOverride, hasPTY, ptyTerm, ptyCols, ptyRows, extraEnv)
			if err != nil {
				slog.Warn("启动 Agent 交互终端失败", "错误", err)
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				return
			}
			activeMu.Lock()
			activePTY = ptySess
			activeMu.Unlock()
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			doneCh = make(chan struct{})
			go func(sess agentPTYSession) {
				defer close(doneCh)
				defer func() {
					activeMu.Lock()
					activePTY = nil
					activeMu.Unlock()
					_ = sess.Close()
					_ = ch.Close()
				}()

				outputDone := make(chan struct{})
				go func() {
					defer close(outputDone)
					_, _ = io.Copy(ch, sess)
					_ = ch.CloseWrite()
				}()
				go func() {
					_, _ = io.Copy(sess, ch)
				}()

				code := sess.Wait()
				_ = sess.Close()
				<-outputDone
				sendSSHExitStatus(ch, code)
			}(ptySess)

		case "subsystem":
			if started {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			var p subsystemReqPayload
			if err := ssh.Unmarshal(req.Payload, &p); err != nil || p.Name != "sftp" {
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
				continue
			}
			started = true
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
			doneCh = make(chan struct{})
			go func() {
				defer close(doneCh)
				defer ch.Close()
				server, err := sftp.NewServer(ch, sftp.WindowsRootEnumeratesDrives())
				if err != nil {
					return
				}
				defer server.Close()
				stop := context.AfterFunc(sessionCtx, func() { _ = server.Close() })
				defer stop()
				_ = server.Serve()
			}()

		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}

	cancel()
	if doneCh != nil {
		<-doneCh
	}
}

func runAgentExec(ctx context.Context, ch ssh.Channel, shellOverride, command string, extraEnv []string) int {
	cmd := buildAgentExecCommand(ctx, shellOverride, command)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	cmd.Stdin = ch
	cmd.Stdout = ch
	cmd.Stderr = ch.Stderr()
	err := cmd.Run()
	_ = ch.CloseWrite()
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	return 1
}

type pipeAgentSession struct {
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stdout     io.ReadCloser
	stopCancel func() bool
	closeOnce  sync.Once
	waitOnce   sync.Once
	exitCode   int
}

func startPipeAgentSession(ctx context.Context, shell string, args []string, extraEnv []string) (agentPTYSession, error) {
	cmd := exec.Command(shell, args...)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = pr.Close()
		_ = pw.Close()
		return nil, err
	}
	sess := &pipeAgentSession{
		cmd:    cmd,
		stdin:  stdin,
		stdout: pr,
	}
	sess.stopCancel = context.AfterFunc(ctx, func() {
		_ = sess.Close()
	})
	go func() {
		sess.Wait()
		_ = pw.Close()
	}()
	return sess, nil
}

func (s *pipeAgentSession) Read(p []byte) (int, error) {
	return s.stdout.Read(p)
}

func (s *pipeAgentSession) Write(p []byte) (int, error) {
	return s.stdin.Write(p)
}

func (s *pipeAgentSession) Resize(_, _ uint32) error {
	return nil
}

func (s *pipeAgentSession) Wait() int {
	s.waitOnce.Do(func() {
		err := s.cmd.Wait()
		if err == nil {
			s.exitCode = 0
			return
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			s.exitCode = exitErr.ExitCode()
			return
		}
		s.exitCode = 1
	})
	return s.exitCode
}

func (s *pipeAgentSession) Close() error {
	s.closeOnce.Do(func() {
		if s.stopCancel != nil {
			s.stopCancel()
		}
		_ = s.stdin.Close()
		if s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		_ = s.stdout.Close()
	})
	return nil
}
