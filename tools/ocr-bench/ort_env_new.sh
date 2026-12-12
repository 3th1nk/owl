#!/usr/bin/env bash
# 在目标 Linux 机器（x86-64，glibc ≥ 2.28）上准备"当前版 onnxruntime"的基线环境：
# 系统 Python 太旧装不了新版时，用 Miniforge 在指定目录内装一套独立 Python，再装最新的 onnxruntime。
# 安装包直接下到目标机器（先清华镜像，后 GitHub 官方发行页），按 GitHub 官方接口给出的 SHA256 校验后才执行。
# 全部落在指定目录内，不改系统环境，删除即清理。
# 用法：bash ort_env_new.sh <目录>
set -euo pipefail
if [ $# -lt 1 ] || [ -z "$1" ]; then
  echo "用法：bash ort_env_new.sh <目录>" >&2
  exit 2
fi
HERE=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$1"
S=$(cd "$1" && pwd)
cd "$S"
MF=$S/mf
# Miniforge 的版本与校验值需成对更新：校验值取自 GitHub 官方接口
# https://api.github.com/repos/conda-forge/miniforge/releases/latest （各资产的 digest 字段）。
F=Miniforge3-26.9.4-2-Linux-x86_64.sh
SHA=bbaf16b3897da24c4be50315934ba74848f617b4495982841d6a0a60e0edbbdf
URLS=(
  # 镜像只有 LatestRelease 目录：用带版本号的文件名，上游发新版后该文件名失效（404），不会悄悄换成别的文件。
  "https://mirrors.tuna.tsinghua.edu.cn/github-release/conda-forge/miniforge/LatestRelease/$F"
  "https://github.com/conda-forge/miniforge/releases/download/26.9.4-2/$F"
)
if [ ! -x "$MF/bin/python" ]; then
  for u in "${URLS[@]}"; do
    # 已有完整安装包（校验相符）就不再下载；下了一半的会断点续传。
    if [ -s "$F" ] && [ "$(sha256sum "$F" | cut -d' ' -f1)" = "$SHA" ]; then break; fi
    curl -fsSL --connect-timeout 10 --max-time 1800 -C - -o "$F" "$u" || true
  done
  if [ ! -s "$F" ] || [ "$(sha256sum "$F" | cut -d' ' -f1)" != "$SHA" ]; then
    echo "Miniforge 安装包下载失败或校验不符：$F（删除后可重试；上游发新版后需更新本脚本里的版本与校验值）" >&2
    exit 1
  fi
  echo "Miniforge 安装包校验通过，安装到 $MF ..."
  bash "$F" -b -p "$MF" >/dev/null
fi
"$MF/bin/python" -m pip install -q --no-cache-dir --disable-pip-version-check \
  -i https://pypi.tuna.tsinghua.edu.cn/simple onnxruntime numpy
"$MF/bin/python" -c 'import sys, numpy, onnxruntime; print("独立 Python %s | onnxruntime %s | numpy %s" % (sys.version.split()[0], onnxruntime.__version__, numpy.__version__))'
bash "$HERE/fetch_models.sh" "$S/models"
cat <<EOF
环境已就绪。整模型基线与逐算子耗时分解（当前版运行时直接加载原模型）：
  $MF/bin/python $HERE/ort_bench.py $S/models
  $MF/bin/python $HERE/ort_profile.py $S/models/PP-OCRv6_det_small.onnx 1,3,1248,1760
EOF
