# 内网浏览器（com.ridewind.naswebgateway）

装在绿联 NAS 上的原生 UPK 应用。通过 NAS 访问所在局域网内的设备——路由、NAS、摄像头等。

页面在自己浏览器里渲染，不起远端桌面、不转视频流；代理由 NAS 上的 Go 服务完成，地址改写、SPA 修复、登录态持久化都在这一层处理。

## 组成

| 路径 | 作用 |
|---|---|
| `backend/` | Go 服务：`/api/p/<seg>/` 反向代理、HTML/CSS/JS 地址改写、Service Worker 配套、收藏/历史/应用卡片持久化 |
| `rootfs_common/www/` | 前端：地址栏 + 标签栏 + 菜单、多标签并排、虚拟鼠标、缩放、横屏、沉浸查看 |
| `rootfs_common/www/sw.js`、`boot.html` | Service Worker 透明转发层与引导页（解决 SPA 首帧路由错乱） |
| `project.yaml` | UPK 打包声明（`app_id`、端口 21010、`proxy_path /api`、`open_type inner`） |
| `rootfs_arm64/app/`、`rootfs_amd64/app/` | 各架构的 `app_serv` 二进制（构建产物，不入库） |

## 构建

```bash
# 后端（在任意 Linux + Go 环境交叉编译）
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -buildvcs=false \
  -o rootfs_arm64/app/app_serv ./backend
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -buildvcs=false \
  -o rootfs_amd64/app/app_serv ./backend

# 打包（ugcli 在 UGOS 打包工具链里）
/Users/wind/ugcli/ugcli pack --arch arm64 --build 50
/Users/wind/ugcli/ugcli pack --arch amd64 --build 50
```

产物在 `build_dir/pkgs/upk/`，命名形如
`arm64_nasync_com.ridewind.naswebgateway_0.1.0.0050.upk`。

## 安装

在 UGOS 应用中心添加三方商店源后直接安装（源地址）：

```
https://raw.githubusercontent.com/RideWindOne/kmodloader-upk/main/apps.json
```

商店按 `upk_version` 判断更新，装好后在桌面或 App 里点开即用，端口 21010。

数据落在 `/volume1/@appstore/com.ridewind.naswebgateway/shared/persist/`（`apps.json`、`cookies.json`、`history.json`），跨升级保留；首次启动若 `shared` 还是空的，会自动把旧版 `@appdata` 里的卡片/历史/登录态迁过来，升级不会看起来像“数据没了”。

## 关键设计

- **`start_cmd` 直接指向静态二进制**：unit 带 `TemporaryFileSystem=/:ro`，沙箱里没有 `/bin/sh`，任何 `#!/bin/sh` 脚本都会 203/EXEC。
- **`proxy_path` 必须是真实前缀（`/api`）**：写成 `/` 会生成 `location ~ ^//`，什么都匹配不到；静态页面由网关直发，代理挂 `/api`。
- **Service Worker 转发层**：飞牛的 SPA 会走 `location.href = '/login?redirect_uri=...'`、`import('/assets/xx.js')` 这类绕过注入 hook 的路径，靠 SW 把干净路径透明转成 `/api/p/<seg>/...` 才稳。
- **seg 携带 UA 意图**：base64 里以 `d|` 为前缀表示「按电脑 UA 请求」，页面里所有改写出的子资源地址都继承同一个 seg，所以单个网页应用勾选「访问电脑版」后整站一致。

## 必须 HTTPS（Service Worker 的前提）

前端依赖 Service Worker 做透明转发：让 iframe 的地址停在干净路径上，SPA 的整页跳转和动态 import 才不会绕开前缀。浏览器只在**安全上下文**里注册 Service Worker，也就是 `https://` 或 `localhost` / `127.0.0.1`。

- 用**内网穿透**（Cloudflare Tunnel、frp + 证书、UGREENlink 之类）访问时，穿透侧通常会自动套 TLS，拿到的就是 https 域名，SW 正常注册，无需额外配置。
- 如果**自己部署**、直接用 `http://<内网IP>:<端口>` 打开，浏览器会拒绝注册 SW。这种访问方式下代理模式的前缀转发会失效，表现为部分页面白屏或资源 404。需要自己套一层 TLS：NAS 反代加证书，或用带自动证书的隧道，然后用 `https://` 域名访问。

> **打开方式建议优先用「整页打开」。** 内嵌模式受 iframe 限制较多：X-Frame-Options / Content-Security-Policy 的 frame-ancestors、frame-bust、SameSite Cookie、第三方存储隔离等都会导致部分网站直接打不开或登录态丢失；这类站点只能走整页打开。
>
> 整页打开模式下页面直接占据窗口，对 SW 的依赖也小一些；内嵌（页内嵌入）模式强依赖 SW，务必走 https。

## 端口模式变体（`port-mode/`）

同一套代码的另一种安装形态：不设 `proxy_path`，改用 `dynamic_port` + `open_type: tab`，
桌面图标直连应用端口，请求是干净的根路径（和 Docker 形态一致）。

- `port-mode/project.yaml`：`app_id: com.ridewind.naswebgateway.port`，显示名「内网浏览器(端口模式)」
- `port-mode/backend/`：当前版本的 Go 源码（含 `assets/inject.tpl.js` 等嵌入资源）；upk 这条线是「latest + 面板免登录」：`UGAPP_INSTALL_DIR` 存在时 `NWG_TRUST_COOKIE` 默认 `ugreen-proxy-token`，`isGatewayUI()` 只拦 `/__ui`，`/api/__nwg/*` 接受面板 SSO
- `port-mode/rootfs_common/www/`：当前前端，自带两个默认应用（光猫 / 路由器）
- 打包：`cd port-mode && UGCLI=/path/to/ugcli ./build.sh <build号>`

产物命名 `{arch}_nasync_com.ridewind.naswebgateway.port_<版本>.<build>.upk`，
二进制和 `build_dir/` 已在 `.gitignore` 中排除，成品走 Release。

## 飞牛 fnOS 版（`fnos/`）

同一套代码的第三种安装形态：`fnpack` 打包的 `.fpk`，应用名 `lanbrowser`，桌面入口走飞牛统一网关
（Unix socket + `/app/lanbrowser` 前缀），同时保留 21010 端口直连。

- `fnos/backend/`：**去绿联版**源码——没有 `ugtoken.go`、没有 `/t/` 换 token 跳板，信任 cookie 由 `NWG_TRUST_COOKIE` 指定、默认不启用
- `fnos/www/`：同一份前端（绿联「凭证」入口已去掉）
- `fnos/start.sh`：包内 `app/nwg/start.sh`，`--port 21010 --base /app/lanbrowser --sock <pkg>/app.sock --insecure`
- 构建与 manifest 字段见 `fnos/README.md`

命名沿革：`naswebgateway` 在 **0.1.0.0197** 改为 `lanbrowser`（桌面入口、网关前缀、数据目录随之变化，应用中心视为新应用，需重新安装）。绿联 UPK 的 `app_id` 不换，仍是 `com.ridewind.naswebgateway`，改名不换 id 才能增量升级。

## 反向代理的已知红线（0.1.0.0198 / 273 起）

上游对一次页面导航回 `3xx` 且 **body 长度为 0** 时（Unraid 登录成功 `302 → /Main` 就是），文档注入分支把 body 读走并 `Close` 之后不再回写，`ReverseProxy` 随后去读已关闭的 body，日志里是 `http: read on closed response body`，连接被 abort，外层代理合成纯文本 500 `failed to forward request`；刷新一次就正常，因为第二次已经是登录后页面。

修法在 `proxy2.go` 的文档注入分支：`rerr != nil || len(body) == 0 || isRedirectCode(status)` 一律重新挂回 `resp.Body` 并同步 `Content-Length`，且不再往 3xx 响应体注入 HTML。Docker 镜像、绿联 upk、飞牛 fpk 三套产物都包含该修复。

## 目录与产物对应

| 目录 | 对应产物 |
|---|---|
| `port-mode/` | 绿联 upk，`com.ridewind.naswebgateway`（latest 线 + 面板免登录两处补丁，不含换 token / 凭证页） |
| `fnos/` | 飞牛 fpk，应用名 `lanbrowser` / `lanbrowserport` |
| `backend/`、`rootfs_*` | 最早的 0174 版结构，仅作历史留档，不再出包 |

