<div align="center">
  <img src="docs/assets/lockup-horizontal.png" alt="owl · universal document parsing" width="440">
</div>

# owl

**Pure-Go universal document parsing library.** Parse mainstream document formats into a
unified, tree-shaped intermediate representation (IR), then project or export it to
Markdown, HTML, JSON, DOCX, XLSX, EPUB and PDF — with a built-in pure-Go OCR pipeline for
scanned documents.

[![Go Reference](https://pkg.go.dev/badge/github.com/3th1nk/owl.svg)](https://pkg.go.dev/github.com/3th1nk/owl)
[![Go Version](https://img.shields.io/badge/go-1.27%2B-00ADD8?logo=go)](go.mod)
[![CI](https://github.com/3th1nk/owl/actions/workflows/ci.yml/badge.svg)](https://github.com/3th1nk/owl/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)

English | [简体中文](README.zh-CN.md)

## Why owl

- **Pure Go, single binary**: `CGO_ENABLED=0`, no external binaries, services or network
  calls. Cross-compiles cleanly.
- **One import, every built-in format**: `import "github.com/3th1nk/owl"` and parse PDF,
  Office, OpenDocument, HTML, plain text, e-books, mail, images and more — format
  detection is automatic. The full per-format list lives in
  [Supported formats](#supported-formats) below.
- **Unified IR**: headings, paragraphs, lists, tables (spans, nested tables), formulas,
  pictures, layers (body/furniture/notes) and provenance share one schema across formats.
  Downstream search, chunking and export code is written once.
- **Built-in OCR and models**: embedded PP-OCRv6 small + SLANet-plus weights in the
  optional `ocr` subpackage (pure-Go inference with SIMD CPU acceleration and optional
  pure-Go `mps`/`cuda` backends). Optional layout, formula and multilingual recognition
  models plug in through options.
- **Parse → edit → export closed loop**: Markdown, HTML, MinerU-compatible `content_list`
  JSON, IR JSON, plus deterministic DOCX, XLSX, EPUB 3 and PDF writers, and page-by-page PDF
  rendering.
- **Safe by construction**: `context` cancellation, hard limits on nesting depth,
  decompression size, content-stream operands and archive sizes; no scripts or macros
  executed; no disk writes unless you provide a media store.

## Installation

**npm** (prebuilt binaries; each install downloads only its own platform, ~55-70 MB — the OCR models are embedded in the binary):

```sh
npm install -g @3th1nk/owl   # or run without installing: npx @3th1nk/owl
```

If another `owl` already sits on your PATH (e.g. from `go install`), the global install fails with a bin conflict (EEXIST); use `npx`, or keep only one of them.

Prebuilt archives are also attached to every GitHub Release as
`owl-<tag>-<os>-<arch>.tar.gz` (windows: `.zip`) for linux, macOS and Windows
(amd64; arm64 for linux and macOS), with a `SHA256SUMS` manifest — extract and
put `owl` on your PATH. Otherwise:

```sh
go get github.com/3th1nk/owl
```

Requires Go 1.27 or later. The OCR subpackage depends on gomlx v0.28, which sets
the module's minimum toolchain to Go 1.27. With Go 1.21+ and the default
`GOTOOLCHAIN=auto`, older local toolchains download the required release automatically.

## Quick start

### Parse a document to Markdown or JSON

```go
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/3th1nk/owl"
)

func main() {
	ctx := context.Background()
	f, err := os.Open("report.pdf")
	if err != nil {
		panic(err)
	}
	defer f.Close()

	doc, err := owl.Parse(ctx, owl.NewSource("report.pdf", f))
	if err != nil {
		panic(err)
	}

	// Also available: owl.HTML(doc), owl.Text(doc), owl.ContentList(doc),
	// owl.MarshalJSON(doc) for the full IR.
	fmt.Print(owl.Markdown(doc))
}
```

### OCR for scanned PDFs and images

```go
ctx := context.Background()
eng, err := ocr.New() // loads the embedded PP-OCRv6 small + table weights
if err != nil {
	panic(err)
}
defer eng.Close()

doc, err := owl.Parse(ctx, owl.NewSource("scan.pdf", f), owl.WithOCR(eng))
```

Enable optional layout detection and formula recognition by pointing to downloaded model
directories (see [docs/models.md](docs/models.md)):

```go
eng, err := ocr.New(
	ocr.WithLayoutModelDir("/path/to/layout"),
	ocr.WithFormulaModelDir("/path/to/formula"),
)
if err != nil {
	panic(err)
}
defer eng.Close()

doc, err := owl.Parse(ctx, src,
	owl.WithOCR(eng),
	owl.WithLayout(eng),
	owl.WithFormula(eng),
)
```

Upgrading from v0.1.0: the engine's direct page, image and layout entry points and the `owl.OCR` / `owl.LayoutEngine` interfaces take a `context.Context` first — `ocr.Engine.RecognizeImage(ctx, img)`, `RecognizePage(ctx, w, h, rgb)`, `RecognizeLayout(ctx, w, h, rgb)`, `RecognizeLayoutPage(ctx, w, h, rgb)`, and the interface methods `RecognizePage(ctx, ...)` / `RecognizeLayoutPage(ctx, ...)`. Pass a context (or `context.Background()`) to cancel long inference; the engine stops between pipeline stages, bounded by one in-flight inference.

### Render a PDF page to an image

```go
data, err := os.ReadFile("report.pdf")
if err != nil {
	panic(err)
}
res, err := owl.RenderPage(ctx, data, 1, owl.WithRenderDPI(150))
if err != nil {
	panic(err)
}
// res.Image is *image.RGBA; res.PageW/res.PageH are in pt; res.Rotate in degrees.
// Encode to PNG/JPEG/WebP with the standard library or any encoder you prefer.
```

### Slice a document for lazy loading

Workbooks, slide decks, fixed-layout page documents and EPUB books split naturally into independent units, which keeps big files out of a single payload: `owl.Manifest(doc)` describes the layout (one entry per worksheet, slide, PDF/OFD page or EPUB chapter; other flow documents report exactly one slice) and `owl.SliceJSON(doc, i)` encodes slice i as a standalone IR document — fresh node pool, remapped media, slide and page slices carry their page fact. Each payload marshals with the same schema and round-trips through `owl.UnmarshalJSON`, so a viewer can fetch entries on demand. `owl.StreamSlices(ctx, src, yield, opts...)` produces the same manifest and payloads directly from the streaming backends (worksheet rows, slides, pages, chapters, block streams) without building the whole-document IR, falling back to `Parse` for other formats.

```go
m := owl.Manifest(doc)          // m.Entries: ID / Label / slide Width+Height
for i := range m.Entries {
	data, err := owl.SliceJSON(doc, i) // self-contained IR JSON of entry i
	// serve or store data; m.Entries[i] describes it (fill File/Bytes yourself)
}

// Or stream slices directly:
m, err := owl.StreamSlices(ctx, src, func(entry owl.SliceEntry, doc *owl.Document) error {
	data, err := owl.MarshalJSON(doc) // standalone slice payload
	// serve or store data; fill File/Bytes in the returned manifest
	return err
})
```

The CLI wraps the same API: `owl -format json-slices -o outdir input.xlsx` writes `outdir/manifest.json` plus `slice-<i>.json` files ready to serve over HTTP (streaming-backed where available).

### Concurrency

`Parse`, `RenderPage` and the exporters are package-level functions with no
shared mutable state: concurrent calls on independent documents are safe (and
covered by `-race` tests). A `*Document` is read-only after `Parse` returns --
concurrent exports of the same document are verified under `-race`. The OCR
engine is the one stateful object: construct it once with `ocr.New`, share it
across documents, and call it from multiple goroutines if needed (validated on
the default CPU backend; peak memory grows with the number of in-flight calls,
GPU backends are not validated for concurrent use). Close it when done.

### Export to DOCX, XLSX, EPUB or PDF

```go
var buf bytes.Buffer
if err := owl.DOCX(doc, &buf); err != nil { // content-faithful DOCX
	panic(err)
}

if err := owl.XLSX(doc, &buf); err != nil { // tables as sheets, cell images included
	panic(err)
}

if err := owl.EPUB(doc, &buf); err != nil { // valid EPUB 3 container
	panic(err)
}

if err := owl.PDF(doc, &buf, owl.WithPDFFont("NotoSansSC-Regular.ttf")); err != nil {
	panic(err) // CJK text needs a TrueType font; Latin uses base-14 with zero embedding
}
```

### Command line

```sh
# OCR performance requires the SIMD kernels; without the experiment the CLI
# builds fine but OCR inference runs 1-2 orders of magnitude slower.
GOEXPERIMENT=simd go install github.com/3th1nk/owl/cmd/owl@latest

owl -format md report.pdf > report.md
owl -format content_list -ocr -layout-model-dir ./layout scan.pdf > blocks.json
owl -format docx -o book.docx document.epub

owl models ls                       # available model profiles
owl models download layout-v4 rec-korean   # fetch + SHA-256 verify into ~/.owl/models/
owl models use layout-v4            # register as the default in ~/.owl/config.json
owl upgrade                         # self-update to the latest GitHub release
```

Useful flags: `-format text|md|html|epub|docx|xlsx|pdf|content_list|json|json-slices|jsonl|csv|tsv|info|debug|chunks`,
`-ocr`, `-layout-model-dir`, `-formula-model-dir`, `-ocr-rec-model-dir`,
`-ocr-rec-model-root` (automatic per-page/per-line script routing across language packs),
`-render-dpi`, `-pages`, `-password`, `-entry` (archive entry by ID or path),
`-recurse-depth` (attachment recursion depth), `-media-dir`, `-pdf-font`,
`-pdf-repeat-table-headers` (PDF reflow repeats table header rows on continuation pages; default on),
`-deskew`, `-gfm-tables` (Markdown simple tables as GFM pipe tables), `-region
page:x0,y0,x1,y1` (pt, top-left origin; export only the content intersecting
that page region), `-chunk-budget` and `-chunk-overlap` (retrieval passage
size and trailing overlap for `-format chunks`; heading paths and source
provenance ride on every chunk, tables render as GFM, and `owl.SectionText`
expands a hit to its whole section).
`-format info` reports format, metadata, encryption, counts and attachment
listings (EML/MSG attachments, PDF embedded files and Office embedded documents
with IDs, names, MIME types and stated sizes) without parsing content;
`owl.OpenAttachments` exposes the same listing with `Attachments.Read` /
`Parse` for one selected attachment without extracting the rest. `-format
debug` writes a self-contained HTML debug view (page bitmaps with block,
reading-order and table-grid overlays plus diagnostics).

Model directories and the OCR backend can be set persistently in
`$OWL_HOME/config.json` (default `~/.owl/config.json`, Windows
`%USERPROFILE%\.owl\config.json`); an explicit flag always wins over the config,
and every value taken from the config is reported on stderr. `owl models`
(downloading, registering, listing, removing profiles) is the only command that
writes this file.

## Supported formats

| Input | Formats |
|---|---|
| PDF | Digital text path (encryption R2–R6, xref recovery, fonts/CMaps, tagged structure tree, tables, multi-column reading order) and scanned pages via OCR; page-wise streaming via `StreamPDF` (standalone single-page IR documents); `OpenAttachments` lists and reads PDF embedded files on demand, `WithRecursion` parses them recursively |
| Office (OOXML) | DOCX, XLSX, XLSB (cached formula values), PPTX; password-encrypted OOXML via `-password` / `WithPassword`; incremental streaming via `StreamXLSX` (XLSX/XLSB rows), `StreamPPTX` (single-slide IR documents) and `StreamDOCX` (single-block IR documents); embedded documents under `word/embeddings/`, `xl/embeddings/` and `ppt/embeddings/` via `Inspect`, `OpenAttachments` and `WithRecursion` |
| Office (legacy binary) | DOC, XLS (BIFF5/BIFF8), PPT (slide streaming via `StreamPPT`, DOC block streaming via `StreamDOC`, XLS row streaming via `StreamXLS`); password-protected files via `-password` / `WithPassword` |
| OpenDocument | ODT, ODS, ODP; ODT block streaming via `StreamODT`, ODS row streaming via `StreamODS` |
| Markup / text | HTML (Readability + DOM fallback), Markdown, TXT, CSV, TSV, RTF; `StreamCSV` / `StreamTSV` record streaming |
| E-books / mail | EPUB (chapter streaming via `StreamEPUB`), MHTML, EML, Outlook MSG |
| Archives | ZIP and TAR containers (tar, tar.gz/tgz, tar.bz2; attachments parse recursively with `WithRecursion` / `-recurse-depth`; per-entry access: `Inspect` lists the entries with IDs, `ParseEntry` / `-entry <id|path>` parses one entry (ZIP reads it alone; a compressed tar decompresses up to it), and `OpenArchive` reuses the listing for `Entries` / `ReadEntry` / `Parse`) |
| Chinese OFD | OFD; page-wise streaming via `StreamOFD` |
| Images | JPEG, PNG, GIF, BMP, TIFF, WebP (through OCR) |

| Output | Formats |
|---|---|
| Projection | Markdown (HTML-in-Markdown tables), HTML, plain text, MinerU-compatible `content_list` JSON, IR JSON |
| Documents | DOCX, XLSX, EPUB 3, PDF (layout-preserving or reflow), PDF page rendering (`RenderPage`) |

Detailed capabilities and deliberate boundaries per format:
[docs/formats.md](docs/formats.md).

## Architecture

```
input bytes ─► detect ─► format backend ─► page/element facts ─► structure assembly ─► IR
                                        │                                    │
                                        └─ optional models (OCR / layout /   └─► exports:
                                           table / formula)                      Markdown · HTML · Text
                                                                                 ContentList · IR JSON
                                                                                 DOCX · XLSX · EPUB · PDF · RenderPage
```

The root package holds the entire public API; format implementations live under
`internal/`, including `internal/pdf/{syntax,font,interpret,assemble,raster}`,
`internal/ocr/*` and per-format readers. The `ocr` subpackage is the only public optional
subpackage and the only place with heavier dependencies (pure-Go ONNX inference through
gomlx). See [docs/architecture.md](docs/architecture.md) for the full design.

## Models and resources

The default OCR/table models are embedded in the binary and need no setup. Layout
detection (PP-DocLayoutV4 recommended for scanned pages; V2/V3 also supported via
manifests), formula recognition (PP-FormulaNet_plus-M) and multilingual
PP-OCRv5 recognition models are downloaded separately with recorded SHA-256 checksums.
`owl models download <profile>` fetches them into `~/.owl/models/` with checksum
verification. See [docs/models.md](docs/models.md) for sources, expected file names and loading
options.

## Benchmarks

| Area | Result |
|---|---|
| PDF text path (pdf.js corpus, 1134 files) | 98.3% crash-free; trigram coverage 94.3% / similarity 84.2% vs poppler on 417 shared-text files |
| Heading hierarchy (arXiv, 150 papers) | 76.4% coverage with 98.8% exact-level agreement |
| OOXML parsing (POI test-data, 582 files) | 93.6% parsed successfully (all failures are corrupt ZIPs) |
| OmniDocBench v1.6 (1651 pages, content_list, PP-DocLayoutV4) | text Edit 0.0720 · reading order 0.1771 · table TEDS 0.7529 (structure 0.8427) · formula CDM 34.89 |
| OmniDocBench v1.6 with the optional formula model | formula CDM 90.15 · text Edit 0.0691 · reading order 0.1694 · Overall 85.5 |
| PDF rendering (pdf.js corpus) | 1109/1112 openable files rendered, 0 failures |

Methodology, per-corpus details and reproduction commands:
[docs/benchmarks.md](docs/benchmarks.md).

## Status and boundaries

owl is **pre-1.0**: v0.x releases are previews, and the public API and the IR schema (`SchemaVersion`) may change between releases, with no migration guide before v1.0. See [docs/formats.md](docs/formats.md#deliberate-boundaries) for the current boundaries, including OCR language coverage, optional model requirements, legacy Office gaps and PDF export/rendering approximations.

## Documentation

- [Architecture](docs/architecture.md)
- [IR schema reference](docs/ir-schema.md)
- [Roadmap](ROADMAP.md)
- [Supported formats and boundaries](docs/formats.md)
- [External models and resources](docs/models.md)
- [Benchmarks and validation](docs/benchmarks.md)
- [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)
- API reference: <https://pkg.go.dev/github.com/3th1nk/owl>

## License

Licensed under the **Apache License 2.0** ([LICENSE](LICENSE)). Third-party code, data
and model provenance are recorded in [NOTICE](NOTICE) and
[ATTRIBUTION.md](ATTRIBUTION.md).
