package main

// 绿联 UGOS 应用域名（app-<port>-<nas>.ugdocker.link）前面挡着 envoy，凡是不带
// ugreen-proxy-token 的请求一律 302 到面板登录页。envoy 自己也认 ?token=<uuid>：
// 它会返回一段 JS 把 ugreen-proxy-token 种到应用域上，然后跳回 /。
// 所以只要把「面板凭证 -> dockerToken -> redirect_url」这一段搬到应用里，
// 再用一个短地址 /t/<key> 做 302 跳板，就能做到打开链接即进入，不用再手动取 token。
//
// 注意：短地址本身必须跑在不经过 envoy 的入口（端口直连或 fpk 形态），
// 它只承担一次 302，链路慢一点也没有影响。

import (
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// 镜像里没有系统 CA（app 本体走 insecure 代理 LAN 设备），所以把公共根证书
// 内嵌一份，专门给「访问绿联公网接口」这条链路用，避免为了跑通而关掉校验。
//
//go:embed assets/ugca.pem
var ugCAPEM []byte

func ugTLSConfig() *tls.Config {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}
	pool.AppendCertsFromPEM(ugCAPEM)
	return &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
}

type UGCred struct {
	Cookie string `json:"cookie"`
	UToken string `json:"utoken"`
	Port   string `json:"port"`
	Host   string `json:"host"`
	// SKey / ClientID 是面板会话的一部分：安全密钥换个会话就变，
	// 用固定的旧值去换 token 会得到 code=1010「Token不可为空」。
	SKey     string `json:"skey,omitempty"`
	ClientID string `json:"client_id,omitempty"`
	TS       int64  `json:"ts"`
}

type UGToken struct {
	dir   string
	port  string
	host  string
	httpc *http.Client
}

func NewUGToken(dir, defPort, defHost string) *UGToken {
	if defHost == "" {
		defHost = "winugnas.cn89.ug.link"
	}
	if env := os.Getenv("NWG_UGHOST"); env != "" {
		defHost = env
	}
	if env := os.Getenv("NWG_UGPORT"); env != "" {
		defPort = env
	}
	return &UGToken{
		dir:  dir,
		port: defPort,
		host: defHost,
		httpc: &http.Client{
			Timeout: 20 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig:     ugTLSConfig(),
				MaxIdleConnsPerHost: 2,
			},
		},
	}
}

func (u *UGToken) credPath() string { return filepath.Join(u.dir, "ugcred.json") }
func (u *UGToken) keyPath() string  { return filepath.Join(u.dir, "ugtoken.key") }

func (u *UGToken) loadCred() (UGCred, bool) {
	var c UGCred
	b, err := os.ReadFile(u.credPath())
	if err != nil || len(b) == 0 {
		return c, false
	}
	if json.Unmarshal(b, &c) != nil {
		return c, false
	}
	if c.Cookie == "" || c.UToken == "" {
		return c, false
	}
	// 早期版本没写 ts，界面上会显示成 1970。用文件修改时间兜底，比"未记录"更实用。
	if c.TS == 0 {
		if fi, err := os.Stat(u.credPath()); err == nil {
			c.TS = fi.ModTime().Unix()
		}
	}
	return c, true
}

func (u *UGToken) saveCred(c UGCred) error {
	if c.Port == "" {
		c.Port = u.port
	}
	if c.Host == "" {
		c.Host = u.host
	}
	c.TS = time.Now().Unix()
	b, _ := json.MarshalIndent(c, "", "  ")
	// 凭证等同面板会话，只给属主读
	return os.WriteFile(u.credPath(), b, 0o600)
}

// key 是跳板地址里的口令：/t/<key>。没有它，任何人拿到短地址就能换出一个
// 有效的 ugreen-proxy-token，等于绕过面板直接进应用。
func (u *UGToken) key() string {
	b, err := os.ReadFile(u.keyPath())
	if err == nil && len(b) >= 16 {
		return strings.TrimSpace(string(b))
	}
	raw := make([]byte, 12)
	if _, err := rand.Read(raw); err != nil {
		return ""
	}
	k := hex.EncodeToString(raw)
	if err := os.WriteFile(u.keyPath(), []byte(k+"\n"), 0o600); err != nil {
		log.Printf("ugtoken: write key: %v", err)
		return ""
	}
	log.Printf("ugtoken: generated key %s", k)
	return k
}

var (
	reCookieH = regexp.MustCompile(`(?i)-H\s+['"]Cookie:\s*([^'"]+)['"]`)
	reCookieB = regexp.MustCompile(`(?:-b|--cookie)\s+['"]([^'"]+)['"]`)
	// 只收 [A-Za-z0-9._-] 会在 token 含 + / = 等字符时被截断，
	// 截断出来的短串会让 dockerToken 回 code=1010「Token不可为空」。
	// 改成收到引号或行尾为止。
	reUToken = regexp.MustCompile(`(?i)X-Ugreen-Token:\s*([^'"\r\n]+)`)
	reSKey   = regexp.MustCompile(`(?i)X-Ugreen-Security-Key:\s*([^'"\r\n]+)`)
	reClient = regexp.MustCompile(`(?i)Client-Id:\s*([^'"\r\n]+)`)
	reCurlU  = regexp.MustCompile(`(?i)curl\s+(?:--url\s+)?['"](https?://[^'"]+)['"]`)
)

// 从粘贴的完整 curl 里把 Cookie、X-Ugreen-Token、安全密钥、Client-Id 和接口地址抠出来
func parseCurlCtx(in string) UGCred {
	var c UGCred
	if m := reCookieB.FindStringSubmatch(in); len(m) > 1 {
		c.Cookie = strings.TrimSpace(m[1])
	} else if m := reCookieH.FindStringSubmatch(in); len(m) > 1 {
		c.Cookie = strings.TrimSpace(m[1])
	}
	if m := reUToken.FindStringSubmatch(in); len(m) > 1 {
		c.UToken = strings.TrimSpace(m[1])
	}
	if m := reSKey.FindStringSubmatch(in); len(m) > 1 {
		c.SKey = strings.TrimSpace(m[1])
	}
	if m := reClient.FindStringSubmatch(in); len(m) > 1 {
		c.ClientID = strings.TrimSpace(m[1])
	}
	if m := reCurlU.FindStringSubmatch(in); len(m) > 1 {
		if u, err := url.Parse(m[1]); err == nil {
			c.Host = u.Host
			q := u.Query()
			if v := q.Get("port"); v != "" {
				c.Port = v
			}
		}
	}
	return c
}

// 调 dockerToken 拿一次性 redirect_url
func (u *UGToken) mintURL() (string, error) {
	c, ok := u.loadCred()
	if !ok {
		return "", fmt.Errorf("尚未保存面板凭证")
	}
	port := c.Port
	if port == "" {
		port = u.port
	}
	host := c.Host
	if host == "" {
		host = u.host
	}
	req, err := http.NewRequest("GET",
		fmt.Sprintf("https://%s/ugreen/v1/gateway/proxy/dockerToken?port=%s", host, port), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json, text/plain, */*")
	clientID := c.ClientID
	if clientID == "" {
		clientID = "44510b2c-4d82-45fe-a2af-WEB"
	}
	req.Header.Set("Client-Id", clientID)
	req.Header.Set("Client-Version", "80752")
	req.Header.Set("Client-Version-Str", "1.22.0")
	req.Header.Set("Referer", "https://"+host+"/desktop/?os=ugospro")
	req.Header.Set("UG-Agent", "PC/WEB")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/158.0.0.0 Safari/537.36")
	req.Header.Set("X-Specify-Language", "zh-CN")
	skey := c.SKey
	if skey == "" {
		skey = "bc0e70f963197fc7f39cf2764f1bbb29"
	}
	req.Header.Set("X-Ugreen-Security-Key", skey)
	req.Header.Set("X-Ugreen-Token", c.UToken)
	req.Header.Set("Cookie", c.Cookie)

	resp, err := u.httpc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))

	var out struct {
		Code int `json:"code"`
		Data struct {
			RedirectURL string `json:"redirect_url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("响应不是 JSON（HTTP %d）", resp.StatusCode)
	}
	if out.Data.RedirectURL == "" {
		return "", fmt.Errorf("换取失败（HTTP %d, code=%d）：凭证可能已过期", resp.StatusCode, out.Code)
	}
	return out.Data.RedirectURL, nil
}

// hasUGCookie 判断请求是否已经带着绿联面板的身份 cookie。
// 绿联的 token 落地页把跳转写死成 location.href='/'，查任何 redirect/next 参数都不认
// （实测页面长度恒为 59552，参数被完全忽略）。所以带路径跳转只能自己接：
// 换 token 时把「落到 / 之后该去哪」按这次的一次性 token 记下来，
// 落地页种 cookie 后回到 / 时，用 cookie 里那个 token 换出目标路径，再 302 过去。
var (
	pendMu sync.Mutex
	pendTo = map[string]pendTarget{}
)

type pendTarget struct {
	to  string
	exp time.Time
}

// rememberTo 把 /t/<key>?to=/__ui/ 里的目标路径挂到本次换取的一次性 token 上
func rememberTo(target, to string) {
	if to == "" {
		return
	}
	u, err := url.Parse(target)
	if err != nil {
		return
	}
	tok := u.Query().Get("token")
	if tok == "" {
		return
	}
	now := time.Now()
	pendMu.Lock()
	for k, v := range pendTo {
		if now.After(v.exp) {
			delete(pendTo, k)
		}
	}
	pendTo[tok] = pendTarget{to: to, exp: now.Add(10 * time.Minute)}
	pendMu.Unlock()
}

// TakeTo 用浏览器带回的 ugreen-proxy-token 取目标路径，取一次即失效
func TakeTo(r *http.Request) string {
	name := os.Getenv("NWG_TRUST_COOKIE")
	if name == "" {
		name = "ugreen-proxy-token"
	}
	c, err := r.Cookie(name)
	if err != nil || c.Value == "" {
		return ""
	}
	pendMu.Lock()
	defer pendMu.Unlock()
	it, ok := pendTo[c.Value]
	if !ok {
		return ""
	}
	delete(pendTo, c.Value)
	if time.Now().After(it.exp) {
		return ""
	}
	return it.to
}

// cleanTo 只接受站内绝对路径，挡掉 //evil.com 这类开放跳转
func cleanTo(to string) string {
	if to == "" || !strings.HasPrefix(to, "/") || strings.HasPrefix(to, "//") || strings.HasPrefix(to, "/\\") {
		return ""
	}
	if strings.ContainsAny(to, "\r\n") {
		return ""
	}
	return to
}

func hasUGCookie(r *http.Request) bool {
	name := os.Getenv("NWG_TRUST_COOKIE")
	if name == "" {
		name = "ugreen-proxy-token"
	}
	c, err := r.Cookie(name)
	return err == nil && c.Value != ""
}

// Jump 供「绿联模式」调用：换到 token 就 302 并返回 true；
// 换不到（没凭证/凭证过期）返回 false，让调用方回落到原来的处理，
// 不至于把一个能用的入口变成错误页。
func (u *UGToken) Jump(w http.ResponseWriter, r *http.Request) bool {
	return u.jumpTo(w, r, "")
}

func (u *UGToken) jumpTo(w http.ResponseWriter, r *http.Request, to string) bool {
	if _, ok := u.loadCred(); !ok {
		return false
	}
	target, err := u.mintURL()
	if err != nil {
		log.Printf("ugtoken: auto jump: %v", err)
		return false
	}
	rememberTo(target, cleanTo(to))
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	w.Header().Set("Pragma", "no-cache")
	http.Redirect(w, r, target, http.StatusFound)
	return true
}

// GET /t/<key> —— 换成 token 链接后 302 过去
func (u *UGToken) RedirectHandler(w http.ResponseWriter, r *http.Request) {
	k := strings.TrimPrefix(r.URL.Path, r.URL.Path[:strings.LastIndex(r.URL.Path, "/")+1])
	u.redirect(w, r, k)
}

// 有的前置反代只放行根路径，/t/xxx 会被它自己的 404 截住；
// 所以同一个跳板也接受 /?__t=<key> 这种形态。
func (u *UGToken) redirect(w http.ResponseWriter, r *http.Request, k string) {
	// 跳板是一次性的，成功与否都不能被浏览器或中间层缓存：
	// 缓存住一次 404，之后即使换了 key 也永远打不开（实测踩过）。
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	w.Header().Set("Pragma", "no-cache")
	if k != u.key() || k == "" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	target, err := u.mintURL()
	if err != nil {
		log.Printf("ugtoken: mint: %v", err)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><meta charset=utf-8><title>换取失败</title>
<body style="font:14px/1.6 -apple-system,system-ui,sans-serif;padding:24px;color:#333">
<p><b>换 token 失败</b></p><p style="color:#c00">%s</p>
<p>到 <a href="/__ui/ugcred">凭证页</a> 重新粘贴一次面板 curl 即可。</p>`, htmlEscape(err.Error()))
		return
	}
	rememberTo(target, cleanTo(r.URL.Query().Get("to")))
	http.Redirect(w, r, target, http.StatusFound)
}

// GET/POST /__ui/ugcred —— 凭证管理页（在 uiAuth 后面）
func (u *UGToken) CredHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		raw, _ := io.ReadAll(r.Body)
		pc := parseCurlCtx(string(raw))
		ck, ut := pc.Cookie, pc.UToken
		if ck == "" || ut == "" {
			http.Error(w, "没解析到 Cookie 或 X-Ugreen-Token，请粘贴完整 curl", http.StatusBadRequest)
			return
		}
		if len(ut) < 20 {
			http.Error(w, fmt.Sprintf("X-Ugreen-Token 只解析到 %d 个字符（%s），明显被截断，请重新复制完整 curl", len(ut), ut), http.StatusBadRequest)
			return
		}
		if pc.SKey == "" {
			http.Error(w, "没解析到 X-Ugreen-Security-Key，这条 curl 不完整；安全密钥每次都不同，必须整段复制", http.StatusBadRequest)
			return
		}
		port := strings.TrimSpace(r.FormValue("port"))
		if port == "" {
			port = u.port
		}
		pc.Cookie, pc.UToken, pc.Port = ck, ut, port
		if err := u.saveCred(pc); err != nil {
			http.Error(w, "保存失败: "+err.Error(), http.StatusInternalServerError)
			return
		}
		// 保存后立刻用这对凭证真打一次面板接口：
		// "存下来了"和"能换到 token"是两件事，以前只报前者，过期/配对不符
		// 要等用户点进应用才发现（日志里只剩一句 1010）。
		if _, terr := u.mintURL(); terr != nil {
			http.Redirect(w, r, "/__ui/ugcred?saved=1&test=err&detail="+url.QueryEscape(terr.Error()), http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/__ui/ugcred?saved=1&test=ok", http.StatusSeeOther)
		return
	}

	c, ok := u.loadCred()
	status := "未保存凭证"
	if ok {
		when := "时间未记录"
		if c.TS > 0 {
			when = time.Unix(c.TS, 0).Format("2006-01-02 15:04")
		}
		skey := c.SKey
		if skey == "" {
			skey = "未记录（用内置默认值）"
		}
		status = fmt.Sprintf("已保存，端口 %s，%s（cookie %d 字节 / token %d 字节 / 安全密钥 %s）",
			c.Port, when, len(c.Cookie), len(c.UToken), htmlEscape(skey))
	}
	banner := ""
	switch r.URL.Query().Get("test") {
	case "ok":
		banner = `<p style="background:#ecfdf5;border:1px solid #a7f3d0;color:#065f46;padding:10px 12px;border-radius:6px;font-size:13px">已保存，并且实测能换到 token（面板接口返回 200）。现在从外网根地址打开会自动跳绿联应用域。</p>`
	case "err":
		banner = `<p style="background:#fef2f2;border:1px solid #fecaca;color:#991b1b;padding:10px 12px;border-radius:6px;font-size:13px">已保存，但<b>面板拒绝这对凭证</b>：` + htmlEscape(r.URL.Query().Get("detail")) + `<br>说明 token 与安全密钥不是同一次会话，或这条会话已失效。请在<b>同一个页面、同一次登录</b>里重新 Copy as cURL（Cookie、X-Ugreen-Token、X-Ugreen-Security-Key 必须来自同一条请求）。</p>`
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `<!doctype html><meta charset=utf-8><title>绿联凭证</title>
<body style="font:14px/1.7 -apple-system,system-ui,sans-serif;max-width:720px;margin:32px auto;padding:0 20px;color:#222">
%s
<h3 style="margin:0 0 4px">绿联面板凭证</h3>
<p style="color:#666;margin:0 0 20px">%s</p>
<p style="color:#666;font-size:13px;margin:0 0 20px">外网入口直接打开根地址就行（勾上「绿联模式」后会自动换 token 跳到绿联应用域），这里只用来维护面板凭证。</p>
<h4 style="margin:22px 0 6px">更新面板凭证</h4>
<p style="color:#666;font-size:13px;margin:0 0 8px">在面板网页里复制任意一个 dockerToken 请求的 curl（开发者工具 → 网络 → 右键 Copy as cURL），整段粘进来即可。凭证等同面板会话，不会明文进仓库。</p>
<textarea id="ta" placeholder="curl 'https://winugnas...dockerToken?port=18093' -H 'Cookie: ...' -H 'X-Ugreen-Token: ...'" style="width:100%%;height:110px;font:12px/1.5 ui-monospace,monospace;padding:8px;border:1px solid #ddd;border-radius:6px"></textarea>
<div style="margin-top:10px;display:flex;gap:10px;align-items:center">
<label style="font-size:13px;color:#666">端口 <input id="pt" value="%s" style="width:80px;padding:4px 6px;border:1px solid #ddd;border-radius:4px"></label>
<button onclick="save()" style="padding:7px 16px;border:0;border-radius:6px;background:#2563eb;color:#fff;cursor:pointer">保存</button>
<span id="msg" style="font-size:13px;color:%s">%s</span>
</div>
<script>
function save(){
  var v=document.getElementById('ta').value;
  var p=document.getElementById('pt').value;
  if(!v.trim()){document.getElementById('msg').textContent='请先粘贴 curl';return;}
  fetch('/__ui/ugcred?port='+encodeURIComponent(p),{method:'POST',body:v})
    .then(function(r){ if(r.ok){ location.href=r.url||'/__ui/ugcred?saved=1'; } else { r.text().then(function(t){document.getElementById('msg').textContent=t;}); } })
    .catch(function(e){ document.getElementById('msg').textContent='保存失败'; });
}
</script></body>`,
		banner, htmlEscape(status), htmlEscape(u.port),
		condColor(r.URL.Query().Get("saved") == "1"),
		condText(r.URL.Query().Get("saved") == "1"))
}

func condColor(ok bool) string {
	if ok {
		return "#16a34a"
	}
	return "#666"
}

func condText(ok bool) string {
	if ok {
		return "已保存"
	}
	return ""
}

func htmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;")
	return r.Replace(s)
}
