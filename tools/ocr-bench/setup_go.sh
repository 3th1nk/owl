#!/usr/bin/env bash
# 在目标 Linux 机器（x86-64）上准备隔离的 Go 环境：工具链、模块缓存、编译缓存全部落在指定目录内，
# 不改系统环境，删除该目录即可完全清理。准备完会在该目录下生成 env.sh，跑基准前先 source 它。
# 工具链依次尝试国内镜像与官方源（本网络下官方源的大文件传输易停滞）。
# 用法：bash setup_go.sh <目录>
set -euo pipefail
if [ $# -lt 1 ] || [ -z "$1" ]; then
  echo "用法：bash setup_go.sh <目录>（工具链与缓存的安装目录）" >&2
  exit 2
fi
GOVER=go1.27.5
mkdir -p "$1"
S=$(cd "$1" && pwd)
cd "$S"
if [ ! -x "$S/go/bin/go" ]; then
  ok=0
  for u in https://golang.google.cn/dl/$GOVER.linux-amd64.tar.gz \
           https://mirrors.aliyun.com/golang/$GOVER.linux-amd64.tar.gz \
           https://go.dev/dl/$GOVER.linux-amd64.tar.gz; do
    if curl -fsSL --connect-timeout 10 --max-time 600 -o go.tgz "$u"; then ok=1; echo "Go 工具链下载自 $u"; break; fi
  done
  [ "$ok" = 1 ] || { echo "Go 工具链下载失败"; exit 1; }
  tar xzf go.tgz && rm go.tgz
fi
cat > "$S/env.sh" <<ENV
export PATH="$S/go/bin:\$PATH"
export GOPATH="$S/gopath" GOCACHE="$S/gocache" GOMODCACHE="$S/gopath/pkg/mod" GOTOOLCHAIN=local GOFLAGS=-mod=mod CGO_ENABLED=0
export GOPROXY=https://goproxy.cn,direct
ENV
"$S/go/bin/go" version
