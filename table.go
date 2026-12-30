package owl

// TableData is the cell grid of a table node. Cells are organized by row,
// with span values and header flags.
type TableData struct {
	Rows  int      `json:"rows"` // logical row count (including header)
	Cols  int      `json:"cols"` // logical column count
	Cells [][]Cell `json:"cells"`
	// ColX holds the column boundary x positions in page-local pt (ascending,
	// len = Cols+1) for digital paths that know their geometry (ruled and
	// borderless detection). It feeds cross-page continuation alignment
	// checks; paths without column geometry (OCR structure recognition,
	// structure trees) leave it nil.
	ColX []float64 `json:"colx,omitempty"`
}

// Border is a single edge border of a cell; line styles align with OOXML
// w:tcBorders/w:val and ODF fo:border; length unit pt, color "#RRGGBB".
type Border struct {
	Style string  `json:"style,omitempty"` // single/double/dashed/dotted/wave/none, etc.
	Width float64 `json:"width,omitempty"` // pt
	Color string  `json:"color,omitempty"` // #RRGGBB
}

// CellBorders holds cell borders (a nil edge means not provided).
type CellBorders struct {
	Top          *Border `json:"top,omitempty"`
	Right        *Border `json:"right,omitempty"`
	Bottom       *Border `json:"bottom,omitempty"`
	Left         *Border `json:"left,omitempty"`
	DiagonalDown *Border `json:"diagonal_down,omitempty"` // OOXML tl2br / Excel diagonalDown
	DiagonalUp   *Border `json:"diagonal_up,omitempty"`   // OOXML tr2bl / Excel diagonalUp
}

// Cell.VAlign values aligned with ODF style:vertical-align / XLSX alignment
// vertical (OOXML w:vAlign center is uniformly recorded as middle); empty
// string means unspecified.
const (
	VAlignTop    = "top"
	VAlignMiddle = "middle"
	VAlignBottom = "bottom"
)

// Cell is a table cell. Zero values of RowSpan and ColSpan mean the same as 1
// (no row/column span). Fields follow standard table/spreadsheet cell
// attributes: geometry (span/header), typography (Style carries font and
// horizontal alignment Align; VAlign/Wrap/Background/Borders align with OOXML
// w:tcPr, ODF table-cell, XLSX alignment/border/fill), and content semantics
// (Formula/Value/NumberFormat/Links/Comment align with spreadsheet and rich
// table cell models).
type Cell struct {
	Text    string `json:"text,omitempty"`
	Row     int    `json:"row,omitempty"`     // 1-based source row when available
	Column  int    `json:"column,omitempty"`  // 1-based source column when available
	RowSpan int    `json:"rowspan,omitempty"` // row span; defaults to 1
	ColSpan int    `json:"colspan,omitempty"` // column span; defaults to 1
	Header  bool   `json:"header,omitempty"`  // whether this is a header cell

	Style         *Style       `json:"style,omitempty"`          // cell text style (font + Style.Align horizontal alignment)
	StyleRef      *int         `json:"style_ref,omitempty"`      // index into the document styles dictionary (wire artifact; resolved on unmarshal)
	VAlign        string       `json:"valign,omitempty"`         // vertical alignment, see VAlign* constants
	Wrap          bool         `json:"wrap,omitempty"`           // auto wrap (inverted from OOXML w:noWrap; XLSX wrapText)
	Background    string       `json:"background,omitempty"`     // shading/fill color #RRGGBB (OOXML w:shd fill / XLSX fill / ODF fo:background-color)
	Borders       *CellBorders `json:"borders,omitempty"`        // four edge and diagonal borders
	Formula       string       `json:"formula,omitempty"`        // formula source text (OOXML f / ODF table:formula)
	Value         string       `json:"value,omitempty"`          // raw value text before number-format rendering (OOXML v / ODF office:value*)
	NumberFormat  string       `json:"number_format,omitempty"`  // number format code (OOXML numFmt formatCode / ODF data-style)
	Links         []string     `json:"links,omitempty"`          // hyperlink targets (OOXML w:hyperlink / ODF text:a / XLSX hyperlink)
	Comment       string       `json:"comment,omitempty"`        // comment text
	CommentAuthor string       `json:"comment_author,omitempty"` // comment author
	Media         []int        `json:"media,omitempty"`          // media indexes (Document.Media) of images anchored to this cell; filled by the ruled PDF table path, consumed by XLSX export for in-cell image placement

	Attrs Attrs `json:"attrs,omitempty"` // format-specific supplemental info

	// NestedTables holds tables nested in the cell (true nesting semantics,
	// same as docling: the cell is a rich container owning child tables;
	// sourced from DOCX w:tbl inside cells). Text excludes nested-table
	// content; consumers combine as needed.
	NestedTables []*TableData `json:"nested_tables,omitempty"`
}

// richRunEntry builds one rich-text formatting run entry for a cell attr: the
// rune start offset plus the run font's non-zero fields (key names mirror
// Style's wire names).
func richRunEntry(start int, fontName string, fontSize float64, bold, italic bool) map[string]any {
	m := map[string]any{"start": start}
	if fontName != "" {
		m["font_name"] = fontName
	}
	if fontSize != 0 {
		m["font_size"] = fontSize
	}
	if bold {
		m["bold"] = true
	}
	if italic {
		m["italic"] = true
	}
	return m
}
