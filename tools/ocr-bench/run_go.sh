#!/usr/bin/env bash
# OCR 引擎可行性的 Go 侧基准一键脚本：只用合成数据，不需要模型文件。
# 各段量什么见同目录 README；对应的数字记在 AGENTS.md「调研环境备注」的
# 「卷积核实测」「自写深度卷积核原型」「Go 侧对照」三条里。
# 前提：Go 1.27（本模块声明要求）。gomlx 的 SIMD 核以 GOEXPERIMENT=simd 门控，不设会被静默编译掉、
# 没有任何告警——A 段就是故意不带该标志，量"用户不设标志时"的性能。
# 用法：bash run_go.sh（在任意目录下执行均可；二进制与 profile 写临时目录，不落在仓库里）
set -euo pipefail
cd "$(dirname "$0")"
export CGO_ENABLED=0
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

echo "================ 机器 ================"
echo "$(uname -srm)  | $(go version)"
case "$(uname -s)" in
  Linux) lscpu 2>/dev/null | grep -E "^(Architecture|CPU\(s\)|Model name|Thread|Core|Socket|Vendor|Flags)" | cut -c1-260 || true
         tr ' ' '\n' < <(grep -m1 "^flags" /proc/cpuinfo) | grep -xE "avx2|avx512f|sve|sme|sme2|asimd" | sort -u | tr '\n' ' ' | sed 's/^/本机 SIMD 特性: /'; echo ;;
  Darwin) sysctl -n machdep.cpu.brand_string; echo "核数: $(sysctl -n hw.ncpu)（性能核 $(sysctl -n hw.perflevel0.physicalcpu 2>/dev/null) / 能效核 $(sysctl -n hw.perflevel1.physicalcpu 2>/dev/null)）" ;;
  *) echo "(未识别的系统: $(uname -a))" ;;
esac
echo

echo "======== A. 默认构建（不带 GOEXPERIMENT=simd，即用户不设标志时得到的性能）========"
go run ./conv
echo
echo "======== B. GOEXPERIMENT=simd，全核 ========"
GOEXPERIMENT=simd go run ./conv
echo
echo "======== C. GOEXPERIMENT=simd，单核（看多核扩展性）========"
GOEXPERIMENT=simd go run ./conv 1 | sed -n '2,4p'
echo
echo "======== D. 实际调用的 SIMD 核 ========"
GOEXPERIMENT=simd go build -o "$TMP/convprof" ./convprof
(cd "$TMP" && ./convprof >/dev/null)
for t in conv3x3 conv1x1; do
  echo "  [$t]"
  go tool pprof -top -nodecount=5 "$TMP/convprof" "$TMP/prof_$t.cpu" 2>/dev/null \
    | awk 'NR>5 && $6 ~ /gobackend|generic|Generic/ {printf "    %6s %-7s %s\n",$1,$2,$6}' \
    | sed 's#github.com/gomlx/compute/internal/gobackend/##' | cut -c1-120
done
echo
echo "======== E. 自写深度卷积原型（可移植 simd，零填充，步长 1）========"
echo "-- 全核 --"
GOEXPERIMENT=simd go run ./dwconv
echo "-- 单核 --"
GOEXPERIMENT=simd go run ./dwconv 1 | tail -4
echo
if [ "$(go env GOARCH)" = amd64 ]; then
  echo "======== E2. 同一原型，GOAMD64=v3 构建（向量宽度随微架构级别变化，需 CPU 支持 AVX2）========"
  echo "-- 全核 --"
  GOAMD64=v3 GOEXPERIMENT=simd go run ./dwconv | tail -5
  echo "-- 单核 --"
  GOAMD64=v3 GOEXPERIMENT=simd go run ./dwconv 1 | tail -4
  echo
fi
echo "======== G. 卷积建图方式的数值校验（只计时不看结果之前，先证明算的是对的东西）========"
GOEXPERIMENT=simd go run ./convcheck
echo
echo "======== H. 链式小算子：39 层串行 1x1 卷积的逐算子开销 ========"
echo "-- 全核 --"
GOEXPERIMENT=simd go run ./chain
echo "-- 单核 --"
GOEXPERIMENT=simd go run ./chain 1
echo
echo "======== I. 执行同步性：单次计时应等于循环均值 ========"
GOEXPERIMENT=simd go run ./synctest
