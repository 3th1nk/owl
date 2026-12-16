#!/usr/bin/env bash
# 拉取 olmOCR-Bench 语料（AI2 的 OCR 评测基准）：
#   bench_data/<cat>.jsonl  测试用例（8 类：baseline/present/absent/order/
#                           table/format/footnote/math；math 需 KaTeX，
#                           owlbench v1 跳过）
#   bench_data/pdfs/<dir>/*.pdf  单页 PDF（共 1403 份 / ~338MB）
#
# 来源：HF 数据集 allenai/olmOCR-bench；本机 CLI 对 huggingface.co 不可
# 达时，jsonl 走 hf-mirror.com 镜像、PDF 走 ModelScope 镜像（两者均为
# 官方仓库镜像，文件带 SHA-256，以 tools/olmocr-bench.sha256 清单校验）。
#
# 用法：sh tools/fetch-olmocr-bench.sh [--verify]
#   OLMOCR_BENCH_DIR  语料根目录（缺省 /tmp/olmocr-bench）
#   FULL=1            缺省只拉全部；本数据集无 curated 子集（类别即全集）
#
# 类别→PDF 子目录映射：table_tests 类别的 PDF 在 tables/ 子目录（其余同名）。
#
# 清单口径：tools/olmocr-bench.sha256 的路径相对**语料根目录**（bench_data/…），
# 校验时须在语料根目录执行（--verify 已按此处理）。
set -euo pipefail

BASE="${OLMOCR_BENCH_DIR:-/tmp/olmocr-bench}"
ROOT="$BASE/bench_data"
# 清单路径取绝对路径：校验时须 cd 到语料根目录，相对路径会失效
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
  # 类别名 → PDF 子目录（table_tests → tables）
  local cat="$1" subdir="$2"
  curl -sL --max-time 60 "$MS_API/tree?Revision=master&Root=bench_data/pdfs/${subdir}&PageSize=1000" \
    | python3 -c "
import json, sys
d = json.load(sys.stdin)
for f in d.get('Data', {}).get('Files', []):
    print(f['Path'])"
}

fetch_pdf() {
  # ModelScope 返回的 Path 已含 bench_data/ 前缀，故按语料根目录落盘
  local path="$1" dest="$BASE/$1"
  [ -f "$dest" ] && [ "$(wc -c < "$dest")" -gt 0 ] && return 0
  mkdir -p "$(dirname "$dest")"
  curl -sL --retry 3 --max-time 300 "$MS_API?Revision=master&FilePath=$path" -o "$dest"
}

if [ "${1:-}" = "--verify" ]; then
  # 清单路径相对语料根目录：在语料根目录校验
  cd "$BASE"
  if sha256sum -c "$MANIFEST" --quiet; then
    echo "olmocr-bench: 校验通过（$(wc -l < "$MANIFEST") 项）"
  else
    echo "olmocr-bench: 校验失败" >&2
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

echo "生成 SHA-256 清单（tools/olmocr-bench.sha256）……"
cd "$BASE"
find bench_data -type f \( -name '*.jsonl' -o -name '*.pdf' \) | sort | xargs shasum -a 256 > /tmp/olmocr-bench.sha256
cd - >/dev/null
cp /tmp/olmocr-bench.sha256 "$MANIFEST"
echo "完成：$(wc -l < "$MANIFEST") 项。校验：sh tools/fetch-olmocr-bench.sh --verify"
