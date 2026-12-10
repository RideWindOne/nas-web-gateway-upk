// 上游页面里的“新窗口”出口，只办一件事：把网关域名下的目标改写成 boot.html 中转。
//
// 为什么必须换路由：新标签的第一帧不受 Service Worker 控制，浏览器直接按 URL 去
// 请求。上游页面里 target=_blank / window.open('/webterminal') 出来的地址就是
// 网关域名下的上游路径，到了服务器只会 404（或者被当成网关自己的页面）。
// 只有先落在 boot.html（服务器直发、一定 200），由它等 SW 接管后再跳到
// 干净路径，新标签才能拿到正确的上游页面。
//
// 判定“是不是本站”只看 hostname，不看端口和协议：上游看不到内网地址，只能把
// 网关域名 + 端口（…:18880、…:10000）写进链接，它们的 origin 与网关不同，
// 但依然是“我们这套代理之下的地址”，必须走代理，否则新标签会直连那个端口。
// 真正的第三方面域名（hostname 不同）一律不动。
(function () {
  // seg 来自本脚本自己的 src（后端注入时写成 /api/__nwg/paneshim.js?seg=…），
  // 不是页面地址栏——页面地址栏上是 __nwg，读错了整个 shim 就静默失效，
  // 新窗口于是直连上游端口。
  var seg = '';
  try {
    var src = (document.currentScript && document.currentScript.src) || '';
    seg = new URL(src, location.href).searchParams.get('seg') || '';
  } catch (e) { /* 忽略 */ }
  if (!seg) {
    try { seg = new URLSearchParams(location.search).get('__nwg') || ''; } catch (e2) { /* 忽略 */ }
  }
  if (!seg) return;

  function toBoot(u) {
    try {
      if (!u) return null;
      var a = new URL(u, location.href);
      if (a.hostname.toLowerCase() !== location.hostname.toLowerCase()) return null;
      if (a.pathname.indexOf('/api/') === 0 || a.pathname.indexOf('/boot.html') === 0) return null;
      // to=完整目标：端口/协议由它带过去，boot.html 再按“主机取发起方、
      // 端口与协议取目标”归一，和 app.js 的 resolveURL 同一条规则。
      return '/boot.html?seg=' + encodeURIComponent(seg) +
        '&path=' + encodeURIComponent(a.pathname + a.search + a.hash) +
        '&to=' + encodeURIComponent(a.href);
    } catch (e) { return null; }
  }

  var open = window.open;
  window.open = function (u) {
    var b = toBoot(u);
    if (b) return open.apply(window, [b]);
    return open.apply(window, arguments);
  };

  document.addEventListener('click', function (ev) {
    if (ev.defaultPrevented || ev.button !== 0 || ev.metaKey || ev.ctrlKey || ev.shiftKey || ev.altKey) return;
    var n = ev.target;
    while (n && n.nodeType === 1 && n.tagName !== 'A') n = n.parentNode;
    if (!n || n.tagName !== 'A') return;
    var h = n.getAttribute('href');
    if (!h || h.charAt(0) === '#' || /^(javascript|mailto|tel):/i.test(h)) return;
    var t = (n.getAttribute('target') || '').toLowerCase();
    if (t !== '_blank' && t !== '_new') return;
    var b = toBoot(h);
    if (!b) return;
    ev.preventDefault();
    ev.stopPropagation();
    open.call(window, b);
  }, true);
})();
