#!/usr/bin/env bash
# Prepare an onnxruntime baseline environment with system Python on the target Linux machine (x86-64), without pip:
# download wheels from PyPI with curl (a wheel is a zip), extract into <dir>/py with Python stdlib zipfile;
# download models directly on the target machine from ModelScope into <dir>/models. Everything stays inside the given dir; delete it to clean up.
# Installs 1.16.3 -- the last version still shipping manylinux2014 (glibc 2.17 is enough) wheels, for old machines
# that cannot install newer ones, with the same criterion; system Python 3.7 can only go up to 1.14.1 (no 3.7 wheels since 1.15). Use ort_env_new.sh for the current version.
# Model files are ONNX IR 10; old runtimes only accept 9 or 8, so copies with only the IR version lowered are generated into <dir>/models-lowir
# (originals untouched, see lower_ir.py).
# Usage: bash ort_env.sh <dir> [Python version, e.g. 310; auto-detected by default]
set -euo pipefail
if [ $# -lt 1 ] || [ -z "$1" ]; then
  echo "Usage: bash ort_env.sh <dir> [Python version, e.g. 310]" >&2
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

# pick <pkg> <version...>: take the first version with a matching wheel in order, download and unpack.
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
  echo "  $pkg: no matching wheel"; return 1
}

echo "Preparing Python dependencies into $S/py (python $PYVER, no pip)..."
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

# Models are IR 10; 1.14 accepts at most 8, 1.15+ accepts 9. Opsets are 9/11, supported by old versions,
# so copies with only the IR version lowered are generated for testing, originals untouched.
case "$PYVER" in 37) IR_MAX=8 ;; *) IR_MAX=9 ;; esac
"$PY" "$HERE/lower_ir.py" models models-lowir "$IR_MAX"

cat <<EOF
Environment ready. Full-model baseline and per-op timing breakdown (using IR-lowered model copies):
  PYTHONPATH=$S/py $PY $HERE/ort_bench.py $S/models-lowir
  PYTHONPATH=$S/py $PY $HERE/ort_profile.py $S/models-lowir/PP-OCRv6_det_small.onnx 1,3,1248,1760
EOF
