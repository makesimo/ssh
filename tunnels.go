package gateway

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

const (
	tunnelTokenPrefix              = "sgt_"
	tunnelTokenCipherAAD           = "\x00tunnel-token"
	tunnelKeepaliveRequest         = "keepalive@ssh-gateway"
	tunnelUninstallRequest         = "uninstall-v3@ssh-gateway"
	tunnelUninstallV2Request       = "uninstall-v2@ssh-gateway"
	tunnelUninstallLegacyRequest   = "uninstall@ssh-gateway"
	maxTunnels                     = 200
	defaultTunnelHeartbeatInterval = 15 * time.Second
	defaultTunnelHeartbeatTimeout  = 10 * time.Second
)

var (
	errTunnelInvalid            = fail(401, "反连通道令牌无效或已禁用")
	errTunnelNotFound           = fail(404, "反连通道不存在")
	errTunnelOffline            = fail(502, "反连通道未在线，请检查通道程序是否正在运行")
	errTunnelDisabled           = fail(403, "反连通道已禁用或不存在")
	errTunnelOnlineCannotDelete = fail(409, "该反连通道客户端当前仍在线，请先执行「删除运行进程」待客户端断开下线后再删除通道记录")
)

type Tunnel struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	Remark          string     `json:"remark,omitempty"`
	Prefix              string     `json:"prefix"`
	OSType              string     `json:"os_type"`
	Enabled             bool       `json:"enabled"`
	CreatedAt       time.Time  `json:"created_at"`
	LastSeenAt      *time.Time `json:"last_seen_at,omitempty"`
	Online          bool       `json:"online"`
	Status          string     `json:"status"`
	ConnectedAt     *time.Time `json:"connected_at,omitempty"`
	LastHeartbeatAt *time.Time `json:"last_heartbeat_at,omitempty"`
	LatencyMs       int64      `json:"latency_ms,omitempty"`
	RemoteAddr      string     `json:"remote_addr,omitempty"`
	LocalIPs        []string   `json:"local_ips,omitempty"`
	Hostname        string     `json:"hostname,omitempty"`
	OS                  string     `json:"os,omitempty"`
	Arch                string     `json:"arch,omitempty"`
	Version             string     `json:"version,omitempty"`
	BoundClientID       string     `json:"bound_client_id,omitempty"`
	TargetCount         int        `json:"target_count"`
	ForwardCount        int        `json:"forward_count"`
	RunningForwardCount int        `json:"running_forward_count"`
	HasVNCPassword      bool       `json:"has_vnc_password,omitempty"`
	VNCInstalled        *bool      `json:"vnc_installed,omitempty"`
	Revision            int64      `json:"revision"`
}

type TunnelOption struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	OSType          string     `json:"os_type"`
	Enabled         bool       `json:"enabled"`
	Online          bool       `json:"online"`
	Status          string     `json:"status"`
	LastHeartbeatAt *time.Time `json:"last_heartbeat_at,omitempty"`
	LastSeenAt      *time.Time `json:"last_seen_at,omitempty"`
	LatencyMs       int64      `json:"latency_ms,omitempty"`
	LocalIPs        []string   `json:"local_ips,omitempty"`
	HasVNCPassword  bool       `json:"has_vnc_password,omitempty"`
	VNCInstalled    *bool      `json:"vnc_installed,omitempty"`
}

type TunnelInput struct {
	Name     string `json:"name"`
	Remark   string `json:"remark"`
	OSType   string `json:"os_type,omitempty"`
	Enabled  *bool  `json:"enabled,omitempty"`
	Revision int64  `json:"revision,omitempty"`
}

type tunnelMeta struct {
	RemoteAddr   string
	LocalIPs     []string
	Hostname     string
	OS           string
	Arch         string
	Version      string
	VNCInstalled *bool
}

type tunnelLiveStatus struct {
	ConnectedAt     time.Time
	LastHeartbeatAt time.Time
	LatencyMs       int64
	Meta            tunnelMeta
}

type tunnelSession struct {
	id              string
	connID          string
	client          *ssh.Client
	cancel          context.CancelFunc
	connectedAt     time.Time
	meta            tunnelMeta
	mu              sync.Mutex
	lastHeartbeat   time.Time
	latencyMs       int64
	syncMu          sync.Mutex
	forwardMu       sync.Mutex
	forwardStatuses map[string]tunnelForwardReport
	forwardCancels  map[string]map[string]context.CancelFunc
	closeOnce       sync.Once
}

func (ts *tunnelSession) close() {
	ts.closeOnce.Do(func() {
		ts.cancelAllForwardStreams()
		if ts.cancel != nil {
			ts.cancel()
		}
		if ts.client != nil {
			_ = ts.client.Close()
		}
	})
}

func (ts *tunnelSession) recordHeartbeat(at time.Time, latency time.Duration) {
	ts.mu.Lock()
	ts.lastHeartbeat = at
	ts.latencyMs = latency.Milliseconds()
	if ts.latencyMs < 0 {
		ts.latencyMs = 0
	}
	ts.mu.Unlock()
}

func (ts *tunnelSession) status() tunnelLiveStatus {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	metaCopy := ts.meta
	if ts.meta.VNCInstalled != nil {
		v := *ts.meta.VNCInstalled
		metaCopy.VNCInstalled = &v
	}
	return tunnelLiveStatus{
		ConnectedAt:     ts.connectedAt,
		LastHeartbeatAt: ts.lastHeartbeat,
		LatencyMs:       ts.latencyMs,
		Meta:            metaCopy,
	}
}

func (ts *tunnelSession) setVNCInstalled(installed bool) bool {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	changed := ts.meta.VNCInstalled == nil || *ts.meta.VNCInstalled != installed
	val := installed
	ts.meta.VNCInstalled = &val
	return changed
}

func (ts *tunnelSession) snapshotMeta() tunnelMeta {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	metaCopy := ts.meta
	if len(ts.meta.LocalIPs) > 0 {
		metaCopy.LocalIPs = append([]string(nil), ts.meta.LocalIPs...)
	}
	if ts.meta.VNCInstalled != nil {
		v := *ts.meta.VNCInstalled
		metaCopy.VNCInstalled = &v
	}
	return metaCopy
}

type tunnelHub struct {
	mu       sync.RWMutex
	sessions map[string]*tunnelSession
	closed   bool
}

func newTunnelHub() *tunnelHub {
	return &tunnelHub{sessions: make(map[string]*tunnelSession)}
}

func (ts *tunnelSession) probeAlive(timeout time.Duration) bool {
	if ts == nil || ts.client == nil {
		return false
	}
	if timeout <= 0 {
		timeout = 1500 * time.Millisecond
	}
	done := make(chan bool, 1)
	go func() {
		ok, _, err := ts.client.SendRequest(tunnelKeepaliveRequest, true, nil)
		done <- (err == nil && ok)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case alive := <-done:
		return alive
	case <-timer.C:
		return false
	}
}

func (h *tunnelHub) registerExclusive(sess *tunnelSession) (*tunnelSession, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, false
	}
	if cur, exists := h.sessions[sess.id]; exists {
		return cur, false
	}
	h.sessions[sess.id] = sess
	return nil, true
}

func (h *tunnelHub) kickIfSame(id, connID string) bool {
	h.mu.Lock()
	cur, ok := h.sessions[id]
	if ok && cur.connID == connID {
		delete(h.sessions, id)
	} else {
		ok = false
	}
	h.mu.Unlock()
	if ok {
		cur.close()
	}
	return ok
}

func (h *tunnelHub) unregister(id, connID string) {
	h.mu.Lock()
	if cur, ok := h.sessions[id]; ok && cur.connID == connID {
		delete(h.sessions, id)
	}
	h.mu.Unlock()
}

func (h *tunnelHub) kick(id string) bool {
	h.mu.Lock()
	cur, ok := h.sessions[id]
	if ok {
		delete(h.sessions, id)
	}
	h.mu.Unlock()
	if ok {
		cur.close()
	}
	return ok
}

func (h *tunnelHub) get(id string) *tunnelSession {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.sessions[id]
}

func (h *tunnelHub) snapshot(id string) (tunnelLiveStatus, bool) {
	h.mu.RLock()
	sess, ok := h.sessions[id]
	h.mu.RUnlock()
	if !ok {
		return tunnelLiveStatus{}, false
	}
	return sess.status(), true
}

func (h *tunnelHub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	sessions := make([]*tunnelSession, 0, len(h.sessions))
	for id, sess := range h.sessions {
		sessions = append(sessions, sess)
		delete(h.sessions, id)
	}
	h.mu.Unlock()
	for _, sess := range sessions {
		sess.close()
	}
}

func (s *Store) tunnelHub() *tunnelHub {
	s.tunnelMu.Lock()
	defer s.tunnelMu.Unlock()
	if s.tunnels == nil {
		s.tunnels = newTunnelHub()
	}
	return s.tunnels
}

func (s *Store) tunnelHeartbeats() (time.Duration, time.Duration) {
	interval := s.tunnelHeartbeatInterval
	if interval <= 0 {
		interval = defaultTunnelHeartbeatInterval
	}
	timeout := s.tunnelHeartbeatTimeout
	if timeout <= 0 {
		timeout = defaultTunnelHeartbeatTimeout
	}
	return interval, timeout
}

func (s *Store) migrateTunnels() error {
	_, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS tunnels (
 id TEXT PRIMARY KEY,
 name TEXT NOT NULL,
 remark TEXT NOT NULL DEFAULT '',
 token_hash BLOB NOT NULL UNIQUE,
 secret TEXT NOT NULL,
 prefix TEXT NOT NULL,
 enabled INTEGER NOT NULL DEFAULT 1,
 created_at INTEGER NOT NULL,
 last_seen_at INTEGER NOT NULL DEFAULT 0,
 last_remote_addr TEXT NOT NULL DEFAULT '',
 last_local_ips TEXT NOT NULL DEFAULT '',
 last_hostname TEXT NOT NULL DEFAULT '',
 last_os TEXT NOT NULL DEFAULT '',
 last_arch TEXT NOT NULL DEFAULT '',
 last_version TEXT NOT NULL DEFAULT '',
 bound_client_id TEXT NOT NULL DEFAULT '',
 os_type TEXT NOT NULL DEFAULT 'linux',
 last_vnc_installed INTEGER NOT NULL DEFAULT -1,
 revision INTEGER NOT NULL DEFAULT 1
);
CREATE TABLE IF NOT EXISTS tunnel_forwards (
 id TEXT PRIMARY KEY,
 tunnel_id TEXT NOT NULL,
 name TEXT NOT NULL,
 remote_host TEXT NOT NULL,
 remote_port INTEGER NOT NULL,
 listen_scope TEXT NOT NULL,
 listen_port INTEGER NOT NULL,
 enabled INTEGER NOT NULL DEFAULT 1,
 created_at INTEGER NOT NULL,
 revision INTEGER NOT NULL DEFAULT 1,
 UNIQUE(tunnel_id, listen_port)
);
CREATE INDEX IF NOT EXISTS tunnel_forwards_tunnel ON tunnel_forwards(tunnel_id, created_at);
CREATE TRIGGER IF NOT EXISTS delete_tunnel_forwards AFTER DELETE ON tunnels
 BEGIN DELETE FROM tunnel_forwards WHERE tunnel_id=OLD.id; END;
CREATE TABLE IF NOT EXISTS tunnel_vnc_passwords (tunnel_id TEXT PRIMARY KEY, password BLOB NOT NULL);
CREATE TRIGGER IF NOT EXISTS delete_tunnel_vnc_passwords AFTER DELETE ON tunnels
 BEGIN DELETE FROM tunnel_vnc_passwords WHERE tunnel_id=OLD.id; END;`)
	if err != nil {
		return err
	}
	rows, err := s.db.Query(`PRAGMA table_info(tunnels)`)
	if err != nil {
		return err
	}
	hasLocalIPs := false
	hasBoundClientID := false
	hasOSType := false
	hasLastVNCInstalled := false
	for rows.Next() {
		var cid, notnull, pk int
		var name, kind string
		var def any
		if err = rows.Scan(&cid, &name, &kind, &notnull, &def, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "last_local_ips" {
			hasLocalIPs = true
		}
		if name == "bound_client_id" {
			hasBoundClientID = true
		}
		if name == "os_type" {
			hasOSType = true
		}
		if name == "last_vnc_installed" {
			hasLastVNCInstalled = true
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	if !hasLocalIPs {
		if _, err = s.db.Exec(`ALTER TABLE tunnels ADD COLUMN last_local_ips TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !hasBoundClientID {
		if _, err = s.db.Exec(`ALTER TABLE tunnels ADD COLUMN bound_client_id TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	if !hasOSType {
		if _, err = s.db.Exec(`ALTER TABLE tunnels ADD COLUMN os_type TEXT NOT NULL DEFAULT 'linux'`); err != nil {
			return err
		}
	}
	if !hasLastVNCInstalled {
		if _, err = s.db.Exec(`ALTER TABLE tunnels ADD COLUMN last_vnc_installed INTEGER NOT NULL DEFAULT -1`); err != nil {
			return err
		}
	}
	return nil
}

func parseTunnelLocalIPs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	out := make([]string, 0, 4)
	seen := make(map[string]bool, 4)
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		addr, err := netip.ParseAddr(part)
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsUnspecified() || addr.IsMulticast() {
			continue
		}
		text := addr.String()
		if seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, text)
		if len(out) >= 4 {
			break
		}
	}
	return out
}

func tunnelTokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

func generateTunnelToken() (string, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token := tunnelTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	prefix := token
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	return token, prefix, nil
}

func sealTunnelToken(aead cipher.AEAD, id, token string) (string, error) {
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(aead.Seal(nonce, nonce, []byte(token), []byte(id+tunnelTokenCipherAAD))), nil
}

func openTunnelToken(aead cipher.AEAD, id, sealed string) (string, error) {
	data, err := base64.RawStdEncoding.DecodeString(sealed)
	if err != nil || len(data) < aead.NonceSize() {
		return "", fail(500, "读取反连通道令牌失败")
	}
	plain, err := aead.Open(nil, data[:aead.NonceSize()], data[aead.NonceSize():], []byte(id+tunnelTokenCipherAAD))
	if err != nil {
		return "", fail(500, "读取反连通道令牌失败")
	}
	return string(plain), nil
}

func cleanTunnelName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 64 || strings.ContainsAny(name, "\r\n\x00") {
		return "", fail(400, "反连通道名称必须为 1～64 个字符的单行文本")
	}
	return name, nil
}

func cleanTunnelRemark(remark string) (string, error) {
	remark = strings.TrimSpace(remark)
	if len(remark) > 500 || !utf8.ValidString(remark) || strings.ContainsRune(remark, 0) {
		return "", fail(400, "反连通道备注必须在 500 字节以内")
	}
	return remark, nil
}

func cleanTunnelHeaderField(value string, maxLen int) string {
	value = strings.TrimSpace(value)
	if value == "" || !utf8.ValidString(value) {
		return ""
	}
	var out strings.Builder
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if out.Len()+utf8.RuneLen(r) > maxLen {
			break
		}
		out.WriteRune(r)
	}
	return out.String()
}

func (s *Store) enrichTunnel(item *Tunnel) {
	if live, ok := s.tunnelHub().snapshot(item.ID); ok && item.Enabled {
		item.Online = true
		item.Status = "online"
		connected := live.ConnectedAt.UTC()
		heartbeat := live.LastHeartbeatAt.UTC()
		item.ConnectedAt = &connected
		item.LastHeartbeatAt = &heartbeat
		item.LatencyMs = live.LatencyMs
		if live.Meta.RemoteAddr != "" {
			item.RemoteAddr = live.Meta.RemoteAddr
		}
		if len(live.Meta.LocalIPs) > 0 {
			item.LocalIPs = append([]string(nil), live.Meta.LocalIPs...)
		}
		if live.Meta.Hostname != "" {
			item.Hostname = live.Meta.Hostname
		}
		if live.Meta.OS != "" {
			item.OS = live.Meta.OS
		}
		if live.Meta.Arch != "" {
			item.Arch = live.Meta.Arch
		}
		if live.Meta.Version != "" {
			item.Version = live.Meta.Version
		}
		if live.Meta.VNCInstalled != nil {
			v := *live.Meta.VNCInstalled
			item.VNCInstalled = &v
		}
		if sess := s.tunnelHub().get(item.ID); sess != nil {
			item.RunningForwardCount = sess.runningForwardCount()
		}
		return
	}
	item.Online = false
	item.RunningForwardCount = 0
	switch {
	case !item.Enabled:
		item.Status = "disabled"
	case item.LastSeenAt == nil:
		item.Status = "pending"
	default:
		item.Status = "offline"
	}
}

func cleanTunnelOSType(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "linux":
		return "linux", nil
	case "windows":
		return "windows", nil
	default:
		return "", fail(400, "通道类型必须为 linux 或 windows")
	}
}

func (s *Store) CreateTunnel(ctx context.Context, name, remark string, enabled bool, osTypeArg ...string) (Tunnel, string, error) {
	name, err := cleanTunnelName(name)
	if err != nil {
		return Tunnel{}, "", err
	}
	remark, err = cleanTunnelRemark(remark)
	if err != nil {
		return Tunnel{}, "", err
	}
	rawOS := ""
	if len(osTypeArg) > 0 {
		rawOS = osTypeArg[0]
	}
	osType, err := cleanTunnelOSType(rawOS)
	if err != nil {
		return Tunnel{}, "", err
	}
	aead, err := s.credentialCipher()
	if err != nil {
		return Tunnel{}, "", err
	}
	id := "t-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
	token, prefix, err := generateTunnelToken()
	if err != nil {
		return Tunnel{}, "", err
	}
	sealed, err := sealTunnelToken(aead, id, token)
	if err != nil {
		return Tunnel{}, "", err
	}
	now := time.Now().UTC()
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tunnel{}, "", err
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tunnels`).Scan(&count); err != nil {
		return Tunnel{}, "", err
	}
	if count >= maxTunnels {
		return Tunnel{}, "", fail(409, "反连通道数量已达上限")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO tunnels(id,name,remark,token_hash,secret,prefix,os_type,enabled,created_at,revision) VALUES(?,?,?,?,?,?,?,?,?,1)`,
		id, name, remark, tunnelTokenHash(token), sealed, prefix, osType, enabledInt, now.Unix()); err != nil {
		return Tunnel{}, "", err
	}
	if err := tx.Commit(); err != nil {
		return Tunnel{}, "", err
	}
	item := Tunnel{
		ID:        id,
		Name:      name,
		Remark:    remark,
		Prefix:    prefix,
		OSType:    osType,
		Enabled:   enabled,
		CreatedAt: now,
		Revision:  1,
	}
	s.enrichTunnel(&item)
	return item, token, nil
}

func (s *Store) scanTunnelRow(scanner interface{ Scan(dest ...any) error }) (Tunnel, error) {
	var item Tunnel
	var enabledInt int
	var hasVNCPwdInt int
	var vncInstalledInt int
	var createdUnix, lastSeenUnix int64
	var rawLocalIPs string
	if err := scanner.Scan(
		&item.ID, &item.Name, &item.Remark, &item.Prefix, &item.OSType, &enabledInt,
		&createdUnix, &lastSeenUnix, &item.RemoteAddr, &rawLocalIPs, &item.Hostname,
		&item.OS, &item.Arch, &item.Version, &item.BoundClientID, &vncInstalledInt, &item.Revision, &item.TargetCount, &item.ForwardCount, &hasVNCPwdInt,
	); err != nil {
		return Tunnel{}, err
	}
	if item.OSType != "windows" {
		item.OSType = "linux"
	}
	item.Enabled = enabledInt != 0
	item.HasVNCPassword = hasVNCPwdInt != 0
	if vncInstalledInt >= 0 {
		v := vncInstalledInt != 0
		item.VNCInstalled = &v
	}
	item.CreatedAt = time.Unix(createdUnix, 0).UTC()
	if lastSeenUnix > 0 {
		t := time.Unix(lastSeenUnix, 0).UTC()
		item.LastSeenAt = &t
	}
	item.LocalIPs = parseTunnelLocalIPs(rawLocalIPs)
	s.enrichTunnel(&item)
	return item, nil
}

const tunnelSelectSQL = `SELECT t.id, t.name, t.remark, t.prefix, t.os_type, t.enabled, t.created_at, t.last_seen_at,
 t.last_remote_addr, t.last_local_ips, t.last_hostname, t.last_os, t.last_arch, t.last_version, t.bound_client_id, t.last_vnc_installed, t.revision,
 (SELECT COUNT(*) FROM targets tg WHERE json_extract(tg.config,'$.tunnel_id')=t.id AND COALESCE(json_extract(tg.config,'$.enabled'),0)!=0),
 (SELECT COUNT(*) FROM tunnel_forwards tf WHERE tf.tunnel_id=t.id),
 EXISTS(SELECT 1 FROM tunnel_vnc_passwords vp WHERE vp.tunnel_id=t.id)
 FROM tunnels t`

func (s *Store) ListTunnels(ctx context.Context) ([]Tunnel, error) {
	rows, err := s.db.QueryContext(ctx, tunnelSelectSQL+` ORDER BY t.created_at DESC, t.id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Tunnel{}
	for rows.Next() {
		item, err := s.scanTunnelRow(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) ListTunnelOptions(ctx context.Context) ([]TunnelOption, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.name, t.os_type, t.enabled, t.last_seen_at, t.last_local_ips, t.last_vnc_installed, EXISTS(SELECT 1 FROM tunnel_vnc_passwords vp WHERE vp.tunnel_id=t.id) FROM tunnels t ORDER BY t.created_at DESC, t.id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []TunnelOption{}
	for rows.Next() {
		var id, name, osType, rawLocalIPs string
		var enabledInt, vncInstalledInt, hasVNCPwdInt int
		var lastSeenUnix int64
		if err := rows.Scan(&id, &name, &osType, &enabledInt, &lastSeenUnix, &rawLocalIPs, &vncInstalledInt, &hasVNCPwdInt); err != nil {
			return nil, err
		}
		if osType != "windows" {
			osType = "linux"
		}
		tmp := Tunnel{
			ID:             id,
			Name:           name,
			OSType:         osType,
			Enabled:        enabledInt != 0,
			LocalIPs:       parseTunnelLocalIPs(rawLocalIPs),
			HasVNCPassword: hasVNCPwdInt != 0,
		}
		if vncInstalledInt >= 0 {
			v := vncInstalledInt != 0
			tmp.VNCInstalled = &v
		}
		if lastSeenUnix > 0 {
			t := time.Unix(lastSeenUnix, 0).UTC()
			tmp.LastSeenAt = &t
		}
		s.enrichTunnel(&tmp)
		items = append(items, TunnelOption{
			ID:              tmp.ID,
			Name:            tmp.Name,
			OSType:          tmp.OSType,
			Enabled:         tmp.Enabled,
			Online:          tmp.Online,
			Status:          tmp.Status,
			LastHeartbeatAt: tmp.LastHeartbeatAt,
			LastSeenAt:      tmp.LastSeenAt,
			LatencyMs:       tmp.LatencyMs,
			LocalIPs:        tmp.LocalIPs,
			HasVNCPassword:  tmp.HasVNCPassword,
			VNCInstalled:    tmp.VNCInstalled,
		})
	}
	return items, rows.Err()
}

func (s *Store) GetTunnel(ctx context.Context, id string) (Tunnel, error) {
	item, err := s.scanTunnelRow(s.db.QueryRowContext(ctx, tunnelSelectSQL+` WHERE t.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Tunnel{}, errTunnelNotFound
	}
	return item, err
}

func (s *Store) UpdateTunnel(ctx context.Context, id string, in TunnelInput) (Tunnel, error) {
	name, err := cleanTunnelName(in.Name)
	if err != nil {
		return Tunnel{}, err
	}
	remark, err := cleanTunnelRemark(in.Remark)
	if err != nil {
		return Tunnel{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Tunnel{}, err
	}
	defer tx.Rollback()
	var oldEnabledInt int
	var oldOSType string
	var oldRevision int64
	err = tx.QueryRowContext(ctx, `SELECT enabled, os_type, revision FROM tunnels WHERE id=?`, id).Scan(&oldEnabledInt, &oldOSType, &oldRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return Tunnel{}, errTunnelNotFound
	}
	if err != nil {
		return Tunnel{}, err
	}
	if in.Revision != 0 && in.Revision != oldRevision {
		return Tunnel{}, fail(409, "配置已被修改，请刷新后重试")
	}
	osType := oldOSType
	if strings.TrimSpace(in.OSType) != "" {
		osType, err = cleanTunnelOSType(in.OSType)
		if err != nil {
			return Tunnel{}, err
		}
	}
	if osType != "windows" {
		osType = "linux"
	}
	enabled := oldEnabledInt != 0
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	enabledInt := 0
	if enabled {
		enabledInt = 1
	}
	res, err := tx.ExecContext(ctx, `UPDATE tunnels SET name=?, remark=?, os_type=?, enabled=?, revision=revision+1 WHERE id=? AND revision=?`,
		name, remark, osType, enabledInt, id, oldRevision)
	if err != nil {
		return Tunnel{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Tunnel{}, fail(409, "配置已被修改，请刷新后重试")
	}
	if err := tx.Commit(); err != nil {
		return Tunnel{}, err
	}
	if !enabled {
		s.tunnelHub().kick(id)
	}
	return s.GetTunnel(ctx, id)
}

func (s *Store) ensureTunnelOfflineForDelete(id string) error {
	sess := s.tunnelHub().get(id)
	if sess == nil {
		return nil
	}
	if sess.probeAlive(1200 * time.Millisecond) {
		return errTunnelOnlineCannotDelete
	}
	s.tunnelHub().kickIfSame(id, sess.connID)
	return nil
}

func (s *Store) CanDeleteTunnel(ctx context.Context, id string) (Tunnel, error) {
	item, err := s.GetTunnel(ctx, id)
	if err != nil {
		return Tunnel{}, err
	}
	var referenced bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM targets WHERE json_extract(config,'$.tunnel_id')=? AND COALESCE(json_extract(config,'$.enabled'),0)!=0)`, id).Scan(&referenced); err != nil {
		return Tunnel{}, err
	}
	if referenced {
		return Tunnel{}, fail(409, "该反连通道正被机器使用，请先解除关联")
	}
	if err := s.ensureTunnelOfflineForDelete(id); err != nil {
		return Tunnel{}, err
	}
	return item, nil
}

func (s *Store) DeleteTunnel(ctx context.Context, id string) error {
	if err := s.ensureTunnelOfflineForDelete(id); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var referenced bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM targets WHERE json_extract(config,'$.tunnel_id')=? AND COALESCE(json_extract(config,'$.enabled'),0)!=0)`, id).Scan(&referenced); err != nil {
		return err
	}
	if referenced {
		return fail(409, "该反连通道正被机器使用，请先解除关联")
	}
	if _, err := tx.ExecContext(ctx, `UPDATE targets SET config=json_remove(config,'$.tunnel_id'), revision=revision+1 WHERE json_extract(config,'$.tunnel_id')=? AND COALESCE(json_extract(config,'$.enabled'),0)=0`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM tunnels WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errTunnelNotFound
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.tunnelHub().kick(id)
	return nil
}

func (s *Store) RevealTunnelToken(ctx context.Context, id string) (string, error) {
	aead, err := s.credentialCipher()
	if err != nil {
		return "", err
	}
	var sealed string
	err = s.db.QueryRowContext(ctx, `SELECT secret FROM tunnels WHERE id=?`, id).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errTunnelNotFound
	}
	if err != nil {
		return "", err
	}
	return openTunnelToken(aead, id, sealed)
}

func (s *Store) RotateTunnelToken(ctx context.Context, id string) (Tunnel, string, error) {
	aead, err := s.credentialCipher()
	if err != nil {
		return Tunnel{}, "", err
	}
	token, prefix, err := generateTunnelToken()
	if err != nil {
		return Tunnel{}, "", err
	}
	sealed, err := sealTunnelToken(aead, id, token)
	if err != nil {
		return Tunnel{}, "", err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE tunnels SET token_hash=?, secret=?, prefix=?, revision=revision+1 WHERE id=?`,
		tunnelTokenHash(token), sealed, prefix, id)
	if err != nil {
		return Tunnel{}, "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Tunnel{}, "", errTunnelNotFound
	}
	s.tunnelHub().kick(id)
	item, err := s.GetTunnel(ctx, id)
	if err != nil {
		return Tunnel{}, "", err
	}
	return item, token, nil
}

func (s *Store) authenticateTunnel(ctx context.Context, token string) (string, string, error) {
	if s.MasterPasswordStatus().Locked {
		return "", "", ErrMasterLocked
	}
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, tunnelTokenPrefix) || len(token) < 20 || len(token) > 256 {
		return "", "", errTunnelInvalid
	}
	var id, name string
	var enabledInt int
	err := s.db.QueryRowContext(ctx, `SELECT id, name, enabled FROM tunnels WHERE token_hash=?`, tunnelTokenHash(token)).Scan(&id, &name, &enabledInt)
	if errors.Is(err, sql.ErrNoRows) || err != nil || enabledInt == 0 {
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", "", err
		}
		return "", "", errTunnelInvalid
	}
	return id, name, nil
}

func (s *Store) tunnelState(ctx context.Context, id string) (bool, int64, error) {
	var enabledInt int
	var revision int64
	err := s.db.QueryRowContext(ctx, `SELECT enabled, revision FROM tunnels WHERE id=?`, id).Scan(&enabledInt, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 0, errTunnelDisabled
	}
	if err != nil {
		return false, 0, err
	}
	return enabledInt != 0, revision, nil
}

func (s *Store) touchTunnelSeen(ctx context.Context, id string, meta tunnelMeta) {
	var vncArg any
	if meta.VNCInstalled != nil {
		if *meta.VNCInstalled {
			vncArg = 1
		} else {
			vncArg = 0
		}
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE tunnels SET last_seen_at=?, last_remote_addr=?, last_local_ips=?, last_hostname=?, last_os=?, last_arch=?, last_version=?, last_vnc_installed=COALESCE(?, last_vnc_installed) WHERE id=?`,
		time.Now().UTC().Unix(), meta.RemoteAddr, strings.Join(meta.LocalIPs, ","), meta.Hostname, meta.OS, meta.Arch, meta.Version, vncArg, id)
}

func (s *Store) SetTunnelVNCInstalled(ctx context.Context, id string, installed bool) {
	if sess := s.tunnelHub().get(id); sess != nil {
		sess.setVNCInstalled(installed)
	}
	val := 0
	if installed {
		val = 1
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE tunnels SET last_vnc_installed=? WHERE id=?`, val, id)
}

func (s *Store) dialTunnelTCP(ctx context.Context, tunnelID, address string) (net.Conn, error) {
	enabled, _, err := s.tunnelState(ctx, tunnelID)
	if err != nil || !enabled {
		return nil, errTunnelDisabled
	}
	sess := s.tunnelHub().get(tunnelID)
	if sess == nil {
		return nil, errTunnelOffline
	}
	dialCtx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	conn, err := sess.client.DialContext(dialCtx, "tcp", address)
	if err != nil {
		return nil, err
	}
	return conn, nil
}

// BindOrVerifyTunnelClient 首次接入时自动锁定客户端 ID，后续仅允许同一客户端接入，直至管理员在后台解除绑定。
func (s *Store) BindOrVerifyTunnelClient(ctx context.Context, tunnelID, clientID string) (newlyBound bool, boundID string, err error) {
	clientID = cleanTunnelHeaderField(clientID, 64)
	if clientID == "" {
		return false, "", fail(400, "缺少客户端标识（X-Tunnel-Client-ID）")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, "", err
	}
	defer tx.Rollback()

	var current string
	var enabled int
	err = tx.QueryRowContext(ctx, `SELECT bound_client_id, enabled FROM tunnels WHERE id=?`, tunnelID).Scan(&current, &enabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, "", errTunnelNotFound
	}
	if err != nil {
		return false, "", err
	}
	if enabled == 0 {
		return false, "", errTunnelDisabled
	}
	if current == "" {
		if _, err := tx.ExecContext(ctx, `UPDATE tunnels SET bound_client_id=? WHERE id=?`, clientID, tunnelID); err != nil {
			return false, "", err
		}
		if err := tx.Commit(); err != nil {
			return false, "", err
		}
		return true, clientID, nil
	}
	if current != clientID {
		return false, current, fail(403, "该通道已绑定其他客户端，拒绝接入；如需更换设备请在后台解除绑定")
	}
	return false, current, nil
}

// UnbindTunnelClient 清空通道绑定的客户端 ID 并断开当前在线连接，允许新客户端重新首次锁定。
func (s *Store) UnbindTunnelClient(ctx context.Context, tunnelID string) (Tunnel, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE tunnels SET bound_client_id='', revision=revision+1 WHERE id=?`, tunnelID)
	if err != nil {
		return Tunnel{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return Tunnel{}, errTunnelNotFound
	}
	s.tunnelHub().kick(tunnelID)
	return s.GetTunnel(ctx, tunnelID)
}
