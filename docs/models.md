# External Models and Resources

owl is a pure-Go library, but some optional capabilities rely on model weights that are
not bundled with the library. This page is the authoritative list of those external
resources (source, version, SHA-256, expected file name, how to load them).

- Embedded weights and data shipped with the library: see [ATTRIBUTION.md](../ATTRIBUTION.md)
  and [NOTICE](../NOTICE).
- Go module dependencies: `go.mod` is the source of truth and is not duplicated here.
- Data recorded: 2026-12-17 (SHA-256 values computed at that time).

## Embedded by default (zero configuration)

- **PP-OCRv6 small**: detection, recognition and text-line orientation classification
  (`ocr/weights/{det,rec,cls}.onnx`, `dict.txt`), plus **SLANet-plus** table structure
  recognition (`ocr/weights/table.onnx`). See [ATTRIBUTION.md](../ATTRIBUTION.md) for
  checksums. Loaded automatically by `ocr.New()`.

## Downloading profiles with the owl CLI

The `owl` CLI ships a machine-readable copy of this page (`cmd/owl/models.json`)
and manages the optional models as named profiles:

- `owl models download <profile>...` fetches the profile's files into
  `<root>/<profile>/` and verifies every file against the manifest SHA-256
  (atomic temp-file rename; already-verified files are skipped); layout
  profiles with a contract get their `layout.json` written alongside.
- `owl models use <profile>...` registers installed profiles as defaults in the
  persistent configuration, `owl models use --unset <capability>...` reverts to
  the embedded defaults; this is the only command that writes the config.
- `owl models ls` shows what is available, installed (hash-verified) and
  effective; `owl models rm <profile>` removes a profile directory and cleans
  any config key pointing into it.

The root is `$OWL_HOME` (default `~/.owl`, resolved the same way on Linux,
macOS and Windows; models live under `$OWL_HOME/models`); the persistent config
is `$OWL_HOME/config.json` with strict decoding, and precedence is
flag > config > built-in default — every value taken from the config is
reported on stderr. The `formula` profile's `tokenizer.json` is a derived
artifact and must be generated (see section 2).

## External models (not embedded, opt-in)

All external models are loaded from a local directory using the **expected file names**
below; options accept a directory, never an arbitrary file path.

### 1. Layout detection — PP-DocLayoutV2

| Field | Value |
|---|---|
| Expected file | `layout.onnx` (upstream name: `inference.onnx`) |
| Size | 213,963,712 B (204 MiB) |
| SHA-256 | `cd540dc296ff3115fe78efa65b68501e6a8dc74b198acc9834a725ffaa095aac` |
| Upstream | `PaddlePaddle/PP-DocLayoutV2_onnx` @ `7d44592493df02e28110d99de8ca4b1fbc7309bd` (`inference.onnx`); also identical in `opendatalab/MinerU-4_models_onnx` at `Layout/PP-DocLayoutV2/inference.onnx` |
| License | Apache-2.0 |
| Loading | `ocr.WithLayoutModelDir(dir)` together with `owl.WithLayout(engine)`; CLI `-layout-model-dir` |

**Layout manifest (`layout.json`).** The per-model inference contract is read from an
optional `layout.json` in the same directory; without one, the embedded PP-DocLayoutV2
contract above applies. This allows newer upstream layout generations (PP-DocLayoutV3/V4,
also Apache-2.0 official ONNX exports) to be adopted by preparing a directory — no code
change. The manifest is strict: all fields are required, unknown fields are rejected, and
the declared schema is validated against the ONNX graph declaration at load time.

```json
{
  "input_side": 800,
  "labels": ["abstract", "algorithm", "..."],
  "default_threshold": 0.45,
  "per_class_threshold": {"abstract": 0.5, "doc_title": 0.4},
  "box_format": "aabb",
  "with_order": true
}
```

- `input_side`: square input side the model expects (weights are resized to
  `input_side x input_side`, BGR, /255 — the PaddleX detection preprocessing).
- `labels`: class table in model output order; class ids in detections index into it.
- `default_threshold` / `per_class_threshold`: acceptance thresholds keyed by class name
  (MinerU defaults for V2: default 0.45; abstract 0.5; display_formula / doc_title /
  paragraph_title / text / vertical_text 0.4).
- `box_format`: `"aabb"` rows are `[class_id, score, x1, y1, x2, y2]` (source-image pixels, already scaled inside the graph); `"quad"` rows are `[class_id, score, cx, cy, dx1, dy1, dx2, dy2, dx3, dy3, dx4, dy4]` (corners reconstructed relative to the center; `LayoutRegion.Poly` carries the quad, `Box` its AABB, and region routing tests the line centroid against the quad); `"detr"` selects the PP-DocLayoutV4 raw-query decoder of section 1c.
- `order_columns`: trailing reading-order columns: 0, 1 (single key, ascending) or 2
  (dual keys, orderA ascending / orderB descending).

### 1b. Layout detection — PP-DocLayoutV3 (via manifest)

Same loading path as V2: a directory containing `layout.onnx` (upstream name
`inference.onnx`) and a `layout.json` manifest. Schema pinned 2026-12-24 against
`PaddlePaddle/PP-DocLayoutV3_onnx`: inputs `im_shape/image/scale_factor` (same order and
semantics as V2), detection rows `[class_id, score, x1, y1, x2, y2, order]` (7 columns,
coordinates already in source-image pixels), 25 classes in the same order as V2,
800x800 input, BGR + /255 preprocessing (per upstream `inference.yml`).

| Field | Value |
|---|---|
| Size | 130,502,049 B (124 MiB) |
| SHA-256 | `45bf71750b00739a41fc209f132eb104a4d6b5bb29483c9078164d8b87cf28ba` |
| Upstream | `PaddlePaddle/PP-DocLayoutV3_onnx` (`inference.onnx`, `inference.yml`) |
| License | Apache-2.0 |
| Manifest | `order_columns: 1`; labels and thresholds as V2 (identical label table) |

Single-variable scanned-page eval (2026-12-25, OmniDocBench 1651 pages, V2 baseline
protocol, V2 MinerU thresholds): V3 regressed text Edit 0.1562 (V2 0.1156) and reading
order 0.2616 (0.2288) with table/structure/formula within noise; digital-page heading
routing is equivalent (81.5% / 98.9%, see benchmarks.md). PP-DocLayoutV4 is the
recommended layout model for the scanned-page pipeline (see 1c); a threshold retune is
the known caveat for V3 (this run reused the V2 MinerU thresholds while V3 upstream
draws at 0.5, so the score split may shift with per-generation calibration).

### 1c. Layout detection — PP-DocLayoutV4 (via manifest)

| Field | Value |
|---|---|
| Expected file | `layout.onnx` (upstream name: `inference.onnx`) |
| Size | 136,832,715 B (130.5 MiB) |
| SHA-256 | `47e158c877ba082674a00463e01a52aa84917f3ba5a2c77731688c85eb4b6e75` |
| Upstream | `PaddlePaddle/PP-DocLayoutV4_onnx` (`inference.onnx`, `inference.yml`), opset 17 |
| License | Apache-2.0 |
| Manifest | `box_format: "detr"`, `order_columns: 0`, `default_threshold: 0.3` (the PaddleOCR-VL pipeline value; the bare `LayoutDetection` module draws at the `inference.yml` `draw_threshold` of 0.5); labels as V2 (identical label table) |

The official export emits raw DETR query outputs instead of fused detection rows, so the post-processing lives in owl (`ocr/layout_detr.go`): output 0 holds `[label, score, x1, y1, ..., x4, y4]` rows (quadrilateral corners in source-image pixels), output 1 the row count, output 2 each row's query index, outputs 3 and 4 the `[queries x queries]` reading-order relation logits (global relative order and direct successor), and output 5 the page deformation parameters `(roll_deg, quadrant_conf, shear_deg, kx, ky)`, which owl does not use. The decoder follows the pipeline the model authors ship for it (PaddleX `layout_analysis` with the PaddleOCR-VL layout settings, commit `2528f220`): rows above the threshold; D2RO reading order (successor edges with positive logits, cycles broken at their least confident edge, a topological sort per connected component with ties broken by precedence votes, components ordered by mean vote); quad NMS (a box suppresses later ones with an IoU of 0.6 within its class or 0.98 across classes); the large-image rule (an `image` box covering more than 82% of a landscape or 93% of a portrait page is dropped unless every kept box is such an image); containment merges (a box with at least 90% of its area inside a chart, display formula, document title, inline formula or paragraph title box is dropped); clamping to the page; and the overlap filter (boxes under 6 px, and of two boxes overlapping by more than 70% of the smaller quad the smaller one, except image/table/seal/chart against another class). Regions come back in reading order, `OrderA` holding the position, `Poly` the predicted quad and `Box` its page-clamped AABB. The pipeline's unclip ratio of 1.0 is the identity; formula splitting and page rectification are optional there and not implemented.

Two deliberate differences from upstream, because owl consumes the region list itself instead of feeding it to a VLM pipeline: the overlap filter keeps inline formulas (owl recognizes them per region) and reference blocks (their text lines need the region), where upstream drops every reference block and every inline formula that a host block covers by more than half (all 112 that survive NMS and merges on 31 sample pages); and a self-intersecting quad counts both of its lobes (upstream's zero-buffer repair keeps one; none occurred in 1034 kept boxes).

Verified 2026-12-26: the graph converts with onnx-gomlx `fee1cb38` (the `EyeLike` op of gomlx/onnx-gomlx#169) and matches onnxruntime on identical inputs (three pages: corners within 0.01 px, relation logits within 3e-3, query indices exact); the decoder reproduces the upstream post-processing executed verbatim on 31 sample pages (1034 boxes above the 0.3 threshold, 3 to 300 per page) under the rules above, ten of which are committed as regression fixtures in `ocr/testdata/layout_detr`; with the bare module default of 0.5 the same pages keep 911 boxes and leave more OCR lines outside every region. Upstream has no fused-output V4 export and no plan for one (verified 2026-12-24: the official consumption path for this ONNX is the paddleocr Python pipeline, which performs the post-processing host-side), so the host-side decoder is the only adoption path.

Single-variable scanned-page eval (2026-12-26, a 240-page stratified random subset of OmniDocBench v1.6: 2532 text blocks, 628 titles, 84 tables, 249 isolated equations; same binary family and OCR models for every arm, the layout model and the scanned-page reading-order rule the only variables; run on an Apple M4 development machine with a non-SIMD build, so it is an accuracy check and not the Linux full-corpus protocol of [benchmarks.md](benchmarks.md), whose published baseline predates the reading-order change). With OCR lines outside every region ordered by their nearest region (the current rule), V4 against the PP-DocLayoutV2 default scores text Edit distance 0.0747 against 0.0746 (paired difference +0.0001, 95% bootstrap interval [-0.008, +0.009]) and reading order 0.1929 against 0.2052 (-0.012, [-0.022, -0.004]; V4 better on 17 pages, V2 on 6); table TEDS 0.8060 against 0.8027 and structure TEDS 0.8931 against 0.8798 are within noise at 84 tables, and formula Edit distance is 0.7643 for every arm (formula model off, so no formula blocks are emitted and the metric reflects the missed formulas only). Under the earlier full-coverage gate, which left 27 V4 pages and 43 V2 pages of this subset in OCR line order, V4 had led by 0.018 on text and 0.034 on reading order; most of that lead came from V4 covering more pages, not from a better order. One traced V4 loss mode remains: a slide title labeled `header` is dropped as furniture (one page).

Full-corpus confirmation (2026-12-26, OmniDocBench 1651 pages, Linux test machine, the same binary for both arms, nearest-region rule): text Edit distance 0.0720 against the V2 default's 0.0768 (paired difference -0.005, 95% bootstrap interval [-0.008, -0.002]), reading order 0.1771 against 0.1904 (-0.013, [-0.018, -0.008]), table TEDS 0.7529 against 0.7341 (+0.019, [+0.008, +0.030]), structure TEDS 0.8427 against 0.8282 and table Edit distance 0.1645 against 0.1738 -- every quality metric favors V4. The V4 export is also smaller (130.5 MiB against V2's 204 MiB) and ran the corpus faster (3h00m against 3h08m). PP-DocLayoutV4 is the recommended layout model for the scanned-page pipeline; V2 remains the embedded default profile for a bare `layout.onnx` without a manifest.

### 2. Formula recognition — PP-FormulaNet_plus-M

| Field | Value |
|---|---|
| Expected files | `formula.onnx` + `tokenizer.json` (same directory) |
| `formula.onnx` | 591,263,297 B; SHA-256 `20a32595c2b30282dcd069e6295e9fad96115697beb66acb9b681b814006d193` (upstream name `PP-FormulaNet_plus-M.onnx`) |
| `tokenizer.json` | 914,219 B; SHA-256 `dc324c3ee0fdc0c2b619627ec76c9fc830a519d5b366d991c6ffda79c9d5b326`; derived from `PP-FormulaNet_plus-M_inference.yml` by `tools/gen-formula-tokenizer.py` (exports only the BPE vocabulary of `PostProcess.character_dict.fast_tokenizer_file`) |
| Upstream (ONNX) | `opendatalab/MinerU-4_models_onnx` (Hugging Face) `MFR/pp_formulanet_plus_m/PP-FormulaNet_plus-M.onnx`, converted from `opendatalab/MinerU-4_models_torch` @ `2b3afb86f4d23fa623f6b2f4b2279ed4ef93a89d` (`PP-FormulaNet_plus-M.pth`, SHA-256 `bd9d40fd9c7759805e93cb54f14f5e91448a80b14aadc2bfb25c4c948b2974e8`) with `scripts/export_formula_onnx.py` |
| Upstream (inference.yml) | `jinzhenj/PP-FormulaNet_plus-M_onnx` @ `9eb491f62e52f45571fbf88f4d0335e4eb36f9b9` `inference.yml` (2,244,564 B; SHA-256 `87b5f3d7f2b2fe553627d77b37f496608ca150ebd0ef62d362591edca47b5538`); the same file is also available from RapidAI/RapidDoc v1.0.0 on ModelScope and the MinerU ONNX repositories |
| License | Upstream weights: PaddleOCR PP-FormulaNet (Apache-2.0); the ONNX conversion is distributed in the MinerU model repository (verify upstream license terms before use) |
| Loading | `ocr.WithFormulaModelDir(dir)` together with `owl.WithFormula`; CLI `-formula-model-dir` (requires `-layout-model-dir`) |

Corpus note (2026-12-29): PP-DocLayoutV4 emits no `display_formula` regions on OmniDocBench (formulas are labeled `inline_formula` there), so formula recognition with a V4 layout directory covers inline writeback only; display-formula blocks require the default V2 layout path.

### 3. Multilingual OCR recognition — PP-OCRv5 rec (13 models)

The embedded recognition dictionary does not cover Hangul, Cyrillic, Arabic, Thai,
Devanagari and other scripts. Swap in a PP-OCRv5 multilingual recognition model to cover
them (verified on Korean/Cyrillic/Arabic/Thai samples). Detection and classification
keep using the embedded weights; the character table is read from the model metadata, so
no separate `dict.txt` is needed.

For automatic script routing, put the language packs in one root directory (one
subdirectory per language/script, each with `rec.onnx`) and pass
`ocr.WithRecModelRoot(root)` / CLI `-ocr-rec-model-root`. The engine derives each pack's
target script from its character table (distinctive scripts beyond the shared Latin/Greek
base; directory names such as `arabic`, `cyrillic`, `korean`, `latin`, `thai` are used as
a fallback), picks the page's pack by script-fit majority over up to four longest lines,
recognizes the page with that pack, and retries individual lines whose result does not fit
the page pack with the other packs. Per-line orientation compares the raw and 180°-flipped
results by script fit; when the raw result already matches Korean/Thai/Devanagari/Telugu
text it ignores a classifier flip, neutralizing the known upstream
`PP-LCNet_x1_0/x0_25_textline_ori` false-positive bug (PaddleOCR issue #18531). RTL
visual-to-logical normalization still applies to the final text. Verified 2026-12-31 on
Korean/Cyrillic/Arabic/Thai samples and a mixed four-script page (all lines recognized
correctly; each pack ~8–13 MB). `WithRecModelRoot` and `WithRecModelDir` are mutually
exclusive; an empty root or a pack without a valid `rec.onnx` fails at engine construction.
CLI model management: `owl models download rec-arabic rec-korean rec-thai ...` installs
packs under the models root; `owl models use rec-root` sets `ocr-rec-model-root` to that
root so every installed `rec-*` pack participates in routing (clearing a previous single
`rec` selection); `owl models use rec-arabic` keeps the single-pack behavior and clears
`ocr-rec-model-root`. `owl models ls` reports the routing root and installed pack count;
`owl models rm` clears the root setting when the last recognition pack is removed.

| Field | Value |
|---|---|
| Source | ModelScope `RapidAI/RapidOCR`, directory `onnx/PP-OCRv5/rec/` (tag `v3.10.0`; the same files as master @ `7d078161` fetched 2026-12-17 — every SHA-256 below matches its `default_models.yaml`) |
| URL template | `https://www.modelscope.cn/models/RapidAI/RapidOCR/resolve/v3.10.0/onnx/PP-OCRv5/rec/<filename>` |
| Expected layout | one directory per language, model renamed to `rec.onnx`; `WithRecModelDir(dir)` loads one pack, `WithRecModelRoot(root)` loads every immediate subdirectory containing `rec.onnx` |
| Loading | `ocr.WithRecModelDir(dir)` / CLI `-ocr-rec-model-dir` (takes precedence over the rec model in `-ocr-model-dir`); `ocr.WithRecModelRoot(root)` / CLI `-ocr-rec-model-root` for automatic script routing |
| License | Apache-2.0 (PaddleOCR / RapidOCR) |

| Language | File | Size (B) | SHA-256 |
|---|---|---:|---|
| Chinese (mobile) | `ch_PP-OCRv5_rec_mobile.onnx` | 16,631,306 | `5825fc7ebf84ae7a412be049820b4d86d77620f204a041697b0494669b1742c5` |
| Chinese (server) | `ch_PP-OCRv5_rec_server.onnx` | 84,577,022 | `e09385400eaaaef34ceff54aeb7c4f0f1fe014c27fa8b9905d4709b65746562a` |
| English | `en_PP-OCRv5_rec_mobile.onnx` | 7,872,351 | `c3461add59bb4323ecba96a492ab75e06dda42467c9e3d0c18db5d1d21924be8` |
| Latin | `latin_PP-OCRv5_rec_mobile.onnx` | 7,904,513 | `b20bd37c168a570f583afbc8cd7925603890efbcdc000a59e22c269d160b5f5a` |
| Cyrillic | `cyrillic_PP-OCRv5_rec_mobile.onnx` | 8,074,092 | `90f761b4bfcce0c8c561c0cb5c887b0971d3ec01c32164bdf7374a35b0982711` |
| Arabic | `arabic_PP-OCRv5_rec_mobile.onnx` | 8,023,828 | `c1192e632d0baa9146ae5b756a0e635e3dc63c1733737ebfd1629e87144e9295` |
| Thai | `th_PP-OCRv5_rec_mobile.onnx` | 7,915,294 | `de541dd83161c241ff426f7ecfd602a0ba77d686cf3ab9a6c255ea82fd08006e` |
| Korean | `korean_PP-OCRv5_rec_mobile.onnx` | 13,488,748 | `cd6e2ea50f6943ca7271eb8c56a877a5a90720b7047fe9c41a2e541a25773c9b` |
| Greek | `el_PP-OCRv5_rec_mobile.onnx` | 7,832,350 | `b4368bccd557123c702b7549fee6cd1e94b581337d1c9b65310f109131542b7f` |
| East Slavic | `eslav_PP-OCRv5_rec_mobile.onnx` | 7,911,802 | `08705d6721849b1347d26187f15a5e362c431963a2a62bfff4feac578c489aab` |
| Devanagari | `devanagari_PP-OCRv5_rec_mobile.onnx` | 7,940,361 | `d6f0a906580e3fa6b324a318718f1f31f268b6ea8ef985f91c2012a37f52c91e` |
| Tamil | `ta_PP-OCRv5_rec_mobile.onnx` | 7,909,926 | `a42448808b7dea87597336f12438935f40353f1949e8360acd9e06b4da21bfe1` |
| Telugu | `te_PP-OCRv5_rec_mobile.onnx` | 7,923,102 | `a3690451b50028a09a3316a1274f7c05728151ea3f8fd392696397a7fefcbd92` |

### 4. Other PP-OCRv6 tiers (`WithModelDir`)

The embedded models are the small tier (det/rec/cls + dictionary). To switch tiers, point
`ocr.WithModelDir(dir)` at a directory containing a matching set of `det.onnx`,
`rec.onnx`, `cls.onnx` and `dict.txt` (all four must come from the same tier).
Upstream is ModelScope `RapidAI/RapidOCR`; the benchmark scripts pin
`resolve/v3.10.0/onnx`.

- `PP-OCRv6/det/`: tiny / small / medium
- `PP-OCRv6/rec/`: tiny / small / medium
- `PP-OCRv5/cls/`: `ch_PP-LCNet_x0_25_textline_ori_cls_mobile.onnx` / `ch_PP-LCNet_x1_0_textline_ori_cls_server.onnx`
- Dictionary: the small and medium tiers share byte-identical
  `paddle/PP-OCRv6/rec/PP-OCRv6_rec_small/ppocrv6_dict.txt` (74,947 B, SHA-256
  `b5f2bfe2bdd9448429e3e82b51c789775d9b42f2403d082b00662eb77e401c5d`, verified
  2026-12-28); the tiny tier ships its own reduced dictionary
  `paddle/PP-OCRv6/rec/PP-OCRv6_rec_tiny/ppocrv6_tiny_dict.txt` (27,156 B,
  SHA-256 `c5cbe34ef40c29c4df07ed012bf96569cb69a2d2a01a07027e9f13cb832bd9cd`,
  verified 2026-12-28). A recognition model whose metadata carries a
  `character` table ignores `dict.txt` at load time, but a same-tier dictionary
  keeps the directory self-contained.

`tools/ocr-bench/fetch_models.sh` downloads the small and medium det/rec models plus cls
and the dictionary. Checksums are verified against RapidOCR's `default_models.yaml`; see
NOTICE item 11.

Measured on OmniDocBench v1.6 (1651 pages, end-to-end OCR pipeline with the V2 layout
model, 4 workers; Linux; identical binary and protocol per tier, 2026-12-18/25 runs):

| Tier | text Edit | table TEDS | reading order Edit | mean wall per page | total | timeouts (900 s cap) |
|---|---|---|---|---|---|---|
| tiny | 0.1176 | 0.7300 | **0.2204** | 19.1 s | 2 h 11 m | 0 |
| small (default) | **0.1144** | **0.7341** | 0.2283 | 40.6 s | 4 h 39 m | 0 |
| medium | 0.1510 | 0.6713 | 0.2542 | 238.8 s+ | 31 h 54 m | 98 |

The medium tier is dominated: lower quality on every metric at ~6x the small tier's
latency (its 98 per-page timeouts at the 900 s cap are included as missing pages). The
tiny tier trades a small text/table regression for ~0.5x latency; the small tier stays
the default. These tier numbers were measured before the 2026-12-26 nearest-region
reading-order change (which improves text and reading order for the scanned pipeline, see
[benchmarks.md](benchmarks.md)) and were not re-run per tier.

## Evaluation corpora (not distributed)

| Corpus | Fetcher | Integrity check | Snapshot |
|---|---|---|---|
| pdf.js test/pdfs (1127 PDFs) | `tools/fetch-pdf-corpus.sh` | `tools/pdfjs-corpus.sha256` | `mozilla/pdf.js@361b4734` |
| Apache POI test-data (582 files) | `tools/fetch-ooxml-corpus.sh` (`--verify`) | `tools/ooxml-corpus.sha256` | `apache/poi test-data@trunk` |
| mozilla/readability test-pages (130 pages) | `tools/fetch-readability-pages.sh` (`--verify`) | `tools/readability-pages.sha256` | `mozilla/readability@test-pages@main` (2026-12-11) |
| olmOCR-Bench (1403 PDFs + 7 jsonl) | `tools/fetch-olmocr-bench.sh` (`--verify`) | `tools/olmocr-bench.sha256` | Hugging Face `allenai/olmOCR-bench` (ModelScope mirror) |
| OmniDocBench v1.6 (1651 pages + annotations) | `tools/fetch-omnidocbench.sh` (requires OpenDataLab credentials) | no local checksum manifest | v1.6 |
| arXiv heading sample (150 papers) | `tools/fetch_arxiv.py` | script writes `<dir>.sha256` | sampled, not fixed |
| Tagged PDF corpus (LO/Edge/typst) | `tools/fetch-tagged-corpus.sh` (generated locally) | based on `ooxml-corpus.sha256` + tool versions | generated files contain timestamps |

Evaluator: `omnidocbench-eval` 1.6.0 (Python package).

## Validation toolchain (development only, not runtime dependencies)

| Tool | Purpose | Version used |
|---|---|---|
| poppler-utils (`pdftotext` / `pdfimages`) | PDF text comparison reference | 26.03.0 (also verified 26.10.0) |
| qpdf | PDF object inspection / page assembly | — |
| docling / docling-parse | Office and PDF reference | 2.158.0 / 7.29.1 |
| MinerU | Heading hierarchy comparison | 2.5.4 |
| onnxruntime | Model numerical reference | see batch records |
| Pillow / tokenizers | Formula preprocessing and vocabulary reference | Pillow 13 / tokenizers 0.23.3 |
| EPUBCheck + JDK | EPUB validation | 5.2.1 / JDK 21 (Corretto) |
| LibreOffice | DOCX/PDF export open/validation | 26.8.3 |

## Conventions

- **File names**: external models must be renamed to the expected names
  (`layout.onnx`, `formula.onnx` + `tokenizer.json`, `rec.onnx`); options accept
  directories only.
- **CLI manifest**: `cmd/owl/models.json` mirrors this page as the data behind
  `owl models download|use|ls|rm`; keep the two in sync when a model changes.
- **SHA-256 is authoritative**: upstream repositories can change; verify the checksum
  before deployment.
- **Licenses**: external model licenses belong to their upstream projects; bundled
  contents are registered in [NOTICE](../NOTICE) and [ATTRIBUTION.md](../ATTRIBUTION.md).
  When adding a new external model, verify the weight license first, then update this
  file and the corresponding option documentation.
