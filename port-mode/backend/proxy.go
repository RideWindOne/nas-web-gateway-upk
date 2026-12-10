package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// desktopUA：上游一律按桌面浏览器对待。绿联云(9999)、LuCI 这类后台会按 UA
// 直接拒绝移动端，而这一层本来就跑在 NAS 上、由桌面式界面承载。
const desktopUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"

// mobileUA：设置里关掉「电脑版」后按移动端身份访问上游。
// 前端通过 nwg_ua 这个本域 cookie 传递开关（"desktop" 默认 / "mobile" 关闭）。
const mobileUA = "Mozilla/5.0 (Linux; Android 13; SM-S918B) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36"

// UA 标识三态：native（浏览器原样，默认）/ desktop（伪装电脑）/ mobile（伪装手机）。
// 前端工具条用 nwg_ua 这个本域 cookie 传值，缺省即为 native —— 不再默认钉死桌面 UA。
const (
	uaNative  = "native"
	uaDesktop = "desktop"
	uaMobile  = "mobile"
)

// applyUA 统一改写出站请求的 UA 与 UA-CH（Client Hints）。
// 只换 User-Agent 不够：手机 Chrome 会带 sec-ch-ua-mobile: ?1，上游站点读到
// 这个就直接把请求判成手机，绿联云桌面因此仍会跳到 check-mobile 拦截页。
// native 表示完全不碰，浏览器自己带什么就发什么。
func applyUA(h http.Header, mode string) {
	switch mode {
	case uaDesktop:
		h.Set("User-Agent", desktopUA)
		h.Set("Sec-CH-UA-Mobile", "?0")
		h.Set("Sec-CH-UA-Platform", `"Windows"`)
		h.Del("Sec-CH-UA-Model")
		h.Del("Sec-CH-UA-Platform-Version")
	case uaMobile:
		h.Set("User-Agent", mobileUA)
		h.Set("Sec-CH-UA-Mobile", "?1")
		h.Set("Sec-CH-UA-Platform", `"Android"`)
		h.Set("Sec-CH-UA-Model", "SM-S918B")
		h.Del("Sec-CH-UA-Platform-Version")
	default:
		// native：原样转发，不改任何 UA 相关头
	}
}

func uaMode(r *http.Request) string {
	switch r.Header.Get("X-Nwg-Force-UA") {
	case "desktop":
		return uaDesktop
	case "mobile":
		return uaMobile
	}
	ck, err := r.Cookie("nwg_ua")
	if err != nil {
		return uaNative
	}
	switch ck.Value {
	case uaDesktop, uaMobile:
		return ck.Value
	case "1":
		return uaDesktop
	case "0":
		return uaMobile
	}
	return uaNative
}

func uaFor(r *http.Request) string {
	switch uaMode(r) {
	case uaDesktop:
		return desktopUA
	case uaMobile:
		return mobileUA
	}
	return ""
}

// uaModeFromHeader 给 ReverseProxy 的 Director 用：那里只剩克隆出来的请求头。
func uaModeFromHeader(h string) string {
	for _, part := range strings.Split(h, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 && kv[0] == "nwg_ua" {
			switch kv[1] {
			case uaDesktop, uaMobile:
				return kv[1]
			case "1":
				return uaDesktop
			case "0":
				return uaMobile
			}
		}
	}
	return uaNative
}

// mergeCookie 把浏览器带上来的 Cookie 与服务端 jar 里的 cookie 合并后再发给上游。
//
// 为什么必须合并：有些上游的登录发生在网关根路径（不在代理路径下），那份会话 cookie
// 只落在浏览器里、jar 里没有；如果只发 jar，代理路径下的请求就被上游判定为未登录，
// 表现为"登录成功后又跳回登录页"（飞牛 fnOS 桌面即此）。同名 cookie 以 jar 为准：
// jar 是按应用分桶的，里面的值才是这个上游最近一次会话。
func mergeCookie(clientCookie, jarCookie string) string {
	// 浏览器 cookies 优先：代理只是转发，session 归客户端所有。
	// 以前 jar 优先，会拿服务端记忆里的旧 session 覆盖浏览器刚登录的新 session，
	// 结果上游 /app/token 一直 401，飞牛桌面就停在"连接已断开"。
	if clientCookie == "" {
		return jarCookie
	}
	if jarCookie == "" {
		return clientCookie
	}
	names := make(map[string]bool, 16)
	for _, part := range strings.Split(clientCookie, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) == 2 {
			names[kv[0]] = true
		}
	}
	extra := make([]string, 0, 8)
	for _, part := range strings.Split(jarCookie, ";") {
		p := strings.TrimSpace(part)
		kv := strings.SplitN(p, "=", 2)
		if len(kv) != 2 || p == "" || names[kv[0]] {
			continue
		}
		extra = append(extra, p)
	}
	if len(extra) == 0 {
		return clientCookie
	}
	return clientCookie + "; " + strings.Join(extra, "; ")
}

type Proxy struct {
	jar    *CookieJar
	client *http.Client
	tr     http.RoundTripper // WS 升级要用同一套 Transport
}

// 绿联桌面给第三方应用套的那层链接包装前缀，见下方 404 兜底的说明。
const redirectWrapper = "ugreen/v1/desktop/redirect/"

var hopHeaders = []string{
	"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
	"Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

// httpsDialFallback：局域网里很多管理口（QWRT 的 ttyd:7681、部分路由后台）只开明文
// HTTP。上游页面按协议相对写法或 https 写法拼出来的地址，一旦按 https 连过去就是
// TLS 握手失败，页面上表现为空白/转圈。这里只在"私网 + 不是访问网关自己"的前提下，
// https 失败后换 http 再试一次，域名的 https 站点不受影响。
type httpsFallbackRT struct{ base *http.Transport }

func isPrivateHostPort(hp string) bool {
	h := hp
	if i := strings.LastIndex(h, ":"); i > 0 {
		h = h[:i]
	}
	h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	if ip.IsPrivate() {
		return true
	}
	if ip.To4() != nil && ip.To4()[0] == 169 && ip.To4()[1] == 254 {
		return true
	}
	return false
}

type httpSchemeCtxKey struct{}

func (f httpsFallbackRT) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := f.base.RoundTrip(r)
	if err == nil || r.URL == nil || r.URL.Scheme != "https" {
		return resp, err
	}
	if r.Context().Value(httpSchemeCtxKey{}) != nil || !isPrivateHostPort(r.URL.Host) {
		return resp, err
	}
	log.Printf("[nwg] https->http 回落 %s", r.URL.Host)
	nr := r.Clone(context.WithValue(r.Context(), httpSchemeCtxKey{}, true))
	u := *r.URL
	u.Scheme = "http"
	nr.URL = &u
	nr.Host = u.Host
	return f.base.RoundTrip(nr)
}

func NewProxy(jar *CookieJar, insecure bool) *Proxy {
	tr := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSClientConfig:       &tls.Config{InsecureSkipVerify: insecure},
		MaxIdleConns:          200,
		MaxIdleConnsPerHost:   32,
		IdleConnTimeout:       90 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		// 只管“等响应头”，不等 body（视频/下载/SSE 都是头先到）
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true, // 自己控制压缩，才能改写 HTML
		ForceAttemptHTTP2:     false,
	}
	rt := httpsFallbackRT{base: tr}
	return &Proxy{
		jar: jar,
		tr:  rt,
		client: &http.Client{
			Transport: tr,
			Timeout:   0, // 视频与固件下载需要长连接
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				return http.ErrUseLastResponse // 交给浏览器，Location 由我们重写
			},
		},
	}
}

// ServeHTTP 处理 /api/p/<b64origin>/<rest>
//
// 为什么要挂在 /api 下面：UGOS 网关把 project.yaml 的 proxy_path 原样翻译成
// nginx 的 `location ~ ^<proxy_path>/`（见 /etc/nginx/server.d/{appid}.conf），
// 只有落在 proxy_path 之内的请求才会被 proxy_pass 到后端 socket；
// 其余路径网关直接从 /ugreen/www/{appid} 静态发。
// proxy_path 声明为 "/" 时生成的是 `^//`，等于什么都匹配不到，所以必须
// 用一个真实前缀，把静态页面（/、/css、/js）和代理流量分开。

// isAssetPath 过滤掉静态资源，只留页面级请求进日志。
func isAssetPath(p string) bool {
	lp := strings.ToLower(p)
	if strings.Contains(lp, "/assets/") || strings.Contains(lp, "/static/") {
		return true
	}
	for _, ext := range []string{".js", ".css", ".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico", ".woff", ".woff2", ".ttf", ".map"} {
		if strings.HasSuffix(lp, ext) {
			return true
		}
	}
	return false
}

// loopbackHost 判断主机是不是回环（带上可能存在的端口）。
func loopbackHost(host string) bool {
	h := host
	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}
	h = strings.Trim(h, "[]")
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

// upstreamHostFromReferer 从 Referer 里的 /api/p/<seg>/… 取出真正的上游主机。
func upstreamHostFromReferer(r *http.Request) string {
	ref := r.Referer()
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	i := strings.Index(u.Path, "/api/p/")
	if i < 0 {
		return ""
	}
	raw := u.Path[i+len("/api/p/"):]
	seg := raw
	if j := strings.Index(raw, "/"); j >= 0 {
		seg = raw[:j]
	}
	o, err := decodeOrigin(seg)
	if err != nil {
		return ""
	}
	ou, err := url.Parse(o)
	if err != nil {
		return ""
	}
	return ou.Hostname()
}

// fixLoopbackOrigin 上游页面自己用 127.0.0.1/localhost 拼服务时（QWRT 的 ttyd :7681），
// 代理照原样会打到网关本机。这里在服务端兜底：目标主机是回环、而 Referer 指出的
// 上游主机不是回环，就把主机换成上游主机，端口与协议保持目标自己的。
func fixLoopbackOrigin(r *http.Request, origin string) string {
	u, err := url.Parse(origin)
	if err != nil || !loopbackHost(u.Host) {
		return origin
	}
	// 归属来源按可靠性排：Referer 里的 /api/p/<seg>、其次是 nwg_up cookie。
	// 注意两处都可能"自己就是回环"（页面本身就在 /api/p/<127.0.0.1>/ 下、
	// nwg_up 也存着同一条），所以取到的宿主是回环时要继续往后找，而不是直接放弃。
	// 同一浏览器可能同时带多个 nwg_up（每个上游一条），要挑其中非回环的那条。
	h := nonLoopbackHost(upstreamHostFromReferer(r))
	if h == "" {
		for _, ck := range r.Cookies() {
			if ck.Name != upCookie || ck.Value == "" {
				continue
			}
			if o, err := decodeOrigin(ck.Value); err == nil {
				if ou, err := url.Parse(o); err == nil {
					if v := nonLoopbackHost(ou.Hostname()); v != "" {
						h = v
						break
					}
				}
			}
		}
	}
	if h == "" {
		log.Printf("[nwg] loopback 未解析 target=%q referer=%q nwg_up=%q dest=%q",
			origin, r.Referer(), r.Header.Get("Cookie"), r.Header.Get("Sec-Fetch-Dest"))
		return origin
	}
	port := u.Port()
	if port != "" {
		u.Host = net.JoinHostPort(h, port)
	} else {
		u.Host = h
	}
	return u.String()
}

// nonLoopbackHost 只回非回环的主机名，回环或空一律返回 ""，方便"继续找下一条"。
func nonLoopbackHost(h string) string {
	if h == "" || loopbackHost(h) {
		return ""
	}
	return h
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	marker := ""
	switch {
	case strings.HasPrefix(r.URL.Path, "/api/p/"):
		marker = "/api/p/"
	case strings.HasPrefix(r.URL.Path, "/__p/"): // 本机直连调试用
		marker = "/__p/"
	default:
		http.NotFound(w, r)
		return
	}

	raw := strings.TrimPrefix(r.URL.Path, marker)
	seg, rest := raw, ""
	if i := strings.Index(raw, "/"); i >= 0 {
		seg, rest = raw[:i], raw[i+1:]
	}

	origin, err := decodeOrigin(seg)
	if err != nil {
		http.Error(w, "bad target: "+err.Error(), http.StatusBadRequest)
		return
	}
	origin = fixLoopbackOrigin(r, origin)

	p.serve(w, r, marker, seg, rest, origin)
}

// ServeRoot 单目标根路径模式：不生成 /api/p/ 前缀，整站路径原样转发到 origin。
// 给"只认根地址"的客户端用（例如只能填 https://host:port 的第三方 App）。
func (p *Proxy) ServeRoot(w http.ResponseWriter, r *http.Request, origin string) {
	p.serve(w, r, "", "", strings.TrimPrefix(r.URL.Path, "/"), origin)
}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request, marker, seg, rest, origin string) {

	// 记住"这个客户端最近在代理哪个上游"。没有 Service Worker 时（手机开 VPN 很常见，
	// SW 注册/接管会失败）页面里会冒出干净路径（登录后的 /login、/desktop、/p…），
	// 这些请求由浏览器直接发到网关根，网关不知道它属于哪个上游 → 落到本应用首页，
	// 或者被当成静态文件 404。有了这个 cookie，根路径上的文档请求就能被拽回
	// /api/p/<seg>/…，登录后跳 404、切标签跳首页都由这一层兜住。

	// 前缀去重：飞牛登录会把 redirect_uri 原样跳回来，而它当初记下的就是带前缀的
	// 地址，于是出现 /api/p/<seg>/api/p/<seg>/xxx，上游必然 404（表现为登录后
	// 落到“这里暂时没有装入页面”）。这里把重复的、且指向同一上游的前缀剥掉。
	for strings.HasPrefix(rest, "api/p/") {
		inner := strings.TrimPrefix(rest, "api/p/")
		nxt, after := inner, ""
		if i := strings.Index(inner, "/"); i >= 0 {
			nxt, after = inner[:i], inner[i+1:]
		}
		// 只认“能解开的上游地址”，不看它是否与当前上游相同：/api/p/ 是网关自己
		// 生成的前缀，上游应用不可能自己吐这条路径；一旦出现第二层，只可能是注入
		// 脚本或应用在“已带前缀的地址”上又补了一次（曾出现 .../8000/api/p/<seg>/…，
		// 上游直接 404 → 白屏）。相同上游的剥法不变，不同上游的也剥，保留最外层。
		if o2, e2 := decodeOrigin(nxt); e2 == nil {
			// 嵌套前缀以最内层为准：最内层才是页面真正要访问的上游。
			// 例：LuCI 的 TTYD 终端 iframe 被注入脚本改写成 /api/p/<7681>/，
			// 外层又套了 LuCI 自己的前缀，留外层就会把 :7681 的 WS 打到 LuCI 上 404。
			origin, seg = o2, nxt
			rest = after
			continue
		}
		break
	}

	// 我们自己的资源被页面（或注入脚本的路径归一）误补了前缀时，会落到
	// /api/p/<seg>/api/__nwg/inject.js 这种地址上，再被当成上游路径转发 → 上游 404
	// → 注入脚本没加载 → 页面里所有根绝对路径都不补前缀 → 应用直接白屏。
	// 这类路径永远属于网关自身，直接踢回本机地址。
	if rest == "api/inject.js" || rest == "sw.js" || rest == "boot.html" {
		target := withBase("/" + rest)
		if r.URL.RawQuery != "" {
			target += "?" + r.URL.RawQuery
		}
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
		return
	}

	// 绿联桌面给第三方应用套的链接包装段 /ugreen/v1/desktop/redirect?url=<应用地址>。
	// 应用自己的 JS 会按 location.pathname 拼接口，包装段就顺着漏进请求路径
	// （.../redirect/api/xxx 或 .../redirect/api/webterminal/connect/xxx），而上游应用
	// 根本没有这层路由。这里在入口统一剥掉一次，HTTP 与 WebSocket 都不再各自兜底。
	if strings.HasPrefix(rest, redirectWrapper) {
		rest = strings.TrimPrefix(strings.TrimPrefix(rest, redirectWrapper), "/")
		if !isAssetPath(rest) {
			log.Printf("[nwg] unwrap -> /%s", rest)
		}
	}

	// seg 里带 "d|" 标记 = 这个应用要求电脑版 UA；用内部请求头传给下游，
	// 出站前会在 Director 里删掉，不会带到上游。
	if m := uaModeFromSeg(seg); m != "" {
		r.Header.Set("X-Nwg-Force-UA", m)
	}

	// 自代理护栏：目标就是本应用自己时直接拒绝。
	// 飞牛把本应用挂在 /app/naswebgateway 下，一旦有人在「网页应用」里把本应用
	// 自己加了进来（或历史/会话里存了这条），代理进去的页面又会恢复上一层的标签，
	// 一层套一层无限嵌套，只能清浏览器数据才解得开。这里在入口断掉。
	if ou, e := url.Parse(origin); e == nil {
		upHost, upPort := hostPort(ou.Host, ou.Scheme)
		reqHost, reqPort := hostPort(r.Host, reqScheme(r))
		appRoot := strings.Trim(strings.TrimPrefix(uiBase, "/"), "/") // "app/naswebgateway" 或 ""
		// 主机和端口都要相同才算「自己」：面板上「打开本机管理界面」的地址与本应用
		// 同主机不同端口（绿联 9999、飞牛 5666），只比主机名会误伤正常用法。
		if upHost != "" && upHost == reqHost && upPort == reqPort &&
			strings.Trim(strings.TrimSuffix(rest, "/"), "/") == appRoot {
			root := uiBase
			if root == "" {
				root = "/"
			}
			if !strings.HasSuffix(root, "/") {
				root += "/"
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			io.WriteString(w, strings.ReplaceAll(selfProxyPage, "{{root}}", root))
			return
		}
	}

	target := origin + "/"
	if rest != "" {
		target = origin + "/" + rest
	}
	// 查询串里的代理前缀同样要剥掉：上游前端会把 redirect_uri 之类的参数原样
	// 记下来，登录/跳转时再跳回我们自己加的 /api/p/<seg>/，那一跳落在 SPA 上
	// 就匹配不到路由，直接渲染它自己的 404 页。
	if q := sanitizeQuery(r.URL.RawQuery, marker); q != "" {
		target += "?" + q
	}

	prefix := withBase(marker) + seg

	// 文档所在目录，供 <base href> 使用（见 rewriteHTML 里的说明）。
	baseDir := "/"
	if rest != "" {
		if strings.HasSuffix(rest, "/") {
			baseDir = rest
		} else if i := strings.LastIndex(rest, "/"); i >= 0 {
			baseDir = rest[:i+1]
		}
	}

	u, err := url.Parse(origin)
	if err != nil {
		http.Error(w, "bad origin", http.StatusBadRequest)
		return
	}
	host := u.Host

	// 排查用：第三方应用窗口白屏时，从日志能直接看出它到底请求了哪个上游地址。
	// 只记录非静态资源，避免刷屏。
	if !isAssetPath(rest) {
		log.Printf("[nwg] %s %s%s dest=%q", r.Method, host, rest, r.Header.Get("Sec-Fetch-Dest"))
	}

	// WebSocket 与任何 Upgrade 请求走 hijack 双向转发。
	// 飞牛 fnOS 之类的面板靠 WS 维持会话，只搬 HTTP 会让页面一直提示"连接已断开"。
	if isWebSocket(r) {
		p.serveWS(w, r, target, host)
		return
	}

	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.ContentLength = r.ContentLength

	copyHeader(req.Header, r.Header)
	for _, h := range hopHeaders {
		req.Header.Del(h)
	}
	req.Header.Del("Host")
	req.Header.Del("Accept-Encoding")
	req.Header.Set("Accept-Encoding", "identity")
	applyUA(req.Header, uaMode(r))
	// 让上游以为这是一次直连，绕开固件对 Host 的校验
	req.Host = host
	fixForwardSiteHeaders(req, u, host)

	if ck := mergeCookie(r.Header.Get("Cookie"), p.jar.Get(cookieKey(host))); ck != "" {
		req.Header.Set("Cookie", ck)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		log.Printf("[nwg] !! upstream %s%s: %v", host, rest, err)
		writeProxyError(w, prefix, err)
		return
	}

	defer resp.Body.Close()

	p.jar.Set(cookieKey(host), resp.Header.Values("Set-Cookie"))

	copyHeader(w.Header(), resp.Header)
	for _, h := range hopHeaders {
		w.Header().Del(h)
	}
	// 排查白屏用：把上游返回的状态码也记下来，只记非静态资源。
	if !isAssetPath(rest) || resp.StatusCode >= 400 {
		log.Printf("[nwg] <- %d %s%s", resp.StatusCode, host, rest)
	}

	// 这些头会阻止页面被嵌进 iframe，或者把上游的安全策略强套到网关域名上
	// 以前这里把上游的 Set-Cookie 一律删掉，cookie 只留在服务端罐子里：
	// 结果浏览器永远拿不到 session，罐子里那份一过期，飞牛就永远 401（连接已断开）。
	// 现在改成"转给浏览器"，只把 Domain 去掉、Path 归一到 /，并补 SameSite/Secure
	// ——跨站嵌入（ugapp.link 里套 iframe）必须这么写，否则 cookie 不落地。
	w.Header().Del("Set-Cookie")
	tp := thirdPartyRequest(r)
	for _, sc := range resp.Header.Values("Set-Cookie") {
		if v := rewriteSetCookie(sc, tp, true); v != "" {
			w.Header().Add("Set-Cookie", v)
		}
	}
	w.Header().Del("X-Frame-Options")
	w.Header().Del("Frame-Options")
	w.Header().Del("Content-Security-Policy")
	w.Header().Del("Content-Security-Policy-Report-Only")
	w.Header().Del("Strict-Transport-Security")
	w.Header().Del("Public-Key-Pins")
	w.Header().Del("Content-Length")

	if loc := resp.Header.Get("Location"); loc != "" {
		w.Header().Set("Location", rewriteLocation(loc, origin, prefix, marker))
	}

	if isHTMLContentType(resp.Header.Get("Content-Type")) {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		body = gunzipBytes(body, resp.Header.Get("Content-Encoding"))

		status := resp.StatusCode
		// SPA fallback：飞牛 fnOS 这类前端路由（/desktop、/home…）服务端没配
		// try_files，直连也会 404。这里用根路径重取一次，等价于 nginx 的
		// `try_files $uri /index.html`，否则登录后一跳路由就掉进“404 未装入页面”。
		if status == http.StatusNotFound {
			if rootBody, ok := p.fetchRootHTML(r, origin, host); ok {
				body = rootBody
				status = http.StatusOK
				w.Header().Del("Content-Encoding")
			}
		}

		// Service Worker 接管后（干净路径模式），SW 转发时会带上 X-NWG-Pass。
		// 这时页面自己的地址就是上游地址（/assets、/login 都不带前缀），
		// 再塞 <base href="/api/p/<seg>/"> 会把 SPA 的路由基准带偏 ——
		// 飞牛这类前端路由会觉得当前路径不认识，直接渲染自己的「404 未装入页面」。
		// 所以干净模式下 HTML 原样下发，所有请求由 SW 按绑定关系转发。
		z := zoomFor(r)
		{
			ww := zoomWidthFor(r)
			sw := ""
			if c, err := r.Cookie("nwg_sw"); err == nil {
				sw = c.Value
			}
			log.Printf("[nwg] vp %s z=%.3f w=%d sw=%s path=%s", r.Host, z, ww, sw, r.URL.Path)
		}
		if r.Header.Get("X-NWG-Pass") == "" {
			body = applyViewport(rewriteHTML(body, prefix, baseDir, origin, uaMode(r)), z, zoomWidthFor(r))
		} else {
			// 干净模式只盖一个标记：告诉被代理页面「你是被嵌在一个网关代理页里」。
			// 前端凭 window.__NWG_SHELL__ / parent.__NWG_SHELL__ 判定套娃层，
			// 不再恢复会话，从根上断掉「代理桌面 → 里面又开本应用 → 再代理同一个桌面」的循环。
			body = applyViewport(markShell(body), z, zoomWidthFor(r))
		}
		w.Header().Del("Content-Encoding")

		// 永远按明文下发：压缩字节 + 头信息一旦错位（剥掉 Content-Encoding 却还把
		// 压缩字节发出去），页面整片就是乱码。省下的带宽不值得冒这个险。
		w.WriteHeader(status)
		w.Write(body)
		return
	}

	// JSON：原样透传（0155 起不再改写里面的局域网绝对地址）。
	// 曾经改写的原因：飞牛 fnOS 的应用列表/令牌接口直接给出
	// `http://172.30.2.126:16601/?token=…`，桌面点开会被交给新窗口，手机连不到 → 白窗。
	// 但改写副作用更大：Lucky 这类应用的规则目标被改写成 /api/p/<seg>/…，界面显示被污染，
	// 保存回填时把配置写坏。现在“点了能打开”交给 /api/__nwg/inject.js 在调用那一刻改写。
	if isJSONContentType(resp.Header.Get("Content-Type")) {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		body = gunzipBytes(body, resp.Header.Get("Content-Encoding"))
		if strings.Contains(rest, "app/eula") || strings.Contains(rest, "app/states") {
			prev := string(body)
			if len(prev) > 600 {
				prev = prev[:600]
			}
			log.Printf("[nwg] dbg %s%s hdr=%v body=%s", host, rest, dbgHeaders(r), prev)
		}
		// 0155：JSON 一律原样透传，不再把里面的绝对地址改写成代理前缀。
		// 理由：JSON 里的地址多半是业务数据（如 Lucky 的默认规则目标），改了既污染
		// 界面显示，又会在保存回填时把配置写坏。需要“点了能打开”的地址，交给页面里的
		// 运行时拦截（/api/__nwg/inject.js）在调用那一刻改写。
		_ = marker
		w.Header().Del("Content-Encoding")
		w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
		return
	}

	// 其它非 HTML：原始字节流透传，一个字节都不改
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

// lanOriginRe 匹配局域网绝对地址里的 scheme+host[:port] 部分。
var lanOriginRe = regexp.MustCompile(`(https?)://((?:10\.|127\.|192\.168\.|169\.254\.|172\.(?:1[6-9]|2[0-9]|3[01])\.)[0-9a-zA-Z.\-]*(?::[0-9]+)?)`)

// rewriteLanURLs 把 LAN 绝对地址换成 /api/p/<b64url(origin)>，保留其后的路径和查询串。
func rewriteLanURLs(body []byte, marker string) []byte {
	if !bytes.Contains(body, []byte("http")) {
		return body
	}
	return lanOriginRe.ReplaceAllFunc(body, func(m []byte) []byte {
		sm := lanOriginRe.FindSubmatch(m)
		if len(sm) < 3 {
			return m
		}
		origin := string(sm[1]) + "://" + string(sm[2])
		seg := base64.RawURLEncoding.EncodeToString([]byte(origin))
		return []byte(marker + seg)
	})
}

var proxyPrefixRe = regexp.MustCompile(`(?:/api/p/|%2Fapi%2Fp%2F)[A-Za-z0-9_-]+(?:/|%2F)?`)

// sanitizeQuery 把查询串里泄漏的代理前缀抹掉，其余参数原样保留。
// 只处理含 marker 的值，不动别的参数，避免误伤上游业务字段。
func sanitizeQuery(raw, marker string) string {
	if raw == "" || !strings.Contains(raw, "api") {
		return raw
	}
	parts := strings.Split(raw, "&")
	out := make([]string, 0, len(parts))
	for _, kv := range parts {
		if kv == "" {
			continue
		}
		k := kv
		v := ""
		if i := strings.Index(kv, "="); i >= 0 {
			k, v = kv[:i], kv[i+1:]
		}
		if strings.Contains(v, "api/p") || strings.Contains(strings.ToLower(v), "%2fapi%2fp%2f") {
			if dv, err := url.QueryUnescape(v); err == nil {
				dv = proxyPrefixRe.ReplaceAllString(dv, "")
				v = url.QueryEscape(dv)
			} else {
				v = proxyPrefixRe.ReplaceAllString(v, "")
			}
		}
		out = append(out, k+"="+v)
	}
	return strings.Join(out, "&")
}

// isJSONContentType 判断是否 JSON（跳过 SSE 等流式类型）。
// fixForwardSiteHeaders 把浏览器的 Origin / Referer 换回上游自己的站点。
// Lucky 这类面板会校验 Origin（不是同源 POST 直接 403），飞牛的部分接口也看 Referer；
// 而浏览器发给网关的 Origin 是我们的地址（如 http://172.30.2.231:9999），所以要改回去。
func fixForwardSiteHeaders(req *http.Request, upstream *url.URL, host string) {
	if upstream == nil {
		return
	}
	sch := upstream.Scheme
	if sch == "" {
		sch = "http"
	}
	self := sch + "://" + host

	if o := req.Header.Get("Origin"); o != "" {
		if ou, err := url.Parse(o); err == nil && !strings.EqualFold(ou.Host, host) {
			req.Header.Set("Origin", self)
		}
	}
	if ref := req.Header.Get("Referer"); ref != "" {
		if ru, err := url.Parse(ref); err == nil && !strings.EqualFold(ru.Host, host) {
			// 必须先把我们加的代理前缀剥掉：飞牛/绿联这类面板会把 Referer 里的
			// 路径当成自己的页面路径，原样拼进 redirect_uri，登录后一跳就回到我们
			// 自己的 /login，表现为「打开面板又跳回LANBrowser本身」。
			p := proxyPrefixRe.ReplaceAllString(ru.EscapedPath(), "")
			if p == "" || !strings.HasPrefix(p, "/") {
				p = "/" + p
			}
			if q := proxyPrefixRe.ReplaceAllString(ru.RawQuery, ""); q != "" {
				p += "?" + q
			}
			req.Header.Set("Referer", self+p)
		}
	}
}

func isJSONContentType(ct string) bool {
	lc := strings.ToLower(ct)
	return strings.Contains(lc, "application/json") || strings.Contains(lc, "+json")
}

var errBadTarget = errors.New("target must start with http:// or https://")

// fetchRootHTML 用根路径重取一次 HTML，供 SPA fallback 使用。
// 直接沿用原请求的方法和头（除 hop 头），以保证登录态与语言偏好一致。
func (p *Proxy) fetchRootHTML(r *http.Request, origin, host string) ([]byte, bool) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, origin+"/", nil)
	if err != nil {
		return nil, false
	}
	copyHeader(req.Header, r.Header)
	for _, h := range hopHeaders {
		req.Header.Del(h)
	}
	req.Header.Del("Host")
	req.Header.Del("Accept-Encoding")
	req.Header.Set("Accept-Encoding", "identity")
	applyUA(req.Header, uaMode(r))
	req.Host = host
	if ou, errU := url.Parse(origin); errU == nil {
		fixForwardSiteHeaders(req, ou, host)
	}
	if ck := mergeCookie(r.Header.Get("Cookie"), p.jar.Get(cookieKey(host))); ck != "" {
		req.Header.Set("Cookie", ck)
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if !isHTMLContentType(resp.Header.Get("Content-Type")) {
		return nil, false
	}
	p.jar.Set(cookieKey(host), resp.Header.Values("Set-Cookie"))

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	raw = gunzipBytes(raw, resp.Header.Get("Content-Encoding"))
	if len(raw) == 0 {
		return nil, false
	}
	return raw, true
}

// desktopSegPrefix 是 seg 里的“电脑版”标记：前端把 "d|" 拼在 origin 前面再 base64，
// 这样 /api/p/<seg>/... 这一整条前缀天然携带 UA 意图，页面里所有改写出来的地址
// 都会继续带标记，不需要额外传参就能让整个站点的子资源都走电脑 UA。
const desktopSegPrefix = "d|"

// mobileSegPrefix 同理，表示这个应用要按手机版 UA 访问。
const mobileSegPrefix = "m|"

// isDesktopSeg 判断 seg 是否携带“电脑版”标记。
func isDesktopSeg(seg string) bool {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	return err == nil && bytes.HasPrefix(b, []byte(desktopSegPrefix))
}

// uaModeFromSeg 读出 seg 里携带的 UA 标识，没标记返回空串（交给 cookie / 默认）。
func uaModeFromSeg(seg string) string {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return ""
	}
	if bytes.HasPrefix(b, []byte(desktopSegPrefix)) {
		return uaDesktop
	}
	if bytes.HasPrefix(b, []byte(mobileSegPrefix)) {
		return uaMobile
	}
	return ""
}

func decodeOrigin(seg string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return "", err
	}
	s := strings.TrimPrefix(strings.TrimPrefix(string(b), desktopSegPrefix), mobileSegPrefix)
	if !strings.HasPrefix(s, "http://") && !strings.HasPrefix(s, "https://") {
		return "", errBadTarget
	}
	if !strings.Contains(s, "://") || len(s) > 512 {
		return "", errBadTarget
	}
	return s, nil
}

func isWebSocket(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}

// serveWS 转发 WebSocket 升级。ReverseProxy 拿到 101 后接管底层连接做双向拷贝，
// nginx 那边已经透传 Upgrade / Connection（proxy_http_version 1.1 + proxy_read_timeout 3600s）。
func (p *Proxy) serveWS(w http.ResponseWriter, r *http.Request, target, host string) {
	u, err := url.Parse(target)
	if err != nil {
		http.Error(w, "bad ws target", http.StatusBadRequest)
		return
	}

	origCookie := r.Header.Get("Cookie")
	forceDesk := r.Header.Get("X-Nwg-Force-UA") == "desktop"
	log.Printf("[nwg] ws start host=%s path=%s target=%s cookie=%v ua=%q", host, r.URL.RequestURI(), target, origCookie != "", r.Header.Get("User-Agent"))
	wsT0 := time.Now()
	rp := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = u.Scheme
			req.URL.Host = u.Host
			req.URL.Path = u.Path
			req.URL.RawQuery = u.RawQuery
			// 上游按 Host 做校验，这里还原成目标自己的主机名
			req.Host = host
			fixForwardSiteHeaders(req, u, host)
			req.Header.Del("Ugreen-App-Proxy-Target")
			req.Header.Del("Ugreen-App-Proxy-Type")
			req.Header.Del("X-Nwg-Force-UA")
			wsUA := uaModeFromHeader(origCookie)
			if forceDesk {
				wsUA = uaDesktop
			}
			applyUA(req.Header, wsUA)
			if ck := mergeCookie(origCookie, p.jar.Get(cookieKey(host))); ck != "" {
				req.Header.Set("Cookie", ck)
			}
		},
		Transport:     p.tr,
		FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("[nwg] !! ws upstream %s: %v", host, err)
			http.Error(w, "ws upstream unreachable: "+err.Error(), http.StatusBadGateway)
		},
	}
	rp.ServeHTTP(w, r)
	log.Printf("[nwg] ws end host=%s path=%s dur=%v", host, r.URL.RequestURI(), time.Since(wsT0))
}

func copyHeader(dst, src http.Header) {
	for k, vv := range src {
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

func clientAcceptsGzip(r *http.Request) bool {
	return strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip")
}

func writeProxyError(w http.ResponseWriter, prefix string, err error) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusBadGateway)
	msg := strings.ReplaceAll(err.Error(), "`", "'")
	var buf bytes.Buffer
	buf.WriteString(`<!DOCTYPE html><html><head><meta charset="utf-8"><title>无法连接</title>
<style>body{margin:0;height:100vh;display:flex;align-items:center;justify-content:center;
background:#0f1115;color:#e6e8eb;font-family:-apple-system,"PingFang SC",system-ui,sans-serif}
.box{max-width:560px;padding:32px;border:1px solid #2a2f38;border-radius:14px;background:#161a21}
h2{margin:0 0 12px;font-size:18px;font-weight:600}
p{margin:8px 0;color:#9aa4b2;font-size:13px;line-height:1.7}
code{background:#0b0e12;padding:2px 6px;border-radius:4px;color:#7fb3ff;font-size:12px;word-break:break-all}
.err{color:#6b7280;font-size:12px;margin-top:14px}</style></head><body><div class="box">
<h2>无法连接到目标设备</h2>
<p>请确认这台设备已开机，并且与 NAS 处在同一局域网。</p>
<p><code>` + prefix + `</code></p>
<p class="err">` + msg + `</p>
</div><script>(function(){try{var q=location.search;if(q.indexOf("__nwg=")<0)return;var s=q.replace(/[?&]__nwg=[^&]*/,"");history.replaceState(null,"",location.pathname+s+location.hash);}catch(e){}})();</script></body></html>`)
	w.Write(buf.Bytes())
}

// dbgHeaders 挑出和鉴权相关的请求头，用来判断应用中心到底把令牌放在哪。
func dbgHeaders(r *http.Request) map[string]string {
	out := map[string]string{}
	for k, v := range r.Header {
		lk := strings.ToLower(k)
		if lk == "cookie" || strings.Contains(lk, "token") || strings.Contains(lk, "auth") || strings.Contains(lk, "appmgr") {
			if len(v) > 0 {
				val := v[0]
				if len(val) > 80 {
					val = val[:80] + "…"
				}
				out[k] = val
			}
		}
	}
	return out
}

// hostPort 把 "host:port" 拆成主机与端口，缺端口时按 scheme 补默认值。
func hostPort(host, scheme string) (string, string) {
	host = strings.ToLower(strings.TrimSpace(host))
	if h, p, err := net.SplitHostPort(host); err == nil {
		return strings.Trim(h, "[]"), p
	}
	def := "80"
	if strings.EqualFold(scheme, "https") {
		def = "443"
	}
	return strings.Trim(host, "[]"), def
}

// reqScheme 判断浏览器访问我们时用的协议（Caddy 会带 X-Forwarded-Proto）。
func reqScheme(r *http.Request) string {
	if r.TLS != nil {
		return "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); p != "" {
		if i := strings.Index(p, ","); i >= 0 {
			p = p[:i]
		}
		return strings.ToLower(strings.TrimSpace(p))
	}
	return "http"
}

// selfProxyPage：指向本应用自己的地址不代理，直接跳到应用本体，避免一层套一层。
const selfProxyPage = `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">
<meta http-equiv="refresh" content="0;url={{root}}"><title>正在打开LANBrowser</title>
<style>html,body{height:100%;margin:0;background:#0f1115;color:#e6e8eb;
font:15px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Arial,sans-serif}
.wrap{height:100%;display:flex;align-items:center;justify-content:center;padding:24px}
.box{max-width:440px;background:#171a21;border:1px solid #242833;border-radius:14px;padding:22px 24px}
h1{font-size:17px;margin:0 0 10px}
p{color:#a9b1bf;font-size:14px;margin:0 0 8px}
a{color:#8ab4f8}
</style></head><body><div class="wrap"><div class="box">
<h1>这个地址就是「LANBrowser」本身</h1>
<p>不能再套在自己里面，已经为你切回应用本体。</p>
<p><a href="{{root}}">如果没有自动跳转，点这里打开</a></p>
</div></div><script>try{var T="{{root}}";
if(window.top&&window.top!==window){window.top.location.replace(T)}else{location.replace(T)}}catch(e){location.replace(T)}</script>
</body></html>`

// markShell 在干净模式（SW 接管）下，往被代理页面的 <head> 里加一行标记。
// 不做任何 URL 改写，只做标记，务必保持最小侵入。
func markShell(body []byte) []byte {
	const mark = `<script>window.__NWG_SHELL__=1;</script>`
	low := bytes.ToLower(body)
	if i := bytes.Index(low, []byte("<head")); i >= 0 {
		if j := bytes.IndexByte(body[i:], '>'); j >= 0 {
			at := i + j + 1
			out := make([]byte, 0, len(body)+len(mark))
			out = append(out, body[:at]...)
			out = append(out, mark...)
			out = append(out, body[at:]...)
			return out
		}
	}
	out := make([]byte, 0, len(body)+len(mark))
	out = append(out, mark...)
	return append(out, body...)
}

// rewriteSetCookie 把上游 cookie 改写成"浏览器当前域名可用"的形式：
// 去掉 Domain（上游域名和我们不同）、Path 统一成 /、SameSite 放宽到 None 并加 Secure。
// thirdPartyRequest 判断这次请求是不是"跨站 iframe 里发出来的"。
// 绿联桌面把应用放 app-xxx.ugapp.link 的 iframe 里，对 NAS 域名来说是跨站，
// 浏览器按第三方 cookie 规则处理：光有 SameSite=None; Secure 已经不落地，
// 必须再带 Partitioned（CHIPS）。直连 18089 这类第一方访问不受影响。
func thirdPartyRequest(r *http.Request) bool {
	if trustedByProxy(r) {
		return true
	}
	if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
		return true
	}
	if strings.Contains(r.Header.Get("Cookie"), "ugreen-proxy-token") {
		return true
	}
	return false
}

// rewriteSetCookie 把上游的 Set-Cookie 改写成"网关域名下能活下来"的形态。
//
// 关键约束：Secure 只能在 https 页面上用。网关常常是内网 http 直连
// （http://172.30.2.231:18092 这种），这时给它发 SameSite=None; Secure
// 的 cookie，浏览器会直接拒收 —— Lucky 的登录 cookie 就是这样被丢掉的，
// 表现是"登录成功但拿不到 App 信息 / 又弹回登录页"。
// 所以 secure=false 时退化成 SameSite=Lax 且不加 Secure / Partitioned。
// secureCtxKey 记录"浏览器到网关这一段是不是 https"。
type secureCtxKey struct{}

// isSecureRequest 判断浏览器到网关这一段是不是 https。
// 内网 http 直连时返回 false —— 这时任何 Secure cookie 都会被浏览器丢弃，
// 上游的会话 cookie 就永远落不了地（Lucky 登录后拿不到 App 信息即此）。
func isSecureRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	if strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") ||
		strings.EqualFold(r.Header.Get("X-Forwarded-Scheme"), "https") ||
		strings.EqualFold(r.Header.Get("X-Forwarded-Ssl"), "on") {
		return true
	}
	return false
}

func rewriteSetCookie(sc string, partitioned bool, secure bool) string {
	parts := strings.Split(sc, ";")
	out := make([]string, 0, len(parts)+2)
	hasSame, hasSecure := false, false
	for i, p := range parts {
		t := strings.TrimSpace(p)
		lower := strings.ToLower(t)
		if i > 0 {
			if strings.HasPrefix(lower, "domain=") || strings.HasPrefix(lower, "path=") ||
				strings.HasPrefix(lower, "expires=") && false {
				continue
			}
			if strings.HasPrefix(lower, "samesite=") {
				hasSame = true
				if secure {
					out = append(out, "SameSite=None")
				} else {
					out = append(out, "SameSite=Lax")
				}
				continue
			}
			if lower == "secure" {
				hasSecure = true
				if !secure {
					continue
				}
			}
			if t != "" {
				out = append(out, t)
			}
			continue
		}
		out = append(out, t)
	}
	if !hasSame {
		if secure {
			out = append(out, "SameSite=None")
		} else {
			out = append(out, "SameSite=Lax")
		}
	}
	if secure && !hasSecure {
		out = append(out, "Secure")
	}
	if secure && partitioned {
		out = append(out, "Partitioned")
	}
	parts2 := strings.Split(out[0], ";")
	nameval := strings.TrimSpace(parts2[0])
	if nameval == "" || !strings.Contains(nameval, "=") {
		return ""
	}
	return nameval + "; " + strings.Join(out[1:], "; ") + "; Path=/"
}
