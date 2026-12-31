package owl

// NodeID is the index of a node in the Document.Nodes pool. An ID never
// changes once assigned, and deleting a node does not recycle its index; the
// root node's Parent points to itself, meaning it has no parent.
type NodeID int

// Layer marks the content layer a node belongs to. An empty value means
// unlabeled and is treated as body text.
type Layer string

// Built-in content layers.
const (
	LayerBody       Layer = "body"       // body text
	LayerFurniture  Layer = "furniture"  // page furniture: headers, footers, page numbers
	LayerBackground Layer = "background" // background layer: watermarks, etc.
	LayerInvisible  Layer = "invisible"  // hidden text: e.g. the OCR text layer of a scan
	LayerNotes      Layer = "notes"      // notes: comments, speaker notes
)

// GroupKind is the semantics of a container node.
type GroupKind string

// Built-in container semantics.
const (
	GroupRoot       GroupKind = "root"       // virtual root container
	GroupList       GroupKind = "list"       // list; children are list items
	GroupSheet      GroupKind = "sheet"      // spreadsheet worksheet
	GroupSlide      GroupKind = "slide"      // slide
	GroupChapter    GroupKind = "chapter"    // logical grouping such as a chapter
	GroupAttachment GroupKind = "attachment" // recursively parsed attachment; label is the parent path chain
)

// Group holds the semantics of a container node.
type Group struct {
	Kind  GroupKind `json:"kind"`
	Label string    `json:"label,omitempty"` // container name, e.g. worksheet name
}

// Style is the typography style of node text. Fields and values align with
// mainstream document standards (OOXML w:rPr/w:pPr, ODF
// style:text-properties/paragraph-properties, RTF character/paragraph
// properties, XLSX font/alignment) so later backends can fill them in without
// changing the contract. Zero values mean not provided or unspecified; lengths
// are always in pt; colors are always "#RRGGBB". A nil pointer means the format
// provides no style information at all.
type Style struct {
	FontName  string  `json:"font_name,omitempty"`
	FontSize  float64 `json:"font_size,omitempty"` // unit pt
	Bold      bool    `json:"bold,omitempty"`
	Italic    bool    `json:"italic,omitempty"`
	Underline string  `json:"underline,omitempty"`  // underline style, see Underline* constants
	Strike    bool    `json:"strike,omitempty"`     // strikethrough (OOXML w:strike / ODF text-line-through-style)
	VertAlign string  `json:"vert_align,omitempty"` // superscript/subscript, see VertAlign* constants (OOXML w:vertAlign)
	Color     string  `json:"color,omitempty"`      // foreground color #RRGGBB (OOXML w:color / ODF fo:color)
	Highlight string  `json:"highlight,omitempty"`  // highlight/shading #RRGGBB (OOXML w:highlight/w:shd fill / ODF fo:background-color)
	Align     string  `json:"align,omitempty"`      // horizontal alignment, see Align* constants (OOXML w:jc / ODF fo:text-align)
}

// Values for Style.Underline, aligned with common OOXML w:u@w:val and ODF
// style:text-underline-style line styles; empty string means unspecified.
const (
	UnderlineNone   = "none"
	UnderlineSingle = "single"
	UnderlineDouble = "double"
	UnderlineDotted = "dotted"
	UnderlineDashed = "dashed"
	UnderlineWave   = "wave"
)

// Values for Style.VertAlign, aligned with OOXML w:vertAlign
// (ST_VerticalAlignRun); both empty string and VertAlignBaseline mean baseline
// alignment.
const (
	VertAlignBaseline    = "baseline"
	VertAlignSuperscript = "superscript"
	VertAlignSubscript   = "subscript"
)

// Values for Style.Align, aligned with OOXML w:jc and ODF fo:text-align;
// empty string means unspecified.
const (
	AlignStart      = "start"
	AlignEnd        = "end"
	AlignLeft       = "left"
	AlignCenter     = "center"
	AlignRight      = "right"
	AlignJustify    = "justify"
	AlignDistribute = "distribute"
)

// Attrs carries format-specific supplemental info; keys must have a namespace
// prefix, e.g. "md.link".
type Attrs map[string]any

// Node is a generic node in the tree: all types share one field set, and
// type-specific content goes into extension fields. Empty-value semantics: a
// nil pointer or nil slice means "the format does not have this capability";
// a non-nil empty collection means "has the capability but it is empty here".
type Node struct {
	ID       NodeID   `json:"id"`   // node pool index, stable within the document
	Type     Label    `json:"type"` // semantic type, see Label
	Layer    Layer    `json:"layer,omitempty"`
	Parent   NodeID   `json:"parent,omitempty"`
	Children []NodeID `json:"children,omitempty"`

	Text  string     `json:"text,omitempty"`  // plain text of text-like nodes
	Links []string   `json:"links,omitempty"` // hyperlink targets (deduped in document order; OOXML w:hyperlink / ODF text:a / HTML a@href)
	Level int        `json:"level,omitempty"` // heading level, 0 for non-headings
	Group *Group     `json:"group,omitempty"` // container semantics, set only on group nodes
	Table *TableData `json:"table,omitempty"` // cell grid, set only on table nodes
	Media *MediaRef  `json:"media,omitempty"` // picture or attachment reference; binary stays out of the IR
	Style *Style     `json:"style,omitempty"` // typography style for downstream reclassification
	// StyleRef indexes the document styles dictionary (wire artifact of the
	// JSON export: repeated styles are interned there). Resolved back into
	// Style on unmarshal; nil for inline styles.
	StyleRef *int         `json:"style_ref,omitempty"`
	Prov     []Provenance `json:"prov,omitempty"`  // provenance, filled per backend capability
	Attrs    Attrs        `json:"attrs,omitempty"` // format-specific supplemental info

	// structTableOwner identifies segments split from one PDF structure-tree
	// table so cross-page merging can rejoin them unambiguously (0 = none).
	structTableOwner int
}
