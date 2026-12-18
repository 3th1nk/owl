#!/bin/sh
# Fetch the source PDF archive of the full OmniDocBench dataset (official
# OpenDataLab distribution).
# Requires an OpenDataLab account: credentials in ~/.openxlab/config.json
# (openxlab login or manually), format {"ak": "...", "sk": "..."}. Data is
# not committed (.gitignore); baselines in docs/benchmarks.md.
#
# Verified (2026-12-12): the dataset contains /pdfs.zip 1.27G (1651 single-page
# PDFs, **all without a text layer** -- pdfs.zip is produced from images via
# image_to_pdf, the benchmark is end-to-end including OCR) and /images.zip
# 1.25G, /OmniDocBench.json 40.25M (v1.6 full annotations, anonymously
# downloadable from ModelScope). PDF filenames correspond one-to-one with
# annotation image_path basenames (Chinese names inside the zip are GBK-encoded,
# extract names as GBK, see tools/omnidocbench/README.md).
#
# Usage: sh tools/fetch-omnidocbench.sh [target dir]
#   default target ${ODB_DATA:-/tmp/odb/data}
#   openxlab package must be importable by ${OPENXLAB_PYTHON:-python3}
#   (e.g. OPENXLAB_PYTHON=/path/venv/bin/python).
set -e
DEST="${1:-${ODB_DATA:-/tmp/odb/data}}"
REPO=OpenDataLab/OmniDocBench
OXL_PY="${OPENXLAB_PYTHON:-python3}"
mkdir -p "$DEST"
# openxlab SDK's list handler forgets to import rich.print, patch it in the script;
# the download handler is intact.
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
                    metadata_encoding='gbk')  # Chinese names inside zip are GBK
z.extractall(os.path.join(dest, 'pdfdir'))
print('extracted ->', os.path.join(dest, 'pdfdir'))
PY
echo "Done: $(ls "$DEST/pdfdir/pdfs" | wc -l | tr -d ' ') PDFs in $DEST/pdfdir"
