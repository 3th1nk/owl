#!/usr/bin/env bash
# Download the 5 ONNX models used by the benchmark from ModelScope to the given directory (keeping original filenames), directly onto the current machine, no relay.
# Usage: bash fetch_models.sh <dir>
set -euo pipefail
if [ $# -lt 1 ] || [ -z "$1" ]; then
  echo "Usage: bash fetch_models.sh <dir>" >&2
  exit 2
fi
mkdir -p "$1"
BASE=https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/v3.10.0/onnx
for f in PP-OCRv6/det/PP-OCRv6_det_small.onnx PP-OCRv6/det/PP-OCRv6_det_medium.onnx \
         PP-OCRv6/rec/PP-OCRv6_rec_small.onnx PP-OCRv6/rec/PP-OCRv6_rec_medium.onnx \
         PP-OCRv5/cls/ch_PP-LCNet_x1_0_textline_ori_cls_server.onnx; do
  n=$(basename "$f")
  [ -s "$1/$n" ] || curl -fsSL --connect-timeout 10 --max-time 900 -o "$1/$n" "$BASE/$f"
done
# rec dictionary (owl ModelDir convention name dict.txt): not under onnx/, it is under the paddle/ model directory.
[ -s "$1/dict.txt" ] || curl -fsSL --connect-timeout 10 --max-time 60 -o "$1/dict.txt" \
  https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/v3.10.0/paddle/PP-OCRv6/rec/PP-OCRv6_rec_small/ppocrv6_dict.txt
echo "Models: $(ls "$1" | wc -l), $(du -sh "$1" | cut -f1)"
