package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

const (
	tunnelSyncForwardsRequest  = "sync-forwards@ssh-gateway"
	tunnelForwardChannelType   = "tunnel-forward"
	maxTunnelForwardsPerTunnel = 64
	maxTunnelForwardStreams    = 256
	tunnelForwardSyncTimeout   = 8 * time.Second
)

var (
	errTunnelForwardNotFound = fail(404, "下发端口规则不存在")
	errTunnelForwardPortUsed = fail(409, "同一反连通道下监听端口已存在")
)

type tunnelForwardSpec struct {
	ID         string `json:"id"`
	ListenHost string `json:"listen_host"`
	ListenPort int    `json:"listen_port"`
	Revision   int64  `json:"revision"`
}

type tunnelForwardReport struct {
	ID          string `json:"id"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
	Connections int    `json:"connections"`
}

type TunnelForward struct {
	ID          string    `json:"id"`
	TunnelID    string    `json:"tunnel_id"`
	Name        string    `json:"name"`
	RemoteHost  string    `json:"remote_host"`
	RemotePort  int       `json:"remote_port"`
	ListenScope string    `json:"listen_scope"`
	ListenHost  string    `json:"listen_host"`
	ListenPort  int       `json:"listen_port"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	Revision    int64     `json:"revision"`
	Status      string    `json:"status"`
	Error       string    `json:"error,omitempty"`
	Connections int       `json:"connections"`
}

type TunnelForwardInput struct {
	Name        string `json:"name"`
	RemoteHost  string `json:"remote_host"`
	RemotePort  int    `json:"remote_port"`
	ListenScope string `json:"listen_scope"`
	ListenPort  int    `json:"listen_port"`
	Enabled     *bool  `json:"enabled,omitempty"`
	Revision    int64  `json:"revision,omitempty"`
}

func listenHostForScope(scope string) string {
	if scope == "lan" {
		return "0.0.0.0"
	}
	return "127.0.0.1"
}

func cleanTunnelForwardInput(in TunnelForwardInput) (name, remoteHost, listenScope string, remotePort, listenPort int, err error) {
	name = strings.TrimSpace(in.Name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || strings.ContainsAny(name, "\r\n\x00") {
		return "", "", "", 0, 0, fail(400, "转发规则名称必须为 1～64 个字符的单行文本")
	}
	remoteHost = strings.TrimSpace(in.RemoteHost)
	if remoteHost == "" {
		remoteHost = "127.0.0.1"
	}
	if len(remoteHost) > 253 || !utf8.ValidString(remoteHost) || strings.ContainsAny(remoteHost, " \t\r\n/[]\x00") {
		return "", "", "", 0, 0, fail(400, "服务器目标主机格式无效，不含端口")
	}
	if in.RemotePort < 1 || in.RemotePort > 65535 {
		return "", "", "", 0, 0, fail(400, "服务器目标端口必须在 1～65535 之间")
	}
	listenScope = strings.TrimSpace(in.ListenScope)
	if listenScope == "" {
		listenScope = "local"
	}
	if listenScope != "local" && listenScope != "lan" {
		return "", "", "", 0, 0, fail(400, "监听范围必须为 local 或 lan")
	}
	if in.ListenPort < 1 || in.ListenPort > 65535 {
		return "", "", "", 0, 0, fail(400, "内网监听端口必须在 1～65535 之间")
	}
	return name, remoteHost, listenScope, in.RemotePort, in.ListenPort, nil
}

func (ts *tunnelSession) applyForwardReports(reports []tunnelForwardReport) {
	next := make(map[string]tunnelForwardReport, len(reports))
	for _, r := range reports {
		if r.ID == "" {
			continue
		}
		next[r.ID] = r
	}
	ts.forwardMu.Lock()
	ts.forwardStatuses = next
	ts.forwardMu.Unlock()
}

func (ts *tunnelSession) forwardSnapshot() map[string]tunnelForwardReport {
	ts.forwardMu.Lock()
	defer ts.forwardMu.Unlock()
	out := make(map[string]tunnelForwardReport, len(ts.forwardStatuses))
	for k, v := range ts.forwardStatuses {
		out[k] = v
	}
	return out
}

func (ts *tunnelSession) runningForwardCount() int {
	ts.forwardMu.Lock()
	defer ts.forwardMu.Unlock()
	count := 0
	for _, r := range ts.forwardStatuses {
		if r.Status == "running" {
			count++
		}
	}
	return count
}

func (ts *tunnelSession) trackForwardStream(forwardID string, cancel context.CancelFunc) func() {
	streamID := uuid.NewString()
	ts.forwardMu.Lock()
	if ts.forwardCancels == nil {
		ts.forwardCancels = make(map[string]map[string]context.CancelFunc)
	}
	if ts.forwardCancels[forwardID] == nil {
		ts.forwardCancels[forwardID] = make(map[string]context.CancelFunc)
	}
	ts.forwardCancels[forwardID][streamID] = cancel
	ts.forwardMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			ts.forwardMu.Lock()
			if m := ts.forwardCancels[forwardID]; m != nil {
				delete(m, streamID)
				if len(m) == 0 {
					delete(ts.forwardCancels, forwardID)
				}
			}
			ts.forwardMu.Unlock()
		})
	}
}

func (ts *tunnelSession) cancelForwardStreams(forwardID string) {
	ts.forwardMu.Lock()
	m := ts.forwardCancels[forwardID]
	delete(ts.forwardCancels, forwardID)
	ts.forwardMu.Unlock()
	for _, cancel := range m {
		cancel()
	}
}

func (ts *tunnelSession) cancelAllForwardStreams() {
	ts.forwardMu.Lock()
	all := ts.forwardCancels
	ts.forwardCancels = nil
	ts.forwardMu.Unlock()
	for _, m := range all {
		for _, cancel := range m {
			cancel()
		}
	}
}

func (ts *tunnelSession) syncForwards(ctx context.Context, specs []tunnelForwardSpec) error {
	payload, err := json.Marshal(specs)
	if err != nil {
		return err
	}
	ts.syncMu.Lock()
	defer ts.syncMu.Unlock()

	type syncResult struct {
		ok    bool
		reply []byte
		err   error
	}
	done := make(chan syncResult, 1)
	go func() {
		ok, reply, err := ts.client.SendRequest(tunnelSyncForwardsRequest, true, payload)
		done <- syncResult{ok: ok, reply: reply, err: err}
	}()
	timer := time.NewTimer(tunnelForwardSyncTimeout)
	defer timer.Stop()
	select {
	case res := <-done:
		if res.err != nil {
			return res.err
		}
		if res.ok && len(res.reply) > 0 {
			var reports []tunnelForwardReport
			if json.Unmarshal(res.reply, &reports) == nil {
				ts.applyForwardReports(reports)
			}
		} else if len(specs) == 0 {
			ts.applyForwardReports(nil)
		}
		return nil
	case <-timer.C:
		return context.DeadlineExceeded
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Store) activeTunnelForwardSpecs(ctx context.Context, tunnelID string) ([]tunnelForwardSpec, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, listen_scope, listen_port, revision FROM tunnel_forwards WHERE tunnel_id=? AND enabled=1 ORDER BY created_at ASC, id ASC`, tunnelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	specs := []tunnelForwardSpec{}
	for rows.Next() {
		var spec tunnelForwardSpec
		var scope string
		if err := rows.Scan(&spec.ID, &scope, &spec.ListenPort, &spec.Revision); err != nil {
			return nil, err
		}
		spec.ListenHost = listenHostForScope(scope)
		specs = append(specs, spec)
	}
	return specs, rows.Err()
}

func (s *Store) syncTunnelForwardsLive(ctx context.Context, tunnelID string) {
	sess := s.tunnelHub().get(tunnelID)
	if sess == nil {
		return
	}
	specs, err := s.activeTunnelForwardSpecs(ctx, tunnelID)
	if err != nil {
		return
	}
	_ = sess.syncForwards(ctx, specs)
}

func (s *Store) enrichTunnelForward(item *TunnelForward, tunnelEnabled bool, sess *tunnelSession) {
	item.ListenHost = listenHostForScope(item.ListenScope)
	if !item.Enabled || !tunnelEnabled {
		item.Status = "stopped"
		item.Error = ""
		item.Connections = 0
		return
	}
	if sess == nil {
		item.Status = "offline"
		item.Error = ""
		item.Connections = 0
		return
	}
	reports := sess.forwardSnapshot()
	if rep, ok := reports[item.ID]; ok {
		if rep.Status == "error" {
			item.Status = "error"
			item.Error = rep.Error
			item.Connections = 0
		} else {
			item.Status = "running"
			item.Error = ""
			item.Connections = rep.Connections
		}
		return
	}
	item.Status = "offline"
	item.Error = ""
	item.Connections = 0
}

func (s *Store) ListTunnelForwards(ctx context.Context, tunnelID string) ([]TunnelForward, error) {
	tunnel, err := s.GetTunnel(ctx, tunnelID)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, tunnel_id, name, remote_host, remote_port, listen_scope, listen_port, enabled, created_at, revision FROM tunnel_forwards WHERE tunnel_id=? ORDER BY created_at DESC, id ASC`, tunnelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	sess := s.tunnelHub().get(tunnelID)
	items := []TunnelForward{}
	for rows.Next() {
		var item TunnelForward
		var enabledInt int
		var createdUnix int64
		if err := rows.Scan(&item.ID, &item.TunnelID, &item.Name, &item.RemoteHost, &item.RemotePort, &item.ListenScope, &item.ListenPort, &enabledInt, &createdUnix, &item.Revision); err != nil {
			return nil, err
		}
		item.Enabled = enabledInt != 0
		item.CreatedAt = time.Unix(createdUnix, 0).UTC()
		s.enrichTunnelForward(&item, tunnel.Enabled, sess)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) GetTunnelForward(ctx context.Context, tunnelID, forwardID string) (TunnelForward, error) {
	tunnel, err := s.GetTunnel(ctx, tunnelID)
	if err != nil {
		return TunnelForward{}, err
	}
	var item TunnelForward
	var enabledInt int
	var createdUnix int64
	err = s.db.QueryRowContext(ctx, `SELECT id, tunnel_id, name, remote_host, remote_port, listen_scope, listen_port, enabled, created_at, revision FROM tunnel_forwards WHERE tunnel_id=? AND id=?`, tunnelID, forwardID).
		Scan(&item.ID, &item.TunnelID, &item.Name, &item.RemoteHost, &item.RemotePort, &item.ListenScope, &item.ListenPort, &enabledInt, &createdUnix, &item.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return TunnelForward{}, errTunnelForwardNotFound
	}
	if err != nil {
		return TunnelForward{}, err
	}
	item.Enabled = enabledInt != 0
	item.CreatedAt = time.Unix(createdUnix, 0).UTC()
	s.enrichTunnelForward(&item, tunnel.Enabled, s.tunnelHub().get(tunnelID))
	return item, nil
}

func (s *Store) CreateTunnelForward(ctx context.Context, tunnelID string, in TunnelForwardInput) (TunnelForward, error) {
	if _, err := s.GetTunnel(ctx, tunnelID); err != nil {
		return TunnelForward{}, err
	}
	name, remoteHost, listenScope, remotePort, listenPort, err := cleanTunnelForwardInput(in)
	if err != nil {
		return TunnelForward{}, err
	}
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	id := "tf-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	now := time.Now().UTC()

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TunnelForward{}, err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tunnel_forwards WHERE tunnel_id=?`, tunnelID).Scan(&count); err != nil {
		return TunnelForward{}, err
	}
	if count >= maxTunnelForwardsPerTunnel {
		return TunnelForward{}, fail(409, "单个反连通道的下发端口规则数量已达上限")
	}
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tunnel_forwards WHERE tunnel_id=? AND listen_port=?)`, tunnelID, listenPort).Scan(&exists); err != nil {
		return TunnelForward{}, err
	}
	if exists {
		return TunnelForward{}, errTunnelForwardPortUsed
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO tunnel_forwards(id,tunnel_id,name,remote_host,remote_port,listen_scope,listen_port,enabled,created_at,revision) VALUES(?,?,?,?,?,?,?,?,?,1)`,
		id, tunnelID, name, remoteHost, remotePort, listenScope, listenPort, enabledInt, now.Unix()); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return TunnelForward{}, errTunnelForwardPortUsed
		}
		return TunnelForward{}, err
	}
	if err := tx.Commit(); err != nil {
		return TunnelForward{}, err
	}
	s.syncTunnelForwardsLive(ctx, tunnelID)
	return s.GetTunnelForward(ctx, tunnelID, id)
}

func (s *Store) UpdateTunnelForward(ctx context.Context, tunnelID, forwardID string, in TunnelForwardInput) (TunnelForward, error) {
	if _, err := s.GetTunnel(ctx, tunnelID); err != nil {
		return TunnelForward{}, err
	}
	name, remoteHost, listenScope, remotePort, listenPort, err := cleanTunnelForwardInput(in)
	if err != nil {
		return TunnelForward{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return TunnelForward{}, err
	}
	defer tx.Rollback()
	var oldRemoteHost, oldListenScope string
	var oldRemotePort, oldListenPort, oldEnabledInt int
	var oldRevision int64
	err = tx.QueryRowContext(ctx, `SELECT remote_host, remote_port, listen_scope, listen_port, enabled, revision FROM tunnel_forwards WHERE tunnel_id=? AND id=?`, tunnelID, forwardID).
		Scan(&oldRemoteHost, &oldRemotePort, &oldListenScope, &oldListenPort, &oldEnabledInt, &oldRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return TunnelForward{}, errTunnelForwardNotFound
	}
	if err != nil {
		return TunnelForward{}, err
	}
	if in.Revision != 0 && in.Revision != oldRevision {
		return TunnelForward{}, fail(409, "配置已被修改，请刷新后重试")
	}
	enabled := oldEnabledInt != 0
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	var conflict bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tunnel_forwards WHERE tunnel_id=? AND id<>? AND listen_port=?)`, tunnelID, forwardID, listenPort).Scan(&conflict); err != nil {
		return TunnelForward{}, err
	}
	if conflict {
		return TunnelForward{}, errTunnelForwardPortUsed
	}
	res, err := tx.ExecContext(ctx, `UPDATE tunnel_forwards SET name=?, remote_host=?, remote_port=?, listen_scope=?, listen_port=?, enabled=?, revision=revision+1 WHERE tunnel_id=? AND id=? AND revision=?`,
		name, remoteHost, remotePort, listenScope, listenPort, enabledInt, tunnelID, forwardID, oldRevision)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return TunnelForward{}, errTunnelForwardPortUsed
		}
		return TunnelForward{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return TunnelForward{}, fail(409, "配置已被修改，请刷新后重试")
	}
	if err := tx.Commit(); err != nil {
		return TunnelForward{}, err
	}
	changed := !enabled || oldRemoteHost != remoteHost || oldRemotePort != remotePort || oldListenScope != listenScope || oldListenPort != listenPort
	if changed {
		if sess := s.tunnelHub().get(tunnelID); sess != nil {
			sess.cancelForwardStreams(forwardID)
		}
	}
	s.syncTunnelForwardsLive(ctx, tunnelID)
	return s.GetTunnelForward(ctx, tunnelID, forwardID)
}

func (s *Store) DeleteTunnelForward(ctx context.Context, tunnelID, forwardID string) error {
	if _, err := s.GetTunnel(ctx, tunnelID); err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `DELETE FROM tunnel_forwards WHERE tunnel_id=? AND id=?`, tunnelID, forwardID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errTunnelForwardNotFound
	}
	if sess := s.tunnelHub().get(tunnelID); sess != nil {
		sess.cancelForwardStreams(forwardID)
	}
	s.syncTunnelForwardsLive(ctx, tunnelID)
	return nil
}

// resolveActiveTunnelForward 校验规则属于当前已启用通道且自身已启用，再返回网关侧拨号地址。
func (s *Store) resolveActiveTunnelForward(ctx context.Context, tunnelID, forwardID string) (string, error) {
	enabled, _, err := s.tunnelState(ctx, tunnelID)
	if err != nil || !enabled {
		return "", errTunnelDisabled
	}
	var remoteHost string
	var remotePort, fwdEnabled int
	err = s.db.QueryRowContext(ctx, `SELECT remote_host, remote_port, enabled FROM tunnel_forwards WHERE tunnel_id=? AND id=?`, tunnelID, forwardID).
		Scan(&remoteHost, &remotePort, &fwdEnabled)
	if errors.Is(err, sql.ErrNoRows) || err != nil || fwdEnabled == 0 {
		return "", errTunnelForwardNotFound
	}
	return net.JoinHostPort(remoteHost, strconv.Itoa(remotePort)), nil
}

// handleIncomingTunnelForward 处理由内网通道程序发起的“服务器端口带下去”连接请求。
func (web *Web) handleIncomingTunnelForward(parent context.Context, sess *tunnelSession, incoming ssh.NewChannel) {
	var payload struct {
		ForwardID string `json:"forward_id"`
	}
	if err := json.Unmarshal(incoming.ExtraData(), &payload); err != nil || strings.TrimSpace(payload.ForwardID) == "" {
		_ = incoming.Reject(ssh.Prohibited, "invalid forward request")
		return
	}
	address, err := web.store.resolveActiveTunnelForward(parent, sess.id, payload.ForwardID)
	if err != nil {
		_ = incoming.Reject(ssh.Prohibited, "forward rule unavailable")
		return
	}
	dialCtx, dialCancel := context.WithTimeout(parent, handshakeTimeout)
	targetConn, err := (&net.Dialer{Timeout: handshakeTimeout}).DialContext(dialCtx, "tcp", address)
	dialCancel()
	if err != nil {
		_ = incoming.Reject(ssh.ConnectionFailed, "gateway target dial failed")
		return
	}
	channel, requests, err := incoming.Accept()
	if err != nil {
		_ = targetConn.Close()
		return
	}
	go ssh.DiscardRequests(requests)

	streamCtx, streamCancel := context.WithCancel(parent)
	untrack := sess.trackForwardStream(payload.ForwardID, streamCancel)
	defer untrack()
	defer streamCancel()
	defer channel.Close()
	defer targetConn.Close()
	stop := context.AfterFunc(streamCtx, func() {
		_ = targetConn.Close()
		_ = channel.Close()
	})
	defer stop()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(targetConn, channel)
		if tcp, ok := targetConn.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(channel, targetConn)
		_ = channel.CloseWrite()
	}()
	wg.Wait()
}
