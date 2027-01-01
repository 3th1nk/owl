# Architecture

owl is a pure-Go document parsing and export library. It turns mainstream document
formats into one tree-shaped intermediate representation (IR), and projects or writes
that IR to Markdown, HTML, DOCX, EPUB, PDF and other formats. Everything runs in-process
with `CGO_ENABLED=0`: no external binaries, no network calls, no service dependencies.

## Design principles

1. **Facts and semantics are separated.** Low-level engines report what is on the page
   (characters, boxes, fonts, paths, images, cells) without deciding whether something
   is a heading or body text; structure assembly applies rules or optional models on top.
2. **The IR is the center; exports are projections.** Markdown/HTML/text are lossy views
   of the same IR. The same IR drives search, chunking, editing and re-export.
3. **Optional recognition capabilities are interfaces.** OCR, layout detection, table
   structure and formula recognition are defined as interfaces in the root package and
   implemented by the optional `ocr` subpackage. The core library never binds to a
   specific model or runtime.
4. **Enhancements fail soft.** Optional models or parsing edge cases degrade to the
   rule-based result instead of losing content.
5. **Minimal public surface.** All public API lives in the root package, except the
   `ocr` subpackage (the only heavy dependency). Implementations live under `internal/`.

## Processing pipeline

```
input bytes ──► format detection (magic bytes, extension fallback)
                   │
                   ├─► format backend ──► page/element facts ──► structure assembly ──► IR
                   │                                                                  │
                   │                                        optional models (OCR,       │
                   │                                        layout, table, formula) ───┘
                   │
                   └─► exports: Markdown · HTML · Text · ContentList JSON · IR JSON
                                DOCX · XLSX · EPUB · PDF · page rendering (image.RGBA)
```

### Format detection

`internal/detect` identifies formats by magic bytes first (PDF, ZIP-based OOXML/ODF/EPUB, tar,
RTF, OLE2/CFB, images, HTML), falling back to file extensions and content heuristics.
Unrecognized text input falls back to plain text; unknown binary input returns an error.

### PDF engine

`internal/pdf` is split by responsibility:

| Package | Responsibility |
|---|---|
| `syntax` | Object layer: lexer/parser, xref tables and streams, xref recovery, filters (Flate, LZW, RunLength, CCITT, JBIG2, JPX passthrough), standard security handler (R2–R6), outlines and tagged-PDF structure trees |
| `font` | Standard-14 metrics and encodings, predefined CMaps, embedded Type 1 / CFF / TrueType / OpenType / Type 3 fonts, ToUnicode, glyph names, text width calculation |
| `interpret` | Content stream interpreter: text and path operators, Form XObjects, marked content (`/ActualText`), image placement, annotations |
| `assemble` | Page facts to structure: line joining, heading/list classification, column recursion, ruled and wireless tables, tagged structure tree, reading order |
| `raster` | OCR-level page rasterizer: path fill/stroke/clip, images and inline images, Form XObjects with transparency groups (isolated/knockout), shading (types 1–7), tiling/gradient patterns, blend modes, soft masks, annotations and appearance streams, embedded and fallback fonts, `/Rotate` and `/CropBox` |

Digital PDFs go through the text path (`syntax → font → interpret → assemble`).
Scanned pages with a single full-page image are analyzed directly in native pixels;
mixed or multi-image pages are rasterized with `raster` and passed to OCR.

### OCR and model inference

The public `ocr` subpackage implements pure-Go inference without `cgo`:

- `internal/ocr/infer` loads ONNX models via onnx-gomlx and compiles per-shape
  executors on the selected `compute` backend (model conversion, operator
  coverage and graph fusion are upstream's onnx-gomlx; SIMD CPU kernels come
  from the `gobackend` backend, enabled by `GOEXPERIMENT=simd`).
- `internal/ocr/pipeline` implements PP-OCRv6 detection, text-line orientation
  classification and recognition, plus SLANet-plus table structure recognition.
- Optional models are loaded from local directories: PP-DocLayoutV2 layout detection,
  PP-FormulaNet_plus-M formula recognition and PP-OCRv5 multilingual recognition models.
  See [models.md](models.md) for file names, checksums and loading options.

The default smart small-tier weights (det/rec/cls/table + dictionary) are embedded in
`ocr/weights` so the library works zero-config. Optional accelerated backends are pure
Go as well (`mps` on macOS, `cuda` on Linux/Windows). Results do not depend on the
backend: CPU and accelerator paths share the same graph semantics.

### Office and other format backends

| Package | Responsibility |
|---|---|
| `internal/ooxml` | OPC containers, relationships, XML helpers; DOCX, XLSX and PPTX readers (styles, numbering, revisions, tables, charts, SmartArt, comments/footnotes, images) |
| `internal/html` | Readability-style main-content extraction plus DOM fallback |
| `internal/rtf` | RTF reader: styles, lists, tables (nested), images, fields/links, Office Math and object results |
| `internal/cfb`, `internal/doc`, `internal/xls`, `internal/ppt` | Legacy binary Office: OLE2 compound files, Word 97–2003, Excel BIFF5/BIFF8, PowerPoint 97–2003 |
| `internal/officeart` | Shared OfficeArt records and BLIP/BSE image decoding for legacy Office |
| `internal/mathml` | Presentation MathML to LaTeX conversion used by ODF and HTML inputs |
| `internal/xycut` | XYCut++ reading-order sorting for OFD layout |
| `internal/detect` | Magic/extension format detection |

Each backend produces the same IR. Format-specific details that have no cross-format
representation are stored under namespaced `Node.Attrs` keys.

## IR overview

`Document` holds the source metadata, the detected format, a node pool (`Nodes`), page
facts (`Pages`), media metadata (`Media`) and per-format extensions (`Ext`).

A `Node` carries:

- `Type` (`Label`): `title`, `section_header`, `text`, `list_item`, `table`, `picture`,
  `code`, `formula`, `group`, `unknown`.
- `Layer`: `body`, `furniture` (headers/footers/page numbers), `background`, `invisible`
  (hidden text), `notes` (comments, speaker notes).
- `Text`, `Level` (headings), `Children`/`Parent` tree links, `Links`, `Style`
  (font, size, emphasis, alignment, etc.), `Prov` (page/bbox/source traceability) and
  namespaced `Attrs`.
- `Table` (`TableData` with row/column spans, header flags, nested tables, styles,
  formulas, comments) and `Media` references (bytes stay outside the IR).

The JSON encoding is versioned by `SchemaVersion` and is round-trippable with
`MarshalJSON`/`UnmarshalJSON`.

## Export layer

Projections (in-memory, string/JSON):

| Function | Output |
|---|---|
| `Markdown(doc)` | Markdown with HTML tables (spans/nested tables preserved) and MathML-friendly formulas |
| `HTML(doc)` | Semantic HTML document |
| `Text(doc)` | Plain text |
| `ContentList(doc)` | MinerU-compatible block-level JSON (`type` + `bbox`) |
| `MarshalJSON(doc)` | Full IR JSON |

Writers (`func(Document, io.Writer, ...Option) error`):

| Function | Output |
|---|---|
| `DOCX` | OPC container with styles, numbering, tables (spans, header rows, nested), images, formulas as OMML |
| `EPUB` | Valid EPUB 3 container with navigation, styles and embedded media |
| `PDF` | Either layout-preserving placement when geometry is present, or automatic reflow pagination; Latin text uses base-14 fonts, CJK embeds a subset of the supplied TrueType font |

Outputs are deterministic: identical input and options produce identical bytes.

`RenderPage(ctx, pdfBytes, page, opts...)` rasterizes a PDF page independently of
`Parse` and returns an `image.RGBA` plus page dimensions and rotation; image encoding is
left to the caller. Rendering is OCR-level fidelity: content completeness is prioritized
over color-managed exactness (ICCBased color spaces are approximated by component count).

## Safety and resource limits

- No `cgo`, no external processes, no network access, no script or macro execution.
- Parsing never writes to disk by default; media extraction requires an explicit
  `ResourceStore` or `WithMediaDir`.
- `Parse` accepts a `context.Context` and checks cancellation inside backend loops.
- Hard limits cover document nesting depth, stream decompression size, content-stream
  operand counts, OOXML entry/part sizes and XLSX output size.
- Package parts and archive entries are capped at 256 MiB each and 512 MiB per package or archive (OOXML, ODF, EPUB, ZIP, TAR), and one pass over a compressed tar (indexing, reading an entry, listing) is capped at 8 GiB of decompressed bytes; a read that exceeds a cap fails with an error matching `errors.Is(err, owl.ErrSizeCap)` from `Parse`, the `Stream*` functions and `Archive` reads, and PDF embedded-file budget rejections match `owl.ErrAttachmentLimit`.
- The parser and PDF/filter paths are fuzzed in CI.

## Package layout

```
owl/
├── *.go                    Root package: IR, Parse, backends, options, exports, RenderPage
├── ocr/                    Optional public subpackage: pure-Go OCR / layout / table / formula engines
│   └── weights/            Embedded PP-OCRv6 small + SLANet-plus weights
├── internal/               Implementation packages (not importable by users)
│   ├── pdf/{syntax,font,interpret,assemble,raster}
│   ├── ocr/{infer,geom,imops,pipeline}
│   ├── ooxml/{docx,pptx,xlsx}
│   ├── cfb, doc, xls, ppt, officeart, rtf, html, mathml, xycut, detect, archive
├── cmd/owl                 CLI parser/exporter
├── cmd/owlcmp, owl-table, owlbench   Development/benchmark tools
├── tools/                  Corpus/model fetch and evaluation scripts
├── testdata/               Small in-repo regression fixtures
└── docs/                   User-facing documentation (this file, formats, models, benchmarks)
```

`internal/archive` is the format-neutral container layer behind the generic archive API (`Inspect` entries, `ParseEntry`, `OpenArchive`): a `Container` lists entries by ordinal ID, reads one entry under caller-supplied limits and walks the container in one pass; `zip.go` and `tar.go` implement it, so another container format (7z, for example) is one more file plus a sniff case. Root files are named by family: `backend_<format>[_<topic>].go` holds the parse backends, `stream_<format>.go` the incremental streaming backends and `export_<format>.go` the exporters; cross-cutting surfaces are named by concept (`archive.go` with `backend_zip.go` / `backend_tar.go`, `attachment*.go`, `slice*.go`), and each test file mirrors its source file.
