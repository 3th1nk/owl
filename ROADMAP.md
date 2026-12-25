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

- **OCR quality and deployment**: broaden multilingual recognition through external PP-OCRv5 models; strengthen layout, table and formula integration. Keep the external layout-model directory contract current with upstream PP-DocLayout generations: describe the per-model contract (input side, class set, per-class thresholds, output schema) next to the weights instead of hardcoding the current generation's, so newer models (including quadrilateral boxes and richer reading-order outputs) can be adopted as directory options without code changes. (Page-level confidence routing shipped 2026-12-25: pages whose text-layer decode is demonstrably broken route to the OCR pipeline with whole-page replacement gated on recognition coverage; vector-only broken layers stay native, measured net-negative, and the layout model itself is not confidence-gated -- digital-page routing measured +5pt heading coverage, so it runs on all digital pages when injected. PP-OCRv6 tier defaults settled 2026-12-25: measured tiny/small/medium on OmniDocBench -- medium is dominated, tiny trades a small quality regression for ~0.5x latency, the small tier stays the default; see models.md.)
- **PDF rendering fidelity**: improve color management (ICC), rare image and filter edge cases, and visual regression coverage beyond the current corpus checks. (Separation/DeviceN fill colors now apply the tint transform into the alternate space — shipped 2026-12-25 after corpus pages rendered their body text white-on-white; ICC and remaining color edges stay open. Adaptive rendering resolution for very small pages was investigated and shelved 2026-12-25: no failing corpus sample exists — native-image small pages carry their own pixels and det already upsamples min-side 64 — and mainstream pipelines render at a fixed DPI.)
- **Input format depth**: close remaining gaps in legacy Office (DOC/XLS/PPT), ODF,
  RTF and OFD — OLE equations (MTEF) on demand, PPT master/placeholder style
  inheritance, ODT master-page pagination, XLS rich-text runs, DOC revision metadata
  and OFD layout details; also EML attachment media.
- **Parsing and extraction quality**: heading hierarchy and reading order, table structure recovery (including borderless and note-style tables), caption association and text-spacing edge cases. (Selective per-line OCR fallback for unreliable text-layer Unicode mappings shipped 2026-12-24: decode-layer evidence marks spans, and confident recognition replaces them; rescue coverage is bounded by the injected recognition models. Extending the fallback to replacement-character lines whose mappings "validly" map to U+FFFD was investigated and rejected on evidence 2026-12-25: on synthetic scan text layers whose pixels do not correspond to the layer, confident recognition replaces correct text with wrong text (olmOCR-Bench -0.014); such files need a decode-layer fix, not OCR replacement. Structure-tree reading order was investigated and rejected on evidence 2026-12-25: real-world trees order content differently from any sane reading and following them regresses agreement with mainstream extraction, so geometric order stays.)
- **API and contracts toward v1.0**: stabilize the IR schema, document contracts and
  keep the import surface small and idiomatic.

## Later / exploring

- Cross-page table and paragraph merging across page boundaries (newer upstream layout models expose page geometry and reading order that make this tractable).
- Adaptive pagination for long images and very tall pages, splitting tall tables at row boundaries before OCR.
- Agent-facing CLI integration surfaces (machine-readable output modes; an MCP server as a possible later step).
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

Layered verification: unit/synthetic tests, targeted samples, single-variable quantitative checks, and full-corpus runs when baselines are refreshed. Vendor-published benchmark tables are treated as claims until reproduced locally (each major parser now ships its own benchmark). See [docs/benchmarks.md](docs/benchmarks.md) for methodology and current numbers.
