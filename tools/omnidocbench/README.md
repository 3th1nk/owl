# OmniDocBench Evaluation Fixtures (evaluator toolchain works; dataset acquired, evaluation blocker = S0-b OCR)

Authoritative benchmark: [opendatalab/OmniDocBench](https://github.com/opendatalab/OmniDocBench)
(CVPR 2025, Apache-2.0, evaluator v1.6.0). This directory stores the demo annotation
subset (18 pages) and demo evaluation config.

## Current Status (measured 2026-12-12, verified after dataset acquisition)

- **Evaluator toolchain works** (the "evaluator toolchain works" item of the P0 exit
  criteria): the evaluator is a standard pip package (`omnidocbench-eval` 1.6.0, Python
  ≥3.10,<3.12, pure Python dependencies), and the demo fixture produces scores end-to-end
  (18 pages all matched, text Edit 0.336 / table TEDS 81.4 / reading_order 0.224 --
  scores of the demo prediction sample, meaning the evaluator itself works); also verified
  the full-format pipeline runs at scale with the first 100 pages of v1.6 full annotation
  json + owl empty predictions (empty predictions yield text Edit 1.0 / TEDS 0.0, as
  expected).
- **Dataset acquired** (via the official OpenDataLab channel, `openxlab` SDK + account
  AK/SK, fetch script `tools/fetch-omnidocbench.sh`): `/pdfs.zip` 1.27G (1651 single-page
  PDFs) + `/OmniDocBench.json` 40.25M (v1.6 full annotations) + `/images.zip` 1.25G.
  ModelScope's `OpenDataLab/OmniDocBench` mirror has json and page images (anonymously
  downloadable) but no PDF; PDFs are only on OpenDataLab.
- **Key fact correction (based on actual data, overturning two previous rounds of
  inference)**: all 1651 pages in pdfs.zip **have no text layer** -- sampled poppler
  pdftotext 24/24 empty, pdfimages confirms each page is a single full-coverage image;
  pdfs.zip is the product converted from the README's images via `image_to_pdf.py` (for
  end-to-end tools that "only accept PDF"). **OmniDocBench is an end-to-end (including
  OCR) benchmark; there is no "digital subset" that can skip OCR.** The previous record
  "the evaluator only consumes Markdown+json and needs no OCR" (true about evaluator
  input format) was incorrectly extended to "digital PDF pages need no OCR to be
  evaluated" (wrong judgment about benchmark content) -- no data package had been seen at
  the time, and the inference was unverified. **Evaluability for owl = after S0-b (OCR)**;
  owl currently produces empty predictions for all pages on this benchmark (measured 100
  pages text Edit 1.0 / TEDS 0.0).
- owl text-path quality is quantified by owlcmp: poppler reference + docling-parse
  reference (tools/docling-ref.py, baselines in docs/benchmarks.md).

## Dataset Acquisition (tools/fetch-omnidocbench.sh)

```sh
# Requires an OpenDataLab account: credentials in ~/.openxlab/config.json (json format
# {"ak": "...", "sk": "..."}; note: not an api.key file), or
# openxlab login.
sh tools/fetch-omnidocbench.sh          # default ${ODB_DATA:-/tmp/odb/data}
```

Note: Chinese filenames inside the zip are **GBK encoded** (no UTF-8 flag); macOS unzip
gives "Illegal byte sequence" -- the script unpacks names as GBK via Python zipfile;
after name decoding PDF basenames and annotation `image_path` basenames **match 1651/1651
one-to-one**.

## Evaluator Installation and Verification

```sh
gh repo clone opendatalab/OmniDocBench /tmp/odb/OmniDocBench -- --depth 1
uv venv --python 3.12 /tmp/odb/venv
# pyproject pins lxml at 4.9.1 (fails to compile in some environments); relax to wheel install:
uv pip install --python /tmp/odb/venv/bin/python --no-deps -e /tmp/odb/OmniDocBench
uv pip install --python /tmp/odb/venv/bin/python \
  apted==1.0.3 beautifulsoup4 evaluate func-timeout Levenshtein loguru \
  lxml matplotlib nltk numpy pandas Pillow pylatexenc PyYAML scipy tabulate tqdm
# demo verification (this directory's end2end-demo.yaml drops the CDM formula
# rendering metric: no TeX environment; text/table/reading-order unaffected):
cd /tmp/odb/OmniDocBench
/tmp/odb/venv/bin/python pdf_validation.py --config <config.yaml>
```

Results go to `result/<save_name>_run_summary.json` (contains
notebook_metric_summary). CDM (formula rendering similarity) requires a TeX environment.

## Evaluation Workflow Once S0-b Is Ready

Prediction file naming rule (end2end_dataset.py's `_resolve_prediction_path`):
uses each GT page's `page_info.image_path` basename (e.g. `page-<uuid>`), looks for
`<basename>.md`, treats missing as an empty page.

1. owl + OCR parses each single-page PDF → export Markdown per page to prediction dir
   (reference generator: owl prediction maps `<image_path basename>.pdf` → `<basename>.md`,
   see the predict.py pattern from this session);
2. config: `ground_truth.data_path` points to v1.6 json, `prediction` points to owl
   output directory (this directory's end2end-demo.yaml only needs two lines changed);
3. `pdf_validation.py --config <config>` produces scores, complementing owlcmp's
   trigram/similarity (authoritative leaderboard convention vs reproducible regression
   convention).

## Table TEDS Evaluation (GT-located crop, 2026-12-14)

Single-variable quantification of SLANet table structure recognition: no layout
detection; directly crop the page image with GT table poly, then run the owl full
pipeline (OCR rows + RecognizeTable) and compute TEDS against GT table html. Page images
are the full-page images embedded in OmniDocBench single-page PDFs (extracted by
pdfimages at original resolution).

```sh
# 1. list (table annotations with ignore=false, 665 tables / 458 pages)
python3 table_eval_prepare.py <OmniDocBench.json> <pdfs dir> /tmp/odb/table-eval-list.json
# 2. page images (pdfimages 26.10 has no -singlefile; output <base>-000.png then rename)
while read -r f; do b=$(basename "$f" .pdf)
  pdfimages -png "$f" "/tmp/odb/table-pages/$b"
  mv "/tmp/odb/table-pages/$b-000.png" "/tmp/odb/table-pages/$b.png"; done < table-pdfs.txt
# 3. predictions (built with GOEXPERIMENT=simd; parallel workers=CPU/2)
go build -o /tmp/owl-table ./cmd/owl-table
/tmp/owl-table -list /tmp/odb/table-eval-list.json -pages /tmp/odb/table-pages -out /tmp/odb/table-pred.json
# 4. TEDS (depends on table_metric in /tmp/odb/OmniDocBench/src, apted+lxml)
python3 table_eval_teds.py /tmp/odb/table-eval-list.json /tmp/odb/table-pred.json
```

Convention notes: GT poly is in page annotation coordinates (page_info.width/height, not
pt); scale factor = page image size / annotation size; multiple tables on one page are
evaluated independently (tables on the same page do not interfere); TEDS directly calls
the evaluator's table_metric.TEDS (same source as omnidocbench-eval).

## content_list / HTML Output Through Official Evaluation (2026-12-16)

The official evaluator only consumes per-page `.md` (end2end_dataset's
`_resolve_prediction_path` accepts only .md/.mmd, verified on upstream main). The
evaluation path for the two export formats = full prediction (`-ocr -layout-model-dir`,
same pipeline as md output) → convert to per-page md → omnidocbench-eval:

```sh
# 1. predictions (per-page <GT image_path basename>.json / .html, resume-style skipping existing)
owl-cli -ocr -layout-model-dir <model dir> -format content_list <page.pdf> > pred-cl/<basename>.json
owl-cli -ocr -layout-model-dir <model dir> -format html        <page.pdf> > pred-html/<basename>.html
# 2. convert to per-page md (cl_to_md.py stdlib only; html_to_md.py depends on bs4, bundled in eval venv)
python3 cl_to_md.py  pred-cl   pred-cl-md
python3 html_to_md.py pred-html pred-html-md
# 3. evaluation (config's prediction.data_path points to converted dir; run idle)
omnidocbench-eval --config config-cl.yaml
```

Conversion semantics: cl_to_md.py follows MinerU content_list v1 rendering rules
(text_level → #, table = caption+table_body+footnote, equation → $$..$$, list item
prefixes, code fences); html_to_md.py mechanically transcribes owl's limited tag set
(h1-h6/p/ul/ol/pre>code/table/img), keeping `<table>` as-is for the evaluator's
html_table path to consume directly. Line-by-line diff between the two converters'
outputs and owl's own md export shows only blank-line differences.

Convention conclusions and per-table attribution: see development notes and git history:
both export formats outperform md on all axes (table TEDS 0.695→0.733, table Edit
0.599→0.174), because md pipeline table rendering lowers table scores (md-exported
tables are now HTML-in-md).
