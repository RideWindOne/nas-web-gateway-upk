package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// PureProxy v2：只做透明转发。
//
//	/api/p/<b64url(origin)>/<rest>  →  <origin>/<rest>
//
// 不重写 HTML、不注入 base、不拦自引用，页面以为自己在 origin 根路径下运行；
// Service Worker 把"干净路径"的请求送到这里，由本层 1:1 交给上游。
// 另外兜住 WebSocket：SW 拦不到 ws://（浏览器不把 WS 交给 fetch），
// 这类请求以裸路径打到网关根，用最近一次代理响应种下的 nwg_up cookie 接回来。
type PureProxy struct {
	rp  *httputil.ReverseProxy
	jar *CookieJar
}

type pureTargetKey struct{}

// redirectRT 在服务端把同源 3xx 跟完，再把最终响应交给浏览器。
//
// 为什么必须跟：Service Worker 的 fetch 只转发它自己那一次请求，上游 302/307
// 跳到的路径（绿联 / → /desktop/?os=ugospro）会由浏览器重新发起，而这条新请求
// 没有"属于哪个上游"的上下文，落回网关根 → 变成我们自己的首页（就是"套娃"）。
// 跟完之后浏览器只看到 200，什么都不用重发。每一跳的 Set-Cookie 都收进 jar，
// 跨源的 Location 不跟，交回前端。
type redirectRT struct {
	base http.RoundTripper
	jar  *CookieJar
}

func isRedirectCode(c int) bool {
	switch c {
	case 301, 302, 303, 307, 308:
		return true
	}
	return false
}

func (t *redirectRT) RoundTrip(req *http.Request) (*http.Response, error) {
	var resp *http.Response
	var err error
	// 协议自动切换：上游只认 https（或只认 http）时，seg 里写的却是另一种，
	// 表现就是连接被拒 / 400 / "拒绝了我们的连接"。以前这层重试做在 Service Worker，
	// 现在统一放在这里：SW 只拼前缀、原样返回，不重试、不读响应体。
	triedAlt := false
	altScheme := ""
	// POST/PUT 换协议重试必须能重放请求体：先缓冲到内存（上限 2 MB），
	// 否则「上游 http 而 seg 写成 https」时登录接口只能 502。
	var bodyBuf []byte
	if req.Body != nil && req.Body != http.NoBody && req.ContentLength >= 0 && req.ContentLength <= 2<<20 {
		if b, rerr := io.ReadAll(io.LimitReader(req.Body, 2<<20)); rerr == nil {
			bodyBuf = b
			_ = req.Body.Close()
			req.Body = io.NopCloser(bytes.NewReader(b))
			req.ContentLength = int64(len(b))
			req.Header.Set("Content-Length", strconv.Itoa(len(b)))
		}
	}
	for hop := 0; hop < 6; hop++ {
		if v, ok := schemeFix.Load(req.URL.Host); ok {
			if sch, _ := v.(string); sch != "" && req.URL.Scheme != sch {
				u := *req.URL
				u.Scheme = sch
				req = req.Clone(req.Context())
				req.URL = &u
				req.Host = u.Host
			}
		}
		if c := t.jar.Get(cookieKey(req.URL.Host)); c != "" {
			req.Header.Set("Cookie", c)
		}
		resp, err = t.base.RoundTrip(req)
		// 区分「传输层失败」和「上游自己回了 400/502」：只有前者说明协议/端口不对、
		// 值得换 scheme 再试；后者是上游真实答复（飞牛 5666 对空 body 就回 400），
		// 拿它去试 https 只会得到 "first record does not look like a TLS handshake"。
		transportErr := err != nil
		statusHint := resp != nil && (resp.StatusCode == http.StatusBadRequest ||
			resp.StatusCode == http.StatusBadGateway) &&
			(req.Method == http.MethodGet || req.Method == http.MethodHead)
		if (transportErr || statusHint) && !triedAlt && (bodyBuf != nil || req.Method == http.MethodGet || req.Method == http.MethodHead) {
			triedAlt = true
			if resp != nil {
				_ = resp.Body.Close()
			}
			alt := *req.URL
			if alt.Scheme == "https" {
				alt.Scheme = "http"
			} else {
				alt.Scheme = "https"
			}
			next := req.Clone(req.Context())
			next.URL = &alt
			next.Host = alt.Host
			if bodyBuf != nil {
				next.Body = io.NopCloser(bytes.NewReader(bodyBuf))
				next.ContentLength = int64(len(bodyBuf))
				next.GetBody = func() (io.ReadCloser, error) {
					return io.NopCloser(bytes.NewReader(bodyBuf)), nil
				}
			}
			req = next
			altScheme = alt.Scheme
			continue
		}
		if err != nil {
			return nil, err
		}
		if altScheme != "" && resp != nil && resp.StatusCode < 400 {
			schemeFix.Store(req.URL.Host, altScheme)
		}
		if sc := resp.Header.Values("Set-Cookie"); len(sc) > 0 {
			t.jar.Set(cookieKey(req.URL.Host), sc)
			resp.Header.Del("Set-Cookie")
		}
		if !isRedirectCode(resp.StatusCode) {
			return resp, nil
		}
		loc := resp.Header.Get("Location")
		if loc == "" {
			return resp, nil
		}
		u, perr := req.URL.Parse(loc)
		if perr != nil {
			return resp, nil
		}
		// 同 endpoint 的跳转不在这里跟：那是"站点入口 → 具体页"（绿联 / → /desktop/），
		// 跟了会让页面里的相对路径按旧根解析而全 404，交给 X-NWG-Redirect 处理。
		// 这里只跟同主机名、端口/协议变了的跳转（172.30.2.231 → 172.30.2.231:9999），
		// 否则 Location 指到裸内网地址，浏览器直接跳出代理、SW 里还会拿到
		// status 0 的 opaque-redirect 而报 RangeError。
		if !strings.EqualFold(u.Hostname(), req.URL.Hostname()) || strings.EqualFold(u.Host, req.URL.Host) {
			return resp, nil
		}
		_ = resp.Body.Close()
		next := req.Clone(req.Context())
		next.URL = u
		next.Host = u.Host
		next.Header = req.Header.Clone()
		next.Body = req.Body
		// 「同一台机器换端口」的跳转（典型：飞牛 80 端口把自己 302 到 http://ip:5666）
		// 本质是网关在发现真实端口，不是网站的语义跳转，必须保留原方法和 body；
		// 否则登录 POST 会被按浏览器规则降级成 GET、body 丢掉，上游直接回 400。
		portChanged := u.Port() != req.URL.Port()
		if !(portChanged && bodyBuf != nil) &&
			(resp.StatusCode == 303 || ((resp.StatusCode == 301 || resp.StatusCode == 302) && req.Method == http.MethodPost)) {
			next.Method = http.MethodGet
			next.Body = nil
			next.Header.Del("Content-Type")
			next.Header.Del("Content-Length")
		} else if bodyBuf != nil {
			next.Body = io.NopCloser(bytes.NewReader(bodyBuf))
			next.ContentLength = int64(len(bodyBuf))
			next.Header.Set("Content-Length", strconv.Itoa(len(bodyBuf)))
		}
		req = next
	}
	return resp, nil
}

type pureSegKey struct{}
type pureDeskKey struct{}
type purePassKey struct{}

// pureDocKey 标记"这条响应是一份 HTML 文档"。只有文档才需要读写响应体
// （补根路径、注入脚本）。XHR / JSON / 图片一律不碰 body —— 之前没有这个
// 区分，PHP 默认把 JSON 标成 text/html，于是脚本被插进 JSON 里
// （Unraid 的 checkPlugin 直接 parse 失败），而且"读一半别关一半"会让
// ReverseProxy 报 read on closed response body → 502。
type pureDocKey struct{}

// pureTopKey 标记"这是顶层文档导航"（地址栏/整页跳转，不是 iframe 里的帧）。
// 顶层页面没有外面的壳，所以要连运行期脚本一起注入（浮动工具条、地址归一），
// iframe 里则维持只有 shim 的老行为，避免父页面收不到 postMessage。
type pureTopKey struct{}
type pureBaseKey struct{}
type pureRootKey struct{}
type pureDirKey struct{}
type pureOriginKey struct{}

// 上游的"请使用 PC 浏览器"提示是页面自己读 navigator.userAgent 判的，只改
// 服务端请求头 UA 对它无效；客户端改 navigator 又会被页面 CSP 拦。
// compatPath 是绿联桌面 <head> 里引的那个"浏览器版本拦截"脚本。它会读
// navigator.userAgent 判断是否手机端，然后跳 check-mobile.html 显示
// "请使用电脑访问"。客户端改 navigator 会被页面 CSP 拦，所以在代理层直接
// 把这份脚本换成空实现：只保留 ban / blockMobile 两个空函数，页面照常往下跑。
//
// 只在"访问电脑版"时替换，移动端模式仍走上游原逻辑。
const compatPath = "browser-compatible/browser-compatible.js"

const compatStubJS = `window.browserCompatible={ban:function(){},blockMobile:function(){}};`

const upCookie = "nwg_up"

// appCookie 记住"最近打开的文档属于哪个应用"。
// nwg_up 会被任何子请求覆盖（一个页面几十条资源，谁最后返回就是谁），
// 多应用来回切时它就指向最后活动的上游，裸路径回接会认错应用。
const appCookie = "nwg_app"

// schemeFix 记住「这个主机真正能用的协议」。上游只认 http 而地址写成 https 时，
// GET 会靠下面的自动切换救回来，但 POST/PUT 不能重放请求体、没法重试，
// 于是登录接口（POST /app/ticket）直接 502，表现就是“密码对了又弹回登录页”。
// 所以把切换成功的结果记住，后续所有方法直接按正确协议发。
var schemeFix sync.Map

func NewPureProxy(jar *CookieJar, insecure bool) *PureProxy {
	base := NewProxy(jar, insecure) // 复用同一套 Transport（TLS 跳过校验、长连接）
	p := &PureProxy{jar: jar}

	rp := &httputil.ReverseProxy{
		Director: func(r *http.Request) {
			// 浏览器看到的 Host 先存下来：r.Host 马上就要被换成真上游，
			// 之后改写 Location 时要靠它判断"这条地址是不是指向网关自己"。
			r.Header.Set("X-NWG-Site", r.Host)
			// ModifyResponse 里拿到的是「上游请求」对象，cookie 和 query 都已经被
			// 改写/剥离，zoomFor(resp.Request) 永远返回 1 —— 之前页面一直以
			// device-width 下发、再由客户端事后补救，才表现为「先 100% 再跳 ½」的闪。
			// 所以在 Director 这一步（客户端请求还完整）就把比例和布局宽算好，塞进
			// 请求头带着走，改写在 ModifyResponse 里直接取用。
			{
				ck, _ := r.Cookie("nwg_z")
				cz := ""
				if ck != nil {
					cz = ck.Value
				}
				swc, _ := r.Cookie("nwg_sw")
				csw := ""
				if swc != nil {
					csw = swc.Value
				}
				log.Printf("[nwg] dr %s zck=%q sw=%q q=%q", r.URL.Path, cz, csw, r.URL.Query().Get("__nwgz"))
				z := zoomFor(r)
				r.Header.Set("X-NWG-VPZ", strconv.FormatFloat(z, 'f', 4, 64))
				r.Header.Set("X-NWG-VPW", strconv.Itoa(zoomWidthFor(r)))
			}
			// 先记下"浏览器到网关这一段是不是 https"，后面 r.URL 会被改成上游地址，
			// 再想判断就晚了。cookie 的 Secure / Partitioned 只能按这个值决定。
			secureConn := isSecureRequest(r)
			rootMode := r.Header.Get("X-Nwg-Root-Mode") == "1"
			r.Header.Del("X-Nwg-Root-Mode")
			raw := strings.TrimPrefix(r.URL.Path, "/api/p/")
			seg, rest := raw, ""
			if i := strings.Index(raw, "/"); i >= 0 {
				seg, rest = raw[:i], raw[i+1:]
			}
			// 嵌套 /api/p/ 前缀以最内层为准（LuCI 的 TTYD iframe 被改写成
			// /api/p/<7681>/，外层又套了页面自己的前缀，留外层会打到页面本身上 404）。
			for strings.HasPrefix(rest, "api/p/") {
				inner := strings.TrimPrefix(rest, "api/p/")
				nxt, after := inner, ""
				if i := strings.Index(inner, "/"); i >= 0 {
					nxt, after = inner[:i], inner[i+1:]
				}
				if _, e2 := decodeOrigin(nxt); e2 != nil {
					break
				}
				seg, rest = nxt, after
			}
			origin, err := decodeOrigin(seg)
			if err != nil {
				return
			}
			origin = fixLoopbackOrigin(r, origin)
			u, err := url.Parse(origin)
			if err != nil {
				return
			}
			r.URL.Scheme = u.Scheme
			r.URL.Host = u.Host
			r.URL.Path = "/" + rest
			r.URL.RawPath = ""
			if u.Path != "" && u.Path != "/" {
				r.URL.Path = strings.TrimSuffix(u.Path, "/") + r.URL.Path
			}
			r.Host = u.Host
			// 浏览器给我们的 Origin/Referer 指向网关自己（如 http://172.30.2.246:18092），
			// 而上游看到的 Host 已经被换成它自己。ws-scrcpy、Lucky、飞牛这类面板会做
			// Origin==Host 的同源校验，不改写的话每个 POST（包括 /api/auth/login）
			// 都会被 403 "cross-origin request rejected"，前端就显示成"密码错误"。
			fixForwardSiteHeaders(r, u, u.Host)
			r.Header.Set("X-Forwarded-Host", r.Host)
			r.Header.Set("X-Forwarded-Proto", u.Scheme)
			// 绝不把浏览器自己的 Accept-Encoding 透给上游。上游一旦按 br/deflate 压了，
			// 我们这边只认 gzip，最后又要把 Content-Encoding 剥掉发给浏览器 ——
			// 压缩字节配明文声明，整页就是乱码（Lucky / EasyNVR 那种）。
			// 统一要求明文，本地局域网多传的那点字节无所谓。
			r.Header.Del("Accept-Encoding")
			r.Header.Set("Accept-Encoding", "identity")
			if ip := r.RemoteAddr; ip != "" {
				if prev := r.Header.Get("X-Forwarded-For"); prev != "" {
					r.Header.Set("X-Forwarded-For", prev+", "+ip)
				} else {
					r.Header.Set("X-Forwarded-For", ip)
				}
			}
			// UA 由前端决定：seg 带 "d|" 就是电脑版，浏览器侧 nwg_ua 传
			// native / desktop / mobile。这里必须尊重开关，不再无条件钉死桌面 UA。
			segUA := uaModeFromSeg(seg)
			if segUA == "" {
				segUA = uaMode(r)
			}
			desk := segUA == uaDesktop
			applyUA(r.Header, segUA)
			if jarCookie := p.jar.Get(cookieKey(u.Host)); jarCookie != "" {
				r.Header.Set("Cookie", mergeCookie(r.Header.Get("Cookie"), jarCookie))
			}
			// 非安全上下文（内网 http 直连）浏览器不注册 SW，前端会退回
			// /api/p/<seg>/ 前缀地址。这时必须像 0174 那套一样，把 HTML 里的
			// 绝对/相对路径补上前缀、把同源 3xx 改写成带前缀的 Location，
			// 否则页面里的 /cgi、/webGui、./static 全都会打到网关根 → 404 白屏。
			// SW 接管后（带 X-NWG-Pass）走干净路径，保持原样不改写。
			pass := r.Header.Get("X-NWG-Pass") != "" || rootMode
			baseDir := "/"
			if rest != "" {
				if strings.HasSuffix(rest, "/") {
					baseDir = rest
				} else if i := strings.LastIndex(rest, "/"); i >= 0 {
					baseDir = rest[:i+1]
				}
			}
			ctx := context.WithValue(r.Context(), pureTargetKey{}, u.Host)
			ctx = context.WithValue(ctx, pureRootKey{}, rootMode)
			ctx = context.WithValue(ctx, pureSegKey{}, seg)
			ctx = context.WithValue(ctx, pureDeskKey{}, desk)
			ctx = context.WithValue(ctx, purePassKey{}, pass)
			ctx = context.WithValue(ctx, secureCtxKey{}, secureConn)
			// 判定"这是不是一份文档"：SW 转发的请求由 X-NWG-Dest 明确告知
			// （fetch() 会让浏览器把 Sec-Fetch-Dest 重写成 empty，不能直接用）；
			// 非 SW 的前缀模式退回 Sec-Fetch-Dest / X-Requested-With。
			dest := r.Header.Get("X-NWG-Dest")
			if dest == "" {
				dest = r.Header.Get("Sec-Fetch-Dest")
			}
			isDoc := false
			switch dest {
			case "document", "iframe", "frame":
				isDoc = true
			case "":
				isDoc = r.Header.Get("X-Requested-With") != "XMLHttpRequest"
			}
			ctx = context.WithValue(ctx, pureDocKey{}, isDoc)
			ctx = context.WithValue(ctx, pureTopKey{}, dest == "document")
			// 前缀模式下的"对外前缀"必须带上应用挂载点（飞牛是 /app/naswebgateway）。
			// 少了它，改写的 Location 和 <base href> 都会落到网关根 → 404。
			if rootMode {
				ctx = context.WithValue(ctx, pureBaseKey{}, "")
			} else {
				ctx = context.WithValue(ctx, pureBaseKey{}, withBase("/api/p/"+seg))
			}
			ctx = context.WithValue(ctx, pureDirKey{}, baseDir)
			ctx = context.WithValue(ctx, pureOriginKey{}, origin)
			*r = *r.WithContext(ctx)
		},
		ModifyResponse: func(resp *http.Response) error {
			host, _ := resp.Request.Context().Value(pureTargetKey{}).(string)
			seg, _ := resp.Request.Context().Value(pureSegKey{}).(string)
			desk, _ := resp.Request.Context().Value(pureDeskKey{}).(bool)
			uaHere := uaMode(resp.Request)
			if desk {
				uaHere = uaDesktop
			}
			pass, _ := resp.Request.Context().Value(purePassKey{}).(bool)
			isDoc, _ := resp.Request.Context().Value(pureDocKey{}).(bool)
			isTop, _ := resp.Request.Context().Value(pureTopKey{}).(bool)
			base, _ := resp.Request.Context().Value(pureBaseKey{}).(string)
			rootMode, _ := resp.Request.Context().Value(pureRootKey{}).(bool)
			dir, _ := resp.Request.Context().Value(pureDirKey{}).(string)
			origin, _ := resp.Request.Context().Value(pureOriginKey{}).(string)
			// 电脑版模式：把"请使用电脑访问"的拦截脚本换成空实现
			if desk && resp.StatusCode < 300 && resp.Request.URL != nil &&
				strings.HasSuffix(resp.Request.URL.Path, compatPath) {
				_ = resp.Body.Close()
				nb := []byte(compatStubJS)
				resp.Body = io.NopCloser(bytes.NewReader(nb))
				resp.ContentLength = int64(len(nb))
				resp.Header.Set("Content-Length", strconv.Itoa(len(nb)))
				resp.Header.Set("Content-Type", "application/javascript; charset=utf-8")
				resp.Header.Del("Content-Encoding")
			}
			// 这些头会把上游的安全策略强套到网关域名上：X-Frame-Options: DENY
			// 会让任何 iframe 直接拒绝渲染（ONVIF 就是典型的空白+禁止图标），
			// CSP 会拦掉注入脚本与跨端口资源，HSTS 会污染网关自己的 https。
			for _, h := range []string{"X-Frame-Options", "Frame-Options",
				"Content-Security-Policy", "Content-Security-Policy-Report-Only",
				"Strict-Transport-Security", "Public-Key-Pins", "X-Content-Type-Options"} {
				resp.Header.Del(h)
			}
			if host != "" && len(resp.Header.Values("Set-Cookie")) > 0 {
				p.jar.Set(cookieKey(host), resp.Header.Values("Set-Cookie"))
			}
			// 上游下发的 Set-Cookie 原样转给浏览器是不行的：绿联桌面把应用套在
			// app-xxx.ugapp.link 的跨站 iframe 里，浏览器按第三方 cookie 规则丢弃它们
			// （Unraid 提示"请启用 cookie"、Lucky 登录后又弹回登录页都是这个原因）。
			// 统一改写成去 Domain、Path=/、SameSite=None; Secure，跨站时再加 Partitioned。
			if scs := resp.Header.Values("Set-Cookie"); len(scs) > 0 {
				tp := thirdPartyRequest(resp.Request)
				sec := true
				resp.Header.Del("Set-Cookie")
				for _, sc := range scs {
					if v := rewriteSetCookie(sc, tp && sec, sec); v != "" {
						resp.Header.Add("Set-Cookie", v)
					}
				}
			}
			// 记住"这个浏览器最近在代理哪个上游"，给裸路径/WebSocket 兜底用。
			// 注意：这里只当"最后手段"。谁抢到这个 cookie 并不重要，
			// 裸路径请求优先按 Referer 里的 __nwg 认领归属（见 segFromReferer），
			// 所以不能用"导航才写"这种判定——飞牛的实时 WS 正是靠这条 cookie。
			if seg != "" && resp.Header.Get("Location") == "" {
				// 存"已修正后的上游"：目标原本是回环（QWRT 的 ttyd）时，若把
				// <127.0.0.1> 这条写进 cookie，后面所有 ws/裸路径兜底都会先拿到它，
				// 再靠遍历多值 cookie 才找得回真上游；直接写修正后的地址更省事。
				segOut := base64.RawURLEncoding.EncodeToString([]byte(origin))
				if thirdPartyRequest(resp.Request) {
					resp.Header.Add("Set-Cookie", upCookie+"="+segOut+"; Path=/; Max-Age=1800; Secure; SameSite=None; Partitioned")
				} else {
					resp.Header.Add("Set-Cookie", upCookie+"="+segOut+"; Path=/; Max-Age=1800; SameSite=Lax")
				}
			}
			// 文档级归属：只在"这一条响应本身就是页面"时写，子请求不覆盖。
			if seg != "" && resp.Header.Get("Location") == "" && isDoc {
				segApp := base64.RawURLEncoding.EncodeToString([]byte(origin))
				if thirdPartyRequest(resp.Request) {
					resp.Header.Add("Set-Cookie", appCookie+"="+segApp+"; Path=/; Max-Age=1800; Secure; SameSite=None; Partitioned")
				} else {
					resp.Header.Add("Set-Cookie", appCookie+"="+segApp+"; Path=/; Max-Age=1800; SameSite=Lax")
				}
			}
			// 同源 3xx 不在这里跟：跟完页面的地址仍是 "/"，上游那些相对路径
			// （绿联桌面 "./static/..."）就会按根解析而全部打错位置（白屏）。
			// SW 干净模式：改成 200 + X-NWG-Redirect，由 SW 回一条"干净地址"的 302。
			// 前缀模式（无 SW，内网 http 直连）：直接把 Location 改写成带前缀的地址，
			// 浏览器跟着跳，地址栏与前缀一致，刷新天然正确（= 0174 的行为）。
			if isRedirectCode(resp.StatusCode) && resp.Request.URL != nil && !rootMode {
				if loc := resp.Header.Get("Location"); loc != "" {
					if lu, err := url.Parse(loc); err == nil {
						abs := lu
						if !lu.IsAbs() {
							abs = resp.Request.URL.ResolveReference(lu)
						}
						if strings.EqualFold(abs.Host, resp.Request.URL.Host) {
							pth := abs.Path
							if pth == "" {
								pth = "/"
							}
							if abs.RawQuery != "" {
								pth += "?" + abs.RawQuery
							}
							if !pass && base != "" {
								// 前缀模式：保持 302，只把 Location 补上前缀。
								if strings.HasPrefix(pth, "/") {
									resp.Header.Set("Location", base+pth)
								}
							} else {
								resp.Header.Set("X-NWG-Redirect", pth)
								resp.Header.Del("Location")
								_ = resp.Body.Close()
								resp.Body = http.NoBody
								resp.StatusCode = http.StatusOK
								resp.ContentLength = 0
								resp.Header.Set("Content-Length", "0")
								resp.Header.Del("Content-Type")
								return nil
							}
						}
					}
				}
			}
			// 上游把"自己"写成网关地址时，主机必须换回发起方那台。
			// 绿联点 SuperEditor 就是这样：/ugreen/v1/desktop/redirect 返回
			// https://网关:10004，原样交给浏览器就是跳出网关、落到网关域名的
			// 10004 上（实测解析到 172.30.2.2，connection refused）。
			// 规则和 app.js 一致：主机取发起方；端口/协议看上游有没有换端口——
			// 没换端口就整体用发起方（飞牛 http:5666），换了端口就保留上游写的
			// （SuperEditor 的 10004 只认 https）。
			if loc := resp.Header.Get("Location"); loc != "" && resp.Request.URL != nil {
				if lu, err := url.Parse(loc); err == nil && lu.IsAbs() && lu.Host != "" {
					// 浏览器看到的 Host 就是 X-Forwarded-Host（上游请求里的 Host
					// 已被换成真上游地址，不能拿来比）。
					gwHost := resp.Request.Header.Get("X-NWG-Site")
					if gwHost == "" {
						gwHost = resp.Request.Host
					}
					gwName, gwPort := gwHost, ""
					if h, p, e := net.SplitHostPort(gwHost); e == nil {
						gwName, gwPort = h, p
					}
					if strings.EqualFold(lu.Hostname(), gwName) {
						base := resp.Request.URL
						samePort := lu.Port() == "" || lu.Port() == gwPort
						tgt := &url.URL{Path: lu.Path, RawQuery: lu.RawQuery}
						if samePort {
							tgt.Scheme, tgt.Host = base.Scheme, base.Host
						} else {
							tgt.Scheme, tgt.Host = lu.Scheme, base.Hostname()+":"+lu.Port()
						}
						if tgt.Path == "" {
							tgt.Path = "/"
						}
						// 交给 boot.html：它等 SW 接管、把这条地址绑定给这个 frame，
						// 再整页跳到干净路径。直接给 /api/p/<seg>/ 的话，页面第一帧
						// 就停在带前缀的地址上，绝对路径的 /assets/… 会被 SW 按
						// "最近上游"错配（绿联点 SuperEditor 出来就是无样式的裸 HTML）。
						seg2 := base64.RawURLEncoding.EncodeToString([]byte(tgt.Scheme + "://" + tgt.Host))
						pth := tgt.Path
						if tgt.RawQuery != "" {
							pth += "?" + tgt.RawQuery
						}
						nl := withBase("/boot.html") + "?seg=" + seg2 + "&path=" + url.QueryEscape(pth)
						resp.Header.Set("Location", nl)
					}
				}
			}
			// 换协议/换端口的绝对 Location（飞牛桌面点 ONVIF：http://…:18880 跳
			// https://…:18880）以前是原样交给浏览器的，结果手机在外网根本到不了
			// 172.30.x.x，新标签就是一张空白页。统一封回代理路径，继续经网关访问。
			if loc := resp.Header.Get("Location"); loc != "" && resp.Request.URL != nil {
				if lu, err := url.Parse(loc); err == nil && lu.IsAbs() &&
					!(strings.EqualFold(lu.Host, resp.Request.URL.Host) &&
						strings.EqualFold(lu.Scheme, resp.Request.URL.Scheme)) &&
					!strings.EqualFold(lu.Host, resp.Request.Host) &&
					lu.Host != "" && !strings.HasPrefix(loc, uiBase+"/") {
					seg2 := base64.RawURLEncoding.EncodeToString([]byte(lu.Scheme + "://" + lu.Host))
					pth2 := lu.Path
					if pth2 == "" {
						pth2 = "/"
					}
					nl := strings.TrimSuffix(withBase("/api/p/"+seg2), "/") + pth2
					if lu.RawQuery != "" {
						nl += "?" + lu.RawQuery
					}
					resp.Header.Set("Location", nl)
				}
			}
			// 跨源 3xx 仍把绝对 Location 改回同源相对路径，避免直连客户端够不着的内网机器。
			if loc := resp.Header.Get("Location"); loc != "" && resp.Request.URL != nil {
				if lu, err := url.Parse(loc); err == nil && lu.IsAbs() &&
					strings.EqualFold(lu.Host, resp.Request.URL.Host) &&
					strings.EqualFold(lu.Scheme, resp.Request.URL.Scheme) {
					out := lu.Path
					if out == "" {
						out = "/"
					}
					if lu.RawQuery != "" {
						out += "?" + lu.RawQuery
					}
					if lu.Fragment != "" {
						out += "#" + lu.Fragment
					}
					resp.Header.Set("Location", out)
				}
			}
			// 前缀模式（没有 SW 接管）还要把 HTML 里的路径补前缀：
			// 页面地址是 /api/p/<seg>/xxx，页面里的 /cgi/…、/webGui/…、./static/…
			// 如果不补，浏览器会按网关根解析 → 一律 404 → 白屏。
			// SW 干净模式（pass）不改写正文，但要把根绝对路径补上挂载前缀，
			// 否则 href="/webGui/…" 会跑出 SW scope 落到 nginx 上 404。
			if isDoc && resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusNotModified && resp.Request.URL != nil &&
				strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/html") {
				body, rerr := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				// 读完一定要把 body 还回去，否则 ReverseProxy 随后会去读一个已经
				// 关闭的 body（日志：read on closed response body），连接被 abort，
				// 外层代理只能合成 500 —— Unraid 登录成功那条 302（Content-Type
				// 是 text/html 但 body 长度为 0）就卡在这个空分支上：既不读失败、
				// 也进不了 len(body)>0，body 永远停在已关闭状态。
				if rerr != nil || len(body) == 0 || isRedirectCode(resp.StatusCode) {
					resp.Body = io.NopCloser(bytes.NewReader(body))
					resp.ContentLength = int64(len(body))
					resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
				} else {
					enc := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
					if enc == "gzip" {
						if zr, zerr := gzip.NewReader(bytes.NewReader(body)); zerr == nil {
							if dec, derr := io.ReadAll(zr); derr == nil {
								body = dec
							}
							_ = zr.Close()
						}
					}
					{
						if rootMode {
							// 单目标模式：路径本来就是对的，保持上游原样。
						} else if pass {
							// SW 干净路径：地址本身正确，只需两件事——
							// 1) 根绝对路径补上挂载前缀（否则 href="/webGui/…" 跑出 SW scope）；
							// 2) 插一段“新窗口”shim：target=_blank / window.open 出来的
							//    地址首帧不受 SW 控制，必须走 boot.html 中转，否则终端这类
							//    入口会直接落到网关根上 404。旧版整包 inject.tpl.js 会走
							//    postMessage 依赖父页面，父页面没接住就“点了没反应”，
							//    所以这里只用 shim 这一条自洽的路径。
							if isTop {
								body = injectPaneShim(injectRuntimeOnly(body, base, uiBase, origin, dir, uaHere), seg)
							} else {
								body = injectPaneShim(rebaseAbsPaths(body, uiBase), seg)
							}
						} else {
							body = rewriteHTML(body, base, dir, origin, uaHere)
						}
						vz, vw := 1.0, 0
						if v := resp.Request.Header.Get("X-NWG-VPZ"); v != "" {
							if f, e := strconv.ParseFloat(v, 64); e == nil {
								vz = f
							}
						}
						if v := resp.Request.Header.Get("X-NWG-VPW"); v != "" {
							if n, e := strconv.Atoi(v); e == nil {
								vw = n
							}
						}
						body = applyViewport(body, vz, vw)
						resp.Header.Set("Content-Length", strconv.Itoa(len(body)))
						resp.Header.Del("Content-Encoding")
						resp.Body = io.NopCloser(bytes.NewReader(body))
					}
				}
			}
			return nil
		},
		Transport: &redirectRT{base: base.tr, jar: jar},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			log.Printf("[v2] proxy %s -> %v", r.URL.Path, err)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("上游不可达：" + err.Error()))
		},
	}
	p.rp = rp
	return p
}

func (p *PureProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/__p/") {
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/api/p/" + strings.TrimPrefix(r.URL.Path, "/__p/")
		p.rp.ServeHTTP(w, r2)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/p/") {
		http.NotFound(w, r)
		return
	}
	// 上游自己的 Service Worker 一律不给：浏览器把 /api/p/<seg>/sw.js 注册成
	// scope=/api/p/<seg>/ 的第二个 SW，之后这个前缀下的请求先被它接管，
	// 而它是按上游自己的根路径写的，必然错位（Lucky、绿联都注册过）。
	// 归属只能有一套逻辑，所以这条路直接拒绝，让浏览器注册失败、回落到本网关的 SW。
	if strings.EqualFold(r.Header.Get("Service-Worker"), "script") {
		http.NotFound(w, r)
		return
	}
	p.rp.ServeHTTP(w, r)
}

// ServeRoot 单目标根路径模式：把当前请求伪装成"该唯一目标的 /api/p/<seg>/"，
// 但对外前缀为空，HTML 与 Location 都不补前缀，客户端只看到干净的 /。
func (p *PureProxy) ServeRoot(w http.ResponseWriter, r *http.Request, origin string) {
	seg := base64.RawURLEncoding.EncodeToString([]byte(origin))
	r2 := r.Clone(r.Context())
	r2.Header = r.Header.Clone()
	r2.URL.Path = "/api/p/" + seg + "/" + strings.TrimPrefix(r.URL.Path, "/")
	r2.Header.Set("X-Nwg-Root-Mode", "1")
	p.ServeHTTP(w, r2)
}

// ServeFallback 兜住 Service Worker 拦不到的请求（主要是 WebSocket 升级）：
// 路径已经是上游自己的真实路径（/websocket、/api/...），只缺"发给哪台"，
// 从前一次代理响应种下的 nwg_up cookie 里取。
// ServeFallbackAny 兜住"裸路径"的一切漏网请求：SW 没拿到（客户端未受控、SW 重启丢映射、
// 预加载绕过、上游用绝对路径的静态资源与接口）时，请求会直接打到网关根。
// segFromReferer 从 Referer 里认出这台页面属于哪个上游：
// 干净路径模式下页面地址是 /desktop/?…&__nwg=<seg>，前缀模式下是 /api/p/<seg>/…。
// 裸路径请求自己不携带归属，而 Referer 一定带着发起页面的那份——
// 这比"最近一次上游"的 cookie 准得多：同时开着绿联和 Lucky 时，
// 绿联文件管理器的 /filemgr/… 不会再被当成 Lucky 的路径（拿到它的 404 页）。
func segFromReferer(r *http.Request) string {
	if r == nil {
		return ""
	}
	ref := r.Header.Get("Referer")
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if v := u.Query().Get("__nwg"); v != "" {
		return v
	}
	if pth := u.Path; strings.HasPrefix(pth, "/api/p/") {
		rest := strings.TrimPrefix(pth, "/api/p/")
		if i := strings.Index(rest, "/"); i > 0 {
			rest = rest[:i]
		}
		return rest
	}
	return ""
}

// ownerOf：裸路径请求的归属，Referer 优先，其次才是"最近一次上游"的 cookie。
func ownerOf(r *http.Request) string {
	if seg := segFromReferer(r); seg != "" {
		return seg
	}
	if ck, err := r.Cookie(upCookie); err == nil {
		return ck.Value
	}
	return ""
}

// 只要本浏览器种过 nwg_up（前一次代理响应），就按原路径转给那台上游，
// 而不是回我们自己的 404 或首页——否则表现出来就是"绿联桌面白屏"。

// unwrapDesktopPath 去掉绿联桌面包装段（ugreen/v1/desktop/redirect/...）。
// 包装段会留在被代理应用的 location.pathname 里，应用按 pathname 拼出来的
// WS 地址就变成 .../redirect/ws，上游（ttyd 等）认不出这个路径，握手直接 404。
func unwrapDesktopPath(p string) string {
	p = strings.TrimPrefix(p, "/")
	for strings.HasPrefix(p, redirectWrapper) {
		p = strings.TrimPrefix(p, redirectWrapper)
		p = strings.TrimPrefix(p, "/")
	}
	if p == "" {
		return "/"
	}
	return "/" + p
}

func (p *PureProxy) ServeFallbackAny(w http.ResponseWriter, r *http.Request) bool {
	owner := ownerOf(r)
	if owner == "" {
		return false
	}
	rest := unwrapDesktopPath(r.URL.Path)
	if rest == "/" {
		return false // 首页归本应用，绝不转给上游
	}
	for _, pre := range []string{"/css/", "/js/", "/sw.js", "/boot.html", "/favicon.ico"} {
		if strings.HasPrefix(rest, pre) {
			return false
		}
	}
	r2 := r.Clone(r.Context())
	if strings.HasPrefix(rest, "/api/p/") {
		// 路径里已经带了自己的代理前缀，只是前面多套了一层桌面包装段，
		// 再补一次 /api/p/<owner> 就成了双层前缀，上游只会回 404。
		r2.URL.Path = rest
	} else {
		r2.URL.Path = "/api/p/" + owner + rest
	}
	p.rp.ServeHTTP(w, r2)
	return true
}

func (p *PureProxy) ServeFallback(w http.ResponseWriter, r *http.Request) bool {
	if !strings.Contains(strings.ToLower(r.Header.Get("Upgrade")), "websocket") {
		return false
	}
	owner := ownerOf(r)
	if owner == "" {
		return false
	}
	// 根路径 "/" 上的 WS 只有带上游应用特征（?action=…）才转发给上游：
	// 被代理的 SPA（ws-scrcpy-web 等）在洁净路径下用 location.pathname 拼
	// ws://gateway/?action=xxx；而飞牛桌面/网关自身也会在 "/" 附近开 WS，
	// 一律放行会被误送回上游，表现为桌面应用全部 404。这里只放行带 action 的。
	rest := unwrapDesktopPath(r.URL.Path)
	if rest == "/" && r.URL.Query().Get("action") == "" {
		return false // 归本应用/桌面自己处理
	}
	for _, pre := range []string{"/css/", "/js/", "/sw.js", "/boot.html", "/favicon.ico"} {
		if strings.HasPrefix(rest, pre) {
			return false
		}
	}
	r2 := r.Clone(r.Context())
	if strings.HasPrefix(rest, "/api/p/") {
		r2.URL.Path = rest
	} else {
		r2.URL.Path = "/api/p/" + owner + rest
	}
	p.rp.ServeHTTP(w, r2)
	return true
}
