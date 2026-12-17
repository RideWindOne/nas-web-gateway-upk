package main

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/base64"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var nwgVpProbe = []byte("") // 采样探针已移除（排查结束）

var (
	reBase     = regexp.MustCompile(`(?i)<base[^>]*>`)
	reHead     = regexp.MustCompile(`(?i)<head[^>]*>`)
	reViewport = regexp.MustCompile(`(?i)<meta[^>]+name\s*=\s*["']viewport["']`)
	reAttr     = regexp.MustCompile(`(?i)(href|src|action|background|poster|data-src)\s*=\s*(["'])/([^/"'])`)
	reAttrRoot = regexp.MustCompile(`(?i)(href|src|action)\s*=\s*(["'])/(["'])`)
	reCSSURL   = regexp.MustCompile(`(?i)url\(\s*(["']?)/([^/"'])`)
	// 以 "../" 开头的相对引用（很多老式设备 Web（IPC、老路由器）大量这么写）。
	// 文档会被加上 <base href="前缀+目录">，此时 "../x" 会跨出前缀解析成
	// /api/p/x 而 404；必须按“上游文档目录”先算成根路径再补前缀。
	reAttrDot = regexp.MustCompile(`(?i)(href|src|action|background|poster|data-src)\s*=\s*(["'])((?:\.\./)+)([^"']*)`)
	reCSSDot  = regexp.MustCompile(`(?i)url\(\s*(["']?)((?:\.\./)+)([^"')]*)`)
	// 导航字面量：location.replace('/x')、location.assign("/x")、location.href='/x'。
	// 页面把跳转写死在函数里，<base> 和链接改写都覆盖不到；带挂载前缀部署
	// （飞牛 /app/naswebgateway）时不补前缀，一句 location.replace('/Main/Browse?dir=/mnt')
	// 就会解析到站点根，落到 nginx 自己的兜底 404。
	reNavLit = regexp.MustCompile(`(?i)(location\s*\.\s*(?:replace|assign)\s*\(\s*|location\s*\.\s*href\s*=\s*)(["'])(/(?:[^/"'][^"']*)?)(["'])`)
	// 正文里 URL 编码过的代理前缀（%2Fapi%2Fp%2F<seg>%2F，大小写混排也算）。
	reEncPrefix = regexp.MustCompile(`(?i)%2Fapi%2Fp%2F[A-Za-z0-9_-]+(?:%2F)?`)
)

// rewriteHTML 做三件事，页面结构与正文都不动：
//  1. 注入 <base href="前缀/">，让相对路径自动落到代理下
//  2. 把根绝对路径（/cgi-bin/xxx 这类）补上代理前缀
//  3. 注入运行期路径拦截脚本，兜住 JS 里拼出来的根绝对路径
//
// bindScript 让被代理的页面在装载后告诉 Service Worker "这个标签属于哪个上游"。
// SW 收到后按 clientId 记住，之后页面跳到干净的 /login 这类根路径时，
// 也能凭 clientId 把请求转回正确的上游。
//
// 顺带清掉地址上的 ?__nwg=<seg> 标记（该标记只是给 SW 认路用的，留在地址栏很难看）。
//
// 注意：这里刻意不再把带前缀的路径（/api/p/<seg>/xxx）换成干净路径（/xxx）。
// 有些被代理的应用（ttyd 终端）在脚本加载时按 location.pathname 一次性拼定
// WebSocket 地址，页面一旦被换到 "/"，它算出的 ws 就是 /ws（丢掉上游前缀），
// 地址之后再变也不会重算，连接就会永久 1006 重连。前缀页保持前缀，路径与真实
// 请求始终一致；SPA 的前端路由由 app.js 侧的“干净模式”单独处理。
func bindScript(prefix string) string {
	return `(function(){try{if(!navigator.serviceWorker)return;var P="` + prefix + `";` +
		`var go=function(){var c=navigator.serviceWorker.controller;if(!c)return;` +
		`try{c.postMessage({__nwg:"bind",prefix:P});}catch(e){}` +
		`var q=location.search;if(q.indexOf("__nwg=")>=0){` +
		`var qs=q.replace(/[?&]__nwg=[^&]*/,"").replace(/^&/,"?");` +
		`try{history.replaceState(null,"",location.pathname+qs+location.hash);}catch(e){}}};` +
		`if(navigator.serviceWorker.controller){go();}` +
		`else{navigator.serviceWorker.ready.then(go).catch(function(){});}` +
		`navigator.serviceWorker.addEventListener("controllerchange",go);` +
		`}catch(e){}})();`
}

// injectJS 生成注入脚本的完整源码，由 /api/__nwg/inject.js 单独下发。
//
//go:embed assets/inject.tpl.js
var injectTpl string

// injectJS 由 /api/__nwg/inject.js 下发：单一模板 + 占位符替换，不再定点插补丁。
// 地址规则只在模板的 resolve() 里定义一次，出口只在 INSTALLERS 表里安装一次。
// spaShell 判断这份上游 HTML 是不是“客户端路由的 SPA 外壳”，作为路由补偿的通用判据。
// 不用端口/主机白名单：那是设备指纹，换一台机器、换个端口就失效，也不通用。
// 判据三项，全部来自文档本身：
//  1. 有模块脚本 <script type="module">：只有现代打包产物（Vite/webpack5+）才会这么写；
//  2. 要么带 modulepreload，要么带挂载点 id="app"/id="root"，要么正文很薄（外壳页）；
//  3. 页面不是由服务端直出的整页（那种路由在服务端，前端不读 pathname）。
//
// 经典后台（Unraid / QWRT LuCI / ttyd 这类）没有模块脚本，一律不动。
func spaShell(body []byte) bool {
	if len(body) == 0 || len(body) > 80*1024 {
		return false
	}
	low := bytes.ToLower(body)
	if !bytes.Contains(low, []byte(`type="module"`)) {
		return false
	}
	if bytes.Contains(low, []byte("modulepreload")) ||
		bytes.Contains(low, []byte(`id="app"`)) ||
		bytes.Contains(low, []byte(`id="root"`)) {
		return true
	}
	return len(body) < 30*1024
}

// rcForcedeOn 用 env NWG_RC_HOSTS 强制给某些上游开启路由补偿（应急手段，不是主判据）。
func rcForcedeOn(origin string) bool {
	list := strings.TrimSpace(os.Getenv("NWG_RC_HOSTS"))
	if list == "" || strings.EqualFold(list, "off") {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	for _, s := range strings.Split(list, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if s == u.Host || s == u.Hostname() {
			return true
		}
	}
	return false
}

func injectJS(prefix, origin, baseDir, uaMode string, mount string, clean bool, auth bool, rc bool) string {
	if uaMode != uaDesktop && uaMode != uaMobile {
		uaMode = uaNative
	}
	if baseDir == "" {
		baseDir = "/"
	}
	cleanFlag := "0"
	if clean {
		cleanFlag = "1"
	}
	code := injectTpl
	code = strings.ReplaceAll(code, "__NWG_VER__", injectVer())
	code = strings.ReplaceAll(code, "__NWG_PREFIX__", prefix)
	code = strings.ReplaceAll(code, "__NWG_ORIGIN__", origin)
	code = strings.ReplaceAll(code, "__NWG_UA_MODE__", uaMode)
	code = strings.ReplaceAll(code, "__NWG_BASE__", baseDir)
	code = strings.ReplaceAll(code, "__NWG_MOUNT__", mount)
	code = strings.ReplaceAll(code, "__NWG_CLEAN__", cleanFlag)
	authFlag := "0"
	if auth {
		authFlag = "1"
	}
	code = strings.ReplaceAll(code, "__NWG_AUTH__", authFlag)
	rcFlag := "0"
	if rc && !strings.EqualFold(strings.TrimSpace(os.Getenv("NWG_RC_HOSTS")), "off") {
		rcFlag = "1"
	}
	code = strings.ReplaceAll(code, "__NWG_RC__", rcFlag)
	if clean {
		// 干净路径下页面地址本来就是上游真实路径，不需要"从代理前缀跳到干净地址"，
		// bindScript 那句 location.replace 反而会把页面跳出 SW scope。
		return code
	}
	return code + "\n" + bindScript(prefix)
}

// 没有 viewport 的页面（光猫、老路由器这类固定宽度后台）在手机上会走 Safari 的
// "整页缩小"：布局按 980/1280 排，整页等比缩小到屏宽，于是 1:1 的悬浮条也跟着变
// 成指甲盖大小。给这类页面补个 device-width 的 viewport，页面 1:1 渲染，
// 需要缩小时交给工具条里的缩放按钮（缩放只作用在 body 上，条子尺寸不受影响）。

// reVpTag / reVpContent 用于把 viewport meta 的 initial-scale 改写成用户当前缩放。
// 必须在这里改、而不是在页面脚本里改：绿联/安卓 WebView 在首帧布局之后就不再认
// viewport meta 的变更（实测 doc 仍是 device-width），只有下发 HTML 时写死才生效。
var reVpTag = regexp.MustCompile(`(?i)<meta[^>]*name\s*=\s*["']viewport["'][^>]*>`)
var reVpContent = regexp.MustCompile(`(?i)content\s*=\s*["'][^"']*["']`)

var zmemMu sync.Mutex
var zmemMap = map[string]struct {
	Z float64
	W int
	T time.Time
}{}

func segKey(r *http.Request) string {
	p := r.URL.Path
	for _, mark := range []string{"/api/p/", "/p/"} {
		if i := strings.Index(p, mark); i >= 0 {
			rest := p[i+len(mark):]
			if j := strings.IndexByte(rest, '/'); j >= 0 {
				return rest[:j]
			}
			return rest
		}
	}
	return r.Host
}

func zoomWOf(r *http.Request) int {
	if q := r.URL.Query().Get("__nwgw"); q != "" {
		if v, err := strconv.Atoi(q); err == nil && v >= 200 && v <= 3000 {
			return v
		}
	}
	return 0
}

// zoomFor：带 __nwgz 就以它为准并记在服务端；不带参（SPA 吃了 query、后续刷新）
// 就沿用上次记下的值，避免“闪一下又弹回 100%”。
func zoomFor(r *http.Request) float64 {
	k := segKey(r)
	w := zoomWOf(r)
	if q := r.URL.Query().Get("__nwgz"); q != "" {
		if v, err := strconv.ParseFloat(q, 64); err == nil && v >= 0.2 && v <= 1.5 {
			zmemMu.Lock()
			w2 := w
			if w2 == 0 {
				if old, ok := zmemMap[k]; ok {
					w2 = old.W
				}
			}
			zmemMap[k] = struct {
				Z float64
				W int
				T time.Time
			}{v, w2, time.Now()}
			zmemMu.Unlock()
			return v
		}
	}
	zmemMu.Lock()
	ent, ok := zmemMap[k]
	zmemMu.Unlock()
	if ok && time.Since(ent.T) < 12*time.Hour {
		return ent.Z
	}
	return zoomOf(r)
}

func zoomWidthFor(r *http.Request) int {
	k := segKey(r)
	if w := zoomWOf(r); w > 0 {
		return w
	}
	// 没有 __nwgw 时（从桌面新开标签、SPA 吃掉了 query）：用客户端写下的屏幕宽
	// 折算布局宽 = 屏幕宽 / 比例。必须在下发 HTML 时就算出来写进 meta ——
	// 这个 WebView 在首帧之后不再认 viewport 的变更，晚写一律无效。
	if c, err := r.Cookie("nwg_sw"); err == nil {
		if v, e2 := strconv.Atoi(c.Value); e2 == nil && v >= 200 && v <= 900 {
			if z := zoomFor(r); z > 0.2 && z < 0.98 {
				w := int(float64(v)/z + 0.5)
				if w >= 200 && w <= 3000 {
					return w
				}
			}
		}
	}
	zmemMu.Lock()
	ent, ok := zmemMap[k]
	zmemMu.Unlock()
	if ok && time.Since(ent.T) < 12*time.Hour {
		return ent.W
	}
	return 0
}

// zoomOf 读客户端写入的缩放 cookie。返回 1 表示“不缩放”。
func zoomOf(r *http.Request) float64 {
	if r == nil {
		return 1
	}
	// 优先 URL 参数：安卓 WebView 经常把 cookie 关掉（CookieManager 默认关闭或
	// 只接受会话 cookie），只靠 cookie 会“写了也读不到”，页面就永远不缩放。
	raw := r.URL.Query().Get("__nwgz")
	if raw == "" {
		if c, err := r.Cookie("nwg_z"); err == nil && c != nil {
			raw = c.Value
		}
	}
	if raw == "" {
		return 1
	}
	z, err := strconv.ParseFloat(raw, 64)
	if err != nil || z < 0.2 || z > 1.5 {
		return 1
	}
	return z
}

// applyViewport：有布局宽度时写 width=<w>,initial-scale=1（绿联的 WebView 不认
// initial-scale<1，会把布局放大到 1:1 变“2 倍”）；没有 w 时退回纯 initial-scale。
func applyViewport(body []byte, z float64, w int) []byte {
	probe := nwgVpProbe
	log.Printf("[nwg] vp z=%.3f w=%d len=%d", z, w, len(body))
	// 实验：viewporz 交给客户端用 CSS transform 做（原生 WebView 会在 load 后
	// 强制按 device-width 重排，meta 层面赢不了）。这里只保留采样探针，不改 meta。
	if false {
		if loc := reHead.FindIndex(body); loc != nil {
			o := make([]byte, 0, len(body)+len(probe))
			o = append(o, body[:loc[1]]...)
			o = append(o, probe...)
			o = append(o, body[loc[1]:]...)
			return o
		}
		return body
	}
	if w < 200 && (z < 0.2 || z > 1.5) {
		return body
	}
	content := "width=device-width,initial-scale=" + strconv.FormatFloat(z, 'f', 2, 64) + ",viewport-fit=cover"
	if w >= 200 {
		content = "width=" + strconv.Itoa(w) + ",viewport-fit=cover"
	}
	// 关键：页面自带的 viewport 可能不止一个，只要有一个带 initial-scale=1 留在后面，
	// 浏览器就会按“布局宽 = w、比例 = 1”渲染——表现为内容放大一倍只露左半边，
	// 工具条按 2 倍补偿也跟着变大。所以这里把所有自带的 viewport 全删掉，
	// 只在原位置放我们自己那一个（带 data-nwg 标记，前端守护认它）。
	tags := reVpTag.FindAllIndex(body, -1)
	built := []byte(`<meta name="viewport" data-nwg="1" content="` + content + `">`)
	if len(tags) == 0 {
		if loc := reHead.FindIndex(body); loc != nil {
			body2 := make([]byte, 0, len(body)+len(probe))
			body2 = append(body2, body[:loc[1]]...)
			body2 = append(body2, probe...)
			body2 = append(body2, body[loc[1]:]...)
			return body2
		}
		return body
	}
	// 首帧采样：把 0/50/150/400/900/1800/3000ms 时的 innerWidth 与
	// visualViewport.scale 报回服务端，用来判断「是首帧就错」还是「首帧对、随后被改掉」。
	var out []byte
	prev := 0
	for _, t := range tags {
		out = append(out, body[prev:t[0]]...)
		prev = t[1]
	}
	out = append(out, body[prev:]...)
	// 采样显示：0~150ms 页面先按 Android 默认 980 视口排版，读到这条 meta 后才跳到 ½。
	// 把 meta 提到 <head> 的第一行（原来它可能在 head 末尾、排在 CSS/JS 后面），
	// 让它尽早被解析，把这段错误排版的窗口压到看不见。
	ins := append(append([]byte{}, built...), probe...)
	if loc := reHead.FindIndex(out); loc != nil {
		o2 := make([]byte, 0, len(out)+len(ins))
		o2 = append(o2, out[:loc[1]]...)
		o2 = append(o2, ins...)
		o2 = append(o2, out[loc[1]:]...)
		return o2
	}
	return append(ins, out...)
}

func viewportMeta(body []byte) []byte {
	if reViewport.Match(body) {
		return nil
	}
	return []byte(`<meta name="viewport" content="width=device-width,initial-scale=1,viewport-fit=cover">`)
}

// injectCleanHTML 用于 SW 干净路径模式（页面地址 = 上游真实路径）。
//
// 它只做两件事，刻意不做 <base>：
//  1. 把根绝对路径补上挂载前缀，让 href="/webGui/…" 这类不跑出 SW scope；
//  2. 注入运行期脚本。这一步是必需的：没有它，飞牛/绿联桌面里
//     window.open('/app/terminal')、target=_blank 链接全都走原生行为，
//     要么在同一个标签里被顶掉，要么打到上游的 /app/… 上得到 404。
func injectCleanHTML(body []byte, mount, baseDir, origin, uaMode string) []byte {
	body = rebaseAbsPaths(body, mount)
	if uaMode != uaDesktop && uaMode != uaMobile {
		uaMode = uaNative
	}
	inj := []byte(`<script src="` + withBase("/api/__nwg/inject.js") + `?p=` + url.QueryEscape(mount) +
		`&m=` + url.QueryEscape(mount) + `&c=1` + `&ua=` + uaMode +
		`&o=` + url.QueryEscape(origin) + `&d=` + url.QueryEscape(baseDir) + `&v=` + injectVer() + `"></script>`)
	if vm := viewportMeta(body); vm != nil {
		inj = append(append([]byte{}, vm...), inj...)
	}
	if loc := reHead.FindIndex(body); loc != nil {
		out := make([]byte, 0, len(body)+len(inj))
		out = append(out, body[:loc[1]]...)
		out = append(out, inj...)
		out = append(out, body[loc[1]:]...)
		return out
	}
	return append(inj, body...)
}

func rewriteHTML(body []byte, prefix, baseDir, origin, uaMode string) []byte {
	body = reBase.ReplaceAll(body, nil)
	body = reAttr.ReplaceAll(body, []byte("${1}=${2}"+prefix+"/${3}"))
	body = reAttrRoot.ReplaceAll(body, []byte("${1}=${2}"+prefix+"/${3}"))
	body = reCSSURL.ReplaceAll(body, []byte("url(${1}"+prefix+"/${2}"))
	// "../" 必须放在最后：它的输出本身就带前缀，若先跑，后面那条
	// “/xxx 补前缀”的规则会把前缀再加一遍，变成 /api/p/<seg>/api/p/<seg>/xxx。
	body = reAttrDot.ReplaceAllFunc(body, func(m []byte) []byte {
		sub := reAttrDot.FindSubmatch(m)
		if len(sub) < 5 {
			return m
		}
		return []byte(string(sub[1]) + "=" + string(sub[2]) + prefix + collapseDotDot(baseDir, string(sub[3]), string(sub[4])))
	})
	body = reCSSDot.ReplaceAllFunc(body, func(m []byte) []byte {
		sub := reCSSDot.FindSubmatch(m)
		if len(sub) < 4 {
			return m
		}
		return []byte("url(" + string(sub[1]) + prefix + collapseDotDot(baseDir, string(sub[2]), string(sub[3])))
	})

	body = reNavLit.ReplaceAllFunc(body, func(m []byte) []byte {
		sub := reNavLit.FindSubmatch(m)
		if len(sub) < 4 {
			return m
		}
		val := string(sub[3])
		if !strings.HasPrefix(val, "/") || strings.HasPrefix(val, "//") {
			return m
		}
		if strings.HasPrefix(val, prefix) || strings.HasPrefix(val, "/api/p/") || strings.HasPrefix(val, "/api/__nwg/") {
			return m
		}
		return []byte(string(sub[1]) + string(sub[2]) + prefix + val + string(sub[4]))
	})

	// base 必须指向“文档所在目录”而不是上游根：
	// 飞牛 /p、/login 这类根路径应用目录就是 "/"，两者等价；
	// 但 /app/EasyTier-Web/ 这种子目录应用用 ./assets/index.js 相对引用，
	// 指到根会解析成 /assets/index.js → 404 → 白屏（标题照旧正确）。
	baseHref := prefix + "/"
	if baseDir != "" && baseDir != "/" {
		baseHref += strings.TrimPrefix(baseDir, "/")
	}

	if uaMode != uaDesktop && uaMode != uaMobile {
		uaMode = uaNative
	}
	// 只用外部脚本：内联 <script> 的源码在某些页面（Unraid 这类把
	// 头部内容当文本渲染的模板）会被当成正文显示出来，页面上就会冒出一大段代码。
	// 现在页面里只有一个 src，脚本体由 /api/__nwg/inject.js 单独下发。
	rcQS := ""
	if spaShell(body) {
		rcQS = "&rc=1"
	}
	inj := []byte(`<base href="` + baseHref + `">` +
		`<script src="` + withBase("/api/__nwg/inject.js") + `?p=` + url.QueryEscape(prefix) + `&ua=` + uaMode +
		`&m=` + url.QueryEscape(uiBase) + `&c=0` + rcQS +
		`&o=` + url.QueryEscape(origin) + `&d=` + url.QueryEscape(baseDir) + `&v=` + injectVer() + `"></script>`)
	// 先清洗上游正文里的前缀字面量，再插注入脚本：注入脚本自己的 src/base
	// 里本来就带着前缀，顺序反了会把它们也抹成 "/"，整页资源全 404。
	body = stripPrefixInBody(body, prefix)
	if vm := viewportMeta(body); vm != nil {
		inj = append(append([]byte{}, vm...), inj...)
	}
	if loc := reHead.FindIndex(body); loc != nil {
		out := make([]byte, 0, len(body)+len(inj))
		out = append(out, body[:loc[1]]...)
		out = append(out, inj...)
		out = append(out, body[loc[1]:]...)
		return out
	}
	return append(inj, body...)
}

// stripPrefixInBody 把正文里“写死”的代理前缀抹掉。
//
// 为什么必须做：飞牛这类 SPA 会把 redirect_uri（有时还有其它回跳参数）**预先生成**
// 写进 HTML / 内嵌 JSON，而不是运行时读 location.search。我们注入脚本能清洗
// location.search，却管不到正文里的字面量，于是登出/超时后它照着
// /api/p/<seg>/ 跳回来 → 前端路由匹配不上 → 它自己的 404 页（"飞牛打不开"）。
// 这里同时处理三种写法：裸路径、URL 编码（%2Fapi%2Fp%2F...）、斜杠再编码。
func stripPrefixInBody(body []byte, prefix string) []byte {
	if prefix == "" || !bytes.Contains(body, []byte("api")) {
		return body
	}
	seg := prefix[strings.LastIndex(prefix, "/")+1:]
	if seg == "" {
		return body
	}
	// 只处理 **URL 编码** 形态（%2Fapi%2Fp%2F<seg>%2F）。裸路径形态绝对不能碰：
	// 正文里的 /luci-static/... 这类根相对地址是 reAttr 刚补好前缀的，
	// 再抹掉前缀它们就会解析到应用根 → 图标、样式全 404（"QWRT 图标全碎"）。
	repls := [][2]string{
		{strings.ReplaceAll(prefix, "/", "%2F") + "%2F", "/"},
		{strings.ReplaceAll(prefix, "/", "%2f") + "%2f", "/"},
	}
	for _, r := range repls {
		body = bytes.ReplaceAll(body, []byte(r[0]), []byte(r[1]))
	}
	// 大小写混排的编码形式（%2fapi%2fp%2f...%2F）用一次正则兜住，
	// 否则同一串里大小写不一致就漏。
	body = reEncPrefix.ReplaceAll(body, []byte("/"))
	return body
}

// collapseDotDot 把 "../" 前缀按上游文档目录（baseDir）折算成根路径。
// 例：baseDir="/"、dots="../"、rest="web-static/a.css" → "/web-static/a.css"
func collapseDotDot(baseDir, dots, rest string) string {
	var segs []string
	for _, s := range strings.Split(strings.Trim(baseDir, "/"), "/") {
		if s != "" {
			segs = append(segs, s)
		}
	}
	for i := 0; i < strings.Count(dots, "../"); i++ {
		if len(segs) > 0 {
			segs = segs[:len(segs)-1]
		}
	}
	p := "/"
	if len(segs) > 0 {
		p = "/" + strings.Join(segs, "/") + "/"
	}
	return p + rest
}

// localizeRelayHost：把 UGREENlink 的远程域名（app-xxxx.ugapp.link:端口）换回本机地址。
// 绿联云桌面上的“打开应用”会给出 https://app-xxxx.ugapp.link:16601 这类远程地址，
// 手机/浏览器拿到它只能去公网连那个端口，必然打不开；而这个端口在 NAS 本机上就是
// 同一个端口，代理又是从 NAS 发出去的，所以改写成 127.0.0.1:端口 就能直接转通。
func localizeRelayHost(u *url.URL) *url.URL {
	if u == nil {
		return u
	}
	host := strings.ToLower(u.Hostname())
	if !strings.HasSuffix(host, ".ugapp.link") {
		return u
	}
	port := u.Port()
	if port == "" || port == "443" {
		return u
	}
	nu := *u
	nu.Scheme = "http"
	nu.Host = "127.0.0.1:" + port
	return &nu
}

func rewriteLocation(loc, origin, prefix, marker string) string {
	if loc == "" {
		return loc
	}
	if strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") {
		// 跳转地址里的查询串也要剥前缀：飞牛 nginx 会把 "/" 302 到
		// /login?redirect_uri=<当时的完整地址>，那个地址是我们带前缀的，
		// 原样带回去就变成 /login?redirect_uri=/api/p/<seg>/，登录页拿到
		// 这个值后登录成功照着跳 → 落回前缀 → SPA 自己的 404。
		if i := strings.Index(loc, "?"); i > 0 {
			if q := sanitizeQuery(loc[i+1:], marker); q != "" {
				loc = loc[:i] + "?" + q
			} else {
				loc = loc[:i]
			}
		}
		return prefix + loc
	}

	u, err := url.Parse(loc)
	if err != nil || u.Host == "" {
		return loc
	}

	rest := u.EscapedPath()
	if rest == "" {
		rest = "/"
	}
	if u.RawQuery != "" {
		if q := sanitizeQuery(u.RawQuery, marker); q != "" {
			rest += "?" + q
		}
	}

	o, errO := url.Parse(origin)
	if errO == nil && u.Scheme == o.Scheme && u.Host == o.Host {
		return prefix + rest
	}

	scheme := u.Scheme
	if scheme == "" {
		scheme = "http"
	}
	// 远程域名带非 443 端口时，先换回 127.0.0.1 的同端口地址再编码前缀。
	if lu := localizeRelayHost(u); lu != u {
		scheme = lu.Scheme
		u = lu
	}
	newPrefix := marker + base64.RawURLEncoding.EncodeToString([]byte(scheme+"://"+u.Host))
	return newPrefix + rest
}

func isHTMLContentType(ct string) bool {
	ct = strings.ToLower(ct)
	return strings.Contains(ct, "text/html") || strings.Contains(ct, "application/xhtml")
}

var (
	// 根绝对路径的属性值，例如 href="/webGui/x"、src='/favicon.ico'
	reAbsRoot = regexp.MustCompile(`(?i)(href|src|action|poster|data-src)\s*=\s*(["'])/([^/"'][^"']*)(["'])`)
)

// rebaseAbsPaths 只给「根绝对路径」补上应用挂载前缀，不动 <base>、不动相对路径。
//
// SW 干净模式下页面地址是 "<BASE>/Main"（飞牛是 /app/naswebgateway/Main），
// 相对资源会自然解析成 "<BASE>/xxx" 并落在 SW scope 内；但页面里写死的
// href="/webGui/…"、src="/favicon.ico" 会解析成站点根，直接逃出 scope，
// 浏览器把请求交给 nginx 而不是 SW → 一律 404（Unraid 的字体文件就是这样丢的）。
// 改成 "<BASE>/webGui/…" 就能被 SW 接住，再由 SW 剥掉前缀转发给上游。
//
// 刻意不注入 <base>：飞牛这类 SPA 用 location.pathname 做路由，凭空多一个
// <base> 会让它们的相对解析基准偏移，反而渲染出自己的 404。
func rebaseAbsPaths(body []byte, uiBase string) []byte {
	if uiBase == "" || len(body) == 0 {
		return body
	}
	pre := "/" + strings.Trim(strings.TrimPrefix(uiBase, "/"), "/")
	if pre == "/" {
		return body
	}
	core := strings.TrimPrefix(pre, "/")
	return reAbsRoot.ReplaceAllFunc(body, func(m []byte) []byte {
		sub := reAbsRoot.FindSubmatch(m)
		if len(sub) < 5 {
			return m
		}
		val := string(sub[3])
		// 协议相对 "//host/…" 与已带挂载前缀的，原样返回，别加第二次。
		// 网关自己的前缀（/api/p/<seg>/、/api/__nwg/…）绝不能再套一层挂载前缀，
		// 否则会变成 /api/p/A/api/p/B/… 的双前缀，ws 与文档一起 404。
		if strings.HasPrefix(val, "api/p/") || strings.HasPrefix(val, "api/__nwg/") {
			return m
		}
		if strings.HasPrefix(val, "/") || val == core || strings.HasPrefix(val, core+"/") {
			return m
		}
		return []byte(string(sub[1]) + string(sub[2]) + pre + "/" + val + string(sub[4]))
	})
}

func gunzipBytes(body []byte, encoding string) []byte {
	if !strings.Contains(strings.ToLower(encoding), "gzip") || len(body) == 0 {
		return body
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return body
	}
	defer zr.Close()
	b, err := io.ReadAll(zr)
	if err != nil {
		return body
	}
	return b
}

// paneShimJS 是“新窗口”出口的极简脚本，只做 boot.html 中转（见 assets/paneshim.js）。
//
//go:embed assets/paneshim.js
var paneShimSrc string

func paneShimJS() string { return paneShimSrc }

// injectPaneShim 在干净路径模式下把这段脚本插进 <head>。
// 只碰这一处：不补 <base>、不改正文里的路径（干净路径下这些本来就是对的）。
func injectPaneShim(body []byte, seg string) []byte {
	if seg == "" || len(body) == 0 {
		return body
	}
	inj := []byte(`<script src="` + withBase("/api/__nwg/paneshim.js") + `?seg=` + url.QueryEscape(seg) + `"></script>`)
	if vm := viewportMeta(body); vm != nil {
		inj = append(append([]byte{}, vm...), inj...)
	}
	if loc := reHead.FindIndex(body); loc != nil {
		out := make([]byte, 0, len(body)+len(inj))
		out = append(out, body[:loc[1]]...)
		out = append(out, inj...)
		out = append(out, body[loc[1]:]...)
		return out
	}
	return append(inj, body...)
}

// injectRuntimeOnly 只做一件事：在 <head> 里插一条运行期脚本，不改页面路径。
// 用于 SW 干净路径模式下的顶层文档：路径已经是对的，不需要 rebase，
// 但顶层页面没有外面的壳，必须拿到完整的地址归一 + 浮动工具条。
func injectRuntimeOnly(body []byte, prefix, mount, origin, baseDir, uaMode string) []byte {
	if len(body) == 0 {
		return body
	}
	if uaMode != uaDesktop && uaMode != uaMobile {
		uaMode = uaNative
	}
	inj := []byte(`<script src="` + withBase("/api/__nwg/inject.js") + `?p=` + url.QueryEscape(prefix) +
		`&m=` + url.QueryEscape(mount) + `&c=1&ua=` + uaMode +
		`&o=` + url.QueryEscape(origin) + `&d=` + url.QueryEscape(baseDir) + `&v=` + injectVer() + `"></script>`)
	if vm := viewportMeta(body); vm != nil {
		inj = append(append([]byte{}, vm...), inj...)
	}
	if loc := reHead.FindIndex(body); loc != nil {
		out := make([]byte, 0, len(body)+len(inj))
		out = append(out, body[:loc[1]]...)
		out = append(out, inj...)
		out = append(out, body[loc[1]:]...)
		return out
	}
	return append(inj, body...)
}

// injectVer 每次请求都换一个版本号，避免手机端 WebView 缓存旧脚本。
func injectVer() string { return strconv.FormatInt(time.Now().UnixNano(), 10) }
