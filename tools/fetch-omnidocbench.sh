#!/bin/sh
# 拉取 OmniDocBench 完整数据集的源 PDF 包（OpenDataLab 官方分发）。
# 需要 OpenDataLab 账号：凭据写入 ~/.openxlab/config.json（openxlab
# login 或手工），格式 {"ak": "...", "sk": "..."}。数据不入库
# （.gitignore），基线见 docs/benchmarks.md。
#
# 已核实（2026-12-12）：数据集含 /pdfs.zip 1.27G（1651 个单页 PDF，
# **全部无文本层**——pdfs.zip 是 images 经 image_to_pdf 的产物，
# 基准为端到端含 OCR 评测）与 /images.zip 1.25G、/OmniDocBench.json
# 40.25M（v1.6 全量标注，ModelScope 可匿名取）。PDF 文件名与标注
# image_path 基名一一对应（zip 内中文名为 GBK 编码，解包需按 GBK
# 解名，见 tools/omnidocbench/README.md）。
#
# 用法：sh tools/fetch-omnidocbench.sh [目标目录]
#   缺省目标 ${ODB_DATA:-/tmp/odb/data}
#   openxlab 包须可被 ${OPENXLAB_PYTHON:-python3} 导入
#   （如 OPENXLAB_PYTHON=/path/venv/bin/python）。
set -e
DEST="${1:-${ODB_DATA:-/tmp/odb/data}}"
REPO=OpenDataLab/OmniDocBench
OXL_PY="${OPENXLAB_PYTHON:-python3}"
mkdir -p "$DEST"
# openxlab SDK 的 list 处理器漏 import rich.print，脚本内补齐；
# download 处理器完好。
"$OXL_PY" - "$REPO" "$DEST" <<'PY'
import sys
import openxlab.dataset.handler.list_dataset_repository as lst
lst.rprint = print
from openxlab.dataset.handler.download_dataset_repository import download
repo, dest = sys.argv[1], sys.argv[2]
download(dataset_repo=repo, source_path='/pdfs.zip', target_path=dest)
print('DOWNLOAD-DONE')
PY
python3 - "$DEST" <<'PY'
import sys, zipfile, os
dest = sys.argv[1]
z = zipfile.ZipFile(os.path.join(dest, 'OpenDataLab___OmniDocBench', 'pdfs.zip'),
                    metadata_encoding='gbk')  # zip 内中文名为 GBK
z.extractall(os.path.join(dest, 'pdfdir'))
print('extracted ->', os.path.join(dest, 'pdfdir'))
PY
echo "完成：$(ls "$DEST/pdfdir/pdfs" | wc -l | tr -d ' ') 个 PDF，目录 $DEST/pdfdir"
