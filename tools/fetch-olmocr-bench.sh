#!/usr/bin/env bash
# Fetch the olmOCR-Bench corpus (AI2's OCR evaluation benchmark):
#   bench_data/<cat>.jsonl  test cases (8 categories: baseline/present/absent/order/
#                           table/format/footnote/math; math needs KaTeX,
#                           skipped by owlbench v1)
#   bench_data/pdfs/<dir>/*.pdf  single-page PDFs (1403 files / ~338MB)
#
# Source: HF dataset allenai/olmOCR-bench; when huggingface.co is unreachable,
# jsonl comes via the hf-mirror.com mirror and PDFs via the ModelScope mirror
# (both mirrors of the official repo, files carry SHA-256, verified with the
# tools/olmocr-bench.sha256 manifest).
#
# Usage: sh tools/fetch-olmocr-bench.sh [--verify]
#   OLMOCR_BENCH_DIR  corpus root (default /tmp/olmocr-bench)
#   FULL=1            default fetches everything; this dataset has no curated
#                     subset (categories are the full set)
#
# Category -> PDF subdirectory mapping: the table_tests category's PDFs live
# in tables/ (others use the same name).
#
# Manifest convention: paths in tools/olmocr-bench.sha256 are relative to the
# **corpus root** (bench_data/...); verification must run from the corpus root
# (--verify handles this).
set -euo pipefail

BASE="${OLMOCR_BENCH_DIR:-/tmp/olmocr-bench}"
ROOT="$BASE/bench_data"
# manifest path resolved to absolute: verification cds to the corpus root, relative paths break
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
MANIFEST="$SCRIPT_DIR/../tools/olmocr-bench.sha256"
HF_MIRROR="https://hf-mirror.com/datasets/allenai/olmOCR-bench/resolve/main"
MS_API="https://modelscope.cn/api/v1/datasets/allenai/olmOCR-bench/repo"
CATS="arxiv_math headers_footers long_tiny_text multi_column old_scans old_scans_math table_tests"

fetch_jsonl() {
  local cat="$1"
  local dest="$ROOT/${cat}.jsonl"
  echo "jsonl: $cat"
  curl -sL --retry 3 --max-time 120 "$HF_MIRROR/bench_data/${cat}.jsonl" -o "$dest"
}

fetch_pdf_list() {
  # category name -> PDF subdirectory (table_tests -> tables)
  local cat="$1" subdir="$2"
  curl -sL --max-time 60 "$MS_API/tree?Revision=master&Root=bench_data/pdfs/${subdir}&PageSize=1000" \
    | python3 -c "
import json, sys
d = json.load(sys.stdin)
for f in d.get('Data', {}).get('Files', []):
    print(f['Path'])"
}

fetch_pdf() {
  # ModelScope Path already includes the bench_data/ prefix, so write relative to the corpus root
  local path="$1" dest="$BASE/$1"
  [ -f "$dest" ] && [ "$(wc -c < "$dest")" -gt 0 ] && return 0
  mkdir -p "$(dirname "$dest")"
  curl -sL --retry 3 --max-time 300 "$MS_API?Revision=master&FilePath=$path" -o "$dest"
}

if [ "${1:-}" = "--verify" ]; then
  # manifest paths relative to corpus root: verify from the corpus root
  cd "$BASE"
  if sha256sum -c "$MANIFEST" --quiet; then
    echo "olmocr-bench: verified ($(wc -l < "$MANIFEST") entries)"
  else
    echo "olmocr-bench: verification failed" >&2
    exit 1
  fi
  exit 0
fi

mkdir -p "$ROOT"

for cat in $CATS; do
  [ -s "$ROOT/${cat}.jsonl" ] || fetch_jsonl "$cat"
done

for cat in $CATS; do
  subdir="$cat"
  [ "$cat" = "table_tests" ] && subdir="tables"
  echo "pdfs: $subdir"
  fetch_pdf_list "$cat" "$subdir" | while read -r path; do
    [ -n "$path" ] || continue
    fetch_pdf "$path"
  done
done

echo "Generating SHA-256 manifest (tools/olmocr-bench.sha256)..."
cd "$BASE"
find bench_data -type f \( -name '*.jsonl' -o -name '*.pdf' \) | sort | xargs shasum -a 256 > /tmp/olmocr-bench.sha256
cd - >/dev/null
cp /tmp/olmocr-bench.sha256 "$MANIFEST"
echo "Done: $(wc -l < "$MANIFEST") entries. Verify: sh tools/fetch-olmocr-bench.sh --verify"
