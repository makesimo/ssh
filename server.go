package gateway

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

const handshakeTimeout = 10 * time.Second

type Server struct {
	store  *Store
	signer ssh.Signer
	active atomic.Int64
}

func (s *Server) Active() int64 { return s.active.Load() }

func NewServer(store *Store, signer ssh.Signer) *Server {
	return &Server{store: store, signer: signer}
}

// Serve 接管监听器；取消上下文时关闭监听器及全部已有连接。
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	ctx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	defer workers.Wait()
	defer cancel()
	stop := context.AfterFunc(ctx, func() { listener.Close() })
	defer stop()
	defer listener.Close()
	slots := make(chan struct{}, 64)
	for {
		conn, err := listener.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		select {
		case slots <- struct{}{}:
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer func() { <-slots }()
				s.handle(ctx, conn)
			}()
		default:
			conn.Close()
		}
	}
}

func (s *Server) handle(parent context.Context, conn net.Conn) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(handshakeTimeout))
	var selected record
	source := conn.RemoteAddr()
	config := &ssh.ServerConfig{
		MaxAuthTries: 3,
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			r, originalSource, err := s.store.authenticateTerminalSource(ctx, meta.User(), password, meta.RemoteAddr())
			if err != nil {
				return nil, ErrDenied
			}
			selected = r
			source = originalSource
			return &ssh.Permissions{}, nil
		},
	}
	config.AddHostKey(s.signer)
	down, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		s.store.logEvent("", conn.RemoteAddr().String(), "SSH 认证或握手失败")
		return
	}
	defer down.Close()
	conn.SetDeadline(time.Time{})
	go func() { down.Wait(); cancel() }()
	go ssh.DiscardRequests(requests) // 禁止远程端口转发等全局请求。

	// 认证后重新检查一次，避免握手期间修改配置后仍能连接。
	if !s.unchanged(ctx, selected, source) {
		return
	}
	go s.watch(ctx, cancel, selected, source)
	up, err := s.store.dial(ctx, selected)
	if err != nil {
		slog.Info("目标 SSH 连接失败", "目标", selected.ID, "错误", err)
		s.store.logEvent(selected.ID, source.String(), "目标 SSH 连接失败")
		return
	}
	defer up.Close()
	go func() { up.Wait(); cancel() }()
	s.active.Add(1)
	untrack := s.store.trackSSHConnection(selected.ID)
	defer untrack()
	defer s.active.Add(-1)
	s.store.logEvent(selected.ID, source.String(), "SSH 中转已连接")
	defer s.store.logEvent(selected.ID, source.String(), "SSH 中转已断开")

	var sessions sync.WaitGroup
	defer sessions.Wait()
	// 必须先关闭两端，才能等待可能阻塞于读写的会话。
	defer down.Close()
	defer up.Close()
	slots := make(chan struct{}, 16)
	for channel := range channels {
		if channel.ChannelType() != "session" {
			channel.Reject(ssh.Prohibited, "仅允许 SSH 会话")
			continue
		}
		select {
		case slots <- struct{}{}:
			sessions.Add(1)
			go func() {
				defer sessions.Done()
				defer func() { <-slots }()
				bridge(channel, up)
			}()
		default:
			channel.Reject(ssh.ResourceShortage, "会话数量已达上限")
		}
	}
}

// SQLite 允许命令行与服务分别运行；配置变更最多一秒内断开旧连接。
func (s *Server) watch(ctx context.Context, cancel context.CancelFunc, selected record, source net.Addr) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !s.unchanged(ctx, selected, source) {
				cancel()
				return
			}
		}
	}
}

func (s *Server) unchanged(ctx context.Context, selected record, source net.Addr) bool {
	current, err := s.store.getRaw(ctx, "id", selected.ID)
	if err != nil {
		return false
	}
	if selected.relayID != "" {
		secrets, e := s.store.savedSecrets(current)
		if e != nil {
			return false
		}
		enabled := false
		for _, relay := range current.Relays {
			if relay.ID == selected.relayID && relay.Active() && relay.LoginID == selected.loginID {
				enabled = true
				current.hash = secrets.Relays[relay.ID]
			}
		}
		if !enabled {
			return false
		}
	}
	// 哈希还用于区分删除后用同一 ID 重建的目标，避免修订号重新从 1 开始。
	if !((!selected.isRelay || selected.relayID != "" || current.RelayExpiresAt == nil || time.Now().Before(*current.RelayExpiresAt)) && current.Enabled && current.Revision == selected.Revision && bytes.Equal(current.hash, selected.hash) && s.store.sourceAllowed(ctx, current.Target, source)) {
		return false
	}
	if current.TunnelID != selected.TunnelID {
		return false
	}
	if current.TunnelID != "" {
		enabled, rev, tErr := s.store.tunnelState(ctx, current.TunnelID)
		if tErr != nil || !enabled || rev != selected.tunnelRevision {
			return false
		}
	}
	if current.JumpTargetID == "" {
		return len(selected.jumpChain) == 0
	}
	if len(selected.jumpChain) == 0 {
		return false
	}
	nextID := current.JumpTargetID
	for _, expected := range selected.jumpChain {
		if nextID != expected.id {
			return false
		}
		hop, hopErr := s.store.getRaw(ctx, "id", expected.id)
		if hopErr != nil || !hop.Enabled || hop.Revision != expected.revision || !bytes.Equal(hop.hash, expected.hash) || hop.TunnelID != expected.tunnelID {
			return false
		}
		if hop.TunnelID != "" {
			enabled, rev, tErr := s.store.tunnelState(ctx, hop.TunnelID)
			if tErr != nil || !enabled || rev != expected.tunnelRevision {
				return false
			}
		}
		nextID = hop.JumpTargetID
	}
	return nextID == ""
}

func dialOverSSH(ctx context.Context, client *ssh.Client, address string) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	return client.DialContext(dialCtx, "tcp", address)
}

func (s *Store) dialJumpChain(ctx context.Context, selfID, jumpTargetID string) (*ssh.Client, func(), error) {
	visited := map[string]bool{}
	if selfID != "" {
		visited[selfID] = true
	}
	var hops []record
	nextID := jumpTargetID
	for depth := 0; nextID != ""; depth++ {
		if depth >= maxJumpDepth {
			return nil, nil, fail(400, "中转连接层级过多（最多 8 层）")
		}
		if visited[nextID] {
			return nil, nil, fail(400, "中转连接不能形成循环")
		}
		visited[nextID] = true
		hop, err := s.getRaw(ctx, "id", nextID)
		if err != nil || !hop.Enabled {
			return nil, nil, fail(400, "中转连接已禁用或不存在")
		}
		hops = append(hops, hop)
		nextID = hop.JumpTargetID
	}
	if len(hops) == 0 {
		return nil, nil, fail(400, "中转连接已禁用或不存在")
	}
	// 先连接最外层中转连接，再逐跳建立隧道。
	var opened []*ssh.Client
	var closeOnce sync.Once
	closeAll := func() {
		closeOnce.Do(func() {
			for i := len(opened) - 1; i >= 0; i-- {
				opened[i].Close()
			}
		})
	}
	var current *ssh.Client
	for i := len(hops) - 1; i >= 0; i-- {
		hop := hops[i]
		auth, err := s.targetAuth(hop)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		addr := net.JoinHostPort(hop.Host, strconv.Itoa(hop.Port))
		var client *ssh.Client
		if current == nil {
			if hop.TunnelID != "" {
				var conn net.Conn
				conn, err = s.dialTunnelTCP(ctx, hop.TunnelID, addr)
				if err == nil {
					client, err = dialSSHConn(ctx, conn, addr, hop.User, auth, hop.HostFingerprint, hop.LegacySSH, nil)
				}
			} else {
				client, err = dialSSH(ctx, addr, hop.User, auth, hop.HostFingerprint, hop.LegacySSH)
			}
		} else {
			var conn net.Conn
			conn, err = dialOverSSH(ctx, current, addr)
			if err == nil {
				client, err = dialSSHConn(ctx, conn, addr, hop.User, auth, hop.HostFingerprint, hop.LegacySSH, nil)
			}
		}
		if err != nil {
			closeAll()
			return nil, nil, fmt.Errorf("中转连接失败：%w", err)
		}
		opened = append(opened, client)
		current = client
	}
	return current, closeAll, nil
}

func (s *Store) dial(ctx context.Context, r record) (*ssh.Client, error) {
	auth, err := s.targetAuth(r)
	if err != nil {
		return nil, err
	}
	address := net.JoinHostPort(r.Host, strconv.Itoa(r.Port))
	if r.TunnelID != "" {
		conn, err := s.dialTunnelTCP(ctx, r.TunnelID, address)
		if err != nil {
			return nil, err
		}
		return dialSSHConn(ctx, conn, address, r.User, auth, r.HostFingerprint, r.LegacySSH, nil)
	}
	if r.JumpTargetID == "" {
		return dialSSH(ctx, address, r.User, auth, r.HostFingerprint, r.LegacySSH)
	}
	jumpClient, closeJump, err := s.dialJumpChain(ctx, r.ID, r.JumpTargetID)
	if err != nil {
		return nil, err
	}
	conn, err := dialOverSSH(ctx, jumpClient, address)
	if err != nil {
		closeJump()
		return nil, err
	}
	return dialSSHConn(ctx, conn, address, r.User, auth, r.HostFingerprint, r.LegacySSH, closeJump)
}

func mergeAlgorithms(groups ...[]string) []string {
	seen := make(map[string]struct{})
	var merged []string
	for _, group := range groups {
		for _, item := range group {
			if _, ok := seen[item]; ok {
				continue
			}
			seen[item] = struct{}{}
			merged = append(merged, item)
		}
	}
	return merged
}

func applySSHAlgorithms(config *ssh.ClientConfig, legacySSH bool) {
	if !legacySSH {
		return
	}
	supported := ssh.SupportedAlgorithms()
	insecure := ssh.InsecureAlgorithms()
	config.KeyExchanges = mergeAlgorithms(supported.KeyExchanges, insecure.KeyExchanges)
	config.Ciphers = mergeAlgorithms(supported.Ciphers, insecure.Ciphers)
	config.MACs = mergeAlgorithms(supported.MACs, insecure.MACs)
	config.HostKeyAlgorithms = mergeAlgorithms(supported.HostKeys, insecure.HostKeys)
}

func dialSSH(ctx context.Context, address, user string, auth []ssh.AuthMethod, fingerprint string, legacySSH bool) (*ssh.Client, error) {
	dialer := net.Dialer{Timeout: handshakeTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	return dialSSHConn(ctx, conn, address, user, auth, fingerprint, legacySSH, nil)
}

func dialSSHConn(ctx context.Context, conn net.Conn, address, user string, auth []ssh.AuthMethod, fingerprint string, legacySSH bool, cleanup func()) (*ssh.Client, error) {
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	conn.SetDeadline(time.Now().Add(handshakeTimeout))
	config := &ssh.ClientConfig{
		User: user,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if fingerprint != "" && ssh.FingerprintSHA256(key) != fingerprint {
				return fmt.Errorf("目标 SSH 主机指纹不匹配")
			}
			return nil
		},
	}
	applySSHAlgorithms(config, legacySSH)
	clientConn, channels, requests, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		stop()
		conn.Close()
		if cleanup != nil {
			cleanup()
		}
		return nil, err
	}
	conn.SetDeadline(time.Time{})
	client := ssh.NewClient(clientConn, channels, requests)
	go func() {
		client.Wait()
		stop()
		if cleanup != nil {
			cleanup()
		}
	}()
	return client, nil
}

// CheckTarget 测试目标认证信息和主机指纹，不执行远程命令。
func (s *Store) CheckTarget(ctx context.Context, id string) error {
	r, err := s.get(ctx, "id", id)
	if err != nil {
		return err
	}
	client, err := s.dial(ctx, r)
	if err != nil {
		return err
	}
	return client.Close()
}

// DraftTestInput 描述连接编辑器中尚未保存（或已部分修改）的目标连接测试参数。
type DraftTestInput struct {
	TargetID            string `json:"target_id"`
	LoginID             string `json:"login_id"`
	Host                string `json:"host"`
	Port                int    `json:"port"`
	JumpTargetID        string `json:"jump_target_id"`
	TunnelID            string `json:"tunnel_id"`
	HostFingerprint     string `json:"host_fingerprint"`
	LegacySSH           bool   `json:"legacy_ssh,omitempty"`
	User                string `json:"user"`
	AuthType            string `json:"auth_type"`
	CredentialTargetID  string `json:"credential_target_id"`
	CredentialLoginID   string `json:"credential_login_id"`
	TargetPassword      string `json:"target_password"`
	TargetPrivateKey    string `json:"target_private_key"`
	TargetKeyPassphrase string `json:"target_key_passphrase"`
}

func (s *Store) draftAuthMethod(ctx context.Context, in DraftTestInput) ([]ssh.AuthMethod, error) {
	if strings.TrimSpace(in.CredentialTargetID) != "" {
		sec, err := s.resolveReferencedSecret(ctx, in.CredentialTargetID, in.CredentialLoginID)
		if err != nil {
			return nil, err
		}
		if sec.AuthType == "password" {
			if sec.Password == "" {
				return nil, fmt.Errorf("所引用的来源机器密码无效")
			}
			return passwordAuthMethods(sec.Password), nil
		}
		signer, err := parseTargetKey(sec.PrivateKey, sec.Passphrase)
		if err != nil {
			return nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}
	kind := authType(in.AuthType)
	var saved *loginSecret
	loadSaved := func() (*loginSecret, error) {
		if saved != nil {
			return saved, nil
		}
		if strings.TrimSpace(in.TargetID) == "" {
			return nil, nil
		}
		rec, err := s.getRaw(ctx, "id", strings.TrimSpace(in.TargetID))
		if err != nil {
			return nil, err
		}
		sec, err := s.resolveLoginSecret(ctx, rec, strings.TrimSpace(in.LoginID))
		if err != nil {
			return nil, nil
		}
		copySec := sec
		saved = &copySec
		return saved, nil
	}

	switch kind {
	case "password":
		password := in.TargetPassword
		if password == "" {
			sec, err := loadSaved()
			if err != nil {
				return nil, err
			}
			if sec != nil && sec.AuthType == "password" {
				password = sec.Password
			}
		}
		if password == "" && isTunnelAgentSSHTarget(in.TunnelID, in.Host) {
			token, err := s.RevealTunnelToken(ctx, in.TunnelID)
			if err != nil {
				return nil, err
			}
			password = token
		}
		if password == "" {
			return nil, fmt.Errorf("请填写目标密码")
		}
		return passwordAuthMethods(password), nil
	case "private_key":
		privateKey := strings.TrimSpace(in.TargetPrivateKey)
		passphrase := in.TargetKeyPassphrase
		if privateKey == "" {
			sec, err := loadSaved()
			if err != nil {
				return nil, err
			}
			if sec != nil && sec.AuthType == "private_key" {
				privateKey = sec.PrivateKey
				if passphrase == "" {
					passphrase = sec.Passphrase
				}
			}
		}
		if privateKey == "" {
			return nil, fmt.Errorf("请填写目标私钥")
		}
		signer, err := parseTargetKey(privateKey, passphrase)
		if err != nil {
			return nil, err
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	default:
		return nil, fmt.Errorf("不支持的目标认证方式")
	}
}

// CheckTargetDraft 测试编辑器中的草稿连接配置（无需先保存），成功时返回探测到的主机指纹。
func (s *Store) CheckTargetDraft(ctx context.Context, in DraftTestInput) (string, error) {
	in.Host = strings.TrimSpace(in.Host)
	in.User = strings.TrimSpace(in.User)
	in.JumpTargetID = strings.TrimSpace(in.JumpTargetID)
	in.TunnelID = strings.TrimSpace(in.TunnelID)
	in.HostFingerprint = strings.TrimSpace(in.HostFingerprint)
	if in.Host == "" || strings.ContainsAny(in.Host, " \t\r\n/[]") || in.Port < 1 || in.Port > 65535 {
		return "", fmt.Errorf("请填写有效的主机和端口")
	}
	if in.User == "" {
		return "", fmt.Errorf("请填写目标用户名")
	}
	if in.TunnelID != "" && in.JumpTargetID != "" {
		return "", fmt.Errorf("反连通道和中转连接不能同时指定")
	}
	if in.JumpTargetID != "" && !identifier.MatchString(in.JumpTargetID) {
		return "", fmt.Errorf("所选中转连接无效")
	}
	if in.TunnelID != "" && !identifier.MatchString(in.TunnelID) {
		return "", fmt.Errorf("所选反连通道无效")
	}
	if in.HostFingerprint != "" {
		fp, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(in.HostFingerprint, "SHA256:"))
		if !strings.HasPrefix(in.HostFingerprint, "SHA256:") || err != nil || len(fp) != 32 {
			return "", fmt.Errorf("目标主机指纹格式无效，应为 SHA256:...")
		}
	}
	auth, err := s.draftAuthMethod(ctx, in)
	if err != nil {
		return "", err
	}

	address := net.JoinHostPort(in.Host, strconv.Itoa(in.Port))
	var conn net.Conn
	var cleanup func()
	if in.TunnelID != "" {
		conn, err = s.dialTunnelTCP(ctx, in.TunnelID, address)
		if err != nil {
			return "", err
		}
	} else if in.JumpTargetID != "" {
		jumpClient, closeJump, jerr := s.dialJumpChain(ctx, strings.TrimSpace(in.TargetID), in.JumpTargetID)
		if jerr != nil {
			return "", jerr
		}
		conn, err = dialOverSSH(ctx, jumpClient, address)
		if err != nil {
			closeJump()
			return "", err
		}
		cleanup = closeJump
	} else {
		dialer := net.Dialer{Timeout: handshakeTimeout}
		conn, err = dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return "", err
		}
	}

	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(handshakeTimeout))
	var observedFP string
	config := &ssh.ClientConfig{
		User: in.User,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			observedFP = ssh.FingerprintSHA256(key)
			if in.HostFingerprint != "" && observedFP != in.HostFingerprint {
				return fmt.Errorf("目标 SSH 主机指纹不匹配")
			}
			return nil
		},
	}
	applySSHAlgorithms(config, in.LegacySSH)
	clientConn, channels, requests, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		conn.Close()
		if cleanup != nil {
			cleanup()
		}
		return "", err
	}
	client := ssh.NewClient(clientConn, channels, requests)
	_ = client.Close()
	if cleanup != nil {
		cleanup()
	}
	return observedFP, nil
}

func bridge(incoming ssh.NewChannel, client *ssh.Client) {
	up, upRequests, err := client.OpenChannel("session", incoming.ExtraData())
	if err != nil {
		incoming.Reject(ssh.ConnectionFailed, "无法打开目标会话")
		return
	}
	defer up.Close()
	down, downRequests, err := incoming.Accept()
	if err != nil {
		return
	}
	defer down.Close()
	var requestReply sync.Mutex
	var input sync.WaitGroup
	input.Add(2)
	go func() {
		defer input.Done()
		io.Copy(up, down)
		up.CloseWrite()
	}()
	go func() {
		defer input.Done()
		for request := range downRequests {
			requestReply.Lock()
			allowed := false
			switch request.Type {
			case "pty-req", "window-change", "shell", "exec", "signal", "env":
				allowed = true
			case "subsystem":
				var subsystem struct{ Name string }
				allowed = ssh.Unmarshal(request.Payload, &subsystem) == nil && subsystem.Name == "sftp"
			}
			ok := false
			if allowed {
				ok, _ = up.SendRequest(request.Type, request.WantReply, request.Payload)
			}
			if request.WantReply {
				request.Reply(ok, nil)
			}
			requestReply.Unlock()
		}
		// 客户端提前关闭会话时，也关闭对应的目标会话。
		up.Close()
	}()
	var output sync.WaitGroup
	output.Add(3)
	go func() { defer output.Done(); io.Copy(down, up) }()
	go func() { defer output.Done(); io.Copy(down.Stderr(), up.Stderr()) }()
	go func() {
		defer output.Done()
		for request := range upRequests {
			ok := false
			switch request.Type {
			case "exit-status", "exit-signal", "xon-xoff":
				ok, _ = down.SendRequest(request.Type, request.WantReply, request.Payload)
			}
			if request.WantReply {
				request.Reply(ok, nil)
			}
		}
	}()
	// 输出和退出码全部转发后才关闭下游，避免尾部输出丢失。
	output.Wait()
	// 快速命令可能在 exec 确认转发前结束；先发完确认，再关闭客户端通道。
	requestReply.Lock()
	down.Close()
	requestReply.Unlock()
	up.Close()
	input.Wait()
}

// ProbeFingerprint 仅探测主机公钥，在密码认证前断开，不自动信任该公钥。
func ProbeFingerprint(ctx context.Context, address string) (string, error) {
	conn, err := (&net.Dialer{Timeout: handshakeTimeout}).DialContext(ctx, "tcp", address)
	if err != nil {
		return "", err
	}
	return probeFingerprintConn(ctx, conn, address, false)
}

func (s *Store) ProbeFingerprintVia(ctx context.Context, jumpTargetID, address string) (string, error) {
	return s.ProbeFingerprintRoute(ctx, jumpTargetID, "", address)
}

func (s *Store) ProbeFingerprintRoute(ctx context.Context, jumpTargetID, tunnelID, address string) (string, error) {
	return s.ProbeFingerprintRouteWithOptions(ctx, jumpTargetID, tunnelID, address, false)
}

func (s *Store) ProbeFingerprintRouteWithOptions(ctx context.Context, jumpTargetID, tunnelID, address string, legacySSH bool) (string, error) {
	if tunnelID != "" && jumpTargetID != "" {
		return "", fail(400, "反连通道和中转连接不能同时指定")
	}
	if tunnelID != "" {
		conn, err := s.dialTunnelTCP(ctx, tunnelID, address)
		if err != nil {
			return "", err
		}
		return probeFingerprintConn(ctx, conn, address, legacySSH)
	}
	if jumpTargetID == "" {
		dialer := net.Dialer{Timeout: handshakeTimeout}
		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return "", err
		}
		return probeFingerprintConn(ctx, conn, address, legacySSH)
	}
	jumpClient, closeJump, err := s.dialJumpChain(ctx, "", jumpTargetID)
	if err != nil {
		return "", err
	}
	defer closeJump()
	conn, err := dialOverSSH(ctx, jumpClient, address)
	if err != nil {
		return "", err
	}
	return probeFingerprintConn(ctx, conn, address, legacySSH)
}

func probeFingerprintConn(ctx context.Context, conn net.Conn, address string, legacySSH bool) (string, error) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(handshakeTimeout))
	var fingerprint string
	observed := errors.New("已读取主机指纹")
	config := &ssh.ClientConfig{
		User: "fingerprint-probe",
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			fingerprint = ssh.FingerprintSHA256(key)
			return observed
		},
	}
	applySSHAlgorithms(config, legacySSH)
	_, _, _, err := ssh.NewClientConn(conn, address, config)
	if fingerprint != "" && errors.Is(err, observed) {
		return fingerprint, nil
	}
	return "", err
}
