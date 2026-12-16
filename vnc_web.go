package gateway

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
)

const vncWebSocketReadLimit = 4 << 20

func resolveTargetVNCAddress(t Target) (host string, port int) {
	port = t.VNCPort
	if port <= 0 {
		port = TunnelAgentVNCPort
	}
	host = strings.TrimSpace(t.VNCHost)
	if host != "" {
		return host, port
	}
	if t.TunnelID != "" {
		if strings.EqualFold(strings.TrimSpace(t.Host), TunnelAgentSSHHost) {
			return TunnelAgentSSHHost, port
		}
		return strings.TrimSpace(t.Host), port
	}
	return "127.0.0.1", port
}

func (s *Store) dialTargetVNC(ctx context.Context, r record) (net.Conn, func(), error) {
	host, port := resolveTargetVNCAddress(r.Target)
	address := net.JoinHostPort(host, strconv.Itoa(port))
	if r.TunnelID != "" {
		conn, err := s.dialTunnelTCP(ctx, r.TunnelID, address)
		if err != nil {
			return nil, nil, err
		}
		return conn, func() { _ = conn.Close() }, nil
	}
	client, err := s.dial(ctx, r)
	if err != nil {
		return nil, nil, err
	}
	conn, err := dialOverSSH(ctx, client, address)
	if err != nil {
		_ = client.Close()
		return nil, nil, err
	}
	cleanup := func() {
		_ = conn.Close()
		_ = client.Close()
	}
	return conn, cleanup, nil
}

func (web *Web) vnc(w http.ResponseWriter, r *http.Request) {
	selected, err := web.selectedConnection(r)
	if err != nil {
		machineFailure(w, err)
		return
	}
	addr, addrErr := net.ResolveTCPAddr("tcp", r.RemoteAddr)
	if addrErr != nil || !web.canAccess(r, selected.ID) || !selected.Enabled || !web.store.sourceAllowed(r.Context(), selected.Target, addr) {
		apiError(w, 403, "当前来源不允许访问，或目标已禁用")
		return
	}
	if !selected.VNCEnabled {
		apiError(w, 400, "该目标未启用远程桌面（VNC）")
		return
	}
	select {
	case web.terminals <- struct{}{}:
		defer func() { <-web.terminals }()
	default:
		apiError(w, 429, "同时打开的远程会话过多，请关闭部分窗口后重试")
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols: []string{"binary"},
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(vncWebSocketReadLimit)
	defer ws.CloseNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stopWeb := context.AfterFunc(web.ctx, cancel)
	defer stopWeb()

	// 建立后端 VNC 隧道连接（走反连通道或目标 SSH direct-tcpip）。
	dialCtx, dialCancel := context.WithTimeout(ctx, handshakeTimeout)
	vncConn, cleanupVNC, err := web.store.dialTargetVNC(dialCtx, selected)
	dialCancel()
	if err != nil {
		_ = ws.Close(websocket.StatusInternalError, fmt.Sprintf("连接远程桌面失败：%v", err))
		return
	}
	defer cleanupVNC()

	web.store.logEvent(selected.ID, sourceIP(r), "远程桌面（VNC）已连接")
	defer web.store.logEvent(selected.ID, sourceIP(r), "远程桌面（VNC）已断开")

	// 实时权限与配置撤销巡检：账号撤权、目标禁用、关闭 VNC 或来源变更时立即断开。
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		srv := NewServer(web.store, nil)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !srv.unchanged(ctx, selected, addr) || !web.canAccess(r.WithContext(ctx), selected.ID) {
					cancel()
					return
				}
				cur, getErr := web.store.Get(ctx, selected.ID)
				if getErr != nil || !cur.Enabled || !cur.VNCEnabled {
					cancel()
					return
				}
			}
		}
	}()

	stopConn := context.AfterFunc(ctx, func() {
		cleanupVNC()
		_ = ws.Close(websocket.StatusPolicyViolation, "连接已终止")
	})
	defer stopConn()

	wsConn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(vncConn, wsConn)
		if ch, ok := vncConn.(ssh.Channel); ok {
			_ = ch.CloseWrite()
		} else if tcp, ok := vncConn.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
		cancel()
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(wsConn, vncConn)
		cancel()
	}()
	wg.Wait()
}
