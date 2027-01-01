# Roadmap

owl is pre-1.0: the IR contract may still change while the API stabilizes. This
document describes direction, not commitments or dates. Current capabilities,
known boundaries and evaluation methodology live in
[docs/formats.md](docs/formats.md) and [docs/benchmarks.md](docs/benchmarks.md).

## Guiding principles

- Pure Go, single module, `CGO_ENABLED=0`; no embedded binaries, no script execution,
  no disk writes during parsing.
- One unified IR across formats, with layers and provenance preserved.
- Parsing and export, not an Office layout engine.
- Competitor-informed, spec-backed behavior; measured results over claims.
- Minimal public API: the root package plus the optional `ocr` subpackage.

## Progress through December 2026

The first roadmap covered five areas. See [formats](docs/formats.md),
[IR contracts](docs/ir-schema.md) and [RAG examples](docs/rag.md) for usage.

| Area | Delivered | Remaining work |
|---|---|---|
| Reliability | Diagnostics, inspection, offline PDF debug view, region extraction, JSONL, CSV/TSV and optional GFM, context cancellation across backends, Linux performance baselines | Exercise combinations across backends |
| Retrieval | Heading-aware chunks, configurable counting, overlap, repeated table headers, oversized markers and block-level Markdown source maps, offline retrieval evaluation | Measure retrieval and citation accuracy |
| Document quality | Heading improvements, digital table evaluation, header recognition, cross-page checks, OCR region crops and the OCR degradation/DPI sample matrix | Improve precision, complex layouts and forms |
| Collections | MSG, ZIP and TAR input, opt-in attachment recursion, inspection and on-demand attachment/archive access, streaming API family for Office/PDF/OFD/EPUB, XLSX export with merged cells and images | Batch execution, public API review |
| Integrations | CLI distribution (npm and release archives), retrieval examples and structural evaluation | Compatibility fixtures and public API review |

## Next milestones

Start with shared correctness checks. Performance, extraction and retrieval
experiments can then proceed independently. These priorities favor validating
existing workflows before expanding the public API.

### A. Validate the IR across workflows

- Build a test-only validator for node identity, reachability, acyclic trees,
  reciprocal links, media indexes, cell spans and source locations. Run it on
  parsed, sliced and JSON round-tripped documents.
- Check actual content across workflows. Trace a quoted PDF passage through
  Markdown and chunking, compare spreadsheet cells after slicing and verify
  image placement in XLSX exported from a PDF table.
- Exercise cancellation and shared resource limits across document collections.
  Check mixed PDFs with and without OCR, including blank, scanned and damaged
  pages. Keep diagnostics separate from content exports.

### B. Measure performance and scale on Linux

- Establish reproducible baselines for digital and scanned PDFs, large Office
  files, archives and concurrent batches. Measure elapsed and CPU time, peak
  RSS, allocations, GC cycles, time to first result, throughput and cancellation
  latency. Separate OCR model startup from reuse. (First Linux baseline
  published 2026-12-31 via `tools/perf-bench`, see docs/benchmarks.md; it
  surfaced two cancellation defects — XLSX ignored context entirely, DOCX
  aborted with coarse granularity — fixed the same day with measured after
  numbers in docs/benchmarks.md.)
- Use memory profiles to prioritize incremental XLSX row or PDF page processing.
  JSONL supports sequential consumption while parsing still reads the input in
  full. Compare incremental output with whole-document results and document
  lookahead for cross-page merges. (Incremental XLSX row streaming shipped
  2026-12-31: `StreamXLSX(ctx, src, yield, opts...)`; output equality with the
  IR projection verified on fixtures; 100k-row × 5-cell workbook measured
  ~297 MB / 0.72 s full parse vs ~60 MB / 0.42 s stream on an Apple M4
  development machine; 1M-row × 5-cell workbook streams 5M cells in ~506 MB /
  4.24 s beyond the IR path's 4M-cell sheet cap. PDF page streaming shipped
  2026-12-31: `StreamPDF(ctx, src, yield, opts...)` yields standalone
  single-page IR documents with one-page lookahead for cross-page
  paragraph/table continuation and structure-tree segment merges; per-page
  output matches Parse's page projection on fixtures and `testdata/pdf`;
  1000-page synthetic text PDF measured on an Apple M4 development machine:
  77.3 MB / 170.7 ms full parse vs 44.4 MB / 174.2 ms stream with first page at
  2.7 ms; document-global evidence from later pages can differ. Streaming
  zip-part reader shipped the same day (`ooxml.Package.OpenPart` bounded
  reader; worksheet XML no longer buffered decompressed): 1M-row × 5-cell
  StreamXLSX peak RSS 506 → 91 MB at 4.24 → 4.64 s on the M4 development
  machine. More formats followed: `StreamPPTX` yields standalone single-slide
  IR documents matching Parse's slide subtrees, `StreamOFD` yields
  single-page IR documents, `StreamEPUB` yields single-chapter IR documents,
  `StreamPPT` yields legacy PPT single-slide IR documents, `StreamCSV` /
  `StreamTSV` yield record events, and `StreamXLSX` now also streams XLSB
  dense rows. Page-level slice manifests shipped the same day: `Manifest` /
  `Slice` report `slices: "pages"` for PDF/OFD with per-page entries and
  standalone page documents. The remaining streaming gaps closed the same
  day: `StreamDOCX` / `StreamODT` yield standalone single-block IR documents
  (ODT also streams content.xml and reads its styles from a head pass),
  `StreamODS` / `StreamXLS` yield worksheet row events, `StreamDOC` yields
  legacy DOC block documents with the internal paragraph scan streamed, and
  `StreamSlices` (CLI `json-slices`) generates slice payloads directly from
  the streaming backends without building the whole-document IR, falling back
  to Parse for formats without a streaming backend. Chapter-level slices
  shipped alongside: EPUB chapters are grouped in `GroupChapter` nodes and
  `Manifest` / `Slice` report `slices: "chapters"` with per-chapter entries
  (the book title node rides slice 0). Streamed sheet slices were completed
  the same day: empty and hidden worksheets, comments, hyperlink markers and
  table-part metadata survive the row stream, and zero-chapter EPUB slices
  fall back to one flow slice.)
- Evaluate bounded batch concurrency and progress reporting under load, including a worker-per-core process pattern for OCR batch throughput where single-document parsing is single-threaded; publish throughput scaling with core count.
- Evaluate overlapping table-structure recognition with text recognition inside a page and bounded concurrent page windows where memory allows, measuring real CPU speedup and peak RSS before adopting.

### C. Improve extraction quality

- On the [heading benchmarks](docs/benchmarks.md), the new arXiv sample met
  both targets at 87.6% coverage and 99.3% exact-level agreement. The original
  sample differs. On the same 113 re-rendered tagged PDFs, F1 rose from 80.4
  to 81.0 with 87.7% recall and 75.3% precision. Target F1 of 85 by improving
  precision while monitoring recall.
- Publish a digital PDF table baseline separate from scans. Cover ruled,
  borderless, multi-level, illustrated and continued tables. Measure detection,
  content and structure TEDS, header accuracy, cell assignment, spans and
  continuation accuracy, plus error-type breakdowns (dropped rows that shift
  the grid, column misassignment, invented values). Verify exported XLSX
  values and image associations. (First digital-side baseline published
  2026-12-31 via `tools/table-digital` and docs/benchmarks.md: 104 POI DOCX
  tables, 80 content tables, 98.8% content detection, TEDS full 0.8684 /
  structure 0.8958; structure-tree segments merge across pages and infer
  first-row headers. Remaining: multi-level header alignment, cell
  assignment, spans, continuation accuracy and extra-table precision.)
- Adjudicate reading order around columns, captions and figures on annotated pages. Evaluate orientation and deskew separately. Compare inline and display formula errors, CPU latency and peak memory across model profiles.
- Evaluate PP-FormulaNet Plus-M Lite as the lighter formula profile (Apache-2.0; ONNX `graphs.zip` + `weights.data` ≈ 202 MB against the current 591 MB single ONNX, Torch ≈ 170 MB; identical 384×384 preprocessing and byte-identical tokenizer vocabulary verified 2027-01-01). It is not a drop-in single-ONNX swap: Lite ships a split encoder + draft-verification decoder with a 25,600→50,000 `original_ids` remap, external-data weights, a KV-cache decode loop and stop heuristics. A 12-crop OmniDocBench sample run through onnxruntime CPU on an Apple M4 (2027-01-01, batch 1) produced byte-identical outputs to the current Plus-M in all 12; mean latency 0.41 s against 0.81 s (~2.0×), with draft verification cutting decoder steps 2035→756 (~2.7 tokens/step, k=2), while Lite without draft (0.80 s) matched the full model — the speed gain comes from the draft loop, not only weight size. Port the draft commit loop (not greedy-only), add external-data loading (`ParseFile`/`ExternalDataReader`) and per-input layout control in `infer` (Lite decoder's rank-4 KV-cache inputs must not get the NHWC→NCHW image transpose), then run a same-corpus formula CDM, latency and peak-RSS comparison against the current PP-FormulaNet_plus-M before switching the default profile.
- Strengthen table structure and recovery using MinerU 4.5 Basic as the capability reference (OmniDocBench 1.6 Overall 93.07 against owl's 85.5 with the full formula model): route between ruled-geometry and model-structure paths using ruling lines, row shading and text positions; recover missed tables, rejoin sections split across pages or columns and pull detached rows back into the table; add wired/wireless table classification before structure recognition; on the OCR path prefer visible PDF text for table cells where the text layer is trustworthy.
- Strengthen layout and reading-order evidence: require visible-text and position checks before merging split page-header fragments into headings; detect footnotes misclassified as body text (including same-column continuation lines) while preserving reading order; OCR-check missed paragraphs and subheadings on scans without duplicating overlapping column text; suppress duplicate text where adjacent paragraphs or columns overlap.
- Extend OCR text reporting beyond coverage and edit distance: report insertion/duplication separately from deletion and break results down by document class (receipts, invoices, financial tables, shipping documents, forms, tax forms, handwriting, rotated pages). High coverage can hide repeated output, and aggregate means hide class-specific failures.
- Classify reading-order failures beyond Edit distance: report column interleaving, reversal count and purity so multi-column regressions are attributable rather than folded into a mean.
- Evaluate page-level triage and fallback diagnostics: score hidden text-layer health (untrusted or garbled layers), image-area share, clarity and skew, and compare selective line fallback with full-page OCR on damaged hidden text layers; keep routing diagnostics separate from content exports and distinguish no-layout-region pages from no-table pages so batch runs do not report a false success.
- Evaluate OCR render DPI and preprocessing per document class (default 200 vs 300 DPI; higher resolution can improve double-column order or table cells while degrading dense two-column pages; test adaptive thresholding, denoise, background normalization, inverted-text retry and document unwarping for curved phone photos on measured samples) and record the settings with every OCR benchmark row. (First 4-page arXiv single-variable sample published 2026-12-31 via `tools/ocr-degrade`: 300 DPI clean CER 0.131 vs 0.200 at 200 DPI, token F1 0.906 vs 0.901; skew 2°/5° CER 0.328/0.376; 90/180/270 rotations keep token F1 ~0.90 but scramble reading order, CER ~0.79; blur/noise/low-contrast/uneven-light/invert/watermark stay within CER 0.171–0.201 at 200 and 0.125–0.136 at 300 DPI. A larger stratified degradation matrix — curved warps, camera reflection, per-document classes — remains pending.)
- Build a single-variable OCR degradation sample set (rotation/skew, blur, noise, contrast and reflection, uneven lighting, curved pages, semi-transparent tiled text/logo and sparse corner watermark overlays) and report text and reading-order results per degradation.
- Record watermark handling decisions in diagnostics: reason (transparency, rotated tiling, placement flood), page, bbox and object placement count for collapsed or kept image placements, so digital-PDF watermark filters are auditable and do not silently drop content.
- Strengthen OCR geometry correction using MinerU 4.5 as the capability reference (whole-page 0/90/180/270 orientation, perspective/keystone flattening, small-angle skew, foldout split, local re-crops for small text and formulas, mixed-orientation page-number re-check; current owl has only opt-in ±5° `WithDeskew`, per-line 180° classification, image EXIF/PDF `/Rotate` and table-crop 90° trials, while whole-page 90/180/270 rotations scramble reading order per docs/benchmarks.md): evaluate input rectification sequencing on measured samples with no-op safeguards (skip flatten on flat text screenshots, skip sub-0.5-degree skew, skip orientation after successful flatten, never upscale) so correction does not regress already-clean scans; flatten perspective with corner detection and area/edge-fit guards; split wide multi-panel foldouts left-to-right when at least three panels are detected while preserving full-page reading order; re-crop low-confidence or small-font text and formula regions from the original image after rectification; re-check rotated page numbers or upright text against the original scan on mixed-orientation pages; map rectified geometry back to original-page coordinates and record the applied transform in diagnostics. Extend `tools/ocr-degrade` with perspective, foldout, mixed-orientation and camera-photo samples before selecting defaults.
- Strengthen stamp and seal interference handling (MinerU 4.5.3 reference): detect seals inside or crossing table edges as separate regions and emit the original crop plus recognized seal text separately, test color-based red-ink fading before table recognition so seal text does not enter cells, and guard cross-page table merging against overlapping seals so a seal does not split a continuation table.
- Evaluate per-line script detection and model routing on mixed Chinese/English pages across the external PP-OCRv5 language packs (Korean, EastSlavic, Cyrillic, Arabic with logical-order bidi conversion, Thai, Greek, Devanagari, Tamil, Telugu, Latin, English) and gate the line orientation classifier per script where the PP-LCNet textline orientation model misclassifies upright Korean/Thai/Devanagari lines (PaddleOCR#18531); report orientation and script diagnostics separately from deskew, so multi-language packs and orientation routing do not depend on a page-level guess.
- Measure OCR geometry accuracy at line and block level (bounding-box match rate) separately from text accuracy; expose the already-computed line confidence and evaluate word-level boxes and confidence on `OCRLine` (including CTC alignment output for character or word geometry) for downstream verification, highlighting and redaction, where `OCRLine.Poly` currently provides no word geometry.
- Evaluate confidence-gated OCR retry and filtering on low-confidence lines (alternate DPI, preprocessing or model/language route) and document the score as a per-engine relative confidence rather than a calibrated probability.
- Keep preprocessing and postprocessing parity fixtures against PaddleOCR/PaddleX reference outputs (crop resampling, interpolation and whitespace handling) in addition to end-to-end scores; the same model weights can shift CER through preprocessing alone.
- Evaluate optional independently loaded external model stages on targeted samples: staged layout deformation correction for region crops from PP-DocLayoutV4's unused roll/shear/perspective outputs (gate on quadrant confidence, prefer lossless 90-degree rotation, share a page homography only above measured residual deformation, otherwise keep the crop), seal polygon unwrapping for seal text, and wired/wireless table classification before structure recognition; preserve source-image coordinate mapping across every stage.
- Start with explicit PDF form fields and checkbox states. Evaluate inferred key-value pairs separately on labeled forms, covering label-right, prefix-split, regex/pattern, multi-line and region-constrained rules plus multi-record section grouping as fixture axes.

### D. Measure retrieval and conversion quality

- Extend structural checks in `tools/rag-eval` with an offline retrieval
  experiment. Compare fixed-size, recursive, heading-based and structure-aware
  chunking with identical source content, queries and retrieval settings.
  Keep embeddings and indexing in evaluation tools or consuming applications.
  (Offline BM25 retrieval baseline published 2026-12-31 in docs/benchmarks.md:
  150-paper arXiv sample, 200 auto-generated queries; structure-aware leads
  Recall@10 and ties table completeness, recursive leads MRR/Recall@5, fixed
  trails with the only split answers. No finer-grained source-map API change
  justified yet.)
- Report Recall@5 and @10, MRR, nDCG, citation accuracy, split answers and
  table-answer completeness. Verify that repeated context can be removed
  without losing source rows. Use the results to decide whether finer-grained
  source maps justify new API surface.
- Check content fidelity after export and reparse. Track text, table structure,
  ambiguous identifiers and media separately. XLSX currently writes cell text
  verbatim and retains source references in the IR.

### E. Extend conversion and attachment support

- Evaluate searchable PDF export for scans using the original page image and
  an invisible text layer. Verify visual fidelity, selection geometry, search
  and copy order on rotated and multilingual pages.
- Extend opt-in recursive parsing to PDF embedded files and Office packages.
  Preserve source paths and apply shared task budgets. (PDF embedded files
  shipped 2026-12-31: `/Names/EmbeddedFiles` surface as notes-layer attachment
  nodes and parse recursively through the shared attachment hook; the same
  discovery code backs `OpenAttachments` / `Attachments.List` / `Read` /
  `Parse` for on-demand EML, MSG and PDF attachment access. Office embedded
  packages shipped 2027-01-01: OOXML parts under `word|xl|ppt/embeddings/`
  (nested packages and OLE compound objects, whose `\x01Ole10Native` or
  `Package` payload is unwrapped) and ODF `Object N/` text/spreadsheet/
  presentation subdocuments use the same `Inspect` listing, on-demand
  `OpenAttachments` / `Attachments.Read` / `Parse` and `WithRecursion`
  notes-node + attachment-group folding model, budgets and diagnostics.)
- Build on ZIP inspection to list central-directory entries and parse a
  selected entry by archive-scoped ID without decompressing unrelated files.
  Preserve duplicate names and empty directories. Check cancellation and
  resource limits, and test selection beyond the text listing cap. (ZIP
  per-entry access shipped 2026-12-31: `Inspect` reports the full central
  directory with IDs, `ParseEntry` / CLI `-entry` parse one entry without
  touching the others. Reusable archive view shipped the same day:
  `OpenArchive(ctx, src)` parses the central directory once and exposes
  `Entries()`, `ReadEntry(ctx, id)` and `Parse(ctx, id, opts...)` with the same
  IDs, 256 MiB per-entry cap and a 512 MiB cumulative decompressed budget per
  Archive, safe for concurrent use; justified by directory-reparse cost on
  small entries — 1000 entries: 122 µs / 368 KB per central parse vs 0.6 µs
  cached entry read; see docs/benchmarks.md.)
- Explore chart data, revision views, Markdown front matter and self-contained
  HTML where representative documents demonstrate a need.

### F. Prepare for v1.0

- Review exported symbols and document compatibility for IR JSON, CLI output,
  diagnostics and exit codes. Test fixtures from earlier releases.
- Document OCR model lifetime, reuse and concurrency. Publish Linux resource
  baselines and end-to-end examples for major formats, including IR filtering
  and section export.
- Evaluate Python, Node.js and agent workflows through the CLI before adding
  bindings. Keep the root package and optional OCR package small.

## Current focus

- **OCR quality and deployment**: broaden multilingual recognition through external PP-OCRv5 models; strengthen layout, table and formula integration. Region crops on the OCR path shipped 2026-12-30: layout-detected image/chart/seal regions on scanned pages and image input are cropped into media files and picture nodes, so photos, signatures and seals embedded in scans or screenshots become extractable files. Keep the external layout-model directory contract current with upstream PP-DocLayout generations: describe the per-model contract (input side, class set, per-class thresholds, output schema) next to the weights instead of hardcoding the current generation's, so newer models (including quadrilateral boxes, richer reading-order relations and page deformation outputs such as PP-DocLayoutV4's roll/shear/keystone parameters) can be adopted as directory options without code changes. The OCRia comparison rows added to docs/benchmarks.md on 2026-12-30 set the next candidates here: automatic script routing across the external PP-OCRv5 recognition models shipped 2026-12-31 (`ocr.WithRecModelRoot` / `-ocr-rec-model-root`: per-page script-fit majority with per-line overrides and raw/flipped per-line orientation selection that neutralizes the upstream PP-OCRv5 textline orientation bug), targeting the multilingual half of the measured gap; feeding native text and geometry features into the layout and table path (the LayoutNet-style joint reconstruction that the leaderboard ablation credits with most of the gain) targets multi-column reading order, where owl's glyph geometry so far only drives block assembly and reading order. Both stay external-model-directory work; the OCRia weights themselves remain out (modified OpenRAIL-M, not in the allowlist).
- **OCR geometry, table and layout**: strengthen real-world robustness after the MinerU 4.5 comparison — input rectification (whole-page orientation, perspective, skew, foldout split, local re-crops), table structure and recovery (ruling lines + row shading + text positions, wired/wireless routing, stamp red-ink fading), layout evidence (heading fragment merge, footnotes, missed paragraphs/subheadings, duplicate suppression) and the PP-FormulaNet Plus-M Lite profile; measure each on the corresponding `tools/ocr-degrade` and OmniDocBench samples before changing defaults.
- **PDF rendering fidelity**: rare image and filter edge cases, and visual regression coverage beyond the current corpus checks.
- **Input format depth**: close remaining gaps in legacy Office (DOC/XLS/PPT), ODF, RTF and OFD — OLE equations (MTEF) on demand, DOCX numbering format restoration (the largest measured depth gap: docling covers 52.0% on the Numbering.docx comparison) and OMML formula reading, PPTX charts and SmartArt, XLSX cell font styles and independent table parts. ODT master-page pagination and OFD layout details shipped 2026-12-27/28.
- **Parsing and extraction quality**: heading hierarchy and reading order, table structure recovery (including borderless and note-style tables), caption association and text-spacing edge cases.
- **API and contracts toward v1.0**: stabilize the IR schema, document contracts and keep the import surface small and idiomatic.

## Later / exploring

- Cross-page table and paragraph merging across page boundaries. (A conservative document-level merge has shipped; wider merging strategies stay exploratory.)
- Adaptive pagination for long images and very tall pages, splitting tall tables at row boundaries before OCR while preserving full-page reading order and original coordinate mapping.
- Agent-facing CLI integration surfaces. (An MCP server remains a possible later step.)
- Optional GPU backend validation on supported hardware. (The pure-Go CUDA harness is built and CPU-side verified; validation waits for access to a suitable NVIDIA machine.)
- Deeper benchmark coverage across model tiers, languages and document classes.
- Group-level provenance for figures, tables, charts and code blocks with attached captions and footnotes, keeping body-only bounds for crops distinct from the full group box.
- Evaluate WebP crop encoding (lossless vs lossy) for export size and encoding time with fidelity checks on thin lines and color edges.
- Evaluate WPS Office (.wps/.et/.dps), single-file Apple iWork (Pages/Numbers/Keynote) and LaTeX source (.tex/.latex, no TeX execution or external includes) as input formats where representative documents justify the backend.
- Evaluate optional, non-destructive raster watermark detection for scanned pages and photos as an external-model stage: report a has-watermark flag and connected-component regions with bbox/centroid, return the original image when no watermark is found, and keep any pixel cleanup opt-in rather than default; do not adopt generative inpainting without measured gains and clear weight licensing.
- Optional field-level lexicon and character constraints as opt-in OCR decoding features: character whitelist/blacklist applied at CTC decoding time (mask disallowed classes before argmax, which also resolves look-alikes such as O/0 and l/1), plus user words/patterns as post-processing; evaluate per document class with dictionaries off by default where codes, identifiers and numbers regress.
- Additional export polish where it improves content fidelity.

## Non-goals

- Vision-language-model (VLM) parsing pipelines.
- Reproducing original application pagination or pixel layout in exports.
- Executing embedded scripts or macros.
- Full LaTeX standard support (owl supports a LaTeX subset aligned with its OMML
  reader/writer).

## How priorities are evaluated

Layered verification: unit/synthetic tests, targeted samples, single-variable quantitative checks, and full-corpus runs when baselines are refreshed. Vendor-published benchmark tables are treated as claims until reproduced locally (each major parser now ships its own benchmark). See [docs/benchmarks.md](docs/benchmarks.md) for methodology and current numbers. Cross-row comparisons must stay within a single aggregation caliber -- table TEDS is published as the per-table mean, the leaderboard convention (page-level means run systematically higher). Cross-engine comparisons fix equivalent prompts, output modes and price tiers; when every engine shows the same error spike, check the reference data's reading order before attributing it to the parsers. External CPU OCR reference rows (tiny models, alternate runtimes) are reproduced on the same corpus and scorer and stay reference-only when weights or code fall outside the license allowlist; vendor claims are never copied into published baselines.
