#!/bin/bash
# 端口模式变体：open_type: tab + dynamic_port，桌面图标直连应用端口，不走 /api 前缀
set -euo pipefail
HERE="$(cd "$(dirname "$0")" && pwd)"
ROOT="$(dirname "$HERE")"
BUILD_NO="${1:-1}"
UGCLI="${UGCLI:-ugcli}"
cd "$HERE"

for a in arm64 amd64; do
  mkdir -p "rootfs_$a/app" "rootfs_$a/shared"
  echo "== build $a =="
  ( cd backend && CGO_ENABLED=0 GOOS=linux GOARCH="$a" \
    go build -trimpath -ldflags="-s -w" -buildvcs=false \
    -o "../rootfs_$a/app/app_serv" . )
  chmod 755 "rootfs_$a/app/app_serv"
done

"$UGCLI" check --path .
rm -rf build_dir
"$UGCLI" pack --arch arm64 --build "$BUILD_NO"
"$UGCLI" pack --arch amd64 --build "$BUILD_NO"
ls -lh build_dir/pkgs/upk/*.upk
