# Supported Formats

owl detects the input format from content (magic bytes first, extension fallback) and
returns a unified IR regardless of the source format. This page lists what each backend
extracts, what is exported, and where the deliberate boundaries are.

## Input formats

### PDF

| Capability | Details |
|---|---|
| Digital text extraction | Object layer with xref/xref-stream parsing and recovery; Flate/LZW/RunLength/CCITT/JBIG2/JPX filters; standard encryption R2–R6 |
| Fonts and encodings | Base-14 (AFM metrics and encodings), predefined CMaps, embedded TrueType/OpenType/CFF/Type 1/Type 3, ToUnicode, Symbol/ZapfDingbats |
| Unreliable text layers | With `WithOCR(engine)`, lines decoded without positive mapping evidence (ToUnicode/Ordering misses, identity CID passthrough) are re-recognized from the rendered page, one crop per line; the original text is kept unless the recognition is confident (per-character score gate), so decorations the models cannot read stay untouched. Pages whose text-layer decode is broken at page scale (most show segments decode to nothing, or replacement characters dominate) take the same OCR pipeline as scanned pages, replacing that page's text; replacement requires real raster content and recognition covering at least half the page's native text volume, so unsure recognition keeps the native assembly |
| Structure | Two-stage word segmentation, RTL bidi (visual/logical mode selectable), multi-column reading order, tagged-PDF structure tree (headings, lists, tables, cross-page continuations, `/ActualText`, `/Alt`), bookmarks for heading levels; paragraphs split across a page boundary and continued tables merge into single nodes |
| Tables | Ruled tables with merged cells and header detection, wireless/stream-aligned tables |
| Annotations and media | Annotation text; optional image extraction (`WithPDFMedia` + store) with caption association |
| Outlook MSG | Subject/sender/recipients/submit time as root attrs, subject as a title node; body in whichever encoding the message carries (plain text, HTML, or decompressed compressed-RTF per [MS-OXRTFCP]); attachments as media plus notes-layer nodes (`msg.part=attachment`) |
| ZIP archives | Entry listing (capped at 200 entries, `zip.part=entry`); unreadable/empty entries skipped. `Inspect` reports the full central directory as `entries` — archive-scoped ordinal IDs, decoded names, stated sizes, directory/encrypted flags (duplicate names and explicit directories preserved; no payload is decompressed, so corrupt unrelated entries do not affect the listing or another entry's read); `ParseEntry(ctx, src, id)` parses one entry into a standalone document via the normal format dispatch, and the CLI selects with `-entry <id|path>` (IDs stay valid past the 200-entry listing cap; ambiguous paths report their IDs). `OpenArchive(ctx, src)` returns a reusable archive view for sequential previews: the central directory is parsed once and shared by `Entries()`, `ReadEntry(ctx, id)` (raw decompressed bytes, e.g. for original-file preview) and `Parse(ctx, id, opts...)` (matching ParseEntry output); same archive-scoped IDs, 256 MiB per-entry cap, 512 MiB cumulative decompressed budget per Archive, safe for concurrent use, archive bytes retained for the Archive's lifetime. Encrypted entries are rejected. Legacy non-UTF-8 names decode in order: Unicode Path extra field (0x7075), UTF-8 flag, valid UTF-8 bytes, GB18030, CP437 |
| Attachment recursion | `WithRecursion(depth)` / `-recurse-depth N` (opt-in, default off): container attachments (EML/MSG/ZIP/MHTML) whose detected format has a backend are parsed recursively and folded into the parent IR under `attachment` group subtrees (label = parent path chain, every merged node carries an `attachment:<path>` anchor); sibling attachments each get the full depth budget, and task-wide caps apply: 200 parsed attachments, 256 MiB cumulative expanded bytes, shared context/time budget; over-budget or failed attachments degrade back to media with a diagnostic (`container.limit_exceeded` / `container.attachment_failed`) |
| Scanned pages | With `WithOCR(engine)`: single full-page images use native pixels; mixed/multi-image pages are rasterized at 200 DPI by default (`WithRenderDPI`) and then OCR'd. Optional layout, formula and multilingual models are described in [models.md](models.md). With a layout model and media export on (`WithPDFMedia` + store), detected `image`/`chart`/`seal` regions crop out of the page pixels into picture nodes (`image.part=crop`, page-unit provenance) — photos, signatures and seals embedded in scans or screenshots become extractable files; slivers and whole-page regions are skipped. Image-format input supports the same cropping |
| Page selection | `WithPages("1,3-5")`: only selected pages are parsed, original page numbers are preserved |
| Page streaming | `StreamPDF(ctx, src, yield, opts...)` yields one standalone single-page IR document per selected page (`PDFPage{Number, Width, Height, Document}`) in document order without building the whole-document IR; options behave as in Parse (page selection, OCR/layout/formula, media store, password). One-page lookahead applies cross-page paragraph/table continuation merges and structure-tree table segment merges matching Parse's adjacent-page rules; document-global evidence that appears on later pages (a title size band introduced later, a running header whose second occurrence is more than one page away, structure-tree table segments spanning three or more pages) can differ from Parse's whole-document result. Each page document carries its own page-size fact and media list; setup diagnostics (e.g. xref recovery) attach to the first page. Input bytes are still read in full |
| Page rendering | `RenderPage(ctx, data, page, opts...)` returns an `*image.RGBA`; rendering is OCR-level fidelity (see [architecture.md](architecture.md)) |

### Office formats

Password-protected files decrypt with `WithPassword` / `-password`. OOXML packages wrapped in an encrypted compound container (MS-OFFCRYPTO) support agile encryption (Office 2010 and later, SHA-2/SHA-1 with AES-CBC) and ECMA-376 standard encryption with the AES variants; the RC4 and extensible schemes return an error. Legacy binary formats decrypt RC4 CryptoAPI streams in DOC and PPT and all XLS FilePass schemes (XOR obfuscation, RC4, RC4 CryptoAPI); DOC XOR obfuscation (fObfuscation) and Word 6/95 encryption return an error. A missing or wrong password fails with `ErrPasswordRequired` in every case.

| Format | Extracted content |
|---|---|
| DOCX | Headings (style + outline level), numbering definitions and list items, accepted view of tracked changes, content controls (SDT), tables with `gridBefore`/`vMerge` and nested tables, images (inline/floating), footnotes/endnotes, comments, hyperlinks, OMML formulas converted to LaTeX, character styles (bold/italic/underline/strike/superscript/subscript). `StreamDOCX(ctx, src, yield, opts...)` walks `word/document.xml` token by token and yields one standalone single-block IR document per body block (`DOCXBlock{Number, Document}`; consecutive list items share one GroupList document; trailing header/footer/comment/footnote nodes follow body), with per-block media lists; DOCX and password-encrypted OOXML only, input bytes still read in full |
| DOC (97–2003) | Word binary format via CFB: paragraph/character styles (UPX/CHPX: bold, italic, hidden, deleted revisions skipped), tables and nested tables, headers/footers, footnotes/endnotes, lists, fields and hyperlinks, inline and floating images (with anchor bounding boxes), tracked-change spans (author/date in the notes layer, deleted text recovered there). `StreamDOC(ctx, src, yield, opts...)` streams the paragraph scan and yields standalone single-block IR documents (`DOCBlock{Number, Document}`; consecutive list items share one GroupList document, followed by header/footer/footnote/revision nodes); Word 97-2003 and Word 6/95, password-protected files via `WithPassword`, input bytes still read in full |
| XLSX | Sheets, shared strings, number formats (date/percentage/currency), cell fonts and alignment, rich-text formatting runs (`xlsx.rich_runs`), formulas and cached values, merged cells, hyperlinks, comments, independent table parts (`tableParts`), styles. `StreamXLSX(ctx, src, yield, opts...)` streams worksheet rows for XLSX and XLSB without building the IR: each row yields its worksheet row number and `[]Cell` matching Parse's TableData projection (values, styles, formulas, links, rich runs, merged spans, leading/table-part headers; rows are not padded with trailing empty cells to the sheet-wide column count; XML and binary sheets are supported, including password-encrypted OOXML). XML sheets yield non-empty rows; XLSB yields its dense row grid including empty gap rows to match Parse's binary projection and caps the dense grid area at 64M cells per sheet. The worksheet part is streamed (a marker scan plus the row pass; sheets with merges/table parts/hyperlinks add a metadata token pass) instead of being buffered decompressed. Input bytes are still read in full; the saved memory is the row/cell grid, IR and decompressed part buffer. Comments and standalone table metadata remain available through Parse |
| XLSB (BIFF12) | Sheets, shared strings, cached formula values, number formats, cell fonts, rich-text formatting runs (`xlsx.rich_runs`), merged cells, hyperlinks, comments, and structured table parts |
| PPTX | Slide order, group shapes (recursive, child-space mapping), text styles and bullet levels, tables, charts (data tables), SmartArt, images, speaker notes, hyperlinks, slide canvas geometry as page facts (`p:sldSz`), shape bounding boxes as node provenance (`a:xfrm`). `StreamPPTX(ctx, src, yield, opts...)` opens the package once and yields standalone single-slide IR documents (`PPTXSlide{Number, Width, Height, Document}`; one GroupSlide root child matching Parse's slide subtree; shared notesSlide dedupe state kept across slides); PPTX and password-encrypted OOXML only, input bytes still read in full |
| XLS (BIFF5/BIFF8) | Sheets, shared strings, cell number formats via the XLSX formatter, fonts/styles, rich-text formatting runs (`xls.rich_runs`), merged cells, hyperlinks, comments, charts, images/text boxes/check boxes. `StreamXLS(ctx, src, yield, opts...)` streams worksheet rows one sheet at a time without building the grid: each row yields `XLSRow{Sheet, Row, Cells}` matching Parse's cell projection (values, styles, alignment, links, comments, rich runs, merged spans, leading-header heuristic; trailing empty cells trimmed; empty rows and chart/image sheets emit no rows); XLS only, password-protected files via `WithPassword`, input bytes still read in full |
| PPT (97–2003) | Slide order, text styles and list levels, placeholders, speaker notes, hyperlinks, tables, images, embedded charts (with preview image). `StreamPPT(ctx, src, yield, opts...)` yields one standalone single-slide IR document per slide (`PPTSlide{Number, Document}`); PPT only, password-protected files via `WithPassword`, input bytes still read in full |

### Markup and e-book formats

| Format | Extracted content |
|---|---|
| HTML | Readability-style main-content extraction with original-DOM fallback, headings, lists, tables (spans/nested), links, images (including `srcset`/`picture` fallback), footnotes/endnotes semantics |
| Markdown | CommonMark with GFM tables and strikethrough, headings, lists, code blocks, images, links |
| RTF | Styles and headings, lists (including fallback numbering without `\listtext`), tables and nested tables, images (`\pict`: PNG/JPEG/EMF/WMF/BMP), fields and hyperlinks, document metadata, Office Math (`\mmath` → OMML → LaTeX), `\object` cached results |
| MHTML | Multipart archive: `start` part selection, base URL/image resolution (`cid:`, Content-Location), delegated to the HTML backend |
| EML | RFC 2047 header decoding, subject as title, HTML preferred with plain-text fallback, inline images referenced by `cid:` resolved from their MIME part; attachments (attachment disposition and attached RFC822 messages) register as media with notes-layer entries |
| EPUB | Container/OPF manifest and spine order, hidden spine items skipped, navigation, images, footnotes/endnotes, SVG spine extraction; each readable spine chapter is a `GroupChapter` root child (label = spine idref, falling back to path) so `Manifest` / `Slice` report chapter slices. `StreamEPUB(ctx, src, yield, opts...)` yields one standalone single-chapter IR document per readable spine chapter (`EPUBChapter{Number, ID, Path, Document}`; content wrapped in a GroupChapter matching Parse's chapter subtree); the first chapter carries the book title node and every chapter root carries `epub.title`; EPUB only, input bytes still read in full |
| ODF (ODT/ODS/ODP) | Headings, lists, tables with spans and merged cells, rich text/paragraph styles, images, footnotes, master-page headers/footers, hidden sheets/pages filtering, MathML formulas converted to LaTeX, annotations, chart data tables, master-page print geometry as page facts (ODP: per slide; ODT: explicit `odf.page_break` breaks). `StreamODT(ctx, src, yield, opts...)` streams `content.xml` token by token and yields standalone single-block IR documents per top-level `office:text` block plus master-page furniture and notes (`ODTBlock{Number, Document}`; each block carries the document page-size fact when declared); ODT only, input bytes still read in full. `StreamODS(ctx, src, yield, opts...)` streams worksheet rows (`ODSRow{Sheet, Row, Cells}`) matching Parse's TableData projection (repeated rows capped at 1024, covered-cell placeholders, spans, styles, links, leading-header heuristic, hidden tables skipped; rows are not padded to the sheet-wide width), ODS only; charts and embedded images remain available through Parse |
| OFD | TextCode-level text placement (glyph-origin boxes, DeltaX widths, font name, size and bold/italic flags as node style), multi-line TextObjects split per TextCode, image objects with resource resolution, vector line segments recovered into ruled tables, XYCut++ reading order. `StreamOFD(ctx, src, yield, opts...)` yields one standalone single-page IR document per readable page (`OFDPage{Number, Width, Height, Document}`); OFD only, input bytes still read in full |
| TXT / CSV / TSV | Plain text and delimited tables; `StreamCSV` / `StreamTSV` yield `CSVRow{Row, Cells}` records one at a time (`encoding/csv` parsing rules as Parse; rows are not padded to the table-wide width and the first row is not marked as a header; empty input returns ErrEmptySource); input bytes still read in full |

### Images

JPEG (EXIF orientation), PNG, GIF, BMP, TIFF (multi-frame, orientation) and WebP are
parsed through the OCR pipeline. With `WithLayout`, regions are routed and ordered by
the layout model; tables and formulas are recognized when their options are configured.

## Output formats

| Export | Notes |
|---|---|
| `Markdown(doc)` | Headings, lists, tables as HTML-in-Markdown (spans and nested tables preserved), formulas, images; `<br/>` for line breaks inside cells. `WithGFMTables` opts plain tables (no spans/nested tables) into GFM pipe tables; complex tables keep HTML |
| `MarkdownMapped(doc)` | The same Markdown projection plus per-block source mapping: byte-offset spans in output order, each carrying its IR node and provenance (`md[span.Start:span.End]` renders the block; `span.Prov` gives the originating locations — a paragraph merged across two PDF pages carries both page rectangles). Byte offsets are Go string indices |
| `HTML(doc)` | Semantic HTML document, `<thead>`/`<th>` table semantics, MathML formulas |
| `Text(doc)` | Plain-text projection |
| `ContentList(doc)` | MinerU-compatible block-level JSON (`type` + `bbox`, captions, image paths) |
| `JSONL(doc, w)` | The ContentList projection as newline-delimited JSON, one block per line, for streaming consumers |
| `Tables(doc)` / `CSVTable` / `TSVTable` | Tables in document order; CSV with RFC 4180 quoting, TSV with tab/newline folding; cell text kept verbatim, span-covered grid slots become empty cells |
| `MarshalJSON(doc)` / `UnmarshalJSON` | Full IR JSON, round-trippable |
| `DOCX(doc, w)` | Content-faithful DOCX: styles, numbering, tables (spans/header rows/nested), inline images, formulas as native OMML, page breaks |
| `XLSX(doc, w)` | Tables as one sheet each: cell text verbatim as inline strings, span merges, wrapText for multi-line cells, no other styling; images anchored to their cells (`Cell.Media`, filled by the ruled PDF table path) embed as oneCellAnchor drawings at natural pixel size; errors on a table-less document |
| `EPUB(doc, w)` | Valid EPUB 3 container: navigation from top-level headings, CSS, embedded media, deterministic output |
| `PDF(doc, w)` | Layout-preserving placement when the document has page geometry, otherwise automatic reflow pagination with each deck slide (PPTX/ODP/PPT) starting a fresh page; real ruled tables, images (JPEG passthrough with native color space, PNG with alpha via SMask), embedded CJK subset font (`WithPDFFont`, optional bold variant `WithPDFFontBold`), hierarchical bookmarks from heading levels, URI link annotations, paragraph and table-cell alignment rendering in reflow, Tagged PDF structure tree (headings/tables/lists/figures with Alt text, ParentTree + MarkedContent MCIDs), compressed content streams |
| `RenderPage(ctx, data, page)` | PDF page to `*image.RGBA` plus page width/height in pt and rotation |
| `DebugView(ctx, data, w)` | Offline self-contained HTML debug view (PDF input): rendered page bitmaps overlaid with body-block boundaries numbered in reading order, recognized table grids, caption associations and per-page parse diagnostics; images embedded as data URLs, no JavaScript |
| `Region(doc, page, rect)` | Filters a parsed document to the nodes intersecting one page region — the same page-local pt coordinates (top-left origin) as provenance and the debug view. Crop semantics: overlapping nodes are kept whole (no mid-node clipping); export-hidden layers dropped; returns a new document |
| `Chunks(doc, opts)` | Retrieval passages from the IR: sections bounded by headings (heading path carried per chunk, sheet/slide group labels included), character or caller-token budgets (`ChunkOptions.Budget`/`Count`), optional trailing-block overlap within a section (`Overlap`; section boundaries and split tables do not overlap). Tables render as GFM pipe tables (span/nested structure keeps HTML and never splits — a whole oversized complex table is flagged instead); oversized plain tables split at data-row boundaries with the header block repeated into `Context` (Context + Text forms a complete table; removing Context and concatenating Text reconstructs the source rows in order; single oversized rows kept whole and flagged `Oversized`). Each chunk aggregates its contributing nodes' provenance — page rectangles, anchors, DOM paths, line ranges — and synthesizes spreadsheet range locators (`sheet` + `A1:D9`) for split sheet rows. RAG usage patterns, the runnable example and the corpus evaluator live in [rag.md](rag.md) |
| `SectionText(doc, chunk)` | The "big" side of small-to-big retrieval: expands a budget-split chunk to its whole section's text (re-chunks without a budget and matches by heading path + node identity; "" when the chunk is not from this document) |
| `Inspect(ctx, src)` | Lightweight inspection without content parsing: format, encryption, metadata (`/Info`, docProps, ODF `meta.xml`, EML headers, EPUB OPF), page/sheet/slide/chapter counts, PDF embedded-file and EML attachment names. PDF opens lazily; OCR never runs. Sealed encrypted OOXML reports `encrypted` alone unless a password is given. Legacy Office metadata (OLE summary property sets) and DOC/DOCX page counts are not reported yet |

Diagnostics: parsing records observable events (recovery attempts, OCR use,
blank-vs-scan pages, skipped or partially failed content) in
`Document.Diagnostics` with stable reason codes; see
[ir-schema.md](ir-schema.md) for the code table. They never appear in the
content exports above.

All writers are deterministic for identical input and options. Media bytes in EPUB,
DOCX, XLSX and PDF exports are read through `WithMediaSource` (default: from disk paths).

## Deliberate boundaries

- **Not a VLM pipeline.** owl does not run vision-language models; OCR is traditional
  detection/classification/recognition with optional layout, table and formula models.
- **OCR languages.** The embedded PP-OCRv6 small dictionary covers Chinese, Latin,
  Japanese kana, Greek and common symbols. Other scripts (Cyrillic, Arabic, Korean, Thai,
  Devanagari, etc.) require an external PP-OCRv5 recognition model (`WithRecModelDir`).
  The Latin tier model lacks some Vietnamese combining/diacritic characters.
- **Optional models are not bundled.** Layout (PP-DocLayoutV2) and formula
  (PP-FormulaNet_plus-M) models are downloaded separately; see [models.md](models.md).
- **Formulas.** Recognition and export support a common LaTeX subset aligned with the
  OMML reader/writer; unsupported LaTeX constructs degrade to literal text during
  DOCX/HTML/EPUB export.
- **Legacy Office.** Encrypted DOC/XLS/PPT files outside the schemes listed above (DOC fObfuscation XOR, Word 6/95, pre-CryptoAPI PPT encryption) return an error. OLE equations (MTEF/Equation 3.0) and PPT master-placeholder font inheritance are not implemented.
- **XLSB.** Formula token text is not decoded and cached results are not recalculated.
- **OFD.** Text is modeled at line level; vector-page rasterization and glyph-level
  rotated text positioning are out of scope for the input path.
- **PDF rendering.** Calibrated CIE-based spaces (CalGray/CalRGB/Lab) and ICCBased
  matrix/TRC profiles convert through Bradford-adapted sRGB (verified against
  poppler); ICC profiles outside the matrix/TRC subset (CMYK, LUT A2B) map by
  component count, and DeviceCMYK conversion uses a basic formula. Multi-component
  JPX images without an alternate color space degrade to blank regions.
- **PDF export does not reproduce original pagination** for documents without geometry;
  it produces clean reflow pages. CJK text requires a TrueType font path via
  `WithPDFFont`; without it exporting non-Latin text fails fast. An optional bold
  variant can be injected via `WithPDFFontBold`; without it bold CJK falls back to
  the regular font.
- **No Office layout engine.** Exporters preserve content and structure, not the exact
  pixel layout of the source application.
