package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"
)

func (web *Web) tunnelRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/tunnels", web.administrator(web.listTunnels))
	mux.HandleFunc("GET /api/tunnels/options", web.protected(web.tunnelOptions))
	mux.HandleFunc("GET /api/tunnels/{id}", web.administrator(web.getTunnel))
	mux.HandleFunc("GET /api/tunnels/{id}/vnc", web.administrator(web.tunnelVNC))
	mux.HandleFunc("POST /api/tunnels", web.administrator(web.createTunnel))
	mux.HandleFunc("PUT /api/tunnels/{id}", web.administrator(web.updateTunnel))
	mux.HandleFunc("DELETE /api/tunnels/{id}", web.administrator(web.deleteTunnel))
	mux.HandleFunc("POST /api/tunnels/{id}/reveal", web.administrator(web.revealTunnelToken))
	mux.HandleFunc("POST /api/tunnels/{id}/rotate", web.administrator(web.rotateTunnelToken))
	mux.HandleFunc("POST /api/tunnels/{id}/disconnect", web.administrator(web.disconnectTunnel))
	mux.HandleFunc("POST /api/tunnels/{id}/uninstall-agent", web.administrator(web.uninstallTunnelAgent))
	mux.HandleFunc("POST /api/tunnels/{id}/unbind", web.administrator(web.unbindTunnel))
	mux.HandleFunc("POST /api/tunnels/{id}/install-vnc", web.administrator(web.installTunnelVNC))
	mux.HandleFunc("POST /api/tunnels/{id}/uninstall-vnc", web.administrator(web.uninstallTunnelVNC))
	mux.HandleFunc("POST /api/tunnels/{id}/reveal-vnc-password", web.administrator(web.revealTunnelVNCPassword))
	mux.HandleFunc("GET /api/tunnels/{id}/forwards", web.administrator(web.listTunnelForwards))
	mux.HandleFunc("POST /api/tunnels/{id}/forwards", web.administrator(web.createTunnelForward))
	mux.HandleFunc("PUT /api/tunnels/{id}/forwards/{fid}", web.administrator(web.updateTunnelForward))
	mux.HandleFunc("DELETE /api/tunnels/{id}/forwards/{fid}", web.administrator(web.deleteTunnelForward))
	// 统一在 /api/public/tunnels/* 暴露免 SSO 通道端点（均强制校验 Bearer 通道令牌），
	// 方便外层反代仅放行 /api/public/*；同时保留 /api/tunnels/* 路径向后兼容。
	web.registerPublicTunnelRoutes(mux)
}

func (web *Web) registerPublicTunnelRoutes(mux *http.ServeMux) {
	for _, prefix := range []string{"/api/public/tunnels", "/api/tunnels"} {
		mux.HandleFunc("GET "+prefix+"/connect", web.connectTunnel)
		mux.HandleFunc("GET "+prefix+"/install.sh", web.tunnelInstallScript)
		mux.HandleFunc("GET "+prefix+"/install.ps1", web.tunnelWindowsInstallScript)
		mux.HandleFunc("GET "+prefix+"/agent/{os}/{arch}", web.tunnelAgentBinary)
		mux.HandleFunc("GET "+prefix+"/vnc/windows/{arch}", web.tunnelVNCInstaller)
		mux.HandleFunc("POST "+prefix+"/vnc-password", web.syncTunnelVNCPassword)
	}
}

// PublicTunnelHandler 仅暴露免 SSO 的反连通道公开端点（均强制校验 Bearer 通道令牌），
// 供桌面端本机模式对外提供 Agent 下载、VNC 安装包下载与通道接入，不暴露后台管理页面。
func (web *Web) PublicTunnelHandler() http.Handler {
	mux := http.NewServeMux()
	web.registerPublicTunnelRoutes(mux)
	return mux
}

func isLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "" || h == "localhost" || h == "wails.localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsUnspecified()
	}
	return false
}

func detectLocalLANIPv4s() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := map[string]struct{}{}
	privateIPs := []string{}
	otherIPs := []string{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			var ip net.IP
			switch v := addr.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			v4 := ip.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() || v4.IsUnspecified() {
				continue
			}
			s := v4.String()
			if _, ok := seen[s]; ok {
				continue
			}
			seen[s] = struct{}{}
			if v4.IsPrivate() {
				privateIPs = append(privateIPs, s)
			} else {
				otherIPs = append(otherIPs, s)
			}
		}
	}
	sort.Strings(privateIPs)
	sort.Strings(otherIPs)
	return append(privateIPs, otherIPs...)
}

func (web *Web) tunnelHTTPPort(r *http.Request) string {
	if web.tunnelHTTPAddress != "" {
		if _, port, err := net.SplitHostPort(web.tunnelHTTPAddress); err == nil && port != "" {
			return port
		}
	}
	if r != nil && r.Host != "" {
		if _, port, err := net.SplitHostPort(r.Host); err == nil && port != "" {
			return port
		}
		if web.secureRequest(r) {
			return "443"
		}
		return "80"
	}
	return "8080"
}

func formatOriginHostPort(scheme, host, port string) string {
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") || port == "" {
		return scheme + "://" + host
	}
	return scheme + "://" + net.JoinHostPort(host, port)
}

func (web *Web) suggestedTunnelOrigins(r *http.Request) []string {
	seen := map[string]struct{}{}
	out := []string{}
	add := func(raw string) {
		v := strings.TrimRight(strings.TrimSpace(raw), "/")
		if v == "" {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}

	if web.publicOrigin != nil {
		add(web.publicOrigin.String())
	}

	scheme := "http"
	if r != nil && web.secureRequest(r) {
		scheme = "https"
	}
	reqHostOnly := ""
	if r != nil && r.Host != "" {
		if h, _, err := net.SplitHostPort(r.Host); err == nil {
			reqHostOnly = h
		} else {
			reqHostOnly = r.Host
		}
		if !isLoopbackHost(reqHostOnly) {
			add(scheme + "://" + r.Host)
		}
	}

	port := web.tunnelHTTPPort(r)
	lanScheme := "http"
	if !web.localDesktop && r != nil && web.secureRequest(r) {
		lanScheme = "https"
	}
	if relayHost := strings.TrimSpace(web.relayHost); relayHost != "" && !isLoopbackHost(relayHost) {
		add(formatOriginHostPort(lanScheme, relayHost, port))
	}
	for _, ip := range detectLocalLANIPv4s() {
		add(formatOriginHostPort(lanScheme, ip, port))
	}
	if r != nil && r.Host != "" && isLoopbackHost(reqHostOnly) {
		add(scheme + "://" + r.Host)
	}
	if len(out) == 0 {
		add(formatOriginHostPort("http", "127.0.0.1", port))
	}
	return out
}

func (web *Web) requestOrigin(r *http.Request) string {
	if web.publicOrigin != nil {
		return web.publicOrigin.String()
	}
	if suggested := web.suggestedTunnelOrigins(r); len(suggested) > 0 {
		return suggested[0]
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
		return fmt.Sprintf("ssh-ai-agent-%s-%s", goos, goarch), true
	case "windows":
		if goarch == "amd64" {
			return "ssh-ai-agent.exe", true
		}
		return fmt.Sprintf("ssh-ai-agent-%s.exe", goarch), true
	default:
		return "", false
	}
}

func (web *Web) findTunnelAgentBinary(goos, goarch string) (string, bool) {
	filename, ok := tunnelAgentFilename(goos, goarch)
	if !ok {
		return "", false
	}
	candidates := []string{filename}
	if goos == "linux" {
		candidates = append(candidates, fmt.Sprintf("ssh-gateway-tunnel-linux-%s", goarch))
	} else if goos == "windows" {
		candidates = append(candidates, fmt.Sprintf("ssh-gateway-tunnel-windows-%s.exe", goarch))
	}
	for _, dir := range web.tunnelAgentSearchDirs() {
		for _, name := range candidates {
			candidate := filepath.Join(dir, name)
			info, err := os.Stat(candidate)
			if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				return candidate, true
			}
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

func (web *Web) findTunnelVNCInstaller(goarch string) (string, string, bool) {
	var candidates []string
	switch goarch {
	case "amd64":
		candidates = []string{"tightvnc-windows-amd64.msi", "tightvnc-64bit.msi"}
	case "arm64":
		candidates = []string{"tightvnc-windows-arm64.msi", "tightvnc-windows-amd64.msi", "tightvnc-64bit.msi"}
	default:
		return "", "", false
	}
	for _, dir := range web.tunnelAgentSearchDirs() {
		for _, name := range candidates {
			candidate := filepath.Join(dir, name)
			info, err := os.Stat(candidate)
			if err == nil && info.Mode().IsRegular() && info.Size() > 0 {
				return candidate, name, true
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		var matched string
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			lower := strings.ToLower(entry.Name())
			if !strings.HasPrefix(lower, "tightvnc") || !strings.HasSuffix(lower, ".msi") {
				continue
			}
			is64 := strings.Contains(lower, "64bit") || strings.Contains(lower, "amd64") || strings.Contains(lower, "x64")
			isArm64 := strings.Contains(lower, "arm64")
			if (goarch == "amd64" && !is64) || (goarch == "arm64" && !isArm64 && !is64) {
				continue
			}
			info, statErr := entry.Info()
			if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
				continue
			}
			if matched == "" || entry.Name() > matched {
				matched = entry.Name()
			}
		}
		if matched != "" {
			return filepath.Join(dir, matched), matched, true
		}
	}
	return "", "", false
}

func (web *Web) availableTunnelVNCInstallers() []string {
	out := []string{}
	for _, arch := range []string{"amd64", "arm64"} {
		if _, _, ok := web.findTunnelVNCInstaller(arch); ok {
			out = append(out, "windows/"+arch)
		}
	}
	return out
}

func (web *Web) listTunnels(w http.ResponseWriter, r *http.Request) {
	items, err := web.store.ListTunnels(r.Context())
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{
		"items":                    items,
		"available_arches":         web.availableTunnelArches(),
		"available_platforms":      web.availableTunnelPlatforms(),
		"available_vnc_installers": web.availableTunnelVNCInstallers(),
		"server_origin":            web.requestOrigin(r),
		"suggested_origins":        web.suggestedTunnelOrigins(r),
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
	item, token, err := web.store.CreateTunnel(r.Context(), input.Name, input.Remark, enabled, input.OSType)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(item.ID, sourceIP(r), "反连通道已创建："+item.Name)
	jsonResponse(w, 200, map[string]any{"item": item, "token": token})
}

func (web *Web) getTunnel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	item, err := web.store.GetTunnel(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}
	jsonResponse(w, 200, map[string]any{"item": item})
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
	if _, err := web.store.CanDeleteTunnel(r.Context(), id); err != nil {
		machineFailure(w, err)
		return
	}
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

func (web *Web) revealTunnelVNCPassword(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := web.store.GetTunnel(r.Context(), id); err != nil {
		machineFailure(w, err)
		return
	}
	pwd, err := web.store.TunnelVNCPassword(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	jsonResponse(w, 200, map[string]string{"password": pwd})
}

func (web *Web) syncTunnelVNCPassword(w http.ResponseWriter, r *http.Request) {
	tunnelID, tunnelName, ok := web.authenticateTunnelRequest(w, r)
	if !ok {
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		apiError(w, 400, err.Error())
		return
	}
	pwd := strings.TrimSpace(req.Password)
	if len(pwd) > 64 {
		apiError(w, 400, "VNC 密码长度不能超过 64 位")
		return
	}
	if err := web.store.SetTunnelVNCPassword(r.Context(), tunnelID, pwd); err != nil {
		apiError(w, 500, "同步通道 VNC 密码失败："+err.Error())
		return
	}
	web.store.SetTunnelVNCInstalled(r.Context(), tunnelID, pwd != "")
	if pwd != "" {
		web.store.logEvent(tunnelID, sourceIP(r), "通道已同步托管 VNC 密码："+tunnelName)
	} else {
		web.store.logEvent(tunnelID, sourceIP(r), "通道已清除托管 VNC 密码："+tunnelName)
	}
	w.Header().Set("Cache-Control", "no-store")
	jsonResponse(w, 200, map[string]any{"ok": true, "has_vnc_password": pwd != ""})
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

func (web *Web) unbindTunnel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	item, err := web.store.UnbindTunnelClient(r.Context(), id)
	if err != nil {
		machineFailure(w, err)
		return
	}
	web.store.logEvent(id, sourceIP(r), "已解除通道客户端绑定："+item.Name)
	jsonResponse(w, 200, map[string]any{"item": item})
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
	clientID := cleanTunnelHeaderField(r.Header.Get("X-Tunnel-Client-ID"), 64)
	newlyBound, boundID, err := web.store.BindOrVerifyTunnelClient(r.Context(), tunnelID, clientID)
	if err != nil {
		web.store.logEvent(tunnelID, sourceIP(r), fmt.Sprintf("拒绝通道客户端接入（上报 %q，已绑定 %q）", clientID, boundID))
		machineFailure(w, err)
		return
	}
	if newlyBound {
		web.store.logEvent(tunnelID, sourceIP(r), fmt.Sprintf("通道首次自动绑定客户端：%s（%s）", clientID, tunnelName))
	}
	if existing := web.store.tunnelHub().get(tunnelID); existing != nil {
		if existing.probeAlive(1500 * time.Millisecond) {
			web.store.logEvent(tunnelID, sourceIP(r), "拒绝重复客户端接入（已有客户端在线）："+tunnelName)
			apiError(w, 409, "该通道已有客户端在线，拒绝重复连接")
			return
		}
		web.store.tunnelHub().kickIfSame(tunnelID, existing.connID)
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
	var reportedVNC *bool
	switch strings.TrimSpace(r.Header.Get("X-Tunnel-VNC")) {
	case "1", "true":
		v := true
		reportedVNC = &v
	case "0", "false":
		v := false
		reportedVNC = &v
	}
	meta := tunnelMeta{
		RemoteAddr:   sourceIP(r),
		LocalIPs:     parseTunnelLocalIPs(r.Header.Get("X-Tunnel-Local-IPs")),
		Hostname:     cleanTunnelHeaderField(r.Header.Get("X-Tunnel-Hostname"), 128),
		OS:           cleanTunnelHeaderField(r.Header.Get("X-Tunnel-OS"), 32),
		Arch:         cleanTunnelHeaderField(r.Header.Get("X-Tunnel-Arch"), 32),
		Version:      cleanTunnelHeaderField(r.Header.Get("X-Tunnel-Version"), 32),
		VNCInstalled: reportedVNC,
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
	if _, registered := web.store.tunnelHub().registerExclusive(sess); !registered {
		sess.close()
		return
	}
	defer func() {
		web.store.tunnelHub().unregister(tunnelID, sess.connID)
		sess.close()
		touchCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		web.store.touchTunnelSeen(touchCtx, tunnelID, sess.snapshotMeta())
		cancel()
		web.store.logEvent(tunnelID, meta.RemoteAddr, "反连通道已下线："+tunnelName)
	}()

	web.store.touchTunnelSeen(connCtx, tunnelID, sess.snapshotMeta())
	web.store.logEvent(tunnelID, meta.RemoteAddr, "反连通道已上线："+tunnelName)

	// 兼容尚未上报 X-Tunnel-VNC 的旧版 Windows 客户端：上线后自动通过隧道探测一次 VNC 端口就绪状态。
	if reportedVNC == nil && strings.EqualFold(meta.OS, "windows") {
		go func() {
			probeCtx, cancel := context.WithTimeout(connCtx, 1500*time.Millisecond)
			defer cancel()
			ready := web.probeTunnelVNCReady(probeCtx, tunnelID, TunnelAgentVNCPort)
			if connCtx.Err() == nil && sess.setVNCInstalled(ready) {
				web.store.SetTunnelVNCInstalled(connCtx, tunnelID, ready)
			}
		}()
	}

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
					var hbReply tunnelKeepaliveReply
					if res.reply[0] == '{' && json.Unmarshal(res.reply, &hbReply) == nil {
						sess.applyForwardReports(hbReply.Forwards)
						if hbReply.VNCInstalled != nil && sess.setVNCInstalled(*hbReply.VNCInstalled) {
							web.store.SetTunnelVNCInstalled(connCtx, tunnelID, *hbReply.VNCInstalled)
						}
					} else {
						var reports []tunnelForwardReport
						if json.Unmarshal(res.reply, &reports) == nil {
							sess.applyForwardReports(reports)
						}
					}
				}
				hbTime := time.Now().UTC()
				sess.recordHeartbeat(hbTime, time.Since(start))
				if hbTime.Sub(lastDBTouch) >= time.Minute {
					lastDBTouch = hbTime
					web.store.touchTunnelSeen(connCtx, tunnelID, sess.snapshotMeta())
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
	tunnelID, tunnelName, ok := web.authenticateTunnelRequest(w, r)
	if !ok {
		return
	}
	script := tunnelWindowsPowerShellInstallScript
	if managedPwd, err := web.store.EnsureTunnelVNCPassword(r.Context(), tunnelID); err == nil && managedPwd != "" {
		script = strings.Replace(
			script,
			`[string]$VNCPassword = "",`,
			`[string]$VNCPassword = `+psSingleQuote(managedPwd)+`,`,
			1,
		)
	}
	if strings.TrimSpace(tunnelName) != "" {
		script = strings.Replace(
			script,
			`[string]$DisplayName = "",`,
			`[string]$DisplayName = `+psSingleQuote(strings.TrimSpace(tunnelName))+`,`,
			1,
		)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	// UTF-8 BOM ensures Windows PowerShell 5.1 parses Chinese labels cleanly.
	_, _ = io.WriteString(w, "\xef\xbb\xbf"+script)
}

func (web *Web) tunnelVNCInstaller(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := web.authenticateTunnelRequest(w, r); !ok {
		return
	}
	goarch := r.PathValue("arch")
	path, name, ok := web.findTunnelVNCInstaller(goarch)
	if !ok {
		apiError(w, 404, "服务端未放置 TightVNC 安装包（agents/tightvnc-windows-amd64.msi）")
		return
	}
	f, err := os.Open(path)
	if err != nil {
		apiError(w, 500, "读取 TightVNC 安装包失败")
		return
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		apiError(w, 500, "校验 TightVNC 安装包失败")
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		apiError(w, 500, "读取 TightVNC 安装包失败")
		return
	}
	info, err := f.Stat()
	if err != nil {
		apiError(w, 500, "读取 TightVNC 安装包失败")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	w.Header().Set("X-Installer-SHA256", hex.EncodeToString(sum.Sum(nil)))
	w.Header().Set("Content-Length", fmt.Sprint(info.Size()))
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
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

BIN_PATH="/usr/local/bin/ssh-ai-agent"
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
DOWNLOAD_URL="$SERVER/api/public/tunnels/agent/linux/$ARCH"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT
TMP_BIN="$TMP_DIR/ssh-gateway-tunnel"
TMP_HDR="$TMP_DIR/headers.txt"

CURL_FLAGS="-fsSL"
if [ "$INSECURE" = "1" ]; then
  CURL_FLAGS="$CURL_FLAGS -k"
fi

echo "Downloading ssh-ai-agent (linux/$ARCH)..."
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
  [string]$Service = "ssh-ai-agent",
  [string]$DisplayName = "",
  [switch]$EnableSSH,
  [switch]$EnableVNC,
  [int]$VNCPort = 5900,
  [string]$VNCBinary = "",
  [string]$VNCPassword = "",
  [switch]$SkipTightVNCInstall,
  [switch]$SkipTightVNCHardening,
  [switch]$SkipTray,
  [switch]$SkipDesktopShortcut,
  [switch]$AllowAll,
  [switch]$Insecure,
  [switch]$Uninstall,
  [switch]$UninstallVNC,
  [switch]$KeepVNC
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
$BinPath = Join-Path $InstallDir "ssh-ai-agent.exe"
$EnvFile = Join-Path $InstallDir "$Service.env"
$HostKeyFile = Join-Path $InstallDir "$Service.hostkey"
$TrayScript = Join-Path $InstallDir "$Service.tray.ps1"
$TrayLauncher = Join-Path $InstallDir "$Service.tray.vbs"
$VncScript = Join-Path $InstallDir "$Service.vnc.ps1"
$UninstallScript = Join-Path $InstallDir "$Service.uninstall.ps1"
$RunRegPath = "HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run"
$UserRunRegPath = "HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run"
$RunRegName = "$Service-Tray"
$FriendlyName = if (-not [string]::IsNullOrWhiteSpace($DisplayName)) { $DisplayName.Trim() } else { $Service }
$SafeShortcutSuffix = ($FriendlyName -replace '[\\/:*?"<>|]', '_').Trim()
if ([string]::IsNullOrWhiteSpace($SafeShortcutSuffix)) { $SafeShortcutSuffix = $Service }
$DesktopDir = [Environment]::GetFolderPath('CommonDesktopDirectory')
if ([string]::IsNullOrWhiteSpace($DesktopDir)) { $DesktopDir = [Environment]::GetFolderPath('Desktop') }
$DesktopShortcut = Join-Path $DesktopDir "SSH Gateway - $SafeShortcutSuffix.lnk"

function Invoke-NativeTool {
  param([string]$FileName, [string]$Arguments, [int]$TimeoutMs = 10000)
  try {
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $FileName
    $psi.Arguments = $Arguments
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $p = [System.Diagnostics.Process]::Start($psi)
    if ($null -ne $p) {
      if (-not $p.WaitForExit($TimeoutMs)) { try { $p.Kill() } catch {} }
      $p.Dispose()
    }
  } catch {}
}

function Get-TunnelServiceCandidates {
  param([string]$PrimaryService)
  $svcSet = New-Object 'System.Collections.Generic.HashSet[string]' ([System.StringComparer]::OrdinalIgnoreCase)
  foreach ($n in @($PrimaryService, 'ssh-ai-agent', 'ssh-gateway-tunnel')) {
    if (-not [string]::IsNullOrWhiteSpace($n)) { [void]$svcSet.Add($n.Trim()) }
  }
  try {
    $svcRegItems = Get-ItemProperty -Path 'HKLM:\SYSTEM\CurrentControlSet\Services\*' -Name ImagePath -ErrorAction SilentlyContinue
    foreach ($item in $svcRegItems) {
      $img = [string]$item.ImagePath
      if ($img -and ($img.IndexOf('ssh-ai-agent', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $img.IndexOf('SSHGatewayTunnel', [System.StringComparison]::OrdinalIgnoreCase) -ge 0)) {
        if ($item.PSChildName) { [void]$svcSet.Add([string]$item.PSChildName) }
      }
    }
  } catch {}
  try {
    $wmiSvcs = Get-CimInstance Win32_Service -ErrorAction SilentlyContinue
    foreach ($ws in $wmiSvcs) {
      $pn = [string]$ws.PathName
      if ($pn -and ($pn.IndexOf('ssh-ai-agent', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $pn.IndexOf('SSHGatewayTunnel', [System.StringComparison]::OrdinalIgnoreCase) -ge 0)) {
        if ($ws.Name) { [void]$svcSet.Add([string]$ws.Name) }
      }
    }
  } catch {}
  return $svcSet
}

function Stop-TunnelTrayProcess {
  param([string]$ScriptPath)
  try {
    $procs = Get-CimInstance Win32_Process -Filter "Name='wscript.exe' OR Name='powershell.exe' OR Name='pwsh.exe'" -ErrorAction SilentlyContinue
    foreach ($p in $procs) {
      if ($p.ProcessId -eq $PID) { continue }
      $cl = [string]$p.CommandLine
      if ($cl -and (($ScriptPath -and $cl.IndexOf($ScriptPath, [System.StringComparison]::OrdinalIgnoreCase) -ge 0) -or $cl.IndexOf('.tray.ps1', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $cl.IndexOf('.tray.vbs', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or ($cl.IndexOf('SSHGatewayTunnel', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -and $cl.IndexOf('tray', [System.StringComparison]::OrdinalIgnoreCase) -ge 0))) {
        Invoke-NativeTool 'taskkill.exe' ('/F /T /PID ' + $p.ProcessId)
        Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue
      }
    }
  } catch {}
}

function Stop-TunnelAgentProcess {
  param([string]$ExePath)
  for ($attempt = 0; $attempt -lt 8; $attempt++) {
    Invoke-NativeTool 'taskkill.exe' '/F /IM ssh-ai-agent.exe'
    Invoke-NativeTool 'taskkill.exe' '/F /IM ssh-ai-agent-arm64.exe'
    Get-Process -Name 'ssh-ai-agent', 'ssh-ai-agent-arm64' -ErrorAction SilentlyContinue |
      Where-Object { $_.Id -ne $PID } |
      ForEach-Object { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue }
    try {
      $procs = Get-CimInstance Win32_Process -Filter "Name='ssh-ai-agent.exe' OR Name='ssh-ai-agent-arm64.exe'" -ErrorAction SilentlyContinue
      foreach ($p in $procs) {
        if ($p.ProcessId -ne $PID) {
          Invoke-NativeTool 'taskkill.exe' ('/F /PID ' + $p.ProcessId)
          Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue
        }
      }
    } catch {}
    $remaining = @(Get-Process -Name 'ssh-ai-agent', 'ssh-ai-agent-arm64' -ErrorAction SilentlyContinue | Where-Object { $_.Id -ne $PID })
    if ($remaining.Count -eq 0) { break }
    Start-Sleep -Milliseconds 350
  }
}

function Remove-TightVncService {
  try {
    Invoke-NativeTool 'sc.exe' 'failure tvnserver reset= 0 actions= ""'
    Invoke-NativeTool 'sc.exe' 'stop tvnserver'
    $roots = @(
      'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
      'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
    )
    foreach ($root in $roots) {
      $items = Get-ItemProperty -Path $root -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -like '*TightVNC*' }
      foreach ($item in $items) {
        if ($item.PSChildName -match '^\{[0-9A-Fa-f-]+\}$') {
          Invoke-NativeTool 'msiexec.exe' ('/x ' + $item.PSChildName + ' /qn /norestart') 60000
        }
      }
    }
    Invoke-NativeTool 'sc.exe' 'stop tvnserver'
    Invoke-NativeTool 'sc.exe' 'delete tvnserver'
    Invoke-NativeTool 'taskkill.exe' '/F /IM tvnserver.exe'
    if (Test-Path -LiteralPath 'HKLM:\SOFTWARE\TightVNC') {
      Remove-Item -LiteralPath 'HKLM:\SOFTWARE\TightVNC' -Recurse -Force -ErrorAction SilentlyContinue
    }
  } catch {}
}

if ($Uninstall) {
  $ErrorActionPreference = 'SilentlyContinue'
  $liveAgentBins = New-Object 'System.Collections.Generic.HashSet[string]' ([System.StringComparer]::OrdinalIgnoreCase)
  [void]$liveAgentBins.Add($BinPath)
  Get-Process -Name 'ssh-ai-agent', 'ssh-ai-agent-arm64' -ErrorAction SilentlyContinue | ForEach-Object {
    if ($_.Path) { [void]$liveAgentBins.Add([string]$_.Path) }
  }
  $svcCandidates = Get-TunnelServiceCandidates -PrimaryService $Service
  foreach ($s in $svcCandidates) {
    Invoke-NativeTool 'sc.exe' ('failure "' + $s + '" reset= 0 actions= ""')
    Invoke-NativeTool 'sc.exe' ('failureflag "' + $s + '" 0')
    Invoke-NativeTool 'sc.exe' ('config "' + $s + '" start= disabled')
  }
  Stop-TunnelTrayProcess -ScriptPath $TrayScript
  foreach ($regTarget in @($RunRegPath, $UserRunRegPath)) {
    foreach ($rn in @($RunRegName, 'ssh-ai-agent-Tray', 'ssh-gateway-tunnel-Tray')) {
      Remove-ItemProperty -Path $regTarget -Name $rn -ErrorAction SilentlyContinue
    }
  }
  if (Test-Path -LiteralPath $DesktopShortcut) { Remove-Item -LiteralPath $DesktopShortcut -Force -ErrorAction SilentlyContinue }
  foreach ($deskScope in @('CommonDesktopDirectory', 'Desktop')) {
    try {
      $dDir = [Environment]::GetFolderPath($deskScope)
      if (-not [string]::IsNullOrWhiteSpace($dDir) -and (Test-Path -LiteralPath $dDir)) {
        Get-ChildItem -LiteralPath $dDir -Filter 'SSH Gateway - *.lnk' -ErrorAction SilentlyContinue |
          ForEach-Object { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue }
      }
    } catch {}
  }
  if (-not $KeepVNC) {
    Remove-TightVncService
  }
  foreach ($s in $svcCandidates) {
    Invoke-NativeTool 'sc.exe' ('stop "' + $s + '"')
  }
  Start-Sleep -Milliseconds 500
  if (Test-Path -LiteralPath $BinPath) {
    foreach ($s in $svcCandidates) {
      Invoke-NativeTool $BinPath ('-service-uninstall -service-name "' + $s + '"') 12000
    }
  }
  foreach ($s in $svcCandidates) {
    Invoke-NativeTool 'sc.exe' ('delete "' + $s + '"')
  }
  Stop-TunnelAgentProcess -ExePath $BinPath
  [GC]::Collect()
  [GC]::WaitForPendingFinalizers()
  foreach ($s in $svcCandidates) {
    Invoke-NativeTool 'sc.exe' ('delete "' + $s + '"')
  }
  for ($rmTry = 0; $rmTry -lt 6; $rmTry++) {
    foreach ($eb in $liveAgentBins) {
      if ($eb -and (Test-Path -LiteralPath $eb)) { Remove-Item -LiteralPath $eb -Force -ErrorAction SilentlyContinue }
    }
    foreach ($f in @($BinPath, $HostKeyFile, $EnvFile, $TrayScript, $TrayLauncher, $VncScript, $UninstallScript)) {
      if (Test-Path -LiteralPath $f) { Remove-Item -LiteralPath $f -Force -ErrorAction SilentlyContinue }
    }
    if (Test-Path -LiteralPath $InstallDir) {
      Get-ChildItem -LiteralPath $InstallDir -Force -ErrorAction SilentlyContinue |
        ForEach-Object { Remove-Item -LiteralPath $_.FullName -Recurse -Force -ErrorAction SilentlyContinue }
    }
    if (-not (Test-Path -LiteralPath $BinPath)) { break }
    Start-Sleep -Milliseconds 250
  }
  if (Test-Path -LiteralPath $InstallDir) {
    Remove-Item -LiteralPath $InstallDir -Force -ErrorAction SilentlyContinue
  }
  Write-Host "Removed Windows service, TightVNC, ssh-ai-agent processes, binary, tray icon, and desktop shortcut: $Service"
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
$DownloadURL = "$Server/api/public/tunnels/agent/windows/$Arch"
New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$TmpBin = Join-Path $InstallDir "$Service.download.exe"

Write-Host "Downloading ssh-ai-agent (windows/$Arch)..."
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

# Stop existing service and any running ssh-ai-agent process before replacing the binary.
foreach ($oldSvc in (Get-TunnelServiceCandidates -PrimaryService $Service)) {
  Invoke-NativeTool 'sc.exe' ('failure "' + $oldSvc + '" reset= 0 actions= ""')
  Invoke-NativeTool 'sc.exe' ('stop "' + $oldSvc + '"')
}
Start-Sleep -Milliseconds 500
Stop-TunnelAgentProcess -ExePath $BinPath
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

if ($EnableVNC -and -not $SkipTightVNCInstall) {
  $existingTvn = Get-Service -Name "tvnserver" -ErrorAction SilentlyContinue
  if (-not $existingTvn) {
    $VncMsiURL = "$Server/api/public/tunnels/vnc/windows/$Arch"
    $TmpMsi = Join-Path $env:TEMP "tightvnc-$Arch.msi"
    $MsiLog = Join-Path $env:TEMP "tightvnc-install.log"
    Write-Host "TightVNC service not found; downloading MSI from gateway ($VncMsiURL)..."
    try {
      $iwrParams = @{ Uri = $VncMsiURL; Headers = $headers; OutFile = $TmpMsi; PassThru = $true }
      if ($PSVersionTable.PSVersion.Major -lt 6) { $iwrParams['UseBasicParsing'] = $true }
      elseif ($Insecure) { $iwrParams['SkipCertificateCheck'] = $true }
      $msiResp = Invoke-WebRequest @iwrParams
      $expectedMsiSha = ""
      if ($msiResp.Headers["X-Installer-SHA256"]) {
        $expectedMsiSha = ([string]$msiResp.Headers["X-Installer-SHA256"]).Trim().ToLowerInvariant()
      }
      if (-not [string]::IsNullOrWhiteSpace($expectedMsiSha)) {
        $actualMsiSha = (Get-FileHash -Path $TmpMsi -Algorithm SHA256).Hash.Trim().ToLowerInvariant()
        if ($actualMsiSha -ne $expectedMsiSha) {
          Remove-Item -Force $TmpMsi -ErrorAction SilentlyContinue
          throw "TightVNC MSI SHA256 checksum mismatch!"
        }
      }
      Write-Host "Installing TightVNC Server silently as a loopback-only Windows service..."
      $msiArgList = @(
        "/i", ('"' + $TmpMsi + '"'),
        "/qn", "/norestart",
        "/L*v", ('"' + $MsiLog + '"'),
        "ADDLOCAL=Server",
        "SERVER_REGISTER_AS_SERVICE=1",
        "SERVER_ADD_FIREWALL_EXCEPTION=0",
        "SET_ALLOWLOOPBACK=1", "VALUE_OF_ALLOWLOOPBACK=1",
        "SET_LOOPBACKONLY=1", "VALUE_OF_LOOPBACKONLY=1",
        "SET_ACCEPTHTTPCONNECTIONS=1", "VALUE_OF_ACCEPTHTTPCONNECTIONS=0",
        "SET_RFBPORT=1", "VALUE_OF_RFBPORT=$VNCPort"
      )
      if (-not [string]::IsNullOrWhiteSpace($VNCPassword)) {
        $msiArgList += @("SET_USEVNCAUTHENTICATION=1", "VALUE_OF_USEVNCAUTHENTICATION=1", "SET_PASSWORD=1", ('VALUE_OF_PASSWORD="' + $VNCPassword + '"'))
      } else {
        $msiArgList += @("SET_USEVNCAUTHENTICATION=1", "VALUE_OF_USEVNCAUTHENTICATION=0")
      }
      $proc = Start-Process -FilePath "msiexec.exe" -ArgumentList ($msiArgList -join ' ') -Wait -PassThru
      Remove-Item -Force $TmpMsi -ErrorAction SilentlyContinue
      if ($proc.ExitCode -ne 0 -and $proc.ExitCode -ne 3010) {
        Write-Warning "TightVNC silent install exited with code $($proc.ExitCode). See log: $MsiLog"
      } else {
        Write-Host "TightVNC Server service installed successfully."
        Remove-Item -Force $MsiLog -ErrorAction SilentlyContinue
      }
    } catch {
      Remove-Item -Force $TmpMsi -ErrorAction SilentlyContinue
      Write-Warning "TightVNC automatic install failed ($VncMsiURL): $_"
    }
  } else {
    Write-Host "TightVNC service (tvnserver) already installed; updating policy and password..."
  }
}

if ($EnableVNC -and -not $SkipTightVNCHardening) {
  $tvnRegPath = "HKLM:\SOFTWARE\TightVNC\Server"
  $tvnSvc = Get-Service -Name "tvnserver" -ErrorAction SilentlyContinue
  if ($tvnSvc -or (Test-Path $tvnRegPath)) {
    Write-Host "Hardening TightVNC Server to loopback-only (127.0.0.1:$VNCPort)..."
    if (-not (Test-Path $tvnRegPath)) { New-Item -Path $tvnRegPath -Force | Out-Null }
    New-ItemProperty -Path $tvnRegPath -Name "AllowLoopback" -Value 1 -PropertyType DWord -Force | Out-Null
    New-ItemProperty -Path $tvnRegPath -Name "LoopbackOnly" -Value 1 -PropertyType DWord -Force | Out-Null
    New-ItemProperty -Path $tvnRegPath -Name "RfbPort" -Value $VNCPort -PropertyType DWord -Force | Out-Null
    New-ItemProperty -Path $tvnRegPath -Name "AcceptHttpConnections" -Value 0 -PropertyType DWord -Force | Out-Null
    if ([string]::IsNullOrWhiteSpace($VNCPassword)) {
      New-ItemProperty -Path $tvnRegPath -Name "UseVncAuthentication" -Value 0 -PropertyType DWord -Force | Out-Null
    } else {
      New-ItemProperty -Path $tvnRegPath -Name "UseVncAuthentication" -Value 1 -PropertyType DWord -Force | Out-Null
      try {
        $des = [System.Security.Cryptography.DES]::Create()
        $des.Mode = [System.Security.Cryptography.CipherMode]::ECB
        $des.Padding = [System.Security.Cryptography.PaddingMode]::None
        $des.Key = [byte[]]@(0xe8, 0x4a, 0xd6, 0x60, 0xc4, 0x72, 0x1a, 0xe0)
        $plain = New-Object byte[] 8
        $pwdBytes = [System.Text.Encoding]::ASCII.GetBytes($VNCPassword)
        [Array]::Copy($pwdBytes, $plain, [Math]::Min(8, $pwdBytes.Length))
        $enc = $des.CreateEncryptor().TransformFinalBlock($plain, 0, 8)
        $des.Dispose()
        New-ItemProperty -Path $tvnRegPath -Name "Password" -Value ([byte[]]$enc) -PropertyType Binary -Force | Out-Null
      } catch {
        Write-Warning "Failed to update TightVNC registry password: $_"
      }
    }
    if ($tvnSvc) {
      try {
        Restart-Service -Name "tvnserver" -Force -ErrorAction Stop
        Write-Host "Restarted TightVNC service (tvnserver) with loopback-only policy."
      } catch {
        Write-Warning "Updated TightVNC registry settings, but failed to restart tvnserver: $_"
      }
    }
  } else {
    Write-Warning "TightVNC service (tvnserver) was not installed; you can retry from the tray menu or web UI."
  }
}

& $BinPath -service-install -service-name $Service -env-file $EnvFile
if ($LASTEXITCODE -ne 0) {
  throw "Failed to install and start Windows service $Service (exit code $LASTEXITCODE)"
}

# Write self-contained local uninstaller for tray/desktop management.
$escapedService = $Service.Replace("'", "''")
$escapedBin = $BinPath.Replace("'", "''")
$escapedEnv = $EnvFile.Replace("'", "''")
$escapedTrayScript = $TrayScript.Replace("'", "''")
$escapedTrayLauncher = $TrayLauncher.Replace("'", "''")
$escapedVncScript = $VncScript.Replace("'", "''")
$escapedUninstall = $UninstallScript.Replace("'", "''")
$escapedShortcut = $DesktopShortcut.Replace("'", "''")
$escapedRunName = $RunRegName.Replace("'", "''")
$escapedFriendly = $FriendlyName.Replace("'", "''")

$escapedInstallDir = $InstallDir.Replace("'", "''")
$escapedHostKey = $HostKeyFile.Replace("'", "''")

$uninstallBody = @'
param([switch]$KeepVNC)
$ErrorActionPreference = 'SilentlyContinue'
$ProgressPreference = 'SilentlyContinue'
$svcName = '__SERVICE__'
$installDir = '__INSTALL_DIR__'
$binPath = '__BIN__'
$hostKeyFile = '__HOSTKEY__'
$envFile = '__ENV__'
$trayScript = '__TRAY_SCRIPT__'
$trayLauncher = '__TRAY_LAUNCHER__'
$vncScript = '__VNC_SCRIPT__'
$uninstallFile = '__UNINSTALL__'
$shortcutPath = '__SHORTCUT__'
$runRegPath = 'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run'
$runRegName = '__RUN_NAME__'

function Invoke-NativeTool {
  param([string]$FileName, [string]$Arguments, [int]$TimeoutMs = 10000)
  try {
    $psi = New-Object System.Diagnostics.ProcessStartInfo
    $psi.FileName = $FileName
    $psi.Arguments = $Arguments
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $p = [System.Diagnostics.Process]::Start($psi)
    if ($null -ne $p) {
      if (-not $p.WaitForExit($TimeoutMs)) { try { $p.Kill() } catch {} }
      $p.Dispose()
    }
  } catch {}
}

$svcSet = New-Object 'System.Collections.Generic.HashSet[string]' ([System.StringComparer]::OrdinalIgnoreCase)
foreach ($n in @($svcName, 'ssh-ai-agent', 'ssh-gateway-tunnel')) {
  if (-not [string]::IsNullOrWhiteSpace($n)) { [void]$svcSet.Add($n.Trim()) }
}
try {
  $svcRegItems = Get-ItemProperty -Path 'HKLM:\SYSTEM\CurrentControlSet\Services\*' -Name ImagePath -ErrorAction SilentlyContinue
  foreach ($item in $svcRegItems) {
    $img = [string]$item.ImagePath
    if ($img -and ($img.IndexOf('ssh-ai-agent', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $img.IndexOf('SSHGatewayTunnel', [System.StringComparison]::OrdinalIgnoreCase) -ge 0)) {
      if ($item.PSChildName) { [void]$svcSet.Add([string]$item.PSChildName) }
    }
  }
} catch {}
try {
  $wmiSvcs = Get-CimInstance Win32_Service -ErrorAction SilentlyContinue
  foreach ($ws in $wmiSvcs) {
    $pn = [string]$ws.PathName
    if ($pn -and ($pn.IndexOf('ssh-ai-agent', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $pn.IndexOf('SSHGatewayTunnel', [System.StringComparison]::OrdinalIgnoreCase) -ge 0)) {
      if ($ws.Name) { [void]$svcSet.Add([string]$ws.Name) }
    }
  }
} catch {}

foreach ($s in $svcSet) {
  Invoke-NativeTool 'sc.exe' ('failure "' + $s + '" reset= 0 actions= ""')
  Invoke-NativeTool 'sc.exe' ('failureflag "' + $s + '" 0')
  Invoke-NativeTool 'sc.exe' ('config "' + $s + '" start= disabled')
}

try {
  $procs = Get-CimInstance Win32_Process -Filter "Name='wscript.exe' OR Name='powershell.exe' OR Name='pwsh.exe'" -ErrorAction SilentlyContinue
  foreach ($p in $procs) {
    if ($p.ProcessId -eq $PID) { continue }
    $cl = [string]$p.CommandLine
    if ($cl -and ($cl.IndexOf($trayScript, [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $cl.IndexOf($trayLauncher, [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $cl.IndexOf('.tray.ps1', [System.StringComparison]::OrdinalIgnoreCase) -ge 0 -or $cl.IndexOf('.tray.vbs', [System.StringComparison]::OrdinalIgnoreCase) -ge 0)) {
      Invoke-NativeTool 'taskkill.exe' ('/F /T /PID ' + $p.ProcessId)
      Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue
    }
  }
} catch {}

foreach ($rp in @($runRegPath, 'HKCU:\SOFTWARE\Microsoft\Windows\CurrentVersion\Run')) {
  foreach ($rn in @($runRegName, 'ssh-ai-agent-Tray', 'ssh-gateway-tunnel-Tray')) {
    Remove-ItemProperty -Path $rp -Name $rn -ErrorAction SilentlyContinue
  }
}
if (Test-Path -LiteralPath $shortcutPath) { Remove-Item -LiteralPath $shortcutPath -Force -ErrorAction SilentlyContinue }
foreach ($deskScope in @('CommonDesktopDirectory', 'Desktop')) {
  try {
    $dDir = [Environment]::GetFolderPath($deskScope)
    if (-not [string]::IsNullOrWhiteSpace($dDir) -and (Test-Path -LiteralPath $dDir)) {
      Get-ChildItem -LiteralPath $dDir -Filter 'SSH Gateway - *.lnk' -ErrorAction SilentlyContinue |
        ForEach-Object { Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue }
    }
  } catch {}
}

if (-not $KeepVNC) {
  try {
    Invoke-NativeTool 'sc.exe' 'failure tvnserver reset= 0 actions= ""'
    Invoke-NativeTool 'sc.exe' 'stop tvnserver'
    foreach ($root in @('HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*','HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*')) {
      $items = Get-ItemProperty -Path $root -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -like '*TightVNC*' }
      foreach ($item in $items) {
        if ($item.PSChildName -match '^\{[0-9A-Fa-f-]+\}$') {
          Invoke-NativeTool 'msiexec.exe' ('/x ' + $item.PSChildName + ' /qn /norestart') 60000
        }
      }
    }
    Invoke-NativeTool 'sc.exe' 'stop tvnserver'
    Invoke-NativeTool 'sc.exe' 'delete tvnserver'
    Invoke-NativeTool 'taskkill.exe' '/F /IM tvnserver.exe'
    if (Test-Path -LiteralPath 'HKLM:\SOFTWARE\TightVNC') { Remove-Item -LiteralPath 'HKLM:\SOFTWARE\TightVNC' -Recurse -Force -ErrorAction SilentlyContinue }
  } catch {}
}

foreach ($s in $svcSet) {
  Invoke-NativeTool 'sc.exe' ('stop "' + $s + '"')
}
Start-Sleep -Milliseconds 500
if (Test-Path -LiteralPath $binPath) {
  foreach ($s in $svcSet) {
    Invoke-NativeTool $binPath ('-service-uninstall -service-name "' + $s + '"') 12000
  }
}
foreach ($s in $svcSet) {
  Invoke-NativeTool 'sc.exe' ('delete "' + $s + '"')
}

for ($attempt = 0; $attempt -lt 8; $attempt++) {
  Invoke-NativeTool 'taskkill.exe' '/F /IM ssh-ai-agent.exe'
  Invoke-NativeTool 'taskkill.exe' '/F /IM ssh-ai-agent-arm64.exe'
  Get-Process -Name 'ssh-ai-agent', 'ssh-ai-agent-arm64' -ErrorAction SilentlyContinue |
    Where-Object { $_.Id -ne $PID } |
    ForEach-Object { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue }
  try {
    $agentProcs = Get-CimInstance Win32_Process -Filter "Name='ssh-ai-agent.exe' OR Name='ssh-ai-agent-arm64.exe'" -ErrorAction SilentlyContinue
    foreach ($ap in $agentProcs) {
      if ($ap.ProcessId -ne $PID) {
        Invoke-NativeTool 'taskkill.exe' ('/F /PID ' + $ap.ProcessId)
        Stop-Process -Id $ap.ProcessId -Force -ErrorAction SilentlyContinue
      }
    }
  } catch {}
  $remaining = @(Get-Process -Name 'ssh-ai-agent', 'ssh-ai-agent-arm64' -ErrorAction SilentlyContinue | Where-Object { $_.Id -ne $PID })
  if ($remaining.Count -eq 0) { break }
  Start-Sleep -Milliseconds 350
}

[GC]::Collect()
[GC]::WaitForPendingFinalizers()
foreach ($s in $svcSet) {
  Invoke-NativeTool 'sc.exe' ('delete "' + $s + '"')
}

for ($rmTry = 0; $rmTry -lt 6; $rmTry++) {
  foreach ($f in @($binPath, $hostKeyFile, $envFile, $trayScript, $trayLauncher, $vncScript)) {
    if (Test-Path -LiteralPath $f) { Remove-Item -LiteralPath $f -Force -ErrorAction SilentlyContinue }
  }
  if (-not (Test-Path -LiteralPath $binPath)) { break }
  Start-Sleep -Milliseconds 250
}
Start-Process -FilePath 'cmd.exe' -ArgumentList ('/c ping -n 2 127.0.0.1 >nul & taskkill.exe /F /IM ssh-ai-agent.exe >nul 2>&1 & del /f /q "' + $binPath + '" "' + $uninstallFile + '" >nul 2>&1 & rmdir "' + $installDir + '" >nul 2>&1') -WindowStyle Hidden
'@.Replace('__SERVICE__', $escapedService).Replace('__INSTALL_DIR__', $escapedInstallDir).Replace('__BIN__', $escapedBin).Replace('__HOSTKEY__', $escapedHostKey).Replace('__ENV__', $escapedEnv).Replace('__TRAY_SCRIPT__', $escapedTrayScript).Replace('__TRAY_LAUNCHER__', $escapedTrayLauncher).Replace('__VNC_SCRIPT__', $escapedVncScript).Replace('__UNINSTALL__', $escapedUninstall).Replace('__SHORTCUT__', $escapedShortcut).Replace('__RUN_NAME__', $escapedRunName)
[System.IO.File]::WriteAllText($UninstallScript, $uninstallBody, [System.Text.UTF8Encoding]::new($true))

# Write local VNC management script (install / reinstall / uninstall with random password synced to gateway).
$vncScriptBody = @'
param([ValidateSet('install','reinstall','uninstall')][string]$Action = 'install')
$ErrorActionPreference = 'Stop'
$envFile = '__ENV__'
$cfg = @{}
if (Test-Path $envFile) {
  foreach ($line in (Get-Content -LiteralPath $envFile)) {
    if ($line -match '^([^=]+)=(.*)$') { $cfg[$matches[1].Trim()] = $matches[2].Trim() }
  }
}
$Server = ([string]$cfg['SSH_GATEWAY_TUNNEL_SERVER']).TrimEnd('/')
$Token = [string]$cfg['SSH_GATEWAY_TUNNEL_TOKEN']
$VNCPort = if ($cfg['SSH_GATEWAY_TUNNEL_VNC_PORT']) { [int]$cfg['SSH_GATEWAY_TUNNEL_VNC_PORT'] } else { 5900 }
$Insecure = ($cfg['SSH_GATEWAY_TUNNEL_INSECURE'] -eq '1')

[Net.ServicePointManager]::SecurityProtocol = [Net.SecurityProtocolType]::Tls12
if ($Insecure) {
  try {
    add-type @"
using System.Net;
using System.Security.Cryptography.X509Certificates;
public class TrustAllCertsPolicyVnc : ICertificatePolicy {
  public bool CheckValidationResult(ServicePoint sp, X509Certificate cert, WebRequest req, int problem) { return true; }
}
"@
    [System.Net.ServicePointManager]::CertificatePolicy = New-Object TrustAllCertsPolicyVnc
  } catch {}
}

function Sync-GatewayVncPassword {
  param([string]$Password)
  if ([string]::IsNullOrWhiteSpace($Server) -or [string]::IsNullOrWhiteSpace($Token)) { return }
  $headers = @{ Authorization = "Bearer $Token"; 'Content-Type' = 'application/json' }
  $body = (@{ password = $Password } | ConvertTo-Json -Compress)
  Invoke-RestMethod -Method Post -Uri "$Server/api/public/tunnels/vnc-password" -Headers $headers -Body $body -TimeoutSec 20 | Out-Null
}

function Remove-TightVncLocal {
  $svc = Get-Service -Name 'tvnserver' -ErrorAction SilentlyContinue
  if ($svc) { try { Stop-Service -Name 'tvnserver' -Force -ErrorAction SilentlyContinue } catch {} }
  $roots = @(
    'HKLM:\SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall\*',
    'HKLM:\SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall\*'
  )
  foreach ($root in $roots) {
    $items = Get-ItemProperty -Path $root -ErrorAction SilentlyContinue | Where-Object { $_.DisplayName -like '*TightVNC*' }
    foreach ($item in $items) {
      if ($item.PSChildName -match '^\{[0-9A-Fa-f-]+\}$') {
        Start-Process -FilePath 'msiexec.exe' -ArgumentList @('/x', $item.PSChildName, '/qn', '/norestart') -Wait | Out-Null
      }
    }
  }
  if (Get-Service -Name 'tvnserver' -ErrorAction SilentlyContinue) {
    & sc.exe stop tvnserver 2>$null | Out-Null
    & sc.exe delete tvnserver 2>$null | Out-Null
  }
  if (Test-Path 'HKLM:\SOFTWARE\TightVNC') {
    Remove-Item -Path 'HKLM:\SOFTWARE\TightVNC' -Recurse -Force -ErrorAction SilentlyContinue
  }
}

function New-RandomVncPassword {
  $chars = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789'
  $bytes = New-Object byte[] 8
  $rng = [System.Security.Cryptography.RandomNumberGenerator]::Create()
  $rng.GetBytes($bytes)
  $rng.Dispose()
  $out = ''
  foreach ($b in $bytes) { $out += $chars[$b % $chars.Length] }
  return $out
}

if ($Action -eq 'uninstall') {
  Remove-TightVncLocal
  try { Sync-GatewayVncPassword -Password '' } catch {}
  exit 0
}

if ($Action -eq 'reinstall') {
  Remove-TightVncLocal
}

$rawArch = $env:PROCESSOR_ARCHITECTURE
$Arch = if ($rawArch -match '^ARM64$') { 'arm64' } else { 'amd64' }
$newPwd = New-RandomVncPassword

$existing = Get-Service -Name 'tvnserver' -ErrorAction SilentlyContinue
if (-not $existing) {
  $TmpMsi = Join-Path $env:TEMP "tightvnc-$Arch.msi"
  $headers = @{ Authorization = "Bearer $Token" }
  $resp = Invoke-WebRequest -Uri "$Server/api/public/tunnels/vnc/windows/$Arch" -Headers $headers -OutFile $TmpMsi -UseBasicParsing -PassThru
  $expectedSha = if ($resp.Headers['X-Installer-SHA256']) { ([string]$resp.Headers['X-Installer-SHA256']).Trim().ToLowerInvariant() } else { '' }
  if (-not [string]::IsNullOrWhiteSpace($expectedSha)) {
    $actualSha = (Get-FileHash -Path $TmpMsi -Algorithm SHA256).Hash.Trim().ToLowerInvariant()
    if ($actualSha -ne $expectedSha) {
      Remove-Item -Force $TmpMsi -ErrorAction SilentlyContinue
      throw 'TightVNC MSI SHA256 checksum mismatch'
    }
  }
  $msiArgs = @(
    '/i', $TmpMsi, '/qn', '/norestart',
    'ADDLOCAL=Server',
    'SERVER_REGISTER_AS_SERVICE=1',
    'SERVER_ADD_FIREWALL_EXCEPTION=0',
    'SET_ALLOWLOOPBACK=1', 'VALUE_OF_ALLOWLOOPBACK=1',
    'SET_LOOPBACKONLY=1', 'VALUE_OF_LOOPBACKONLY=1',
    'SET_ACCEPTHTTPCONNECTIONS=1', 'VALUE_OF_ACCEPTHTTPCONNECTIONS=0',
    'SET_RFBPORT=1', "VALUE_OF_RFBPORT=$VNCPort",
    'SET_USEVNCAUTHENTICATION=1', 'VALUE_OF_USEVNCAUTHENTICATION=1',
    'SET_PASSWORD=1', "VALUE_OF_PASSWORD=$newPwd"
  )
  $proc = Start-Process -FilePath 'msiexec.exe' -ArgumentList $msiArgs -Wait -PassThru
  Remove-Item -Force $TmpMsi -ErrorAction SilentlyContinue
  if ($proc.ExitCode -ne 0 -and $proc.ExitCode -ne 3010) {
    throw "TightVNC install failed (exit code $($proc.ExitCode))"
  }
} else {
  # Update existing TightVNC password via DES-encrypted registry value (standard RFB fixed key).
  $des = [System.Security.Cryptography.DES]::Create()
  $des.Mode = [System.Security.Cryptography.CipherMode]::ECB
  $des.Padding = [System.Security.Cryptography.PaddingMode]::None
  $des.Key = [byte[]]@(0xe8, 0x4a, 0xd6, 0x60, 0xc4, 0x72, 0x1a, 0xe0)
  $plain = New-Object byte[] 8
  $pwdBytes = [System.Text.Encoding]::ASCII.GetBytes($newPwd)
  [Array]::Copy($pwdBytes, $plain, [Math]::Min(8, $pwdBytes.Length))
  $enc = $des.CreateEncryptor().TransformFinalBlock($plain, 0, 8)
  $des.Dispose()
  $regPath = 'HKLM:\SOFTWARE\TightVNC\Server'
  New-Item -Path $regPath -Force | Out-Null
  New-ItemProperty -Path $regPath -Name 'Password' -Value ([byte[]]$enc) -PropertyType Binary -Force | Out-Null
}

$regPath = 'HKLM:\SOFTWARE\TightVNC\Server'
New-Item -Path $regPath -Force | Out-Null
New-ItemProperty -Path $regPath -Name 'AllowLoopback' -Value 1 -PropertyType DWord -Force | Out-Null
New-ItemProperty -Path $regPath -Name 'LoopbackOnly' -Value 1 -PropertyType DWord -Force | Out-Null
New-ItemProperty -Path $regPath -Name 'RfbPort' -Value $VNCPort -PropertyType DWord -Force | Out-Null
New-ItemProperty -Path $regPath -Name 'AcceptHttpConnections' -Value 0 -PropertyType DWord -Force | Out-Null
New-ItemProperty -Path $regPath -Name 'UseVncAuthentication' -Value 1 -PropertyType DWord -Force | Out-Null
Restart-Service -Name 'tvnserver' -Force -ErrorAction Stop
Sync-GatewayVncPassword -Password $newPwd
'@.Replace('__ENV__', $escapedEnv)
[System.IO.File]::WriteAllText($VncScript, $vncScriptBody, [System.Text.UTF8Encoding]::new($true))

# Write taskbar tray & mini control panel script (supports Start / Stop / Restart / Uninstall).
$trayBody = @'
param([switch]$ShowPanel)
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing
[System.Windows.Forms.Application]::EnableVisualStyles()

$ServiceName = '__SERVICE__'
$DisplayLabel = '__FRIENDLY__'
$VncScript = '__VNC_SCRIPT__'
$UninstallScript = '__UNINSTALL__'
$MutexName = 'Global\SSHGatewayTray_' + $ServiceName
$script:ExitingForUninstall = $false
$script:TrayIcon = $null

function Get-ServiceState {
  param([string]$Name = $ServiceName)
  $s = $null
  try {
    $s = Get-Service -Name $Name -ErrorAction Stop
    return [string]$s.Status
  } catch {
    return 'NotInstalled'
  } finally {
    if ($null -ne $s) { try { $s.Dispose() } catch {} }
  }
}

function Invoke-VncAction {
  param([ValidateSet('install','reinstall','uninstall')][string]$Action)
  $label = switch ($Action) {
    'install'   { '安装 VNC（自动生成随机密码并同步到通道）' }
    'reinstall' { '重装 VNC（重新生成随机密码并同步到通道）' }
    'uninstall' { '卸载 VNC（并清除通道托管密码）' }
  }
  $confirm = [System.Windows.Forms.MessageBox]::Show(
    "确定要执行：$label？",
    "SSH Gateway - $DisplayLabel",
    [System.Windows.Forms.MessageBoxButtons]::YesNo,
    [System.Windows.Forms.MessageBoxIcon]::Question
  )
  if ($confirm -ne [System.Windows.Forms.DialogResult]::Yes) { return }
  try {
    $p = Start-Process -FilePath 'powershell.exe' -ArgumentList @('-NoProfile','-ExecutionPolicy','Bypass','-WindowStyle','Hidden','-File',$VncScript,'-Action',$Action) -Verb RunAs -PassThru -Wait
    if ($p.ExitCode -ne 0) { throw "Exit code $($p.ExitCode)" }
    [System.Windows.Forms.MessageBox]::Show("已完成：$label", "SSH Gateway - $DisplayLabel", [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::Information) | Out-Null
  } catch {
    [System.Windows.Forms.MessageBox]::Show("VNC 操作失败：$($_.Exception.Message)", "SSH Gateway - $DisplayLabel", [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::Error) | Out-Null
  }
}

function Invoke-ElevatedServiceAction {
  param([ValidateSet('start','stop','restart')][string]$Action)
  $isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
  $cmd = switch ($Action) {
    'start'   { "Start-Service -Name '__SERVICE__' -ErrorAction Stop" }
    'stop'    { "Stop-Service -Name '__SERVICE__' -Force -ErrorAction Stop" }
    'restart' { "Restart-Service -Name '__SERVICE__' -Force -ErrorAction Stop" }
  }
  try {
    if ($isAdmin) {
      Invoke-Expression $cmd
    } else {
      $p = Start-Process -FilePath 'powershell.exe' -ArgumentList @('-NoProfile','-ExecutionPolicy','Bypass','-WindowStyle','Hidden','-Command',$cmd) -Verb RunAs -PassThru -Wait
      if ($p.ExitCode -ne 0) { throw "Exit code $($p.ExitCode)" }
    }
  } catch {
    [System.Windows.Forms.MessageBox]::Show("操作失败：$($_.Exception.Message)", "SSH Gateway - $DisplayLabel", [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::Error) | Out-Null
  }
}

function Invoke-UninstallAction {
  $nl = [Environment]::NewLine
  $confirm = [System.Windows.Forms.MessageBox]::Show(
    "确定要卸载通道服务「$DisplayLabel」（$ServiceName）并移除托盘图标与桌面快捷方式吗？$nl$nl• 点击「是(Y)」：同时卸载通道服务与本机 TightVNC$nl• 点击「否(N)」：仅卸载通道服务（保留本机 VNC）$nl• 点击「取消」：不执行卸载",
    "卸载 SSH Gateway 通道",
    [System.Windows.Forms.MessageBoxButtons]::YesNoCancel,
    [System.Windows.Forms.MessageBoxIcon]::Warning
  )
  if ($confirm -ne [System.Windows.Forms.DialogResult]::Yes -and $confirm -ne [System.Windows.Forms.DialogResult]::No) { return $false }
  try {
    $isAdmin = ([Security.Principal.WindowsPrincipal][Security.Principal.WindowsIdentity]::GetCurrent()).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    $extraFlag = if ($confirm -eq [System.Windows.Forms.DialogResult]::No) { ' -KeepVNC' } else { '' }
    $argLine = '-NoProfile -NonInteractive -ExecutionPolicy Bypass -WindowStyle Hidden -File "' + $UninstallScript + '"' + $extraFlag
    if ($isAdmin) {
      Start-Process -FilePath 'powershell.exe' -ArgumentList $argLine -WindowStyle Hidden | Out-Null
    } else {
      Start-Process -FilePath 'powershell.exe' -ArgumentList $argLine -Verb RunAs | Out-Null
    }
    $script:ExitingForUninstall = $true
    return $true
  } catch {
    [System.Windows.Forms.MessageBox]::Show("卸载取消或失败：$($_.Exception.Message)", "SSH Gateway", [System.Windows.Forms.MessageBoxButtons]::OK, [System.Windows.Forms.MessageBoxIcon]::Error) | Out-Null
    return $false
  }
}

function New-StatusIcon {
  param([bool]$Running)
  $bmp = New-Object System.Drawing.Bitmap(16, 16)
  $g = [System.Drawing.Graphics]::FromImage($bmp)
  $g.SmoothingMode = [System.Drawing.Drawing2D.SmoothingMode]::AntiAlias
  $bgBrush = New-Object System.Drawing.SolidBrush([System.Drawing.Color]::FromArgb(59, 91, 253))
  $g.FillEllipse($bgBrush, 1, 1, 14, 14)
  $dotColor = if ($Running) { [System.Drawing.Color]::FromArgb(34, 197, 94) } else { [System.Drawing.Color]::FromArgb(239, 68, 68) }
  $dotBrush = New-Object System.Drawing.SolidBrush($dotColor)
  $g.FillEllipse($dotBrush, 9, 9, 6, 6)
  $pen = New-Object System.Drawing.Pen([System.Drawing.Color]::White, 1.4)
  $g.DrawLine($pen, 4, 6, 7, 8)
  $g.DrawLine($pen, 7, 8, 4, 10)
  $pen.Dispose(); $dotBrush.Dispose(); $bgBrush.Dispose(); $g.Dispose()
  $hIcon = $bmp.GetHicon()
  $icon = [System.Drawing.Icon]::FromHandle($hIcon).Clone()
  $bmp.Dispose()
  return $icon
}

function New-ControlForm {
  param([bool]$HideOnClose)
  $form = New-Object System.Windows.Forms.Form
  $form.Text = "SSH Gateway 通道管理 - $DisplayLabel"
  $form.Size = New-Object System.Drawing.Size(390, 290)
  $form.StartPosition = 'CenterScreen'
  $form.FormBorderStyle = 'FixedDialog'
  $form.MaximizeBox = $false
  $form.BackColor = [System.Drawing.Color]::White

  $lblTitle = New-Object System.Windows.Forms.Label
  $lblTitle.Text = "通道：$DisplayLabel"
  $lblTitle.Font = New-Object System.Drawing.Font('Microsoft YaHei UI', 10, [System.Drawing.FontStyle]::Bold)
  $lblTitle.Location = New-Object System.Drawing.Point(18, 16)
  $lblTitle.AutoSize = $true

  $lblSvc = New-Object System.Windows.Forms.Label
  $lblSvc.Text = "服务名：$ServiceName"
  $lblSvc.ForeColor = [System.Drawing.Color]::DimGray
  $lblSvc.Location = New-Object System.Drawing.Point(18, 42)
  $lblSvc.AutoSize = $true

  $lblStatus = New-Object System.Windows.Forms.Label
  $lblStatus.Font = New-Object System.Drawing.Font('Microsoft YaHei UI', 9.5, [System.Drawing.FontStyle]::Bold)
  $lblStatus.Location = New-Object System.Drawing.Point(18, 68)
  $lblStatus.AutoSize = $true

  $btnStart = New-Object System.Windows.Forms.Button
  $btnStart.Text = '开启通道'
  $btnStart.Size = New-Object System.Drawing.Size(80, 32)
  $btnStart.Location = New-Object System.Drawing.Point(18, 98)

  $btnStop = New-Object System.Windows.Forms.Button
  $btnStop.Text = '关闭通道'
  $btnStop.Size = New-Object System.Drawing.Size(80, 32)
  $btnStop.Location = New-Object System.Drawing.Point(106, 98)

  $btnRestart = New-Object System.Windows.Forms.Button
  $btnRestart.Text = '重启通道'
  $btnRestart.Size = New-Object System.Drawing.Size(80, 32)
  $btnRestart.Location = New-Object System.Drawing.Point(194, 98)

  $btnUninstall = New-Object System.Windows.Forms.Button
  $btnUninstall.Text = '卸载通道'
  $btnUninstall.ForeColor = [System.Drawing.Color]::Crimson
  $btnUninstall.Size = New-Object System.Drawing.Size(80, 32)
  $btnUninstall.Location = New-Object System.Drawing.Point(282, 98)

  $lblVncStatus = New-Object System.Windows.Forms.Label
  $lblVncStatus.Font = New-Object System.Drawing.Font('Microsoft YaHei UI', 9.5, [System.Drawing.FontStyle]::Bold)
  $lblVncStatus.Location = New-Object System.Drawing.Point(18, 150)
  $lblVncStatus.AutoSize = $true

  $btnVncInstall = New-Object System.Windows.Forms.Button
  $btnVncInstall.Text = '安装 VNC'
  $btnVncInstall.Size = New-Object System.Drawing.Size(108, 32)
  $btnVncInstall.Location = New-Object System.Drawing.Point(18, 182)

  $btnVncReinstall = New-Object System.Windows.Forms.Button
  $btnVncReinstall.Text = '重装 VNC'
  $btnVncReinstall.Size = New-Object System.Drawing.Size(108, 32)
  $btnVncReinstall.Location = New-Object System.Drawing.Point(136, 182)

  $btnVncUninstall = New-Object System.Windows.Forms.Button
  $btnVncUninstall.Text = '卸载 VNC'
  $btnVncUninstall.ForeColor = [System.Drawing.Color]::Crimson
  $btnVncUninstall.Size = New-Object System.Drawing.Size(108, 32)
  $btnVncUninstall.Location = New-Object System.Drawing.Point(254, 182)

  $syncUI = {
    $st = Get-ServiceState
    if ($st -eq 'Running') {
      $lblStatus.Text = '通道状态：● 运行中'
      $lblStatus.ForeColor = [System.Drawing.Color]::FromArgb(22, 163, 74)
      $btnStart.Enabled = $false
      $btnStop.Enabled = $true
      $btnRestart.Enabled = $true
    } elseif ($st -eq 'NotInstalled') {
      $lblStatus.Text = '通道状态：● 未安装'
      $lblStatus.ForeColor = [System.Drawing.Color]::Gray
      $btnStart.Enabled = $false
      $btnStop.Enabled = $false
      $btnRestart.Enabled = $false
    } else {
      $lblStatus.Text = "通道状态：● 已停止 ($st)"
      $lblStatus.ForeColor = [System.Drawing.Color]::FromArgb(220, 38, 38)
      $btnStart.Enabled = $true
      $btnStop.Enabled = $false
      $btnRestart.Enabled = $true
    }
    $vst = Get-ServiceState -Name 'tvnserver'
    if ($vst -eq 'Running') {
      $lblVncStatus.Text = 'VNC 状态：● 运行中 (127.0.0.1 回环)'
      $lblVncStatus.ForeColor = [System.Drawing.Color]::FromArgb(22, 163, 74)
      $btnVncUninstall.Enabled = $true
    } elseif ($vst -eq 'NotInstalled') {
      $lblVncStatus.Text = 'VNC 状态：● 未安装'
      $lblVncStatus.ForeColor = [System.Drawing.Color]::Gray
      $btnVncUninstall.Enabled = $false
    } else {
      $lblVncStatus.Text = "VNC 状态：● 已停止 ($vst)"
      $lblVncStatus.ForeColor = [System.Drawing.Color]::FromArgb(220, 38, 38)
      $btnVncUninstall.Enabled = $true
    }
  }

  $btnStart.Add_Click(({ Invoke-ElevatedServiceAction -Action 'start'; & $syncUI }).GetNewClosure())
  $btnStop.Add_Click(({ Invoke-ElevatedServiceAction -Action 'stop'; & $syncUI }).GetNewClosure())
  $btnRestart.Add_Click(({ Invoke-ElevatedServiceAction -Action 'restart'; & $syncUI }).GetNewClosure())
  $btnUninstall.Add_Click(({
    if (Invoke-UninstallAction) {
      $formTimer.Stop()
      if ($null -ne $script:TrayIcon) { $script:TrayIcon.Visible = $false }
      $form.Close()
      [System.Windows.Forms.Application]::Exit()
    }
  }).GetNewClosure())
  $btnVncInstall.Add_Click(({ Invoke-VncAction -Action 'install'; & $syncUI }).GetNewClosure())
  $btnVncReinstall.Add_Click(({ Invoke-VncAction -Action 'reinstall'; & $syncUI }).GetNewClosure())
  $btnVncUninstall.Add_Click(({ Invoke-VncAction -Action 'uninstall'; & $syncUI }).GetNewClosure())

  $syncUI = $syncUI.GetNewClosure()
  $form.Controls.AddRange(@($lblTitle, $lblSvc, $lblStatus, $btnStart, $btnStop, $btnRestart, $btnUninstall, $lblVncStatus, $btnVncInstall, $btnVncReinstall, $btnVncUninstall))
  & $syncUI
  $formTimer = New-Object System.Windows.Forms.Timer
  $formTimer.Interval = 2000
  $formTimer.Add_Tick($syncUI)
  $formTimer.Start()
  $form.Add_Shown($syncUI)
  if ($HideOnClose) {
    $form.Add_FormClosing(({
      param($s, $e)
      if (-not $script:ExitingForUninstall -and $e.CloseReason -eq [System.Windows.Forms.CloseReason]::UserClosing) {
        $e.Cancel = $true
        $formTimer.Stop()
        $s.Visible = $false
        $s.Hide()
      }
    }).GetNewClosure())
  } else {
    $form.Add_FormClosed(({ $formTimer.Stop(); $formTimer.Dispose() }).GetNewClosure())
  }
  return @{ Form = $form; Sync = $syncUI; Timer = $formTimer }
}

$createdNew = $false
$mutex = New-Object System.Threading.Mutex($true, $MutexName, [ref]$createdNew)
if (-not $createdNew) {
  $panel = New-ControlForm -HideOnClose $false
  [System.Windows.Forms.Application]::Run($panel.Form)
  exit 0
}

$iconOnline = New-StatusIcon -Running $true
$iconOffline = New-StatusIcon -Running $false
$panel = New-ControlForm -HideOnClose $true

$tray = New-Object System.Windows.Forms.NotifyIcon
$tray.Visible = $true
$script:TrayIcon = $tray

$menu = New-Object System.Windows.Forms.ContextMenuStrip
$miStatus = $menu.Items.Add("SSH Gateway - $DisplayLabel")
$miStatus.Enabled = $false
$menu.Items.Add('-') | Out-Null
$miOpen = $menu.Items.Add('打开控制面板')
$miStart = $menu.Items.Add('开启服务')
$miStop = $menu.Items.Add('关闭服务')
$miRestart = $menu.Items.Add('重启服务')
$menu.Items.Add('-') | Out-Null
$miVncInstall = $menu.Items.Add('安装 VNC（随机密码自动同步）')
$miVncReinstall = $menu.Items.Add('重装 VNC（重置随机密码）')
$miVncUninstall = $menu.Items.Add('卸载 VNC')
$menu.Items.Add('-') | Out-Null
$miUninstall = $menu.Items.Add('卸载通道服务')
$miExit = $menu.Items.Add('退出托盘图标')
$tray.ContextMenuStrip = $menu

$updateTray = {
  $st = Get-ServiceState
  $running = ($st -eq 'Running')
  $tray.Icon = if ($running) { $iconOnline } else { $iconOffline }
  $stateLabel = if ($running) { '运行中' } elseif ($st -eq 'NotInstalled') { '未安装' } else { '已停止' }
  $tip = "SSH Gateway ($DisplayLabel) - $stateLabel"
  if ($tip.Length -gt 63) { $tip = $tip.Substring(0, 63) }
  $tray.Text = $tip
  $miStatus.Text = "$DisplayLabel ($stateLabel)"
  $miStart.Enabled = (-not $running) -and ($st -ne 'NotInstalled')
  $miStop.Enabled = $running
  $miRestart.Enabled = ($st -ne 'NotInstalled')
  if ($panel.Form.Visible) { & $panel.Sync }
}

$showPanelFn = {
  & $panel.Sync
  $panel.Timer.Start()
  if (-not $panel.Form.Visible) { $panel.Form.Show() }
  $panel.Form.WindowState = 'Normal'
  $panel.Form.Activate()
}

$miOpen.Add_Click($showPanelFn)
$tray.Add_DoubleClick($showPanelFn)
$miStart.Add_Click({ Invoke-ElevatedServiceAction -Action 'start'; & $updateTray })
$miStop.Add_Click({ Invoke-ElevatedServiceAction -Action 'stop'; & $updateTray })
$miRestart.Add_Click({ Invoke-ElevatedServiceAction -Action 'restart'; & $updateTray })
$miVncInstall.Add_Click({ Invoke-VncAction -Action 'install'; & $updateTray })
$miVncReinstall.Add_Click({ Invoke-VncAction -Action 'reinstall'; & $updateTray })
$miVncUninstall.Add_Click({ Invoke-VncAction -Action 'uninstall'; & $updateTray })
$miUninstall.Add_Click({
  if (Invoke-UninstallAction) {
    $tray.Visible = $false
    [System.Windows.Forms.Application]::Exit()
  }
})
$miExit.Add_Click({
  $tray.Visible = $false
  [System.Windows.Forms.Application]::Exit()
})

$timer = New-Object System.Windows.Forms.Timer
$timer.Interval = 3000
$timer.Add_Tick($updateTray)
$timer.Start()

& $updateTray
if ($ShowPanel) { & $showPanelFn }
[System.Windows.Forms.Application]::Run()
$timer.Stop()
$tray.Dispose()
$mutex.ReleaseMutex()
$mutex.Dispose()
'@.Replace('__SERVICE__', $escapedService).Replace('__FRIENDLY__', $escapedFriendly).Replace('__VNC_SCRIPT__', $escapedVncScript).Replace('__UNINSTALL__', $escapedUninstall)
[System.IO.File]::WriteAllText($TrayScript, $trayBody, [System.Text.UTF8Encoding]::new($true))

$vbsBody = @'
Dim args, i, extra
extra = ""
For i = 0 To WScript.Arguments.Count - 1
  extra = extra & " " & WScript.Arguments(i)
Next
CreateObject("WScript.Shell").Run "powershell.exe -NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File ""__TRAY_SCRIPT__""" & extra, 0, False
'@.Replace('__TRAY_SCRIPT__', $TrayScript)
[System.IO.File]::WriteAllText($TrayLauncher, $vbsBody, [System.Text.UTF8Encoding]::new($false))

if (-not $SkipTray) {
  Stop-TunnelTrayProcess -ScriptPath $TrayScript
  $trayRunCmd = 'wscript.exe "' + $TrayLauncher + '"'
  $runRegistered = $false
  foreach ($regTarget in @($RunRegPath, $UserRunRegPath)) {
    try {
      if (-not (Test-Path $regTarget)) {
        New-Item -Path $regTarget -Force | Out-Null
      }
      Set-ItemProperty -Path $regTarget -Name $RunRegName -Value $trayRunCmd -Type String -Force -ErrorAction Stop
      $runRegistered = $true
      break
    } catch {}
  }
  if (-not $runRegistered) {
    Write-Warning "Could not register tray autostart in registry; you can still launch it from the desktop shortcut."
  }
  try {
    Start-Process -FilePath 'wscript.exe' -ArgumentList ('"' + $TrayLauncher + '"') -ErrorAction SilentlyContinue
  } catch {}
}

if (-not $SkipDesktopShortcut) {
  try {
    $shell = New-Object -ComObject WScript.Shell
    $sc = $shell.CreateShortcut($DesktopShortcut)
    $sc.TargetPath = 'wscript.exe'
    $sc.Arguments = '"' + $TrayLauncher + '" -ShowPanel'
    $sc.WorkingDirectory = $InstallDir
    $sc.Description = "SSH Gateway 通道管理 ($FriendlyName)"
    $sc.IconLocation = "$env:SystemRoot\System32\shell32.dll,14"
    $sc.Save()
    Write-Host "Created desktop shortcut: $DesktopShortcut"
  } catch {
    Write-Warning "Failed to create desktop shortcut: $_"
  }
}

Write-Host "Installed and started Windows service: $Service"
Write-Host "Config file: $EnvFile"
`
