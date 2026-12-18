# Benchmarks and Validation

owl is validated against third-party references and public benchmarks. This page
summarizes the current published baseline and explains how to reproduce it.

> Numbers below are measured on the test corpora listed in [models.md](models.md) and
> dated as noted. Benchmark numbers fluctuate slightly with hardware and evaluator
> versions; treat them as regression baselines rather than absolute guarantees.

## PDF text path (vs poppler)

Corpus: pdf.js `test/pdfs` (1127 files, master snapshot). Reference: `pdftotext`
26.03.0.

| Metric | Result |
|---|---|
| Crash-free rate | **98.1%** (21 failures: 11 wrong/missing password, 9 deeply corrupt files, 1 unreadable encryption dictionary) |
| Both-sides-have-text subset (410 files) | trigram coverage **93.8%** / reverse coverage **92.2%** / similarity **82.0%** |
| Curated 26-file subset | trigram **85.0%** / reverse **80.8%** / similarity **71.4%** |

Against `docling-parse` 7.29.1 on 400 sampled files: trigram 88.3% / reverse 86.3% /
similarity 76.5%; owl's failure set is a strict subset of docling-parse's.

## Heading hierarchy

| Corpus | Metric | owl | Reference |
|---|---|---|---|
| arXiv, 150 papers / 3065 bookmark-truth headings | coverage / exact-level agreement | **66.6% / 97.4%** | MinerU 2.5.4 pipeline 85.1% / 37.4% |
| LibreOffice tagged PDFs, 111 docs (138 ground-truth headings) | recall / precision / F1 | **69.6% / 74.2% / 71.7** | — |

owl favors structural correctness (exact heading level) over raw coverage; flattening
L2+ levels (common in PDF pipelines) scores high coverage but very low exact agreement.

## Office and HTML inputs (vs docling 2.158.0)

Net agreement after normalization on both sides:

| Format | Agreement |
|---|---|
| DOCX | 99.4% / 99.2% / 97.9% |
| PPTX (notes excluded) | 98.2% / 98.2% / 89.2% |
| XLSX | 91.8% / 90.3% / 85.3% |
| Markdown / CSV / TXT | 99.8% / 100% / 100% |
| HTML | 87.4% / 98.0% (main-content subset) |

Robustness on Apache POI `test-data` (582 files): **545/582 = 93.6%** parsed
successfully (all 37 failures are corrupt ZIP archives). Readability title accuracy:
**115/124 = 92.7%**.

## OmniDocBench v1.6 (end-to-end OCR pipeline)

Corpus: OmniDocBench v1.6, 1651 pages (image-only scanned pages). Evaluated with the
official `omnidocbench-eval` 1.6.0 in `content_list` output mode, idle machine, Linux
(4 workers, 4h38m total). Lower is better for Edit distance / reading order; higher is
better for TEDS.

| Metric | content_list | HTML |
|---|---|---|
| `text_block` Edit distance | **0.1144** | 0.1146 |
| Reading order Edit distance | **0.2283** | 0.2284 |
| Table TEDS (end-to-end) | **0.7341** | 0.7341 |
| Table structure TEDS | **0.8282** | 0.8282 |
| Table Edit distance | **0.1738** | 0.1738 |
| Formula Edit distance | 0.7920 | 0.7920 |

Notes:

- The formula value above is the LaTeX-string Edit distance **without** the optional
  formula model enabled (the evaluator on our test machine has no TeX distribution, so
  the style-robust CDM score cannot be computed locally). With the formula model enabled
  on a 28-page formula-heavy sample, `display_formula` Edit distance improved from
  0.7778 to **0.2513**, `text_block` from 0.1683 to **0.1152**, and reading order from
  0.3806 to **0.2982**.
- Single-variable table benchmark on GT-located crops (665 tables, SLANet-plus): full
  TEDS **0.8056** (median 0.8886), structure TEDS **0.8897** (median 1.0000) as of
  2026-12-17. Headless/newspaper layouts improved by +6.3pt on the newspaper group and
  +1.8pt on academic tables after the wire-less table fallback batch.
- Text and reading-order scores can vary by ±0.005 due to evaluator timeout behavior on a
  small number of very dense pages.

## PDF page rendering

Corpus: 1106 openable files from pdf.js `test/pdfs`.

| Check | Result |
|---|---|
| First-page render at 72 DPI | **1106/1106 succeeded** (zero panics/errors) |
| Full-page validation (`OWL_CORPUS_FULLPAGE=1`, all pages) | **1985 pages, 0 failures** (1m23s) |
| Blank first pages | 61 (all verified blank/test/annotation samples; Ghostscript comparison: **0** pages where GS has content and owl is blank) |
| External reference | Text-path dump matches previous baseline byte-for-byte on 1104/1106 files, with 2 genuine improvements from stream-length recovery |

## Reproducing

Corpora and models are not bundled. Fetch scripts live in `tools/`:

| Corpus | Fetcher | Notes |
|---|---|---|
| pdf.js test/pdfs | `tools/fetch-pdf-corpus.sh` | checksum manifest `tools/pdfjs-corpus.sha256` |
| Apache POI test-data | `tools/fetch-ooxml-corpus.sh --verify` | checksum manifest `tools/ooxml-corpus.sha256` |
| readability test-pages | `tools/fetch-readability-pages.sh --verify` | `tools/readability-pages.sha256` |
| olmOCR-Bench | `tools/fetch-olmocr-bench.sh --verify` | `tools/olmocr-bench.sha256` |
| OmniDocBench v1.6 | `tools/fetch-omnidocbench.sh` | requires OpenDataLab credentials |
| arXiv heading sample | `tools/fetch_arxiv.py` | sampler |

Example PDF text comparison:

```sh
sh tools/fetch-pdf-corpus.sh
go run ./cmd/owlcmp /tmp/pdf-corpus/
```

End-to-end OmniDocBench run (after fetching the corpus and configuring model directories;
see [models.md](models.md)):

```sh
GOEXPERIMENT=simd go build -o /tmp/owl ./cmd/owl
/tmp/owl -format content_list -ocr -layout-model-dir /path/to/layout \
  -media-dir /tmp/omni-media input.pdf > out.json
```

Table crop benchmark:

```sh
go run ./cmd/owl-table -list manifest.json -pages /tmp/table-pages -out /tmp/table-results.json
```

The olmOCR-Bench regression harness (`cmd/owlbench`, corpus fetched with
`tools/fetch-olmocr-bench.sh`) mirrors `olmocr/bench/tests.py` with one
deliberate difference: `partial_ratio` uses a Levenshtein free-start DP
(substitution cost 1) instead of rapidfuzz's Indel distance (substitution cost
2), so scores are tracked only against owl's own baseline. The two math
categories (KaTeX rendering) are not implemented; the score averages the five
implemented categories (initial baseline 0.421, CI regression gate 0.40).
