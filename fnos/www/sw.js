// Service Worker —— 只负责一件事：这条请求属于哪台上游，然后把它换成代理路径。
//
// 明确不做：不读响应体、不解压、不改响应头、不重试协议、不折跳转内容。
// 响应字节与响应头一律由后端 /api/p/<seg>/… 决定，SW 原样返回。
// 这样图片、CSS、字体、大 JS 不会被中途改写，也不会出现
// "body stream already read" 这种二次读取错误。
//
// SW 只保留三项必要状态：
//   1) clientId → seg 的绑定（浏览器 30 秒回收 SW，所以双写 IndexedDB）；
//   2) ?__nwg=<seg> 首帧标记（iframe 第一次导航用它，避免与父页面消息竞态）；
//   3) 主页面 clientId 名单（主页面的 /css /js 与被代理页面的同名路径会撞车）。

// 应用可能挂在网关前缀下（飞牛 /app/<name>/）。SW 的 scope 就是该前缀：
// 内部一律用"去掉前缀的干净路径"判断，发请求/跳转时再把前缀拼回去。
const PREFIX = (() => {
  try { return new URL(self.registration.scope).pathname.replace(/\/$/, ''); } catch (e) { return ''; }
})();
function withPrefix(p) { return PREFIX + p; }

const DB = 'nwg-sw';
const STORE = 'bind';
const MAP = new Map();   // clientId -> seg
const APP = new Set();   // 主页面 clientId
let LAST = '';           // 最近一次真正走了代理的上游
self.__nwgLastReady = dbGet('__last').then((v) => { if (v && !LAST) LAST = v; });

let dbPromise = null;
function openDB() {
  if (dbPromise) return dbPromise;
  dbPromise = new Promise((resolve) => {
    try {
      const req = indexedDB.open(DB, 1);
      req.onupgradeneeded = () => {
        const db = req.result;
        if (!db.objectStoreNames.contains(STORE)) db.createObjectStore(STORE);
      };
      req.onsuccess = () => resolve(req.result);
      req.onerror = () => resolve(null);
    } catch (e) { resolve(null); }
  });
  return dbPromise;
}
async function dbPut(key, seg) {
  const db = await openDB();
  if (!db) return;
  try { db.transaction(STORE, 'readwrite').objectStore(STORE).put(seg, key); } catch (e) { /* 忽略 */ }
}
async function dbDel(key) {
  const db = await openDB();
  if (!db) return;
  try { db.transaction(STORE, 'readwrite').objectStore(STORE).delete(key); } catch (e) { /* 忽略 */ }
}
async function dbGet(key) {
  const db = await openDB();
  if (!db) return null;
  try {
    return await new Promise((resolve) => {
      const q = db.transaction(STORE, 'readonly').objectStore(STORE).get(key);
      q.onsuccess = () => resolve(q.result || null);
      q.onerror = () => resolve(null);
    });
  } catch (e) { return null; }
}

self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (e) => e.waitUntil((async () => {
  await self.clients.claim();
  // 根路径模式：整个 origin 的根路径属于目标站点，SW 必须让路。
  try {
    const r = await fetch('/api/__nwg/root', { cache: 'no-store' });
    const d = await r.json();
    if (d && d.root) await self.registration.unregister();
  } catch (err) { /* 离线/接口不可用时保持原行为 */ }
})()));

self.addEventListener('message', (e) => {
  const d = e.data || {};
  if (!e.source || !e.source.id) return;
  if (d.__nwg === 'app') { APP.add(e.source.id); return; }
  if (d.__nwg === 'bind') {
    const seg = segOf(d.prefix);
    if (seg) { MAP.set(e.source.id, seg); dbPut(e.source.id, seg); }
  }
});

// 网关自己的"文件级"入口：无论这个 client 绑定了哪台上游，都必须由网关回答。
// 否则 pane 刷新（把 src 重新指向 boot.html）会被当成上游路径发给上游，
// Unraid 的 nginx 直接回 404——这就是"页内刷新 404"。
const RESERVED = new Set(['/boot.html', '/sw.js', '/index.html', '/css/style.css', '/js/app.js', '/favicon.ico', '/__ui', '/__ui/']);

// 网关自身的静态文件（固定名单，不再增长）。
// 面板 iframe 例外：绿联 / Lucky 的首页路径就是 "/"，iframe 重载必须继续给上游。
const OWN = new Set(['/', '/index.html', '/sw.js', '/favicon.ico', '/boot.html', '/css/style.css', '/js/app.js']);
// 网关自己的控制面接口：注入脚本、客户端日志、以及后台 API 的固定几个名。
// 这些是"网关的服务端能力"，不是某个应用的特例；上游自己的 /api/v1/… 之类
// 不在其中，会按归属正常转发。
// 控制面：页面里的注入脚本和日志上报。无论页面归谁，都必须由网关自己回答。
const GW_CONTROL = new Set(['/api/__nwg/paneshim.js', '/api/__nwg/inject.js', '/api/__nwg/clientlog', '/api/__nwg/root']);
// 数据面：网关自己的后台接口。只有在"这个 client 还归网关"时才自己答；
// 一旦 client 绑定了上游（应用直接长在根路径上的情况），同名路径属于上游——
// Lucky 的 /api/__nwg/info、/api/__nwg/apps 之类跟网关撞名，以前在这里被一刀切走，
// 结果就是应用自己的接口永远拿不到数据（"获取App信息出错"）。
const GW_DATA = new Set(['/api/__nwg/apps', '/api/__nwg/info', '/api/__nwg/history', '/api/__nwg/fav', '/api/__nwg/health']);

function segOf(text) {
  if (!text) return null;
  let s = text;
  try { s = decodeURIComponent(text); } catch (err) { /* 保持原样 */ }
  const m = s.match(/\/api\/p\/([A-Za-z0-9_-]+)/);
  if (m) return m[1];
  const q = s.match(/[?&]__nwg=([A-Za-z0-9_-]+)/);
  return q ? q[1] : null;
}

function remember(seg, e) {
  const cid = e.clientId || '';
  const rid = e.resultingClientId || '';
  if (cid) { MAP.set(cid, seg); dbPut(cid, seg); }
  if (rid) { MAP.set(rid, seg); dbPut(rid, seg); }
  if (seg !== LAST) { LAST = seg; dbPut('__last', seg); }
}

self.addEventListener('fetch', (e) => {
  const req = e.request;
  let u;
  try { u = new URL(req.url); } catch (err) { return; }

  // 跨源请求不接管（内网 http 直连模式的 iframe 就是跨源）
  if (u.origin !== self.location.origin) return;
  if (PREFIX && u.pathname.indexOf(PREFIX + '/') === 0) {
    u.pathname = u.pathname.slice(PREFIX.length) || '/';
  }
  // 已经带前缀的请求直通后端。
  // 但"顶层打开应用"（导航页 mode=top / 绿联卡片）首帧直接就是 /api/p/<seg>/，
  // 这条直通会绕过下面的归属登记，于是这个窗口从此没有绑定：应用把地址清成
  // "/" 后自己跳 /login 时，SW 认不出它是谁，裸路径落到网关；根路径模式下
  // 又被根目标吞掉，表现就是"点应用进去 404"。
  // 所以文档级请求先补一次 clientId → seg 的绑定（一个窗口一份，不共享）。
  if (u.pathname.indexOf('/api/p/') === 0 || u.pathname.indexOf('/__p/') === 0) {
    if (req.mode === 'navigate' || req.destination === 'document' || req.destination === 'iframe') {
      const m = u.pathname.match(/^\/api\/p\/([A-Za-z0-9_-]+)/);
      if (m) remember(m[1], e);
    }
    return;
  }
  // 注入到上游页面里的"控制面"脚本/上报：必须由网关自己回答，
  // 否则会跟着上游一起 404。这是网关唯一的保留路径，不含任何应用名。
  if (GW_CONTROL.has(u.pathname)) return;
  // 绿联拿到 onceToken 后要回调 /api/ugreen/auth 换 ugreen-proxy-token，
  // 这条必须由网关自己回答；当成上游路径转发只会 404、面板拿不到身份。
  if (u.pathname.indexOf('/api/ugreen/') === 0) return;
  // 绿联 token 跳板：/t/<key> 和 /?__t=<key> 都是一次性 302，不属于任何上游，
  // 也不能被记进"路径→上游"的归属表（记进去之后这条路径就再也回不到网关）。
  if (u.pathname.indexOf('/t/') === 0 || u.searchParams.has('__t')) return;
  // 根路径模式的导航页：它和某个上游共用同一个 origin，之前打开过应用的 client
  // 还绑着上游。若不清掉这个归属，导航页自己发的 /api/__nwg/apps、/api/__nwg/history 会被
  // 当成上游路径转发出去，界面一片空白、所有按钮都像"没反应"。
  if (u.pathname === '/__ui' || u.pathname === '/__ui/') {
    const cid = e.clientId || '';
    const rid = e.resultingClientId || '';
    if (cid) { MAP.delete(cid); e.waitUntil(dbDel(cid)); }
    if (rid) { MAP.delete(rid); e.waitUntil(dbDel(rid)); }
    LAST = '';
    e.waitUntil(dbDel('__last'));
    if (req.mode === 'navigate') APP.add(cid);
    return;
  }
  // 网关自己的文件：永远直通，不参与任何 upstream 归属判定。
  if (RESERVED.has(u.pathname)) return;
  // 其余 /api/ 不特殊对待：上游应用大量使用 /api/v1/…（EasyTier 的登录就是
  // POST /api/v1/auth/login），以前在这里一刀切直通网关，登录请求被网关的
  // 兜底页面当成 HTML 返回 200，前端 JSON 解析失败 → "无法登录"。
  // 归属判定交给 handle：绑定了上游的 client 一律属于上游。
  // 网关自身界面直通（iframe 除外）
  // 带 ?__nwg=<seg> 的请求一律是"已经确定归属的上游首帧"，不论它是 iframe 还是
  // 顶层导航、路径是不是 "/"。这条必须在白名单之前判断——boot.html 跳出来的
  // 就是 "/?__nwg=…"，如果先撞白名单，面板首页会被当成网关自己的首页直通。
  // 归属判定全部交给 handle：这里只把"明显不是本应用"的请求放走。
  e.respondWith(handle(req, u, e));
});

async function handle(req, u, e) {
  const cid = e.clientId || '';
  // 回网关首页：带 __nwg_home=1 的导航表示"退出上游"。
  // 只跳 /index.html 是不够的——这个 client 还绑着上游，首页自己去请求的
  // /api/__nwg/apps、/api/__nwg/history 会被按归属转发给上游，导航页根本起不来。
  // 所以先在 SW 里把这个 client 的归属清掉，再按网关自己的首页放行。
  if (u.searchParams.get('__nwg_home') === '1') {
    if (cid) { MAP.delete(cid); await dbDel(cid); }
    const rid = e.resultingClientId || '';
    if (rid) { MAP.delete(rid); await dbDel(rid); }
    APP.add(cid);
    LAST = ''; await dbDel('__last');
    // 清完归属再 302 回干净地址：地址栏里不留 __nwg_home 这个内部标记，
    // 下一跳没有归属、路径又是网关自己的，就会正常进导航页。
    const clean = new URL(u.href);
    clean.searchParams.delete('__nwg_home');
    // 后端 302 到登录页时会带 __nwg_home=1，而代理层可能又追加了一个 __nwg=<seg>；
    // 两条都清掉，否则"回到网关"这一跳本身又被绑回上游。
    clean.searchParams.delete('__nwg');
    clean.searchParams.delete('seg');
    // 顺手清掉网关界面路径的"路径→上游"记忆：/login 被记过就再也进不去了。
    await dbDel('p:/login');
    await dbDel('p:/setup');
    await dbDel('p:/logout');
    return Response.redirect(clean.href, 302);
  }
  // 退出登录：/logout 是网关自己的服务端路由。绑定着上游的页面点"退出"时，
  // 这个 client 还归上游，请求会被原样转发给上游（404 或上游自己的登录页），
  // 人根本退不出去。先解除归属，再交给网络去走网关的 302 → /login。
  if (u.pathname === '/logout' || u.pathname === '/logout/') {
    if (cid) { MAP.delete(cid); await dbDel(cid); }
    const rid = e.resultingClientId || '';
    if (rid) { MAP.delete(rid); await dbDel(rid); }
    APP.add(cid);
    LAST = ''; await dbDel('__last');
    await dbDel('p:/logout');
    await dbDel('p:/login');
    await dbDel('p:/setup');
    await dbDel('p:/');
    return fetch(req);
  }

  // 网关自己的界面路径（登录/退出/初始化）只认"显式绑定"：
  // 这个 client 在 MAP/IndexedDB 里确实挂过某个上游，才把 /login 当成上游的页面。
  // 不能用 segOf(路径+查询) 去猜——/login?next=/api/p/<seg>/login 里的 next 会被
  // 正则匹配出一个假的 seg，于是未登录的登录页又被代理成上游路径，后端再 302 回来，
  // 无限循环 → ERR_TOO_MANY_REDIRECTS（实测就是这么转圈的）。
  if (u.pathname === '/login' || u.pathname === '/setup') {
    let bound = null;
    if (cid) bound = MAP.get(cid) || await dbGet(cid);
    if (!bound) {
      await dbDel('p:' + u.pathname);
      return fetch(req);
    }
  }
  let seg = segOf(u.pathname + u.search);
  if (!seg && cid) {
    seg = MAP.get(cid) || await dbGet(cid);
    if (!seg) {
      try {
        const c = await self.clients.get(cid);
        if (c) seg = segOf(c.url);
      } catch (err) { /* 忽略 */ }
    }
  }

  // 网关自己的界面 = "这个 client 还没有任何上游归属"。归属一旦建立
  // （代理页面、含 __nwg 的首帧），它下面的所有路径都属于上游：
  // EasyNVR 这类 SPA 会自己 location='/ '，那些请求没有 __nwg，
  // 以前会被 OWN 白名单当成网关首页交出去，代理页就掉回面板。
  // 所以白名单不是"路径特例"，而是"未绑定归属时的默认行为"。
  if (!seg) {
    if (APP.has(cid)) return fetch(req);
    if (OWN.has(u.pathname)) return fetch(req);
    // 网关数据接口：此刻这个 client 还没有上游归属，才由网关自己回答。
    // 放在所有权判定之后、LAST 兜底之前——否则导航页的 /api/__nwg/apps 会被
    // "最近一次代理的上游"顶包，卡片列表直接空掉。
    if (GW_DATA.has(u.pathname)) return fetch(req);
  }
  // 网关自己的界面路由（登录页/退出/初始化）：这个 client 此刻没有任何上游归属，
  // 就该由网关回答。/login 必须放在"路径记忆"之前判断——一旦 /login 被记成某个上游
  // 的路径，之后每次退出都会把它代理成 /api/p/<seg>/login，后端未登录再 302 回
  // /login?__nwg_home=1&next=/api/p/<seg>/login，来回几趟就是 ERR_TOO_MANY_REDIRECTS，
  // 登录页永远打不开（实测踩过）。
  if (!seg && (u.pathname === '/login' || u.pathname === '/logout' || u.pathname === '/setup')) {
    await dbDel('p:' + u.pathname); // 清掉旧的"路径→上游"记忆，避免下次又被认领
    return fetch(req);
  }
  // 刷新：干净地址里没有 seg，clientId 也可能换了一个（reload 不保证沿用），
  // 这时按"路径→上游"的记忆认领。任何应用的页面路径都是它自己的，
  // 比"最近一次代理的上游"可靠得多——否则刷新会落到别的应用上（404）。
  if (!seg && req.mode === 'navigate' && u.pathname !== '/') {
    seg = await dbGet('p:' + u.pathname);
  }
  if (!seg) seg = segOf(req.referrer);
  // 地址栏直接敲根路径（新标签、收藏夹、从别的站点点进来）：这一刻谁都认不出归属，
  // 也绝不能拿"最近一次上游"去顶包——根路径模式的落地、绿联模式换 token 的 302
  // 全在服务端这一条上。以前只有 /api/p/ 直通绕过登记，LAST 常年是空的，所以没暴露；
  // 现在打开过应用就会写 LAST，/ 会被改写到那个应用上，绿联跳转就再也触发不了。
  if (!seg && u.pathname === '/' && req.mode === 'navigate') return fetch(req);

  // 上游页面里 target=_blank 链接、window.open 出来的新标签：新 clientId 没有绑定，
  // Referer 也是网关域名下的路径（不含前缀）。只有靠"最近一次代理的上游"兜底，
  // 否则这条请求会被当成网关自己的路径，直接 404 / 或落到上游空白页。
  if (!seg) {
    try { await self.__nwgLastReady; } catch (err) { /* 忽略 */ }
    seg = LAST || await dbGet('__last');
  }
  // 连最近上游都没有（首次访问），认不出归属就放行
  if (!seg) return fetch(req);

  remember(seg, e);
  // 文档导航成功后记下这条路径属于谁，供刷新/回退时认领。
  if (req.mode === 'navigate' && u.pathname !== '/') dbPut('p:' + u.pathname, seg);

  const sp = new URLSearchParams(u.search);
  sp.delete('__nwg');
  const qs = sp.toString();
  const target = withPrefix('/api/p/' + seg + u.pathname) + (qs ? '?' + qs : '');

  // X-NWG-Pass 告诉后端"这是干净路径模式"：不补前缀、3xx 折成 X-NWG-Redirect。
  // 只加这一个头，其余原样，Body 一律不碰。
  const headers = new Headers();
  req.headers.forEach((v, k) => {
    const lk = k.toLowerCase();
    if (lk === 'host' || lk === 'cookie' || lk === 'referer' ||
        lk === 'origin' || lk === 'content-length' || lk === 'accept-encoding') return;
    headers.set(k, v);
  });
  headers.set('X-NWG-Pass', '1');
  // 告诉后端"这条请求要的是什么"。fetch() 会把 Sec-Fetch-Dest 重写成 empty，
  // 后端没法据此判断是不是文档，只能靠这个头。非文档的响应一律不动 body。
  headers.set('X-NWG-Dest', req.destination || '');
  // redirect: 'manual' —— 让 3xx 回到我们手里。
  // 以前是 follow，SW 会在内部把整条跳转链走完，最后交给浏览器的是一张
  // "HTML 已经在正确上游、但地址栏还停在旧地址"的页面：boot.html 这种
  // 靠 ?seg= 定位的引导页在 iframe 里就完全失效（绿联内嵌打开应用会被拉回桌面）。
  const init = { method: req.method, headers, credentials: 'same-origin', redirect: 'manual' };
  if (req.method !== 'GET' && req.method !== 'HEAD') init.body = await req.arrayBuffer();

  let res;
  try {
    res = await fetch(target, init);
  } catch (err) {
    return new Response('转发失败：' + err, {
      status: 502, headers: { 'Content-Type': 'text/plain; charset=utf-8' },
    });
  }

  // 手动跟 3xx：同源就交给浏览器跳（带 seg 的自描述地址原样放行），
  // 跨源说明上游点名了别的机器，交回浏览器按原样跳。
  if (res.status >= 300 && res.status < 400) {
    const loc0 = res.headers.get('location') || '';
    if (!loc0) return new Response(null, { status: res.status });
    const selfOrigin = self.location.origin;
    let abs = loc0;
    try { abs = new URL(loc0, req.url).href; } catch (err) { abs = ''; }
    if (!abs) return Response.redirect(loc0, 302);
    if (abs.indexOf(selfOrigin) === 0) {
      let head = abs.slice(selfOrigin.length) || '/';
      if (PREFIX && head.indexOf(PREFIX + '/') === 0) head = head.slice(PREFIX.length);
      if (head.indexOf('/api/p/') === 0) return Response.redirect(withPrefix(head), 302);
      if (/[?&](seg|__nwg)=/.test(head)) return Response.redirect(withPrefix(head), 302);
      return Response.redirect(withPrefix(head) + (head.indexOf('?') >= 0 ? '&' : '?') + '__nwg=' + seg, 302);
    }
    return Response.redirect(abs, 302);
  }
  // 后端把同源 3xx 折成 200 + X-NWG-Redirect，这里只回一条"干净地址"的 302，
  // 不做请求体重放、不读响应体。地址栏保持上游真实路径，页面 <base> 自然正确。
  const rd = res.headers.get('x-nwg-redirect');
  if (rd) {
    const hi = rd.indexOf('#');
    let head = hi >= 0 ? rd.slice(0, hi) : rd;
    if (PREFIX && head.indexOf(PREFIX + '/') === 0) head = head.slice(PREFIX.length);
    if (head.indexOf('/api/p/') === 0) return Response.redirect(withPrefix(head), 302);
    // 已经自描述的地址（自带 seg / __nwg，例如后端给的 boot.html?seg=…）不要再追加
    // 当前 client 的 seg，否则跳转目标会被改写成"上一个页面"的上游——
    // 绿联内嵌打开 SuperEditor 时就是这样又被拉回绿联桌面。
    if (/[?&](seg|__nwg)=/.test(head)) return Response.redirect(withPrefix(head) + (hi >= 0 ? rd.slice(hi) : ''), 302);
    return Response.redirect(withPrefix(head) + (head.indexOf('?') >= 0 ? '&' : '?') + '__nwg=' + seg, 302);
  }
  // 不读 body，但也不原样把 res 交出去：fetch 得到的 Response 记着
  // "/api/p/<seg>/…" 这个 URL，浏览器会拿它当脚本/CSS 的基准地址，
  // 相对 import 和 url() 就会解析到带前缀的路径上（绿联桌面就是这样
  // 白屏 + init_… is not a function，Unraid 的样式也一样坏掉）。
  // 用同一个 body 流包一层新 Response，URL 归属回到浏览器请求的那条干净路径。
  if (res.body) {
    return new Response(res.body, { status: res.status, statusText: res.statusText, headers: res.headers });
  }
  return res;
}
