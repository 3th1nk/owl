#!/usr/bin/env bash
# 在目标 Linux 机器（x86-64）上用系统 Python 准备 onnxruntime 基线环境，不经 pip：
# 用 curl 从 PyPI 下轮子（wheel 即 zip），用 Python 标准库 zipfile 解进 <目录>/py；
# 模型直接在目标机器上从 ModelScope 下载到 <目录>/models。全部落在指定目录内，删除即清理。
# 装的是 1.16.3——最后一个仍提供 manylinux2014（glibc 2.17 即可）轮子的版本，供装不了新版的旧机器
# 建同口径基线；系统 Python 是 3.7 时只能到 1.14.1（1.15 起没有 3.7 的轮子）。要当前版用 ort_env_new.sh。
# 模型文件是 ONNX IR 10，旧版运行时只认 9 或 8，所以另生成只降了 IR 版本的副本到 <目录>/models-lowir
# （原文件不动，见 lower_ir.py）。
# 用法：bash ort_env.sh <目录> [Python 版本，如 310；缺省自动判断]
set -euo pipefail
if [ $# -lt 1 ] || [ -z "$1" ]; then
  echo "用法：bash ort_env.sh <目录> [Python 版本，如 310]" >&2
  exit 2
fi
HERE=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$1"
S=$(cd "$1" && pwd)
cd "$S"
PY=python3
PYVER=${2:-$("$PY" -c 'import sys; print("%d%d" % sys.version_info[:2])')}
case "$PYVER" in
  37) ORT_VERS="1.14.1"; NUMPY_VERS="1.21.6"; PROTOBUF_VERS="3.20.3"; SYMPY_VER=1.11.1 ;;
  *)  ORT_VERS="1.16.3 1.15.1"; NUMPY_VERS="1.26.4 1.24.4 1.21.6"; PROTOBUF_VERS="4.24.4"; SYMPY_VER=1.13.3 ;;
esac
mkdir -p py wheels models models-lowir

# pick <包> <版本...>：按顺序取第一个有匹配轮子的版本，下载并解包。
pick() {
  local pkg=$1; shift
  for ver in "$@"; do
    local json url f
    json=$(curl -fsSL --connect-timeout 10 --max-time 30 "https://pypi.org/pypi/$pkg/$ver/json") || continue
    url=$(printf '%s' "$json" | "$PY" "$HERE/pick_wheel.py" "$PYVER" "$NATIVE") || continue
    [ -n "$url" ] || continue
    f="wheels/${url##*/}"
    [ -s "$f" ] || curl -fsSL --connect-timeout 10 --max-time 600 -o "$f" "$url"
    "$PY" -m zipfile -e "$f" py >/dev/null
    echo "  $pkg==$ver"
    return 0
  done
  echo "  $pkg：没有匹配的轮子"; return 1
}

echo "准备 Python 依赖到 $S/py（python $PYVER，不经 pip）..."
NATIVE=1 pick onnxruntime $ORT_VERS
NATIVE=1 pick numpy $NUMPY_VERS
NATIVE=0 pick protobuf $PROTOBUF_VERS
NATIVE=0 pick flatbuffers 24.3.25 23.5.26
NATIVE=0 pick sympy $SYMPY_VER
NATIVE=0 pick mpmath 1.3.0
NATIVE=0 pick packaging 23.2
NATIVE=0 pick coloredlogs 15.0.1
NATIVE=0 pick humanfriendly 10.1

bash "$HERE/fetch_models.sh" models

# 模型是 IR 10；1.14 最高只认 8，1.15 起认 9。算子集是 opset 9/11，旧版都支持，
# 所以另生成只降 IR 版本的副本来测，原文件不动。
case "$PYVER" in 37) IR_MAX=8 ;; *) IR_MAX=9 ;; esac
"$PY" "$HERE/lower_ir.py" models models-lowir "$IR_MAX"

cat <<EOF
环境已就绪。整模型基线与逐算子耗时分解（用降过 IR 版本的模型副本）：
  PYTHONPATH=$S/py $PY $HERE/ort_bench.py $S/models-lowir
  PYTHONPATH=$S/py $PY $HERE/ort_profile.py $S/models-lowir/PP-OCRv6_det_small.onnx 1,3,1248,1760
EOF
