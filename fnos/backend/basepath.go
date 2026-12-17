package main

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// uiBase 是本应用对外暴露时的路径前缀。
//
// 绿联里应用挂在根路径上，uiBase == ""；飞牛桌面走统一网关（Unix socket + gatewayPrefix），
// 浏览器看到的是 https://<飞牛>/app/naswebgateway/…，于是所有对外生成的根绝对路径
// （页面资源、/api/p/ 前缀、注入脚本、boot.html 跳转）都必须带上这一层，
// 否则会被飞牛当成它自己的接口而 404。
var uiBase string

// withBase 给内部路径补上 uiBase；已经是绝对外链或已带前缀的原样返回。
func withBase(p string) string {
	if uiBase == "" || p == "" || !strings.HasPrefix(p, "/") {
		return p
	}
	if strings.HasPrefix(p, uiBase+"/") || p == uiBase {
		return p
	}
	return uiBase + p
}

// stripBase 把统一网关转发进来时的前缀去掉，让 mux 仍按根路径路由。
// 同时把 base 写进 window，前端据此拼 /api/p/ 等根绝对路径。
func stripBase(h http.Handler) http.Handler {
	if uiBase == "" {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.HasPrefix(p, uiBase+"/"):
			r.URL.Path = strings.TrimPrefix(p, uiBase)
		case p == uiBase || p == uiBase+"/":
			r.URL.Path = "/"
		}
		h.ServeHTTP(w, r)
	})
}

// serveUI 返回首页时把根绝对路径补上 uiBase，并注入 window.__NWG_BASE__。
// 只有首页需要改写：其余静态资源都是被首页引用的具体路径，补过前缀后自然命中。
func serveUI(w http.ResponseWriter, r *http.Request, wwwDir string) bool {
	if uiBase == "" {
		return false
	}
	if r.URL.Path != "/" && r.URL.Path != "/index.html" {
		return false
	}
	return writeIndex(w, wwwDir)
}

// writeIndex 输出改写过根绝对路径的首页，不做路径判断：
// 桌面（绿联 /app/<name>/desktop/?os=ugospro、飞牛同类追加段）会在应用地址后面
// 挂上自己的路径后缀，这些后缀不属于任何静态文件，也不该 404——回首页即可。
func writeIndex(w http.ResponseWriter, wwwDir string, noSW ...bool) bool {
	b, err := os.ReadFile(filepath.Join(wwwDir, "index.html"))
	if err != nil {
		return false
	}
	b = bytes.ReplaceAll(b, []byte(`href="/`), []byte(`href="`+uiBase+`/`))
	b = bytes.ReplaceAll(b, []byte(`src="/`), []byte(`src="`+uiBase+`/`))
	// 老版本在这里无条件塞 window.__NWG_NO_SW__=true，等于把 Service Worker 整个关掉：
	// 于是 iframe 只能落到 /api/p/<seg>/ 的带前缀地址上，SPA 路由匹配不上 → 自己的 404；
	// 页面里的绝对跳转又会绕出前缀 → 被当成"上一层的会话"恢复 → 套娃。
	// v2 的接管完全依赖 SW（只剩一个明文端口），这一行必须去掉。
	inject := []byte(`<base href="` + uiBase + `/"><script>window.__NWG_BASE__="` + uiBase + `";</script>`)
	if len(noSW) > 0 && noSW[0] {
		// 根路径模式不需要也不应该注册 Service Worker：那个 SW 会把 /__ui 当成
		// 上游页面的干净路径转发出去，导航页就被目标站点顶掉了。
		inject = append(inject, []byte(`<script>window.__NWG_NO_SW__=true;</script>`)...)
	}
	if i := bytes.Index(b, []byte("<head>")); i >= 0 {
		i += len("<head>")
		b = append(b[:i], append(inject, b[i:]...)...)
	} else {
		b = append(inject, b...)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(b)
	return true
}

// isStaticFile 判断请求路径是否命中 www 目录下的真实文件（用于区分“要资源”还是“被追加了路径段”）。
func isStaticFile(wwwDir, urlPath string) bool {
	if urlPath == "" || strings.Contains(urlPath, "..") {
		return false
	}
	fi, err := os.Stat(filepath.Join(wwwDir, filepath.FromSlash(strings.TrimPrefix(urlPath, "/"))))
	return err == nil && !fi.IsDir()
}

// looksLikeAsset 判断路径最后一段是否带扩展名（.js/.css/.png…）。
// 带扩展名的一律按资源处理，取不到就 404，不能回首页冒充成功。
func looksLikeAsset(urlPath string) bool {
	base := urlPath
	if i := strings.LastIndex(base, "/"); i >= 0 {
		base = base[i+1:]
	}
	return strings.Contains(base, ".")
}

// nestedInject 兼容“注入标签被页面 <base> 或网关前缀拼成更长的路径”的情况：
// 例如 /api/p/<seg>/api/__nwg/inject.js —— 直接重写成根路径交给 injectHandler，
// 避免这一丢就整页没有注入（表现为裸 /websocket 直连上游、飞牛弹“连接已断开”）。
func nestedInject(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		// 注意顺序：本中间件在 stripBase 之外，飞牛网关版进来的路径还带着 uiBase
		// （/app/naswebgateway/api/p/<seg>/api/__nwg/escape），不先去掉就看不出嵌套，
		// 会把网关接口当成上游路径转发 → 上游 404。这里只用于匹配，不动 r.URL 的原值。
		if uiBase != "" && strings.HasPrefix(p, uiBase+"/") {
			p = strings.TrimPrefix(p, uiBase)
		}
		// /api/p/<seg>/api/xxx —— 页面里的根绝对 /api/xxx 被注入脚本按前缀改写后多套了一层，
		// 剥回根路径，否则客户端日志等接口一律 404（拿不到任何现场信息）。
		if strings.HasPrefix(p, "/api/p/") {
			rest := p[len("/api/p/"):]
			if k := strings.Index(rest, "/"); k >= 0 {
				// 只剥"网关自己的接口"，不能剥上游的 /api/*：
				// 以前这里对任何 api/ 都剥，结果 Lucky 的 /api/__nwg/info、/api/modules/list
				// 全被抬到网关根路径，落到网关自家路由上（返回 {"ok":true...}），
				// 前端就报"获取 App 信息出错"；Unraid/kodbox 的 /api/* 同理全废。
				// 现在网关接口统一在 /api/__nwg/ 下，只有这一段才需要剥回根。
				if tail := rest[k+1:]; strings.HasPrefix(tail, "api/__nwg/") {
					r.URL.Path = "/" + tail
				}
			}
		}
		if p != "/api/__nwg/inject.js" && strings.HasSuffix(p, "/api/__nwg/inject.js") {
			r.URL.Path = "/api/__nwg/inject.js"
		}
		// 同理兜住逃逸页：老页面内存里仍是旧脚本时，esc() 会把地址拼成
		// /api/p/<seg>/api/__nwg/escape（甚至再多一层），这里一律拉回网关根路径，
		// 让它命中网关自己的逃逸路由，而不是被当成上游路径转发出去变 404。
		if p != "/api/__nwg/escape" && strings.HasSuffix(p, "/api/__nwg/escape") {
			r.URL.Path = "/api/__nwg/escape"
		}
		h.ServeHTTP(w, r)
	})
}
