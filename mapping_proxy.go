package gateway

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
)

const (
	mappingProxyPrefix   = "/proxy/mappings/"
	mappingProxyHTMLCap  = 8 << 20
	mappingProxyCSSCap   = 4 << 20
	mappingProxyDialWait = 10 * time.Second
)

var cssRootURLPattern = regexp.MustCompile(`(?i)url\(\s*(['"]?)(/[^/'")][^'")]*)(['"]?)\s*\)`)

type proxyBoundConn struct {
	net.Conn
	stop func() bool
	once sync.Once
}

func (c *proxyBoundConn) Close() error {
	c.once.Do(func() {
		if c.stop != nil {
			c.stop()
		}
	})
	return c.Conn.Close()
}

func isWebSocketUpgrade(r *http.Request) bool {
	if !strings.EqualFold(strings.TrimSpace(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	for _, value := range r.Header.Values("Connection") {
		for _, token := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), "upgrade") {
				return true
			}
		}
	}
	return false
}

func (web *Web) proxyMapping(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("mapping")
	if !identifier.MatchString(id) {
		apiError(w, 404, "映射不存在")
		return
	}
	prefix := mappingProxyPrefix + url.PathEscape(id)
	if r.URL.Path == prefix {
		target := prefix + "/"
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
		return
	}
	cfg, runCtx, err := web.mappings.ProxyTarget(r.Context(), id, sourceIP(r))
	if err != nil {
		machineFailure(w, err)
		return
	}
	dialAddress := net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.ListenPort))
	if cfg.Direction == "reverse" {
		dialAddress = net.JoinHostPort(cfg.ServiceHost, strconv.Itoa(cfg.ServicePort))
	}
	upstreamHost := net.JoinHostPort(cfg.ServiceHost, strconv.Itoa(cfg.ServicePort))
	wsUpgrade := isWebSocketUpgrade(r)
	transport := &http.Transport{
		DisableKeepAlives: !wsUpgrade,
		ForceAttemptHTTP2: false,
		TLSNextProto:      make(map[string]func(authority string, c *tls.Conn) http.RoundTripper),
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			dialCtx, cancel := context.WithTimeout(ctx, mappingProxyDialWait)
			defer cancel()
			stopCancel := context.AfterFunc(runCtx, cancel)
			defer stopCancel()
			conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", dialAddress)
			if err != nil {
				return nil, err
			}
			stopClose := context.AfterFunc(runCtx, func() { _ = conn.Close() })
			if runCtx.Err() != nil {
				stopClose()
				_ = conn.Close()
				return nil, runCtx.Err()
			}
			return &proxyBoundConn{Conn: conn, stop: stopClose}, nil
		},
	}
	defer transport.CloseIdleConnections()

	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			out := pr.Out
			out.URL.Scheme = "http"
			out.URL.Host = upstreamHost
			out.Host = upstreamHost

			trimmed := strings.TrimPrefix(pr.In.URL.Path, prefix)
			if trimmed == pr.In.URL.Path {
				trimmed = "/" + pr.In.PathValue("path")
			}
			if !strings.HasPrefix(trimmed, "/") {
				trimmed = "/" + trimmed
			}
			out.URL.Path = trimmed
			out.URL.RawPath = ""
			if pr.In.URL.RawPath != "" {
				rawTrimmed := strings.TrimPrefix(pr.In.URL.RawPath, prefix)
				if rawTrimmed != pr.In.URL.RawPath {
					if !strings.HasPrefix(rawTrimmed, "/") {
						rawTrimmed = "/" + rawTrimmed
					}
					out.URL.RawPath = rawTrimmed
				}
			}

			stripGatewaySessionCookie(out.Header, pr.In.Cookies())
			if !wsUpgrade {
				// Let Go's Transport negotiate gzip and transparently decode so HTML/CSS rewriting works.
				out.Header.Del("Accept-Encoding")
			}
			if pr.In.Header.Get("Origin") != "" {
				out.Header.Set("Origin", "http://"+upstreamHost)
			}
			rewriteUpstreamReferer(out.Header, pr.In.Header.Get("Referer"), prefix, upstreamHost)
			proto := "http"
			if web.secureRequest(pr.In) {
				proto = "https"
			}
			out.Header.Set("X-Forwarded-Prefix", prefix)
			out.Header.Set("X-Forwarded-Host", pr.In.Host)
			out.Header.Set("X-Forwarded-Proto", proto)
		},
		ModifyResponse: func(resp *http.Response) error {
			rewriteProxySetCookies(resp.Header, prefix)
			if loc := resp.Header.Get("Location"); loc != "" {
				if next := rewriteProxyLocation(loc, prefix, upstreamHost, cfg.ServicePort); next != "" {
					resp.Header.Set("Location", next)
				}
			}
			if resp.StatusCode == http.StatusSwitchingProtocols || resp.Header.Get("Content-Encoding") != "" {
				return nil
			}
			mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
			switch mediaType {
			case "text/html":
				return rewriteProxyBody(resp, mappingProxyHTMLCap, func(data []byte) ([]byte, bool) {
					return rewriteProxyHTML(data, prefix)
				})
			case "text/css":
				return rewriteProxyBody(resp, mappingProxyCSSCap, func(data []byte) ([]byte, bool) {
					return rewriteProxyCSS(data, prefix)
				})
			default:
				return nil
			}
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, proxyErr error) {
			if req.Context().Err() != nil {
				return
			}
			if runCtx.Err() != nil {
				http.Error(rw, "映射已停止", http.StatusServiceUnavailable)
				return
			}
			http.Error(rw, "目标服务连接失败", http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}

func stripGatewaySessionCookie(header http.Header, cookies []*http.Cookie) {
	header.Del("Cookie")
	parts := make([]string, 0, len(cookies))
	for _, c := range cookies {
		if c.Name == cookieName {
			continue
		}
		parts = append(parts, c.Name+"="+c.Value)
	}
	if len(parts) > 0 {
		header.Set("Cookie", strings.Join(parts, "; "))
	}
}

func rewriteUpstreamReferer(header http.Header, raw, prefix, upstreamHost string) {
	if raw == "" {
		return
	}
	u, err := url.Parse(raw)
	if err != nil {
		header.Del("Referer")
		return
	}
	if strings.HasPrefix(u.Path, prefix+"/") || u.Path == prefix {
		trimmed := strings.TrimPrefix(u.Path, prefix)
		if trimmed == "" {
			trimmed = "/"
		}
		u.Scheme = "http"
		u.Host = upstreamHost
		u.Path = trimmed
		u.RawPath = ""
		header.Set("Referer", u.String())
		return
	}
	header.Del("Referer")
}

func rewriteProxySetCookies(header http.Header, prefix string) {
	rawValues := header.Values("Set-Cookie")
	if len(rawValues) == 0 {
		return
	}
	header.Del("Set-Cookie")
	for _, raw := range rawValues {
		c, err := http.ParseSetCookie(raw)
		if err != nil || c.Name == cookieName {
			continue
		}
		c.Domain = ""
		if c.Path == "" || c.Path == "/" {
			c.Path = prefix + "/"
		} else if strings.HasPrefix(c.Path, "/") && c.Path != prefix && !strings.HasPrefix(c.Path, prefix+"/") {
			c.Path = prefix + c.Path
		}
		if serialized := c.String(); serialized != "" {
			header.Add("Set-Cookie", serialized)
		}
	}
}

func rewriteProxyLocation(raw, prefix, upstreamHost string, port int) string {
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		if raw == prefix || strings.HasPrefix(raw, prefix+"/") {
			return raw
		}
		return prefix + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	portStr := strconv.Itoa(port)
	hostMatches := strings.EqualFold(u.Host, upstreamHost) ||
		u.Host == net.JoinHostPort("127.0.0.1", portStr) ||
		strings.EqualFold(u.Host, net.JoinHostPort("localhost", portStr)) ||
		u.Host == net.JoinHostPort("0.0.0.0", portStr)
	if !hostMatches {
		return ""
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if path != prefix && !strings.HasPrefix(path, prefix+"/") {
		path = prefix + path
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	if u.Fragment != "" {
		path += "#" + u.EscapedFragment()
	}
	return path
}

func rewriteProxyBody(resp *http.Response, limit int64, transform func([]byte) ([]byte, bool)) error {
	if resp.ContentLength > limit {
		return nil
	}
	buf, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return err
	}
	if int64(len(buf)) > limit {
		orig := resp.Body
		resp.Body = struct {
			io.Reader
			io.Closer
		}{
			Reader: io.MultiReader(bytes.NewReader(buf), orig),
			Closer: orig,
		}
		return nil
	}
	_ = resp.Body.Close()
	rewritten, changed := transform(buf)
	if !changed {
		resp.Body = io.NopCloser(bytes.NewReader(buf))
		return nil
	}
	resp.Body = io.NopCloser(bytes.NewReader(rewritten))
	resp.ContentLength = int64(len(rewritten))
	resp.TransferEncoding = nil
	resp.Header.Del("Transfer-Encoding")
	resp.Header.Set("Content-Length", strconv.Itoa(len(rewritten)))
	resp.Header.Del("ETag")
	return nil
}

func rewriteProxyCSS(data []byte, prefix string) ([]byte, bool) {
	prefixSlash := prefix + "/"
	changed := false
	out := cssRootURLPattern.ReplaceAllFunc(data, func(match []byte) []byte {
		sub := cssRootURLPattern.FindSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		quoteOpen, path, quoteClose := sub[1], string(sub[2]), sub[3]
		if path == prefix || strings.HasPrefix(path, prefixSlash) {
			return match
		}
		changed = true
		var b bytes.Buffer
		b.WriteString("url(")
		b.Write(quoteOpen)
		b.WriteString(prefix)
		b.WriteString(path)
		b.Write(quoteClose)
		b.WriteByte(')')
		return b.Bytes()
	})
	return out, changed
}

func proxyRuntimeShim(prefix string) string {
	encoded, _ := json.Marshal(prefix)
	return `(function(){` +
		`var P=` + string(encoded) + `,PS=P+"/";` +
		`function rw(u){` +
		`if(typeof u!=="string")return u;` +
		`if(u.startsWith("/")&&!u.startsWith("//")&&u!==P&&!u.startsWith(PS))return P+u;` +
		`try{` +
		`var d=new URL(u,location.href);` +
		`var ws=(d.protocol==="ws:"||d.protocol==="wss:")&&d.host===location.host;` +
		`if(ws&&location.protocol==="https:"&&d.protocol==="ws:")d.protocol="wss:";` +
		`if((d.origin===location.origin||ws)&&d.pathname.startsWith("/")&&d.pathname!==P&&!d.pathname.startsWith(PS)){` +
		`d.pathname=P+d.pathname;return d.href;` +
		`}` +
		`}catch(e){}` +
		`return u;` +
		`}` +
		`if(window.fetch){var f=window.fetch;window.fetch=function(i,o){` +
		`if(typeof i==="string")i=rw(i);` +
		`else if(i instanceof URL)i=new URL(rw(i.href));` +
		`else if(i&&typeof Request!=="undefined"&&i instanceof Request){var n=rw(i.url);if(n!==i.url)i=new Request(n,i);}` +
		`return f.call(this,i,o);};}` +
		`if(window.XMLHttpRequest){var xo=XMLHttpRequest.prototype.open;XMLHttpRequest.prototype.open=function(m,u){` +
		`var a=Array.prototype.slice.call(arguments);if(typeof u==="string"||u instanceof URL)a[1]=rw(String(u));return xo.apply(this,a);};}` +
		`if(window.WebSocket){var WS=window.WebSocket;` +
		`function PWS(u,p){var n=rw(u instanceof URL?u.href:String(u));return p===undefined?new WS(n):new WS(n,p);}` +
		`PWS.prototype=WS.prototype;if(Object.setPrototypeOf)Object.setPrototypeOf(PWS,WS);` +
		`PWS.CONNECTING=WS.CONNECTING;PWS.OPEN=WS.OPEN;PWS.CLOSING=WS.CLOSING;PWS.CLOSED=WS.CLOSED;` +
		`window.WebSocket=PWS;}` +
		`if(window.EventSource){var ES=window.EventSource;` +
		`function PES(u,o){var n=rw(u instanceof URL?u.href:String(u));return o===undefined?new ES(n):new ES(n,o);}` +
		`PES.prototype=ES.prototype;if(Object.setPrototypeOf)Object.setPrototypeOf(PES,ES);` +
		`PES.CONNECTING=ES.CONNECTING;PES.OPEN=ES.OPEN;PES.CLOSED=ES.CLOSED;` +
		`window.EventSource=PES;}` +
		`if(navigator.sendBeacon){var sb=navigator.sendBeacon.bind(navigator);navigator.sendBeacon=function(u,d){return sb(rw(u instanceof URL?u.href:String(u)),d);};}` +
		`if(window.history){["pushState","replaceState"].forEach(function(k){var h=history[k];if(!h)return;history[k]=function(s,t,u){if(typeof u==="string"||u instanceof URL)u=rw(String(u));return h.call(this,s,t,u);};});}` +
		`})();`
}

func rewriteProxyHTML(data []byte, prefix string) ([]byte, bool) {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return data, false
	}
	prefixSlash := prefix + "/"
	var headNode *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			if n.Data == "head" && headNode == nil {
				headNode = n
			}
			for i := range n.Attr {
				switch n.Attr[i].Key {
				case "href", "src", "action", "formaction", "poster", "data-src":
					v := strings.TrimSpace(n.Attr[i].Val)
					if strings.HasPrefix(v, "/") && !strings.HasPrefix(v, "//") && v != prefix && !strings.HasPrefix(v, prefixSlash) {
						n.Attr[i].Val = prefix + v
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)

	scriptNode := &html.Node{
		Type: html.ElementNode,
		Data: "script",
		Attr: []html.Attribute{{Key: "data-ssh-gateway-proxy-shim", Val: "1"}},
	}
	scriptNode.AppendChild(&html.Node{Type: html.TextNode, Data: proxyRuntimeShim(prefix)})
	if headNode != nil {
		headNode.InsertBefore(scriptNode, headNode.FirstChild)
	} else if doc.FirstChild != nil {
		doc.InsertBefore(scriptNode, doc.FirstChild)
	} else {
		doc.AppendChild(scriptNode)
	}

	var out bytes.Buffer
	if err := html.Render(&out, doc); err != nil {
		return data, false
	}
	return out.Bytes(), true
}
