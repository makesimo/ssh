package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ssh-gateway/updater"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

const (
	defaultAgentDialTimeout   = 10 * time.Second
	defaultAgentReconnectMin  = 1 * time.Second
	defaultAgentReconnectMax  = 30 * time.Second
	defaultAgentIdleTimeout   = 60 * time.Second
	tunnelWebSocketReadLimit  = 1 << 20
	maxAgentConcurrentStreams = 128
)

var errTunnelAgentUninstalled = errors.New("tunnel agent uninstalled")

var defaultTunnelLANPrefixes = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
}

type TunnelAgentUninstallOptions struct {
	UninstallVNC bool `json:"uninstall_vnc"`
}

type TunnelAgentConfig struct {
	ServerURL              string
	Token                  string
	ClientID               string
	Hostname               string
	LocalIPs               []string
	Version                string
	AllowAll               bool
	AllowCIDRs             []string
	EnableSSH              bool
	SSHUser                string
	SSHPassword            string
	SSHAuthorizedKeys      string
	SSHHostKeyFile         string
	SSHShell               string
	EnableVNC              bool
	VNCPort                int
	VNCBinary              string
	VNCArgs                []string
	InsecureSkipVerify     bool
	DialTimeout            time.Duration
	ReconnectMin           time.Duration
	ReconnectMax           time.Duration
	IdleTimeout            time.Duration
	HTTPClient             *http.Client
	OnState                func(connected bool, err error)
	OnUninstall            func()
	OnUninstallWithOptions func(opts TunnelAgentUninstallOptions)
}

type directTCPIPPayload struct {
	DestAddr   string
	DestPort   uint32
	OriginAddr string
	OriginPort uint32
}

func normalizeTunnelWebSocketURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("网关地址不能为空")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("网关地址无效：%w", err)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("网关地址必须使用 http、https、ws 或 wss 协议")
	}
	if u.Host == "" {
		return "", fmt.Errorf("网关地址缺少主机名")
	}
	u.Fragment = ""
	u.RawQuery = ""
	p := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(p, "/api/public/tunnels/connect") && !strings.HasSuffix(p, "/api/tunnels/connect") {
		u.Path = p + "/api/public/tunnels/connect"
	} else {
		u.Path = p
	}
	return u.String(), nil
}

func parseExtraTunnelPrefixes(cidrs []string) ([]netip.Prefix, error) {
	prefixes := make([]netip.Prefix, 0, len(cidrs))
	for _, item := range cidrs {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			p, err := netip.ParsePrefix(item)
			if err != nil {
				return nil, fmt.Errorf("无效的允许网段 %q：%w", item, err)
			}
			prefixes = append(prefixes, p.Masked())
			continue
		}
		addr, err := netip.ParseAddr(item)
		if err != nil {
			return nil, fmt.Errorf("无效的允许地址 %q：%w", item, err)
		}
		addr = addr.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(addr, addr.BitLen()))
	}
	return prefixes, nil
}

func isAllowedTunnelTargetIP(addr netip.Addr, allowAll bool, extra []netip.Prefix) bool {
	if !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	if allowAll {
		return true
	}
	for _, p := range defaultTunnelLANPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	for _, p := range extra {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func generateEphemeralTunnelSigner() (ssh.Signer, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return ssh.NewSignerFromKey(priv)
}

// RunTunnelAgent 持续连接 SSH Gateway 并在断线后按退避间隔自动重连，直至 ctx 取消。
func RunTunnelAgent(ctx context.Context, cfg TunnelAgentConfig) error {
	wsURL, err := normalizeTunnelWebSocketURL(cfg.ServerURL)
	if err != nil {
		return err
	}
	cfg.Token = strings.TrimSpace(cfg.Token)
	if cfg.Token == "" {
		return fmt.Errorf("反连通道令牌不能为空")
	}
	extraPrefixes, err := parseExtraTunnelPrefixes(cfg.AllowCIDRs)
	if err != nil {
		return err
	}
	if cfg.Hostname == "" {
		if h, err := os.Hostname(); err == nil {
			cfg.Hostname = h
		}
	}
	cfg.ClientID = resolveAgentClientID(cfg.ClientID, cfg.Hostname)
	if cfg.Version == "" {
		cfg.Version = updater.Version
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = defaultAgentDialTimeout
	}
	if cfg.ReconnectMin <= 0 {
		cfg.ReconnectMin = defaultAgentReconnectMin
	}
	if cfg.ReconnectMax <= 0 {
		cfg.ReconnectMax = defaultAgentReconnectMax
	}
	if cfg.ReconnectMax < cfg.ReconnectMin {
		cfg.ReconnectMax = cfg.ReconnectMin
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = defaultAgentIdleTimeout
	}
	signer, err := generateEphemeralTunnelSigner()
	if err != nil {
		return err
	}
	agentSSH, err := newAgentSSHRuntime(cfg, signer, extraPrefixes)
	if err != nil {
		return err
	}
	if agentSSH != nil {
		slog.Info("Agent 内置 Go SSH 已启用", "虚拟地址", fmt.Sprintf("%s:%d", TunnelAgentSSHHost, TunnelAgentSSHPort), "主机指纹", agentSSH.Fingerprint())
	}
	agentVNC, err := newAgentVNCManager(cfg)
	if err != nil {
		return err
	}
	if agentVNC != nil {
		agentVNC.Start(ctx)
		defer agentVNC.Close()
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		if cfg.InsecureSkipVerify {
			transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
		}
		httpClient = &http.Client{Transport: transport}
	}

	backoff := cfg.ReconnectMin
	for {
		if ctx.Err() != nil {
			return nil
		}
		started := time.Now()
		err := runTunnelAgentOnce(ctx, wsURL, cfg, signer, agentSSH, agentVNC, httpClient, extraPrefixes)
		if errors.Is(err, errTunnelAgentUninstalled) {
			if cfg.OnState != nil {
				cfg.OnState(false, nil)
			}
			slog.Info("收到服务端卸载指令，反连通道程序已停止并退出")
			return nil
		}
		if ctx.Err() != nil {
			return nil
		}
		if time.Since(started) >= 5*time.Second {
			backoff = cfg.ReconnectMin
		}
		if cfg.OnState != nil {
			cfg.OnState(false, err)
		}
		slog.Warn("反连通道断开，稍后重连", "重试间隔", backoff.String(), "原因", err)
		timer := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
		backoff *= 2
		if backoff > cfg.ReconnectMax {
			backoff = cfg.ReconnectMax
		}
	}
}

func detectAgentLocalIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	privateIPs := []string{}
	otherIPs := []string{}
	seen := map[string]bool{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			addr, ok := netip.AddrFromSlice(ip)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if !addr.Is4() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || addr.IsUnspecified() || addr.IsMulticast() {
				continue
			}
			text := addr.String()
			if seen[text] {
				continue
			}
			seen[text] = true
			if addr.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(addr) {
				privateIPs = append(privateIPs, text)
			} else {
				otherIPs = append(otherIPs, text)
			}
		}
	}
	sort.Strings(privateIPs)
	sort.Strings(otherIPs)
	all := append(privateIPs, otherIPs...)
	if len(all) > 4 {
		all = all[:4]
	}
	return all
}

func runTunnelAgentOnce(ctx context.Context, wsURL string, cfg TunnelAgentConfig, signer ssh.Signer, agentSSH *agentSSHRuntime, agentVNC *agentVNCManager, httpClient *http.Client, extraPrefixes []netip.Prefix) error {
	dialCtx, dialCancel := context.WithTimeout(ctx, cfg.DialTimeout)
	defer dialCancel()
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+cfg.Token)
	if cfg.ClientID != "" {
		headers.Set("X-Tunnel-Client-ID", cfg.ClientID)
	}
	if cfg.Hostname != "" {
		headers.Set("X-Tunnel-Hostname", cfg.Hostname)
	}
	localIPs := cfg.LocalIPs
	if len(localIPs) == 0 {
		localIPs = detectAgentLocalIPs()
	}
	if len(localIPs) > 0 {
		headers.Set("X-Tunnel-Local-IPs", strings.Join(localIPs, ","))
	}
	headers.Set("X-Tunnel-OS", runtime.GOOS)
	headers.Set("X-Tunnel-Arch", runtime.GOARCH)
	if cfg.Version != "" {
		headers.Set("X-Tunnel-Version", cfg.Version)
	}
	initialVNCInstalled := probeLocalVNCInstalled(cfg, agentVNC)
	if initialVNCInstalled {
		headers.Set("X-Tunnel-VNC", "1")
	} else {
		headers.Set("X-Tunnel-VNC", "0")
	}
	ws, resp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPClient: httpClient,
		HTTPHeader: headers,
	})
	if err != nil {
		if resp != nil {
			return fmt.Errorf("连接网关失败（HTTP %d）：%w", resp.StatusCode, err)
		}
		return fmt.Errorf("连接网关失败：%w", err)
	}
	ws.SetReadLimit(tunnelWebSocketReadLimit)

	connCtx, connCancel := context.WithCancel(ctx)
	defer connCancel()
	defer ws.CloseNow()

	rawConn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
	_ = rawConn.SetDeadline(time.Now().Add(cfg.DialTimeout))
	serverConfig := &ssh.ServerConfig{NoClientAuth: true}
	serverConfig.AddHostKey(signer)
	sshConn, channels, requests, err := ssh.NewServerConn(rawConn, serverConfig)
	if err != nil {
		return fmt.Errorf("反连隧道握手失败：%w", err)
	}
	_ = rawConn.SetDeadline(time.Time{})
	defer sshConn.Close()

	if cfg.OnState != nil {
		cfg.OnState(true, nil)
	}
	slog.Info("反连通道已连接", "网关", wsURL)

	heartbeatCh := make(chan struct{}, 1)
	touchHeartbeat := func() {
		select {
		case heartbeatCh <- struct{}{}:
		default:
		}
	}

	var idleErr error
	var idleMu sync.Mutex
	if cfg.IdleTimeout > 0 {
		go func() {
			timer := time.NewTimer(cfg.IdleTimeout)
			defer timer.Stop()
			for {
				select {
				case <-connCtx.Done():
					return
				case <-heartbeatCh:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					timer.Reset(cfg.IdleTimeout)
				case <-timer.C:
					idleMu.Lock()
					idleErr = errors.New("心跳超时")
					idleMu.Unlock()
					connCancel()
					_ = sshConn.Close()
					return
				}
			}
		}()
	}

	var uninstalled atomic.Bool
	var wg sync.WaitGroup
	forwards := newAgentForwardManager(connCtx, sshConn)
	defer forwards.Close()

	var vncCacheMu sync.Mutex
	cachedVNCInstalled := initialVNCInstalled
	lastVNCCheck := time.Now()
	currentVNCInstalled := func() bool {
		vncCacheMu.Lock()
		defer vncCacheMu.Unlock()
		if time.Since(lastVNCCheck) >= 15*time.Second {
			cachedVNCInstalled = probeLocalVNCInstalled(cfg, agentVNC)
			lastVNCCheck = time.Now()
		}
		return cachedVNCInstalled
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		for req := range requests {
			switch req.Type {
			case tunnelKeepaliveRequest:
				touchHeartbeat()
				if req.WantReply {
					vncNow := currentVNCInstalled()
					_ = req.Reply(true, forwards.KeepaliveReplyJSON(vncNow))
				}
			case tunnelSyncForwardsRequest:
				touchHeartbeat()
				var specs []tunnelForwardSpec
				if err := json.Unmarshal(req.Payload, &specs); err != nil {
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
					continue
				}
				reports := forwards.Sync(specs)
				reply, _ := json.Marshal(reports)
				if req.WantReply {
					_ = req.Reply(true, reply)
				}
			case tunnelUninstallRequest, tunnelUninstallV2Request, tunnelUninstallLegacyRequest:
				touchHeartbeat()
				uninstalled.Store(true)
				opts := TunnelAgentUninstallOptions{UninstallVNC: true}
				if len(req.Payload) > 0 {
					_ = json.Unmarshal(req.Payload, &opts)
				}
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
				if cfg.OnUninstallWithOptions != nil {
					cfg.OnUninstallWithOptions(opts)
				}
				if cfg.OnUninstall != nil {
					cfg.OnUninstall()
				}
				time.Sleep(80 * time.Millisecond)
				connCancel()
				_ = sshConn.Close()
				return
			default:
				if req.WantReply {
					_ = req.Reply(false, nil)
				}
			}
		}
	}()

	slots := make(chan struct{}, maxAgentConcurrentStreams)
	wg.Add(1)
	go func() {
		defer wg.Done()
		for incoming := range channels {
			touchHeartbeat()
			if incoming.ChannelType() != "direct-tcpip" {
				_ = incoming.Reject(ssh.Prohibited, "only direct-tcpip is permitted")
				continue
			}
			select {
			case slots <- struct{}{}:
			default:
				_ = incoming.Reject(ssh.ResourceShortage, "too many concurrent streams")
				continue
			}
			wg.Add(1)
			go func(ch ssh.NewChannel) {
				defer wg.Done()
				defer func() { <-slots }()
				handleTunnelDirectTCPIP(connCtx, ch, cfg.DialTimeout, cfg.AllowAll, extraPrefixes, agentSSH, agentVNC)
			}(incoming)
		}
	}()

	waitErr := sshConn.Wait()
	connCancel()
	wg.Wait()

	if uninstalled.Load() {
		return errTunnelAgentUninstalled
	}
	idleMu.Lock()
	if idleErr != nil {
		waitErr = idleErr
	}
	idleMu.Unlock()
	if waitErr == nil {
		return io.EOF
	}
	return waitErr
}

func dialAllowedLANTarget(ctx context.Context, host string, port uint32, timeout time.Duration, allowAll bool, extra []netip.Prefix) (net.Conn, error) {
	if port < 1 || port > 65535 || strings.TrimSpace(host) == "" {
		return nil, fmt.Errorf("无效的目标地址")
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dialer := &net.Dialer{Timeout: timeout}

	if addr, err := netip.ParseAddr(host); err == nil {
		if !isAllowedTunnelTargetIP(addr, allowAll, extra) {
			return nil, fmt.Errorf("目标地址 %s 不在允许的本机/局域网范围内", addr.String())
		}
		return dialer.DialContext(dialCtx, "tcp", net.JoinHostPort(addr.Unmap().String(), strconv.FormatUint(uint64(port), 10)))
	}

	resolved, err := net.DefaultResolver.LookupNetIP(dialCtx, "ip", host)
	if err != nil || len(resolved) == 0 {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("无法解析目标主机 %s", host)
	}
	var allowed []netip.Addr
	for _, ip := range resolved {
		if isAllowedTunnelTargetIP(ip, allowAll, extra) {
			allowed = append(allowed, ip.Unmap())
		}
	}
	if len(allowed) == 0 {
		return nil, fmt.Errorf("目标主机 %s 解析结果不在允许的本机/局域网范围内", host)
	}
	var lastErr error
	for _, ip := range allowed {
		conn, err := dialer.DialContext(dialCtx, "tcp", net.JoinHostPort(ip.String(), strconv.FormatUint(uint64(port), 10)))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func handleTunnelDirectTCPIP(ctx context.Context, incoming ssh.NewChannel, timeout time.Duration, allowAll bool, extra []netip.Prefix, agentSSH *agentSSHRuntime, agentVNC *agentVNCManager) {
	var payload directTCPIPPayload
	if err := ssh.Unmarshal(incoming.ExtraData(), &payload); err != nil {
		_ = incoming.Reject(ssh.ConnectionFailed, "invalid direct-tcpip payload")
		return
	}
	if strings.EqualFold(strings.TrimSpace(payload.DestAddr), TunnelAgentSSHHost) {
		switch payload.DestPort {
		case TunnelAgentSSHPort:
			if agentSSH == nil {
				_ = incoming.Reject(ssh.Prohibited, "agent built-in SSH is not enabled")
				return
			}
			channel, requests, err := incoming.Accept()
			if err != nil {
				return
			}
			go ssh.DiscardRequests(requests)
			origin := payload.OriginAddr
			if origin != "" && payload.OriginPort > 0 {
				origin = net.JoinHostPort(origin, strconv.FormatUint(uint64(payload.OriginPort), 10))
			}
			serveAgentSSHChannel(ctx, channel, origin, agentSSH)
			return
		case TunnelAgentVNCPort:
			if agentVNC == nil {
				_ = incoming.Reject(ssh.Prohibited, "agent VNC is not enabled")
				return
			}
			targetConn, err := agentVNC.Dial(ctx, timeout)
			if err != nil {
				_ = incoming.Reject(ssh.ConnectionFailed, err.Error())
				return
			}
			bridgeDirectTCPIPChannel(ctx, incoming, targetConn)
			return
		default:
			_ = incoming.Reject(ssh.Prohibited, "unsupported agent internal port")
			return
		}
	}
	targetConn, err := dialAllowedLANTarget(ctx, payload.DestAddr, payload.DestPort, timeout, allowAll, extra)
	if err != nil {
		_ = incoming.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	bridgeDirectTCPIPChannel(ctx, incoming, targetConn)
}

func bridgeDirectTCPIPChannel(ctx context.Context, incoming ssh.NewChannel, targetConn net.Conn) {
	defer targetConn.Close()
	stop := context.AfterFunc(ctx, func() { _ = targetConn.Close() })
	defer stop()

	channel, requests, err := incoming.Accept()
	if err != nil {
		return
	}
	defer channel.Close()
	go ssh.DiscardRequests(requests)

	var copyWG sync.WaitGroup
	copyWG.Add(2)
	go func() {
		defer copyWG.Done()
		_, _ = io.Copy(targetConn, channel)
		if tcp, ok := targetConn.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	}()
	go func() {
		defer copyWG.Done()
		_, _ = io.Copy(channel, targetConn)
		_ = channel.CloseWrite()
	}()
	copyWG.Wait()
}

type agentForwardEntry struct {
	spec     tunnelForwardSpec
	listener net.Listener
	cancel   context.CancelFunc
	conns    atomic.Int64
	errMsg   string
}

type agentForwardManager struct {
	parent  context.Context
	sshConn *ssh.ServerConn
	mu      sync.Mutex
	entries map[string]*agentForwardEntry
	closed  bool
	slots   chan struct{}
	wg      sync.WaitGroup
}

func newAgentForwardManager(parent context.Context, sshConn *ssh.ServerConn) *agentForwardManager {
	return &agentForwardManager{
		parent:  parent,
		sshConn: sshConn,
		entries: make(map[string]*agentForwardEntry),
		slots:   make(chan struct{}, maxTunnelForwardStreams),
	}
}

func (m *agentForwardManager) Sync(specs []tunnelForwardSpec) []tunnelForwardReport {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	desired := make(map[string]tunnelForwardSpec, len(specs))
	for _, spec := range specs {
		if spec.ID == "" || spec.ListenPort < 1 || spec.ListenPort > 65535 {
			continue
		}
		if spec.ListenHost != "0.0.0.0" {
			spec.ListenHost = "127.0.0.1"
		}
		desired[spec.ID] = spec
	}
	// 关闭已移除或监听地址/端口发生变化的监听器。
	for id, entry := range m.entries {
		next, ok := desired[id]
		if !ok || next.ListenHost != entry.spec.ListenHost || next.ListenPort != entry.spec.ListenPort {
			if entry.cancel != nil {
				entry.cancel()
			}
			if entry.listener != nil {
				_ = entry.listener.Close()
			}
			delete(m.entries, id)
		}
	}
	// 启动新增或之前失败待重试的监听器。
	for _, spec := range specs {
		norm, ok := desired[spec.ID]
		if !ok {
			continue
		}
		if cur, exists := m.entries[norm.ID]; exists && cur.listener != nil {
			cur.spec.Revision = norm.Revision
			continue
		}
		bindAddr := net.JoinHostPort(norm.ListenHost, strconv.Itoa(norm.ListenPort))
		ln, err := net.Listen("tcp", bindAddr)
		if err != nil {
			slog.Warn("反连通道下发端口监听失败", "规则", norm.ID, "地址", bindAddr, "错误", err)
			m.entries[norm.ID] = &agentForwardEntry{
				spec:   norm,
				errMsg: err.Error(),
			}
			continue
		}
		entryCtx, entryCancel := context.WithCancel(m.parent)
		entry := &agentForwardEntry{
			spec:     norm,
			listener: ln,
			cancel:   entryCancel,
		}
		m.entries[norm.ID] = entry
		slog.Info("反连通道下发端口已开始监听", "规则", norm.ID, "地址", bindAddr)
		m.wg.Add(1)
		go m.acceptLoop(entryCtx, entry)
	}
	return m.reportsLocked()
}

func (m *agentForwardManager) acceptLoop(ctx context.Context, entry *agentForwardEntry) {
	defer m.wg.Done()
	stop := context.AfterFunc(ctx, func() { _ = entry.listener.Close() })
	defer stop()
	for {
		conn, err := entry.listener.Accept()
		if err != nil {
			return
		}
		select {
		case m.slots <- struct{}{}:
		default:
			_ = conn.Close()
			continue
		}
		m.wg.Add(1)
		go func(c net.Conn) {
			defer m.wg.Done()
			defer func() { <-m.slots }()
			m.pipeToGateway(ctx, entry, c)
		}(conn)
	}
}

func (m *agentForwardManager) pipeToGateway(ctx context.Context, entry *agentForwardEntry, localConn net.Conn) {
	defer localConn.Close()
	payload, _ := json.Marshal(struct {
		ForwardID string `json:"forward_id"`
	}{ForwardID: entry.spec.ID})
	ch, reqs, err := m.sshConn.OpenChannel(tunnelForwardChannelType, payload)
	if err != nil {
		return
	}
	defer ch.Close()
	go ssh.DiscardRequests(reqs)

	entry.conns.Add(1)
	defer entry.conns.Add(-1)

	stop := context.AfterFunc(ctx, func() {
		_ = localConn.Close()
		_ = ch.Close()
	})
	defer stop()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(ch, localConn)
		_ = ch.CloseWrite()
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(localConn, ch)
		if tcp, ok := localConn.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	}()
	wg.Wait()
}

func (m *agentForwardManager) reportsLocked() []tunnelForwardReport {
	out := make([]tunnelForwardReport, 0, len(m.entries))
	for _, entry := range m.entries {
		if entry.listener == nil {
			out = append(out, tunnelForwardReport{
				ID:     entry.spec.ID,
				Status: "error",
				Error:  entry.errMsg,
			})
			continue
		}
		out = append(out, tunnelForwardReport{
			ID:          entry.spec.ID,
			Status:      "running",
			Connections: int(entry.conns.Load()),
		})
	}
	return out
}

type tunnelKeepaliveReply struct {
	Forwards     []tunnelForwardReport `json:"forwards,omitempty"`
	VNCInstalled *bool                 `json:"vnc_installed,omitempty"`
}

func (m *agentForwardManager) ReportsJSON() []byte {
	m.mu.Lock()
	reports := m.reportsLocked()
	m.mu.Unlock()
	if len(reports) == 0 {
		return nil
	}
	raw, _ := json.Marshal(reports)
	return raw
}

func (m *agentForwardManager) KeepaliveReplyJSON(vncInstalled bool) []byte {
	m.mu.Lock()
	reports := m.reportsLocked()
	m.mu.Unlock()
	v := vncInstalled
	raw, _ := json.Marshal(tunnelKeepaliveReply{
		Forwards:     reports,
		VNCInstalled: &v,
	})
	return raw
}

func (m *agentForwardManager) Close() {
	m.mu.Lock()
	m.closed = true
	entries := make([]*agentForwardEntry, 0, len(m.entries))
	for id, entry := range m.entries {
		entries = append(entries, entry)
		delete(m.entries, id)
	}
	m.mu.Unlock()
	for _, entry := range entries {
		if entry.cancel != nil {
			entry.cancel()
		}
		if entry.listener != nil {
			_ = entry.listener.Close()
		}
	}
	m.wg.Wait()
}
