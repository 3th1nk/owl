#!/usr/bin/env bash
# Prepare an isolated Go environment on the target Linux machine (x86-64): toolchain, module cache, build cache all inside the given dir,
# system environment untouched; delete the dir to fully clean up. Generates env.sh in that dir; source it before running benchmarks.
# Toolchain tries domestic mirrors then the official source in order (large transfers from the official source tend to stall on this network).
# Usage: bash setup_go.sh <dir>
set -euo pipefail
if [ $# -lt 1 ] || [ -z "$1" ]; then
  echo "Usage: bash setup_go.sh <dir> (installation dir for toolchain and caches)" >&2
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
    if curl -fsSL --connect-timeout 10 --max-time 600 -o go.tgz "$u"; then ok=1; echo "Go toolchain downloaded from $u"; break; fi
  done
  [ "$ok" = 1 ] || { echo "Go toolchain download failed"; exit 1; }
  tar xzf go.tgz && rm go.tgz
fi
cat > "$S/env.sh" <<ENV
export PATH="$S/go/bin:\$PATH"
export GOPATH="$S/gopath" GOCACHE="$S/gocache" GOMODCACHE="$S/gopath/pkg/mod" GOTOOLCHAIN=local GOFLAGS=-mod=mod CGO_ENABLED=0
export GOPROXY=https://goproxy.cn,direct
ENV
"$S/go/bin/go" version
