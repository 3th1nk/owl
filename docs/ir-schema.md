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
}
```

- `Source`: input file name, MIME type, size and content digest (SHA-256).
- `Format`: backend identifier actually used (`pdf`, `docx`, `eml`, ...).
- `Root` + `Nodes`: the tree is a node pool — `Root` is the index of the
  virtual root container, `Nodes` holds every node, `Node.Children` indexes
  children. Traversal is normally done with `Walk(doc, fn)`, which visits
  every node depth-first; removing a node never recycles its index.
- `Pages`: page facts (width/height in pt, rotation). Paginated formats carry one entry per page; flow formats (ODT/ODS) expose the master-page print geometry as a single entry, and ODP carries one entry per slide.
- `Media`: media metadata (see [Media](#media-and-mediaref)); binary data
  never enters the IR.
- `Ext`: per-format extension slots (currently empty placeholder types for
  PDF, spreadsheets and presentations).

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
properties) is not yet inherited into cells.

## Tables

`TableData` is a rectangular grid: `Rows`/`Cols` (logical, including the
header row) and `Cells[row][col]`. `Cell` carries text plus optional
structure: source `row`/`column` (1-based, when available), `rowspan`/
`colspan`, `header`, style, vertical alignment, wrap, background, borders,
formula and raw value, number format, links, comments, and `nested_tables`
(true nesting; the cell owns child tables, its `Text` excludes their
content).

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
`locators`. Which fields are filled depends on the backend capability.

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
| `docx.part` | string | DOCX notes-layer part (e.g. `footnote`) |
| `eml.subject` / `eml.from` / `eml.to` / `eml.cc` / `eml.date` / `eml.message-id` | string | decoded RFC 5322 headers (root) |
| `eml.mode` | string | body selection: `html` or `text` (root) |
| `eml.part` | string | `attachment` on notes-layer attachment nodes |
| `epub.title` | string | EPUB package metadata title (root) |
| `html.mode` / `mhtml.mode` | string | body selection: `html` or `text` (root) |
| `html.part` | string | HTML notes-layer part (e.g. `comment`) |
| `html.code_class` | string | language class of a code block |
| `html.ordered` / `odf.ordered` / `rtf.ordered` / `doc.ordered` / `md.ordered` / `ppt.ordered` | bool | list container ordering (per backend) |
| `image.part` | string | `ocr` on image-backend OCR text nodes |
| `layout.class` | string | optional layout-model class routed to the node |
| `md.lang` | string | fenced-code language (Markdown info string) |
| `md.ordered` | bool | Markdown list container ordering |
| `odf.part` | string | ODF notes-layer part (e.g. `chart`) |
| `pdf.caption` | string | image caption association |
| `pdf.table_caption` | string | table caption association |
| `pdf.level` | int | PDF list nesting level |
| `pdf.part` | string | PDF notes/OCR part (`ocr`, ...) |
| `pptx.level` | int | PPTX list nesting level |
| `pptx.notes` / `ppt.notes` / `odp.notes` | bool | speaker notes node |
| `pptx.part` | string | PPTX notes-layer part (e.g. `chart.title`) |
| `rtf.marker` | string | RTF list marker |
| `xls.row` / `xls.col` | int | XLS chart anchor cell |
| `xls.part` | string | XLS notes-layer part (e.g. `chart`) |
| `xls.state` | string | `hidden` worksheet container |
| `xlsx.hasLinks` | bool | worksheet contains hyperlinks |
| `xlsx.part` | string | XLSX notes-layer part (e.g. `comment`) |
| `xlsx.ref` | string | comment anchor cell reference |
| `xlsx.state` | string | `hidden` worksheet container |
| `xlsx.tables` | any | per-sheet table metadata payload |

## Wire projections

- **IR JSON** — `MarshalJSON` emits the structs above verbatim (lossless,
  deterministic; node order is pool order). `UnmarshalJSON` validates
  `schema`.
- **Content list** — MinerU-compatible JSON array of blocks (`text`,
  `text_level`, `type`, `table_body`, ...). It is a lossy reading-order
  projection, not the IR.

Both are locked by golden fixtures under `testdata/golden/`
(`TestIRGoldenJSON` / `TestContentListGolden`); any output change fails the
test, and intentional changes regenerate the goldens with `UPDATE_GOLDEN=1`
together with a schema-version review.
