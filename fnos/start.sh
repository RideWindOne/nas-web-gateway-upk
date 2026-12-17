#!/bin/bash
# 飞牛生命周期脚本只跑这个入口：前台进程、pid 交给 cmd/main 管。
# 桌面入口走飞牛统一网关（Unix socket + /app/lanbrowser 前缀），
# 同时保留 21010 端口直连，便于排查与本地调试。
set -u
APP_DIR="$(cd "$(dirname "$0")" && pwd)"
PKG_DEST="$(cd "${APP_DIR}/.." && pwd)"
DATA_ROOT="${TRIM_PKGVAR:-${PKG_DEST}/var}"
DATA_DIR="${DATA_ROOT}/data"
mkdir -p "${DATA_DIR}" 2>/dev/null || true
exec "${APP_DIR}/app_serv" \
    --port 21010 \
    --www "${APP_DIR}/www" \
    --data "${DATA_DIR}" \
    --base /app/lanbrowser \
    --sock "${PKG_DEST}/app.sock" \
    --insecure
