# 飞牛 fnOS 版（lanbrowser）

`fnos/backend` 与 `fnos/www` 是飞牛 fpk 用的那一份源码：**不带绿联换 token 跳板**（`ugtoken.go` 已移除，`--base /app/lanbrowser` 由启动脚本传入）。绿联 UPK 走上一级 `port-mode/`，那边的 SSO 与换 token 是必需的。

前置修复已包含在这两份里：上游对页面导航回 `3xx` 且 body 为空时，把读走的 body 重新挂回去（否则 ReverseProxy 去读已关闭的 body，连接被 abort，外层报 `failed to forward request`，Unraid 登录成功那条 `302 → /Main` 就是这种）。

## 构建

```bash
cd fnos/backend
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -buildvcs=false -o app_serv_arm64 .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -buildvcs=false -o app_serv_amd64 .
```

## 打包

fnpack 工程结构：`manifest` + `app/nwg/{app_serv,start.sh,www}` + `app/ui` + `cmd/` + `wizard/`。

```bash
fnpack build -d <工程目录>
```

manifest 关键字段：

| 字段 | 值 |
|---|---|
| `appname` | `lanbrowser` |
| `platform` | `arm` / `x86` |
| `desktop_applaunchname` | `lanbrowser.LAN` |
| `service_port` | `21010` |

`changelog` 必须单行，写续行会报 `key-value delimiter not found`。

包内 `app/nwg/start.sh` 与本目录 `start.sh` 一致：`--port 21010 --base /app/lanbrowser --sock <pkg>/app.sock --insecure`。
