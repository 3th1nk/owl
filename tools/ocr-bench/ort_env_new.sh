#!/usr/bin/env bash
# Prepare a "current onnxruntime" baseline environment on the target Linux machine (x86-64, glibc >= 2.28):
# when system Python is too old for new versions, install a standalone Python with Miniforge inside the given dir, then install latest onnxruntime.
# Installers are downloaded directly to the target machine (Tsinghua mirror first, then GitHub official releases), verified against the SHA256 from the GitHub API before execution.
# Everything stays inside the given dir; system environment untouched, delete it to clean up.
# Usage: bash ort_env_new.sh <dir>
set -euo pipefail
if [ $# -lt 1 ] || [ -z "$1" ]; then
  echo "Usage: bash ort_env_new.sh <dir>" >&2
  exit 2
fi
HERE=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$1"
S=$(cd "$1" && pwd)
cd "$S"
MF=$S/mf
# Miniforge version and checksum must be updated as a pair: checksum comes from the GitHub API
# https://api.github.com/repos/conda-forge/miniforge/releases/latest (digest field of each asset).
F=Miniforge3-26.9.4-2-Linux-x86_64.sh
SHA=bbaf16b3897da24c4be50315934ba74848f617b4495982841d6a0a60e0edbbdf
URLS=(
  # Mirror only has a LatestRelease directory: use the versioned filename, so after an upstream release it 404s instead of silently changing files.
  "https://mirrors.tuna.tsinghua.edu.cn/github-release/conda-forge/miniforge/LatestRelease/$F"
  "https://github.com/conda-forge/miniforge/releases/download/26.9.4-2/$F"
)
if [ ! -x "$MF/bin/python" ]; then
  for u in "${URLS[@]}"; do
    # Skip download if a complete installer (matching checksum) exists; partial downloads resume.
    if [ -s "$F" ] && [ "$(sha256sum "$F" | cut -d' ' -f1)" = "$SHA" ]; then break; fi
    curl -fsSL --connect-timeout 10 --max-time 1800 -C - -o "$F" "$u" || true
  done
  if [ ! -s "$F" ] || [ "$(sha256sum "$F" | cut -d' ' -f1)" != "$SHA" ]; then
    echo "Miniforge installer download failed or checksum mismatch: $F (delete it to retry; update the version and checksum in this script after an upstream release)" >&2
    exit 1
  fi
  echo "Miniforge installer verified, installing to $MF ..."
  bash "$F" -b -p "$MF" >/dev/null
fi
"$MF/bin/python" -m pip install -q --no-cache-dir --disable-pip-version-check \
  -i https://pypi.tuna.tsinghua.edu.cn/simple onnxruntime numpy
"$MF/bin/python" -c 'import sys, numpy, onnxruntime; print("Standalone Python %s | onnxruntime %s | numpy %s" % (sys.version.split()[0], onnxruntime.__version__, numpy.__version__))'
bash "$HERE/fetch_models.sh" "$S/models"
cat <<EOF
Environment ready. Full-model baseline and per-op timing breakdown (current runtime loads the original models directly):
  $MF/bin/python $HERE/ort_bench.py $S/models
  $MF/bin/python $HERE/ort_profile.py $S/models/PP-OCRv6_det_small.onnx 1,3,1248,1760
EOF
