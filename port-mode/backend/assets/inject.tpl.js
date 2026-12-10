// 被代理页面的运行时注入脚本（单一版本，不再叠补丁）。
// 规则只有两处定义：
//   1) resolve(u)  —— 唯一地址归一函数，所有出口都只调它
//   2) INSTALLERS  —— 出口表，一个出口一行安装器
// 加新出口 = 表里加一行；改地址规则 = 只改 resolve()。
(function(){try{

var VER="__NWG_VER__";
var P="__NWG_PREFIX__",O="__NWG_ORIGIN__",UAMODE="__NWG_UA_MODE__",B="__NWG_BASE__",M="__NWG_MOUNT__",CLEAN=__NWG_CLEAN__,AUTH=__NWG_AUTH__,RC=__NWG_RC__;

// ---------- 0.1 路由补偿（按上游白名单开启，见 NWG_RC_HOSTS） ----------
// 上游 SPA（飞牛 fnOS 这类 Vite 应用）用 location.pathname 算路由，看到的是
// /api/p/<seg>/ 前缀路径，解析不出页面就弹自己的“没有装入页面”占位页。
// 这里在不改服务端路由的前提下，把文档 URL 换回干净路径：地址栏与 pathname
// 都不再带前缀，SPA 算出正确路由；页面内部所有出口仍走 resolve() 补前缀，
// 所以请求不会漏到网关根上。
// 只在“前缀模式（inner/整页）”生效；docker 与 tab 方式本来就正常，不碰。
if(RC&&P){
try{
var _rcPath=location.pathname||"";
if(_rcPath.indexOf(P)===0){
var _rcClean=_rcPath.slice(P.length)||"/";
if(_rcClean.charAt(0)!=="/")_rcClean="/"+_rcClean;
if(_rcClean==="/index.html"||_rcClean==="/index.htm")_rcClean="/";
history.replaceState(history.state,"",_rcClean+location.search+location.hash);
}
}catch(e){}
}

// ---------- 0. 诊断回传 ----------
// 手机 WebView 没有开发者工具：白屏到底是"脚本没跑"，还是"跑一半崩了"，
// 还是"画布画不出来"，只能靠这几条回传给服务端日志看。
try{
var _bz=function(d){try{var s=JSON.stringify(d);s=s.length>880?s.slice(0,880):s;
if(navigator.sendBeacon){try{var r=navigator.sendBeacon((M||"")+"/api/__nwg/err",s);if(r)return;}catch(e){}}
var _i=new Image();_i.src=(M||"")+"/api/__nwg/err?m="+encodeURIComponent(s);}catch(e){}};
window.addEventListener("error",function(e){try{
_bz({k:"err",m:String(e.message||"").slice(0,150),s:String(e.filename||"").slice(0,110),l:e.lineno,c:e.colno,
st:String((e.error&&e.error.stack)||"").slice(0,240)});}catch(x){}},true);
window.addEventListener("unhandledrejection",function(e){try{
_bz({k:"rej",m:String((e.reason&&(e.reason.message||e.reason))||"").slice(0,170),
st:String((e.reason&&e.reason.stack)||"").slice(0,240)});}catch(x){}});
try{var _cv=document.createElement("canvas");var _gl=_cv.getContext("webgl2")||_cv.getContext("webgl")||_cv.getContext("experimental-webgl");
var _cv2=document.createElement("canvas");var _c2=_cv2.getContext("2d");
_bz({k:"boot",v:VER,p:String(location.pathname).slice(0,90),iw:window.innerWidth,ih:window.innerHeight,
gl:_gl?1:0,c2:_c2?1:0,dpr:window.devicePixelRatio||0,tp:(window.top===window.self)?1:0,
ua:String(navigator.userAgent).slice(0,110)});}catch(e){}
}catch(e){}
// SELF = 本应用内的"页面地址前缀"。
// 前缀模式：/app/naswebgateway/api/p/<seg>（页面地址本身就带代理前缀）
// 干净模式（SW 接管）：/app/naswebgateway（页面地址是上游真实路径，前缀只用来兜 scope）
var SELF=CLEAN?M:P;
// PB = 显式代理前缀（含挂载前缀的 /api/p/<seg>）。页面地址与请求都优先用它：
// 干净模式（SW 接管）下 SELF 只有挂载前缀，一旦新窗口/新标签没被 SW 接管，
// 只带挂载前缀的地址会落到 nginx 自己的路由上 → 飞牛/Unraid 的兜底 404。
var PB=P||SELF||"";
var DUA="Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";
var MUA="Mozilla/5.0 (Linux; Android 13; SM-S918B) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36";

// ---------- 1. UA 标识（native 默认 = 浏览器自带，不覆盖） ----------
try{var _def=function(o,k,v){try{Object.defineProperty(o,k,{get:function(){return v;},configurable:true});}catch(e){}};
if(UAMODE==="desktop"){
_def(Navigator.prototype,"userAgent",DUA);
_def(Navigator.prototype,"appVersion",DUA.replace("Mozilla/",""));
_def(Navigator.prototype,"platform","Win32");
_def(Navigator.prototype,"vendor","Google Inc.");
_def(Navigator.prototype,"maxTouchPoints",0);
try{var _uad={brands:[{brand:"Chromium",version:"131"},{brand:"Google Chrome",version:"131"},{brand:"Not_A Brand",version:"24"}],mobile:false,platform:"Windows"};
_uad.getHighEntropyValues=function(){return Promise.resolve({architecture:"x86",bitness:"64",brands:_uad.brands,mobile:false,platform:"Windows",platformVersion:"10.0.0",uaFullVersion:"131.0.0.0",model:"",fullVersionList:_uad.brands});};
_uad.toJSON=function(){return{brands:_uad.brands,mobile:false,platform:"Windows"};};
_def(Navigator.prototype,"userAgentData",_uad);}catch(e){}
}else if(UAMODE==="mobile"){
_def(Navigator.prototype,"userAgent",MUA);
_def(Navigator.prototype,"appVersion",MUA.replace("Mozilla/",""));
_def(Navigator.prototype,"platform","Linux armv8l");
_def(Navigator.prototype,"vendor","Google Inc.");
}
}catch(e){}


var _base=null,_bhost="";try{_base=new URL(O);_bhost=_base.hostname;}catch(e){}
function isLan(h){return /^(10\.|127\.|192\.168\.|172\.(1[6-9]|2\d|3[01])\.|169\.254\.)/.test(h||"");}
function enc(s){try{return btoa(s).replace(/\+/g,"-").replace(/\//g,"_").replace(/=+$/,"");}catch(e){return "";}}
function segFor(o){return (M||"")+"/api/p/"+enc((UAMODE==="desktop"?"d|":"")+o);}

// ---------- 2. 唯一地址归一 ----------
// 绿联第三方应用只肯吐 *.ugapp.link:<端口> 这种公网中继地址，局域网/DDNS 下打不开，
// 先统一换成本机同端口，再往下走其余规则。
var RE_UG=/https?:\\?\/\\?\/[^"'\s]*?ugapp\.link:(\d{2,5})/gi;
function unrelay(u){try{if(typeof u==="string"&&u.length>10&&u.toLowerCase().indexOf("ugapp.link")>=0){u=u.replace(RE_UG,"http://127.0.0.1:$1").replace(/\\\//g,"/");}}catch(e){}return u;}
function resolve(u){
u=unrelay(u);
if(typeof u!=="string"||!u.length)return u;
if(u.charAt(0)==="#"||u.indexOf("data:")===0||u.indexOf("blob:")===0||u.indexOf("javascript:")===0)return u;
// (a) 绝对地址：桌面会把应用的相对地址按"当前页面 origin"补成绝对地址，而这个 origin
//     是网关自己，不换算就会自己代理自己 → 一路打回网关 → 白窗。
if(/^https?:\/\//i.test(u)){
try{var x=new URL(u);
if(location.origin&&x.origin===location.origin){if(x.pathname.indexOf("/api/p/")===0)return u;if(SELF&&x.pathname.indexOf(SELF)===0)return u;if(P&&x.pathname.indexOf(P)===0)return u;if(M&&(x.pathname===M||x.pathname.indexOf(M+"/")===0))return u;return PB+x.pathname+x.search+x.hash;}
// 上游页面常用 location.hostname 拼应用地址：主机名变成网关自己，端口却是
// 目标应用的端口（思源 :6806、Lucky :16601）。照原样打开就打到网关这台机器的
// 那个端口上 —— 要么连不上，要么连到另一台设备的同名服务。这里把主机名换回
// 当前上游的主机，端口保持目标自己的。
var gwPort=location.port||(location.protocol==="https:"?"443":"80");
// unrelay 把 *.ugapp.link:<端口> 换成本机同端口，但本机 127.0.0.1:<别人的端口> 是
// 连不通的（QWRT 的 ttyd :7681 就是这样被打成 /api/p/<127.0.0.1:7681>/）。所以下面
// 把"回环 + 非网关端口"也按同一规则换回当前上游主机，端口保持目标自己的。
if(_bhost&&(x.hostname===location.hostname||x.hostname==="127.0.0.1"||x.hostname==="localhost")&&x.port&&x.port!==gwPort){return segFor(x.protocol+"//"+_bhost+":"+x.port)+x.pathname+x.search+x.hash;}
if(_base&&x.host===_base.host){u=x.pathname+x.search+x.hash;}
else if(_bhost&&x.hostname===_bhost){return segFor(x.protocol+"//"+x.host)+x.pathname+x.search+x.hash;}
else if(isLan(x.hostname)){return segFor(x.protocol+"//"+x.host)+x.pathname+x.search+x.hash;}
else return u;
}catch(e){return u;}
}
if(u.indexOf(O)===0){u=u.slice(O.length)||"/";}
// (b) 相对地址：按上游文档目录折算，别跨出前缀变成 /api/p/x → 400（IPC 白屏）。
if(u.charAt(0)==="."||(u.charAt(0)!=="/"&&!/^[a-z][a-z0-9+.-]*:/i.test(u))){
try{var r=new URL(u,"http://nwg/"+String(B||"").replace(/^\/+/,""));
if(r.pathname.indexOf("/api/p/")===0)return r.pathname+r.search+r.hash;
return SELF+r.pathname+r.search+r.hash;}catch(e){return u;}
}
if(u.charAt(0)!=="/"||u.charAt(1)==="/")return u;
if(u.indexOf("/api/__nwg/")===0)return u;                                        // 网关自身接口，永远不套上游前缀
if(u.indexOf("/api/p/")===0)return u;                                         // 任何已带代理前缀的地址，绝不套第二层
if(M&&(u===M||u.indexOf(M+"/")===0))return u;                                  // 已经是网关自己的带前缀地址，绝不能再套一层
if(u===SELF||u.indexOf(SELF+"/")===0)return u;
if(P&&(u===P||u.indexOf(P+"/")===0))return u;
return PB+u;}

// 导航目标：返回 null 表示"不归我们管，走浏览器默认行为"
function rel(u){try{var a=new URL(u,location.href);if(a.pathname.indexOf("/api/")===0)return null;
if(a.origin!==location.origin&&a.origin!==O){if(!((_bhost&&a.hostname===_bhost)||isLan(a.hostname)))return null;return resolve(a.href);}
var r=a.pathname+a.search+a.hash;
if(r.indexOf("/api/p/")===0)return r;
if(P&&r.indexOf(P)===0)return r;
if(M&&(r===M||r.indexOf(M+"/")===0))return r;   // 干净路径（只带挂载前缀）保持原样，绝不再加一层 PB
return PB+r;}catch(e){return null;}}
function tell(u){try{if(window.parent&&window.parent!==window){window.parent.postMessage({__nwg:"open",url:u,o:O,p:SELF},location.origin);return true;}}catch(e){}return false;}
try{window.__nwgFix=resolve;}catch(e){}

// ---------- 3. 出口表 ----------
// 每个出口只做一件事：把地址交给 resolve()。顺序无关，互不覆盖。
function hookFetch(){
var of=window.fetch;if(!of)return;
window.fetch=function(i,o){try{if(typeof i==="string")i=resolve(i);else if(i&&i.url){var n=resolve(i.url);if(n!==i.url)i=new Request(n,i);}}catch(e){}return of.call(this,i,o);};}

function hookXHR(){
var ox=XMLHttpRequest.prototype.open;
XMLHttpRequest.prototype.open=function(m,u){try{arguments[1]=resolve(u);}catch(e){}return ox.apply(this,arguments);};}

function hookBeacon(){
if(!navigator.sendBeacon)return;
var ob=navigator.sendBeacon.bind(navigator);
navigator.sendBeacon=function(u,d){return ob(resolve(u),d);};}

// 长连接类：WebSocket 要带协议和网关 host，其余（EventSource/Worker）是路径型
function ctor(n,u2){
var O2=window[n];if(!O2)return;
var W=function(u,o){try{if(typeof u==="string")u=u2(u);}catch(e){}return new O2(u,o);};
W.prototype=O2.prototype;
["CONNECTING","OPEN","CLOSING","CLOSED"].forEach(function(k){if(O2[k]!==undefined)W[k]=O2[k];});
window[n]=W;}

function isLoop(h){return h==="127.0.0.1"||h==="localhost"||h==="::1"||h==="[::1]";}
function wsPref(){if(P&&P.indexOf("/api/p/")===0)return P;try{var b=btoa(O).replace(/\+/g,"-").replace(/\//g,"_").replace(/=+$/,"");return (M||"")+"/api/p/"+b;}catch(e){return P||"";}}
function wsUrl(u){
try{_bz({k:"wsU",u:String(u).slice(0,120)});}catch(e){}
var a=u;if(u.indexOf("ws")!==0)a=(location.protocol==="https:"?"wss://":"ws://")+location.host+(u.charAt(0)==="/"?u:"/"+u);
var x=new URL(a,location.href);
// 上游页面（尤其 iframe 里靠 location.hostname 拼地址的终端）会把 ws 目标写成回环地址，
// 浏览器直连回环必失败且不经过网关；把它换回当前页面 host，路径仍是 /api/p/<seg>/ws。
if(isLoop(x.hostname)){x.host=location.host;if(location.protocol==="https:"&&x.protocol==="ws:")x.protocol="wss:";else if(location.protocol!=="https:"&&x.protocol==="wss:")x.protocol="ws:";}
if(x.pathname.indexOf("/api/p/")!==0){var SP=wsPref();if(x.pathname.indexOf(SP)!==0)x.pathname=SP+(x.pathname.charAt(0)==="/"?x.pathname:"/"+x.pathname);}
return x.toString();}

function hookWebSocket(){ctor("WebSocket",function(u){var r=wsUrl(u);try{_bz({k:"wsR",r:String(r).slice(0,150)});}catch(e){}return r;});}

// 页面内脚本报错一律回传，否则只会表现为"点了没反应"。
function hookErrors(){
try{window.addEventListener("error",function(e){try{_bz({k:"err",m:String(e.message).slice(0,140),f:String(e.filename||"").slice(-70),l:e.lineno,c:e.colno});}catch(x){}});}catch(e){}
try{window.addEventListener("unhandledrejection",function(e){try{_bz({k:"rej",m:String((e.reason&&e.reason.message)||e.reason).slice(0,140)});}catch(x){}});}catch(e){}
try{window.addEventListener("hashchange",function(){try{_bz({k:"hash",h:String(location.hash).slice(0,100)});}catch(x){}});}catch(e){}
}
function hookEventSource(){ctor("EventSource",function(u){var x=new URL(resolve(u),location.href);
if(x.pathname.indexOf(P)!==0)x.pathname=P+(x.pathname.charAt(0)==="/"?x.pathname:"/"+x.pathname);
return x.pathname+x.search;});}
function hookWorker(){ctor("Worker",resolve);}
function hookSharedWorker(){ctor("SharedWorker",resolve);}

function hookImportScripts(){
try{if(typeof importScripts==="function"){var _is=importScripts;window.importScripts=function(){var a=[].slice.call(arguments);for(var i=0;i<a.length;i++){try{a[i]=resolve(a[i]);}catch(e){}}return _is.apply(this,a);};}}catch(e){}}

// 表单：action 指向别的设备/端口时直接提交就跳出代理
function hookForm(){
try{var _sub=HTMLFormElement.prototype.submit;
HTMLFormElement.prototype.submit=function(){try{var a=this.getAttribute("action");if(a){var nv=resolve(a);if(nv!==a)this.setAttribute("action",nv);}}catch(e){}return _sub.apply(this,arguments);};}catch(e){}
try{document.addEventListener("submit",function(ev){var f=ev.target;if(!f||f.tagName!=="FORM")return;try{var a=f.getAttribute("action");if(!a)return;var nv=resolve(a);if(nv!==a)f.setAttribute("action",nv);}catch(e){}},true);}catch(e){}}

// history：带前缀的先剥（飞牛会把前缀塞给前端路由）、无 SW 时才补回
function hookHistory(){
try{["pushState","replaceState"].forEach(function(m){var o=history[m];if(!o)return;
history[m]=function(st,t,u){try{if(typeof u==="string"&&u){
if(u.indexOf("/api/p/")>=0)u=u.replace(/\/api\/p\/[A-Za-z0-9_-]+/g,"")||"/";
else if(!(navigator.serviceWorker&&navigator.serviceWorker.controller))u=resolve(u);
}}catch(e){}return o.call(history,st,t,u);};});}catch(e){}}

// window.open：绿联应用中心要靠 opener 握手，能原生开就原生开
function hookOpen(){
var _open=window.open;
// 空弹窗：Unraid 这类老后台的写法是 window.open("") 先拿一个空白窗，再往它身上写
// location 或 document。原生放行后，后续赋值完全不受控，地址会退化成站点根路径
// （/webterminal/ttyd/），落到 nginx 自己的路由上 → 飞牛/Unraid 的兜底 404。
// 这里返回一个壳对象：location 的赋值被接住，换算成带前缀的地址后再真正打开。
function blankWin(n,f){
var st={w:null};
var ensure=function(){if(!st.w){try{st.w=_open.call(window,"about:blank",n,f);}catch(e){}}return st.w;};
var go=function(v){try{
var abs=String(v||"");
if(abs.charAt(0)==="/"&&abs.charAt(1)!=="/")abs=O+abs;else if(!/^[a-z]+:/i.test(abs))abs=O+"/"+abs;
var t=resolve(abs)||abs;
try{_bz({k:"openB",u:abs.slice(0,150),t:String(t).slice(0,150)});}catch(e){}
if(st.w){try{st.w.location.href=t;return;}catch(x){}}
st.w=_open.call(window,t,n,f);
}catch(e){}};
var loc={assign:go,replace:go,toString:function(){return st.w?String(st.w.location):"about:blank";}};
try{Object.defineProperty(loc,"href",{get:function(){return st.w?String(st.w.location):"about:blank";},set:function(v){go(v);},configurable:true});}catch(e){}
var api={focus:function(){try{var w=ensure();w&&w.focus();}catch(e){}},blur:function(){try{var w=ensure();w&&w.blur();}catch(e){}},
close:function(){try{st.w&&st.w.close();}catch(e){}},postMessage:function(){try{var w=ensure();w&&w.postMessage.apply(w,arguments);}catch(e){}},opener:window};
try{Object.defineProperty(api,"closed",{get:function(){return st.w?st.w.closed:false;},configurable:true});}catch(e){}
try{Object.defineProperty(api,"document",{get:function(){var w=ensure();return w?w.document:document;},configurable:true});}catch(e){}
try{Object.defineProperty(api,"location",{get:function(){return st.w?st.w.location:loc;},set:function(v){go(v);},configurable:true});}catch(e){}
return api;
}
window.open=function(u){try{if(typeof u==="string"&&(!u||u==="about:blank")){try{_bz({k:"openBlank"});}catch(e){}return blankWin(arguments[1],arguments[2]);}
if(typeof u==="string"&&u&&u!=="about:blank"){
var abs=u;if(u.charAt(0)==="/"&&u.charAt(1)!=="/")abs=O+u;else if(!/^[a-z]+:/i.test(u))abs=O+"/"+u;
var f=resolve(abs);
try{_bz({k:"open",u:String(u).slice(0,150),f:String(f).slice(0,150),ip:(window.parent!==window)?1:0,M:M,P:P});}catch(e){}
if(f!==abs){
try{if(window.parent&&window.parent!==window){window.parent.postMessage({__nwg:"open",url:f,abs:abs,o:O,p:SELF},location.origin);return window;}}catch(e){}
location.href=f;return window;}
var r=rel(u);try{_bz({k:"openR",u:String(u).slice(0,150),r:String(r).slice(0,150)});}catch(e){}
if(r!==null){if(tell(r))return window;location.href=r;return window;}}}catch(e){}try{_bz({k:"openN",u:String(u).slice(0,150)});}catch(e){}return _open.apply(window,arguments);};}

// location.assign / location.replace：很多老后台（Unraid 的“文件列表”就是这种）
// 不写链接，直接调 location.replace('/Main/Browse?dir=/mnt')。Location 的 href
// setter 是 [LegacyUnforgeable] 拦不住，但原型上的 assign/replace 可以接。
// 不接就会以站点根解析 → 丢掉挂载前缀和代理前缀 → 落到 nginx 的兜底 404。
function hookLocation(){
try{_bz({k:"locEnter",hasL:window.Location?1:0,
pa:(window.Location?typeof Location.prototype.assign:"-"),pr:(window.Location?typeof Location.prototype.replace:"-"),
own:(function(){try{return Object.getOwnPropertyNames(Location.prototype).slice(0,8).join("|");}catch(e){return "-"}})()});}catch(e){}
function mk(o,m){return function(u){try{
if(typeof u==="string"&&u.length){var nw=resolve(u);
if(nw!==u){_bz({k:"loc_"+m,u:u.slice(0,120),n:String(nw).slice(0,120)});return o.call(this,nw);}}
}catch(e){}return o.apply(this,arguments);};}
var done=0;
try{
if(window.Location&&Location.prototype){
["assign","replace"].forEach(function(m){
var o=Location.prototype[m];
if(!o){try{_bz({k:"locNoProto",m:m});}catch(e){}return;}
try{Location.prototype[m]=mk(o,m);done++;}
catch(e){try{_bz({k:"locProtoFail",m:m,e2:String(e).slice(0,60)});}catch(x){}}
});
}
}catch(e){}
try{
["assign","replace"].forEach(function(m){
var o=window.location[m];if(!o)return;
try{Object.defineProperty(window.location,m,{value:mk(o,m).bind(window.location),configurable:true,writable:true});done++;}
catch(e){try{_bz({k:"locInstFail",m:m,e2:String(e).slice(0,60)});}catch(x){}}
});
}catch(e){}
try{_bz({k:"locHook",done:done});}catch(e){}
}

// 兜底：页面把跳转写在自己的函数里（Unraid 的 BrowseButton 就是内联
// location.replace('/Main/Browse?dir=/mnt')）。Location 若改不动，就直接接管
// 这个函数：读出它写死的路径，换算成带前缀的地址再跳。
function hookNavFunctions(){
try{
var f=window.BrowseButton;
if(typeof f!=="function"||!/location\.(replace|assign)\s*\(/.test(String(f)))return;
window.BrowseButton=function(){try{
var m=String(f).match(/location\.(?:replace|assign)\s*\(\s*['"]([^'"]+)['"]/);
if(m){var t=resolve(m[1]);_bz({k:"navFn",u:m[1],t:String(t).slice(0,120)});location.href=t;return;}
}catch(e){}return f.apply(this,arguments);};
_bz({k:"navFnHook",ok:1});
}catch(e){}}
try{if(document.readyState==="loading"){document.addEventListener("DOMContentLoaded",hookNavFunctions);}else{hookNavFunctions();}}catch(e){}

// 链接点击：一个 handler 处理所有 target（原来三个 handler 合并）
function hookLinks(){
try{document.addEventListener("click",function(ev){
if(ev.defaultPrevented||ev.button!==0||ev.metaKey||ev.ctrlKey||ev.shiftKey||ev.altKey)return;
var n=ev.target;while(n&&n.nodeType===1&&n.tagName!=="A")n=n.parentNode;
if(!n||n.tagName!=="A")return;
var h=n.getAttribute("href");if(!h||h.charAt(0)==="#"||/^(javascript|mailto|tel):/i.test(h))return;
var t=n.getAttribute("target");
var r=rel(h);if(r===null)return;
// href 本来就在网关前缀下（不需要改写）时，交回浏览器默认行为：
// 自己 preventDefault 再 window.open 会被弹窗拦截器挡掉，表现为“点了没反应”。
try{if(new URL(h,location.href).href===new URL(r,location.href).href)return;}catch(e){}
ev.preventDefault();ev.stopPropagation();
if(t==="_blank"||t==="_new"){
// 必须是同步调用，才有用户手势；父窗口不认 __nwg:open 消息，不能只靠 tell()。
var w=null;try{w=window.open(r,"_blank");}catch(e){}
if(!w){try{tell(r);}catch(e){}}
return;}
location.href=r;},true);}catch(e){}}

// 属性型出口：反射 URL 属性（script/img/video/audio/source/link/anchor）走 setter 才拦得住
function hookAttrs(){
var ps=[["HTMLScriptElement","src"],["HTMLImageElement","src"],["HTMLVideoElement","src"],["HTMLAudioElement","src"],["HTMLSourceElement","src"],["HTMLLinkElement","href"],["HTMLAnchorElement","href"],["HTMLIFrameElement","src"]];
function patch(C,A){var K=window[C];if(!K)return;var d=Object.getOwnPropertyDescriptor(K.prototype,A);if(!d||!d.set)return;
try{Object.defineProperty(K.prototype,A,{configurable:true,get:d.get,set:function(v){try{v=resolve(v);}catch(e){}return d.set.call(this,v);}});}catch(e){}}
for(var i=0;i<ps.length;i++)patch(ps[i][0],ps[i][1]);
try{var _sa=Element.prototype.setAttribute;Element.prototype.setAttribute=function(n,v){
try{if((n==="src"||n==="href")&&typeof v==="string"&&v.indexOf(P)!==0){var nv=resolve(v);if(nv!==v)v=nv;}}catch(e){}return _sa.call(this,n,v);};}catch(e){}}

// document.write 拼出来的 HTML 不经过 DOM 属性，只能按文本改：../ 收回前缀根
function hookDocWrite(){
try{var dw=Document.prototype.write,dl=Document.prototype.writeln;
var R=function(s){try{return typeof s==="string"?s.replace(/((?:href|src)\s*=\s*["'])(?:\.\.\/)+([^"']*)/gi,function(m,a,c){return a+SELF+"/"+c;}):s;}catch(e){return s;}};
Document.prototype.write=function(){var as=[];for(var i=0;i<arguments.length;i++)as.push(R(arguments[i]));return dw.apply(this,as);};
Document.prototype.writeln=function(){var as=[];for(var i=0;i<arguments.length;i++)as.push(R(arguments[i]));return dl.apply(this,as);};}catch(e){}}

// 兜底：MutationObserver + 首次扫描（覆盖绕过 setter 的写法）
function hookAttrScan(){
function one(e,t){var v=e&&e.getAttribute&&e.getAttribute(t);if(!v)return;if(v.indexOf(P)===0)return;
if(/^(http|https):\/\//i.test(v)||v.charAt(0)==="."||(v.charAt(0)==="/"&&v.charAt(1)!=="/")){var nv=resolve(v);if(nv!==v){try{e.setAttribute(t,nv);}catch(x){}}}}
try{var mo=new MutationObserver(function(ms){for(var i=0;i<ms.length;i++){var m=ms[i];
if(m.type==="attributes"){var t=m.attributeName;if(t!=="src"&&t!=="href")continue;one(m.target,t);continue;}
if(m.type!=="childList")continue;
for(var j=0;j<m.addedNodes.length;j++){var n=m.addedNodes[j];if(!n||n.nodeType!==1)continue;
one(n,"src");one(n,"href");
try{var sl=n.querySelectorAll("[src],[href]");for(var q=0;q<sl.length;q++)one(sl[q],sl[q].getAttribute("src")?"src":"href");}catch(e){}}}});
mo.observe(document.documentElement,{subtree:true,attributes:true,attributeFilter:["src","href"],childList:true});}catch(e){}
try{var all=document.querySelectorAll("[src],[href]");for(var k=0;k<all.length;k++)one(all[k],all[k].getAttribute("src")?"src":"href");}catch(e){}}

// ---------- 顶层页面的浮动工具条 ----------
// 应用现在真的是顶层文档（top === self），壳不再是外面的 iframe 框架，
// 所以退路、刷新、换地址这三件事必须在应用页里自带。
// 形态：贴左边的一条窄条（默认 10px 宽、60px 长），鼠标移上去才横向展开成按钮，
// 移开自动收起 —— 平时几乎不占地方，也不压应用自己的顶栏。
// 整条放在 shadow root 里，与上游 CSS 完全隔离。
function hookTopBar(){
try{
if(window.top!==window){                                          // 顶层页面之外的两种情形分开处理
if(!M)return;                                                    // 独立/根路径部署：仍旧只在顶层画
try{if(window.parent&&window.parent.__nwgBarHost)return;}catch(e){}  // 外层已是网关页，避免套娃重复
}
var B2=document.body;
if(!B2){try{document.addEventListener("DOMContentLoaded",function(){hookTopBar();});}catch(e){}return;}
if(document.getElementById("__nwgbar"))return;
var host=document.createElement("div");host.id="__nwgbar";
try{window.__nwgBarHost=1;}catch(e){}
host.style.cssText="position:fixed;left:0;top:0;width:0;height:0;z-index:2147483647";
var sr;try{sr=host.attachShadow({mode:"open"});}catch(e){return;}

// 用户可调的三项：收起宽度 / 收起长度 / 背景不透明度（百分比）
var CFG={bw:10,bh:60,ba:45};
try{var _cf=JSON.parse(localStorage.getItem("nwg-bar-cfg")||"{}");
if(_cf&&typeof _cf==="object"){
if(+_cf.bw>=6&&+_cf.bw<=60)CFG.bw=+_cf.bw;
if(+_cf.bh>=40&&+_cf.bh<=220)CFG.bh=+_cf.bh;
if(+_cf.ba>=20&&+_cf.ba<=95)CFG.ba=+_cf.ba;}}catch(e){}

// 浏览器缩放模式下页面已被缩过 1/z，工具条所有 px 长度乘 --k（≈1/z）保持视觉尺寸恒定。
function pxK(css){return css.replace(/(-?\d*\.?\d+)px/g,function(m,n){return "calc("+n+"px * var(--k,1))";});}
var CSS='<style>'+
':host{--bw:10px;--bh:60px;--ba:.45}'+
'#bar{position:fixed;left:0;top:50%;transform:translateY(-50%);display:flex;align-items:center;justify-content:center;'+
'width:var(--bw,10px);height:var(--bh,60px);padding:0;overflow:visible;border-radius:0 9px 9px 0;'+
'background:rgba(255,255,255,var(--ba,.45));box-shadow:0 1px 8px rgba(0,0,0,.14);'+
'transition:width .16s,height .16s,border-radius .16s,background .18s;'+
'font:12px/1.4 system-ui,-apple-system,"PingFang SC",sans-serif;color:#1f2328;'+
'backdrop-filter:blur(10px) saturate(1.4);pointer-events:auto;user-select:none;box-sizing:border-box;z-index:6}'+
'#bar.on{display:block;width:calc(var(--bw) + 30px);height:auto;padding:6px 0;border-radius:0 14px 14px 0;'+
'background:rgba(255,255,255,calc(var(--ba) + .30));max-height:86vh;overflow-y:auto;overflow-x:hidden;'+
'scrollbar-width:none;-webkit-overflow-scrolling:touch;z-index:6}'+
'#stripe{position:relative;width:var(--bw,10px);height:var(--bh,60px);display:flex;align-items:center;justify-content:center;'+
'font-size:13px;line-height:1;color:#3d434b;touch-action:none;-webkit-tap-highlight-color:transparent}'+
// 视觉上只有一条窄边，手指按不准：用透明伪元素把可点区域撑到约 34×88
'#stripe::before{content:"";position:absolute;left:-8px;top:-16px;right:-20px;bottom:-16px}'+
'#bar.R{border-radius:9px 0 0 9px}'+
'#bar.on.R{border-radius:14px 0 0 14px}'+
'#bar.R #cfg,#cfg.R{left:auto;right:calc(var(--bw) + 56px)}'+
'#bar.on #stripe{display:none}'+
'#bar .bx{display:none;flex-direction:column;align-items:stretch;gap:3px}'+
'#bar.on .bx{display:flex}'+
'#bar b{display:block;text-align:center;font-weight:500;font-size:10px;opacity:.4;'+
'padding:2px 4px 6px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}'+
'#bar button{all:unset;cursor:pointer;display:flex;align-items:center;justify-content:center;margin:0 3px;'+
'height:30px;padding:0;border-radius:9px;font-size:16px;line-height:1;color:#22282f;white-space:nowrap;'+
'touch-action:manipulation;-webkit-tap-highlight-color:transparent}'+
'#bar button:hover,#bar button:active{background:rgba(0,0,0,.08)}'+
'#bar button.pct{font-size:19px;font-weight:400;letter-spacing:-.5px}'+
'#bar button.sm{font-size:13px;font-weight:500;letter-spacing:0;padding:9px 0}'+
'#bar .uag{display:flex;flex-direction:column;align-items:stretch;justify-content:space-between;gap:10px;margin:8px 3px}'+
'#bar .uag button{flex:1 1 0;display:flex;align-items:center;justify-content:center;height:26px;padding:0;margin:0;border-radius:8px;background:rgba(0,0,0,.04);line-height:0}'+
'#bar .uag button svg{width:15px;height:15px;display:block;margin:0 auto;fill:none;stroke:#3a4048;stroke-width:1.3;stroke-linecap:round;stroke-linejoin:round;opacity:.8}'+
'#bar .uag button.on{background:rgba(0,140,255,.18)}'+
'#bar .uag button.on svg{stroke:#0064d1;opacity:1}'+
'#bar #z100,#bar #z50{font-size:13px;font-weight:500;letter-spacing:0}'+

'#bar button.act{background:rgba(0,140,255,.16);color:#0064d1}'+
'#bar i{display:block;height:1px;background:rgba(0,0,0,.1);margin:3px 6px}'+
'#zl{display:block;text-align:center;padding:6px 0;font-size:11px;opacity:.75;cursor:pointer}'+
'#bar b#zdbg{font-size:9px;line-height:1;padding:0 4px 6px;opacity:.4;letter-spacing:.2px}'+
'#cfg button{all:unset;cursor:pointer;display:block;width:100%;box-sizing:border-box;text-align:center;padding:6px 0;border-radius:8px;background:rgba(0,140,255,.14);color:#0064d1;font-size:12px}'+
'#cfg .seg{display:flex;gap:6px;margin-top:2px}'+
'#cfg .seg button{flex:1;padding:6px 0;background:rgba(0,0,0,.05);color:#3a4048}'+
'#cfg .seg button.on{background:rgba(0,140,255,.18);color:#0064d1;font-weight:600}'+
'#vm{position:fixed;left:0;top:0;right:0;bottom:0;display:none;touch-action:none;z-index:5;-webkit-touch-callout:none;user-select:none;-webkit-user-select:none}'+
'#vm.on{display:block}'+
// 光标必须是箭头：尾巴/圆心说不清"到底点在哪"，箭尖才是真正的热点。
// 箭头尖点固定在 (0,0)，所以 translate(cx,cy) 就是精确落点，不做任何偏移。
'#cur{position:fixed;left:0;top:0;width:26px;height:30px;display:none;z-index:8;pointer-events:none;'+
'filter:drop-shadow(0 1px 3px rgba(0,0,0,.45))}'+
'#cfg{position:fixed;left:calc(var(--bw) + 56px);top:50%;transform:translateY(-50%);width:196px;display:none;'+
'background:rgba(255,255,255,.97);border-radius:14px;box-shadow:0 6px 24px rgba(0,0,0,.22);'+
'padding:12px 14px;font-size:12px;color:#22282f;z-index:7}'+
'#cfg.on{display:block}'+
'#cfg .r{margin:9px 0}'+
'#cfg .r span{display:flex;justify-content:space-between;opacity:.7;font-size:11px;margin-bottom:4px}'+
'#cfg input{width:100%;accent-color:#0a84ff}'+
'</style>';
CSS=pxK(CSS).replace('--bw:calc(10px * var(--k,1));--bh:calc(60px * var(--k,1))','--k:1;--bw:10px;--bh:60px');
CSS=CSS.replace(/var\(--bw,calc\(10px \* var\(--k,1\)\)\)/g,'calc(var(--bw,10px) * var(--k,1))');
CSS=CSS.replace(/var\(--bh,calc\(60px \* var\(--k,1\)\)\)/g,'calc(var(--bh,60px) * var(--k,1))');
CSS=CSS.replace(/calc\(var\(--bw\) \+ calc\((\d+)px \* var\(--k,1\)\)\)/g,'calc((var(--bw) + $1px) * var(--k,1))');
sr.innerHTML=CSS+
'<div id="vm"></div><div id="cur"><svg viewBox="0 0 26 30" width="26" height="30">'+
'<path d="M1.6 1.2 L1.6 19.4 L6.9 14.6 L10.9 23.6 L14.6 21.9 L10.7 13.1 L17.8 13.1 Z" '+
'fill="#fff" stroke="#0d1117" stroke-width="1.6" stroke-linejoin="miter"/></svg></div>'+
'<div id="bar"><span id="stripe">⋮</span><span class="bx">'+
'<button id="home" title="回到网关首页">⌂</button>'+
'<button id="bk" title="后退">‹</button>'+
'<button id="fw" title="前进">›</button>'+
'<button id="rel" title="刷新">⟳</button>'+
'<button id="zo" title="缩小">－</button>'+
'<b id="zl" title="当前缩放">100%</b>'+
'<b id="zdbg" title="布局宽度/屏宽 与 缩放方式"></b>'+
'<button id="zi" title="放大">＋</button>'+
'<i></i>'+
'<button id="z100" title="恢复 100%">1×</button>'+
'<button id="z50" title="缩到 50%">½</button>'+
'<i></i>'+
'<span class="uag">'+
'<button data-ua="native" title="原生 UA"><svg viewBox="0 0 16 16"><circle cx="8" cy="8" r="6.2"/><path d="M1.8 8h12.4"/><ellipse cx="8" cy="8" rx="3" ry="6.2"/></svg></button>'+
'<button data-ua="desktop" title="电脑 UA"><svg viewBox="0 0 16 16"><rect x="1.6" y="2.4" width="12.8" height="8.6" rx="1"/><path d="M8 11v2.2M4.6 13.8h6.8"/></svg></button>'+
'<button data-ua="mobile" title="手机 UA"><svg viewBox="0 0 16 16"><rect x="4.6" y="1.6" width="6.8" height="12.8" rx="1.4"/><path d="M7 12.4h2"/></svg></button>'+
'</span>'+

'<i></i>'+
'<button id="full" title="全屏">⛶</button>'+
'<button id="vmbtn" title="虚拟鼠标（开启后触摸只用来移动光标，再点一次关闭）">⌖</button>'+
'<button id="cfgbtn" title="工具条设置">⚙</button>'+
'<button id="lo" title="退出登录" style="display:none">⏻</button>'+
'</span></div>'+
'<div id="cfg">'+
'<div class="r"><span>收起宽度 <em id="v1"></em></span><input id="c1" type="range" min="6" max="60" step="1"></div>'+
'<div class="r"><span>收起长度 <em id="v2"></em></span><input id="c2" type="range" min="40" max="220" step="2"></div>'+
'<div class="r"><span>背景透明度 <em id="v3"></em></span><input id="c3" type="range" min="20" max="95" step="5"></div>'+
'<div class="r"><span>缩放方式 <em id="v4">浏览器</em></span>'+
'<div class="seg"><button data-m="1" title="浏览器 viewport 缩放，零补丁">浏览器</button><button data-m="0" title="body{zoom} + 坐标补丁">body</button></div></div>'+
'<div class="r"><span>UA 标识 <em id="v5">原生</em></span>'+
'<div class="seg" id="uaseg"><button data-ua="native">原生</button><button data-ua="desktop">电脑</button><button data-ua="mobile">手机</button></div></div>'+
'<div class="r"><span>坐标探针 <em>排查菜单飘</em></span><label style="display:flex;gap:6px;align-items:center;font-size:12px"><input id="cprobe" type="checkbox" style="width:auto;accent-color:#0a84ff">显示最近一次按下的坐标</label></div>'+
'<div class="r"><span>拦截 scale <em>body模式</em></span><label style="display:flex;gap:6px;align-items:center;font-size:12px"><input id="cvv" type="checkbox" style="width:auto;accent-color:#0a84ff">把 visualViewport.scale 固定为当前比例</label></div>'+
'<div class="r"><span>自动降级 <em>浏览器缩放守不住时</em></span><label style="display:flex;gap:6px;align-items:center;font-size:12px"><input id="cfb" type="checkbox" style="width:auto;accent-color:#0a84ff">实测比例不符就自动切 body</label></div>'+
'</div>';

var bar=sr.getElementById("bar"),cfg=sr.getElementById("cfg");
// 去掉之前排查缩放时加的布局探针文字（布局宽度/屏宽/缩放方式），百分比和其它按钮保留
var _zdbg=sr.getElementById("zdbg");if(_zdbg)_zdbg.style.setProperty("display","none","important");
var vmLayer=sr.getElementById("vm"),cur=sr.getElementById("cur");


function applyCfg(){
host.style.setProperty("--bw",CFG.bw+"px");
host.style.setProperty("--bh",CFG.bh+"px");
host.style.setProperty("--ba",(CFG.ba/100).toFixed(2));
try{sr.getElementById("v1").textContent=CFG.bw+"px";}catch(e){}
try{sr.getElementById("v2").textContent=CFG.bh+"px";}catch(e){}
try{sr.getElementById("v3").textContent=CFG.ba+"%";}catch(e){}
try{sr.getElementById("c1").value=CFG.bw;sr.getElementById("c2").value=CFG.bh;sr.getElementById("c3").value=CFG.ba;}catch(e){}
}
applyCfg();
function saveCfg(){try{localStorage.setItem("nwg-bar-cfg",JSON.stringify(CFG));}catch(e){}}
try{
sr.getElementById("c1").addEventListener("input",function(){CFG.bw=+this.value;applyCfg();saveCfg();});
sr.getElementById("c2").addEventListener("input",function(){CFG.bh=+this.value;applyCfg();saveCfg();});
sr.getElementById("c3").addEventListener("input",function(){CFG.ba=+this.value;applyCfg();saveCfg();});
}catch(e){}

// 手机上一按手柄，条子就在手底下张开，松手时系统补的那个 click 正好落在刷新按钮上。
// 所以展开后 500ms 内一律不吃按钮点击。
var openedAt=0;var cfgOpen=false,openRect=null;
function on(id,fn){try{sr.getElementById(id).addEventListener("click",function(ev){
// 只吞“刚张开时系统补的那一下”：位置必须落在张开瞬间手柄所在的小方块里。
// 以前是无差别 500ms 全吞，导致张开后立刻点 ⌂ 经常没反应（思源那次就是）。
if(Date.now()-(openedAt||0)<500&&openRect){
var cx=ev.clientX,cy=ev.clientY;
if(cx>=openRect.left-6&&cx<=openRect.right+6&&cy>=openRect.top-6&&cy<=openRect.bottom+6){
try{ev.preventDefault();ev.stopPropagation();}catch(e){}return;
}
}
bump();fn(ev);});}catch(e){}}
// 回网关首页必须显式告诉 SW"退出上游"，否则这个 client 还绑着上游。
// 前缀不靠参数猜：直接看注入脚本自己的地址，/app/naswebgateway/api/__nwg/inject.js
// 里 "/api/__nwg/" 之前那段就是本应用在网关上的前缀。M 万一丢了（SW 转发吞查询串、
// 老脚本缓存）时仍能算对，不会退化成根路径 → 飞牛自己的 404。
// 兜底：脚本地址可能是"代理前缀 + 网关接口"叠起来的
// （/app/naswebgateway/api/p/<seg>/api/__nwg/inject.js），这时截到 /api/p/ 之前才是本应用前缀。
var MB="";try{var _s=(document.currentScript&&document.currentScript.src)||"";if(_s){var _u=new URL(_s);var _i=_u.pathname.indexOf("/api/__nwg/");if(_i>0){MB=_u.pathname.slice(0,_i);var _p=MB.indexOf("/api/p/");if(_p>=0)MB=MB.slice(0,_p);}}}catch(e){}
function PX(){var m=(typeof M==="string"&&M!=="/")?M:"";return m||MB||"";}
function gw(){return PX()+"/?__nwg_home=1";}
function dropUpSW(){
try{
if(!navigator.serviceWorker||!navigator.serviceWorker.getRegistrations)return Promise.resolve();
return navigator.serviceWorker.getRegistrations().then(function(rs){
rs.forEach(function(r){try{
// 只留网关自己的（脚本在根 sw.js），上游注册的一律卸掉
if(r.active&&r.active.scriptURL&&r.active.scriptURL.indexOf("/api/")>=0)r.unregister();
else if(r.scriptURL&&r.scriptURL.indexOf("/api/")>=0)r.unregister();
}catch(e){}});
}).catch(function(){});
}catch(e){return Promise.resolve();}
}
var homeBusy=false;
// 逃逸页：由网关自己发（不受上游 SW / 归属影响），它会注销所有 SW、清缓存和本地库，
// 再跳回 "/"。这是最可靠的一条“回导航”路径——比直接跳 "/?__nwg_home=1" 强，
// 因为那条可能被上游自己的 SW 或残留的 client 归属吃掉。
function esc(){return PX().replace(/\/+$/,"")+"/api/__nwg/escape";}
function goHome(){
if(homeBusy)return;homeBusy=true;
setTimeout(function(){homeBusy=false;},1500);   // 万一没跳成功，别把后续点击一直锁死
try{if(navigator.serviceWorker&&navigator.serviceWorker.controller)
navigator.serviceWorker.controller.postMessage({__nwg:"release"});}catch(e){}
var t=setTimeout(function(){try{location.href=esc();}catch(e){}},700);
dropUpSW().then(function(){clearTimeout(t);try{location.href=esc();}catch(e){}});
}
on("home",goHome);
on("bk",function(){try{history.back();}catch(e){}});
on("fw",function(){try{history.forward();}catch(e){}});
on("rel",function(){location.reload();});
on("full",function(){try{if(document.fullscreenElement)document.exitFullscreen();else document.documentElement.requestFullscreen();}catch(e){}});

// 两种缩放并存，按站点自动选：
//  A 浏览器缩放：服务端把 <meta viewport> 写成 width=<屏宽/z>（不带 initial-scale），
//    浏览器 shrink-to-fit，触摸坐标进 JS 前已换算，零补丁；
//  B body{zoom}：WebView 强制按 1 渲染（绿联那类）时用，必须配坐标补丁。
// 两种模式的 z 分别记在 URL 上（__nwgz=浏览器缩放 / __nwgzb=body缩放）并同步到
// localStorage，这样刷新不会掉回 100%。
var ZKEY="nwg-zoom:"+(O||_bhost||location.host);
var VPKEY="nwg-vpmode2:"+(O||_bhost||location.host);
var vpMode="1";
var RLN=0;try{var mr=location.search.match(/[?&]__nwgrl=(\d)/);if(mr)RLN=+mr[1];}catch(e){}
try{var mvm=location.search.match(/[?&]__nwgvm=([01])/);if(mvm)vpMode=(mvm[1]==="0"?"0":"1");}catch(e){}
try{var vpS=localStorage.getItem(VPKEY);if(vpS==="0"||vpS==="1")vpMode=vpS;}catch(e){}
var z=1,zVp=null,zBody=null;
try{var mv=location.search.match(/[?&]__nwgz=([0-9.]+)/);if(mv){var v=parseFloat(mv[1]);if(v>=0.2&&v<=1.5)zVp=v;}}catch(e){}
try{var mb=location.search.match(/[?&]__nwgzb=([0-9.]+)/);if(mb){var vb=parseFloat(mb[1]);if(vb>=0.2&&vb<=1.5)zBody=vb;}}catch(e){}
var zLs=null;try{var zl0=parseFloat(localStorage.getItem(ZKEY));if(zl0>=0.2&&zl0<=1.5)zLs=zl0;}catch(e){}
if(vpMode==="0"){z=zBody!==null?zBody:(zLs!==null?zLs:(zVp!==null?zVp:1));}
else{z=zVp!==null?zVp:(zLs!==null?zLs:1);}
var W0=0;try{W0=Math.round((window.screen&&window.screen.width)||0);}catch(e){}
if(W0<200){try{W0=Math.round((document.documentElement.clientWidth||innerWidth||360)*z);}catch(e){W0=360;}}
var normDone=false;
function setMode(m){vpMode=m;}
function setModeManual(m){vpMode=m;try{if(m==="?")localStorage.removeItem(VPKEY);else localStorage.setItem(VPKEY,m);}catch(e){}}
function vpScale(){var s=1;try{s=(window.visualViewport&&window.visualViewport.scale)||1;}catch(e){}return s;}
var syncMode=function(){try{
var t=vpMode==="0"?"body":(vpMode==="1"?"浏览器":"自动");
var segs=sr.querySelectorAll("#cfg .seg button");
for(var si=0;si<segs.length;si++){var bm=segs[si].getAttribute("data-m");
if(bm===vpMode||(bm==="?"&&vpMode==="?"))segs[si].className="on";else segs[si].className="";}
var v4=sr.getElementById("v4");if(v4)v4.textContent=vpMode==="0"?"body缩放":(vpMode==="1"?"浏览器缩放":"自动判定");
}catch(e){}};
function saveZ(n){z=n;
try{localStorage.setItem(ZKEY,String(z));}catch(e){}
try{document.cookie="nwg_z="+(vpMode==="0"?"1":String(z))+"; path=/; max-age=31536000; SameSite=Lax";}catch(e){}
}
function urlNoZ(u){return u.replace(/([?&])__nwgz=[^&]*&?/g,"$1").replace(/([?&])__nwgzb=[^&]*&?/g,"$1").replace(/([?&])__nwgw=[^&]*&?/g,"$1").replace(/([?&])__nwgvm=[^&]*&?/g,"$1").replace(/[?&]$/,"");}
// body 模式只改内存与地址栏，不重载
function pushBodyURL(){
try{
var u=urlNoZ(location.href.split("#")[0]);
u+=(u.indexOf("?")>=0?"&":"?")+"__nwgz=1&__nwgw="+Math.round(W0)+"&__nwgzb="+z+"&__nwgvm=0";
history.replaceState(null,"",u+(location.hash||""));
}catch(e){}
}
function installFix(){
if(window.__nwgfix)return;window.__nwgfix=1;
// 缩放比每次现算：105 的缩放是即时生效、不重载页面的，
// 把 1/z 写死在安装那一刻，缩到别的档位就全错。
function K(){return 1/((z>0)?z:1);}
function inBar(el){try{
if(!el)return false;
if(el===host||host.contains(el))return true;
try{if(sr&&sr.contains&&sr.contains(el))return true;}catch(e){}
return false;}catch(e){return false;}}
var rawR=Element.prototype.getBoundingClientRect;
Element.prototype.getBoundingClientRect=function(){
var r=rawR.call(this);
if(z===1)return r;
try{if(inBar(this))return r;}catch(e){return r;}
var k=K();
try{return new DOMRect(r.x*k,r.y*k,r.width*k,r.height*k);}catch(e){
try{return {x:r.x*k,y:r.y*k,width:r.width*k,height:r.height*k,top:r.top*k,left:r.left*k,right:r.right*k,bottom:r.bottom*k};}catch(e2){return r;}}
};
[MouseEvent,Touch].forEach(function(C){
if(!C||!C.prototype)return;
['clientX','clientY','pageX','pageY','offsetX','offsetY'].forEach(function(k){
try{
var d0=Object.getOwnPropertyDescriptor(C.prototype,k);
if(!d0||!d0.get)return;
Object.defineProperty(C.prototype,k,{configurable:true,enumerable:d0.enumerable,
get:function(){var v=d0.get.call(this);try{if(inBar(this.target))return v;}catch(e){}
return z===1?v:v*K();}});}catch(e){}
});});
try{var efp=document.elementFromPoint;
window.__nwgRawEFP=(window.__nwgRawEFP||document.elementFromPoint.bind(document));
document.elementFromPoint=function(x,y){try{return efp.call(document,x*(z||1),y*(z||1));}catch(e){return null;}};}catch(e){}
try{var efps=document.elementsFromPoint;
if(efps)document.elementsFromPoint=function(x,y){try{return efps.call(document,x*(z||1),y*(z||1));}catch(e){return [];}};}catch(e){}
}

// 自动判定必须等布局稳定：visualViewport.scale 在脚本首帧时还是 1，
// 提前判会把“能缩放”误判成“不能缩放”，于是白刷两次。
// 有的后台（UGOS 桌面）在加载后会自己盖一层 <meta viewport>，把 width= 顶掉，
// 表现就是“点 ½ 缩下去了，一秒后又弹回 100%”。这里盯着这个标签，被改就改回来。
var vpWant="",vpgOn=false,vpWrites=0;
function vpEnsure(){
try{
if(!vpWant)return;
if(vpWrites>20)return;
var m=document.querySelector('meta[name="viewport"]');
if(!m){m=document.createElement("meta");m.setAttribute("name","viewport");
(document.head||document.documentElement).appendChild(m);}
if(m.getAttribute("content")!==vpWant){m.setAttribute("content",vpWant);vpWrites++;}
}catch(e){}
}
// 这个 WebView 只在“最后一次写入”上生效，后台初始化会反复盖回来。
// 所以进页面后 1.6 秒内每 80ms 压一次（最多 20 次），谁最后写算谁的。
// 会看到几下跳变，这是拿到正确比例的必要代价；不再隐藏页面、也不自动重载。
function vpGuard(on){
vpWant=on?("width="+Math.round(W0/z)+",viewport-fit=cover"):"";
vpWrites=0;
if(!on)return;
vpEnsure();
if(!vpgOn){vpgOn=true;
try{(new MutationObserver(function(){vpEnsure();})).observe(document.documentElement,
{subtree:true,childList:true,attributes:true,attributeFilter:["content"]});}catch(e){}
var n=0,it=setInterval(function(){vpEnsure();if(++n>=20)clearInterval(it);},80);
}
}
function detectVP(){
if(vpMode!=="?"||z===1||window.__nwgdet)return;window.__nwgdet=1;
var vs=vpScale(),cwD=document.documentElement.clientWidth||0,swD=(window.screen&&window.screen.width)||0;
// 只看 scale 会误判：有些 WebView 仍然报 0.5，但页面并没真的缩。
// 用“布局宽度 × 实际缩放比 ≈ 屏幕宽度”来验算：真缩了才成立。
var ok=false;
var wantW=Math.round(W0/z);
if(swD>0&&cwD>0){
ok=(Math.abs(cwD*vs-swD)<=swD*0.12)&&(Math.abs(cwD-wantW)<=Math.max(20,wantW*0.06));
}
else{ok=Math.abs(vs-z)<=Math.max(0.08,z*0.15);}
if(ok){if(vpMode!=="1"){setMode("1");syncMode();}return;}
// 判定交给 detectVP，一次性决定；这里读结果就行，绝不在这里跳转
if(vpMode!=="0"&&normDone)setMode("0");
}
// 可选：body 模式下把 visualViewport.scale 改成当前缩放比。
// 有些后台（绿联桌面）会用 scale 参与坐标换算，它看到的是 1 就按 1 算，于是错位。
// 这只能骗 JS 读到的数值，不改变实际渲染；所以只在 body 模式里开，且可手动关。
var vvFix=false;try{vvFix=localStorage.getItem("nwg-vvfix")==="1";}catch(e){}
// 自动降级：浏览器缩放实测守不住时自动转 body 模式。默认关，用户可在 ⚙ 里开。
var fbOn=false;try{fbOn=localStorage.getItem("nwg-fb")==="1";}catch(e){}
function installVV(){
if(!vvFix||window.__nwgvv)return;window.__nwgvv=1;
try{Object.defineProperty(VisualViewport.prototype,"scale",{configurable:true,get:function(){return z;}});}catch(e){}
}
// 条子按 --k 补偿：布局像素 → 屏幕像素。页面比例一变（尤其被 WebView 顶回 1），
// 必须重算，否则条子会一直停在放大后的尺寸（1/2 打开思源时看到的那 2 倍）。
function syncK(){
try{
var cw=document.documentElement.clientWidth||0,sw=(window.screen&&window.screen.width)||0;
if(!cw||!sw)return;
// 真正的“屏幕像素 / 布局像素”是 1/scale，不是 cw/sw：
// 页面被按 width=728、scale=1 渲染时 cw/sw=2，但视觉上并没有缩小，条子不该放大。
var sc=vpScale();
var kk=Math.max(0.5,Math.min(6,Math.round((1/(sc||1))*100)/100));
if(!sc||Math.abs(sc-1)<0.01){kk=1;}
var cur=parseFloat(host.style.getPropertyValue("--k"))||0;
if(Math.abs(cur-kk)>0.05)host.style.setProperty("--k",String(kk));
}catch(e){}
}
try{window.addEventListener("resize",syncK,{passive:true});}catch(e){}
try{if(window.visualViewport)window.visualViewport.addEventListener("resize",syncK,{passive:true});}catch(e){}
setInterval(syncK,600);
function applyZ(){
var zl=sr.getElementById("zl");if(zl)zl.textContent=Math.round(z*100)+"%";
try{
var p1=sr.getElementById("z100"),p5=sr.getElementById("z50");
if(p1)p1.className=(Math.abs(z-1)<0.03?"act":"");
if(p5)p5.className=(Math.abs(z-0.5)<0.03?"act":"");
}catch(e){}
var cw=0,sw=0;try{cw=document.documentElement.clientWidth||0;}catch(e){}
try{sw=(window.screen&&window.screen.width)||0;}catch(e){}
var kk=1;if(cw>0&&sw>0)kk=Math.max(0.5,Math.min(6,Math.round((cw/sw)*100)/100));
// 自动判定：浏览器缩放生效时 visualViewport.scale ≈ z；被强制成 1 就说明不认 width=
if(vpMode==="?"&&z!==1&&zVp!==null&&!normDone){normDone=true;setTimeout(detectVP,700);}
if(vpMode==="0"){
// B 方案：body zoom + 坐标补丁（系数由 K() 现算）
try{if(document.body)document.body.style.zoom=z===1?"":String(z);}catch(e){}
try{host.style.zoom="";host.style.setProperty("--k","1");}catch(e){}
installFix();installVV();vpGuard(false);pushBodyURL();
}else{
// A 方案：整页由浏览器缩放，工具条按 --k 补偿
try{if(document.body)document.body.style.zoom="";}catch(e){}
vpGuard(vpMode==="1"||vpMode==="?");
// 自动降级到 body 已按用户要求关闭。

try{host.style.zoom="";host.style.setProperty("--k",String(kk));}catch(e){}
}
syncMode();
try{var zdbg=sr.getElementById("zdbg");
if(zdbg){var sc0=vpScale();
zdbg.textContent=Math.round(cw)+"/"+Math.round(sw)+(vpMode==="0"?" zoom":(vpMode==="1"?" vp "+sc0.toFixed(2):" ? "+sc0.toFixed(2))+" w"+vpWrites);}}catch(e){}
try{applyPos();}catch(e){}
}
function setZ(n){z=Math.min(1.5,Math.max(0.2,Math.round(n*10)/10));
if(vpMode==="0"){saveZ(z);applyZ();return;}
zVp=z;saveZ(z);
try{
var u=urlNoZ(location.href.split("#")[0]);
u+=(u.indexOf("?")>=0?"&":"?")+"__nwgz="+z+"&__nwgw="+Math.round(W0/n)+((vpMode==="1")?"&__nwgvm=1":"");
location.replace(u+(location.hash||""));return;
}catch(e){}
applyZ();
}
on("zi",function(){setZ(z+0.1);});
on("zo",function(){setZ(z-0.1);});
try{sr.getElementById("zl").addEventListener("click",function(){setZ(1);});}catch(e){}
on("z100",function(){setZ(1);});
on("z50",function(){setZ(0.5);});
applyZ();

// ---------------- UA 标识切换 ----------------
// 三态：原生（浏览器自带，默认）→ 电脑（Windows Chrome）→ 手机（Android Chrome）。
// 出站 UA 是服务端按 nwg_ua cookie 决定的，所以切换时写 cookie 后重载一次。
var UALIST=["native","desktop","mobile"];
var UALBL={native:"原生",desktop:"电脑",mobile:"手机"};
var UATIP={native:"原生：浏览器自带 UA，不做任何伪装",desktop:"电脑：伪装 Windows Chrome",mobile:"手机：伪装 Android Chrome"};
// 以 cookie 为准（比 build 时下发的 UAMODE 新）：旧页面里脚本可能是切换前的，光看 UAMODE 会永远显示旧值。
function cookieUA(){
try{var m=document.cookie.match(/(?:^|; )nwg_ua=(native|desktop|mobile|1|0)/);
if(!m)return null;var v=m[1];
return v==="1"?"desktop":(v==="0"?"mobile":v);}catch(e){return null;}
}
function curUA(){var c=cookieUA();if(c)return c;
return (UAMODE==="desktop"||UAMODE==="mobile")?UAMODE:"native";}
function paintUA(){
try{var m=curUA();
var bs=sr.querySelectorAll("[data-ua]");
for(var i=0;i<bs.length;i++){bs[i].className=(bs[i].getAttribute("data-ua")===m?"on":"");}
var v5=sr.getElementById("v5");if(v5)v5.textContent=UALBL[m]||"原生";}catch(e){}
}
paintUA();
function setUA(next){
if(next!==curUA()){
try{document.cookie="nwg_ua="+next+"; path=/; max-age=31536000; SameSite=Lax";}catch(e){}
try{localStorage.setItem("nwg-ua-mode",next);}catch(e){}
paintUA();
try{location.reload();}catch(e){}
}else{paintUA();}
}
try{var _uabs=sr.querySelectorAll("[data-ua]");
for(var _ui=0;_ui<_uabs.length;_ui++){(function(b){
b.addEventListener("click",function(ev){try{ev.stopPropagation();}catch(e){}
setUA(b.getAttribute("data-ua"));});
})(_uabs[_ui]);}}catch(e){}

// 手动选缩放方式：自动 / 浏览器 / body（都是重载一次，让页面按新方式重新排版）
try{var segs2=sr.querySelectorAll("#cfg .seg button");
for(var q=0;q<segs2.length;q++){(function(btn){
btn.addEventListener("click",function(){
var nxt=btn.getAttribute("data-m");
setModeManual(nxt);
try{
var u=urlNoZ(location.href.split("#")[0]);
var nz=z;
if(nxt==="1"){
u+=(u.indexOf("?")>=0?"&":"?")+"__nwgz="+nz+"&__nwgw="+Math.round(W0/nz)+"&__nwgvm=1";
}else if(nxt==="0"){
u+=(u.indexOf("?")>=0?"&":"?")+"__nwgz=1&__nwgw="+Math.round(W0)+"&__nwgzb="+nz+"&__nwgvm=0";
try{document.cookie="nwg_z=1; path=/; max-age=31536000; SameSite=Lax";}catch(e){}
}else{
u+=(u.indexOf("?")>=0?"&":"?")+"__nwgz="+nz+"&__nwgw="+Math.round(W0/nz)+"&__nwgvm=1";
}
location.replace(u+(location.hash||""));
}catch(e){syncMode();applyZ();}
});
})(segs2[q]);}}catch(e){}

// ---------------- 坐标探针 ----------------
var probeOn=false,probeEl=null;
try{probeOn=localStorage.getItem("nwg-probe")==="1";}catch(e){}
function probePaint(ev){
if(!probeOn)return;
try{
var t=ev.target||{};
var r=(t.getBoundingClientRect?t.getBoundingClientRect():{left:0,top:0,width:0,height:0});
if(!probeEl){
probeEl=document.createElement("div");probeEl.id="__nwgprobe";
probeEl.style.cssText="position:fixed;left:4px;top:4px;z-index:2147483646;max-width:96vw;font:11px/1.45 ui-monospace,monospace;background:rgba(0,0,0,.82);color:#fff;padding:5px 7px;border-radius:6px;white-space:pre-wrap;pointer-events:none";
(document.documentElement||document.body).appendChild(probeEl);
}
probeEl.textContent=
"z="+z+" mode="+(vpMode==="0"?"zoom":(vpMode==="1"?"vp":"?"))+"  cw="+document.documentElement.clientWidth+"  vw="+innerWidth+"  vscale="+vpScale()+"\n"+
"client=("+Math.round(ev.clientX)+","+Math.round(ev.clientY)+")  offset=("+Math.round(ev.offsetX)+","+Math.round(ev.offsetY)+")\n"+
"page=("+Math.round(ev.pageX)+","+Math.round(ev.pageY)+")  screen=("+Math.round(ev.screenX)+","+Math.round(ev.screenY)+")\n"+
"tgt="+(t.id||t.tagName||"?")+"  rect=("+Math.round(r.left)+","+Math.round(r.top)+") "+Math.round(r.width)+"x"+Math.round(r.height);
// 把这次点击的真实坐标上报给网关日志，量偏移量用（不需要截图）
try{
var cx=Math.round(ev.clientX),cy=Math.round(ev.clientY);
var hit="",raw="";
try{var h=document.elementFromPoint(cx,cy);hit=h?(h.id||h.tagName):"-";}catch(e){}
try{var h2=window.__nwgRawEFP?window.__nwgRawEFP(cx,cy):null;raw=h2?(h2.id||h2.tagName):"-";}catch(e){}
var u=(M||"")+"/api/__nwg/clientlog?p=coord&z="+z+"&mod="+(vpMode==="0"?"zoom":"vp")+"&cw="+document.documentElement.clientWidth+
"&sc="+vpScale()+"&cx="+cx+"&cy="+cy+"&ox="+Math.round(ev.offsetX||0)+"&oy="+Math.round(ev.offsetY||0)+
"&hit="+encodeURIComponent(hit)+"&raw="+encodeURIComponent(raw)+"&rl="+(typeof RLN!=="undefined"?RLN:0);
(new Image()).src=u;
}catch(e){}
}catch(e){}
}
try{document.addEventListener("pointerdown",probePaint,true);}catch(e){}
try{document.addEventListener("touchstart",function(ev){
var t=ev.touches&&ev.touches[0];
if(t)probePaint({target:ev.target,clientX:t.clientX,clientY:t.clientY,offsetX:ev.offsetX||0,offsetY:ev.offsetY||0,pageX:ev.pageX||0,pageY:ev.pageY||0,screenX:t.screenX||0,screenY:t.screenY||0});
},true);}catch(e){}
function setProbe(on){probeOn=!!on;try{localStorage.setItem("nwg-probe",probeOn?"1":"0");}catch(e){}
if(!probeOn&&probeEl){try{probeEl.parentNode.removeChild(probeEl);}catch(e){}probeEl=null;}}
try{var cv=sr.getElementById("cvv");cv.checked=vvFix;
cv.addEventListener("change",function(){vvFix=this.checked;try{localStorage.setItem("nwg-vvfix",vvFix?"1":"0");}catch(e){}
if(!vvFix){try{if(window.__nwgvv){delete window.__nwgvv;}}catch(e){}}
applyZ();});}catch(e){}
try{var cf=sr.getElementById("cfb");cf.checked=fbOn;
cf.addEventListener("change",function(){fbOn=this.checked;
try{localStorage.setItem("nwg-fb",fbOn?"1":"0");}catch(e){}
if(fbOn){window.__nwgfbRb=0;applyZ();}});}catch(e){}
try{var cp=sr.getElementById("cprobe");cp.checked=probeOn;
cp.addEventListener("change",function(){setProbe(this.checked);});}catch(e){}

// ---------------- 虚拟鼠标 ----------------
// 手机上没有鼠标，很多后台的小按钮、hover 菜单点不到。开启后：
// 拖动手指 = 移动光标；原地短按 = 在光标处补一次真正的点击（mousedown/mouseup/click）。
try{localStorage.removeItem("nwg-vmouse");}catch(e){}
var vmOn=false,cx=0,cy=0,downX=0,downY=0,dragging=false,moved=0;
function drawCur(){cur.style.transform="translate("+cx+"px,"+cy+"px)";}
function setVM(on){
vmOn=!!on;vmLayer.classList.toggle("on",vmOn);
cur.style.display=vmOn?"block":"none";
try{sr.getElementById("vmbtn").classList.toggle("act",vmOn);}catch(e){}
if(vmOn){cx=Math.round(innerWidth/2);cy=Math.round(innerHeight/2);drawCur();}
}
on("vmbtn",function(){setVM(!vmOn);});
function targetAt(){
var pts=document.elementsFromPoint?document.elementsFromPoint(cx,cy):[document.elementFromPoint(cx,cy)];
for(var i=0;i<pts.length;i++){
var el=pts[i];if(!el)continue;
try{if(el===host||host.contains(el))continue;}catch(e){}
return el;
}
return null;
}
function fireTo(el,type,buttons){
if(!el)return;
var press=(type==="mousedown"||type==="mousemove"||type==="pointermove");
var opt={bubbles:true,cancelable:true,composed:true,clientX:cx,clientY:cy,screenX:cx,screenY:cy,
view:window,button:0,buttons:press?1:0};
// pointer* 必须是真正的 PointerEvent：窗口/拖拽代码普遍靠 pointerType==="mouse" 判断，
// 用 MouseEvent 顶替时 e.pointerType 是 undefined，事件直接被忽略。
try{
if(type.indexOf("pointer")===0&&window.PointerEvent){
opt.pointerId=1;opt.pointerType="mouse";opt.isPrimary=true;
opt.width=1;opt.height=1;opt.pressure=press?0.5:0;
el.dispatchEvent(new PointerEvent(type,opt));
}else{
el.dispatchEvent(new MouseEvent(type,opt));
}
}catch(e){}
// 拖动类代码常把 move/up 绑在 document 或 window 上，这里再补一发保证不漏
if(type==="mousemove"||type==="mouseup"){
try{document.dispatchEvent(new MouseEvent(type,opt));}catch(e){}
try{window.dispatchEvent(new MouseEvent(type,opt));}catch(e){}
}
}
function fire(type){fireTo(targetAt(),type,0);}
function fireAt(){fire("pointerdown");fire("mousedown");fire("pointerup");fire("mouseup");fire("click");}

var downAt=0,lpTimer=null,holdDrag=false,dragEl=null;
vmLayer.addEventListener("contextmenu",function(ev){try{ev.preventDefault();}catch(e){}});
vmLayer.addEventListener("pointerdown",function(ev){
try{ev.preventDefault();}catch(e){}
dragging=true;moved=0;downAt=Date.now();downX=ev.clientX;downY=ev.clientY;
holdDrag=false;
clearTimeout(lpTimer);
// 长按 450ms 不动 = 按下鼠标左键不放，之后手指移动就是"拖动窗口"
lpTimer=setTimeout(function(){
if(!dragging||moved>20)return;
// 按下那一刻锁定目标元素：拖动过程中光标会划过别的元素，事件必须送给同一个对象
dragEl=targetAt();
holdDrag=true;
fireTo(dragEl,"pointerdown",1);fireTo(dragEl,"mousedown",1);
},450);
});
vmLayer.addEventListener("pointermove",function(ev){
if(!dragging)return;
var dx=ev.clientX-downX,dy=ev.clientY-downY;
if(Math.abs(dx)<1&&Math.abs(dy)<1)return;
moved+=Math.abs(dx)+Math.abs(dy);
if(!holdDrag&&moved>20){clearTimeout(lpTimer);}
cx=Math.min(innerWidth-2,Math.max(2,cx+dx));
cy=Math.min(innerHeight-2,Math.max(2,cy+dy));
downX=ev.clientX;downY=ev.clientY;drawCur();
if(holdDrag){fireTo(dragEl,"pointermove",1);fireTo(dragEl,"mousemove",1);}
});
vmLayer.addEventListener("pointerup",function(ev){
clearTimeout(lpTimer);dragging=false;
if(holdDrag){holdDrag=false;fireTo(dragEl,"pointerup",0);fireTo(dragEl,"mouseup",0);dragEl=null;return;}
// 抖动容忍 14px；按得很快（<350ms）也算点按
if(moved<14||Date.now()-downAt<350)fireAt();
});
if(!window.PointerEvent){
vmLayer.addEventListener("touchend",function(ev){
var t=ev.changedTouches&&ev.changedTouches[0];if(!t)return;
try{ev.preventDefault();}catch(e){}
dragging=false;clearTimeout(lpTimer);
if(holdDrag){holdDrag=false;fireTo(dragEl,"mouseup",0);dragEl=null;return;}
if(moved<14)fireAt();
},{passive:false});
}
try{window.addEventListener("resize",function(){if(vmOn){cx=Math.min(cx,innerWidth-2);cy=Math.min(cy,innerHeight-2);drawCur();}});}catch(e){}

// ---------------- 设置面板 ----------------
on("cfgbtn",function(){cfg.classList.toggle("on");cfgOpen=cfg.classList.contains("on");});

// ---------------- 退出登录 ----------------
// 网关开了 -auth 才有这一项：/api/__nwg/info 的 auth 字段是公开的，未登录也能读。
// 上游页面本身没有"退出"入口，用户又常常一直待在顶层应用里，所以放进工具条。
// 鉴权开关由服务端在 /api/__nwg/inject.js 里直接下发（AUTH=1/0）。
// 不能在页面里 fetch/XHR 去问 /api/__nwg/info：上游应用会改写这两个对象，
// 绿联/飞牛的 fetch 与 XMLHttpRequest(异步) 都会被重写成上游地址（实测拿到 Lucky 404 页），
// 解析失败就永远不显示按钮。服务端下发则没有任何网络与竞态问题。
try{
if(AUTH){var lo=sr.getElementById("lo");if(lo)lo.style.display="";}
}catch(e){}
on("lo",function(){try{location.href=(M||"")+"/logout";}catch(e){}});

// ---------------- 展开 / 收起 ----------------
var open=false,timer=null,IDLE=3000;
function bump(){if(!open)return;if(timer){clearTimeout(timer);timer=null;}
if(cfgOpen)return;   // 设置面板开着就不挂收起计时器
timer=setTimeout(function(){show(false);},IDLE);}
function show(on2){
open=on2;bar.classList.toggle("on",on2);
if(timer){clearTimeout(timer);timer=null;}
if(!on2){try{cfg.classList.remove("on");}catch(e){}cfgOpen=false;applyPos();return;}
try{openRect=bar.getBoundingClientRect();}catch(e){}
openedAt=Date.now();
// 展开的面板一律垂直居中：手柄在屏幕下方时，往下堆会把底部按钮顶出屏幕。
bar.style.top="50%";bar.style.transform="translateY(-50%)";
// 面板比屏幕还高的话（小屏 + 大字号），改成贴顶 12px 并在条内滚动
setTimeout(function(){
if(!open)return;
var r=bar.getBoundingClientRect();
if(r.height>innerHeight-24||r.top<8){bar.style.top="12px";bar.style.transform="none";}
},0);
timer=setTimeout(function(){if(cfgOpen){bump();return;}show(false);},IDLE);   // 设置面板开着就不自动收
}
bar.addEventListener("pointerdown",function(){bump();},true);
bar.addEventListener("input",function(){bump();},true);
try{cfg.addEventListener("pointerdown",function(){bump();},true);}catch(e){}

// 拖拽定位：按住手柄（或展开后条子的空白处）不放，上下左右拖到哪儿就放哪儿。
// 拖动超过 8px 才算拖，没动就当成点击开合，这样拖和点不会互相打架。
// 位置只有两个自由度：贴左边还是贴右边 + 上下位置。
// 拖动时自由跟手，松手自动吸到最近的一侧，永远"贴边"，不悬浮在页面中间挡内容。
var POS={side:"l",y:null};
try{var _ps=JSON.parse(localStorage.getItem("nwg-bar-pos")||"null");
if(_ps&&_ps.side==="r")POS.side="r";
if(_ps&&typeof _ps.y==="number")POS.y=_ps.y;}catch(e){}
function clampY(y){
var r=bar.getBoundingClientRect();
var h=r.height||60;
return Math.max(0,Math.min(innerHeight-h,y));
}
function applyPos(){
bar.classList.toggle("R",POS.side==="r");
try{cfg.classList.toggle("R",POS.side==="r");}catch(e){}
bar.style.right=POS.side==="r"?"0px":"auto";
bar.style.left=POS.side==="r"?"auto":"0px";
if(POS.y===null){bar.style.top="";bar.style.transform="";}
else{POS.y=clampY(POS.y);bar.style.top=POS.y+"px";bar.style.transform="none";}
}
applyPos();
try{window.addEventListener("resize",function(){applyPos();});}catch(e){}
var ST=sr.getElementById("stripe"),lastTap=0;
var dragOn=false,dragMoved=0,startX=0,startY=0,grabX=0,grabY=0;
function dragStart(ev){
if(ev.target&&(ev.target.tagName==="BUTTON"||ev.target.tagName==="INPUT"||ev.target.id==="zl"))return;
dragOn=true;dragMoved=0;
startX=ev.clientX;startY=ev.clientY;
var r=bar.getBoundingClientRect();grabX=ev.clientX-r.left;grabY=ev.clientY-r.top;
}
function dragMove(ev){
if(!dragOn)return;
var dx=ev.clientX-startX,dy=ev.clientY-startY;
if(dragMoved<8&&Math.abs(dx)+Math.abs(dy)<8)return;
dragMoved=100;
try{ev.preventDefault();}catch(e){}
var r=bar.getBoundingClientRect();
// 拖动中左右位置完全跟手，纵向夹在视口内
var x=Math.max(0,Math.min(innerWidth-r.width,ev.clientX-grabX));
var y=clampY(ev.clientY-grabY);
bar.style.right="auto";bar.style.left=x+"px";
bar.style.top=y+"px";bar.style.transform="none";
}
function fireToggle(){var t=Date.now();if(t-lastTap<300)return;lastTap=t;show(!open);}
function dragEnd(ev){
if(!dragOn)return;dragOn=false;
if(dragMoved>=8){
// 松手吸附到最近的一侧边
var r=bar.getBoundingClientRect();
POS.side=(r.left+r.width/2<innerWidth/2)?"l":"r";
POS.y=Math.round(clampY(r.top));
applyPos();
try{localStorage.setItem("nwg-bar-pos",JSON.stringify({side:POS.side,y:POS.y}));}catch(e){}
return;
}
// 没拖动 = 点击手柄 → 开合
fireToggle();
}
bar.addEventListener("pointerdown",dragStart);
try{document.addEventListener("pointermove",dragMove,true);document.addEventListener("pointerup",dragEnd,true);}catch(e){}
if(!window.PointerEvent){
ST.addEventListener("touchstart",function(ev){dragStart(ev.touches?ev.touches[0]:ev);},{passive:false});
document.addEventListener("touchmove",function(ev){dragMove(ev.touches?ev.touches[0]:ev);},{passive:false});
document.addEventListener("touchend",function(ev){dragEnd(ev.changedTouches?ev.changedTouches[0]:ev);});
}
// 点/摸到条外立即收起（设置面板和虚拟鼠标不在此列）
try{document.addEventListener("pointerdown",function(ev){
if(!open)return;
var path=ev.composedPath?ev.composedPath():[];
if(path.indexOf(host)>=0||path.indexOf(bar)>=0||path.indexOf(cfg)>0)return;
// 点面板外就收（面板自身的 pointerdown 已被上面拦掉，所以点面板里不会误收）。
show(false);},true);}catch(e){}
bar.addEventListener("click",function(ev){
var n=ev.target;
// 点按钮不收起：连续调缩放/刷新要走很多下，只重置 3 秒空闲计时
if(n&&n.tagName==="BUTTON"){bump();return;}
// 有些环境只给 click 不给 pointerup，这里补一刀；300ms 去重，不会和 dragEnd 打架
fireToggle();
});
try{cfg.addEventListener("pointerdown",function(ev){ev.stopPropagation();});}catch(e){}

try{(document.documentElement||B2).appendChild(host);}catch(e){}
}catch(e){}}

var INSTALLERS=[
["topbar",hookTopBar],
["fetch",hookFetch],["xhr",hookXHR],["beacon",hookBeacon],
["websocket",hookWebSocket],["eventsource",hookEventSource],["errors",hookErrors],
["worker",hookWorker],["sharedworker",hookSharedWorker],["importscripts",hookImportScripts],
["form",hookForm],["history",hookHistory],["loc",hookLocation],["navfn",hookNavFunctions],["open",hookOpen],["links",hookLinks],
["attrs",hookAttrs],["docwrite",hookDocWrite],["attrscan",hookAttrScan]
];
for(var ii=0;ii<INSTALLERS.length;ii++){try{INSTALLERS[ii][1]();}catch(e){}}

}catch(e){}})();
