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

## Current focus

- **OCR quality and deployment**: benchmark PP-OCRv6 tiers (tiny/small/medium) on
  quality and latency to settle defaults; broaden multilingual recognition through
  external PP-OCRv5 models; strengthen layout, table and formula integration.
- **PDF rendering fidelity**: improve color management (ICC), rare image and filter
  edge cases, and visual regression coverage beyond the current corpus checks.
- **Input format depth**: close remaining gaps in legacy Office (DOC/XLS/PPT), ODF,
  RTF and OFD — OLE equations (MTEF) on demand, PPT master/placeholder style
  inheritance, ODT master-page pagination, XLS rich-text runs, DOC revision metadata
  and OFD layout details; also EML attachment media.
- **Parsing and extraction quality**: heading hierarchy and reading order, table
  structure recovery (including borderless and note-style tables), caption association
  and text-spacing edge cases.
- **API and contracts toward v1.0**: stabilize the IR schema, document contracts and
  keep the import surface small and idiomatic.

## Later / exploring

- Optional GPU backend validation on supported hardware.
- Deeper benchmark coverage across model tiers, languages and document classes.
- Additional export polish where it improves content fidelity.

## Non-goals

- Vision-language-model (VLM) parsing pipelines.
- Reproducing original application pagination or pixel layout in exports.
- Executing embedded scripts or macros.
- Full LaTeX standard support (owl supports a LaTeX subset aligned with its OMML
  reader/writer).

## How priorities are evaluated

Layered verification: unit/synthetic tests, targeted samples, single-variable
quantitative checks, and full-corpus runs when baselines are refreshed. See
[docs/benchmarks.md](docs/benchmarks.md) for methodology and current numbers.
