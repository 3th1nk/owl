package owl

// Provenance holds per-node provenance: page number, page rectangle, text
// offset, and format-internal locators, populated by each backend according to
// its capabilities. Multiple slice elements mean the node's content spans
// multiple locations.
type Provenance struct {
	Page     int       `json:"page,omitempty"`   // page number starting at 1; 0 for non-paginated formats
	BBox     *Rect     `json:"bbox,omitempty"`   // page-local rectangle, origin at top-left
	Offset   int       `json:"offset,omitempty"` // start offset in the source text stream
	Length   int       `json:"length,omitempty"` // length in the source text stream
	Locators []Locator `json:"locators,omitempty"`
}

// Rect is a page-local rectangle in pt.
type Rect struct {
	X0 float64 `json:"x0"`
	Y0 float64 `json:"y0"`
	X1 float64 `json:"x1"`
	Y1 float64 `json:"y1"`
}

// LocatorKind is the format-internal locator type; an open enum.
type LocatorKind string

// Built-in locator kinds.
const (
	LocatorSheet  LocatorKind = "sheet"  // value is the worksheet name
	LocatorRange  LocatorKind = "range"  // value is a cell range, e.g. "A1:D4"
	LocatorLine   LocatorKind = "line"   // value is a line number or range, e.g. "12" or "12-15"
	LocatorDOM    LocatorKind = "dom"    // value is a DOM path
	LocatorAnchor LocatorKind = "anchor" // value is a format-internal anchor, e.g. a DOCX bookmark
)

// Locator is a format-internal locator, a separate location system independent
// of page number and rectangle.
type Locator struct {
	Kind  LocatorKind `json:"kind"`
	Value string      `json:"value"`
}
