package main

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// 沙箱里只有 BindPaths 放行的目录可写，且 shared 是可选挂载（可能不存在），
// 所以只能逐个试写，第一个写得进去的就是本版的数据落点。
func dirWritable(dir string) bool {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	probe := filepath.Join(dir, ".rw-probe")
	if err := os.WriteFile(probe, []byte("ok"), 0o644); err != nil {
		return false
	}
	os.Remove(probe)
	return true
}

// reqLog 临时排查用：把每个进入应用的请求（含是否 WS 升级、是否带 Cookie）打到日志，
// 用来确认设备端的注入脚本到底有没有把 WS 送进 /api/p/… 而不是裸路径。
type statusRW struct {
	http.ResponseWriter
	code int
}

func (s *statusRW) WriteHeader(c int) { s.code = c; s.ResponseWriter.WriteHeader(c) }
func (s *statusRW) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if hj, ok := s.ResponseWriter.(http.Hijacker); ok {
		if s.code == 0 {
			s.code = 101
		}
		return hj.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

// rootAwareAuth：-auth=true 时不是无条件全站鉴权。
// 配了根路径目标就整站放行（根部与导航页都交给上游/匿名，方便只填一个根地址的客户端）；
// 根路径为空，就回到以前那种全站鉴权。
func rootAwareAuth(a *authStore, rm *RootMode, h http.Handler) http.Handler {
	if !a.enabled {
		return h
	}
	global := a.Wrap(h)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rm.Get() == "" {
			global.ServeHTTP(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func reqLog(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !(strings.Contains(r.URL.Path, "/api/p/") || strings.HasPrefix(r.URL.Path, "/api/")) {
			h.ServeHTTP(w, r)
			return
		}
		sr := &statusRW{ResponseWriter: w}
		h.ServeHTTP(sr, r)
		code := sr.code
		if code == 0 {
			code = 200
		}
		log.Printf("[nwg] req %s %s -> %d upgrade=%q cookie=%s ua=%q", r.Method, r.URL.RequestURI(), code,
			r.Header.Get("Upgrade"), cookieNames(r.Header.Get("Cookie")), r.Header.Get("User-Agent"))
	})
}

func main() {
	// 监听地址：默认所有网卡；给 127.0.0.1 就只允许本机进程访问，
	// 配合前面的 TLS 反代把后端藏到回环里。
	addr := flag.String("addr", "", "HTTP listen address (default all interfaces), e.g. 127.0.0.1")
	defPort := 21010
	if v := os.Getenv("NWG_HTTP_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			defPort = n
		}
	} else if v := os.Getenv("NWG_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			defPort = n
		}
	}
	port := flag.Int("port", defPort, "HTTP listen port")
	// 需要登录：首启先设置用户名密码，之后所有请求校验 cookie。
	auth := flag.Bool("auth", os.Getenv("NWG_AUTH") != "off" && os.Getenv("NWG_AUTH") != "0", "require login; first run asks to create the admin account")
	wwwDir := flag.String("www", "", "static dir (defaults to $UGAPP_INSTALL_DIR/www)")
	dataDir := flag.String("data", "", "data dir (defaults to $UGAPP_DATA_DIR)")
	insecure := flag.Bool("insecure", os.Getenv("NWG_INSECURE") != "off", "skip TLS verification for LAN devices with self-signed certs")
	// 飞牛统一网关路径前缀（如 /app/naswebgateway）；绿联下留空。
	base := flag.String("base", "", "UI base path prefix (fnOS gateway), e.g. /app/naswebgateway")
	// 飞牛统一网关通过 Unix socket 转发；给了就额外监听这个 socket。
	sock := flag.String("sock", "", "also listen on this unix socket (fnOS gateway app.sock)")
	flag.Parse()

	// 绿联 docker 型 upk：容器启动时补 baseAccessInfo.portInfo（open fixer），
	// 让桌面内嵌窗口知道该连哪个端口。默认关闭，由 compose 用 NWG_UGOS_FIX=1 打开。
	if fixEnabled() {
		applyUGOSFix(*port)
	}

	uiBase = strings.TrimSuffix(*base, "/")
	if uiBase != "" && !strings.HasPrefix(uiBase, "/") {
		uiBase = "/" + uiBase
	}

	// UGOS 把进程 CWD 设成 appdata 目录，所以所有路径都必须从环境变量推导成绝对路径。
	// 注意：unit 里有 TemporaryFileSystem=/:ro，只有 data/cache/log/shared 被 BindPaths
	// 放行，所以数据只能落在 UGAPP_DATA_DIR 之内，不能自选 /volume1 其他目录。
	installDir := os.Getenv("UGAPP_INSTALL_DIR")

	if *dataDir == "" {
		if env := os.Getenv("NWG_DATA"); env != "" {
			*dataDir = env
		}
	}
	if *dataDir == "" {
		// 升级（uginstall -upk）会重建 data 与 cache，登录态/卡片/历史都会丢，
		// 只有 shared 在 unit 里是可选挂载、可能跨版本保留，所以优先落在这里。
		var cands []string
		if sh := os.Getenv("UGAPP_SHARED_DIR"); sh != "" {
			cands = append(cands, filepath.Join(sh, "persist"))
		}
		if d := os.Getenv("UGAPP_DATA_DIR"); d != "" {
			cands = append(cands, d)
		}
		if installDir != "" {
			cands = append(cands, filepath.Join(installDir, "data"))
		} else {
			cands = append(cands, "./data")
		}
		for _, c := range cands {
			if dirWritable(c) {
				*dataDir = c
				break
			}
		}
		if *dataDir == "" {
			*dataDir = cands[0]
		}
		log.Printf("data dir: %s", *dataDir)
	}
	if *wwwDir == "" {
		if env := os.Getenv("NWG_WWW"); env != "" {
			*wwwDir = env
		} else if installDir != "" {
			*wwwDir = filepath.Join(installDir, "www")
		} else {
			*wwwDir = "./rootfs_common/www"
		}
	}
	if err := os.MkdirAll(*dataDir, 0o755); err != nil {
		log.Fatalf("create data dir %s: %v", *dataDir, err)
	}

	// 一次性迁移：如果已经切到 shared/persist（跨升级保留），而里面还是空的，
	// 就把旧版本留在 @appdata 里的卡片、历史、登录态搬过来，免得升级看上去“数据没了”。
	if d := os.Getenv("UGAPP_DATA_DIR"); d != "" && d != *dataDir && dirWritable(*dataDir) {
		for _, name := range []string{"apps.json", "cookies.json", "history.json", "fav.json"} {
			src := filepath.Join(d, name)
			dst := filepath.Join(*dataDir, name)
			if _, err := os.Stat(dst); err == nil {
				continue
			}
			b, err := os.ReadFile(src)
			if err != nil {
				continue
			}
			if err := os.WriteFile(dst, b, 0o644); err != nil {
				log.Printf("migrate %s: %v", name, err)
				continue
			}
			log.Printf("migrated %s from %s", name, d)
		}
	}

	// 首启种子：安装包在程序旁边放一份 apps.json（打包时把用户测试用的导航卡片带进去），
	// data 目录里还没有 cards 时复制过去，装完打开就是现成的一堆站点，不用重新配。
	if _, err := os.Stat(filepath.Join(*dataDir, "apps.json")); err != nil {
		for _, cand := range []string{filepath.Join(installDir, "apps.json"), "./apps.json"} {
			if cand == "" {
				continue
			}
			b, err := os.ReadFile(cand)
			if err != nil {
				continue
			}
			if err := os.WriteFile(filepath.Join(*dataDir, "apps.json"), b, 0o644); err == nil {
				log.Printf("seeded apps.json from %s", cand)
				break
			}
		}
	}

	store := NewStore(*dataDir)
	jar := NewCookieJar(filepath.Join(*dataDir, "cookies.json"))
	proxy := NewPureProxy(jar, *insecure)
	rootMode := NewRootMode(*dataDir, "", true)

	// 账号体系：只由 -auth 控制，和以前一致；根路径只改转发，不改鉴权。
	authSvc := NewAuth(*dataDir, *auth)
	authOn = *auth

	mux := http.NewServeMux()

	// 根路径模式下，登录/初始化页属于上游站点的页面，不能被网关自己的
	// 鉴权路由截胡（否则 /login 会被 302 回 /，上游登录流程永远走不进去）。
	// 导航页守卫：-auth 打开时，/__ui 和它用到的几个 /api 必须登录。
	// 根路径为空时外面还有一层全站鉴权，这里是双保险（已登录就直接过）。
	uiAuth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !*auth || authSvc.authed(r) {
				h(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/") {
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(http.StatusUnauthorized)
				fmt.Fprint(w, `{"ok":false,"error":"auth required"}`)
				return
			}
			http.Redirect(w, r, authPath("/login")+"?next="+queryEscape(r.URL.RequestURI()), http.StatusFound)
		}
	}

	// 根路径模式下上游自己也有 /login、/setup（飞牛、绿联都这样），这些一律
	// 让给上游：否则客户端登录会被网关的初始化页截胡。网关自己的登录页退到
	// /__ui/login、/__ui/setup，只有 /__ui 需要登录时才用得到。
	// 绿联（UGOS）应用：面板每次请求都会带上它自己的 ugreen-proxy-token，
	// 说明面板已经验证过用户，直接当 SSO 放行；绕开面板直连 21010 的请求
	// 没有这个 token，照样 302 到 /login 要密码。登录页仍留在原来的 /login、
	// /setup，和 fpk、端口版保持一致（/api/__nwg/... 下的同名路由作为兼容别名保留）。
	if os.Getenv("UGAPP_INSTALL_DIR") != "" {
		if os.Getenv("NWG_TRUST_COOKIE") == "" {
			os.Setenv("NWG_TRUST_COOKIE", "ugreen-proxy-token")
		}
	}

	authBaseFn = func() string {
		if rootMode.Get() != "" {
			return "/__ui"
		}
		return ""
	}

	proxyIfRoot := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if rt := rootMode.Get(); rt != "" {
				// 前缀应用跳出前缀（未登录跳 /login、/setup 是最常见的两条）：
				// 根目标没有这个页面时还给应用，别让它 404。
				if rootMode.escapePrefix(w, r) {
					return
				}
				serveRootPlain(w, r, rt)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("/setup", proxyIfRoot(authSvc.SetupHandler))
	mux.HandleFunc("/login", proxyIfRoot(authSvc.LoginHandler))
	mux.HandleFunc("/logout", authSvc.LogoutHandler)
	mux.HandleFunc("/__ui/login", authSvc.LoginHandler)
	mux.HandleFunc("/__ui/setup", authSvc.SetupHandler)
	mux.HandleFunc("/__ui/logout", authSvc.LogoutHandler)
	// 绿联面板打开应用时带 onceToken，页面随后请求 /api/ugreen/auth?token=…，
	// 期望应用把 token 换成 ugreen-proxy-token cookie（面板的身份凭证）。
	// 以前这条落到网关的兜底 404，面板拿不到身份，页面就白屏/弹登录。
	mux.HandleFunc("/api/ugreen/auth", func(w http.ResponseWriter, r *http.Request) {
		tok := r.URL.Query().Get("token")
		if tok == "" {
			tok = r.URL.Query().Get("onceToken")
		}
		if tok != "" {
			name := os.Getenv("NWG_TRUST_COOKIE")
			if name == "" {
				name = "ugreen-proxy-token"
			}
			http.SetCookie(w, &http.Cookie{
				Name: name, Value: tok, Path: "/", HttpOnly: true,
				SameSite: http.SameSiteLaxMode, Secure: isHTTPS(r),
			})
			http.Header(w.Header()).Add("Set-Cookie", fmt.Sprintf(
				"%s=%s; Path=/; Max-Age=86400; HttpOnly; Secure; SameSite=None; Partitioned", name, tok))
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		fmt.Fprint(w, `{"ok":true}`)
	})

	// 网关把 proxy_path(/api) 之下的请求转发到这里；/api/__nwg/history 等精确路由
	// 优先于 /api/p/ 前缀，两者不冲突。
	// /__p/ 保留给本机直连调试（不经过网关时用）。
	// UGOS UPK 形态下只有 /api 前缀的请求会被网关转发到后端，/__nwg_escape 这种
	// 裸路径会落到网关静态目录 → 404 ERR_HTTP_RESPONSE_CODE_FAILURE。
	// 所以逃逸页同时挂在 /api/__nwg/escape（前端优先用这条）。
	// 逃逸页两跳：step=1 清 SW/缓存后跳 step=2，step=2 再跳导航页。
	// 以前这里只输出 step=1 的页面，带 step=2 也会被原样返回 step=1 ——
	// 于是 t= 一直变、页面永远停在"正在返回导航…"（根路径模式下回不去 /__ui 就是它）。
	escH := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		home := uiBase + "/?__nwg_home=1"
		if rootMode.Get() != "" {
			home = uiBase + "/__ui"
		}
		if r.URL.Query().Get("step") == "2" {
			fmt.Fprintf(w, escapeHTML2, strconv.Quote(uiBase), strconv.Quote(home))
			return
		}
		fmt.Fprintf(w, escapeHTML, strconv.Quote(uiBase))
	}
	mux.HandleFunc("/api/__nwg/escape", escH)
	mux.HandleFunc(uiBase+"/__nwg_escape", escH)
	// /api/p/ 是按 base64 目标任意转发的入口，未登录的人也能用它当开放代理，
	// 所以和导航页 API 一样必须过鉴权；/__p/ 只留给本机调试（不对外暴露）。
	mux.HandleFunc("/api/p/", uiAuth(proxy.ServeHTTP))
	mux.HandleFunc("/__p/", proxy.ServeHTTP)
	// v2 不再提供 relay（旧版用于本机直连调试），前端未使用。
	mux.HandleFunc("/api/__nwg/root", uiAuth(rootMode.Handler()))
	mux.HandleFunc("/api/__nwg/history", uiAuth(store.HistoryHandler()))
	mux.HandleFunc("/api/__nwg/fav", uiAuth(store.FavHandler()))
	mux.HandleFunc("/api/__nwg/apps", uiAuth(store.AppsHandler()))
	mux.HandleFunc("/api/__nwg/info", infoHandler(*auth))
	// 绿联面板凭证 / token 跳板。
	// /t/<key> 必须免登录：使用者打开它时还停在绿联登录墙外面，没有本应用的会话；
	// key 本身就是口令（首启随机生成，落在 dataDir/ugtoken.key），所以不能外泄。
	// 它只做一次 302，走的是直连端口那条慢链路，几十字节的响应，慢也不影响体验。
	ugtok := NewUGToken(*dataDir, strconv.Itoa(*port), "")
	mux.HandleFunc("/t/", ugtok.RedirectHandler)
	mux.HandleFunc("/api/__nwg/t/", ugtok.RedirectHandler)
	mux.HandleFunc("/__ui/ugcred", uiAuth(ugtok.CredHandler))
	if uiBase != "" {
		mux.HandleFunc(uiBase+"/__ui/ugcred", uiAuth(ugtok.CredHandler))
	}
	// 页面侧的诊断回传：只落日志，不做任何其他用途（排障期临时接口）。
	mux.HandleFunc("/api/__nwg/err", jsErrHandler)
	mux.HandleFunc("/api/__nwg/health", healthHandler)
	// 被代理页面的注入脚本走外部 URL：页面里只有一个 <script src>，
	// 不会有内联源码被页面模板当成正文渲染出来。
	mux.HandleFunc("/api/__nwg/inject.js", injectHandler)
	mux.HandleFunc("/api/__nwg/paneshim.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(paneShimJS()))
	})
	// 客户端报错回传：被代理的页面里出错时，前端把 message+stack POST 回来，
	// 日志里就能看到，避免只能靠“白屏”猜。
	// WS 探测：只用来判断"当前部署链路是否转发 WebSocket 升级"。
	// 客户端连上就说明升级成功（随后服务端立即关闭），失败则浏览器直接 close。
	mux.HandleFunc("/api/__nwg/wsprobe", func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(strings.ToLower(r.Header.Get("Upgrade")), "websocket") {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte("no upgrade"))
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		key := r.Header.Get("Sec-WebSocket-Key")
		h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		acc := base64.StdEncoding.EncodeToString(h[:])
		conn, bw, err := hj.Hijack()
		if err != nil {
			return
		}
		bw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + acc + "\r\n\r\n")
		bw.Flush()
		time.Sleep(300 * time.Millisecond)
		conn.Close()
	})
	mux.HandleFunc("/api/__nwg/clientlog", func(w http.ResponseWriter, r *http.Request) {
		// GET 也收：页面侧 XHR 可能被 CSP/钩子拦掉，用 <img> 打点最稳，这条是排查用的旁路。
		if r.Method == http.MethodGet {
			log.Printf("[nwg] client(get): q=%s p=%s ua=%q", r.URL.RawQuery, r.URL.Query().Get("p"), r.Header.Get("User-Agent"))
			w.WriteHeader(http.StatusNoContent)
			return
		}
		b, _ := io.ReadAll(io.LimitReader(r.Body, 8192))
		log.Printf("[nwg] client: %s", string(b))
		w.WriteHeader(http.StatusNoContent)
	})

	fs := http.FileServer(http.Dir(*wwwDir))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 跳板也认 /?__t=<key>：前置反代按路径过滤时，根路径通常是放行的。
		if k := r.URL.Query().Get("__t"); k != "" {
			ugtok.redirect(w, r, k)
			return
		}
		// 绿联模式：外网从直连入口（受运营商限速的那条）进来时，先换一个 token
		// 302 到绿联应用域，拿到 cookie 再回来走根目标。只对页面级导航生效，
		// 避免把 /api/… 这类请求也跳走。
		// 刚从绿联落地页回到 /：把 /t/?to= 记下的目标路径接上去
		if r.Method == http.MethodGet && r.URL.Path == "/" && hasUGCookie(r) {
			if to := TakeTo(r); to != "" {
				http.Redirect(w, r, to, http.StatusFound)
				return
			}
		}
		if rootMode.UG() && !hasUGCookie(r) && r.Method == http.MethodGet &&
			strings.Contains(r.Header.Get("Accept"), "text/html") && !isOwnPath(r.URL.Path) {
			if ugtok.Jump(w, r) {
				return
			}
		}
		// 导航页入口：根路径模式开启后首页已经被目标占用，改目标地址只能走 /__ui。
		if r.URL.Path == "/__ui" || r.URL.Path == "/__ui/" {
			if rootMode.UI() {
				uiAuth(func(w http.ResponseWriter, r *http.Request) {
					if !writeIndex(w, *wwwDir) {
						http.NotFound(w, r)
					}
				})(w, r)
				return
			}
			http.NotFound(w, r)
			return
		}
		// 单目标模式：除了自家静态文件，其余一律原样转给固定目标。
		// 根模式下连 /login、/setup 这类自家路由也必须让给上游，
		// 否则上游的登录流程永远进不去（自家 /login 会 302 回 /）。
		// 但有一条例外：已经明确带着"前缀应用归属"线索的请求（?__nwg=<seg>
		// 或 Referer 指向 /api/p/<seg>/）绝不能被根目标截胡。否则 SW 没认领到
		// 归属时的裸路径（上游登录 302 后的干净地址、ttyd 的 ws 裸地址）会被喂给
		// 根目标，表现就是"打开 A 应用却弹回根站点的登录页"。
		if rt := rootMode.Get(); rt != "" && r.URL.Path != "/api/__nwg/root" && !isStaticFile(*wwwDir, r.URL.Path) && !ownedByPrefix(r) {
			// 前缀应用把地址清成 "/" 之后又跳到裸路径（典型是未登录跳 /login）：
			// 根目标没有这个页面时还给应用，不要让它变成 404。
			if rootMode.escapePrefix(w, r) {
				return
			}
			serveRootPlain(w, r, rt)
			return
		}
		// WebSocket 升级请求：SW 拦不到 ws://，会以裸路径落到这里，
		// 交给代理按"最近一次上游"接回去（飞牛的实时状态就靠这条连接）。
		if proxy.ServeFallback(w, r) {
			return
		}
		if serveUI(w, r, *wwwDir) {
			return
		}
		// 桌面入口会在应用地址后面追加自己的路径段（绿联 …/app/<name>/desktop/?os=ugospro，
		// 飞牛同类）。这类路径不对应任何静态文件，按 SPA 兜底回首页，避免 404。
		// 到这里说明这条路径既不是我们的静态文件，也不是首页：可能是上游页面自己
		// 发的绝对路径请求（SW 漏接）。有 nwg_up 就按原路径转给那台上游。
		// 首页永远发我们自己的（独立部署时 uiBase 为空，serveUI 不管这块）。
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			if writeIndex(w, *wwwDir) {
				return
			}
		}
		// 自家静态资源优先：boot.html、sw.js、css/js 都是本应用自己的文件。
		// 之前这里先交给 ServeFallbackAny，导致刷新 iframe 时 /boot.html 被当成
		// 上游页面的绝对路径、按 nwg_up 转给了上游，上游没有这个路径就回自己的
		// 404（"not found on this server"）。
		if isStaticFile(*wwwDir, r.URL.Path) {
			fs.ServeHTTP(w, r)
			return
		}
		if proxy.ServeFallbackAny(w, r) {
			return
		}
		if !looksLikeAsset(r.URL.Path) && !isStaticFile(*wwwDir, r.URL.Path) && writeIndex(w, *wwwDir) {
			return
		}
		fs.ServeHTTP(w, r)
	}))

	srv := &http.Server{
		Addr:              fmt.Sprintf("%s:%d", *addr, *port),
		Handler:           reqLog(escapeFirst(rootAwareAuth(authSvc, rootMode, nestedInject(stripBase(mux))), rootMode)),
		ReadHeaderTimeout: 15 * time.Second,
	}
	log.Printf("nas-web-gateway %s:%d data=%s www=%s insecure=%v base=%q sock=%q auth=%v root=%q rootui=%v",
		*addr, *port, *dataDir, *wwwDir, *insecure, uiBase, *sock, *auth, rootMode.Get(), rootMode.UI())
	if *sock != "" {
		_ = os.Remove(*sock)
		ul, err := net.Listen("unix", *sock)
		if err != nil {
			log.Fatal(err)
		}
		_ = os.Chmod(*sock, 0o666)
		log.Printf("unix socket listening: %s", *sock)
		go func() {
			if err := srv.Serve(ul); err != nil && err != http.ErrServerClosed {
				log.Printf("unix serve: %v", err)
			}
		}()
	}
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}

// authOn 由 main 启动时按 -auth 赋值，供 /api/__nwg/inject.js 直接下发鉴权开关（页面内探测不可靠）。
var authOn bool

func injectHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	p := r.URL.Query().Get("p")
	o := r.URL.Query().Get("o")
	if p == "" {
		http.Error(w, "missing p", http.StatusBadRequest)
		return
	}
	// rc=1 由服务端改写 HTML 时按文档特征判定（见 spaShell），页面侧不再猜。
	// cookie nwg_rc 留给单站点手动覆盖：0 关、1 开。
	rc := r.URL.Query().Get("rc") == "1" || rcForcedeOn(o)
	if ck, err := r.Cookie("nwg_rc"); err == nil {
		if ck.Value == "0" {
			rc = false
		} else if ck.Value == "1" {
			rc = true
		}
	}
	w.Write([]byte(injectJS(p, o, r.URL.Query().Get("d"), r.URL.Query().Get("ua"),
		r.URL.Query().Get("m"), r.URL.Query().Get("c") == "1", authOn, rc)))
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write([]byte(`{"ok":true}`))
}

// jsErrHandler 接页面侧抛上来的诊断信息，只写日志。
// 手机 WebView 里没有开发者工具，出问题只能靠这一条回传判断是
// "脚本没跑" / "跑一半崩了" / "画布不可用" 哪一种。
func jsErrHandler(w http.ResponseWriter, r *http.Request) {
	body := r.URL.Query().Get("m")
	if r.Method == http.MethodPost {
		b, _ := io.ReadAll(io.LimitReader(r.Body, 2048))
		if len(b) > 0 {
			body = string(b)
		}
	}
	if body != "" {
		if len(body) > 900 {
			body = body[:900]
		}
		log.Printf("[nwg] js %s", body)
	}
	w.WriteHeader(http.StatusNoContent)
}

// lanIP 返回本机第一个私网 IPv4（跳过回环）。客户端拿它拼局域网地址：
// 绿联桌面里点应用给的是包装地址，里面常带 ugapp.link:端口 或 127.0.0.1:端口，
// 而 127.0.0.1 在手机/别的机器上指的是它自己。
func lanIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.IsLoopback() {
			continue
		}
		v4 := ipn.IP.To4()
		if v4 == nil {
			continue
		}
		if v4[0] == 192 && v4[1] == 168 || v4[0] == 10 || (v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31) {
			return v4.String()
		}
	}
	return ""
}

// infoHandler 带鉴权开关：前端据此决定是否显示「退出登录」。
func infoHandler(authOn bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		fmt.Fprintf(w, `{"ok":true,"host":%q,"prefix":%q,"lanip":%q,"auth":%t}`, r.Host, "/gw", lanIP(), authOn)
	}
}

// cookieNames 只打印 cookie 名，不打印值（排查登录态用）。
func cookieNames(c string) string {
	if c == "" {
		return "-"
	}
	var names []string
	for _, part := range strings.Split(c, ";") {
		if kv := strings.SplitN(strings.TrimSpace(part), "=", 2); len(kv) == 2 && kv[0] != "" {
			names = append(names, kv[0])
		}
	}
	return strings.Join(names, ",")
}

func escapeFirst(next http.Handler, rm *RootMode) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/__nwg_escape") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			// 回导航页的目标：根路径模式下 "/" 已经被根目标占用，必须显式回 /__ui，
			// 否则悬浮条的 ⌂ 会把用户送回根站点的首页（而不是网关导航页）。
			home := uiBase + "/?__nwg_home=1"
			if rm != nil && rm.Get() != "" {
				home = uiBase + "/__ui"
			}
			if r.URL.Query().Get("step") == "2" {
				fmt.Fprintf(w, escapeHTML2, strconv.Quote(uiBase), strconv.Quote(home))
			} else {
				fmt.Fprintf(w, escapeHTML, strconv.Quote(uiBase))
			}
			return
		}
		next.ServeHTTP(w, r)
	})
}

const escapeHTML = `<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>返回导航</title></head>
<body style="font-family:system-ui;padding:18px;color:#333">
<p>正在返回导航…</p>
<script>var BASE=%s;</script>
<script>
(function(){
var u=location.href.split("?")[0];
(async function(){
 try{var rs=await navigator.serviceWorker.getRegistrations();
  for(var i=0;i<rs.length;i++){try{await rs[i].unregister();}catch(e){}}}catch(e){}
 try{var cs=await caches.keys();
  for(var j=0;j<cs.length;j++){try{await caches.delete(cs[j]);}catch(e){}}}catch(e){}
 try{if(indexedDB.databases){var dbs=await indexedDB.databases();
  dbs.forEach(function(d){try{if(d.name&&d.name.indexOf("nwg")===0){indexedDB.deleteDatabase(d.name);}}catch(e){}});}}catch(e){}
 location.replace(u+"?step=2&t="+Date.now());
})();
})();
</script></body></html>`

const escapeHTML2 = `<!doctype html><html><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>返回导航</title></head>
<body style="font-family:system-ui;padding:18px;color:#333">
<p>正在返回导航…</p>
<p><a id="lk" href="#" style="color:#0a84ff">点这里返回导航</a></p>
<script>var BASE=%s,HOME=%s;</script>
<script>
(function(){
function go(){location.replace(HOME+(HOME.indexOf("?")>=0?"&":"?")+"t="+Date.now());}
try{document.getElementById("lk").onclick=function(e){e.preventDefault();go();};}catch(e){}
setTimeout(go,80);
})();
</script></body></html>`

// ownedByPrefix 判断这条请求是否明确属于某个 /api/p/<seg>/ 前缀应用。
// 只看两类"确定性线索"：地址栏上的 ?__nwg=<seg>（boot.html 打开应用时会带），
// 以及 Referer 指向前缀/带 __nwg 的页面。根路径模式下这类请求必须交回前缀代理，
// 不能让根目标顶替（否则上游登录 302 的干净地址、ttyd 的裸 ws 都会跑错站点）。
func ownedByPrefix(r *http.Request) bool {
	if r == nil {
		return false
	}
	if v := r.URL.Query().Get("__nwg"); v != "" {
		return true
	}
	return segFromReferer(r) != ""
}

// isOwnPath 标出网关自己的页面与接口：这些路径在绿联模式下也必须留在本机，
// 否则连设置页、跳板、静态资源都会被 302 到绿联应用域去。
func isOwnPath(p string) bool {
	switch {
	case p == "/sw.js", p == "/favicon.ico", p == "/__ui", p == "/login":
		return true
	}
	for _, pre := range []string{"/__ui/", "/api/", "/t/", "/js/", "/css/", "/img/", "/assets/"} {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}
