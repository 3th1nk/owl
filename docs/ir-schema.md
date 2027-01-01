# IR schema reference

The intermediate representation (IR) is owl's stable contract: every backend
parses into one tree-shaped document model and every exporter consumes it.
This page documents the schema, the supplemental attribute key space, and the
evolution policy.

The Go types live in the root package (`document.go`, `node.go`, `label.go`,
`table.go`, `media.go`, `provenance.go`, `serialize.go`); this page is the
normative reference for what they mean.

## Evolution policy

- `SchemaVersion` (currently 1) is embedded in the IR JSON (`"schema"`).
  Breaking changes to the schema bump it, and `UnmarshalJSON` rejects
  documents with a different version.
- Until the 1.0 release the schema may still change between versions (this is
  the pre-release window). From 1.0 on, the policy is additive-only: new
  optional fields and new attribute keys are allowed; renaming, removing,
  retyping or repurposing existing fields or keys requires a schema-version
  bump and is treated as a new major contract.
- Two wire projections are versioned with the IR: the IR JSON
  (`MarshalJSON`/`UnmarshalJSON`, lossless round trip) and the MinerU-style
  `content_list` JSON. Golden fixtures in `testdata/golden/` (compared by
  `TestIRGolden*` in the root package) lock both; regenerate with
  `UPDATE_GOLDEN=1 go test ./ -run Golden`.

## Document

```go
type Document struct {
    Schema int     `json:"schema"`
    Source Source  `json:"source"`
    Format Format  `json:"format"`
    Root   NodeID  `json:"root"`
    Nodes  []*Node `json:"nodes"`
    Pages  []Page  `json:"pages,omitempty"`
    Media  []Media `json:"media,omitempty"`
    Ext    Ext     `json:"ext,omitempty"`
    Styles []CellFormat `json:"styles,omitempty"`
}
```

- `Source`: input file name, MIME type, size and content digest (SHA-256).
- `Format`: backend identifier actually used (`pdf`, `docx`, `eml`, ...).
- `Root` + `Nodes`: the tree is a node pool — `Root` is the index of the
  virtual root container, `Nodes` holds every node, `Node.Children` indexes
  children. Traversal is normally done with `Walk(doc, fn)`, which visits
  every node depth-first; removing a node never recycles its index.
- `Pages`: page facts (width/height in pt, rotation). Paginated formats carry one entry per page; flow formats (ODT/ODS) expose the master-page print geometry as a single entry, and ODP/PPTX carry one entry per slide (PPTX from `p:sldSz`, e.g. 960x540 pt for 16:9).
- `Media`: media metadata (see [Media](#media-and-mediaref)); binary data
  never enters the IR.
- `Ext`: per-format extension slots (currently empty placeholder types for
  PDF, spreadsheets and presentations).
- `Styles`: the document-level styles dictionary — a wire artifact of the
  IR JSON projection (see [Styles dictionary](#styles-dictionary)); absent
  from the in-memory model.

## Node

```go
type Node struct {
    ID       NodeID   // pool index, stable within the document
    Type     Label    // semantic type, see below
    Layer    Layer    // body / furniture / background / invisible / notes
    Parent   NodeID   // the root's parent points to itself
    Children []NodeID
    Text     string   // plain text of text-like nodes
    Links    []string // hyperlink targets, deduped in document order
    Level    int      // heading level, 0 for non-headings
    Group    *Group   // container semantics (root/list/sheet/slide/chapter)
    Table    *TableData
    Media    *MediaRef
    Style    *Style
    Prov     []Provenance
    Attrs    Attrs    // format-specific supplemental info, see below
}
```

`Label` is an open enum: `title`, `section_header`, `text`, `list_item`
(parent is the list container), `table`, `picture`, `code`, `formula`,
`group`, `unknown`; custom values are allowed and unknown values are carried
as-is downstream. `Layer` separates body content from page furniture
(headers/footers/page numbers), background (watermarks), invisible text (the
OCR text layer of a scan) and notes (comments, speaker notes, tracked-change
spans, attachments).

`Style` carries typography when the source provides it (font name/size, bold,
italic, underline, strike, vertical align, color, highlight, alignment).
Paragraph alignment (`Align`: left/center/right/justify) is populated by the
DOCX (`w:jc`, direct or through the basedOn style chain), PPTX (`a:pPr/@algn`,
only when joined paragraphs agree), ODF (`fo:text-align` through the parent
style chain) and HTML (inline `text-align` or the legacy `align` attribute)
producers; `start`/`end` map to left/right (LTR default) and distributed
alignment is dropped. The binary formats fill it as well: DOC (PAPX
`sprmPJc` 0x8409, direct or through the style chain), PPT
(`StyleTextPropAtom` paragraph alignment, master defaults included),
XLS (BIFF8 XF alignment byte) and XLSB (`BrtXF` alignment byte). Table
cells carry alignment in `Cell.Style.Align`, populated by DOCX (common
`w:jc` of the cell's host paragraphs, direct or through the style
chain; mixed values are dropped), XLSX (`alignment/horizontal` of the
cellXfs xf), XLS/XLSB (the XF alignment byte), ODF (the cell
paragraphs' style chain) and HTML (`text-align`/`align` on `td`/`th`).
Alignment declared on a DOCX table style (`tblStyle` paragraph
properties) is not yet inherited into cells. DOCX node typography beyond
alignment comes from the runs' effective character formatting — paragraph
style chain, then `w:rStyle` character-style chain, then direct `rPr` —
lifted only when every text-bearing run of the node agrees on each field
(theme defaults from `docDefaults` are not resolved); table cells apply the
same agreement rule across their host paragraphs.

## Tables

`TableData` is a rectangular grid: `Rows`/`Cols` (logical, including the
header row) and `Cells[row][col]`. `Cell` carries text plus optional
structure: source `row`/`column` (1-based, when available), `rowspan`/
`colspan`, `header`, style, vertical alignment, wrap, background, borders,
formula and raw value, number format, links, comments, `media` (media
indexes of images anchored to the cell; filled by the ruled PDF table path,
consumed by XLSX export), and `nested_tables`
(true nesting; the cell owns child tables, its `Text` excludes their
content). In the IR JSON projection a cell whose format record is shared
carries `style_ref` instead of the inline `style`/`number_format` pair —
see [Styles dictionary](#styles-dictionary).

`ColX` (optional) holds the column boundary x positions in page-local pt
(ascending, len = Cols+1) for digital paths that know their geometry (ruled
and borderless detection); it feeds cross-page continuation alignment checks.
Header flags: the structure-tree path marks /TH cells and, when a table has none, falls back to the first-row-text rule; XLSX, DOCX, HTML, CSV and Markdown use the first-row/repeat-header conventions; digital PDF tables (ruled and borderless) mark leading rows by the first-row-text rule (all non-empty first-row cells textual) extended by consecutive bold-majority rows.

## Media and MediaRef

`Media` holds metadata only: `ref` (external storage location returned by a
`ResourceStore`, or a nominal in-package path), `name`, `mime`, `size`,
`sha256`. Nodes reference entries by index (`MediaRef{Index}`) with an
optional `desc` (alternative text). Extraction writes through
`WithResourceStore` / `WithMediaDir`; without a store, refs stay nominal and
the metadata is still derived from the payload where the backend holds it.

## Provenance

`Prov` records where content came from: `page` (1-based), `bbox` (page-local
rectangle in pt, origin top-left), text-stream `offset`/`length`, and open
`locators`. Which fields are filled depends on the backend capability. PPTX
shapes carry `page` + `bbox` from their `a:xfrm` (mapped through enclosing
group child-space transforms; placeholder geometry inherited from the
layout/master is not resolved, and rotation is not applied).

Per-backend locator coverage (`offset`/`length` are not populated by any
backend yet):

| Backend | Prov on body content |
|---|---|
| PDF | `page` + `bbox` + `line` on every block; cross-page merged nodes carry one entry per contributing location |
| XLSX / XLSB | `sheet` on the sheet group; cell coordinates live in the table data (`Cell.Row`/`Cell.Column`, explicit when the dense slot deviates); comments add `range` |
| XLS | `sheet` on the sheet group; charts carry anchor cell attrs |
| PPTX / PPT | `anchor` `slide:N` on the slide group; shapes carry `page` + `bbox` |
| DOCX | `anchor` `p:<block index>` on every block |
| HTML / MHTML | `dom` (original-tree DOM path) on every block |
| Markdown | `line` on every block (first source line of the subtree) |
| Plain text / CSV / TSV / OCR'd images | `line` |
| EPUB | `dom` per chapter body; **gap**: no chapter identifier, so DOM paths are ambiguous across chapters |
| ODF (ODT body) | **gap**: no provenance on text nodes (ODS sheet groups and ODP slide groups carry locators) |
| RTF / DOC / EML | **gap**: no provenance on body nodes |

## Diagnostics

`Document.Diagnostics` holds observable parse events: skipped content,
recovery attempts, OCR use, and partial failures. They describe the parse
process, are kept separate from the node tree, and never appear in content
exports (`text`, `md`, `html`, `content_list`, `jsonl`). The field is omitted
when a parse produced no events (clean digital documents emit nothing).
Event-based by design: scores or confidence values are out of scope.

Each event carries `code` (stable dotted identifier below), `severity`
(`info` — observable outcome with complete extraction; `warning` —
degradation, recovery, or potentially incomplete content), `page` (1-based,
omitted for document-level events), optional `loc` (page-local pt rectangle,
top-left origin), optional `count` (aggregate size, e.g. rescued spans), and
a human-readable English `message`. The code set is additive-only: new codes
may appear at any time, existing codes are not repurposed.

| Code | Severity | Meaning |
|---|---|---|
| `pdf.xref.recovered` | warning | Cross-reference damage was repaired at open time (byte-scan rebuild, entry merge, catalog recovery) |
| `pdf.page.content_recovered` | warning | Content-stream interpreter panic; the page's text degraded to empty |
| `pdf.page.xobject_recovered` | warning | Form XObject (appearance stream) interpreter panic; its text degraded to empty |
| `pdf.page.blank` | info | Page draws no text, image, or path content |
| `pdf.page.scan_no_ocr` | warning | Textless page with image content and no usable pixels for OCR (OCR disabled, or rasterization failed) |
| `pdf.page.ocr_scan` | info | Textless page recognized by OCR |
| `pdf.page.ocr_routed` | info | Demonstrably broken text layer replaced by whole-page OCR (message carries the decode-layer evidence class) |
| `pdf.page.ocr_reverted` | warning | Routed page kept its native text (no raster content, or recognition below the replacement gate) |
| `pdf.ocr.line_fallback` | info | Per-page aggregate: spans with unreliable Unicode mappings re-recognized by selective OCR (`count` = spans) |
| `pdf.table.recognition_failed` | warning | Layout-model table region produced no grid; region text stays in the body flow |
| `pdf.formula.recognition_failed` | warning | Display formula region not recognized (or rejected by the visual consistency guard); region text stays in the body flow |
| `pdf.render.degraded` | warning | Rasterization degraded an item while rendering for OCR (`count` = occurrences; message names the item) |

## Attrs key space

`Attrs` is `map[string]any` with dotted namespaced keys; **the key namespace
is part of this contract**. Value types are noted per key. Unknown keys must
be preserved by consumers (forward compatibility).

| Key | Type | Meaning |
|---|---|---|
| `doc.level` | int | DOC list nesting level of a list item |
| `doc.marker` | string | DOC list marker text |
| `doc.ordered` | bool | DOC list container ordering |
| `doc.part` | string | DOC notes-layer part: `footnote`, `revision` |
| `doc.revision.action` | string | `insert` or `delete` |
| `doc.revision.author` | string | tracked-change author (SttbfRMark entry) |
| `doc.revision.date` | string | packed DTTM decoded to `YYYY-MM-DD HH:MM` |
| `doc.revision.authors` | string | root attr: unique revision authors, comma-joined |
| `doc.revision.count` | int | root attr: number of revision spans |
| `docx.level` / `docx.marker` | int / string | DOCX list nesting / marker |
| `docx.part` | string | DOCX notes-layer part (e.g. `footnote`, `attachment`) |
| `docx.attachment` / `xlsx.attachment` / `pptx.attachment` / `odf.attachment` | string | on Office attachment nodes only when the payload was not expanded: `over_budget` (read budget) or `unreadable`; such nodes carry no media entry |
| `eml.subject` / `eml.from` / `eml.to` / `eml.cc` / `eml.date` / `eml.message-id` | string | decoded RFC 5322 headers (root) |
| `eml.mode` | string | body selection: `html` or `text` (root) |
| `eml.part` | string | `attachment` on notes-layer attachment nodes |
| `epub.title` | string | EPUB package metadata title (root) |
| `html.mode` / `mhtml.mode` | string | body selection: `html` or `text` (root) |
| `html.part` | string | HTML notes-layer part (e.g. `comment`) |
| `html.code_class` | string | language class of a code block |
| `html.ordered` / `odf.ordered` / `rtf.ordered` / `doc.ordered` / `md.ordered` / `ppt.ordered` / `pptx.ordered` / `pdf.ordered` | bool | list container ordering (per backend) |
| `image.part` | string | `ocr` on image-backend OCR text nodes |
| `layout.class` | string | optional layout-model class routed to the node |
| `md.lang` | string | fenced-code language (Markdown info string) |
| `md.ordered` | bool | canonical list ordering flag the exporters read; set by the Markdown, DOCX, DOC, PPT, PPTX (a:buAutoNum), PDF (marker form), HTML, ODF and RTF backends |
| `odf.part` | string | ODF notes-layer part (e.g. `chart`, `attachment`) |
| `pdf.caption` | string | image caption association |
| `pdf.table_caption` | string | table caption association |
| `pdf.level` | int | PDF list nesting level |
| `pdf.part` | string | PDF notes-layer part (`ocr`, `attachment`) |
| `pdf.attachment` | string | on PDF attachment nodes only when the payload was not expanded: `over_budget` (read budget) or `unreadable` (no or undecodable stream); such nodes carry no media entry |
| `pptx.level` | int | PPTX list nesting level |
| `pptx.notes` / `ppt.notes` / `odp.notes` | bool | speaker notes node |
| `pptx.part` | string | PPTX notes-layer part (e.g. `chart.title`, `attachment`) |
| `rtf.marker` | string | RTF list marker |
| `xls.row` / `xls.col` | int | XLS chart anchor cell |
| `xls.part` | string | XLS notes-layer part (e.g. `chart`) |
| `xls.rich_runs` | []map | cell attr: rich-text formatting runs; each entry carries `start` (int, rune offset into `Cell.Text`, applying up to the next run's start) plus the run font as `font_name` / `font_size` / `bold` / `italic` when set |
| `xls.state` | string | `hidden` worksheet container |
| `xlsx.hasLinks` | bool | worksheet contains hyperlinks |
| `xlsx.part` | string | XLSX/XLSB notes-layer part (e.g. `comment`, `attachment`) |
| `xlsx.rich_runs` | []map | cell attr: rich-text formatting runs (shared strings and inline strings); same entry shape as `xls.rich_runs` |
| `xlsx.ref` | string | comment anchor cell reference |
| `xlsx.state` | string | `hidden` worksheet container |
| `xlsx.author` | string | notes-layer comment author (`author` attribute or the legacy `authorId` into the authors list; XLSB: BrtCommentAuthor table) |
| `xlsx.tables` | any | per-sheet table metadata payload |

## Inspection JSON (`DocInfo`)

`owl.Inspect` (and `owl -format info`) returns metadata without content
parsing. The JSON shape is `DocInfo`:

| Field | Type | Semantics |
|---|---|---|
| `format` | string | detected format (`unknown` for sealed encrypted OOXML) |
| `encrypted` | bool | container-level encryption state |
| `title`, `author`, `subject`, `created`, `modified`, `producer` | string | document metadata where cheaply available (`/Info`, docProps, ODF `meta.xml`, EML headers, EPUB OPF) |
| `page_count`, `sheet_count`, `slide_count`, `chapter_count` | int | format-specific counts (0/omitted when unavailable) |
| `attachments` | array | embedded attachment listing shared by EML, MSG, PDF embedded files and Office embedded packages: `{id, name, mime, size}`; `id` is **1-based** and addresses the same item in `OpenAttachments` / `Attachments.Read` / `Attachments.Parse`; `size` is the stated size when known |
| `entries` | array | Archive entry listing (ZIP central directory, TAR header walk): `{id, name, is_dir, size, compressed_size, modified, encrypted}`; `id` is the archive-scoped 1-based ordinal accepted by `ParseEntry` / `OpenArchive`; names are decoded, never normalized |

PDF embedded-file notes: `name` prefers `/UF`, then `/F`, then the name-tree
key; `size` prefers `/Params /Size`, then `/DL`, then `/Length`; MIME uses
`/Subtype` (extension fallback). Office package attachments: `name` is the
package part path (OOXML, e.g. `word/embeddings/Microsoft_Excel_Worksheet1.xlsx`)
or the object directory (ODF, `Object 1`); `size` is the part/object
uncompressed size; MIME comes from the package content type (OOXML) or the
manifest media type (ODF), with an extension fallback. MSG attachments with
neither a name nor readable data are skipped. ZIP entries are not decompressed
by `Inspect` and a compressed tar needs one decompression pass to list, so
corrupt unrelated zip entries do not affect the listing.

## Wire projections

- **IR JSON** — `MarshalJSON` emits the structs above verbatim (lossless,
  deterministic; node order is pool order). `UnmarshalJSON` validates
  `schema`.
- **Content list** — MinerU-compatible JSON array of blocks in the flat MinerU
  2.x shape (`type` plus per-type fields, not the span-based `content.*` shape
  of newer MinerU renderers). It is a lossy reading-order projection, not the
  IR; the field-by-field semantics are in
  [Content list fields](#content-list-fields).

Both are locked by golden fixtures under `testdata/golden/`
(`TestIRGoldenJSON` / `TestContentListGolden`); any output change fails the
test, and intentional changes regenerate the goldens with `UPDATE_GOLDEN=1`
together with a schema-version review.

### Styles dictionary

Bulk table grids are the dominant IR size driver, and spreadsheet styles
repeat heavily (column-level formats, body rows sharing one format record).
To keep the wire form compact, `MarshalJSON` interns repeated styles into
the document-level `styles` array instead of expanding the full style on
every cell:

- Each `styles` entry is one deduplicated format record: `{"style": {...},
  "number_format": "..."}` — the same `Style` object as nodes carry, plus
  the cell's number format code. Either field may be absent.
- A style is interned when the identical style + number format pair occurs
  at two or more sites document-wide (node styles, table cells, nested
  tables all count). Interned sites carry `"style_ref": N` (an index into
  `styles`) and drop their inline `style`/`number_format`; single-use
  styles stay inline as before.
- Resolution rule for consumers: a site with `style_ref` takes
  `styles[style_ref].style` as its style and — for table cells —
  `styles[style_ref].number_format` as its number format when the site has
  no inline value. `styles` entries are never referenced from other
  `styles` entries; indices are stable within one document.
- The dictionary exists only on the wire. The Go model keeps styles inline;
  `MarshalJSON` interns and restores around encoding, and `UnmarshalJSON`
  resolves references back into sites while clearing the dictionary, so the
  round trip is lossless in both directions.
- Consumers that render directly from JSON must honor `style_ref`;
  consumers that decode through `UnmarshalJSON` need no extra handling.
  This is an additive, optional field pair (`styles` + `style_ref`) and does
  not bump the schema version.

### Slice manifest

`owl.Manifest(doc)` (CLI: `owl -format json-slices`) produces a transfer
manifest for lazy-loading viewers. It is a sibling contract of the IR JSON,
not an IR document itself:

```json
{
  "kind": "owl-slice-manifest",
  "schema": 1,
  "format": "xlsx",
  "source": { "name": "...", "mime": "...", "size": 0, "sha256": "..." },
  "slices": "sheets",
  "entries": [
    { "id": "sheet-1", "label": "Summary", "file": "slice-0.json", "bytes": 963 }
  ]
}
```

- `slices` is `sheets` (one payload per worksheet group), `slides` (one per
  slide group; slide entries additionally carry `width`/`height` canvas
  facts in pt), `pages` (one per page for PDF/OFD documents; page entries
  carry `width`/`height` page facts in pt; a cross-page merged node belongs
  to its leading page), `chapters` (one per EPUB chapter group; chapter
  entries carry the spine idref or path as their label, and the book title
  node rides along with slice 0) or `none` (other flow documents: exactly one
  entry, `id: "doc"`).
- `entries[i].file` points at a standalone IR document of the same
  `schema` — fresh node pool, media remapped, slide and page slices carrying
  their page fact — decodable with `UnmarshalJSON` and rendered without the
  rest of the document. `file` and `bytes` are transfer hints filled by the
  exporter; the API leaves them empty.
- Entry `id` is `sheet-N` / `slide-N` / `page-N` / `chapter-N` / `doc`;
  `label` repeats the worksheet name, slide label, `Page N`, chapter spine
  idref/path (empty for flow documents). Entry order matches document order,
  and slice numbering in `file` names matches entry order.
- `owl.StreamSlices(ctx, src, yield, opts...)` produces the same manifest and
  standalone slice documents directly from the streaming backends for
  XLSX/XLSB, XLS, ODS, PPTX, PPT, PDF, OFD, EPUB and DOCX/ODT/DOC, falling
  back to `Parse` + `Manifest`/`Slice` otherwise; the CLI `json-slices`
  format uses it. Streamed sheet slices carry the worksheet group and its
  streamed table grid, including empty/hidden worksheets, comments, hyperlink
  markers and table-part metadata for XLSX/XLSB/XLS (XLS/ODS chart and image
  nodes remain available through `Parse`).

### Content list fields

`ContentList` emits one object per block in reading order. Every block carries
`type`; `bbox` and `page_idx` are added from the node's provenance when
available.

| Key | Type | Applies to | Semantics |
|---|---|---|---|
| `type` | string | all | `text`, `list`, `table`, `image`, `code` or `equation` |
| `bbox` | [4]float | all | `[x0, y0, x1, y1]` in pt, absolute page coordinates, from the first provenance entry carrying a bounding box; omitted when the node has none |
| `page_idx` | int | all | 0-based page number from the first provenance entry carrying a page; omitted when absent |
| `text` | string | `text`, `equation` | node text; for `equation` it is the raw LaTeX source |
| `text_level` | int | `text` (titles only) | 1-based heading level of title / section-header nodes; body text carries no level |
| `text_format` | string | `equation` | always `latex` |
| `list_items` | []string | `list` | item texts of the list container in document order |
| `sub_type` | string | `list`, `code` | `decimal` for ordered list containers; always `code` for code blocks |
| `table_body` | string | `table` | semantic HTML: `thead`/`th` for header rows, `rowspan`/`colspan` at the owning cell, nested tables inline, `style="text-align: …"` for aligned cells |
| `table_caption` / `image_caption` | []string | `table`, `image` | caption text from `pdf.table_caption` / `pdf.caption`; empty list when absent |
| `table_footnote` / `image_footnote` / `code_caption` / `code_footnote` | []string | `table`, `image`, `code` | always an empty list (owl extracts no table/image footnotes or code captions) |
| `img_path` | string | `image` | `Document.Media[ref.Index].Ref` (the ResourceStore reference or external URL); empty string when the node has no media |
| `code_body` | string | `code` | code text |

Projection rules:

- Furniture, background, invisible and notes layers are omitted.
- A list container becomes one `list` block (item texts in `list_items`);
  blocks nested inside items (tables, images, sub-lists) are emitted in
  document order after the list block. List items outside a container fall
  back to `text` blocks.
- Text nodes without text are skipped; pictures and tables are always emitted.
- HTML-sensitive characters are emitted verbatim (`table_body` tags are not
  escaped).

Compared with MinerU's flat content list, owl does not emit `anchor`, the
`img_path` of tables and equations (owl produces no table or equation
screenshots), the optional `content` and `sub_type` of image blocks, or the
`chart` and `index` block types. `bbox` and `page_idx` are conditional in owl;
MinerU always writes `page_idx`.
