#!/usr/bin/env bash
# One-shot Go-side benchmark for OCR engine feasibility: synthetic data only, no model files needed.
# See the README in this directory for what each section measures.
# Prerequisite: Go 1.27 (required by this module). gomlx SIMD kernels are gated by GOEXPERIMENT=simd; without it they are silently compiled out
# with no warning -- section A intentionally omits the flag to measure performance "when the user does not set it".
# Usage: bash run_go.sh (can run from any dir; binaries and profiles go to a temp dir, not the repo)
set -euo pipefail
cd "$(dirname "$0")"
export CGO_ENABLED=0
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

echo "================ Machine ================"
echo "$(uname -srm)  | $(go version)"
case "$(uname -s)" in
  Linux) lscpu 2>/dev/null | grep -E "^(Architecture|CPU\(s\)|Model name|Thread|Core|Socket|Vendor|Flags)" | cut -c1-260 || true
         tr ' ' '\n' < <(grep -m1 "^flags" /proc/cpuinfo) | grep -xE "avx2|avx512f|sve|sme|sme2|asimd" | sort -u | tr '\n' ' ' | sed 's/^/CPU SIMD features: /'; echo ;;
  Darwin) sysctl -n machdep.cpu.brand_string; echo "Cores: $(sysctl -n hw.ncpu) (performance $(sysctl -n hw.perflevel0.physicalcpu 2>/dev/null) / efficiency $(sysctl -n hw.perflevel1.physicalcpu 2>/dev/null))" ;;
  *) echo "(Unrecognized system: $(uname -a))" ;;
esac
echo

echo "======== A. Default build (no GOEXPERIMENT=simd, i.e. performance without the flag)========"
go run ./conv
echo
echo "======== B. GOEXPERIMENT=simd, all cores ========"
GOEXPERIMENT=simd go run ./conv
echo
echo "======== C. GOEXPERIMENT=simd, single core (multi-core scaling)========"
GOEXPERIMENT=simd go run ./conv 1 | sed -n '2,4p'
echo
echo "======== D. SIMD kernels actually invoked ========"
GOEXPERIMENT=simd go build -o "$TMP/convprof" ./convprof
(cd "$TMP" && ./convprof >/dev/null)
for t in conv3x3 conv1x1; do
  echo "  [$t]"
  go tool pprof -top -nodecount=5 "$TMP/convprof" "$TMP/prof_$t.cpu" 2>/dev/null \
    | awk 'NR>5 && $6 ~ /gobackend|generic|Generic/ {printf "    %6s %-7s %s\n",$1,$2,$6}' \
    | sed 's#github.com/gomlx/compute/internal/gobackend/##' | cut -c1-120
done
echo
echo "======== E. Hand-written depthwise conv prototype (portable simd, zero padding, stride 1)========"
echo "-- all cores --"
GOEXPERIMENT=simd go run ./dwconv
echo "-- single core --"
GOEXPERIMENT=simd go run ./dwconv 1 | tail -4
echo
if [ "$(go env GOARCH)" = amd64 ]; then
  echo "======== E2. Same prototype, GOAMD64=v3 build (vector width varies with microarchitecture level, requires CPU AVX2)========"
  echo "-- all cores --"
  GOAMD64=v3 GOEXPERIMENT=simd go run ./dwconv | tail -5
  echo "-- single core --"
  GOAMD64=v3 GOEXPERIMENT=simd go run ./dwconv 1 | tail -4
  echo
fi
echo "======== G. Numerical check of conv graph construction (prove correctness before timing without looking at results)========"
GOEXPERIMENT=simd go run ./convcheck
echo
echo "======== H. Chained small ops: per-op overhead of 39 serial 1x1 convolutions ========"
echo "-- all cores --"
GOEXPERIMENT=simd go run ./chain
echo "-- single core --"
GOEXPERIMENT=simd go run ./chain 1
echo
echo "======== I. Execution sync: single-shot timing should match loop mean ========"
GOEXPERIMENT=simd go run ./synctest
