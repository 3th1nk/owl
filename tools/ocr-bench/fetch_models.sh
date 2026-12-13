#!/usr/bin/env bash
# 从 ModelScope 下载基准所用的 5 个 ONNX 模型到指定目录（保持原文件名），直接下到当前机器，不经中转。
# 用法：bash fetch_models.sh <目录>
set -euo pipefail
if [ $# -lt 1 ] || [ -z "$1" ]; then
  echo "用法：bash fetch_models.sh <目录>" >&2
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
# rec 字典（owl ModelDir 约定名 dict.txt）：onnx/ 下无字典，在 paddle/ 模型目录。
[ -s "$1/dict.txt" ] || curl -fsSL --connect-timeout 10 --max-time 60 -o "$1/dict.txt" \
  https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/v3.10.0/paddle/PP-OCRv6/rec/PP-OCRv6_rec_small/ppocrv6_dict.txt
echo "模型: $(ls "$1" | wc -l) 个，$(du -sh "$1" | cut -f1)"
