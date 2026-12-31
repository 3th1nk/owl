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
| Reliability | Diagnostics, inspection, offline PDF debug view, region extraction, JSONL, CSV/TSV and optional GFM | Exercise combinations across backends |
| Retrieval | Heading-aware chunks, configurable counting, overlap, repeated table headers, oversized markers and block-level Markdown source maps | Measure retrieval and citation accuracy |
| Document quality | Heading improvements, digital table evaluation, header recognition, cross-page checks and OCR region crops | Improve precision, complex layouts and forms |
| Collections | MSG and ZIP input, opt-in attachment recursion, XLSX export with merged cells and images | Incremental processing, batch execution and more attachment sources |
| Integrations | CLI distribution, retrieval examples and structural evaluation | Compatibility fixtures and public API review |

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
  JSONL supports sequential consumption while parsing still reads the input
  in full. Compare incremental output with whole-document results and document
  lookahead for cross-page merges.
- Evaluate bounded batch concurrency and progress reporting under load.

### C. Improve extraction quality

- On the [heading benchmarks](docs/benchmarks.md), the new arXiv sample met
  both targets at 87.6% coverage and 99.3% exact-level agreement. The original
  sample differs. On the same 113 re-rendered tagged PDFs, F1 rose from 80.4
  to 81.0 with 87.7% recall and 75.3% precision. Target F1 of 85 by improving
  precision while monitoring recall.
- Publish a digital PDF table baseline separate from scans. Cover ruled,
  borderless, multi-level, illustrated and continued tables. Measure detection,
  content and structure TEDS, header accuracy, cell assignment, spans and
  continuation accuracy. Verify exported XLSX values and image associations.
- Adjudicate reading order around columns, captions and figures on annotated
  pages. Evaluate orientation and deskew separately. Compare inline and
  display formula errors, CPU latency and peak memory across model profiles.
- Start with explicit PDF form fields and checkbox states. Evaluate inferred
  key-value pairs separately on labeled forms.

### D. Measure retrieval and conversion quality

- Extend structural checks in `tools/rag-eval` with an offline retrieval
  experiment. Compare fixed-size, recursive, heading-based and structure-aware
  chunking with identical source content, queries and retrieval settings.
  Keep embeddings and indexing in evaluation tools or consuming applications.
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
  Preserve source paths and apply shared task budgets.
- Build on ZIP inspection to list central-directory entries and parse a
  selected entry by archive-scoped ID without decompressing unrelated files.
  Preserve duplicate names and empty directories. Check cancellation and
  resource limits, and test selection beyond the text listing cap. (ZIP
  per-entry access shipped 2026-12-31: `Inspect` reports the full central
  directory with IDs, `ParseEntry` / CLI `-entry` parse one entry without
  touching the others.)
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

- **OCR quality and deployment**: broaden multilingual recognition through external PP-OCRv5 models; strengthen layout, table and formula integration. Region crops on the OCR path shipped 2026-12-30: layout-detected image/chart/seal regions on scanned pages and image input are cropped into media files and picture nodes, so photos, signatures and seals embedded in scans or screenshots become extractable files. Keep the external layout-model directory contract current with upstream PP-DocLayout generations: describe the per-model contract (input side, class set, per-class thresholds, output schema) next to the weights instead of hardcoding the current generation's, so newer models (including quadrilateral boxes and richer reading-order outputs) can be adopted as directory options without code changes. The OCRia comparison rows added to docs/benchmarks.md on 2026-12-30 set the next candidates here: automatic script routing across the external PP-OCRv5 recognition models (per-page majority choice with per-line overrides, replacing today's manual model-directory selection) targets the largest measured gaps (multilingual, newspapers, rotation); feeding native text and geometry features into the layout and table path (the LayoutNet-style joint reconstruction that the leaderboard ablation credits with most of the gain) targets multi-column reading order, where owl's glyph geometry so far only drives block assembly and reading order. Both stay external-model-directory work; the OCRia weights themselves remain out (modified OpenRAIL-M, not in the allowlist).
- **PDF rendering fidelity**: rare image and filter edge cases, and visual regression coverage beyond the current corpus checks.
- **Input format depth**: close remaining gaps in legacy Office (DOC/XLS/PPT), ODF, RTF and OFD — OLE equations (MTEF) on demand, DOCX numbering format restoration (the largest measured depth gap: docling covers 52.0% on the Numbering.docx comparison) and OMML formula reading, PPTX charts and SmartArt, XLSX cell font styles and independent table parts. ODT master-page pagination and OFD layout details shipped 2026-12-27/28.
- **Parsing and extraction quality**: heading hierarchy and reading order, table structure recovery (including borderless and note-style tables), caption association and text-spacing edge cases.
- **API and contracts toward v1.0**: stabilize the IR schema, document contracts and keep the import surface small and idiomatic.

## Later / exploring

- Cross-page table and paragraph merging across page boundaries. (A conservative document-level merge has shipped; wider merging strategies stay exploratory.)
- Adaptive pagination for long images and very tall pages, splitting tall tables at row boundaries before OCR.
- Agent-facing CLI integration surfaces. (An MCP server remains a possible later step.)
- Optional GPU backend validation on supported hardware. (The pure-Go CUDA harness is built and CPU-side verified; validation waits for access to a suitable NVIDIA machine.)
- Deeper benchmark coverage across model tiers, languages and document classes.
- Additional export polish where it improves content fidelity.

## Non-goals

- Vision-language-model (VLM) parsing pipelines.
- Reproducing original application pagination or pixel layout in exports.
- Executing embedded scripts or macros.
- Full LaTeX standard support (owl supports a LaTeX subset aligned with its OMML
  reader/writer).

## How priorities are evaluated

Layered verification: unit/synthetic tests, targeted samples, single-variable quantitative checks, and full-corpus runs when baselines are refreshed. Vendor-published benchmark tables are treated as claims until reproduced locally (each major parser now ships its own benchmark). See [docs/benchmarks.md](docs/benchmarks.md) for methodology and current numbers. Cross-row comparisons must stay within a single aggregation caliber -- table TEDS is published as the per-table mean, the leaderboard convention (page-level means run systematically higher).
