package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const remoteMaxReplyBytes = 16 << 20

// NormalizeRemoteServerURL validates and normalizes an http(s) remote SSH Gateway base URL.
func NormalizeRemoteServerURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("请输入服务端地址")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("服务端地址格式无效")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("服务端地址必须以 http:// 或 https:// 开头")
	}
	if u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("服务端地址格式无效")
	}
	u.Scheme = scheme
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = ""
	return u.String(), nil
}

type remoteTerminal struct {
	cancel context.CancelFunc
	conn   *websocket.Conn
	credit chan struct{}
	write  sync.Mutex
}

type remoteWindowTicket struct {
	vncKind   string
	target    string
	tunnel    string
	selection string
	expires   time.Time
}

// RemoteDesktop proxies desktop calls, file transfers, terminals, and detached windows
// to a remote SSH Gateway over HTTP(S) and WebSocket.
type RemoteDesktop struct {
	baseURL     *url.URL
	insecureTLS bool
	transport   *http.Transport
	client      *http.Client
	jar         *cookiejar.Jar

	ctx    context.Context
	cancel context.CancelFunc

	mu     sync.Mutex
	closed bool

	terminalMu sync.Mutex
	terminals  map[string]*remoteTerminal

	windowMu      sync.Mutex
	windowServer  *http.Server
	windowAddress string
	windowSecret  string
	windowTickets map[string]remoteWindowTicket

	workers sync.WaitGroup
}

func NewRemoteDesktop(parent context.Context, rawURL string, insecureTLS bool) (*RemoteDesktop, error) {
	normalized, err := NormalizeRemoteServerURL(rawURL)
	if err != nil {
		return nil, err
	}
	parsed, err := url.Parse(normalized)
	if err != nil {
		return nil, fmt.Errorf("服务端地址格式无效")
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		return nil, err
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecureTLS},
	}
	client := &http.Client{
		Transport: transport,
		Jar:       jar,
		Timeout:   60 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	ctx, cancel := context.WithCancel(parent)
	return &RemoteDesktop{
		baseURL:     parsed,
		insecureTLS: insecureTLS,
		transport:   transport,
		client:      client,
		jar:         jar,
		ctx:         ctx,
		cancel:      cancel,
		terminals:   make(map[string]*remoteTerminal),
	}, nil
}

func (r *RemoteDesktop) ServerURL() string { return r.baseURL.String() }
func (r *RemoteDesktop) InsecureTLS() bool { return r.insecureTLS }

func (r *RemoteDesktop) apiEndpoint(path string) string {
	return r.baseURL.String() + "/api" + path
}

func (r *RemoteDesktop) originHeader() string {
	return r.baseURL.Scheme + "://" + r.baseURL.Host
}

func (r *RemoteDesktop) clearCookies() {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return
	}
	r.mu.Lock()
	r.jar = jar
	r.client.Jar = jar
	r.mu.Unlock()
}

func (r *RemoteDesktop) currentCookies() []*http.Cookie {
	r.mu.Lock()
	jar := r.jar
	r.mu.Unlock()
	if jar == nil {
		return nil
	}
	return jar.Cookies(r.baseURL)
}

func (r *RemoteDesktop) Call(method, path, body string) (DesktopReply, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return DesktopReply{}, fmt.Errorf("应用已退出")
	}
	r.mu.Unlock()

	u, err := url.ParseRequestURI(path)
	if err != nil || u.IsAbs() || u.Host != "" || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\r\n#") || len(path) > 16384 {
		return DesktopReply{}, fmt.Errorf("请求路径无效")
	}
	for _, ch := range u.Path {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.ContainsRune("/_.-", ch)) {
			return DesktopReply{}, fmt.Errorf("请求路径无效")
		}
	}
	if _, err := url.ParseQuery(u.RawQuery); err != nil {
		return DesktopReply{}, fmt.Errorf("查询参数无效")
	}
	if (method != "GET" && method != "POST" && method != "PUT" && method != "DELETE") || len(body) > 1<<20 || !strings.HasPrefix(path, "/") || strings.Contains(u.Path, "terminal") || strings.HasPrefix(u.Path, "/desktop/") {
		return DesktopReply{}, fmt.Errorf("不支持的请求")
	}

	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(r.ctx, method, r.apiEndpoint(path), reader)
	if err != nil {
		return DesktopReply{}, err
	}
	if method != "GET" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return DesktopReply{}, formatRemoteNetError(err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, remoteMaxReplyBytes+1))
	if err != nil {
		return DesktopReply{}, formatRemoteNetError(err)
	}
	if len(data) > remoteMaxReplyBytes {
		return DesktopReply{}, fmt.Errorf("远端响应过大")
	}
	if path == "/logout" {
		r.clearCookies()
		r.closeTerminals()
	}
	trimmed := bytes.TrimSpace(data)
	if !json.Valid(trimmed) {
		return DesktopReply{}, fmt.Errorf("远端服务返回了无效响应（HTTP %d），请确认地址为 SSH Gateway 服务端", resp.StatusCode)
	}
	return DesktopReply{Status: resp.StatusCode, Data: append(json.RawMessage(nil), trimmed...)}, nil
}

func (r *RemoteDesktop) MachineCall(ctx context.Context, target, operation, body string, queries ...string) (DesktopReply, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return DesktopReply{}, fmt.Errorf("应用已退出")
	}
	r.mu.Unlock()

	if !identifier.MatchString(target) {
		return DesktopReply{}, fmt.Errorf("目标 ID 无效")
	}
	if operation != "favorites" && operation != "notes" && operation != "files" && operation != "resources" && operation != "hardware" {
		return DesktopReply{}, fmt.Errorf("不支持的机器操作")
	}
	limit := 12 << 20
	if operation == "files" {
		limit = fileRequestLimit
	}
	if len(body) > limit {
		return DesktopReply{}, fmt.Errorf("请求内容过大")
	}
	method := "POST"
	var reader io.Reader = strings.NewReader(body)
	if operation == "resources" || operation == "hardware" {
		method = "GET"
		reader = nil
	}
	endpoint := r.apiEndpoint("/targets/" + url.PathEscape(target) + "/" + operation)
	if len(queries) > 0 && queries[0] != "" {
		endpoint += "?" + queries[0]
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return DesktopReply{}, err
	}
	if method == "POST" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := r.client.Do(req)
	if err != nil {
		return DesktopReply{}, formatRemoteNetError(err)
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, remoteMaxReplyBytes+1))
	if err != nil {
		return DesktopReply{}, formatRemoteNetError(err)
	}
	if len(data) > remoteMaxReplyBytes {
		return DesktopReply{}, fmt.Errorf("机器响应过大")
	}
	trimmed := bytes.TrimSpace(data)
	if !json.Valid(trimmed) {
		return DesktopReply{}, fmt.Errorf("机器响应无效")
	}
	return DesktopReply{Status: resp.StatusCode, Data: append(json.RawMessage(nil), trimmed...)}, nil
}

func (r *RemoteDesktop) Transfer(ctx context.Context, target, remote string, upload, overwrite bool, input io.Reader, output io.Writer, queries ...string) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return fmt.Errorf("应用已退出")
	}
	r.mu.Unlock()

	if !identifier.MatchString(target) {
		return fmt.Errorf("目标 ID 无效")
	}
	method := http.MethodGet
	if upload {
		method = http.MethodPut
	}
	q := url.Values{}
	if len(queries) > 0 && queries[0] != "" {
		q, _ = url.ParseQuery(queries[0])
	}
	q.Set("path", remote)
	q.Set("overwrite", fmt.Sprint(overwrite))
	endpoint := r.apiEndpoint("/targets/"+url.PathEscape(target)+"/transfer") + "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, method, endpoint, input)
	if err != nil {
		return err
	}
	if upload {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	transferClient := &http.Client{
		Transport: r.transport,
		Jar:       r.client.Jar,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := transferClient.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		return formatRemoteNetError(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		var body struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &body) == nil && body.Error != "" {
			return fmt.Errorf("%s", body.Error)
		}
		return fmt.Errorf("传输失败（HTTP %d）", resp.StatusCode)
	}
	if upload {
		_, _ = io.Copy(io.Discard, resp.Body)
		return ctx.Err()
	}
	written, err := io.Copy(output, resp.Body)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err != nil {
		return err
	}
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		expected, parseErr := strconv.ParseInt(cl, 10, 64)
		if parseErr != nil || expected != written {
			return fmt.Errorf("下载中断，文件未保存")
		}
	}
	return nil
}

func (r *RemoteDesktop) OpenTerminal(id, target string, emit func(TerminalEvent), selections ...string) error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return ErrDenied
	}
	r.mu.Unlock()

	if !identifier.MatchString(id) || !identifier.MatchString(target) {
		return ErrDenied
	}
	selection := ""
	if len(selections) > 0 {
		selection = selections[0]
	}

	wsScheme := "ws"
	if r.baseURL.Scheme == "https" {
		wsScheme = "wss"
	}
	wsURL := &url.URL{
		Scheme: wsScheme,
		Host:   r.baseURL.Host,
		Path:   r.baseURL.Path + "/api/targets/" + url.PathEscape(target) + "/terminal",
	}
	if selection != "" {
		q := url.Values{}
		q.Set("connection", selection)
		wsURL.RawQuery = q.Encode()
	}

	header := http.Header{}
	header.Set("Origin", r.originHeader())
	if cookies := r.currentCookies(); len(cookies) > 0 {
		parts := make([]string, 0, len(cookies))
		for _, c := range cookies {
			parts = append(parts, c.Name+"="+c.Value)
		}
		header.Set("Cookie", strings.Join(parts, "; "))
	}

	r.terminalMu.Lock()
	if _, ok := r.terminals[id]; ok || len(r.terminals) >= 16 {
		r.terminalMu.Unlock()
		return fmt.Errorf("终端已存在或数量达到上限")
	}
	ctx, cancel := context.WithCancel(r.ctx)
	state := &remoteTerminal{cancel: cancel, credit: make(chan struct{}, 16)}
	r.terminals[id] = state
	r.terminalMu.Unlock()

	dialClient := &http.Client{Transport: r.transport}
	conn, resp, err := websocket.Dial(ctx, wsURL.String(), &websocket.DialOptions{
		HTTPClient: dialClient,
		HTTPHeader: header,
	})
	if err != nil {
		r.CloseTerminal(id)
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return fmt.Errorf("请先登录")
		}
		if resp != nil && resp.StatusCode == http.StatusForbidden {
			return ErrDenied
		}
		return formatRemoteNetError(err)
	}
	conn.SetReadLimit(1 << 20)

	r.terminalMu.Lock()
	if r.terminals[id] != state {
		r.terminalMu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "")
		return fmt.Errorf("终端已取消")
	}
	state.conn = conn
	r.terminalMu.Unlock()

	r.workers.Add(1)
	go func() {
		defer r.workers.Done()
		defer r.CloseTerminal(id)
		finalSent := false
		for {
			msgType, payload, readErr := conn.Read(ctx)
			if readErr != nil {
				if !finalSent && ctx.Err() == nil {
					emit(TerminalEvent{ID: id, Type: "closed", Message: "终端已断开"})
				}
				return
			}
			if msgType == websocket.MessageBinary {
				data := payload
				for len(data) > 0 {
					n := len(data)
					if n > 16384 {
						n = 16384
					}
					select {
					case state.credit <- struct{}{}:
					case <-ctx.Done():
						return
					}
					emit(TerminalEvent{ID: id, Type: "output", Data: base64.StdEncoding.EncodeToString(data[:n])})
					data = data[n:]
				}
				continue
			}
			var msg struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			}
			if json.Unmarshal(payload, &msg) == nil && msg.Type != "" {
				if msg.Type == "closed" || msg.Type == "error" {
					finalSent = true
				}
				emit(TerminalEvent{ID: id, Type: msg.Type, Message: msg.Message})
			}
		}
	}()
	return nil
}

func (r *RemoteDesktop) writeTerminalJSON(id string, payload any) error {
	r.terminalMu.Lock()
	state := r.terminals[id]
	var conn *websocket.Conn
	if state != nil {
		conn = state.conn
	}
	r.terminalMu.Unlock()
	if state == nil || conn == nil {
		return fmt.Errorf("终端已断开")
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	state.write.Lock()
	defer state.write.Unlock()
	ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
	defer cancel()
	return conn.Write(ctx, websocket.MessageText, data)
}

func (r *RemoteDesktop) TerminalInput(id, data string, columns, rows int) error {
	if len(data) > 64<<10 {
		return fmt.Errorf("输入过长")
	}
	if columns > 0 || rows > 0 {
		return r.writeTerminalJSON(id, map[string]any{"type": "resize", "columns": columns, "rows": rows})
	}
	return r.writeTerminalJSON(id, map[string]any{"type": "input", "data": data})
}

func (r *RemoteDesktop) InjectRootPassword(id string) error {
	return r.writeTerminalJSON(id, map[string]any{"type": "inject_root_password"})
}

func (r *RemoteDesktop) AckTerminal(id string) {
	r.terminalMu.Lock()
	state := r.terminals[id]
	r.terminalMu.Unlock()
	if state != nil {
		select {
		case <-state.credit:
		default:
		}
	}
}

func (r *RemoteDesktop) CloseTerminal(id string) {
	r.terminalMu.Lock()
	state := r.terminals[id]
	delete(r.terminals, id)
	r.terminalMu.Unlock()
	if state != nil {
		state.cancel()
		if state.conn != nil {
			_ = state.conn.Close(websocket.StatusNormalClosure, "")
		}
	}
}

func (r *RemoteDesktop) closeTerminals() {
	r.terminalMu.Lock()
	ids := make([]string, 0, len(r.terminals))
	for id := range r.terminals {
		ids = append(ids, id)
	}
	r.terminalMu.Unlock()
	for _, id := range ids {
		r.CloseTerminal(id)
	}
}

const remoteWindowCookieName = "ssh_gateway_remote_window"

func (r *RemoteDesktop) MachineWindowURL(target string, selections ...string) (string, error) {
	if !identifier.MatchString(target) {
		return "", fmt.Errorf("机器 ID 无效")
	}
	selection := ""
	if len(selections) > 0 {
		selection = selections[0]
	}
	if len(r.currentCookies()) == 0 {
		return "", fmt.Errorf("请先登录中转台")
	}

	r.windowMu.Lock()
	defer r.windowMu.Unlock()
	if r.closed {
		return "", fmt.Errorf("应用已退出")
	}
	if r.windowServer == nil {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		secretBytes := make([]byte, 32)
		if _, err := rand.Read(secretBytes); err != nil {
			listener.Close()
			return "", err
		}
		r.windowAddress = listener.Addr().String()
		r.windowSecret = hex.EncodeToString(secretBytes)
		r.windowTickets = make(map[string]remoteWindowTicket)
		server := &http.Server{
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       30 * time.Second,
			Handler:           http.HandlerFunc(r.serveMachineWindow),
		}
		r.windowServer = server
		r.workers.Add(1)
		go func() {
			defer r.workers.Done()
			_ = server.Serve(listener)
		}()
	}

	now := time.Now()
	for key, ticket := range r.windowTickets {
		if !now.Before(ticket.expires) {
			delete(r.windowTickets, key)
		}
	}
	if len(r.windowTickets) >= 32 {
		return "", fmt.Errorf("打开窗口过于频繁，请稍后再试")
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return "", err
	}
	key := hex.EncodeToString(token)
	r.windowTickets[key] = remoteWindowTicket{target: target, selection: selection, expires: now.Add(time.Minute)}
	return "http://" + r.windowAddress + "/desktop/window?ticket=" + key, nil
}

func (r *RemoteDesktop) VNCWindowURL(kind, id, selection string) (string, error) {
	var ticket remoteWindowTicket
	switch kind {
	case "target":
		if !identifier.MatchString(id) {
			return "", fmt.Errorf("机器 ID 无效")
		}
		ticket = remoteWindowTicket{vncKind: "target", target: id, selection: selection}
	case "tunnel":
		if strings.TrimSpace(id) == "" {
			return "", fmt.Errorf("通道 ID 无效")
		}
		ticket = remoteWindowTicket{vncKind: "tunnel", tunnel: id}
	default:
		return "", fmt.Errorf("不支持的 VNC 窗口类型")
	}
	if len(r.currentCookies()) == 0 {
		return "", fmt.Errorf("请先登录中转台")
	}

	r.windowMu.Lock()
	defer r.windowMu.Unlock()
	if r.closed {
		return "", fmt.Errorf("应用已退出")
	}
	if r.windowServer == nil {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return "", err
		}
		secretBytes := make([]byte, 32)
		if _, err := rand.Read(secretBytes); err != nil {
			listener.Close()
			return "", err
		}
		r.windowAddress = listener.Addr().String()
		r.windowSecret = hex.EncodeToString(secretBytes)
		r.windowTickets = make(map[string]remoteWindowTicket)
		server := &http.Server{
			ReadHeaderTimeout: 5 * time.Second,
			IdleTimeout:       30 * time.Second,
			Handler:           http.HandlerFunc(r.serveMachineWindow),
		}
		r.windowServer = server
		r.workers.Add(1)
		go func() {
			defer r.workers.Done()
			_ = server.Serve(listener)
		}()
	}

	now := time.Now()
	for key, existing := range r.windowTickets {
		if !now.Before(existing.expires) {
			delete(r.windowTickets, key)
		}
	}
	if len(r.windowTickets) >= 32 {
		return "", fmt.Errorf("打开窗口过于频繁，请稍后再试")
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return "", err
	}
	key := hex.EncodeToString(token)
	ticket.expires = now.Add(time.Minute)
	r.windowTickets[key] = ticket
	return "http://" + r.windowAddress + "/desktop/window?ticket=" + key, nil
}

func (r *RemoteDesktop) serveMachineWindow(w http.ResponseWriter, req *http.Request) {
	r.windowMu.Lock()
	closed := r.closed
	addr := r.windowAddress
	secret := r.windowSecret
	r.windowMu.Unlock()

	if closed {
		http.Error(w, "应用已退出", http.StatusServiceUnavailable)
		return
	}
	if req.Host != addr {
		http.Error(w, "主机无效", http.StatusForbidden)
		return
	}

	if req.URL.Path == "/desktop/window" {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if req.Method != http.MethodGet {
			http.Error(w, "只允许 GET", http.StatusMethodNotAllowed)
			return
		}
		r.windowMu.Lock()
		ticket, ok := r.windowTickets[req.URL.Query().Get("ticket")]
		delete(r.windowTickets, req.URL.Query().Get("ticket"))
		r.windowMu.Unlock()
		if !ok || !time.Now().Before(ticket.expires) {
			http.Error(w, "窗口入口已过期，请重新打开", http.StatusForbidden)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     remoteWindowCookieName,
			Value:    secret,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteLaxMode,
		})
		switch ticket.vncKind {
		case "tunnel":
			http.Redirect(w, req, "/?window=1&vnc=tunnel&tunnel="+url.QueryEscape(ticket.tunnel)+windowLanguageQuery(req), http.StatusSeeOther)
		case "target":
			http.Redirect(w, req, "/?window=1&vnc=target&machine="+url.QueryEscape(ticket.target)+"&connection="+url.QueryEscape(ticket.selection)+windowLanguageQuery(req), http.StatusSeeOther)
		default:
			http.Redirect(w, req, "/?window=1&machine="+url.QueryEscape(ticket.target)+"&connection="+url.QueryEscape(ticket.selection)+windowLanguageQuery(req), http.StatusSeeOther)
		}
		return
	}

	c, err := req.Cookie(remoteWindowCookieName)
	if err != nil || c.Value != secret {
		http.Error(w, "登录已失效，请重新登录", http.StatusUnauthorized)
		return
	}

	proxy := &httputil.ReverseProxy{
		Transport: r.transport,
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(r.baseURL)
			pr.Out.Host = r.baseURL.Host
			pr.Out.Header.Del("Cookie")
			for _, cookie := range r.currentCookies() {
				pr.Out.AddCookie(cookie)
			}
			if pr.In.Header.Get("Origin") != "" {
				pr.Out.Header.Set("Origin", r.originHeader())
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Del("Set-Cookie")
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, _ *http.Request, proxyErr error) {
			http.Error(rw, formatRemoteNetError(proxyErr).Error(), http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, req)
}

func (r *RemoteDesktop) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	r.mu.Unlock()

	r.windowMu.Lock()
	ws := r.windowServer
	r.windowServer = nil
	r.windowMu.Unlock()
	if ws != nil {
		_ = ws.Close()
	}

	r.cancel()
	r.closeTerminals()
	r.transport.CloseIdleConnections()
	r.workers.Wait()
}

func formatRemoteNetError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("请求已取消")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("连接远端服务端超时")
	}
	msg := err.Error()
	if strings.Contains(msg, "x509:") || strings.Contains(strings.ToLower(msg), "certificate") {
		return fmt.Errorf("TLS 证书校验失败，如使用自签证书请勾选忽略 TLS 证书校验：%s", msg)
	}
	return fmt.Errorf("无法连接到远端服务端：%s", msg)
}
