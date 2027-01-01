# Benchmarks and Validation

owl is validated against third-party references and public benchmarks. This page
summarizes the current published baseline and explains how to reproduce it.

> Numbers below are measured on the test corpora listed in [models.md](models.md) and
> dated as noted. Benchmark numbers fluctuate slightly with hardware and evaluator
> versions; treat them as regression baselines rather than absolute guarantees.

## PDF text path (vs poppler)

Corpus: pdf.js `test/pdfs` (1134 files, pinned master snapshot
`361b4734`). Reference: `pdftotext` 26.03.0.

| Metric | Result |
|---|---|
| Crash-free rate | **98.3%** (19 failures: 9 wrong/missing password, 9 deeply corrupt files, 1 unreadable encryption dictionary) |
| Both-sides-have-text subset (417 files) | trigram coverage **94.3%** / reverse coverage **93.0%** / similarity **84.2%** |
| Curated subset (22 files in the current snapshot) | trigram **80.8%** / reverse **77.5%** / similarity **71.4%** (no-crash 100%, 11-file both-sided subset) |

Measured 2026-12-29 on the current HEAD (A/B-verified byte-identical against
the 2026-12-28 build on the same corpus; the gains over the 2026-12-24
measurement — 93.5/92.0/83.7 — accumulated from the block-growth and
cross-page merge batches). Against `docling-parse` 7.29.1 on 400 sampled
files: trigram 88.3% / reverse 86.3% / similarity 76.5%; owl's failure set is
a strict subset of docling-parse's.

## Heading hierarchy

| Corpus | Metric | owl | Reference |
|---|---|---|---|
| arXiv, 150 papers / 3065 bookmark-truth headings | coverage / exact-level agreement | **76.4% / 98.8%** | MinerU 2.5.4 pipeline 85.1% / 37.4% |
| arXiv, same corpus, digital-page layout routing (PP-DocLayoutV2, opt-in model) | coverage / exact-level agreement | **81.4% / 98.9%** | — |
| arXiv, same corpus, digital-page layout routing (PP-DocLayoutV3 via manifest) | coverage / exact-level agreement | **81.5% / 98.9%** | — |
| LibreOffice tagged PDFs, 111 docs (138 ground-truth headings) | recall / precision / F1 | **69.6% / 74.2% / 71.7** | — |
| LibreOffice tagged exports, 113 docs vs DOCX source block order | adjacent-pair reading-order agreement | **96.2%** (44/46 docs at 100%) | — |

Measured 2026-12-24 (owl at the glyph xy-cut / ruled-table batch). The layout rows
inject the external layout model: digital pages render and route through region classes
(heading promotion, furniture layering, reading-order reorder on full coverage). owl
favors structural correctness (exact heading level) over raw coverage; flattening L2+
levels (common in PDF pipelines) scores high coverage but very low exact agreement. The
LibreOffice row is retained from the 2026-12-13 batch: a 2026-12-24 regeneration produced
a non-comparable corpus (LibreOffice version drift changed bookmark export coverage),
so it was not refreshed.

Refreshed 2026-12-30 (heading-recall batch: struct heading marks survive table
consumption; dotless numbered body-size headings; block-outlier boundary absorbs the
one-em LaTeX number gap; deterministic tie-breaks in font/size modes), one binary,
fresh corpora:

| Corpus | Metric | owl | Note |
|---|---|---|---|
| arXiv, NEW 150-paper sample (2026-12-30 fetch) / 3346 bookmark-truth headings | coverage / exact-level agreement | **87.6% / 99.3%** | different sample than the 76.4% row above (the sampler takes most-recent submissions); includes the tagged-PDF/heading fixes |
| LibreOffice tagged PDFs, re-rendered 113 docs, DOCX-source GT (138 headings) | recall / precision / F1 | **87.7% / 75.3% / 81.0** | DOCX-source GT identical to the 111-doc row; LO render regenerated (version drift), so recall movement reflects owl changes plus render drift. 2026-12-31: orphan-ordinal guard (bare "1."/"2." lines are clause numbers, not headings; precision 74.2 -> 75.3, F1 80.4 -> 81.0; arXiv coverage unchanged 87.6%) |
| pdf.js full corpus, 1133 files / 341 bookmark-truth headings | coverage / exact-level agreement | **51.4% / 100%** | new regression guard; misses concentrate in image-bound chapter pages (no-OCR arm), exact agreement 100% |

Batch notes: the outlier-boundary fix restored level pairing for split
numbered headings (exact agreement 94.5 -> 99.3, +1 deltas 133 -> 17);
deterministic tie-breaks removed run-to-run classification flicker.
pypdf 7.4.2 for GT extraction; heading dumps via tools/headings; metrics via
tools/outline_eval.py, miss attribution via tools/outline_misses.py.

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

DOCX was re-measured on 2026-12-28 with the current HEAD (113 files in common,
75 with text on both sides): 98.8% / 97.9% / 95.5% (trigram / reverse coverage /
similarity). That run also fixed an `owlcmp` projection gap — nested tables were
not recursed — which had been under-reporting agreement on nested-table-heavy
files.

## Offline retrieval evaluation (chunking strategies)

Corpus: the 150-paper arXiv sample (same corpus family as the heading benchmarks),
auto-generated queries from parsed content (200 queries: 83 heading, 78 passage, 39
table), budget 500 runes / overlap 100, one lexical BM25 retriever for every strategy.
Measured 2026-12-31 with `tools/rag-eval -retrieval`; no embeddings or external services
participate. Queries are deterministic excerpts/headings from the parsed blocks, so results
compare chunking under identical content, queries and retrieval settings rather than
absolute QA quality. DCG@10 is unnormalized binary-relevance DCG (each top-10 chunk
containing all gold query tokens adds 1/log2(rank+2); queries with no matching chunk
contribute zero) — it is not an IDCG-normalized nDCG. BM25 average chunk length is capped
at 80 tokens by default (`-bm25-avgdl-cap`, 0 disables the cap); the cap was kept at its
original value for comparability with these measurements.

| Strategy | Chunks | Recall@5 | Recall@10 | MRR | DCG@10 | Citation | Split | Table complete |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| fixed | 38,848 | 0.630 | 0.655 | 0.538 | 0.590 | 0.460 | 0.010 | 0.513 |
| recursive | 39,139 | 0.665 | 0.705 | 0.595 | 0.649 | 0.530 | 0.000 | 0.667 |
| heading | 44,045 | 0.630 | 0.685 | 0.544 | 0.609 | 0.475 | 0.000 | 0.667 |
| owl-structure (`owl.Chunks`) | 41,055 | 0.630 | 0.695 | 0.564 | 0.619 | 0.505 | 0.000 | 0.667 |

Reading: structure-aware chunks lead on Recall@10 and tie table-answer completeness with
recursive/heading; recursive chunks edge out MRR and Recall@5 on this automatically
generated query mix; fixed-size lags on every axis and is the only strategy with split
answers. Split incidence is low overall because generated gold snippets usually fit inside
one chunk; the metric stays in the report for corpora with longer answers. The result does
not justify adding finer-grained source-map API surface yet; heading paths and block
provenance are already carried through `owl.Chunks`.

Reproduce:

```sh
go run ./tools/rag-eval -retrieval -budget 500 -overlap 100 -max-queries 200 -bm25-avgdl-cap 80 <arxiv-pdfs>...
```

## Digital PDF tables

Corpus: Apache POI `test-data` DOCX ground truth (113 documents rendered to tagged PDFs with LibreOffice), 104 ground-truth tables, of which 24 are layout boxes (single-cell/empty or single-content-column grids) and 80 are content tables. Predictions come from owl's digital PDF path without OCR or a layout model. `tools/table-digital` emits TEDS manifests with header-row and layout-box tags; `tools/table-digital/score.py` aligns candidates in document order using full TEDS plus a token-overlap gate (structure-only matching paired one-cell layout boxes with unrelated notes), and skips TEDS for tables over 200 rows while keeping them in detection counts.

| Set | GT / PDF tables | Detection | TEDS full | TEDS structure | Tables with header | Header rows GT / pred |
|---|---:|---:|---:|---:|---:|---:|
| Content tables (layout boxes excluded) | 80 / 101 | **98.8%** (79) | **0.8684** mean, 0.9838 median (n=75) | **0.8958** mean, 1.0000 median | 61 / 62 | 61 / 77 |
| All tables | 104 / 108 | 79.8% (83) | 0.8592 / 0.9838 (n=79) | 0.8920 / 1.0000 | 64 / 65 | 64 / 80 |

Measured 2026-12-31. Four tables per set exceed 200 rows and skip TEDS scoring (detection still counts them). The remaining all-tables misses are mostly layout boxes the parser intentionally drops plus one content table; extras are PDF table regions not declared as DOCX tables (layout-like boxes, form fields, list-like grids) and split/duplicate regions. Header-row sums differ because PDF paths may flag semantic multi-level `/TH` rows while the DOCX ground-truth heuristic marks only a leading row; tables-with-header is the comparable signal (61 vs 62 on content tables).

Structure-tree tables are now merged across pages by their source `/Table` identity before projection (a 40-page `/Table` previously emitted one table per page), and tables without explicit `/TH` cells receive the project-wide first-row-text header convention.

```sh
go run ./tools/table-digital -docx <docx-dir> -pdf <libreoffice-pdf-dir> \
  -gt gt.json -pred pred.json -report report.txt
OMNIDOCBENCH_SRC=<OmniDocBench/src> python3 tools/table-digital/score.py gt.json pred.json
```

## OCR degradation and DPI (single-variable sample)

Corpus: first page of 4 arXiv papers, rendered from the PDF at each DPI, one transform per arm, embedded PP-OCRv6 small engine, SIMD build on an Apple M4 development machine; ground truth is the digital text layer sorted by page geometry (running headers/footers kept). `tools/ocr-degrade` reports normalized character error rate (letters/digits only, order-sensitive) and bag-of-words token F1. Measured 2026-12-31.

| DPI | clean CER / F1 | 90° CER / F1 | 180° CER / F1 | 270° CER / F1 | skew 2° CER / F1 | skew 5° CER / F1 |
|---:|---:|---:|---:|---:|---:|---:|
| 200 | 0.1995 / 0.9014 | 0.7871 / 0.9039 | 0.7871 / 0.9021 | 0.7832 / 0.9046 | 0.3284 / 0.9096 | 0.3758 / 0.9073 |
| 300 | 0.1313 / 0.9063 | 0.7901 / 0.9119 | 0.7864 / 0.9037 | 0.7869 / 0.9097 | 0.3259 / 0.9095 | 0.3745 / 0.9075 |

| DPI | blur CER / F1 | noise CER / F1 | low contrast CER / F1 | uneven lighting CER / F1 | invert CER / F1 | watermark CER / F1 |
|---:|---:|---:|---:|---:|---:|---:|
| 200 | 0.1815 / 0.8914 | 0.2012 / 0.8937 | 0.1788 / 0.8967 | 0.1712 / 0.8880 | 0.2008 / 0.8959 | 0.1924 / 0.9078 |
| 300 | 0.1358 / 0.9042 | 0.1254 / 0.8970 | 0.1262 / 0.9016 | 0.1302 / 0.8935 | 0.1260 / 0.9083 | 0.1308 / 0.9100 |

Reading: 300 DPI lowers clean CER by 0.068 while token F1 gains 0.005; small skew degrades order-sensitive CER while bag-of-words F1 stays near clean; 90/180/270° rotations preserve tokens (the detector/crop geometry recovers vertical lines and the line orientation classifier handles 180°) but scramble reading order, so CER rises ~0.59 while token F1 is unchanged — the failures are geometry/order failures, not character recognition failures. The additional single-variable arms (3×3 box blur, deterministic ±24 noise, 0.5 contrast compression, diagonal illumination falloff to 0.65, full invert, and a synthetic diagonal gray watermark overlay) stay within CER 0.171–0.201 at 200 DPI and 0.125–0.136 at 300 DPI, roughly the clean-page level; on these clean digital renders the DPI choice dominates the other degradations. Four pages are a directional sample; curved warps, camera-reflection/skew-photo degradation and per-document-class stratification remain to be measured.

```sh
GOEXPERIMENT=simd go build -o /tmp/ocr-degrade ./tools/ocr-degrade
/tmp/ocr-degrade -dpi 200,300 -arms clean,rot90,rot180,rot270,skew2,skew5 <pdf>...
```

## OmniDocBench v1.6 (end-to-end OCR pipeline)

Corpus: OmniDocBench v1.6, 1651 pages (image-only scanned pages). Evaluated with the
official `omnidocbench-eval` 1.6.0 in `content_list` and HTML output modes, idle machine,
Linux (4 workers; each of the four 2026-12-26 arms ran 3h00m-3h08m). Lower is better for
Edit distance / reading order; higher is better for TEDS.

OCR model tiers (identical binary/protocol per tier, 2026-12-18/25 runs, before the
2026-12-26 reading-order change and not re-run per tier; full table in
[models.md](models.md)): tiny 0.1176 text / 0.7300 TEDS / 0.2204 order at 0.5x latency,
small 0.1144 / 0.7341 / 0.2283 (default), medium 0.1510 / 0.6713 / 0.2542 at ~6x latency
with 98 per-page timeouts -- medium is dominated; small stays the default.

| Metric | content_list | HTML |
|---|---|---|
| `text_block` Edit distance | **0.0720** | **0.0718** |
| Reading order Edit distance | **0.1771** | **0.1768** |
| Table TEDS (end-to-end) | **0.7529** | **0.7529** |
| Table structure TEDS | **0.8427** | **0.8427** |
| Table Edit distance | **0.1645** | **0.1645** |
| Formula Edit distance | 0.7927 | 0.7927 |

Formula CDM for this configuration was added on 2026-12-29 (content_list arm, default configuration without the formula model; the evaluator's CDM stage under the local TeX Live 2026 environment described in the notes below): **34.89**, for an Overall of **67.7** under the leaderboard formula ((1 − text Edit) × 100 + CDM + TEDS) / 3. With the optional formula model enabled the same protocol scores formula CDM **90.15**, text 0.0691, reading order 0.1694 and Overall **85.5** (the formula model arm note below).

Refreshed 2026-12-29 on the same Linux machine with the current code HEAD (the ordered-list
flags, content-list nested-block emission, comment authors, rich-text runs and ClassMap
expansion included; PP-DocLayoutV2 layout model, small OCR tier, content_list output,
4 workers, 3h08m + one retry round; 1651/1651 pages): text **0.0768** / reading order
**0.1904** / TEDS **0.7341** / structure **0.8282** / formula 0.7923. Identical to the
2026-12-28 run within noise (only 12 of the 1651 predictions differ, all fragile newspaper
pages; table scores are bit-identical) -- zero regression from the intervening commits.

Formula CDM was added to this row on 2026-12-29 by re-scoring the same 1651 predictions with the evaluator's CDM stage enabled (Apple M4 development machine, 8 CDM workers; GT and predictions render through one local TeX Live 2026 / Ghostscript 10.06 / ImageMagick 7.1.2 environment, whereas the official repro image pins TeX Live 2025 / Ghostscript 9.55, so a small cross-environment drift cannot be excluded): **CDM 34.95** page-level (0 errors, 0 timeouts across 2352 matched pairs), Overall **66.9** under the leaderboard formula with this row's per-table TEDS. The scoring pass reproduced every published metric of this row bit-for-bit. The default configuration has no formula model enabled, which is the main driver of the CDM gap against leaderboard pipelines that recognize formulas by default.

Formula model arm (2026-12-29, Linux test machine, the same binary and protocol as this row plus `-formula-model-dir` -- PP-FormulaNet_plus-M, the only variable): text **0.0691** / reading order **0.1694** / formula Edit **0.1791** / formula **CDM 90.15** page-level (0 errors, 0 timeouts across 2352 matched pairs), all table scores bit-identical to the row above, Overall **85.5**. The arm runs on the default V2 layout path because PP-DocLayoutV4 emits no display_formula regions on this corpus (see [models.md](models.md)); recognizing display formulas removes their OCR lines from the text flow, which improves text and reading order as a side effect -- both moves exceed the documented evaluator timeout noise. Against the official leaderboard pipeline rows in the official CDM environment (MinerU-Pipeline 3.4.0 CDM 83.07, Marker 1.8.2 CDM 85.24) the formula arm leads the pipeline-tools class on formula CDM, subject to the cross-environment caveat above.

Refreshed 2026-12-28 on the same Linux machine (alignment projection batches, Tagged PDF
export, encryption tolerance, and the 2026-12-27 block-growth table-row merging included;
PP-DocLayoutV2 layout model, small OCR tier, content_list output, 4 workers, 3h11m):
text **0.0772** / reading order **0.1906** / TEDS **0.7341** / structure **0.8282** /
formula 0.7923. Against the 2026-12-26 V2 control under the same protocol
(0.0768 / 0.1904 / 0.7341 / 0.8282) the table scores are bit-identical -- the full-corpus
TEDS gain published earlier for this batch (+2.05 / +1.58) compared a per-table mean
against a per-page mean and was an aggregation-convention artifact, not a measured gain;
text and reading order are unchanged within noise. The V4 numbers below remain the
recommended configuration (the reading-order gap vs this run is the layout model, not code).

Refreshed 2026-12-26 with the nearest-region reading-order rule (an OCR line outside
every layout region joins its nearest region for ordering instead of discarding the
model's order for the whole page) and PP-DocLayoutV4 as the recommended layout model;
both columns are the V4 arms on one binary, in the two export formats. The V2 controls
under the same protocol score 0.0768 text / 0.1904 order / 0.7341 TEDS / 0.8282 structure
/ 0.1738 table Edit (`content_list`) and 0.0765 / 0.1902 / the same table scores (HTML) --
every quality metric favors V4, with paired bootstrap intervals excluding zero. Against
the 2026-12-18/24 baselines the rule change alone, measured on the V2 controls, accounts
for text -0.038 to -0.039 and reading order -0.038 in both formats; table and formula
scores are unchanged.

Notes:

- Table TEDS and structure TEDS throughout this section are **per-table means** (the
  official leaderboard convention). Per-page means run higher (0.7546 / 0.8440 for the
  2026-12-29 row) because table-dense pages weigh more; never mix the two when comparing
  rows. Formula and text metrics are page-level means.
- The formula value above is the LaTeX-string Edit distance **without** the optional
  formula model enabled; the style-robust CDM score for the 2026-12-29 row is **34.95**,
  see the refresh note above. With the formula model enabled
  on a 28-page formula-heavy sample, `display_formula` Edit distance improved from
  0.7778 to **0.2513**, `text_block` from 0.1683 to **0.1152**, and reading order from
  0.3806 to **0.2982**.
- Single-variable table benchmark on GT-located crops (665 tables, SLANet-plus): full
  TEDS **0.8055** (median 0.8886), structure TEDS **0.8897** (median 1.0000) as of
  2026-12-24 (unchanged from 2026-12-17 within corpus-snapshot noise; this benchmark
  bypasses page-level table detection, so the ruled-table splitting batch targets the
  digital-PDF path measured by the text-path and Office sections instead).
- Text and reading-order scores can vary by ±0.005 due to evaluator timeout behavior on a
  small number of very dense pages.

Layout model and reading-order check on a 240-page stratified subset (2026-12-26, sampled by data source; development machine, Apple M4 with 4 performance and 6 efficiency cores, macOS, non-SIMD build): an accuracy-only comparison that is not comparable with the Linux full-corpus baseline above, which predates the ordering change described here. The same binary family and OCR models serve every arm; the variables are the layout model (PP-DocLayoutV4 via manifest at threshold 0.3 against the PP-DocLayoutV2 default, see [models.md](models.md)) and the reading-order rule of the scanned-page path. Under the strict rule the model's reading order is applied only when every OCR line falls inside a region; under the nearest-region rule, the current behavior, a line outside every region joins its nearest region for ordering.

| Metric (240 pages) | V2 strict | V2 nearest-region | V4 strict | V4 nearest-region |
|---|---|---|---|---|
| `text_block` Edit distance | 0.1257 | **0.0746** | 0.1073 | **0.0747** |
| Reading order Edit distance | 0.2520 | 0.2052 | 0.2185 | **0.1929** |
| Table TEDS (84 tables) | 0.8027 | 0.8027 | 0.8060 | 0.8060 |
| Table structure TEDS | 0.8798 | 0.8798 | 0.8931 | 0.8931 |
| Formula Edit distance (formula model off) | 0.7643 | 0.7643 | 0.7643 | 0.7643 |

Strict coverage left 43 of 240 pages (V2) and 27 (V4) in OCR line order, 19 of the V4 pages for a single uncovered line. Paired per-page bootstrap against the strict rule: V2 text -0.051 [-0.076, -0.030] (23 pages better, 1 worse) and reading order -0.047 [-0.071, -0.026] (21 against 2); V4 text -0.033 [-0.053, -0.015] (14 against 0) and reading order -0.026 [-0.043, -0.011] (11 against 0). Output on the 410 fully covered page runs is identical under both rules. With the nearest-region rule the two models tie on text (+0.0001 [-0.008, +0.009]) and V4 leads on reading order (-0.012 [-0.022, -0.004]).

Formula CDM for the V4 arms was added on 2026-12-29 by re-scoring the same subset predictions with the evaluator's CDM stage (same local TeX Live 2026 environment as the full-corpus CDM note above): **36.65**, identical under the strict and nearest-region rules (formula recognition does not depend on the ordering rule; text, reading order and formula Edit all reproduced the published rows bit-for-bit), for a leaderboard-formula Overall of **69.9** on the recommended nearest-region arm. The re-scoring pass also reproduced the 2026-12-26 per-table TEDS and structure values exactly (84 tables, zero timeouts and zero errors in every arm); an interim revision of these cells quoted per-page means and has been withdrawn.

External size-class reference (2026-12-30, same 240-page subset and the same evaluator configuration): PleIAs/Pleias-OCR v2.0.0, a 28.3M-parameter MIT-licensed modular OCR system (pure FP32 ONNX, 223 MB of weights; self-reported tiny-class state of the art at 74.2 olmOCR-bench / 70.9 OmniDocBench), run from its reference CPU inference on the losslessly extracted page images — the same pixels the pipeline decodes — at 1.3 pages/s on the same Apple M4 with 4 ONNX-Runtime threads. It scores text 0.1963 / reading order 0.2747 / table TEDS 0.6215 / structure 0.6978 / formula Edit 0.2401, with its formula modules active by design; keeping the running headers and footers it omits from Markdown by default moves text to 0.1864. The gap is language-structured — non-CJK pages reach 0.108 text Edit against 0.270 on CJK pages, consistent with its purely synthetic, Latin-centric training — and its Chinese table output collapses toward template-like reconstructions with impossible values. Recorded as a size-class reference only; no module is adopted: every axis trails the recommended subset arm (0.0747 / 0.1929 / 0.8060 / 0.8931), and its 5M formula module trails the full-corpus PP-FormulaNet_plus-M arm (formula Edit 0.1791, CDM 90.15) despite being roughly 30x smaller.

## PDF page rendering

Corpus: pdf.js `test/pdfs`, 1130 files (2026-12-24 snapshot): 1112 openable, 18 open
errors, 3 without pages.

| Check | Result |
|---|---|
| Full-corpus render smoke (`OWL_CORPUS_SMOKE=1`, all pages) | **1109/1112 openable files rendered, 0 failures** (1m43s) |
| Blank first pages | 60 (all verified blank/test/annotation samples in the 2026-12-15 comparison; Ghostscript comparison then showed **0** pages where GS has content and owl is blank) |

## Reproducing

Corpora and models are not bundled. Fetch scripts live in `tools/`:

| Corpus | Fetcher | Notes |
|---|---|---|
| pdf.js test/pdfs | `tools/fetch-pdf-corpus.sh` | checksum manifest `tools/pdfjs-corpus.sha256` |
| Apache POI test-data | `tools/fetch-ooxml-corpus.sh --verify` | checksum manifest `tools/ooxml-corpus.sha256` |
| readability test-pages | `tools/fetch-readability-pages.sh --verify` | `tools/readability-pages.sha256` |
| olmOCR-Bench | `tools/fetch-olmocr-bench.sh --verify` | `tools/olmocr-bench.sha256` |
| OmniDocBench v1.6 | `tools/fetch-omnidocbench.sh` | requires OpenDataLab credentials |
| OmniParseBench v1.1 | `tools/fetch-omniparse-bench.sh --verify` | ~5GB; scorer via `omni-parse-bench` package |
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
implemented categories (baseline 0.421 as of 2026-12-15, **0.454** as of
2026-12-24, re-measured with a cleared extraction cache after an earlier
same-day 0.440 was found to reuse stale cache entries, **0.465** as of
2026-12-27 after the block-growth batch, re-confirmed **0.465** on
2026-12-29 with the current HEAD (identical per-category pass counts); CI
regression gate 0.40).

## OmniParseBench v1.1 (text family)

Corpus: OmniParseBench v1.1 (Datalab), 4,532 single pages / 57,697 pass-fail
tests / 29 suites / 92 languages, graded with the official scorer
(`omni-parse-bench` 1.13.2). The text family is directly comparable to the
leaderboard's text-layer rows: pdftotext 36.2, pdftext 36.9. owl runs on
Xeon Silver 4110 Linux (4 workers, SIMD) in two configurations: bare text
layer, and `-ocr` (embedded PP-OCRv6 small tier).

| Configuration | text score |
|---|---|
| owl, text layer only | **32.5** |
| owl, `-ocr` | **55.7** |
| pdftotext (reference, same scorer/dataset) | 36.2 |
| LiteParse 2.21.1 text layer (PDFium; our run) | 38.8 |
| LiteParse + OCRia-nano-1, 8.1M (our run) | 61.7 |
| LiteParse + OCRia-nano-1.5, 32M (our run) | 72.9 |

Refreshed 2026-12-29 on the same Linux machine with the current code HEAD (the
2026-12-28 cross-page merge batch included, which the 32.6/55.7 run predated):
the `-ocr` arm is bit-identical on every suite (55.7, tables/layout/format
families unchanged), while the bare text-layer arm moves 32.6 → 32.5 — the
cross-page paragraph merging trades -0.14 in the text family (concentrated in
large_format 52.2 → 49.5 and tiny_plans 59.0 → 58.3, drawing pages where
joining a spillover line across a page boundary can mis-anchor a block)
against its OmniDocBench and pdf.js gains.

OCR rescues the image-bound suites where text-layer tools score near zero (docparsing_images 0.03 → 0.76, realdoc_pages 0.05 → 0.70, forms_filled 0.03 → 0.68, books_bhl 0.07 → 0.69) and passes the digital-page suites where poppler's reading order loses (rotation_skew 0.74 vs 0.50, numbers_gov 0.85 vs 0.73, multiling_finepdfs 0.53 vs 0.38). Two corrections and one assembly change moved the arms from the previously published 30.9 / 49.5: the 2026-12-25 `-ocr` run had a prediction-packaging bug (1074 pages refetched after an hf-mirror quota failure wrote their outputs under a second filename pattern; 460 pages packaged as empty — repackaging alone lifts 49.5 → 54.1 with every other suite byte-identical), and PDF block assembly now grows blocks by glyph proximity with a Breuel-2003 reading-order traversal (poppler TextPage::coalesce semantics, replacing empty-band xy-cut), which returns 32.6 / 55.7 on this full re-run: narrow-gutter two-column pages no longer fuse across columns (tables_derived text 70.4 → 78.1 vs pdftotext 88.7), multi-column reading order recovers (olmo_multi_column 49.9 → 60.8 vs 69.0), large-format drawing pages reorder (63.5 → 68.4 vs 77.8), while drawing-page interleavings that accidentally matched split apart (tiny_plans 74.5 → 71.1, still above pdftotext 70.4). The residual gap to pdftotext on these suites is reading-order divergence around figures, captions and side-by-side columns — a policy difference against gold's poppler-derived conventions, not unrecovered geometry. Fetch with `tools/fetch-omniparse-bench.sh`; grading needs the official scorer package and the dataset (see the script header), and `tools/package-omniparse-predictions.py` packages text outputs for grading.

Competitor rows (measured 2026-12-30 on the same Xeon Silver 4110 machine, full 4,532 pages through the official `opb run` harness of `omni-parse-bench` 1.13.2 with its LiteParse provider unchanged — markdown output converted by the scorer's own `markdown.to_html` with `keep_headers_footers=true`, 900 s per-page timeout, 16-way parallelism; zero failed or timed-out pages in all three rows): LiteParse 2.21.1 without OCR (its PDFium-based text layer), LiteParse 2.21.1 with the OCRia-nano 1.0 model package (LlamaIndex `OCRia-nano-1` v1.0.1, 8.1M parameters, row `liteparse-ocria-nano`), and LiteParse 2.23.3 with the 1.5 package (LlamaIndex `OCRia-nano` v1.5.2, 32M, row `liteparse-ocria-nano-1.5`) — the version pins of the official leaderboard rows. All three reproduce the official leaderboard rows (same scorer, same dataset commit `0541912`) within 0.1–2.2 points on every family (headline/text/tables/layout/format; e.g. ocria-nano-1.5 text 72.9 vs official 71.8, ocria-nano 61.7 vs 61.4, text layer 38.8 vs 38.4), so they are directly comparable to the owl rows above. Reading: LiteParse + OCRia-nano-1.5 beats owl `-ocr` by 17.2 points on the text family, and the 8.1M model by 6.0 points, with the gap concentrated in multilingual pages (multiling_finepdfs 73.1 vs 53.1), multi-column reading order (olmo_multi_column 79.1 vs 62.6), newspapers (42.2) and rotation (rotation_skew 80.4 vs 74.4), while owl `-ocr` still wins image-dense drawing pages (docparsing_images 76 vs 61.8, tiny_plans 76.8 vs 68.1, large_format 68.4 vs 58.9) and roughly ties books/forms/table-structure suites (books_bhl 69.8 vs 69, forms_filled 70.1 vs 68, tables_derived 80.5 vs 78.1). The PDFium-based bare text layer lands between owl's bare text layer and pdftotext (38.8 vs 32.5 / 36.2). The OCRia weights are under a modified OpenRAIL-M license that is not in owl's allowlist, so these rows are reference points, not adoptable dependencies.

## Incremental XLSX row streaming

`StreamXLSX(ctx, src, yield, opts...)` streams worksheet rows without building the IR. Measured 2026-12-31 on an Apple M4 development machine (`/usr/bin/time -l` maximum resident set size, fresh process per arm) on `tools/perf-bench gen` synthetic workbooks (`xlsx_100000.xlsx`, `xlsx_1000000.xlsx`):

| Workload | Full `Parse` | `StreamXLSX` |
|---|---:|---:|
| 100k rows × 5 cells (500k cells) | 297 MB peak RSS, 0.72 s | **21 MB**, 0.46 s |
| 1M rows × 5 cells (5M cells) | hits the IR path's 4M-cell sheet cap (sheet skipped after 1.58 GB, 3.87 s) | **91 MB**, 4.64 s (1M rows / 5M cells) |

Streaming output is verified cell-for-cell (values, styles, formulas, links, rich runs, merged spans, headers) against the IR projection on fixtures; rows are not padded to sheet-wide width. The worksheet XML part is no longer buffered decompressed: `ooxml.Package.OpenPart` streams the zip entry through a bounded reader; plain sheets take a byte-level marker scan plus the row pass, and sheets with merges/table parts/hyperlinks add a metadata token pass. Compared with the first measurement (same machine/corpus: 100k 60 MB / 0.42 s; 1M 506 MB / 4.24 s), peak RSS fell 506 → 91 MB for 1M rows at ~9% extra wall time. Residual streaming memory is the input archive bytes (`Source.ReadAll`) and callback/row state. `StreamXLSX` supports XLSX and XLSB (including password-encrypted OOXML); XLSB streams its dense row grid including empty gap rows to match Parse's binary projection. `StreamPPTX` and `StreamPPT` (standalone single-slide IR documents matching Parse's slide subtrees), `StreamOFD` (single-page IR documents), `StreamEPUB` (single-chapter IR documents), `StreamDOCX` / `StreamODT` / `StreamDOC` (single-block IR documents), `StreamODS` / `StreamXLS` (row events) and `StreamCSV` / `StreamTSV` (record events) follow the same streaming contract, and `StreamSlices` (CLI `json-slices`) generates slice payloads from these streams; the block/row streams and `StreamSlices` have content-parity tests, separate peak-RSS measurements are not yet published. See docs/formats.md.

## Incremental PDF page streaming

`StreamPDF(ctx, src, yield, opts...)` yields a standalone single-page IR document per page (`PDFPage{Number, Width, Height, Document}`) without building the whole-document IR; it uses one page of lookahead so cross-page paragraph/table continuation merges and structure-tree table segment merges match Parse's adjacent-page rules. Measured 2026-12-31 on an Apple M4 development machine (`/usr/bin/time -l` maximum resident set size, fresh process per arm, synthetic base14-text PDFs with 40 text lines per page):

| Workload | Full `Parse` | `StreamPDF` |
|---|---:|---:|
| 100 pages | 19.6 MB peak RSS, 18.4 ms | 17.8 MB, 19.3 ms, first page 0.99 ms |
| 1000 pages | 77.3 MB peak RSS, 170.7 ms | **44.4 MB**, 174.2 ms, first page **2.7 ms** |

Per-page output is verified against Parse's page projection (root nodes, text, tables, media metadata, diagnostics) on synthetic fixtures and `testdata/pdf`; streaming wall time is within noise of Parse while peak RSS drops and time-to-first-page falls from the full parse time to one page (plus the lookahead page). Document-global evidence that appears only on later pages (a title size band introduced later, a running header whose second occurrence is more than one page away, structure-tree table segments spanning three or more pages or non-adjacent segments) can differ from Parse's whole-document result; see docs/formats.md. Input bytes are still read in full.

## ZIP archive directory reuse

Sequential entry previews with the stateless API reparse the central directory per `ParseEntry` call and re-read the archive bytes when a fresh `Source` is passed. Measured 2026-12-31 on an Apple M4 development machine on synthetic archives of 500-byte deflated text entries (100 random entries per arm, per entry):

| Archive entries | Central directory parse (`archive.Central`) | `ParseEntry` (reused `Source`) | `ParseEntry` (fresh `Source`) | Cached directory entry read (`OpenArchive` shape) |
|---:|---:|---:|---:|---:|
| 200 | 27.0 µs / 78 KB | 25.9 µs / 69 KB | 48.4 µs / 160 KB | 0.66 µs / 1.2 KB |
| 1000 | 122.3 µs / 368 KB | 114.2 µs / 298 KB | 204.1 µs / 657 KB | 0.62 µs / 1.2 KB |
| 5000 | 581.1 µs / 1.81 MB | 503.5 µs / 1.44 MB | 902.5 µs / 3.48 MB | 0.77 µs / 1.2 KB |

Directory reparse dominates small-entry reads, so `OpenArchive(ctx, src)` was added as the reusable view (central directory parsed once; `Entries()`, `ReadEntry(ctx, id)`, `Parse(ctx, id, opts...)`; same IDs and 256 MiB per-entry cap, 512 MiB cumulative decompressed budget per Archive, concurrent-safe). The stateless `Inspect` / `ParseEntry` API remains for single-entry access.

## Linux performance baselines

Parse-side resource baselines from `tools/perf-bench` (milestone B), measured 2026-12-31 on the Xeon Silver 4110 machine (8C/16T, AVX-512, Kylin V10, glibc 2.28, 29 GB RAM, Go 1.27.5, `CGO_ENABLED=0 GOEXPERIMENT=simd`). Every iteration runs in a fresh child process, so peak RSS is a per-run high-water mark (VmHWM) and allocation counters are uncontaminated; reported values are medians. Synthetic corpus is deterministic (`perf-bench gen`): base14-text PDFs (8/100/1000 pages), single-sheet XLSX (10k/100k/1M rows), paragraph-stream DOCX (10/25 MB compressed ≈ 100/250 MB document.xml), ZIP archives (200/1000 text entries). OCR scenario: 10 full-resolution scanned page images (books + newspapers) through the embedded PP-OCRv6 small tier. Time-to-first-result is not measured in this parse-side table; the incremental streaming APIs (`StreamXLSX`, `StreamPDF`) are measured separately above.

| Scenario | Wall (median) | CPU | Peak RSS | Allocations | GC |
|---|---:|---:|---:|---:|---:|
| PDF 8 pages | 9 ms | 10 ms | 34 MB | 2.3 MB | 0 |
| PDF 100 pages | 110 ms | 140 ms | 43 MB | 28 MB | 4 |
| PDF 1000 pages | 1.08 s | 1.33 s | 99 MB | 280 MB | 16 |
| XLSX 10k rows | 287 ms | 360 ms | 67 MB | 72 MB | 6 |
| XLSX 100k rows | 2.93 s | 3.97 s | 361 MB | 727 MB | 12 |
| XLSX 1M rows | 23.1 s | 26.1 s | 1.54 GB | 3.40 GB | 11 |
| DOCX 10 MB (≈100 MB document.xml) | 8.4 s | 10.3 s | 980 MB | 1.61 GB | 10 |
| DOCX 25 MB (≈250 MB document.xml) | 20.0 s | 23.9 s | 2.12 GB | 3.46 GB | 9 |
| HTML 16 MB (200k paragraphs) | 7.6 s | 11.3 s | 521 MB | 0.91 GB | 9 |
| Markdown 200k paragraphs | 0.83 s | — | 226 MB | 255 MB | — |
| ZIP 200 entries, listing | 5 ms | 10 ms | 32 MB | 1.1 MB | 0 |
| ZIP 200 entries, recursion depth 1 | 8 ms | 10 ms | 34 MB | 2.8 MB | 0 |
| ZIP 1000 entries, listing | 26 ms | 40 ms | 38 MB | 4.5 MB | 1 |
| 4 concurrent × PDF 100 pages | 115 ms / child | — | 43 MB | 28 MB | — |
| 16 concurrent × PDF 100 pages | 166 ms / child | — | 43 MB | 28 MB | — |
| OCR 10 scanned pages | 242 s (24.2 s/page) | 1305 s | 2.77 GB | 40.2 GB | 169 |

Reading: parsing scales near-linearly in content; concurrent batches of the same document add only ~5% wall at 4 workers and ~50% at 16 (single-document parsing is single-threaded, so concurrent service throughput scales with cores). OCR model init from the embedded weights is 57 ms; the 24.2 s/page figure is full-resolution scans on this CPU with the SIMD build (per-page cost is dominated by detection+recognition over the native page pixels; peak RSS reflects whole-page image buffers, 2.77 GB at this page size after the compute v0.1.49 arena fix — 9.2 GB before it; decomposed in the OCR memory subsection below). The OCR row was refreshed 2027-01-01 on the same machine/corpus with gomlx v0.28.57 / compute v0.1.49 (2026-12-31 run: 264 s / 9.2 GB / 45.7 GB / 150 GC; output digest identical). The XLSX curve (1.54 GB RSS and 3.4 GB of allocations for 1M rows after the allocation pass) is the concrete motivation for the roadmap's incremental-XLSX item. A 100 MB DOCX whose main part is ≈1 GB uncompressed is refused by the OOXML per-part guardrail (256 MB, the same cap family as the ZIP reader) — a designed boundary, reported as a diagnostic, not a crash.

Allocation pass (2026-12-31, alloc_space profiles from a small pprof probe): one low-risk pass cut the dominant churn sites — the zip-entry readers in internal/ooxml and internal/archive preallocate from the central directory's stated uncompressed size (io.ReadAll's doubling growth was ~2.4× the part size: XLSX sheet part 210 MB → 516 MB churn; DOCX document.xml 228 MB → 535 MB), ParseTreeCtx decodes via bytes.NewReader instead of copying the part through string(data) (218 MB on DOCX 25 MB) and skips the per-node Attrs map for attribute-less elements (140 MB), the XLSX sheet reader preallocates each row's cells from the previous row width (row.Cells growth 1.14 GB → 0.50 GB) and skips strconv.Atoi on absent attributes (140 MB), and the HTML readability port no longer materializes subtree text for length/density/comma statistics (innerText→innerTextLen walk; whitespace normalization via a no-alloc fast path instead of a regexp ReplaceAllString that copied even without a match; comma counting without the regexp Split). Measured on the same machine (same corpora): XLSX 1M rows 24.5→23.1 s, RSS 1.90→1.54 GB, churn 4.98→3.40 GB (profile total 3.61→2.53 GB); DOCX 25 MB 21.1→20.0 s, RSS 2.41→2.12 GB, churn 4.13→3.46 GB (2.84→2.22 GB); HTML 16 MB 18.3→7.6 s (innerText recomputation was also the wall-clock hotspot), RSS 581→521 MB, churn 1.93→0.91 GB (1.49→0.51 GB); PDF 1000 pages unchanged (already allocation-light). Remaining top sites: stdlib encoding/xml token allocations (~64% of XLSX churn after the pass), ParseTree node/Content slices for DOCX (785 MB flat of 2.22 GB), and HTML's readability clone/descendants walks (180 MB + 152 MB). Structural next steps (streaming DOCX instead of the DOM tree, XLSX row→TableData direct projection) remain roadmap items.

### OCR memory (milestone B decomposition)

2027-01-01 update (gomlx v0.28.57 / compute v0.1.49): the go-backend arena leak is fixed upstream — `arenaMmapChunk` keeps the original `syscall.Mmap` base so `munmapConstantArenaChunk` actually unmaps activation/constant arena chunks when the BFC trims chunks or `Backend.Finalize()` runs (previously the sub-slice `Munmap` failed with EINVAL), and `Scheduler.Close()` exits its inter-op workers. Re-measured on the same machine and page sets with a fresh perf-bench binary (one iteration per scenario):

| Scenario | Peak RSS before (2026-12-31 baseline → opt) | After v0.1.49 | Wall | Allocations |
|---|---:|---:|---:|---:|
| Books 5 pages | 3.06 → 3.08 GB | **1.78 GB** | 35.8 s | 4.82 GB |
| Newspapers 5 pages | 7.09 → 6.19 GB | **2.70 GB** | 205 s | 35.6 GB |
| Mixed 10 pages | 9.17 → 8.34 GB | **2.77 GB** | 242 s | 40.2 GB |

Output digests are identical to the previous optimized binary (nodes 305 / 2910 / 3215, text bytes 9046 / 88875 / 97921). The `New → Parse → Close` lifecycle loop on one book page (10 rounds) previously grew ~390 MB RSS and ~15 goroutines per round (832 MB → 4.32 GB, 17 → 151 goroutines); it is now flat at 442–448 MB and 1 goroutine (4.3 s per round). The analysis below is the 2026-12-31 pre-fix decomposition of the 9.2 GB peak, kept for the still-relevant observations on in-flight recognition memory and batching:

- **No leak**: after-GC live heap stays at 151→340 MB across 8 pages (models + the LRU-capped recognition exec cache; the cache is capped at 8 width buckets since 2026-12-31, each compiled instance finalized on eviction — the v0.1.49 munmap fix made those releases effective).
- **The peak is in-flight recognition memory, not garbage**: `GOGC=50` recovers only ~8% and a soft `GOMEMLIMIT=3GiB` recovers nothing — the GB-scale usage during a dense newspaper page is genuinely reachable while inference runs.
- **VmHWM accumulates the per-page transient peak** (books 0.8–1.5 GB/page, dense Austrian newspapers up to ~2 GB per page over the running high-water). Phase instrumentation on a dense newspaper page attributes the bulk to the recognition pass: ~152 rec batches × ~38 MB of per-batch inference workspace ≈ 5.8 GB of churned (pool-reused) allocations per page, on top of detection (0.9 GB churn) and the page pixel pipeline.
- **The batching budget is not a memory lever here (measured null result, 2026-12-31 pre-fix binaries)**: arms with `recWidthBudget` 4800/2400/1200 (same binary family, same pages) change batching as expected — on a dense newspaper page the 1200 arm runs 485 smaller rec batches (19 MB workspace each) against 152 batches (38 MB each) for 4800 — yet peak RSS, allocations and wall time stay flat within noise (news 5 pages: 6.89/6.97/6.83 GB RSS, 39.2/38.8/39.9 GB churn, 223.6/223.5/228.4 s; book 5 pages likewise). Output digests are identical; a five-page text-equivalence spot check (2 books + 3 newspapers, 4800 baseline) shows cross-arm CER 0.24% (38/15,844 chars — 12 chars at 2400 and 26 at 1200, all on one newspaper page, borderline Latin-script characters shifted by re-batching; zero on book pages).
- **Reference-implementation comparison, same 8 pages, same CPU**: PaddleOCR 3.x official pipeline (PP-OCRv5 mobile det/rec, CPU, `paddlepaddle` 3.0.0) peaks at **2.60 GB** vs owl's **7.9 GB** — ≈3× (pre-fix; after the v0.1.49 arena fix owl's mixed-10-page peak is 2.77 GB on a different 10-page set, so this is a scale comparison, not a side-by-side re-run). The difference was backend buffer management (owl's Go inference backend churned per-batch workspaces through a pool that kept the high-water; Paddle's mobile rec runs a single fixed-shape 320×48 exec), not the batching policy. Per-page latency is comparable on this CPU (books 4–6 s both pipelines; dense newspapers 24–49 s). Caveats: the PaddleOCR run has oneDNN disabled (paddle 3.3.1 PIR/oneDNN incompatibility on this machine; paddlepaddle pinned 3.0.0) — mkldnn-on deployments typically use more memory, so 2.6 GB is the conservative side.

Levers if a deployment needs a lower peak: the buffer-pool/arena behavior was addressed upstream in compute v0.1.49 (arena chunks now unmap on trim/Finalize and engine Close releases them); remaining options are recycling the engine across long batch runs (live set ~340 MB) and sizing per-worker process limits to the transient peak. After the fix the honest worst case of the mixed 10-page scan set (full-resolution newspaper + book scans on CPU) is 2.77 GB (book pages 1.78 GB); the pre-fix 9.2 GB figure is kept above as historical context.

Cancellation behavior (timer cancels the parse mid-run; latency = timer fire → `Parse` return): PDF aborts within <1 ms at 300 ms (the content-stream interpreter checks context per segment). The baseline run surfaced two gaps — DOCX only checked context after the full XML tree build (a 2 s cancel on the 25 MB file returned at 19.6 s, 17.6 s latency) and the XML XLSX reader did not observe cancellation at all (a 5 s cancel on the 1M-row file ran to completion and returned a successful document) — both fixed 2026-12-31 (`docx.Read` polls the tree build, the XLSX sheet reader, hyperlink pre-pass and table projection poll per slice, and the partial-workbook fallback no longer swallows cancellation). After the fix, measured on the same machine: XLSX 1M rows cancel@5 s returns in 5.0 s (2 ms latency), DOCX 25 MB cancel@2 s returns in 2.0 s (4 ms latency), with unchanged full-parse times and identical content digests.

A cross-format sweep the same day (synthetic corpora sized so full parse takes seconds; timer at ~¼ of full parse) found the same defect class in the ODF family and fixed it with the same mechanism: ODT 300k paragraphs previously ran to completion after a 500 ms cancel and returned a successful document (tree build unpollled, projection unchecked) — now returns at 501 ms with <1 ms latency; ODS 300k rows aborted but with 11.6 s latency — now 5.0 s with 12 ms latency; full-parse times and digests unchanged for both. Measured clean at useful granularity, no fix needed: PPTX (per-slide checks, 1 ms), OFD (per-page checks, <1 ms), CSV/TSV (record checks, 42 ms), TXT (paragraph checks, ~340 ms), RTF (projection checked; the parser pass is unpollled but single-pass bounded well under a second on 300k paragraphs), EML/MHTML/EPUB (per-attachment/chapter checks).

OCR and archive loops closed the same day. `ocr.Engine.Recognize`/`RecognizePage` and `RecognizeLayoutPage` now take a context and poll at pipeline-stage boundaries (before/after detection, per classification batch, per recognition batch), and the `owl.OCR` / `owl.LayoutEngine` interfaces carry it — one in-flight inference (typically detection) stays uninterruptible and is the latency bound; the scan-page region-detection fallback no longer swallows a cancellation as a detection failure. Measured: a 2 s cancel on the 4.6 s book page previously ran to completion and returned a successful document; it now aborts at 2.1 s (99 ms latency), full-page time and digest unchanged. ZIP's entry loop (the listing reads every entry; 20k entries parse in 532 ms) and MSG's attachment loop gained the same checkpoints — a 500 ms cancel on the 20k-entry archive aborts cleanly.

Legacy Office, HTML and Markdown followed with a uniform contract (now codified in AGENTS.md): legacy DOC/XLS/PPT poll per record slice in their stream walks (`ParseCtx` variants; a cancel is not a sheet/parse failure and aborts), HTML polls through a canceling-reader wrapper during parsing and across the extraction walks, Markdown's projection polls per block (the goldmark AST pass is a single uninterruptible call and dominates shallow documents — measured bound). The HTML work also fixed a performance defect the cancellation probe exposed: DOM-path building was quadratic in same-tag sibling count (a 16 MB flat document spent minutes in extraction before any cancel check could matter; the O(n) per-parent ordinal precompute brought the full parse to 18.3 s on this machine, 2.8 s on Apple M4). Cancellation now measured end to end: HTML 16 MB cancel@400 ms aborts at 401 ms; Markdown 200k cancel@100 ms aborts at 632 ms (532 ms = the goldmark pass, the documented bound). Legacy binary DOC/XLS/PPT have the mechanism but no large synthetic fixture; their loop-level latency is unmeasured.

Reproduce: build `tools/perf-bench` (same module), `perf-bench gen -out corpus ...`, write a plan JSON (scenario name, files, iters, optional `recursion`/`ocr`/`cancel_after_ms`/`workers`), `perf-bench run -plan plan.json -o results.json`. Content digests are checked for cross-iteration stability; all scenarios above were digest-stable.
