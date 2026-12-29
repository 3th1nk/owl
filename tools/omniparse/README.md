# OmniParseBench run toolkit

Helpers for the OmniParseBench v1.1 run pipeline (Datalab; 4,532 single-page
PDFs/PNGs, 29 suites, 92 languages). Corpus fetch, prediction packaging and
the scorer live in the sibling tools; this directory adds the run and
failure-analysis layer used to refresh published baselines.

- `../fetch-omniparse-bench.sh` — corpus fetch (`pages/` + `gold/`) with
  magic-byte validation, resumable.
- `../package-omniparse-predictions.py` — package text dirs/tars into
  `predictions/<page_id>.json` (`{"pages":[{"html":"<pre>...</pre>"}]}`).
- Scorer: `uv pip install 'omni-parse-bench[benchmark]==1.13.2'`, then
  `opb grade <run-dir>/predictions`. The first grade run downloads the dataset
  (~5 GB incl. pages) through the HF cache; set `HF_ENDPOINT` the same way as
  `fetch-omniparse-bench.sh` does.

## suite-pages.txt

763-page four-suite subset (tables_derived 526, olmo_multi_column 137,
large_format 50, tiny_plans 50) for fast single-variable runs. One page
basename per line, extensions included — `pages/` holds both `.pdf` and
`.png`, and extension-less entries all fail. SHA-256:
`449da0c5d535f5698c50f69d9b7d2a495b25518ea2239a970a5c6db6b4949688`.

## run-pages.sh / run-suite.sh

Executed on the Linux bench box (x86-64, Xeon Silver 4110; binary built with
`GOEXPERIMENT=simd CGO_ENABLED=0`). Both arms resume across invocations
(existing non-empty outputs are skipped — remove `<WORK>/run-full` or
`run-suite`, or use a fresh `WORK`, to start over) and write atomically
(`.tmp` + rename, so a truncated file from an interrupted run cannot
survive). The bare arm is comparable to
the pdftotext leaderboard row; PNG pages legitimately produce no bare-arm
output (no text layer). The `-ocr` arm is the embedded PP-OCRv6 small tier
(the published configuration) with `GOMEMLIMIT=3GiB`.

    BIN=./owl WORK=<corpus dir> JOBS=8 sh run-pages.sh   # full 4,532 pages
    BIN=./owl WORK=<corpus dir> JOBS=8 sh run-suite.sh   # 763-page subset

Output: `<WORK>/run-full/` (or `run-suite/`) with `txt/`, `txt-ocr/`, per-arm
count/done markers, plus one tar per arm. Keep the arms in separate archives:
members are indexed by basename and both arms share page names, so a combined
archive silently lets one arm shadow the other.

## Analysis scripts

All take `<suite-prefix> <run-dir>` where `<run-dir>` is an `opb grade` output
directory (containing `predictions/` and `unit_tests/`):

- `analyze_present.py` — failed `present` tests against gold, first missing
  strings (resolves gold via `OMNI_GOLD` or the HF cache snapshot).
- `analyze_anatomy.py` — failure anatomy through the scorer ops: edit budgets
  to a pass for `present`/`order` tests, with samples (needs the
  `omni_parse_bench` package).
- `analyze_missing.py` — present-fail anatomy: spacing-only hits,
  hyphen/line-break joins, word-prefix divergence vs truly missing.
- `analyze_order.py` — failing-test split: pure-ordering vs extraction misses.
- `sim_ab.py` — trigram-similarity A/B of two owl builds against a pdftotext
  reference over a corpus page list:
  `sim_ab.py <base-bin> <new-bin> <pdftotext> <page-list> [corpus-root]`.
