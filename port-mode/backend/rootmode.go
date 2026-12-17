package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// RootMode 是"单目标整站反代"模式。
//
// 普通模式把所有目标塞进 /api/p/<seg>/ 前缀里，好处是一个应用能容纳多个目标，
// 代价是客户端必须认识这条前缀。有些第三方客户端只让填一个根地址
// （https://host:port），任何 /api/p/... 都不会用，于是需要这种模式：
// 整个站点只有一个上游，路径原样透传，地址栏和接口都是干净的 /。
//
// 目标地址可以在启动时用 -root 指定，也可以在导航页（/__ui）里改，落盘到 root.json。
type RootMode struct {
	mu   sync.Mutex
	file string
	root string
	ui   bool
	// ug 是「绿联模式」：外网从直连入口进来时，先用面板凭证换一次 token，
	// 302 到绿联应用域（app-<port>-<nas>.ug*.link）。那条通道由绿联中转，
	// 不受运营商对自建 HTTP 入口的限速；客户端拿到 ugreen-proxy-token 之后
	// 再回到根目标，后续全部走快通道。
	ug bool
}

func NewRootMode(dir, initial string, ui bool) *RootMode {
	m := &RootMode{file: filepath.Join(dir, "root.json"), root: strings.TrimSpace(initial), ui: ui}
	if b, err := os.ReadFile(m.file); err == nil && len(b) > 0 {
		var st struct {
			Root string `json:"root"`
			UG   bool   `json:"ug"`
		}
		if json.Unmarshal(b, &st) == nil {
			if strings.TrimSpace(st.Root) != "" {
				m.root = strings.TrimSpace(st.Root)
			}
			m.ug = st.UG
		}
	}
	return m
}

func (m *RootMode) Get() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.root
}

func (m *RootMode) UI() bool { return m.ui }

// UG 报告是否开启了绿联模式。
func (m *RootMode) UG() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.ug
}

// NormalizeRoot 把用户输入规整成 origin：补协议、去尾斜杠、校验能解析出 host。
func NormalizeRoot(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return "", os.ErrInvalid
	}
	return u.Scheme + "://" + strings.TrimSuffix(u.Host+u.Path, "/"), nil
}

func (m *RootMode) Set(s string) (string, error) {
	v, err := NormalizeRoot(s)
	if err != nil {
		return "", err
	}
	m.mu.Lock()
	m.root = v
	b, _ := json.Marshal(map[string]any{"root": v, "ug": m.ug})
	_ = os.WriteFile(m.file+".tmp", b, 0o644)
	_ = os.Rename(m.file+".tmp", m.file)
	m.mu.Unlock()
	return v, nil
}

// Handler 是导航页用的读写接口：GET 返回当前目标，POST {"root":"..."} 设置，空串表示清掉（退出根路径模式）。
// SetUG 单独落盘绿联模式开关（不动 root 目标）。
func (m *RootMode) SetUG(v bool) {
	m.mu.Lock()
	m.ug = v
	b, _ := json.Marshal(map[string]any{"root": m.root, "ug": v})
	_ = os.WriteFile(m.file+".tmp", b, 0o644)
	_ = os.Rename(m.file+".tmp", m.file)
	m.mu.Unlock()
}

func (m *RootMode) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"root": m.Get(), "ui": m.ui, "ug": m.UG()})
		case http.MethodPost:
			var in struct {
				Root string `json:"root"`
				UG   *bool  `json:"ug"`
			}
			if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil {
				http.Error(w, `{"error":"bad json"}`, http.StatusBadRequest)
				return
			}
			v, err := m.Set(in.Root)
			if err != nil {
				http.Error(w, `{"error":"bad url"}`, http.StatusBadRequest)
				return
			}
			if in.UG != nil {
				m.SetUG(*in.UG)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"root": v, "ui": m.ui, "ug": m.UG()})
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}
}

// RootProxy 是给根路径模式用的"最朴素"反代：不重写 HTML、不改 Location、
// 不碰 Set-Cookie、不接管后端 jar，只把路径原样交给唯一上游。
// 之前的实现复用了 /api/p/<seg>/ 那套代理，会顺手注入 viewport、合并 cookie、
// 删安全头，飞牛 fnOS 这类面板用 WebSocket 做 RPC，一旦响应被改动就判定会话
// 失效（errno 65534），前端会不停 location.reload()，看起来就是"无限刷新"。
type RootProxy struct {
	origin   string
	upstream *url.URL
	jar      http.CookieJar
	rp       *httputil.ReverseProxy
}

func NewRootProxy(origin string) (*RootProxy, error) {
	u, err := url.Parse(origin)
	if err != nil {
		return nil, err
	}
	jar, _ := cookiejar.New(nil)
	p := &RootProxy{origin: origin, upstream: u, jar: jar}
	p.rp = &httputil.ReverseProxy{
		Director: func(r *http.Request) {
			r.URL.Scheme = u.Scheme
			r.URL.Host = u.Host
			if u.Path != "" && u.Path != "/" {
				r.URL.Path = strings.TrimSuffix(u.Path, "/") + r.URL.Path
			}
			// Host 保留浏览器原始值：fnOS 的帧签名绑定访问域名，改成上游 Host
			// 会让 util.crypto 验签失败（errno 65534=E_REQ_SIGN）。
			if ip := r.RemoteAddr; ip != "" {
				if prev := r.Header.Get("X-Forwarded-For"); prev != "" {
					r.Header.Set("X-Forwarded-For", prev+", "+ip)
				} else {
					r.Header.Set("X-Forwarded-For", ip)
				}
			}
			r.Header.Set("X-Forwarded-Host", u.Host)
			r.Header.Set("X-Forwarded-Proto", u.Scheme)
			// 上游若按浏览器 Origin 做同源校验，网关域名会被判跨源；
			// 只改这一项，其余头（含 Cookie、UA）保持浏览器原样。
			if o := r.Header.Get("Origin"); o != "" {
				r.Header.Set("Origin", "https://"+r.Host)
			}
			r.Header.Del("Accept-Encoding")
			r.Header.Set("Accept-Encoding", "identity")
			// 上游会把会话 Cookie 钉在它自己的 Host 上（Domain=172.30.x.x），
			// 浏览器在网关域名下会直接丢掉。这里维护一份后端 jar，
			// 每条请求都把 jar 里的 Cookie 合并进去，伪造出"已登录会话"。
			if p.jar != nil {
				if cs := p.jar.Cookies(u); len(cs) > 0 {
					extra := ""
					for _, c := range cs {
						extra += c.Name + "=" + c.Value + "; "
					}
					cur := r.Header.Get("Cookie")
					if cur != "" {
						r.Header.Set("Cookie", cur+"; "+strings.TrimSuffix(extra, "; "))
					} else {
						r.Header.Set("Cookie", strings.TrimSuffix(extra, "; "))
					}
				}
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			for _, h := range []string{"X-Frame-Options", "Frame-Options",
				"Content-Security-Policy", "Content-Security-Policy-Report-Only",
				"Strict-Transport-Security", "Public-Key-Pins"} {
				resp.Header.Del(h)
			}
			// 收下上游 Cookie，并把 Domain 属性去掉再回给浏览器：
			// 浏览器只认网关域名，带原 Domain 的 Cookie 会被直接拒绝。
			if sc := resp.Header.Values("Set-Cookie"); len(sc) > 0 {
				if resp.Request != nil && resp.Request.URL != nil {
					if cookies := (&http.Response{Header: http.Header{"Set-Cookie": sc}}).Cookies(); len(cookies) > 0 {
						p.jar.SetCookies(resp.Request.URL, cookies)
					}
				}
				resp.Header.Del("Set-Cookie")
				for _, v := range sc {
					resp.Header.Add("Set-Cookie", stripCookieDomain(v))
				}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("根路径模式转发失败：" + err.Error()))
		},
	}
	return p, nil
}

func (p *RootProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.rp.ServeHTTP(w, r)
}

var (
	rootProxyMu     sync.Mutex
	rootProxyOrigin string
	rootProxy       *RootProxy
)

// serveRootPlain 整站根路径转发入口：默认走字节级隧道（serveRootTunnel），
// 保真度最高；任何 HTTP 级改写都可能踩到上游的验签/会话判定。
func serveRootPlain(w http.ResponseWriter, r *http.Request, target string) {
	serveRootTunnel(w, r, target)
}

// serveRootTunnel 是"字节级"整站转发：把这一条 TCP 连接原样接到上游，
// 请求行、Host、Cookie、Upgrade 等一个字节都不改。fnOS 的帧验签
// （errno 65534 = E_REQ_SIGN）依赖原始请求特征，任何 HTTP 级重写都可能
// 让它判失败，只有纯透传能保住原有会话语义。
func serveRootTunnel(w http.ResponseWriter, r *http.Request, target string) {
	u, err := url.Parse(target)
	if err != nil || u.Host == "" {
		http.Error(w, "根路径目标无效："+target, http.StatusBadGateway)
		return
	}
	up, err := net.DialTimeout("tcp", u.Host, 10*time.Second)
	if err != nil {
		http.Error(w, "根路径目标连接失败："+err.Error(), http.StatusBadGateway)
		return
	}
	defer up.Close()
	hj, ok := w.(http.Hijacker)
	if !ok {
		up.Close()
		http.Error(w, "当前连接不支持透传", http.StatusInternalServerError)
		return
	}
	client, _, err := hj.Hijack()
	if err != nil {
		return
	}
	defer client.Close()

	path := r.RequestURI
	if path == "" {
		path = "/"
	}
	// Host 改写：前缀模式（proxy2.go）发给上游的 Host 就是上游自己的 host，
	// 所以 OpenWrt/LuCI（QWRT）、爱快、Unraid 这类会校验 Host/Origin 的设备能正常登录。
	// 根路径隧道以前发的是网关域名，上游判「跨源」→ 密码对了也回登录页。
	// NWG_ROOT_RAW=1 可退回字节原样透传（fnOS 这类依赖原始请求特征验签的上游用）。
	rawMode := rootRawMode()
	hostHdr := r.Host
	if !rawMode && u.Host != "" {
		hostHdr = u.Host
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s %s %s\r\n", r.Method, path, "HTTP/1.1")
	fmt.Fprintf(&sb, "Host: %s\r\n", hostHdr)
	for k, vs := range r.Header {
		for _, v := range vs {
			lk := strings.ToLower(k)
			switch lk {
			case "host", "connection", "proxy-connection", "keep-alive", "transfer-encoding", "content-length", "upgrade":
				continue
			}
			if !rawMode && (lk == "origin" || lk == "referer") {
				v = swapURLHost(v, target)
			}
			fmt.Fprintf(&sb, "%s: %s\r\n", k, v)
		}
	}
	if r.Header.Get("Upgrade") != "" {
		fmt.Fprintf(&sb, "Connection: Upgrade\r\nUpgrade: %s\r\n", r.Header.Get("Upgrade"))
	} else {
		sb.WriteString("Connection: close\r\n")
	}
	if r.ContentLength > 0 {
		fmt.Fprintf(&sb, "Content-Length: %d\r\n", r.ContentLength)
	}
	sb.WriteString("\r\n")
	if _, err := up.Write([]byte(sb.String())); err != nil {
		return
	}
	if r.Body != nil {
		if _, err := io.Copy(up, r.Body); err != nil {
			return
		}
	}
	done := make(chan struct{}, 2)
	go func() { io.Copy(up, client); done <- struct{}{} }()
	go func() {
		// 先把上游的状态行读出来记一笔，再原样转发给浏览器。
		// 隧道是 hijack 之后的裸字节流，访问日志只能记到 101，
		// 排查「裸路径被根目标截胡 / 上游 404」时等于没有信息。
		br := bufio.NewReader(up)
		if line, err := br.ReadString('\n'); err == nil && line != "" {
			logRootTunnel(r, target, line)
			if _, werr := client.Write([]byte(line)); werr != nil {
				done <- struct{}{}
				return
			}
		}
		io.Copy(client, br)
		done <- struct{}{}
	}()
	select {
	case <-done:
	case <-time.After(6 * time.Hour):
	}
}

// escapePrefix 处理"前缀应用跳出前缀"的一次导航。
//
// 场景：应用在前缀地址 /api/p/<seg>/ 下加载后，前端会把地址清成干净的 "/"
// （SPA 路由要求），随后遇到未登录就 location.href='/login'。这条 /login 是裸
// 路径，根模式下会被整条丢给根目标；根目标没有这个页面就变成 404，用户看到
// 「找不到网页」——实测就是飞牛/UGOS 桌面点开后 404 的成因。
//
// 判定要同时满足，宁可漏判也不误判根站点自己的页面：
//  1. 根模式下、路径不在前缀里、是顶层导航（浏览器地址栏那一跳）；
//  2. Referer 是本机根路径（说明来自一个已被清空地址的代理页面）；
//  3. 浏览器带着 nwg_up（最近一次确实代理过某台上游）；
//  4. 根目标对这个路径返回 404/5xx —— 根站点自己有这个页面时绝不抢。
func (rm *RootMode) escapePrefix(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.Header.Get("Sec-Fetch-Mode") != "navigate" && !strings.Contains(r.Header.Get("Accept"), "text/html") {
		return false
	}
	ref := r.Header.Get("Referer")
	if ref == "" {
		return false
	}
	ru, err := url.Parse(ref)
	if err != nil || ru.Host != r.Host || (ru.Path != "/" && ru.Path != "") {
		return false
	}
	// 优先用"文档级归属"，它只在页面响应时写，不会被子请求抢走；
	// 老数据没有这条 cookie 时退回最近一次代理的上游。
	seg := ""
	if c, cerr := r.Cookie(appCookie); cerr == nil && c.Value != "" {
		seg = c.Value
	}
	if seg == "" {
		if c, cerr := r.Cookie(upCookie); cerr == nil {
			seg = c.Value
		}
	}
	if seg == "" {
		return false
	}
	target := rm.Get()
	if target == "" {
		return false
	}
	// 静态资源不参与：根站点某个图片/脚本缺文件时，不该被拽回应用前缀。
	if looksLikeAsset(r.URL.Path) {
		return false
	}
	if !rootTargetMisses(target, r.URL.Path) {
		return false
	}
	dst := "/api/p/" + seg + r.URL.RequestURI()
	log.Printf("[root] 前缀应用跳出：%s 根目标没有，回 /api/p/%s", r.URL.RequestURI(), seg)
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, dst, http.StatusFound)
	return true
}

// rootProbe 缓存"根目标有没有这个路径"，避免每条导航都去探一次。
var (
	probeMu   sync.Mutex
	probeSeen = map[string]probeHit{}
)

type probeHit struct {
	miss bool
	exp  time.Time
}

func rootTargetMisses(target, path string) bool {
	key := target + path
	now := time.Now()
	probeMu.Lock()
	if h, ok := probeSeen[key]; ok && now.Before(h.exp) {
		probeMu.Unlock()
		return h.miss
	}
	probeMu.Unlock()

	miss := false
	cli := &http.Client{Timeout: 3 * time.Second}
	if req, err := http.NewRequest(http.MethodGet, strings.TrimRight(target, "/")+path, nil); err == nil {
		if resp, rerr := cli.Do(req); rerr == nil {
			resp.Body.Close()
			miss = resp.StatusCode >= 400
		}
	}
	probeMu.Lock()
	probeSeen[key] = probeHit{miss: miss, exp: now.Add(60 * time.Second)}
	probeMu.Unlock()
	return miss
}

// logRootTunnel 记录根路径隧道里一次转发去向与上游状态码。
func logRootTunnel(r *http.Request, target, statusLine string) {
	st := strings.TrimSpace(statusLine)
	if f := strings.Fields(st); len(f) >= 2 && strings.HasPrefix(f[0], "HTTP/") {
		st = f[1]
	}
	hint := ""
	if ref := r.Header.Get("Referer"); ref != "" {
		if i := strings.Index(ref, "/api/p/"); i >= 0 {
			hint = " referer=前缀应用"
		} else {
			if len(ref) > 60 {
				ref = ref[:60] + "…"
			}
			hint = " referer=" + ref
		}
	}
	log.Printf("[root] %s %s -> %s%s", r.Method, r.URL.RequestURI(), st, hint)
}

// stripCookieDomain 去掉 Set-Cookie 里的 Domain=…；网关域名与上游域名不同，
// 保留 Domain 会让浏览器整条丢弃。
func stripCookieDomain(v string) string {
	parts := strings.Split(v, ";")
	out := parts[:1]
	for _, p := range parts[1:] {
		t := strings.TrimSpace(p)
		if strings.HasPrefix(strings.ToLower(t), "domain=") {
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, ";")
}

// rootRawMode 决定根路径隧道是否"一个字节都不改"地透传。
// 默认改 Host/Origin/Referer 到上游地址（OpenWrt/QWRT、爱快、Unraid 的登录
// 都按 Host/Origin 判同源，见 proxy2.go 前缀模式的做法）；
// NWG_ROOT_RAW=1/ontrue 时恢复原始字节透传，供依赖原始请求特征验签的上游使用。
func rootRawMode() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NWG_ROOT_RAW"))) {
	case "1", "on", "true", "yes":
		return true
	}
	return false
}

// swapURLHost 把绝对 URL（Origin/Referer）里的主机换成上游主机。
// 上游只认 http 而浏览器发的是 https 时，协议也要一起换，否则部分设备的
// 同源判断仍会失败（Origin 的 scheme 参与比对）。
func swapURLHost(raw, upstreamURL string) string {
	if raw == "" || upstreamURL == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	uu, err := url.Parse(upstreamURL)
	if err != nil || uu.Host == "" {
		return raw
	}
	u.Host = uu.Host
	if uu.Scheme != "" {
		u.Scheme = uu.Scheme
	}
	return u.String()
}
