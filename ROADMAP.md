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

- **OCR quality and deployment**: broaden multilingual recognition through external PP-OCRv5 models; strengthen layout, table and formula integration. Keep the external layout-model directory contract current with upstream PP-DocLayout generations: describe the per-model contract (input side, class set, per-class thresholds, output schema) next to the weights instead of hardcoding the current generation's, so newer models (including quadrilateral boxes and richer reading-order outputs) can be adopted as directory options without code changes. (Page-level confidence routing shipped 2026-12-25: pages whose text-layer decode is demonstrably broken route to the OCR pipeline with whole-page replacement gated on recognition coverage; vector-only broken layers stay native, measured net-negative, and the layout model itself is not confidence-gated -- digital-page routing measured +5pt heading coverage, so it runs on all digital pages when injected. PP-OCRv6 tier defaults settled 2026-12-25: measured tiny/small/medium on OmniDocBench -- medium is dominated, tiny trades a small quality regression for ~0.5x latency, the small tier stays the default; see models.md. Formula integration shipped 2026-12-29: PP-FormulaNet_plus-M as an external directory option behind the `formula` profile, measured on the CDM caliber the official leaderboards use -- full-corpus formula CDM 90.15 against 34.89 for the default configuration without a formula model, ahead of the vendor-published Marker 85.24 and MinerU-Pipeline 83.07 (cross-environment caveat retained). Model delivery is manifest-driven since 2026-12-28: `owl models download/use/ls/rm` with checksum verification covers the 13 PP-OCRv5 multilingual rec models plus layout V2/V3/V4 and formula profiles, writing each layout profile's contract file next to the weights.)
- **PDF rendering fidelity**: rare image and filter edge cases, and visual regression coverage beyond the current corpus checks. (Calibrated color management shipped 2026-12-27: CalGray/CalRGB/Lab dictionaries and ICCBased matrix/TRC profiles convert through Bradford-adapted sRGB, landing with a render A/B harness (`cmd/owlrast` render/census/compare) and a corpus color-feature census; the calrgb/calgray swatch pages went from mean per-channel delta 34–42 against poppler to 0.9–2.4. Remaining color edges: ICC profiles outside the matrix/TRC subset keep the component-count fallback and DeviceCMYK keeps the basic formula. Separation/DeviceN tint transform shipped 2026-12-25 after corpus pages rendered their body text white-on-white. A pre-existing concurrency bug was found and fixed in the same batch: the shared fallback-font singletons raced across concurrent renders, garbling glyphs and panicking nondeterministically. Adaptive rendering resolution for very small pages was investigated and shelved 2026-12-25: no failing corpus sample exists — native-image small pages carry their own pixels and det already upsamples min-side 64 — and mainstream pipelines render at a fixed DPI.)
- **Input format depth**: close remaining gaps in legacy Office (DOC/XLS/PPT), ODF, RTF and OFD — OLE equations (MTEF) on demand, ODT master-page pagination and OFD layout details; EML attachment media and DOC tracked-change metadata shipped 2026-12-27, encrypted OOXML packages (agile and standard encryption) and legacy-XLS rich-text runs shipped 2026-12-28, and PPTX placeholder inheritance (geometry and text formatting through layout/master) shipped 2026-12-29.
- **Parsing and extraction quality**: heading hierarchy and reading order, table structure recovery (including borderless and note-style tables), caption association and text-spacing edge cases. (Selective per-line OCR fallback for unreliable text-layer Unicode mappings shipped 2026-12-24: decode-layer evidence marks spans, and confident recognition replaces them; rescue coverage is bounded by the injected recognition models. Extending the fallback to replacement-character lines whose mappings "validly" map to U+FFFD was investigated and rejected on evidence 2026-12-25: on synthetic scan text layers whose pixels do not correspond to the layer, confident recognition replaces correct text with wrong text (olmOCR-Bench -0.014); such files need a decode-layer fix, not OCR replacement. Structure-tree reading order was investigated and rejected on evidence 2026-12-25: real-world trees order content differently from any sane reading and following them regresses agreement with mainstream extraction, so geometric order stays. Block assembly was rewritten to mirror poppler's glyph-level block growth with Breuel topological reading order and table-row detection (2026-12-27: net +21 points across the four OmniParseBench suites, large pages about twice as fast), and a conservative document-level cross-page merge shipped 2026-12-28.)
- **API and contracts toward v1.0**: stabilize the IR schema, document contracts and keep the import surface small and idiomatic. (Recent steps 2026-12-29: repeated cell styles interned into a document-level styles dictionary and per-sheet/slide slice payloads added behind a public API, both contracts documented in ir-schema.md.)

## Later / exploring

- Cross-page table and paragraph merging across page boundaries. (A conservative document-level merge shipped 2026-12-28: adjacent same-type nodes only, strictly guarded paragraph continuation and continuation-table header dedup; wider merging strategies stay exploratory.)
- Adaptive pagination for long images and very tall pages, splitting tall tables at row boundaries before OCR.
- Agent-facing CLI integration surfaces. (Machine-readable output modes — `json`/`content_list`, documented exit codes — and the `owl models` profile management with persistent `~/.owl` config and flag > config precedence shipped 2026-12-28; an MCP server remains a possible later step.)
- Optional GPU backend validation on supported hardware. (The pure-Go CUDA harness is built and its CPU-side numerics verified; validation waits for access to a suitable NVIDIA machine -- an earlier V100 (sm_70) tested unusable, beyond the harness's PTX coverage.)
- Deeper benchmark coverage across model tiers, languages and document classes.
- Additional export polish where it improves content fidelity. (Tagged PDF export -- an IR-to-PDF 1.7 structure tree with standard roles and marked-content IDs -- shipped 2026-12-28; one reflow page per deck slide for PPTX/ODP/PPT shipped 2026-12-29.)

## Non-goals

- Vision-language-model (VLM) parsing pipelines.
- Reproducing original application pagination or pixel layout in exports.
- Executing embedded scripts or macros.
- Full LaTeX standard support (owl supports a LaTeX subset aligned with its OMML
  reader/writer).

## How priorities are evaluated

Layered verification: unit/synthetic tests, targeted samples, single-variable quantitative checks, and full-corpus runs when baselines are refreshed. Vendor-published benchmark tables are treated as claims until reproduced locally (each major parser now ships its own benchmark). See [docs/benchmarks.md](docs/benchmarks.md) for methodology and current numbers. Cross-row comparisons must stay within a single aggregation caliber -- table TEDS is published as the per-table mean, the leaderboard convention (page-level means run systematically higher).
