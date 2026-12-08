package gateway

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestMappingsGatewayProxyHTTPAndWebSocket(t *testing.T) {
	s, m, in := mappingStore(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := s.SetAdminPassword(ctx, testAdminPassword); err != nil {
		t.Fatal(err)
	}
	userID, err := s.saveAccount(ctx, "", accountInput{Username: "normal-proxy-user", Password: "UserPassword-1234", Enabled: true, TargetIDs: []string{in.ID}})
	if err != nil || userID == "" {
		t.Fatalf("创建普通用户失败：%v", err)
	}

	var mu sync.Mutex
	var receivedCookies []string
	var receivedOrigin string

	upstreamMux := http.NewServeMux()
	upstreamMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		receivedCookies = append(receivedCookies, r.Header.Get("Cookie"))
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "app_sid", Value: "upstream-1", Path: "/"})
		http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "spoofed", Path: "/"})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<!doctype html><html><head><link rel="stylesheet" href="/app.css"></head><body><script src="/app.js"></script><a href="/sub">Sub</a><form method="post" action="/submit"></form></body></html>`)
	})
	upstreamMux.HandleFunc("/app.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		io.WriteString(w, `body { background: url(/img/bg.png); color: #111; }`)
	})
	upstreamMux.HandleFunc("/redir", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/dashboard?tab=1", http.StatusFound)
	})
	upstreamMux.HandleFunc("/submit", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, "submitted:"+r.FormValue("msg"))
	})
	upstreamMux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		receivedOrigin = r.Header.Get("Origin")
		mu.Unlock()
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			typ, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			if err := conn.Write(r.Context(), typ, append([]byte("echo:"), data...)); err != nil {
				return
			}
		}
	})
	upstream := httptest.NewServer(upstreamMux)
	defer upstream.Close()
	upstreamPort := upstream.Listener.Addr().(*net.TCPAddr).Port

	web := NewWeb(ctx, s, testSigner(t), "127.0.0.1:2222")
	server := httptest.NewServer(web.Handler())
	defer server.Close()
	f := &webFixture{fixture: &fixture{store: s}, web: web, http: server}
	f.login(t)

	// 保存一个本地回环映射（默认不对外暴露 0.0.0.0）。
	r := testMapping(t, in.ID, "local", "loopback")
	r.ServicePort = upstreamPort
	r = saveTestMapping(t, m, r)
	prefix := "/proxy/mappings/" + r.ID

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// 1. 未登录返回 401。
	resp, err := noRedirect.Get(server.URL + prefix + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatalf("未登录期望 401，得到 %d", resp.StatusCode)
	}

	// 2. 普通非管理员用户返回 403。
	normal := &webFixture{fixture: &fixture{store: s}, web: web, http: server}
	loginResp := normal.request(t, "POST", "/api/login", map[string]string{"username": "normal-proxy-user", "password": "UserPassword-1234"}, nil)
	if loginResp.StatusCode != 200 {
		t.Fatalf("普通用户登录失败：%d", loginResp.StatusCode)
	}
	normal.cookie = loginResp.Cookies()[0]
	loginResp.Body.Close()
	req, _ := http.NewRequest("GET", server.URL+prefix+"/", nil)
	req.AddCookie(normal.cookie)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("非管理员期望 403，得到 %d", resp.StatusCode)
	}

	// 3. 跨站请求返回 403。
	req, _ = http.NewRequest("GET", server.URL+prefix+"/", nil)
	req.AddCookie(f.cookie)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("跨站请求期望 403，得到 %d", resp.StatusCode)
	}

	// 4. 映射未启动时返回 409。
	req, _ = http.NewRequest("GET", server.URL+prefix+"/", nil)
	req.AddCookie(f.cookie)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 409 {
		t.Fatalf("未启动映射期望 409，得到 %d", resp.StatusCode)
	}

	// 启动映射，开始真机转发代理测试。
	if err := m.Start(ctx, r.ID, "127.0.0.1"); err != nil {
		t.Fatal(err)
	}
	awaitMapping(t, m, r.ID, "running")

	// 5. 无尾部斜杠自动 307 重定向到带尾部斜杠地址。
	req, _ = http.NewRequest("GET", server.URL+prefix+"?k=1", nil)
	req.AddCookie(f.cookie)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTemporaryRedirect || resp.Header.Get("Location") != prefix+"/?k=1" {
		t.Fatalf("尾部斜杠重定向异常：%d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// 6. HTML 重写、运行时垫片注入、Session Cookie 剥离、Set-Cookie 作用域重写与防覆盖。
	req, _ = http.NewRequest("GET", server.URL+prefix+"/", nil)
	req.AddCookie(f.cookie)
	req.AddCookie(&http.Cookie{Name: "app_pref", Value: "dark"})
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	body := string(bodyBytes)
	if resp.StatusCode != 200 {
		t.Fatalf("首页代理失败：%d %s", resp.StatusCode, body)
	}
	for _, want := range []string{
		`href="` + prefix + `/app.css"`,
		`src="` + prefix + `/app.js"`,
		`href="` + prefix + `/sub"`,
		`action="` + prefix + `/submit"`,
		`data-ssh-gateway-proxy-shim="1"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("HTML 缺少重写内容 %q：\n%s", want, body)
		}
	}
	mu.Lock()
	gotCookies := append([]string(nil), receivedCookies...)
	mu.Unlock()
	if len(gotCookies) == 0 || strings.Contains(gotCookies[0], cookieName) || !strings.Contains(gotCookies[0], "app_pref=dark") {
		t.Fatalf("上游 Cookie 清洗异常：%v", gotCookies)
	}
	var gotAppCookie bool
	for _, c := range resp.Cookies() {
		if c.Name == cookieName {
			t.Fatalf("上游不应覆盖网关会话 Cookie：%v", c)
		}
		if c.Name == "app_sid" && c.Path == prefix+"/" {
			gotAppCookie = true
		}
	}
	if !gotAppCookie {
		t.Fatalf("上游 Set-Cookie 路径未限定到代理前缀：%v", resp.Header.Values("Set-Cookie"))
	}

	// 7. CSS url(/...) 重写。
	req, _ = http.NewRequest("GET", server.URL+prefix+"/app.css", nil)
	req.AddCookie(f.cookie)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	cssBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(cssBytes), "url("+prefix+"/img/bg.png)") {
		t.Fatalf("CSS 路径未重写：%s", string(cssBytes))
	}

	// 8. 302 Location 重写。
	req, _ = http.NewRequest("GET", server.URL+prefix+"/redir", nil)
	req.AddCookie(f.cookie)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 302 || resp.Header.Get("Location") != prefix+"/dashboard?tab=1" {
		t.Fatalf("Location 重写异常：%d %q", resp.StatusCode, resp.Header.Get("Location"))
	}

	// 9. 普通表单 POST（非 application/json）正常转发。
	req, _ = http.NewRequest("POST", server.URL+prefix+"/submit", strings.NewReader("msg=hello"))
	req.AddCookie(f.cookie)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", server.URL)
	resp, err = noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	submitBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(submitBytes) != "submitted:hello" {
		t.Fatalf("表单 POST 代理异常：%d %q", resp.StatusCode, string(submitBytes))
	}

	// 10. WebSocket 双向通信与停止映射时立即断开。
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + prefix + "/ws"
	wsHeader := http.Header{}
	wsHeader.Set("Cookie", f.cookie.Name+"="+f.cookie.Value)
	wsHeader.Set("Origin", server.URL)
	wsCtx, wsCancel := context.WithTimeout(ctx, 5*time.Second)
	defer wsCancel()
	wsConn, _, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{HTTPHeader: wsHeader})
	if err != nil {
		t.Fatalf("WebSocket 代理连接失败：%v", err)
	}
	defer wsConn.CloseNow()
	if err := wsConn.Write(wsCtx, websocket.MessageText, []byte("ping-ws")); err != nil {
		t.Fatal(err)
	}
	_, msg, err := wsConn.Read(wsCtx)
	if err != nil || string(msg) != "echo:ping-ws" {
		t.Fatalf("WebSocket 消息收发异常：%v %q", err, string(msg))
	}
	mu.Lock()
	gotOrigin := receivedOrigin
	mu.Unlock()
	if !strings.HasPrefix(gotOrigin, "http://127.0.0.1:") {
		t.Fatalf("WebSocket 上游 Origin 未改写：%q", gotOrigin)
	}

	// 停止映射后，活跃 WebSocket 连接立即断开。
	m.Stop(r.ID)
	awaitMapping(t, m, r.ID, "stopped")
	readCtx, readCancel := context.WithTimeout(ctx, 2*time.Second)
	defer readCancel()
	if _, _, err := wsConn.Read(readCtx); err == nil {
		t.Fatal("停止映射后活跃 WebSocket 仍未断开")
	}
}
