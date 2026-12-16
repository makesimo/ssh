package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

func (web *Web) tunnelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tunnels", web.administrator(web.listTunnels))
	mux.HandleFunc("GET /api/tunnels/options", web.protected(web.tunnelOptions))
	mux.HandleFunc("POST /api/tunnels", web.administrator(web.createTunnel))
	mux.HandleFunc("PUT /api/tunnels/{id}", web.administrator(web.updateTunnel))
	mux.HandleFunc("DELETE /api/tunnels/{id}", web.administrator(web.deleteTunnel))
	mux.HandleFunc("POST /api/tunnels/{id}/reveal", web.administrator(web.revealTunnelToken))
	mux.HandleFunc("POST /api/tunnels/{id}/rotate", web.administrator(web.rotateTunnelToken))
	mux.HandleFunc("POST /api/tunnels/{id}/disconnect", web.administrator(web.disconnectTunnel))
	mux.HandleFunc("GET /api/tunnels/{id}/forwards", web.administrator(web.listTunnelForwards))
	mux.HandleFunc("POST /api/tunnels/{id}/forwards", web.administrator(web.createTunnelForward))
	mux.HandleFunc("PUT /api/tunnels/{id}/forwards/{fid}", web.administrator(web.updateTunnelForward))
	mux.HandleFunc("DELETE /api/tunnels/{id}/forwards/{fid}", web.administrator(web.deleteTunnelForward))
	mux.HandleFunc("GET /api/tunnels/connect", web.connectTunnel)
	mux.HandleFunc("GET /api/tunnels/install.sh", web.tunnelInstallScript)
	mux.HandleFunc("GET /api/tunnels/install.ps1", web.tunnelWindowsInstallScript)
	mux.HandleFunc("GET /api/tunnels/agent/{os}/{arch}", web.tunnelAgentBinary)
}

func (web *Web) requestOrigin(r *http.Request) string {
	if web.publicOrigin != nil {
		return web.publicOrigin.String()
	}
	scheme := "http"
	if web.secureRequest(r) {
		scheme = "https"
	}
	if r.Host != "" {
		return scheme + "://" + r.Host
	}
	return ""
}

func (web *Web) tunnelAgentSearchDirs() []string {
	dirs := []string{}
	if web.tunnelAgentsDir != "" {
		dirs = append(dirs, web.tunnelAgentsDir)
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Join(filepath.Dir(exe), "agents"))
	}
	if web.store != nil && web.store.dir != "" {
		dirs = append(dirs, filepath.Join(web.store.dir, "agents"))
	}
	dirs = append(dirs, filepath.Join("bin", "agents"))
	return dirs
}

func tunnelAgentFilename(goos, goarch string) (string, bool) {
	if goarch != "amd64" && goarch != "arm64" {
		return "", false
	}
	switch goos {
	case "linux":
		return fmt.Sprintf("ssh-gateway-tunnel-%s-%s", goos, goarch), true
	case "windows":
		return fmt.Sprintf("ssh-gateway-tunnel-%s-%s.exe", goos, goarch), true
	default:
		return "", false
	}
}

func (web *Web) findTunnelAgentBinary(goos, goarch string) (string, bool) {
	filename, ok := tunnelAgentFilename(goos, goarch)
	if !ok {
		return "", false
	}
	for _, dir := range web.tunnelAgentSearchDirs() {
		candidate := filepath.Join(dir, filename)
		info, err := os.Stat(candidate)
		if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return candidate, true
		}
	}
	return "", false
}

func (web *Web) availableTunnelArches() []string {
	arches := []string{}
	for _, arch := range []string{"amd64", "arm64"} {
		if _, ok := web.findTunnelAgentBinary("linux", arch); ok {
			arches = append(arches, arch)
		}
	}
	return arches
}

func (web *Web) availableTunnelPlatforms() []string {
	platforms := []string{}
	for _, goos := range []string{"linux", "windows"} {
		for _, arch := range []string{"amd64", "arm64"} {
			if _, ok := web.findTunnelAgentBinary(goos, arch); ok {
				platforms = append(platforms, goos+"/"+arch)
			}
		}
	}
	return platforms
}

func (web *Web) listTunnels(w http.ResponseWriter, r *http.Request) {
	items, err := web.store.ListTunnels(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{
		"items":               items,
		"available_arches":    web.availableTunnelArches(),
		"available_platforms": web.availableTunnelPlatforms(),
		"server_origin":       web.requestOrigin(r),
	})
}

func (web *Web) tunnelOptions(w http.ResponseWriter, r *http.Request) {
	items, err := web.store.ListTunnelOptions(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": items})
}

func (web *Web) createTunnel(w http.ResponseWriter, r *http.Request) {
	var input TunnelInput
	if err := decodeJSON(w, r, &input); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	item, token, err := web.store.CreateTunnel(r.Context(), input.Name, input.Remark, enabled)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(item.ID, sourceIP(r), "反连通道已创建："+item.Name)
	jsonResponse(w, 200, map[string]any{"item": item, "token": token})
}

func (web *Web) updateTunnel(w http.ResponseWriter, r *http.Request) {
	var input TunnelInput
	if err := decodeJSON(w, r, &input); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	id := r.PathValue("id")
	item, err := web.store.UpdateTunnel(r.Context(), id, input)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(item.ID, sourceIP(r), "反连通道配置已更新："+item.Name)
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) deleteTunnel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := web.store.DeleteTunnel(r.Context(), id); err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(id, sourceIP(r), "反连通道已删除")
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func (web *Web) revealTunnelToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	token, err := web.store.RevealTunnelToken(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]string{"token": token})
}

func (web *Web) rotateTunnelToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	item, token, err := web.store.RotateTunnelToken(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(item.ID, sourceIP(r), "反连通道令牌已重置："+item.Name)
	jsonResponse(w, 200, map[string]any{"item": item, "token": token})
}

func (web *Web) disconnectTunnel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := web.store.GetTunnel(r.Context(), id); err != nil {
		machineFailure(w, err)
		return
	}
	kicked := web.store.tunnelHub().kick(id)
	if kicked {
		web.store.logEvent(id, sourceIP(r), "已手动断开反连通道连接")
	}
	jsonResponse(w, 200, map[string]bool{"ok": true, "disconnected": kicked})
}

func (web *Web) listTunnelForwards(w http.ResponseWriter, r *http.Request) {
	items, err := web.store.ListTunnelForwards(r.Context(), r.PathValue("id"))
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"items": items})
}

func (web *Web) createTunnelForward(w http.ResponseWriter, r *http.Request) {
	var input TunnelForwardInput
	if err := decodeJSON(w, r, &input); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	tunnelID := r.PathValue("id")
	item, err := web.store.CreateTunnelForward(r.Context(), tunnelID, input)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(tunnelID, sourceIP(r), "反连通道下发端口已创建："+item.Name)
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) updateTunnelForward(w http.ResponseWriter, r *http.Request) {
	var input TunnelForwardInput
	if err := decodeJSON(w, r, &input); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	tunnelID := r.PathValue("id")
	forwardID := r.PathValue("fid")
	item, err := web.store.UpdateTunnelForward(r.Context(), tunnelID, forwardID, input)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(tunnelID, sourceIP(r), "反连通道下发端口已更新："+item.Name)
	jsonResponse(w, 200, map[string]any{"item": item})
}

func (web *Web) deleteTunnelForward(w http.ResponseWriter, r *http.Request) {
	tunnelID := r.PathValue("id")
	forwardID := r.PathValue("fid")
	if err := web.store.DeleteTunnelForward(r.Context(), tunnelID, forwardID); err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(tunnelID, sourceIP(r), "反连通道下发端口已删除")
	jsonResponse(w, 200, map[string]bool{"ok": true})
}

func bearerTokenFromRequest(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(auth[7:])
}

func (web *Web) authenticateTunnelRequest(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	ip, now := sourceIP(r), time.Now()
	web.mu.Lock()
	for key, value := range web.tunnelAttempts {
		if now.After(value.until) {
			delete(web.tunnelAttempts, key)
		}
	}
	attempt := web.tunnelAttempts[ip]
	if attempt.count >= 30 || len(web.tunnelAttempts) >= 1024 {
		web.mu.Unlock()
		apiError(w, 429, "通道认证尝试过多，请稍后再试")
		return "", "", false
	}
	web.mu.Unlock()

	token := bearerTokenFromRequest(r)
	id, name, err := web.store.authenticateTunnel(r.Context(), token)
	if err != nil {
		web.mu.Lock()
		attempt = web.tunnelAttempts[ip]
		if attempt.count == 0 {
			attempt.until = now.Add(time.Minute)
		}
		attempt.count++
		web.tunnelAttempts[ip] = attempt
		web.mu.Unlock()
		if errors.Is(err, ErrMasterLocked) {
			apiError(w, 423, ErrMasterLocked.Error())
		} else {
			apiError(w, 401, errTunnelInvalid.Error())
		}
		return "", "", false
	}
	web.mu.Lock()
	delete(web.tunnelAttempts, ip)
	web.mu.Unlock()
	return id, name, true
}

func (web *Web) connectTunnel(w http.ResponseWriter, r *http.Request) {
	tunnelID, tunnelName, ok := web.authenticateTunnelRequest(w, r)
	if !ok {
		return
	}
	ws, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ws.SetReadLimit(tunnelWebSocketReadLimit)
	defer ws.CloseNow()

	connCtx, connCancel := context.WithCancel(web.ctx)
	defer connCancel()

	rawConn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
	_ = rawConn.SetDeadline(time.Now().Add(handshakeTimeout))
	sshConfig := &ssh.ClientConfig{
		User:            "ssh-gateway-tunnel",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
	}
	clientConn, chans, reqs, err := ssh.NewClientConn(rawConn, tunnelID, sshConfig)
	if err != nil {
		web.store.logEvent(tunnelID, sourceIP(r), "反连通道握手失败")
		return
	}
	_ = rawConn.SetDeadline(time.Time{})
	client := ssh.NewClient(clientConn, chans, reqs)

	now := time.Now().UTC()
	meta := tunnelMeta{
		RemoteAddr: sourceIP(r),
		LocalIPs:   parseTunnelLocalIPs(r.Header.Get("X-Tunnel-Local-IPs")),
		Hostname:   cleanTunnelHeaderField(r.Header.Get("X-Tunnel-Hostname"), 128),
		OS:         cleanTunnelHeaderField(r.Header.Get("X-Tunnel-OS"), 32),
		Arch:       cleanTunnelHeaderField(r.Header.Get("X-Tunnel-Arch"), 32),
		Version:    cleanTunnelHeaderField(r.Header.Get("X-Tunnel-Version"), 32),
	}
	sess := &tunnelSession{
		id:            tunnelID,
		connID:        uuid.NewString(),
		client:        client,
		cancel:        connCancel,
		connectedAt:   now,
		lastHeartbeat: now,
		meta:          meta,
	}
	replaced, registered := web.store.tunnelHub().register(sess)
	if !registered {
		sess.close()
		return
	}
	if replaced != nil {
		replaced.close()
	}
	defer func() {
		web.store.tunnelHub().unregister(tunnelID, sess.connID)
		sess.close()
		touchCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		web.store.touchTunnelSeen(touchCtx, tunnelID, meta)
		cancel()
		web.store.logEvent(tunnelID, meta.RemoteAddr, "反连通道已下线："+tunnelName)
	}()

	web.store.touchTunnelSeen(connCtx, tunnelID, meta)
	web.store.logEvent(tunnelID, meta.RemoteAddr, "反连通道已上线："+tunnelName)

	// 接收内网通道程序发起的“服务器端口带下去”转发连接请求。
	forwardChans := client.HandleChannelOpen(tunnelForwardChannelType)
	forwardSlots := make(chan struct{}, maxTunnelForwardStreams)
	go func() {
		for incoming := range forwardChans {
			select {
			case forwardSlots <- struct{}{}:
			default:
				_ = incoming.Reject(ssh.ResourceShortage, "too many forward streams")
				continue
			}
			go func(ch ssh.NewChannel) {
				defer func() { <-forwardSlots }()
				web.handleIncomingTunnelForward(connCtx, sess, ch)
			}(incoming)
		}
	}()

	// 通道上线后立即同步已启用的下发端口规则，断线重连后自动恢复。
	go func() {
		specs, err := web.store.activeTunnelForwardSpecs(connCtx, tunnelID)
		if err == nil && len(specs) > 0 {
			_ = sess.syncForwards(connCtx, specs)
		}
	}()

	// 定时双向心跳：测量延迟、同步下发端口实时状态并在静默断网时及时下线。
	interval, timeout := web.store.tunnelHeartbeats()
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		lastDBTouch := now
		for {
			select {
			case <-connCtx.Done():
				return
			case <-ticker.C:
				start := time.Now()
				type hbResult struct {
					reply []byte
					err   error
				}
				done := make(chan hbResult, 1)
				go func() {
					_, reply, err := client.SendRequest(tunnelKeepaliveRequest, true, nil)
					done <- hbResult{reply: reply, err: err}
				}()
				timer := time.NewTimer(timeout)
				var res hbResult
				select {
				case res = <-done:
					timer.Stop()
				case <-timer.C:
					res.err = errors.New("heartbeat timeout")
				case <-connCtx.Done():
					timer.Stop()
					return
				}
				if res.err != nil {
					sess.close()
					return
				}
				if len(res.reply) > 0 {
					var reports []tunnelForwardReport
					if json.Unmarshal(res.reply, &reports) == nil {
						sess.applyForwardReports(reports)
					}
				}
				hbTime := time.Now().UTC()
				sess.recordHeartbeat(hbTime, time.Since(start))
				if hbTime.Sub(lastDBTouch) >= time.Minute {
					lastDBTouch = hbTime
					web.store.touchTunnelSeen(connCtx, tunnelID, meta)
				}
			}
		}
	}()

	_ = client.Wait()
}

func (web *Web) tunnelAgentBinary(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := web.authenticateTunnelRequest(w, r); !ok {
		return
	}
	goos := r.PathValue("os")
	goarch := r.PathValue("arch")
	path, ok := web.findTunnelAgentBinary(goos, goarch)
	if !ok {
		apiError(w, 404, "服务端未找到对应架构的反连通道程序，请先构建通道程序")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		apiError(w, 500, "读取反连通道程序失败")
		return
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		apiError(w, 500, "校验反连通道程序失败")
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		apiError(w, 500, "读取反连通道程序失败")
		return
	}
	info, err := f.Stat()
	if err != nil {
		apiError(w, 500, "读取反连通道程序失败")
		return
	}
	downloadName, _ := tunnelAgentFilename(goos, goarch)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, downloadName))
	w.Header().Set("X-Agent-SHA256", hex.EncodeToString(sum.Sum(nil)))
	w.Header().Set("Content-Length", fmt.Sprint(info.Size()))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

func (web *Web) tunnelInstallScript(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := web.authenticateTunnelRequest(w, r); !ok {
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, tunnelLinuxInstallScript)
}

func (web *Web) tunnelWindowsInstallScript(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := web.authenticateTunnelRequest(w, r); !ok {
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, tunnelWindowsPowerShellInstallScript)
}

const tunnelLinuxInstallScript = `#!/bin/sh
set -eu

SERVER=""
TOKEN=""
SERVICE="ssh-gateway-tunnel"
ALLOW_ALL="0"
INSECURE="0"
UNINSTALL="0"

while [ "$#" -gt 0 ]; do
  case "$1" in
    --server) SERVER="${2:-}"; shift 2 ;;
    --token) TOKEN="${2:-}"; shift 2 ;;
    --service) SERVICE="${2:-}"; shift 2 ;;
    --allow-all) ALLOW_ALL="1"; shift ;;
    --insecure) INSECURE="1"; shift ;;
    --uninstall) UNINSTALL="1"; shift ;;
    *) echo "Unknown argument: $1" >&2; exit 2 ;;
  esac
done

case "$SERVICE" in
  ''|*[!A-Za-z0-9._-]*) echo "Invalid service name: $SERVICE" >&2; exit 2 ;;
esac

BIN_PATH="/usr/local/bin/ssh-gateway-tunnel"
ENV_DIR="/etc/ssh-gateway-tunnel"
ENV_FILE="$ENV_DIR/$SERVICE.env"
UNIT_FILE="/etc/systemd/system/$SERVICE.service"

if [ "$UNINSTALL" = "1" ]; then
  if command -v systemctl >/dev/null 2>&1; then
    systemctl disable --now "$SERVICE" >/dev/null 2>&1 || true
  fi
  rm -f "$UNIT_FILE" "$ENV_FILE"
  if command -v systemctl >/dev/null 2>&1; then
    systemctl daemon-reload || true
  fi
  echo "Removed service $SERVICE"
  exit 0
fi

if [ -z "$SERVER" ] || [ -z "$TOKEN" ]; then
  echo "Usage: ... | sudo sh -s -- --server <gateway-url> --token <tunnel-token> [--service name] [--allow-all] [--insecure]" >&2
  exit 2
fi

if [ "$(id -u)" -ne 0 ]; then
  echo "Please run this installer as root (e.g. via sudo)." >&2
  exit 1
fi

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
if [ "$OS" != "linux" ]; then
  echo "Only Linux is supported by this installer (detected: $OS)." >&2
  exit 1
fi

RAW_ARCH="$(uname -m)"
case "$RAW_ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  aarch64|arm64) ARCH="arm64" ;;
  *) echo "Unsupported CPU architecture: $RAW_ARCH" >&2; exit 1 ;;
esac

SERVER="${SERVER%/}"
DOWNLOAD_URL="$SERVER/api/tunnels/agent/linux/$ARCH"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT
TMP_BIN="$TMP_DIR/ssh-gateway-tunnel"
TMP_HDR="$TMP_DIR/headers.txt"

CURL_FLAGS="-fsSL"
if [ "$INSECURE" = "1" ]; then
  CURL_FLAGS="$CURL_FLAGS -k"
fi

echo "Downloading ssh-gateway-tunnel (linux/$ARCH)..."
if command -v curl >/dev/null 2>&1; then
  # shellcheck disable=SC2086
  curl $CURL_FLAGS -D "$TMP_HDR" -H "Authorization: Bearer $TOKEN" -o "$TMP_BIN" "$DOWNLOAD_URL"
else
  echo "curl is required to download the tunnel agent." >&2
  exit 1
fi

EXPECTED_SHA="$(awk 'tolower($1)=="x-agent-sha256:" {gsub(/\r/,"",$2); print tolower($2)}' "$TMP_HDR" | tail -n 1)"
if [ -n "$EXPECTED_SHA" ] && command -v sha256sum >/dev/null 2>&1; then
  ACTUAL_SHA="$(sha256sum "$TMP_BIN" | awk '{print tolower($1)}')"
  if [ "$ACTUAL_SHA" != "$EXPECTED_SHA" ]; then
    echo "SHA256 checksum mismatch!" >&2
    exit 1
  fi
fi

install -m 0755 "$TMP_BIN" "$BIN_PATH"
install -d -m 0700 "$ENV_DIR"
umask 077
cat > "$ENV_FILE" <<EOF
SSH_GATEWAY_TUNNEL_SERVER=$SERVER
SSH_GATEWAY_TUNNEL_TOKEN=$TOKEN
SSH_GATEWAY_TUNNEL_ALLOW_ALL=$ALLOW_ALL
SSH_GATEWAY_TUNNEL_INSECURE=$INSECURE
EOF
chmod 0600 "$ENV_FILE"

if command -v systemctl >/dev/null 2>&1; then
  cat > "$UNIT_FILE" <<EOF
[Unit]
Description=SSH Gateway Reverse Tunnel ($SERVICE)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
EnvironmentFile=$ENV_FILE
ExecStart=$BIN_PATH
Restart=always
RestartSec=5
NoNewPrivileges=yes

[Install]
WantedBy=multi-user.target
EOF
  systemctl daemon-reload
  systemctl enable --now "$SERVICE"
  echo "Installed and started systemd service: $SERVICE"
  echo "Check logs: journalctl -u $SERVICE -f"
else
  echo "systemd not found. Installed binary to $BIN_PATH and env file to $ENV_FILE."
  echo "Start manually: set -a && . $ENV_FILE && set +a && $BIN_PATH"
fi
`

const tunnelWindowsPowerShellInstallScript = `param(
  [string]$Server = "",
  [string]$Token = "",
  [string]$Service = "ssh-gateway-tunnel",
  [switch]$EnableSSH,
  [switch]$EnableVNC,
  [int]$VNCPort = 5900,
  [string]$VNCBinary = "",
  [switch]$SkipTightVNCHardening,
  [switch]$AllowAll,
  [switch]$Insecure,
  [switch]$Uninstall
)

$ErrorActionPreference = "Stop"

if ($Service -notmatch '^[A-Za-z0-9._-]+$') {
  throw "Invalid service name: $Service"
}

$principal = New-Object Security.Principal.WindowsPrincipal([Security.Principal.WindowsIdentity]::GetCurrent())
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
  throw "Please run this installer in an elevated (Administrator) PowerShell."
}

$InstallDir = Join-Path $env:ProgramData "SSHGatewayTunnel"
$BinPath = Join-Path $InstallDir "ssh-gateway-tunnel.exe"
$EnvFile = Join-Path $InstallDir "$Service.env"
$HostKeyFile = Join-Path $InstallDir "$Service.hostkey"

if ($Uninstall) {
  if (Test-Path $BinPath) {
    & $BinPath -service-uninstall -service-name $Service | Out-Null
  } else {
    & sc.exe stop $Service 2>$null | Out-Null
    & sc.exe delete $Service 2>$null | Out-Null
  }
  if (Test-Path $EnvFile) {
    Remove-Item -Force $EnvFile
  }
  Write-Host "Removed Windows service: $Service"
  exit 0
}

if ([string]::IsNullOrWhiteSpace($Server) -or [string]::IsNullOrWhiteSpace($Token)) {
  throw "Usage: install.ps1 -Server <gateway-url> -Token <tunnel-token> [-Service name] [-EnableSSH] [-EnableVNC] [-VNCPort 5900] [-VNCBinary path] [-AllowAll] [-Insecure]"
}

$rawArch = $env:PROCESSOR_ARCHITECTURE
switch -Regex ($rawArch) {
  '^(AMD64|x86_64)$' { $Arch = "amd64" }
  '^ARM64$'          { $Arch = "arm64" }
  default            { throw "Unsupported CPU architecture: $rawArch" }
}

[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
if ($Insecure) {
  try {
    add-type @"
using System.Net;
using System.Security.Cryptography.X509Certificates;
public class TrustAllCertsPolicy : ICertificatePolicy {
  public bool CheckValidationResult(ServicePoint sp, X509Certificate cert, WebRequest req, int problem) { return true; }
}
"@
    [System.Net.ServicePointManager]::CertificatePolicy = New-Object TrustAllCertsPolicy
  } catch {}
}

$Server = $Server.TrimEnd('/')
$DownloadURL = "$Server/api/tunnels/agent/windows/$Arch"
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$TmpBin = Join-Path $InstallDir "$Service.download.exe"

Write-Host "Downloading ssh-gateway-tunnel (windows/$Arch)..."
$headers = @{ Authorization = "Bearer $Token" }
$resp = Invoke-WebRequest -Uri $DownloadURL -Headers $headers -OutFile $TmpBin -UseBasicParsing -PassThru
$expectedSha = ""
if ($resp.Headers["X-Agent-SHA256"]) {
  $expectedSha = ([string]$resp.Headers["X-Agent-SHA256"]).Trim().ToLowerInvariant()
}
if (-not [string]::IsNullOrWhiteSpace($expectedSha)) {
  $actualSha = (Get-FileHash -Path $TmpBin -Algorithm SHA256).Hash.Trim().ToLowerInvariant()
  if ($actualSha -ne $expectedSha) {
    Remove-Item -Force $TmpBin
    throw "SHA256 checksum mismatch!"
  }
}

# Stop existing service before replacing the binary.
& sc.exe stop $Service 2>$null | Out-Null
Start-Sleep -Milliseconds 500
Move-Item -Force $TmpBin $BinPath

$envLines = @(
  "SSH_GATEWAY_TUNNEL_SERVER=$Server",
  "SSH_GATEWAY_TUNNEL_TOKEN=$Token",
  "SSH_GATEWAY_TUNNEL_ALLOW_ALL=$(if ($AllowAll) { '1' } else { '0' })",
  "SSH_GATEWAY_TUNNEL_INSECURE=$(if ($Insecure) { '1' } else { '0' })",
  "SSH_GATEWAY_TUNNEL_ENABLE_SSH=$(if ($EnableSSH) { '1' } else { '0' })",
  "SSH_GATEWAY_TUNNEL_SSH_HOST_KEY_FILE=$HostKeyFile",
  "SSH_GATEWAY_TUNNEL_ENABLE_VNC=$(if ($EnableVNC) { '1' } else { '0' })",
  "SSH_GATEWAY_TUNNEL_VNC_PORT=$VNCPort"
)
if (-not [string]::IsNullOrWhiteSpace($VNCBinary)) {
  $envLines += "SSH_GATEWAY_TUNNEL_VNC_BIN=$VNCBinary"
}
[System.IO.File]::WriteAllLines($EnvFile, $envLines, [System.Text.UTF8Encoding]::new($false))

# Restrict ACLs on the env file so only SYSTEM and Administrators can read secrets.
& icacls $EnvFile /inheritance:r /grant:r "SYSTEM:(R,W)" "Administrators:(R,W)" | Out-Null

if ($EnableVNC -and -not $SkipTightVNCHardening) {
  $tvnRegPath = "HKLM:\SOFTWARE\TightVNC\Server"
  $tvnSvc = Get-Service -Name "tvnserver" -ErrorAction SilentlyContinue
  if ($tvnSvc -or (Test-Path $tvnRegPath)) {
    Write-Host "Hardening TightVNC Server to loopback-only (127.0.0.1:$VNCPort)..."
    New-Item -Path $tvnRegPath -Force | Out-Null
    New-ItemProperty -Path $tvnRegPath -Name "AllowLoopback" -Value 1 -PropertyType DWord -Force | Out-Null
    New-ItemProperty -Path $tvnRegPath -Name "LoopbackOnly" -Value 1 -PropertyType DWord -Force | Out-Null
    New-ItemProperty -Path $tvnRegPath -Name "RfbPort" -Value $VNCPort -PropertyType DWord -Force | Out-Null
    New-ItemProperty -Path $tvnRegPath -Name "AcceptHttpConnections" -Value 0 -PropertyType DWord -Force | Out-Null
    if ($tvnSvc) {
      try {
        Restart-Service -Name "tvnserver" -Force -ErrorAction Stop
        Write-Host "Restarted TightVNC service (tvnserver) with loopback-only policy."
      } catch {
        Write-Warning "Updated TightVNC registry settings, but failed to restart tvnserver: $_"
      }
    }
  } else {
    Write-Host "TightVNC service (tvnserver) not detected; skipping TightVNC loopback hardening."
  }
}

& $BinPath -service-install -service-name $Service -env-file $EnvFile
if ($LASTEXITCODE -ne 0) {
  throw "Failed to install and start Windows service $Service (exit code $LASTEXITCODE)"
}

Write-Host "Installed and started Windows service: $Service"
Write-Host "Config file: $EnvFile"
`
