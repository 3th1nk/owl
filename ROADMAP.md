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

## Proposed milestones

The first two milestones prioritize a common workflow for Go applications and
CLI users. A caller should be able to tell what was extracted, split it into
useful passages and trace each passage back to the source. The order reflects
dependencies. Work on parsing quality can continue throughout.

### 1. Make incomplete extraction visible

- Report skipped content, recovery attempts, OCR use and partial failures with
  machine-readable reason codes and locations. Distinguish a blank page from
  a scan that needs OCR. Start with observable events before considering scores.
- Add an offline PDF debug view showing block boundaries, reading order, table
  cells, captions and warnings over the rendered page. Support extraction by
  page region using the same coordinates.
- Offer lightweight inspection of format, metadata, encryption, attachments and
  page, sheet or slide counts where available without full parsing or OCR.
- Complement whole-document `json` and `content_list` with JSONL so large
  exports can be consumed one record at a time. Reuse the line framing from
  the `owl-table` evaluation sink. Add CSV/TSV for individual tables.
- Document why Markdown embeds all tables as HTML, including simple tables.
  Evaluate opt-in GFM only where it preserves table semantics.

**Acceptance check.** On a mixed PDF with a blank page, a scan and a damaged
page, verify the extracted text and each page's reported outcome with OCR both
enabled and disabled. Check that diagnostics stay separate from exported content.

### 2. Make passages traceable to the source

Before implementation, compare API alternatives
for chunking and source mapping. Record the smallest public surface that
supports both workflows and the trade-offs behind that choice.

- Build retrieval chunks from the [IR](docs/ir-schema.md). Keep sheet and slide
  slices for lazy loading. Respect section boundaries, carry heading paths and
  keep captions with their figures or tables. Support character budgets and
  caller-supplied token counting.
- Split oversized tables at row boundaries and repeat headers. Define how to
  report a single row that exceeds the budget. Preserve original node references
  and distinguish repeated context from source content.
- Map Markdown output ranges and chunks to all contributing source locations.
  Use page rectangles, sheet ranges, document anchors, DOM paths or line ranges
  where available. Document offset units and gaps in backend coverage.

**Acceptance check.** Trace a paragraph spanning two PDF pages to both regions,
an exported spreadsheet value to its cell and a split table row to its original
header. Verify that removing repeated context reconstructs the source rows in
order without omissions or duplicates.

### 3. Improve complex document extraction

- Prioritize heading recall and reading order around columns, figures and
  captions. Adjudicate disagreements between extractors against annotated pages.
- Evaluate borderless tables, multi-level headers and cross-page continuations
  separately for digital and scanned inputs. Check cell text and header
  associations alongside structural similarity.
- Extract explicit form fields and checkbox states first. Evaluate inferred
  key-value pairs separately on labeled forms.
- Measure orientation correction and deskewing independently. For the existing
  optional formula profile, analyze inline and display errors, CPU latency and
  peak memory alongside formula accuracy.

**Candidate targets.** On the [published heading corpora](docs/benchmarks.md),
raise arXiv heading coverage without a layout model from 76.4% to at least 85%
while retaining at least 98% exact-level agreement (baseline 98.8%). Aim for
tagged-PDF heading F1 of 85 or higher from 71.7. These targets are unvalidated.
(2026-12-30 first batch on a fresh arXiv sample: coverage 87.6% / exact-level
agreement 99.3% — both arXiv targets met on that sample; tagged F1 80.4 from
75.3 on the re-rendered corpus, 85 still open. See the refreshed rows in
benchmarks.md.)

### 4. Handle document collections and large inputs

- Extend attachment listing to opt-in recursive extraction for email, PDF and
  embedded Office documents. Preserve parent paths and share depth, file-count,
  expanded-byte and time limits across the entire task. Prioritize MSG and ZIP
  when expanding container support.
- Explore incremental page, sheet and row processing with cancellation, progress
  and bounded batch concurrency. Document how much lookahead cross-page merges
  need and which results require the whole document.
- Export extracted tables to XLSX with headers, spans and source references.
  Preserve ambiguous numbers and identifiers as text. (Shipped 2026-12-30 as a
  data-layer projection: one sheet per table, cell text verbatim as inline
  strings, span merges, wrapText for multi-line cells, deterministic bytes —
  source references stay in the IR, and numbers are never coerced. Ruled-PDF
  cell media places images back into their cells via the new `Cell.Media`
  attribution. Numeric typing, styling and nested-table serialization stay
  out, matching the CSV caliber.)

**Acceptance check.** Test nested attachments against shared limits, including
early cancellation. Measure peak memory and time to first output on Linux as
input size grows. Compare incremental content with full-document extraction.

### 5. Stabilize integrations for v1.0

- Publish compatibility expectations for IR JSON, CLI output, diagnostics and
  exit codes. Verify them with fixtures from earlier releases.
- Provide examples for filtering the IR, exporting sections and preparing
  retrieval data. Evaluate Python, Node.js and agent integrations through the
  CLI before expanding the Go API. Keep embeddings, indexing and model-driven
  summarization in consuming applications.

## Current focus

- **OCR quality and deployment**: broaden multilingual recognition through external PP-OCRv5 models; strengthen layout, table and formula integration. Region crops on the OCR path shipped 2026-12-30: layout-detected image/chart/seal regions on scanned pages and image input are cropped into media files and picture nodes, so photos, signatures and seals embedded in scans or screenshots become extractable files. Keep the external layout-model directory contract current with upstream PP-DocLayout generations: describe the per-model contract (input side, class set, per-class thresholds, output schema) next to the weights instead of hardcoding the current generation's, so newer models (including quadrilateral boxes and richer reading-order outputs) can be adopted as directory options without code changes.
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
