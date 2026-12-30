package owl

// SchemaVersion is the IR schema version, incremented on breaking changes.
const SchemaVersion = 1

// Document is the parse result: node tree + page facts + media index + format extensions.
type Document struct {
	Schema int     `json:"schema"`          // SchemaVersion
	Source Source  `json:"source"`          // file name, MIME, size, digest
	Format Format  `json:"format"`          // backend identifier actually used
	Root   NodeID  `json:"root"`            // root node, virtual container
	Nodes  []*Node `json:"nodes"`           // node pool; index is the NodeID
	Pages  []Page  `json:"pages,omitempty"` // set only for paginated formats
	Media  []Media `json:"media,omitempty"` // metadata for images and attachments
	Ext    Ext     `json:"ext,omitempty"`   // format-specific extensions, set only by the matching backend
	// Diagnostics holds observable parse events (recovery attempts, OCR use,
	// skipped or partially failed content). They are kept separate from the
	// node tree and never appear in content exports.
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
	// Styles is the document-level styles dictionary (wire artifact): cells
	// whose format record is shared carry a StyleRef index into it. Populated
	// by MarshalJSON when two or more cells share a format; resolved and
	// cleared by UnmarshalJSON.
	Styles []CellFormat `json:"styles,omitempty"`
}

// Node returns the node at index id in the node pool, or nil if out of range.
func (d *Document) Node(id NodeID) *Node {
	if id < 0 || int(id) >= len(d.Nodes) {
		return nil
	}
	return d.Nodes[id]
}

// NewNode appends an empty node to the node pool and returns its ID.
func (d *Document) NewNode() NodeID {
	d.Nodes = append(d.Nodes, &Node{ID: NodeID(len(d.Nodes))})
	return NodeID(len(d.Nodes) - 1)
}

// AddChild appends child as a child of parent and fills in the child's ID and Parent fields.
func (d *Document) AddChild(parent, child NodeID) {
	p, c := d.Node(parent), d.Node(child)
	if p == nil || c == nil {
		return
	}
	c.ID, c.Parent = child, parent
	p.Children = append(p.Children, child)
}

// Ext holds format-specific extensions in separate slots; only the matching backend fills its slot.
type Ext struct {
	PDF      *PDFExt      `json:"pdf,omitempty"`
	Workbook *WorkbookExt `json:"workbook,omitempty"`
	Slides   *SlidesExt   `json:"slides,omitempty"`
}

// PDFExt is the PDF-specific extension slot.
type PDFExt struct{}

// WorkbookExt is the spreadsheet-specific extension slot.
type WorkbookExt struct{}

// SlidesExt is the presentation-specific extension slot.
type SlidesExt struct{}
