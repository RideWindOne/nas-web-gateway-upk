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
- `port-mode/backend/`：当前版本的 Go 源码（含 `assets/inject.tpl.js` 等嵌入资源）
- `port-mode/rootfs_common/www/`：当前前端，自带两个默认应用（光猫 / 路由器）
- 打包：`cd port-mode && UGCLI=/path/to/ugcli ./build.sh <build号>`

产物命名 `{arch}_nasync_com.ridewind.naswebgateway.port_<版本>.<build>.upk`，
二进制和 `build_dir/` 已在 `.gitignore` 中排除，成品走 Release。
