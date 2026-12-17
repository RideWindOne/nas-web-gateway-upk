(function () {
  'use strict';

  // Service Worker 只在安全上下文可用（https 或 localhost）。
  // 它是代理模式的透明转发层：让 iframe 的地址停在干净路径上，
  // 从而 SPA 的整页跳转和动态 import 都不会再绕开前缀。
  if ('serviceWorker' in navigator &&
      (location.protocol === 'https:' || location.hostname === 'localhost' ||
       location.hostname === '127.0.0.1')) {
    if (window.__NWG_NO_SW__) return;
    // 根路径模式下整个 origin 的 "/" 属于目标站点，SW 一接管就会把根路径导航
    // 当成"某个上游的干净路径"改写掉，用户就再也进不去目标页面。这种模式不需要
    // SW（导航页的 iframe 会自动退化成 /api/p/ 前缀地址），因此直接注销。
    function regSW() {
    navigator.serviceWorker.register((window.__NWG_BASE__ || '') + '/sw.js?v=0100', { scope: (window.__NWG_BASE__ || '') + '/' || '/' }).then(function () {
      // 告诉 SW：这个 client 是本应用主页面，它的 /、/css、/js 不能被当成上游页面转发
      navigator.serviceWorker.ready.then(function (r) {
        var w = navigator.serviceWorker.controller || (r && r.active);
        if (w) w.postMessage({ __nwg: 'app' });
      });
      navigator.serviceWorker.addEventListener('controllerchange', function () {
        var w = navigator.serviceWorker.controller;
        if (w) w.postMessage({ __nwg: 'app' });
      });
    }).catch(function () {});
    }
    fetch('/api/__nwg/root').then(function (r) { return r.json(); }).then(function (d) {
      if (d && d.root) {
        navigator.serviceWorker.getRegistration().then(function (reg) { if (reg) reg.unregister(); });
        return;
      }
      regSW();
    }).catch(function () { regSW(); });
  }

  // 单文档模式总开关：应用直接在当前窗口打开（顶层文档），不再放进 iframe 面板。
  // 分屏/多标签本来就没人用，而 iframe 带来的 top 判断、frame-bust、浮层坐标
  // 一堆副作用换不掉 —— 直接让它在顶层最省事。
  // 打开方式，按应用各记一份（在"编辑网页应用"里选），没配过的用这个默认值：
  //   'top'    = 应用直接占据整个窗口（顶层文档，没多标签、不会被 frame-bust 顶掉）
  //   'inline' = 放进 iframe 面板（可多标签、可并排）
  // 规则只有一处：modeOf()。所有入口都问它，别在别处再写一遍判断。
  function modeOf(app) {
    if (app && app.mode === 'inline') return 'inline';
    if (app && app.mode === 'top') return 'top';
    return localStorage.getItem('nwg-defaultMode') === 'inline' ? 'inline' : 'top';
  }

  var panesEl = document.getElementById('panes');
  var emptyEl = document.getElementById('empty');
  var recentEl = document.getElementById('recent');
  var recentWrap = document.getElementById('recentWrap');
  var recentHide = document.getElementById('recentHide');
  var urlInput = document.getElementById('urlInput');
  var clearInput = document.getElementById('clearInput');
  var addrForm = document.getElementById('addrForm');
  var menuBtn = document.getElementById('menuBtn');
  var menu = document.getElementById('menu');
  var layoutLabel = document.getElementById('layoutLabel');
  var drawer = document.getElementById('drawer');
  var drawerTitle = document.getElementById('drawerTitle');
  var drawerList = document.getElementById('drawerList');
  var clearBtn = document.getElementById('clearBtn');
  var tabbar = document.getElementById('tabbar');
  var tabsEl = document.getElementById('tabs');
  var tabAddBtn = document.getElementById('tabAdd');

  var appsEl = document.getElementById('apps');
  var emptyHint = document.getElementById('emptyHint');
  var addAppBtn = document.getElementById('addApp');

  var sheet = document.getElementById('sheet');
  var sheetTitle = document.getElementById('sheetTitle');
  var sheetCancel = document.getElementById('sheetCancel');
  var sheetDel = document.getElementById('sheetDel');
  var sheetOk = document.getElementById('sheetOk');
  var pvRow = document.querySelector('.preview-row');
  var pvIcon = document.getElementById('pvIcon');
  var pvName = document.getElementById('pvName');
  var appName = document.getElementById('appName');
  var appNote = document.getElementById('appNote');
  var appAddr = document.getElementById('appAddr');
  var appScheme = document.getElementById('appScheme');
  var appProxy = document.getElementById('appProxy');
  var appDesktop = document.getElementById('appDesktop');
  var modeTop = document.getElementById('modeTop');
  var modeInline = document.getElementById('modeInline');
  var colorsEl = document.getElementById('colors');

  // 飞牛统一网关把应用挂在 /app/<name>/ 下：页面里的根绝对路径要补前缀，
  // 否则 /api/* 会打到飞牛自己身上（导航空白、保存失败、UA/根路径菜单不渲染）。
  var BASE = window.__NWG_BASE__ || '';
  function B(p) { return BASE + p; }

  var layout = localStorage.getItem('nwg.layout') === 'split' ? 'split' : 'single';
  var drawerMode = 'history';
  var appsCache = [];
  // 后端 /api/__nwg/info 会报本机的私网 IPv4。从绿联桌面里打开时，浏览器看到的主机是
  // 127.0.0.1，用它去拼应用地址就会指回“打开页面的这台机器”；换台电脑/手机就错。
  var gatewayLanIP = '';
  var editing = null;   // 当前编辑的应用（null 表示新建）
  var editColor = '#5b8def';

  var PALETTE = ['#c9a97e', '#5b8def', '#d99aa8', '#c05c72', '#d99b6a', '#5b9bd5', '#7ec49a', '#4fb3b3'];

  // ---------- 地址编码 ----------
  // 后端路由：/api/p/<base64url(origin)>/<path>
  // 必须挂在 /api 下：UGOS 网关只转发 proxy_path(/api) 范围内的请求，
  // /、/css、/js 由网关自己静态发。
  function b64u(str) {
    return btoa(unescape(encodeURIComponent(str)))
      .replace(/\+/g, '-')
      .replace(/\//g, '_')
      .replace(/=+$/, '');
  }

  // seg 里带 "d|" 前缀 = 这个站点要走电脑版 UA（后端据此强制桌面 UA，
  // 页面里改写出来的所有子资源地址会继承同一个 seg）。
  // seg 前缀携带 UA 意图：d| = 电脑版，m| = 手机版，无前缀 = 原生。
  function segOf(origin, ua) {
    var p = (ua === 'desktop') ? 'd|' : (ua === 'mobile' ? 'm|' : '');
    return b64u(p + origin);
  }

  // 一个地址对应的「网页应用」记录。地址栏输入、历史/最近访问点开时，
  // 都要按这张表把该应用的「访问电脑版」带过去——否则同一个地址从卡片打开
  // 是电脑版、从历史打开就退回手机 UA，绿联云这类后台会直接摆出
  // “请使用 PC 浏览器”的拦截页。
  function bare(n) {
    return String(n || '').replace(/[#?].*$/, '').replace(/\/+$/, '');
  }

  // 只比到 host:port（含协议），路径不参与：网页应用记录存的是入口地址，
  // 而历史里存的是具体页面（/cgi-bin/luci/admin/status 这种）。
  // 端口不同不合并——同一台机器不同端口往往是完全不同的服务。
  function originOf(n) {
    try {
      var u = new URL(n);
      return u.protocol + '//' + u.host;
    } catch (e) {
      return bare(n);
    }
  }

  function appFor(raw) {
    var n = bare(normalize(raw));
    if (!n) return null;
    var i;
    for (i = 0; i < appsCache.length; i++) {
      if (bare(normalize(appsCache[i].url)) === n) return appsCache[i];
    }
    var o = originOf(n);
    for (i = 0; i < appsCache.length; i++) {
      if (originOf(normalize(appsCache[i].url)) === o) return appsCache[i];
    }
    return null;
  }

  // 记住“这个地址上次是不是按电脑版开的”，否则用户手动切过的选择，
  // 下次从历史/地址栏再打开就丢了。
  function deskPrefKey(n) {
    return 'nwg.desktop.' + originOf(bare(n));
  }

  function rememberUA(n, ua) {
    try {
      if (ua === 'desktop') localStorage.setItem(deskPrefKey(n), '1');
      else if (ua === 'mobile') localStorage.setItem(deskPrefKey(n), '2');
      else localStorage.removeItem(deskPrefKey(n));
    } catch (e) { /* 隐私模式下忽略 */ }
  }

  function appUA(a) {
    if (!a) return 'native';
    if (a.ua === 'desktop' || a.ua === 'mobile' || a.ua === 'native') return a.ua;
    return a.desktop ? 'desktop' : 'native';
  }

  function uaFor(raw) {
    var n = normalize(raw);
    if (!n) return 'native';
    var a = appFor(n);
    var au = appUA(a);
    if (au === 'desktop' || au === 'mobile') return au;
    try {
      var v = localStorage.getItem(deskPrefKey(n));
      if (v === '1') return 'desktop';
      if (v === '2') return 'mobile';
    } catch (e) { /* 忽略 */ }
    return 'native';
  }

  // ---------- 地址解析：唯一出口 ----------
  // 所有入口（地址栏、历史、应用卡片、图标消息、window.open、绿联包装跳转）
  // 都经过这里，把"名义地址"变成"真正该连的主机"。只有这一份逻辑。
  // ctx.srcOrigin：发起这次打开的上游 origin（消息里的 o / 面板 dataset.origin）。
  //   多面板同时开着时，这个端口属于谁只有发起方知道，不能靠"最近用的面板"猜。
  function byPortURL(port) {
    for (var i = 0; i < appsCache.length; i++) {
      var a = appsCache[i];
      if (!a || !a.url) continue;
      var au;
      try { au = new URL(/^https?:\/\//i.test(a.url) ? a.url : 'http://' + a.url); } catch (e1) { continue; }
      var ap = au.port || (au.protocol === 'https:' ? '443' : '80');
      if (ap !== port) continue;
      // 应用表里自己写成网关域名的条目不算数，否则等于原地打转
      if (au.hostname.toLowerCase() === location.hostname.toLowerCase()) continue;
      return au;
    }
    return null;
  }

  function resolveURL(raw, ctx) {
    var s = String(raw == null ? '' : raw).trim();
    if (!s) return '';

    // 1) 绿联桌面点第三方应用给的是包装地址
    //    /ugreen/v1/desktop/redirect?url=<base64(真实地址)>
    var m = /\/ugreen\/v1\/desktop\/redirect(?:\/)?\?(?:.*?&)?url=([^&#]+)/i.exec(s);
    if (m) {
      var b = decodeURIComponent(m[1]).replace(/-/g, '+').replace(/_/g, '/');
      while (b.length % 4) b += '=';
      try {
        var real = window.atob(b);
        if (/^https?:\/\//i.test(real)) s = real;
      } catch (e0) { /* 解不出就按原样 */ }
    }
    if (!/^https?:\/\//i.test(s)) s = 'http://' + s;

    var u;
    try { u = new URL(s); } catch (e1) { return s; }

    // 2) 绿联远程中继域名（app-xxx.ugapp.link:端口）→ 本机可达地址
    if (/\.ugapp\.link$/i.test(u.hostname) && u.port && u.port !== '443') {
      var h = location.hostname;
      if (h === '127.0.0.1' || h === 'localhost' || h === '::1' || !h) h = gatewayLanIP || '127.0.0.1';
      if (!isLanHost(h)) h = '127.0.0.1';
      u = new URL('http://' + h + ':' + u.port + u.pathname + u.search + u.hash);
    }

    // 3) 主机写成了网关自己。干净路径模式下，被代理页面看到的 location 就是网关，
    //    所以它用 location.origin / location.hostname 拼出来的"自己"地址全都是网关 host
    //    （飞牛相册 open('/p')、Unraid 终端 open('/webterminal') 都是这一类）。
    //    判定归属只看发起方，不看端口：ctx.srcOrigin 是真实上游就整体换过去；
    //    没有发起方、但端口写对了的（绿联点思源 → g.windtech.top:6806）按端口反查应用表。
    if (u.hostname.toLowerCase() === location.hostname.toLowerCase()) {
      var dflt = u.protocol === 'https:' ? '443' : '80';
      var port = u.port || dflt;
      var gwPort = location.port || (location.protocol === 'https:' ? '443' : '80');
      // 归属判定：主机取"发起方"，端口取"上游自己写的"，协议也取上游写的。
      //
      // 上游只能看到网关这一个 host，所以它嘴里说出来的地址，"哪台机器"这件事
      // 只有发起方能告诉我们：飞牛(172.30.3.181) 点 ONVIF 给的是
      // https://网关:18880，真实目标是 172.30.3.181:18880 —— 不是应用表里
      // 另一台机器 172.30.2.126 上的同名端口。同端口多机部署很常见
      // （18880 在两台上都活着），按端口查表就会开到别人的机器上去。
      // 应用表只在"拿不到发起方"时兜底（例如从地址栏、外部链接打开）。
      var src = null;
      if (ctx && ctx.srcOrigin) {
        try { src = new URL(ctx.srcOrigin); } catch (e2) { src = null; }
        if (src && src.hostname.toLowerCase() === location.hostname.toLowerCase()) src = null;
      }
      if (!src && port !== gwPort) src = byPortURL(port);
      if (src) {
        // 端口跟网关一样，说明上游根本没换端口（它写的就是网关自己的地址）：
        // 这时端口、协议都该用发起方自己的 —— 飞牛是 http://…:5666，而链接写成
        // https://网关/app/… 只是因为网关是 https。协议跟着链接走会变成
        // https://172.30.3.181:5666，后端 TLS 握手失败，登录 POST 直接 502。
        // 端口不同（ONVIF 的 https://网关:18880）时，端口与协议都是上游真实意图，保留。
        var samePort = port === gwPort;
        var hp = samePort ? (src.port ? ':' + src.port : '') : ':' + port;
        var proto = samePort ? src.protocol : u.protocol;
        return proto + '//' + src.hostname + hp + u.pathname + u.search + u.hash;
      }
    }
    return u.href;
  }

  function normalize(raw) {
    return resolveURL(raw);
  }

  // Service Worker 只在安全上下文可用：https、localhost、127.0.0.1
  function swReady() {
    if (!('serviceWorker' in navigator)) return false;
    var h = location.hostname;
    return location.protocol === 'https:' || h === 'localhost' || h === '127.0.0.1' || h === '::1';
  }

  function proxySrc(fullURL, ua) {
    var u;
    try { u = new URL(fullURL); } catch (e) { return null; }
    var origin = u.origin;
    var rest = fullURL.slice(origin.length) || '/';
    if (rest.charAt(0) !== '/') rest = '/' + rest;
    return '/api/p/' + segOf(origin, ua) + rest;
  }

  // 私网目标才值得走 NAS 转发；公网站点本来就可达，代理逐条改写反而会打乱它。
  function isLanHost(h) {
    if (!h) return true;
    h = h.toLowerCase();
    if (h === 'localhost' || h === '127.0.0.1' || h === '::1') return true;
    if (/^10\./.test(h) || /^192\.168\./.test(h) || /^169\.254\./.test(h)) return true;
    if (/^172\.(1[6-9]|2\d|3[01])\./.test(h)) return true;
    if (/\.lan$/.test(h) || /\.local$/.test(h)) return true;
    return false;
  }

  function hostOf(fullURL) {
    try { return new URL(fullURL).host; } catch (e) { return fullURL; }
  }

  // ---------- 后端接口 ----------
  function api(path, opts) {
    return fetch(B(path), Object.assign({ headers: { 'Content-Type': 'application/json' } }, opts || {}))
      .then(function (r) { return r.ok ? r.json() : []; })
      .catch(function () { return []; });
  }

  api('/api/__nwg/info').then(function (d) {
    if (d && d.lanip) gatewayLanIP = d.lanip;
    // 网关开了鉴权才显示"退出登录"，否则这一项没有意义
    if (d && d.auth) {
      var lo = document.getElementById('menuLogout');
      var ls = document.getElementById('logoutSep');
      if (lo) lo.style.display = '';
      if (ls) ls.style.display = '';
    }
  });

  // 引导页/占位页的标题不能当历史，否则首页会出现一堆“加载中”
  var PLACEHOLDER_TITLES = { '加载中': 1, '正在接管该站点…': 1, 'about:blank': 1, '': 1, '无法连接': 1, '无法连接到目标设备': 1, '错误': 1 };

  function recordHistory(url, title) {
    // 引导页（boot.html）只是装载中转，不属于用户的访问记录
    if (!url || url.indexOf('boot.html') >= 0) return;
    var t = (title || '').trim();
    if (PLACEHOLDER_TITLES[t] || t.indexOf('正在接管') === 0) t = hostOf(url);
    api('/api/__nwg/history', {
      method: 'POST',
      body: JSON.stringify({ url: url, title: t })
    });
  }

  // ---------- 标签 ----------
  var activePane = null;

  function panesList() {
    return Array.prototype.slice.call(panesEl.querySelectorAll('.pane'));
  }

  // homeMode 为真时收起所有已开标签、回到「网页应用」卡片列表，
  // 但标签本身不关——用户随时能从标签栏点回去。
  var homeMode = false;

  function syncEmpty() {
    var tabs = panesList().length > 0;
    var showEmpty = !tabs || homeMode;
    emptyEl.classList.toggle('hidden', !showEmpty);
    // 并排模式下所有 pane 都是可见的，回首页时必须把它们整块藏掉，
    // 否则卡片会像浮层一样叠在页面之上（Chrome 桌面宽屏下特别明显）
    document.body.classList.toggle('home', showEmpty);
    if (showEmpty) {
      activePane = null;
      urlInput.value = '';
      syncClearBtn();
      renderRecent();
    }
    renderTabs();
  }

  function showHome() {
    homeMode = true;
    panesList().forEach(function (p) { p.classList.remove('on'); });
    syncEmpty();
  }

  // ---------- 虚拟鼠标 ----------
  // 手机上没指针，而 UGOS 桌面、LuCI 这类 PC 版界面靠 hover 和精确落点工作，
  // 手指直接戳往往点不中、窗口也拖不动。这里在 iframe 之上盖一层触控板：
  // 单指拖动 = 移动指针，轻点 = 左键点击，双指上下滑 = 滚轮。
  // 前提是 iframe 同源（代理模式）；直连的跨源页面拿不到 contentDocument。
  //
  // 绿联云桌面里“点开一个应用”其实是桌面再套一层 iframe，指针落点只命中外层
  // 那个 <iframe> 元素，事件就断在壳上——所以命中要做逐层下钻（deepHit），
  // 一直钻到最里层同源文档里的真实元素，再用那一层的 window 造事件。
  // 虚拟鼠标只作用于当前这次打开：以前存 localStorage，结果一个页面开了，
  // 之后每个应用（包括 ws-scrcpy 这种需要原生触摸的）都被一层透明层盖住，
  // 触摸全被吃掉、页面像坏了一样。所以状态不再持久化，刷新/换应用即关。
  var vMouse = false;
  try { localStorage.removeItem("nwg-vmouse"); } catch (e) {}

  // 刷新 = 重载这一帧"当前所在的地址"，不是把 src 退回建 pane 时的引导页。
  // 后者会把引导页地址重新发给上游（Unraid 的 nginx 直接 404），
  // 而且会丢掉已经走过的内部路径（/Main、/cloud/#/login 之类）。
  function reloadActive() {
    if (!activePane) return;
    var cur = activePane.querySelector('.pane-frame');
    if (!cur) return;
    if (activePane.dataset.proxy === '1' && swReady()) {
      try { cur.contentWindow.location.reload(); return; } catch (e) { /* 跨源兜底 */ }
    }
    if (cur.src) cur.src = cur.src;
  }
  var reloadBtn = document.getElementById('reloadBtn');
  if (reloadBtn) reloadBtn.addEventListener('click', reloadActive);

  // ---------- 前进 / 后退 ----------
  // 每个标签维护自己的访问栈：iframe 内同源页面换地址时，把新地址压栈；
  // 后退/前进就是把 iframe 的 src 指回栈里那一条（代理模式下仍然经 /api/p/ 走）。
  function navState(pane) {
    if (!pane) return null;
    if (!pane.__nav) {
      var first = pane.dataset.url || '';
      pane.__nav = { list: first ? [first] : [], idx: first ? 0 : -1 };
    }
    return pane.__nav;
  }

  function navRecord(pane, url) {
    var st = navState(pane);
    if (!st || !url || url === 'about:blank') return;
    if (st.list[st.idx] === url) return;
    st.list = st.list.slice(0, st.idx + 1);
    st.list.push(url);
    st.idx = st.list.length - 1;
    syncNavBtns();
  }

  function navigateTo(pane, url) {
    var frame = pane.querySelector('.pane-frame');
    if (!frame || !url) return;
    var ua = pane.dataset.ua || 'native';
    if (pane.dataset.proxy === '1' && swReady() === false) {
      // SW 没接管时仍可用代理直链
    }
    if (pane.dataset.proxy === '1' && swReady()) {
      // 和 addPane 同一条：先进引导页绑定归属，再跳干净路径，
      // 直接给 /api/p/<seg>/ 会让 SPA 第一帧停在带前缀的地址上。
      var pu = new URL(url);
      frame.src = B('/boot.html') + '?seg=' + segOf(pu.origin, ua) + '&path=' + encodeURIComponent((pu.pathname + pu.search + pu.hash) || '/');
    } else {
      frame.src = pane.dataset.proxy === '1' ? B(proxySrc(url, ua)) : url;
    }
  }

  function goBack() {
    var st = navState(activePane);
    if (!st || st.idx <= 0) return;
    st.idx--;
    navigateTo(activePane, st.list[st.idx]);
    syncNavBtns();
  }

  function goForward() {
    var st = navState(activePane);
    if (!st || st.idx >= st.list.length - 1) return;
    st.idx++;
    navigateTo(activePane, st.list[st.idx]);
    syncNavBtns();
  }

  function syncNavBtns() {
    var st = navState(activePane);
    var back = document.getElementById('menuBack');
    var fwd = document.getElementById('menuForward');
    if (back) back.disabled = !st || st.idx <= 0;
    if (fwd) fwd.disabled = !st || st.idx >= st.list.length - 1;
  }

  syncNavBtns();
  var vLayer = null, vDot = null, vx = 0, vy = 0, vClampW = 0, vClampH = 0;

  function moveDot() {
    if (!vDot) return;
    if (!vx && !vy && vClampW && vClampH) { vx = vClampW / 2; vy = vClampH / 2; }
    vx = Math.max(6, Math.min(Math.max(6, vClampW - 6), vx));
    vy = Math.max(6, Math.min(Math.max(6, vClampH - 6), vy));
    vDot.style.transform = 'translate(' + vx + 'px,' + vy + 'px)';
  }

  // 触控板层要盖住 iframe，而不是盖住整个 pane：并排时 pane 头上有一条 38px 的标题栏。
  function layoutVLayer() {
    if (!vLayer || !vLayer.parentNode) return;
    var pane = vLayer.parentNode;
    var head = pane.querySelector('.pane-head');
    var hh = (head && head.getClientRects().length) ? head.offsetHeight : 0;
    vLayer.style.top = hh + 'px';
    vClampW = vLayer.clientWidth || vClampW;
    vClampH = vLayer.clientHeight || vClampH;
    moveDot();
  }

  function paneGeo() {
    if (!activePane || !vLayer) return null;
    var f = activePane.querySelector('.pane-frame');
    if (!f) return null;
    // 用 offset（相对 .pane 的局部坐标）而不是 getBoundingClientRect：
    // 横屏时外层整体旋转 90°，屏幕坐标系的矩形不再是局部坐标系的轴对齐盒。
    var z = Number(activePane.dataset.zoom) || 1;
    return {
      pane: activePane, f: f, zoom: z,
      offX: f.offsetLeft - vLayer.offsetLeft,
      offY: f.offsetTop - vLayer.offsetTop
    };
  }

  // x/y 是这个文档自己的视口坐标；命中到嵌套 iframe 就换到下一层继续找。
  function deepHit(win, x, y) {
    var out = { win: win, el: null, x: x, y: y };
    for (var i = 0; i < 8; i++) {
      var doc = null;
      try { doc = out.win.document; } catch (e) { return out; }
      if (!doc) return out;
      var el = null;
      try { el = doc.elementFromPoint(out.x, out.y); } catch (e) { el = null; }
      if (!el) el = doc.documentElement;
      if (!el) return out;
      var tag = (el.tagName || '').toUpperCase();
      if (tag === 'IFRAME' || tag === 'FRAME') {
        var inner = null;
        try { inner = el.contentWindow; } catch (e) { inner = null; }
        var idoc = null;
        try { idoc = inner && inner.document; } catch (e) { idoc = null; }
        if (inner && idoc) {
          var r = el.getBoundingClientRect();
          out.win = inner;
          out.x = out.x - r.left;
          out.y = out.y - r.top;
          out.el = null;
          continue;
        }
      }
      out.el = el;
      return out;
    }
    return out;
  }

  // 合成事件不会触发浏览器默认滚动，所以滚轮要顺手把最近的滚动容器自己滚一遍。
  function scrollDeepest(win, el, dy) {
    var node = el;
    while (node && node.nodeType === 1) {
      var st = null;
      try { st = win.getComputedStyle(node); } catch (e) { st = null; }
      if (st) {
        var oy = st.overflowY;
        if ((oy === 'auto' || oy === 'scroll' || oy === 'overlay') &&
            node.scrollHeight - node.clientHeight > 4) {
          node.scrollTop += dy;
          return true;
        }
      }
      node = node.parentNode;
    }
    try {
      var se = win.document.scrollingElement || win.document.documentElement;
      if (se && se.scrollHeight - se.clientHeight > 4) { se.scrollTop += dy; return true; }
    } catch (e) {}
    return false;
  }

  function fireAt(kind, dy) {
    var g = paneGeo();
    if (!g) return;
    var px = (vx - g.offX) / g.zoom, py = (vy - g.offY) / g.zoom;
    try {
      var win = g.f.contentWindow;
      if (!win) return;
      var h = deepHit(win, px, py);
      if (!h.el) return;
      var el = h.el, w = h.win;

      if (kind === 'wheel') {
        try {
          el.dispatchEvent(new w.WheelEvent('wheel', {
            bubbles: true, cancelable: true, deltaY: dy, deltaMode: 0, view: w
          }));
        } catch (e) {}
        scrollDeepest(w, el, dy);
        return;
      }

      var base = {
        bubbles: true, cancelable: true, composed: true, view: w, detail: 1,
        clientX: h.x, clientY: h.y, screenX: h.x, screenY: h.y,
        button: 0, buttons: kind === 'mousedown' ? 1 : 0,
        pointerId: 1, pointerType: 'mouse', isPrimary: true,
        width: 1, height: 1, pressure: kind === 'mousedown' ? 0.5 : 0
      };

      // 现在很多后台（包括绿联云桌面）用 Pointer Events 而不是 mouse*，
      // 两条都要发，否则看起来“点了没反应”。
      function pe(type) {
        try { el.dispatchEvent(new w.PointerEvent(type, base)); }
        catch (e) { el.dispatchEvent(new w.MouseEvent(type, base)); }
      }
      function me(type) { try { el.dispatchEvent(new w.MouseEvent(type, base)); } catch (e) {} }

      if (kind === 'mousemove') {
        pe('pointerover'); pe('pointerenter'); pe('pointermove');
        me('mouseover'); me('mouseenter'); me('mousemove');
        return;
      }
      if (kind === 'click') {
        pe('pointerover'); me('mouseover');
        pe('pointermove'); me('mousemove');
        pe('pointerdown'); me('mousedown');
        try { if (el.focus && /^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName)) el.focus(); } catch (e) {}
        pe('pointerup'); me('mouseup'); me('click');
        return;
      }
    } catch (e) {}
  }

  function bindVEvents() {
    var pts = {}, dragging = false, scrolling = false, sx = 0, sy = 0, lx = 0, ly = 0, t0 = 0, moved = 0, ly2 = 0;

    // 屏幕坐标 → 触控板局部坐标的增量。横屏时整个 body 转了 90°，
    // 屏幕上的 (dx,dy) 在局部是 (dy,-dx)。
    function rotNow() { return document.body.classList.contains("rot"); }
    function locDelta(dx, dy) {
      return rotNow() ? { x: dy, y: -dx } : { x: dx, y: dy };
    }

    vLayer.addEventListener('pointerdown', function (e) {
      pts[e.pointerId] = { x: e.clientX, y: e.clientY };
      if (Object.keys(pts).length >= 2) {
        scrolling = true; dragging = false;
        var k0 = Object.keys(pts);
        ly2 = rotNow()
          ? (pts[k0[0]].x + pts[k0[1]].x) / 2
          : (pts[k0[0]].y + pts[k0[1]].y) / 2;
        return;
      }
      if (scrolling) return;
      dragging = true;
      sx = lx = e.clientX; sy = ly = e.clientY;
      t0 = Date.now(); moved = 0;
      try { vLayer.setPointerCapture(e.pointerId); } catch (x) {}
    });

    vLayer.addEventListener('pointermove', function (e) {
      if (!pts[e.pointerId]) return;
      pts[e.pointerId] = { x: e.clientX, y: e.clientY };
      if (scrolling) {
        var ks = Object.keys(pts);
        if (ks.length < 2) return;
        var av = rotNow()
          ? (pts[ks[0]].x + pts[ks[1]].x) / 2
          : (pts[ks[0]].y + pts[ks[1]].y) / 2;
        var dy = rotNow() ? (av - ly2) : (ly2 - av);
        ly2 = av;
        if (Math.abs(dy) > 1) fireAt('wheel', dy * 3);
        return;
      }
      if (!dragging) return;
      var dx = e.clientX - lx, dyy = e.clientY - ly;
      lx = e.clientX; ly = e.clientY;
      var ld = locDelta(dx, dyy);
      moved += Math.abs(dx) + Math.abs(dyy);
      // 手指相对拖动，按 1.6 倍放大，方便把指针推过整个屏幕
      vx += ld.x * 1.6; vy += ld.y * 1.6;
      moveDot();
      fireAt('mousemove');
    });

    function end(e) {
      delete pts[e.pointerId];
      if (Object.keys(pts).length === 0) {
        if (!scrolling && dragging && moved < 10 && Date.now() - t0 < 400) fireAt('click');
        dragging = false; scrolling = false;
      }
    }
    vLayer.addEventListener('pointerup', end);
    vLayer.addEventListener('pointercancel', end);
    vLayer.addEventListener('wheel', function (e) {
      fireAt('wheel', e.deltaY);
      e.preventDefault();
    }, { passive: false });
    vLayer.addEventListener('contextmenu', function (e) { e.preventDefault(); });
  }

  function ensureVLayer(pane) {
    if (!vLayer) {
      vLayer = document.createElement('div');
      vLayer.className = 'vmouse-layer';
      vDot = document.createElement('div');
      vDot.className = 'vmouse-dot';
      vLayer.appendChild(vDot);
      bindVEvents();
    }
    if (pane && vLayer.parentNode !== pane) {
      pane.appendChild(vLayer);
    }
    if (pane) {
      vLayer.classList.add('on');
      layoutVLayer();
      if (!vx || !vy) { vx = vClampW / 2; vy = vClampH / 2; }
      moveDot();
    }
  }

  function hideVLayer() {
    if (vLayer) vLayer.classList.remove('on');
  }

  function applyVMouse() {
    var lb = document.getElementById('vMouseLabel');
    if (lb) lb.textContent = '虚拟鼠标：' + (vMouse ? '开' : '关');
    if (vMouse && activePane) {
      ensureVLayer(activePane);
    } else hideVLayer();
  }

  window.addEventListener('resize', function () {
    layoutVLayer();
    // 横屏开关是“希望横屏”：手机自己转成横屏后就不必再 CSS 旋转
    if (typeof rotOn !== 'undefined' && rotOn) applyRot();
  });

  // ---------- 缩放 ----------
  // PC 版后台（尤其 UGOS 桌面）是按 1280+ 宽排版的，手机窄屏里只能看到一小块。
  // 这里按 CSS transform 缩整块 iframe，并把 width/height 反向放大，
  // 让上游拿到的是“更宽的视口”，再整体缩回屏幕——既保住桌面版布局，又能一屏看全。
  var ZOOM_MIN = 0.3, ZOOM_MAX = 2.2;

  function paneZoom(pane) {
    var z = Number(pane && pane.dataset.zoom);
    return (isFinite(z) && z > 0) ? z : 1;
  }

  function syncZoomUI() {
    var z = paneZoom(activePane);
    var pct = Math.round(z * 100) + '%';
    var lbl = document.getElementById('zoomLabel');
    if (lbl) lbl.textContent = pct;
    var out = document.getElementById('menuZoomOut');
    var inn = document.getElementById('menuZoomIn');
    if (out) out.title = '缩小（当前 ' + pct + '）';
    if (inn) inn.title = '放大（当前 ' + pct + '）';
    applyDotScale(z);
  }

  // 页面缩小时指针也跟着变小，否则蓝点会显得比整页还大
  function applyDotScale(z) {
    if (!vDot) return;
    var size = Math.round(Math.max(11, Math.min(20, 20 * Math.pow(z, 0.6))));
    vDot.style.setProperty('--vs', size + 'px');
  }

  function applyZoom(pane, z) {
    if (!pane) return;
    var f = pane.querySelector('.pane-frame');
    if (!f) return;
    z = Math.round(Math.max(ZOOM_MIN, Math.min(ZOOM_MAX, z)) * 100) / 100;
    pane.dataset.zoom = String(z);
    f.style.transformOrigin = '0 0';
    f.style.transform = z === 1 ? '' : 'scale(' + z + ')';
    f.style.position = 'relative';
    f.style.flex = '0 0 auto';
    f.style.width = (100 / z) + '%';
    f.style.height = (100 / z) + '%';
    try { localStorage.setItem('nwg-zoom', String(z)); } catch (e) {}
    if (pane === activePane) { layoutVLayer(); syncZoomUI(); }
  }

  function stepZoom(dir) {
    if (!activePane) return;
    applyZoom(activePane, paneZoom(activePane) + dir * 0.1);
  }

  // 整屏显示的倍率区间：下限 50%（手机 390px 宽按 1280 排版算下来只有 30%，
  // 字小到没法读，实测 50% 最合适）；上限 100%（宽屏上不要放大）。
  var ZOOM_FIT_MIN = 0.5, ZOOM_FIT_MAX = 1;

  function fitZoom() {
    if (!activePane) return;
    var w = panesEl.clientWidth || 390;
    var z = w / 1280;
    applyZoom(activePane, Math.max(ZOOM_FIT_MIN, Math.min(ZOOM_FIT_MAX, z)));
  }

  // 地址栏跟着当前标签走：切换标签即回显该标签正在访问的地址
  function activate(pane) {
    if (!pane || !pane.parentNode) return;
    // 换应用就自动关虚拟鼠标：那层透明层是给"当前这个页面"用的，
    // 带到下一个应用（尤其 ws-scrcpy 这种靠原生触摸的）就成了触摸黑洞。
    var switched = !!(activePane && activePane !== pane);
    if (switched && vMouse) { vMouse = false; applyVMouse(); }
    homeMode = false;
    activePane = pane;
    panesList().forEach(function (p) {
      p.classList.toggle('on', p === pane);
    });
    urlInput.value = pane.dataset.url || '';
    syncClearBtn();
    if (vMouse) ensureVLayer(pane); else hideVLayer();
    syncZoomUI();
    renderTabs();
    if (typeof syncNavBtns === 'function') syncNavBtns();
    var xy = tabsEl.querySelector('.tab.on');
    if (xy && xy.scrollIntoView) xy.scrollIntoView({ block: 'nearest', inline: 'nearest' });
  }

  function renderTabs() {
    tabsEl.innerHTML = '';
    panesList().forEach(function (p) {
      var tab = document.createElement('div');
      tab.className = 'tab' + (p === activePane ? ' on' : '');
      tab.title = p.dataset.url || '';
      tab.addEventListener('click', function () { activate(p); });

      var dot = document.createElement('span');
      dot.className = 'tab-dot';

      var name = document.createElement('span');
      name.className = 'tab-name';
      name.textContent = p.dataset.name || hostOf(p.dataset.url || '');

      var x = document.createElement('button');
      x.type = 'button';
      x.className = 'tab-x';
      x.setAttribute('aria-label', '关闭该标签');
      x.textContent = '×';
      x.addEventListener('click', function (e) {
        e.stopPropagation();
        closePane(p);
      });

      tab.appendChild(dot);
      tab.appendChild(name);
      tab.appendChild(x);
      tabsEl.appendChild(tab);
    });
  }

  function closePane(pane) {
    var list = panesList();
    var idx = list.indexOf(pane);
    pane.remove();
    if (activePane === pane || !activePane) {
      var next = list[idx + 1] && list[idx + 1].parentNode ? list[idx + 1]
        : (list[idx - 1] && list[idx - 1].parentNode ? list[idx - 1] : null);
      activePane = null;
      if (next) activate(next);
    }
    syncEmpty();
  }

  // 会话保持已移除：旧版会把上一次开着的标签（包括已经失效、指错设备的）
  // 原样恢复回来，重进就出现一堆串味的面板和三层嵌套的网关，
  // 只能靠用户手动一个个关掉。这里顺手把历史遗留的存档清掉，
  // 每次进入都是干净的 app 宫格。
  try { localStorage.removeItem('nwg.session'); localStorage.removeItem('nwg.session.v2'); localStorage.removeItem('nwg.session.v3'); } catch (e) {}


  // opts: { proxy: bool, name: string, focus: bool }
  function addPane(rawURL, opts) {
    opts = opts || {};
    // 从绿联桌面包装地址解出来的目标：局域网下就直接连过去，别套代理前缀，
    // 这样地址栏就是我们想要的那个真实地址（172.30.2.231:端口）。
    var fromWrapper = /\/ugreen\/v1\/desktop\/redirect/i.test(String(rawURL || ''));
    // 所有入口的地址都过同一层：解包装 / 换回真实上游主机 / 补协议。
    // 发起方 origin 优先来自 opts.srcOrigin（点图标那条消息自带的），
    // 其次才是当前面板——同一件事只在这里算一次。
    var url = resolveURL(rawURL, { srcOrigin: opts.srcOrigin || (activePane && activePane.dataset && activePane.dataset.origin) });
    if (!url) return null;

    // 没显式指定时按地址去反查应用配置，这样历史/地址栏打开也继承该应用的 UA 选择
    var ua = opts.ua === undefined ? uaFor(url) : opts.ua;
    if (opts.ua !== undefined) rememberUA(url, ua);
    var proxy = opts.proxy === undefined
      ? (localStorage.getItem('nwg-proxyDefault') !== '0')
      : !!opts.proxy;
    if (fromWrapper && isLanHost(location.hostname) && opts.proxy === undefined) proxy = false;
    var u0 = new URL(url);
    // 公网站点（百度这类）经代理会被逐条改写 URL，脚本里动态拼接的地址极容易出错；
    // 它本来就是公网可达的，直连更稳。例外：https 外壳里打 http 目标只能走代理。
    // 目标就是本应用自己所在的域名（手机端经 UGREENlink 时就是 app-xxxx.ugapp.link）
    // 时不能按“公网站点”改成直连：那个域名只有 /api/* 会被转到本应用，其它路径
    // 是 relay 自己的根，直连过去就是白屏。这类目标必须留在代理上。
    var selfHost = (u0.host === location.host);
    var lanTarget = isLanHost(u0.hostname) || selfHost;
    var mixedBlocked = location.protocol === 'https:' && u0.protocol === 'http:';
    var notice = '';
    if (proxy && !lanTarget && !mixedBlocked) {
      proxy = false;
      notice = '这是公网站点，已自动改为直连：代理只适合内网设备，改写公网页面容易出错。个别站点禁止被嵌入，浏览器仍会拦，这类请直接用系统浏览器打开。';
    }
    // 代理模式先落在引导页：等 Service Worker 接管后再跳到干净路径，
    // 否则 SPA 的第一帧会停在 /api/p/<seg>/，前端路由匹配不上直接 404。
    var src = null;
    // 顶层模式：不再开 iframe，直接把网关页面自己导航过去。
    // 应用于是真的是顶层文档（top === self / 无 parent），frame-bust、
    // top.document 挂浮层、锚点坐标这些问题一次性消失；代价是没有多标签。
    var mode = opts.mode || modeOf(appFor(url));
    if (mode === 'top') {
      var dt = proxy ? B(proxySrc(url, ua)) : url;
      if (!dt) return null;
      var dtAbs = dt;
      try { dtAbs = new URL(dt, location.origin).href; } catch (e) { dtAbs = dt; }
      if (location.href === dtAbs) return null;
      location.href = dt;
      return null;
    }
    if (proxy) {
      if (swReady()) {
        // 首帧要落到上游的“真实路径”上，不能只跳根 "/"：
        // 飞牛桌面点“相册”打开的是 /p，只跳 "/" 就会渲染成桌面自己。
        var pu = new URL(url);
        var rest = pu.pathname + pu.search + pu.hash;
        src = B('/boot.html') + '?seg=' + segOf(pu.origin, ua) + '&path=' + encodeURIComponent(rest || '/');
      } else {
        src = B(proxySrc(url, ua));
      }
    } else {
      src = url;
    }
    if (!src) return null;

    var pane = document.createElement('section');
    pane.className = 'pane';
    pane.dataset.url = url;
    pane.dataset.name = opts.name || hostOf(url);
    pane.dataset.proxy = proxy ? '1' : '0';
    pane.dataset.origin = u0.origin;
    pane.dataset.ua = ua;
    pane.dataset.seg = proxy && swReady() ? segOf(u0.origin, ua) : '';

    var head = document.createElement('div');
    head.className = 'pane-head';

    var dot = document.createElement('span');
    dot.className = 'dot';

    var title = document.createElement('span');
    title.className = 'pane-title';
    title.textContent = pane.dataset.name;

    var badge = null;
    if (!proxy) {
      badge = document.createElement('span');
      badge.className = 'pane-badge';
      badge.textContent = '直连';
      badge.title = '未开启代理，浏览器直连目标地址';
    }

    var fav = document.createElement('button');
    fav.className = 'mini star';
    fav.type = 'button';
    fav.textContent = '★';
    fav.title = '收藏';
    fav.addEventListener('click', function () {
      addFavorite(pane.dataset.url, title.textContent);
      fav.classList.add('on');
      setTimeout(function () { fav.classList.remove('on'); }, 700);
    });

    var close = document.createElement('button');
    close.className = 'mini';
    close.type = 'button';
    close.textContent = '×';
    close.title = '关闭';
    close.addEventListener('click', function () { closePane(pane); });

    var frame = document.createElement('iframe');
    frame.className = 'pane-frame';
    frame.setAttribute('referrerpolicy', 'no-referrer');
    frame.setAttribute('allow', 'fullscreen');
    frame.src = src;

    head.appendChild(dot);
    head.appendChild(title);
    if (badge) head.appendChild(badge);
    head.appendChild(fav);
    head.appendChild(close);
    pane.appendChild(head);

    // 外层页面是 https（UGREENlink / UGOS 桌面容器）时，浏览器会以混合内容
    // 和父页面 CSP 双重理由拦掉 iframe 里的 http 内网地址，直连模式必然白屏。
    // 与其让用户对着“该内容被屏蔽了”发呆，不如直接说明原因和替代方案。
    var warnText = notice;
    if (!warnText && !proxy && location.protocol === 'https:' && /^http:\/\//i.test(src)) {
      warnText = '当前外层页面是 https，浏览器不允许加载 http 内网地址（直连模式）。请在「网页应用」里把这一项改为代理模式。';
    }
    if (warnText) {
      var warn = document.createElement('div');
      warn.className = 'pane-warn';
      warn.textContent = warnText;
      pane.appendChild(warn);
    }

    pane.appendChild(frame);
    panesEl.appendChild(pane);
    pane.dataset.zoom = localStorage.getItem('nwg-zoom') || '1';
    applyZoom(pane, paneZoom(pane));

    // 代理内容与主页面同源，标题一般可读；直连时读不到就保留名称
    // 父页面在 iframe 上再加一层 window.open 拦截：代理内容与本页面同源，
    // 可以直接改写它的 open，交给本页面开新标签，飞牛桌面那个标签保持不动。
    frame.addEventListener('load', function () {
      // 代理模式里 iframe 是同源的，可以读出它当前所在的（被改写成干净路径的）地址，
      // 再用目标的 origin 还原成完整 URL 回填地址栏。
      try {
        var loc = frame.contentWindow.location;
        var path = (loc.pathname || '/') + (loc.search || '');
        // ?__nwg=<seg> 只是给 Service Worker 认路的标记。上游不可达时返回的是
        // 我们自己的错误页（或非 HTML），注入的净化脚本不会跑，标记就会留在
        // 地址栏上（http://1.2.3.4/?__nwg=aHR0… 这种）。这里统一兜底摘掉。
        if (path.indexOf('__nwg=') >= 0) {
          var clean = path.replace(/[?&]__nwg=[^&]*/, '').replace(/\?$/, '').replace(/\?&/, '?');
          try {
            frame.contentWindow.history.replaceState(null, '', clean + (loc.hash || ''));
          } catch (e2) {}
          path = clean;
        }
        // 绿联桌面点第三方应用，会把当前标签带进包装地址
        // /ugreen/v1/desktop/redirect?url=<base64>。这种地址没有意义（应用自己
        // 的接口全在它下面拼，必然 404），换成真实地址另开一个标签，这个标签关掉。
        if (/\/ugreen\/v1\/desktop\/redirect/i.test(path)) {
          var realURL = unwrapDesktopRedirect(path);
          if (realURL && realURL !== path) {
            setTimeout(function () {
              var np = addPane(realURL, { srcOrigin: pane.dataset.origin });
              if (np) activate(np);
              closePane(pane);
            }, 0);
            return;
          }
        }
        // 还在引导页（boot.html）等 Service Worker 接管时，地址栏不要跟着跳，
        // 否则会短暂显示 http://目标/boot.html?seg=...
        var isBoot = path.indexOf('boot.html') >= 0;
        if (BASE && path.indexOf(BASE + '/') === 0) path = path.slice(BASE.length);
        var marker = pane.dataset.seg ? '/api/p/' + pane.dataset.seg : '';
        if (marker && path.indexOf(marker) === 0) {
          path = path.slice(marker.length) || '/';
        }
        if (!isBoot && pane.dataset.origin && path.charAt(0) === '/') {
          var full = pane.dataset.origin + path;
          if (pane.dataset.url !== full) {
            pane.dataset.url = full;
            navRecord(pane, full);
            if (pane === activePane && document.activeElement !== urlInput) {
              urlInput.value = full;
              syncClearBtn();
            }
            renderTabs();
          }
        }
      } catch (e) {}
      try {
        var w = frame.contentWindow;
        if (w && !w.__nwgOpenHooked) {
          w.__nwgOpenHooked = true;
          w.open = function (u, n, f) {
            try {
              if (typeof u === 'string' && u && !/^(about:blank|javascript|data|blob):/i.test(u)) {
                // 不带 origin 限制：上游经常直接 open 自己的绝对地址（Unraid 终端
                // 就是这样），以前只接管同源，异源的被原生开窗，落到 172.30.x 空白页。
                // 只对"带协议的绝对地址"做标准化。根路径 / 相对路径绝不能拿
                // iframe 的 location 当基准——那是网关的干净路径，拼出来就是
                // "网关域名 + 上游路径"，必然 404。交给 openInNewTab 用本标签的
                // 上游 origin 去解析。
                var abs = u;
                if (/^[a-z][a-z0-9+.-]*:/i.test(u)) { try { abs = new URL(u).href; } catch (e1) { abs = u; } }
                openInNewTab(abs, pane);
                return w;
              }
              // 空窗 + 尺寸参数：先开空窗再赋 location 的写法（Unraid 终端、unraid
              // openTerminal）。返回假窗口把地址截下来，交给本应用标签栏。
              return ghostPane(pane);
            } catch (err) { /* 交给原生 */ }
            return frame.contentWindow;
          };
        }
      } catch (err) { /* 直连跨源，跳过 */ }

      var t = '';
      try {
        t = (frame.contentDocument && frame.contentDocument.title) || '';
      } catch (e) { t = ''; }
      if (t && t.trim() && !PLACEHOLDER_TITLES[t.trim()]) {
        pane.dataset.name = t.trim().slice(0, 60);
        title.textContent = pane.dataset.name;
        renderTabs();
      } else if (!pane.dataset.name) {
        // 桌面这类 SPA 首帧标题就是占位，先退回主机名，别让标签一直挂着“加载中”
        var hn = '';
        try { var u2 = new URL(pane.dataset.url); hn = u2.host; } catch (e) { hn = ''; }
        if (hn) { pane.dataset.name = hn; title.textContent = hn; renderTabs(); }
      }
      recordHistory(pane.dataset.url, pane.dataset.name);
      setTimeout(function () {
        try {
          var t2 = (frame.contentDocument && frame.contentDocument.title) || '';
          if (t2 && t2.trim() && !PLACEHOLDER_TITLES[t2.trim()]) {
            pane.dataset.name = t2.trim().slice(0, 60);
            title.textContent = pane.dataset.name;
            renderTabs();
          }
        } catch (e) {}
      }, 6000);
    });

    if (opts.focus !== false) activate(pane);
    syncEmpty();
    return pane;
  }

  // 地址栏/历史/应用卡片统一入口：解析 → 开标签（resolveURL 已处理主机与端口归属）
  function openFromInput(raw) {
    var url = normalize(raw);
    if (!url) return;
    var app = appFor(url);
    var pane = addPane(url, app ? { proxy: app.proxy !== false, name: app.name, ua: appUA(app) } : {});
    if (pane) activate(pane);
    urlInput.blur();
  }

  // ---------- 空状态 ----------
  var recentHidden = false;
  // 访问电脑版：默认开。上游按桌面 UA 对待（绿联云 9999、LuCI 都要求桌面 UA），
  // 关掉后按移动端 UA 访问，个别站点会切到手机版页面。开关用本域 cookie 传给后端。
  // 全局 UA：原生（浏览器自带，默认）/ 电脑 / 手机
  var uaMode = 'native';
  try {
    var _um = localStorage.getItem('nwg-ua-mode');
    if (_um === 'desktop' || _um === 'mobile' || _um === 'native') uaMode = _um;
    else if (localStorage.getItem('nwg-desktopUA') === '1') uaMode = 'desktop';
  } catch (e) {}
  try { recentHidden = localStorage.getItem('nwg-hideRecent') === '1'; } catch (e) {}
  if (recentWrap) recentWrap.classList.toggle('hidden', recentHidden);
  if (recentHide) {
    recentHide.addEventListener('click', function () {
      recentHidden = true;
      recentWrap.classList.add('hidden');
      try { localStorage.setItem('nwg-hideRecent', '1'); } catch (e) {}
    });
  }

  function renderRecent() {
    recentEl.innerHTML = '';
    if (recentHidden) return;
    api('/api/__nwg/history').then(function (list) {
      if (Array.isArray(list)) {
        // 老数据里可能已经存进了“加载中”这类占位标题，显示时一并滤掉
        list = list.filter(function (it) {
          var t = (it && it.title || '').trim();
          return !PLACEHOLDER_TITLES[t] && t.indexOf('正在接管') < 0;
        });
      }
      if (!Array.isArray(list) || list.length === 0) {
        recentEl.innerHTML = '<div class="recent-tip">还没有访问记录</div>';
        return;
      }
      list.slice(0, 6).forEach(function (item) {
        var chip = document.createElement('span');
        chip.className = 'chip';

        var open = document.createElement('button');
        open.type = 'button';
        open.className = 'chip-open';
        open.textContent = item.title || hostOf(item.url);
        open.title = item.url;
        open.addEventListener('click', function () { openFromInput(item.url); });
        chip.appendChild(open);

        var del = document.createElement('button');
        del.type = 'button';
        del.className = 'chip-x';
        del.setAttribute('aria-label', '删除这条记录');
        del.textContent = '×';
        del.addEventListener('click', function (e) {
          e.stopPropagation();
          api('/api/__nwg/history?url=' + encodeURIComponent(item.url), { method: 'DELETE' })
            .then(function () { renderRecent(); });
        });
        chip.appendChild(del);
        recentEl.appendChild(chip);
      });
    });
  }

  // ---------- 网页应用 ----------
  function initial(name) {
    var n = (name || '?').trim();
    return (n.charAt(0) || '?').toUpperCase();
  }

  // 新装/清空后自动带上两个常用入口（光猫、路由器），只需一次
  function seedDefaults(done) {
    var seed = [
      { name: '光猫', note: '', url: 'http://192.168.1.1', color: PALETTE[1], proxy: true, ua: 'native', mode: 'top' },
      { name: '路由器', note: '', url: 'http://192.168.1.1', color: PALETTE[6], proxy: true, ua: 'native', mode: 'top' }
    ];
    var i = 0;
    (function next() {
      if (i >= seed.length) { done(); return; }
      api('/api/__nwg/apps', { method: 'POST', body: JSON.stringify(seed[i++]) }).then(next, next);
    })();
  }

  function loadApps() {
    api('/api/__nwg/apps').then(function (list) {
      appsCache = Array.isArray(list) ? list : [];
      if (!appsCache.length && !localStorage.getItem('nwg-seeded')) {
        localStorage.setItem('nwg-seeded', '1');
        seedDefaults(loadApps);
        return;
      }
      renderApps();
    });
  }

  function renderApps() {
    appsEl.innerHTML = '';
    emptyHint.classList.toggle('hidden', appsCache.length > 0);

    appsCache.forEach(function (app) {
      var card = document.createElement('div');
      card.className = 'app';
      card.title = app.url;

      var more = document.createElement('button');
      more.className = 'app-more';
      more.type = 'button';
      more.textContent = '⋯';
      more.title = '编辑';
      more.addEventListener('click', function (e) {
        e.stopPropagation();
        openSheet(app);
      });

      var icon = document.createElement('span');
      icon.className = 'app-icon';
      icon.textContent = initial(app.name);
      icon.style.background = app.color || '#5b8def';

      var name = document.createElement('span');
      name.className = 'app-name';
      name.textContent = app.name || hostOf(app.url);

      var note = document.createElement('span');
      note.className = 'app-note';
      note.textContent = app.note || (app.proxy ? '经 NAS 转发' : '直连');

      card.appendChild(more);
      card.appendChild(icon);
      card.appendChild(name);
      card.appendChild(note);

      card.addEventListener('click', function () {
        addPane(app.url, { proxy: app.proxy !== false, name: app.name, ua: appUA(app) });
      });

      appsEl.appendChild(card);
    });
  }

  // ---------- 编辑页 ----------
  function paintPreview() {
    pvRow.style.setProperty('--pvbg', editColor);
    pvRow.style.setProperty('--pvfg', editColor);
    pvIcon.style.background = '#fff';
    pvIcon.style.color = editColor;
    pvIcon.textContent = initial(appName.value);
    pvName.textContent = appName.value.trim() || appAddr.value.trim() || '未命名';
  }

  function renderColors() {
    colorsEl.innerHTML = '';
    PALETTE.forEach(function (c) {
      var b = document.createElement('button');
      b.type = 'button';
      b.className = 'swatch' + (c === editColor ? ' on' : '');
      b.style.background = c;
      b.addEventListener('click', function () {
        editColor = c;
        renderColors();
        paintPreview();
      });
      colorsEl.appendChild(b);
    });
  }

  function openSheet(app) {
    editing = app || null;
    sheetTitle.textContent = app ? '编辑网页应用' : '新建网页应用';
    sheetDel.classList.toggle('hidden', !app);

    appName.value = app ? app.name : '';
    appNote.value = app ? (app.note || '') : '';
    appProxy.checked = app ? app.proxy !== false : true;
    var au = appUA(app);
    Array.prototype.forEach.call(document.getElementsByName('appUA'), function (r) {
      r.checked = (r.value === au);
    });
    editColor = (app && app.color) || PALETTE[1];

    var mode = app ? modeOf(app) : modeOf(null);
    if (modeTop) modeTop.checked = mode === 'top';
    if (modeInline) modeInline.checked = mode !== 'top';

    var url = app ? app.url : '';
    if (/^https:\/\//i.test(url)) {
      appScheme.value = 'https://';
      appAddr.value = url.slice(8);
    } else {
      appScheme.value = 'http://';
      appAddr.value = url.replace(/^http:\/\//i, '');
    }

    renderColors();
    paintPreview();
    sheet.classList.remove('hidden');
    if (!app) appName.focus();
  }

  function closeSheet() {
    sheet.classList.add('hidden');
    editing = null;
  }

  function collect() {
    var addr = appAddr.value.trim().replace(/^https?:\/\//i, '');
    if (!addr) return null;
    var url = appScheme.value + addr;
    var name = appName.value.trim() || hostOf(url);
    return {
      id: editing ? editing.id : '',
      name: name,
      url: url,
      note: appNote.value.trim(),
      color: editColor,
      proxy: appProxy.checked,
      ua: (function () {
        var r = document.querySelector('input[name="appUA"]:checked');
        return r ? r.value : 'native';
      })(),
      mode: (modeInline && modeInline.checked) ? 'inline' : 'top'
    };
  }

  addAppBtn.addEventListener('click', function () { openSheet(null); });
  sheetCancel.addEventListener('click', closeSheet);

  appName.addEventListener('input', paintPreview);
  appAddr.addEventListener('input', paintPreview);

  sheetOk.addEventListener('click', function () {
    var item = collect();
    if (!item) {
      appAddr.focus();
      return;
    }
    api('/api/__nwg/apps', { method: 'POST', body: JSON.stringify(item) }).then(function () {
      closeSheet();
      loadApps();
    });
  });

  sheetDel.addEventListener('click', function () {
    if (!editing) return;
    api('/api/__nwg/apps?id=' + encodeURIComponent(editing.id), { method: 'DELETE' }).then(function () {
      closeSheet();
      loadApps();
    });
  });

  // ---------- 布局 ----------
  function applyLayout() {
    panesEl.classList.toggle('split', layout === 'split');
    layoutLabel.textContent = layout === 'split' ? '切换为单栏' : '切换为并排';
  }

  // ---------- 全屏 ----------
  var fsBtn = document.getElementById('fsBtn');

  function isFullscreen() {
    return !!(document.fullscreenElement || document.webkitFullscreenElement);
  }

  function toggleFullscreen() {
    var el = document.documentElement;
    if (isFullscreen()) {
      (document.exitFullscreen || document.webkitExitFullscreen).call(document);
      return;
    }
    var req = el.requestFullscreen || el.webkitRequestFullscreen;
    if (!req) return;
    var p = req.call(el);
    if (p && p.catch) p.catch(function () {});
  }

  fsBtn.addEventListener('click', toggleFullscreen);

  var rotOn = localStorage.getItem('nwg-rot') === '1';
  applyRot();
  applyRot();

  // ---------- 缩放按钮 ----------
  // 点一下步进 10%，长按复位 100%
  function bindZoomBtn(btn, dir) {
    if (!btn) return;
    var timer = null, hold = false;
    btn.addEventListener('pointerdown', function () {
      hold = false;
      timer = setTimeout(function () { hold = true; applyZoom(activePane, 1); }, 700);
    });
    ['pointerup', 'pointercancel', 'pointerleave'].forEach(function (ev) {
      btn.addEventListener(ev, function () {
        if (timer) { clearTimeout(timer); timer = null; }
      });
    });
    btn.addEventListener('click', function () {
      if (hold) { hold = false; return; }
      stepZoom(dir);
    });
  }
  bindZoomBtn(document.getElementById('menuZoomOut'), -1);
  bindZoomBtn(document.getElementById('menuZoomIn'), 1);
  (function () {
    var v = document.getElementById('zoomLabel');
    if (v) v.addEventListener('click', function () { applyZoom(activePane, 1); });
    var r = document.getElementById('menuZoomReset');
    if (r) r.addEventListener('click', function () { applyZoom(activePane, 1); });
  })();

  // ---------- 横屏 ----------
  // 不依赖系统旋转锁：直接把整个界面顺时针转 90°，body 的宽高对调，
  // 页面因此拿到“更宽的视口”，UGOS 桌面这类横版界面才能整屏显示。
  var rotOn = localStorage.getItem('nwg-rot') === '1';

  function applyRot() {
    // 手机自己已经横过来了（或平板）就别再转一次，否则会转成“倒过来”的界面
    var need = rotOn && (window.innerHeight > window.innerWidth);
    document.body.classList.toggle('rot', need);
    var lb = document.getElementById('rotLabel');
    if (lb) lb.textContent = rotOn ? '退出横屏' : '横屏显示';
    var mb = document.getElementById('menuRot');
    if (mb) mb.classList.toggle('on', rotOn);
    try { localStorage.setItem('nwg-rot', rotOn ? '1' : '0'); } catch (e) {}
    setTimeout(function () { layoutVLayer(); syncZoomUI(); }, 0);
  }

  // ---------- 隐藏工具栏（沉浸查看） ----------
  // 收起后地址栏和标签栏都不占地方，页面拿到整屏高度；
  // 右上角留一个半透明小胶囊，点一下把工具栏收回来。
  var hideBtn = document.getElementById('hideBtn');
  var chromeRestore = document.getElementById('chromeRestore');

  function setChromeHidden(on) {
    document.body.classList.toggle('chrome-hide', !!on);
    if (chromeFade) { clearTimeout(chromeFade); chromeFade = null; }
    if (chromeRestore) chromeRestore.style.opacity = '';
    if (on && chromeRestore) {
      // 3 秒后淡到 30%，碰一下（pointerdown）立刻回满
      chromeFade = setTimeout(function () {
        chromeFade = null;
        chromeRestore.style.opacity = '0.3';
      }, 3000);
    }
    setTimeout(function () { layoutVLayer(); }, 0);
  }

  var chromeFade = null;
  if (chromeRestore) {
    ['pointerdown', 'touchstart'].forEach(function (ev) {
      chromeRestore.addEventListener(ev, function () {
        if (chromeFade) { clearTimeout(chromeFade); chromeFade = null; }
        chromeRestore.style.opacity = '1';
      }, { passive: true });
    });
  }

  if (hideBtn) hideBtn.addEventListener('click', function () { setChromeHidden(true); });
  if (chromeRestore) chromeRestore.addEventListener('click', function () { setChromeHidden(false); });

  function syncFsBtn() {
    var on = isFullscreen();
    fsBtn.classList.toggle('on', on);
    fsBtn.title = on ? '退出全屏' : '全屏';
    setChromeHidden(on);
  }

  document.addEventListener('fullscreenchange', syncFsBtn);
  document.addEventListener('webkitfullscreenchange', syncFsBtn);

  // ---------- 一键切代理 ----------
  // 同一个地址，代理 ⇄ 直连；换模式时按当前缩放和标题重建一个标签，原标签关掉。
  function toggleProxyActive() {
    if (!activePane) {
      // 没有打开的标签时，拿地址栏里的地址开一个直连/代理标签
      var v = urlInput.value.trim();
      if (!v) return null;
      var cur = localStorage.getItem('nwg-proxyDefault') === '0';
      localStorage.setItem('nwg-proxyDefault', cur ? '1' : '0');
      return addPane(v, { proxy: cur });
    }
    var url = activePane.dataset.url;
    var name = activePane.dataset.name;
    var wasProxy = activePane.dataset.proxy === '1';
    var z = paneZoom(activePane);
    var old = activePane;
    var np = addPane(url, { proxy: !wasProxy, name: name });
    if (!np) return null;
    applyZoom(np, z);
    closePane(old);
    activate(np);
    return np;
  }

  function syncProxyLabel() {
    var lb = document.getElementById('proxyLabel');
    if (!lb) return;
    var on = activePane ? activePane.dataset.proxy === '1' : true;
    lb.textContent = activePane
      ? (on ? '切换为直连' : '切换为代理模式')
      : '切换代理模式';
  }

  // ---------- 菜单 ----------
  function setMenu(open) {
    menu.classList.toggle('hidden', !open);
    menuBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
    if (!open) return;
    // 菜单高度按“当前可见区域”现算：横屏后 body 的高度是物理宽度，
    // 固定的 vh/vw 上限都会算错，结果菜单底部被屏幕边缘切掉。
    try {
      // 用布局尺寸而不是 getBoundingClientRect：横屏时 body 被旋转过，
      // 包围盒高度是“物理高度”，算出来会把可用空间少算一大截。
      var bodyH = document.body.offsetHeight;
      var topInBody = 0, el = menu;
      while (el && el !== document.body) { topInBody += el.offsetTop; el = el.offsetParent; }
      menu.style.maxHeight = Math.max(160, Math.round(bodyH - topInBody - 10)) + 'px';
    } catch (e) { /* 用 CSS 里的兜底值 */ }
  }

  // 绿联云等 App 的 WebView 里，overflow 容器的原生惯性滚动会被外层手势吃掉，
  // 这里给菜单补一套手动拖动滚动：竖屏按手指纵向，横屏（页面旋转 90°）按横向。
  (function menuTouchScroll() {
    var sx = 0, sy = 0, st = 0, active = false;
    menu.addEventListener('touchstart', function (e) {
      if (e.touches.length !== 1) return;
      var t = e.touches[0];
      sx = t.clientX; sy = t.clientY; st = menu.scrollTop; active = true;
    }, { passive: true });
    menu.addEventListener('touchmove', function (e) {
      if (!active || e.touches.length !== 1) return;
      var t = e.touches[0];
      var d = document.body.classList.contains('rot')
        ? (sx - t.clientX) * -1   // 横屏时页面被旋转 90°，手指方向要反号
        : (sy - t.clientY);
      if (Math.abs(d) > 4) {
        menu.scrollTop = st + d;
        if (e.cancelable) e.preventDefault();
        e.stopPropagation();
      }
    }, { passive: false });
    ['touchend', 'touchcancel'].forEach(function (ev) {
      menu.addEventListener(ev, function () { active = false; }, { passive: true });
    });
  })();

  function toggleMenu() {
    syncProxyLabel();
    syncZoomUI();
    setMenu(menu.classList.contains('hidden'));
  }

  menuBtn.addEventListener('click', function (e) {
    e.stopPropagation();
    toggleMenu();
  });

  function applyUA() {
    try { localStorage.setItem('nwg-ua-mode', uaMode); } catch (e) {}
    document.cookie = 'nwg_ua=' + uaMode + '; path=/; max-age=31536000';
    Array.prototype.forEach.call(document.querySelectorAll('[data-uaopt]'), function (b) {
      b.classList.toggle('on', b.dataset.uaopt === uaMode);
    });
  }
  applyUA();
  (function () {
    var rt = document.getElementById('rootTarget');
    var sv = document.getElementById('rootSave');
    var dlg = document.getElementById('rootDlg');
    var cfg = document.getElementById('menuRootCfg');
    var lab = document.getElementById('rootValLabel');
    var cancel = document.getElementById('rootCancel');
    if (!rt || !dlg || !cfg) return;
    function showLabel(v) {
      if (lab) lab.textContent = v ? v.replace(/^https?:\/\//, '') : '未设置';
    }
    function loadRoot() {
      fetch('/api/__nwg/root').then(function (r) { return r.json(); }).then(function (d) {
        var v = d && typeof d.root === 'string' ? d.root : '';
        rt.value = v;
        showLabel(v);
        var ug = document.getElementById('rootUG');
        if (ug) ug.checked = !!(d && d.ug);
      }).catch(function () {});
    }
    function openDlg() {
      dlg.classList.remove('hidden');
      setTimeout(function () { rt.focus(); }, 60);
    }
    function closeDlg() { dlg.classList.add('hidden'); }
    function saveRoot() {
      fetch('/api/__nwg/root', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ root: rt.value.trim(), ug: !!(document.getElementById('rootUG') || {}).checked })
      }).then(function (r) { return r.json(); }).then(function (d) {
        var v = d && typeof d.root === 'string' ? d.root : rt.value.trim();
        rt.value = v;
        showLabel(v);
        var ugEl = document.getElementById('rootUG');
        if (ugEl && d && typeof d.ug === 'boolean') ugEl.checked = d.ug;
        if (sv) { sv.textContent = '已保存'; setTimeout(function () { sv.textContent = '保存'; }, 1200); }
        if (v) {
          // 开了根路径：把 SW 摘掉，保证 "/" 原样落到目标站点
          navigator.serviceWorker.getRegistration().then(function (reg) { if (reg) reg.unregister(); });
        } else {
          var rg = navigator.serviceWorker.register((window.__NWG_BASE__ || '') + '/sw.js?v=0100', { scope: (window.__NWG_BASE__ || '') + '/' || '/' });
          if (rg && rg.then) rg.then(function () {
            navigator.serviceWorker.ready.then(function (r) {
              var w = navigator.serviceWorker.controller || (r && r.active);
              if (w) w.postMessage({ __nwg: 'app' });
            });
          });
        }
        setTimeout(closeDlg, 600);
      }).catch(function () {});
    }
    loadRoot();
    cfg.addEventListener('click', function (e) { e.stopPropagation(); openDlg(); });
    if (sv) sv.addEventListener('click', function (e) { e.stopPropagation(); saveRoot(); });
    if (cancel) cancel.addEventListener('click', function (e) { e.stopPropagation(); closeDlg(); });
    dlg.addEventListener('click', function (e) { if (e.target === dlg) closeDlg(); });
    rt.addEventListener('keydown', function (e) {
      if (e.key === 'Enter') { e.preventDefault(); saveRoot(); }
      if (e.key === 'Escape') { closeDlg(); }
    });
  })();
  (function () {
    var lb = document.getElementById('vMouseLabel');
    if (lb) lb.textContent = '虚拟鼠标：' + (vMouse ? '开' : '关');
  })();

  document.addEventListener('click', function (e) {
    var dlgEl = document.getElementById('rootDlg');
    if (dlgEl && dlgEl.contains(e.target)) return;
    if (!menu.contains(e.target) && !menuBtn.contains(e.target)) setMenu(false);
  });

  menu.addEventListener('click', function (e) {
    var ub = e.target.closest('[data-uaopt]');
    if (ub) {
      uaMode = ub.dataset.uaopt;
      applyUA();
      setMenu(false);
      Array.prototype.forEach.call(panesEl.querySelectorAll('.pane-frame'), function (f) { if (f.src) f.src = f.src; });
      return;
    }
    var btn = e.target.closest('button[data-act]');
    if (!btn) return;
    var act = btn.dataset.act;
    setMenu(false);

    if (act === 'back') {
      goBack();
    } else if (act === 'forward') {
      goForward();
    } else if (act === 'newApp') {
      openSheet(null);
    } else if (act === 'fav') {
      addCurrentAsApp();
    } else if (act === 'favList') {
      openDrawer('fav');
    } else if (act === 'history') {
      openDrawer('history');
    } else if (act === 'showRecent') {
      recentHidden = false;
      recentWrap.classList.remove('hidden');
      try { localStorage.removeItem('nwg-hideRecent'); } catch (e) {}
      renderRecent();
    } else if (act === 'vmouse') {
      vMouse = !vMouse;
      applyVMouse();
    } else if (act === 'toggleProxy') {
      toggleProxyActive();
    } else if (act === 'ugcred') {
      location.href = B('/__ui/ugcred');
    } else if (act === 'logout') {
      location.href = B('/logout');
    } else if (act === 'rotate') {
      rotOn = !rotOn;
      applyRot();
    } else if (act === 'fit') {
      fitZoom();
    } else if (act === 'layout') {
      layout = layout === 'split' ? 'single' : 'split';
      localStorage.setItem('nwg.layout', layout);
      applyLayout();
    } else if (act === 'clearCache') {
      clearCacheAndReload();
    } else if (act === 'closeAll') {
      panesEl.innerHTML = '';
      activePane = null;
      syncEmpty();
    }
  });

  // 清除缓存：Service Worker 的脚本和 Cache Storage 会长期驻留，
  // 升级后不换掉就会出现"装了新版但页面还是旧的"。这里把缓存、SW 注册、
  // SW 的归属库（IndexedDB nwg-sw）一起清掉，然后重载页面。
  // 注意不动 localStorage —— 收藏、历史和布局设置都在里面。
  function clearCacheAndReload() {
    var done = false;
    function reload() {
      if (done) return;
      done = true;
      location.reload();
    }
    try {
      var tasks = [];
      if (window.caches && caches.keys) {
        tasks.push(caches.keys().then(function (keys) {
          return Promise.all(keys.map(function (k) { return caches.delete(k); }));
        }));
      }
      if (navigator.serviceWorker && navigator.serviceWorker.getRegistrations) {
        tasks.push(navigator.serviceWorker.getRegistrations().then(function (rs) {
          return Promise.all(rs.map(function (r) { return r.unregister(); }));
        }));
      }
      tasks.push(new Promise(function (res) {
        try {
          var req = indexedDB.deleteDatabase('nwg-sw');
          req.onsuccess = req.onerror = req.onblocked = function () { res(); };
        } catch (e) { res(); }
      }));
      Promise.all(tasks).then(reload).catch(reload);
      setTimeout(reload, 1200);
    } catch (e) {
      reload();
    }
  }

  // ---------- 抽屉 ----------
  function openDrawer(mode) {
    drawerMode = mode;
    drawerTitle.textContent = mode === 'fav' ? '收藏夹' : '浏览历史';
    clearBtn.textContent = mode === 'fav' ? '清空收藏' : '清空历史';
    drawer.classList.remove('hidden');
    renderDrawer();
  }

  function closeDrawer() { drawer.classList.add('hidden'); }

  function renderDrawer() {
    drawerList.innerHTML = '<li class="empty-tip">载入中…</li>';
    var path = drawerMode === 'fav' ? '/api/__nwg/fav' : '/api/__nwg/history';
    api(path).then(function (list) {
      if (!Array.isArray(list) || list.length === 0) {
        drawerList.innerHTML = '<li class="empty-tip">' +
          (drawerMode === 'fav' ? '还没有收藏' : '还没有记录') + '</li>';
        return;
      }
      drawerList.innerHTML = '';
      list.forEach(function (item) {
        var li = document.createElement('li');

        var main = document.createElement('div');
        main.className = 'li-main';

        var t = document.createElement('div');
        t.className = 'li-title';
        t.textContent = item.title || item.name || item.url;

        var s = document.createElement('div');
        s.className = 'li-sub';
        s.textContent = item.url;

        main.appendChild(t);
        main.appendChild(s);
        li.appendChild(main);

        if (drawerMode === 'fav') {
          var del = document.createElement('button');
          del.className = 'li-del';
          del.type = 'button';
          del.textContent = '×';
          del.title = '删除';
          del.addEventListener('click', function (ev) {
            ev.stopPropagation();
            api('/api/__nwg/fav?url=' + encodeURIComponent(item.url), { method: 'DELETE' })
              .then(renderDrawer);
          });
          li.appendChild(del);
        } else {
          // 历史同样支持单条删除（后端 DELETE /api/__nwg/history?url=）
          var hdel = document.createElement('button');
          hdel.className = 'li-del';
          hdel.type = 'button';
          hdel.textContent = '×';
          hdel.title = '删除这条记录';
          hdel.addEventListener('click', function (ev) {
            ev.stopPropagation();
            api('/api/__nwg/history?url=' + encodeURIComponent(item.url), { method: 'DELETE' })
              .then(function () { renderDrawer(); renderRecent(); });
          });
          li.appendChild(hdel);
        }

        li.addEventListener('click', function () {
          closeDrawer();
          var pane = addPane(item.url);
          if (pane) activate(pane);
        });

        drawerList.appendChild(li);
      });
    });
  }

  document.getElementById('drawerClose').addEventListener('click', closeDrawer);

  clearBtn.addEventListener('click', function () {
    if (drawerMode === 'fav') {
      api('/api/__nwg/fav').then(function (list) {
        (list || []).forEach(function (it) {
          api('/api/__nwg/fav?url=' + encodeURIComponent(it.url), { method: 'DELETE' });
        });
        setTimeout(renderDrawer, 250);
      });
    } else {
      api('/api/__nwg/history', { method: 'DELETE' }).then(renderDrawer);
    }
  });

  // ---------- 加入网页应用 ----------
  // 原来是「收藏当前地址」：收藏夹平时没人翻，而把当前页一键变成网页应用卡片
  // 用处大得多——下次从空白页/桌面点一下就开，名称、颜色后续都能在编辑页改。
  function currentUrl() {
    if (activePane && activePane.dataset.url) return activePane.dataset.url;
    return urlInput.value.trim();
  }

  function addCurrentAsApp() {
    var raw = currentUrl();
    if (!raw) { openSheet(null); return; }        // 没有地址时退化成新建
    var url = normalize(raw);
    var dup = null;
    for (var i = 0; i < appsCache.length; i++) {
      if (appsCache[i].url === url) { dup = appsCache[i]; break; }
    }
    if (dup) { openSheet(dup); return; }          // 已经在列表里，直接打开编辑页
    var defName = (activePane && activePane.dataset.name) || hostOf(url) || url;
    var name = window.prompt('应用名称', defName);
    if (name === null) return;
    api('/api/__nwg/apps', {
      method: 'POST',
      body: JSON.stringify({
        id: '',
        name: name || hostOf(url),
        url: url,
        note: '',
        color: PALETTE[1],
        proxy: true,
        ua: (activePane && activePane.dataset.ua) || 'native'
      })
    }).then(loadApps);
  }

  // ---------- 收藏 ----------
  function addFavorite(url, presetName) {
    var name = window.prompt('收藏名称', presetName || hostOf(url) || url);
    if (name === null) return;
    api('/api/__nwg/fav', {
      method: 'POST',
      body: JSON.stringify({ name: name || hostOf(url), url: url })
    });
  }

  // ---------- 绑定 ----------
  function syncClearBtn() {
    clearInput.classList.toggle('hidden', !urlInput.value.trim());
  }

  urlInput.addEventListener('input', syncClearBtn);

  clearInput.addEventListener('click', function () {
    urlInput.value = '';
    syncClearBtn();
    urlInput.focus();
  });

  addrForm.addEventListener('submit', function (e) {
    e.preventDefault();
    openFromInput(urlInput.value);
  });

  // 标签栏右侧的「＋」：开一个空白标签，光标落到地址栏
  tabAddBtn.addEventListener('click', function () {
    showHome();
    urlInput.focus();
  });

  // 地址栏失焦后，如果没输入新内容，就回显当前标签的地址
  urlInput.addEventListener('blur', function () {
    if (!urlInput.value.trim() && activePane) {
      urlInput.value = activePane.dataset.url || '';
      syncClearBtn();
    }
  });

  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape') {
      setMenu(false);
      closeDrawer();
      if (!sheet.classList.contains('hidden')) closeSheet();
    }
    if (e.key === 'l' && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      urlInput.focus();
      urlInput.select();
    }
  });

  // ---------- 被代理页面要求开新标签 ----------
  // from 是发起请求的那个标签（飞牛桌面），保留它，另开一个新标签承载目标页。
  // 从代理路径反推它的上游 origin：/api/p/<seg>/xxx → seg → origin。
  // 相册/文件管理这类应用是上游页面自己 window.open 出来的，它给过来的可能只是
  // 一条代理路径（甚至不带 abs），没有这一步就只能拿本应用的地址当基准去拼，
  // 拼出来是 http://<NAS>:21010/p 这种「指向自己」的错误地址 → “无法连接目标设备”。
  function originFromProxyPath(p) {
    try {
      var m = String(p || '').match(/^\/api\/p\/([A-Za-z0-9_-]+)/);
      if (!m) return null;
      var s = m[1].replace(/-/g, '+').replace(/_/g, '/');
      while (s.length % 4) s += '=';
      var raw = decodeURIComponent(escape(atob(s)));
      if (raw.indexOf('d|') === 0) raw = raw.slice(2);
      var o = new URL(raw);
      var rest = String(p).slice(m[0].length) || '/';
      if (rest.charAt(0) !== '/') rest = '/' + rest;
      return { origin: o.origin, rest: rest };
    } catch (e) {
      return null;
    }
  }

  // 只存在于 JS 里的“新窗口”：上游先 open 一个空窗，再把 location 赋过去。
  // 真开窗在绿联这类容器里会顶掉内网浏览器本身，所以把那次赋值截下来，
  // 改用本应用自己的标签栏打开——原标签保持不动，随时能回来。
  function ghostPane(pane) {
    var done = false;
    function go(v) {
      if (done) return;
      if (typeof v !== 'string' || !v) return;
      if (/^(about|javascript|data|blob):/i.test(v)) return;
      done = true;
      openInNewTab(v, pane);
    }
    var loc = { assign: go, replace: go };
    try { Object.defineProperty(loc, 'href', { get: function () { return 'about:blank'; }, set: go, configurable: true }); } catch (e) {}
    var g = { closed: false, name: '', focus: function () {}, blur: function () {}, print: function () {}, close: function () { g.closed = true; } };
    try { Object.defineProperty(g, 'location', { get: function () { return loc; }, set: go, configurable: true }); } catch (e) {}
    return g;
  }

  function openInNewTab(relURL, from) {
    var base = from && from.dataset.url;
    var proxy = from ? from.dataset.proxy !== '0' : true;
    var full = relURL;
    // 绝对地址一律交给唯一的地址入口 resolveURL 归一，这里不再自己拼一套：
    // 两处各拼一套，就是"修一处坏一处"的来源。
    // 唯一规则：主机取发起方、端口与协议取上游自己写的（见 resolveURL 第 3 步）。
    if (/^https?:\/\//i.test(String(relURL))) {
      var fixed = resolveURL(relURL, { srcOrigin: base });
      if (fixed) relURL = fixed;
    }
    // 基准地址若指向本应用自己的域名（手机端是 app-xxxx.ugapp.link 这种 relay），
    // 它不能当上游基准用：拿它拼出来的 /p 会落到 relay 的根上。这时改用这个标签
    // 记着的 seg 还原真正的上游 origin。
    try {
      if (base && new URL(base).host === location.host && from && from.dataset.seg) {
        var bySeg = originFromProxyPath('/api/p/' + from.dataset.seg + '/');
        if (bySeg) base = bySeg.origin;
      }
    } catch (e0) { /* 忽略 */ }
    // 传进来的本身就是代理路径时，先按 seg 还原上游 origin，别拿本应用地址当基准。
    var viaProxy = originFromProxyPath(relURL);
    if (viaProxy) {
      return addPane(viaProxy.origin + viaProxy.rest, { proxy: proxy, srcOrigin: base });
    }
    if (!base || base.indexOf('/api/p/') === 0) {
      // 没有可用的上游基准就别拼了：宁可不开，也不要拼出一个指向自己的地址。
      var loose = String(relURL);
      if (!/^https?:\/\//i.test(loose)) return null;
      return addPane(loose, { proxy: proxy, srcOrigin: base });
    }
    try {
      // 上游页面发来的是它自己的路径，要拼回上游的 origin；pathname 自带前导 /，
      // 拼接时不会再出现 “21010p” 这种缺斜杠的地址。
      var u = new URL(relURL, base);
      var bu = new URL(base);
      // 目标带了完整 origin 且和父标签不同（同主机换端口、或干脆换主机）时，
      // 不能被父标签的 origin 覆盖：按它自己的 origin 开，代理的 seg 会自动换成
      // 那个 origin 的编码，端口不同也能正常转过去。
      var ownOrigin = /^https?:\/\//i.test(String(relURL)) && u.origin !== bu.origin;
      full = (ownOrigin ? u.origin : bu.origin) +
             (u.pathname.charAt(0) === '/' ? u.pathname : '/' + u.pathname) + u.search + u.hash;
    } catch (err) {
      return null;
    }
    return addPane(full, { proxy: proxy, srcOrigin: base });
  }

  window.addEventListener('message', function (e) {
    if (e.origin !== location.origin) return;
    var d = e.data || {};
    if (d.__nwg !== 'open' || typeof d.url !== 'string') return;
    // 上游页面在消息里带上自己的 origin（o）与代理前缀（p，含 seg）：
    // 谁点的图标就用谁的主机，与"最近用了哪个面板"无关。
    var msgProxy = originFromProxyPath(typeof d.p === 'string' ? d.p : '');
    var srcOrigin = msgProxy ? msgProxy.origin
      : (typeof d.o === 'string' && /^https?:\/\//i.test(d.o) ? d.o : null);
    // 代理路径最可靠：里面就写着上游 origin
    var viaProxy = originFromProxyPath(d.url) || originFromProxyPath(d.abs);
    if (viaProxy) {
      addPane(viaProxy.origin + viaProxy.rest, { proxy: true, ua: 'native', srcOrigin: srcOrigin });
      return;
    }
    var pick = (typeof d.abs === 'string' && /^https?:\/\//i.test(d.abs)) ? d.abs
             : (typeof d.url === 'string' && /^https?:\/\//i.test(d.url)) ? d.url
             : (typeof d.url === 'string' && d.url ? d.url : null);
    if (pick) { addPane(pick, { proxy: true, ua: 'native', srcOrigin: srcOrigin }); return; }
  });

  applyLayout();
  syncZoomUI();
  loadApps();
  syncEmpty();
})();
