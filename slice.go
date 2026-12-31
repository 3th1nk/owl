package owl

import (
	"errors"
	"fmt"
)

// SliceManifestKind is the Kind value of a slice manifest. A manifest is a
// transfer contract between the exporter (CLI or business layer) and
// lazy-loading viewers; it is not part of the IR schema.
const SliceManifestKind = "owl-slice-manifest"

// SliceKind classifies how a document splits into slices. Sliced formats
// yield one slice per unit (worksheet, slide, page or chapter); flow
// documents are a single slice.
type SliceKind string

// Built-in slice kinds.
const (
	SliceKindNone     SliceKind = "none"     // flow document: exactly one slice
	SliceKindSheets   SliceKind = "sheets"   // one slice per worksheet group
	SliceKindSlides   SliceKind = "slides"   // one slice per slide group
	SliceKindPages    SliceKind = "pages"    // one slice per page (PDF/OFD)
	SliceKindChapters SliceKind = "chapters" // one slice per chapter group (EPUB)
)

// SliceEntry describes one slice in a manifest. File and Bytes are transfer
// hints: the API leaves them empty and the exporter fills them (the CLI
// defaults to slice-<i>.json next to the manifest).
type SliceEntry struct {
	ID     string  `json:"id"`              // "sheet-1" / "slide-3" / "doc"
	Label  string  `json:"label,omitempty"` // worksheet name or slide label
	File   string  `json:"file,omitempty"`  // payload location, relative to the manifest
	Bytes  int64   `json:"bytes,omitempty"` // encoded payload size
	Width  float64 `json:"width,omitempty"` // page width in pt (slide slices with canvas facts)
	Height float64 `json:"height,omitempty"`
}

// SliceManifest describes the slice layout of a document. Each entry payload
// is a standalone IR document (same schema version), so a viewer can load
// slices on demand.
type SliceManifest struct {
	Kind    string       `json:"kind"`    // SliceManifestKind
	Schema  int          `json:"schema"`  // IR schema version of the payloads
	Format  Format       `json:"format"`  // backend identifier of the source parse
	Source  Source       `json:"source"`  // source file facts
	Slices  SliceKind    `json:"slices"`  // how the document splits
	Entries []SliceEntry `json:"entries"` // one entry per slice, in document order
}

// ErrSliceRange reports a slice index outside the document's slice count.
var ErrSliceRange = errors.New("owl: slice index out of range")

// sliceGroupKind maps a root child's group kind to its slice kind (none for
// non-slice containers).
func sliceGroupKind(n *Node) SliceKind {
	if n == nil || n.Group == nil {
		return SliceKindNone
	}
	switch n.Group.Kind {
	case GroupSheet:
		return SliceKindSheets
	case GroupSlide:
		return SliceKindSlides
	case GroupChapter:
		return SliceKindChapters
	}
	return SliceKindNone
}

// sliceRoots reports the slice kind, the root-level group node per slice, and
// non-group root children that ride along with slice 0 (e.g. the EPUB book
// title node) so export stays lossless.
func sliceRoots(doc *Document) (SliceKind, []NodeID, []NodeID) {
	kind := SliceKindNone
	var roots, extras []NodeID
	root := doc.Node(doc.Root)
	if root == nil {
		return kind, nil, nil
	}
	for _, c := range root.Children {
		n := doc.Node(c)
		if n == nil {
			continue
		}
		k := sliceGroupKind(n)
		if k == SliceKindNone {
			extras = append(extras, c)
			continue
		}
		if kind == SliceKindNone {
			kind = k
		}
		if k == kind {
			roots = append(roots, c)
		} else {
			extras = append(extras, c)
		}
	}
	return kind, roots, extras
}

// nodeProvPage resolves the first positive page number in a node's
// provenance or its descendants' (group containers carry none themselves).
func nodeProvPage(doc *Document, n *Node) int {
	if n == nil {
		return 0
	}
	for _, p := range n.Prov {
		if p.Page > 0 {
			return p.Page
		}
	}
	for _, c := range n.Children {
		if p := nodeProvPage(doc, doc.Node(c)); p > 0 {
			return p
		}
	}
	return 0
}

// pageSlicePlan buckets root children by 1-based page provenance for
// fixed-layout page documents (PDF/OFD). ok is false when the document is not
// page-sliced or when provenance page numbers fall outside its page facts
// (e.g. a WithPages selection whose original page numbers exceed the selected
// count). Nodes without page provenance join the first slice.
func pageSlicePlan(doc *Document) (groups [][]NodeID, ok bool) {
	if doc == nil || (doc.Format != FormatPDF && doc.Format != FormatOFD) || len(doc.Pages) == 0 {
		return nil, false
	}
	root := doc.Node(doc.Root)
	if root == nil {
		return nil, false
	}
	groups = make([][]NodeID, len(doc.Pages))
	for _, id := range root.Children {
		n := doc.Node(id)
		if n == nil {
			continue
		}
		p := nodeProvPage(doc, n)
		if p <= 0 {
			p = 1
		}
		if p > len(doc.Pages) {
			return nil, false
		}
		groups[p-1] = append(groups[p-1], id)
	}
	return groups, true
}

// SliceCount returns the number of slices the document splits into: one per
// worksheet/slide group, one per page for PDF/OFD documents, or exactly one
// for other flow documents.
func SliceCount(doc *Document) int {
	if doc == nil {
		return 0
	}
	if groups, ok := pageSlicePlan(doc); ok {
		return len(groups)
	}
	kind, roots, _ := sliceRoots(doc)
	if kind == SliceKindNone {
		return 1
	}
	return len(roots)
}

// Manifest builds the slice manifest of the document. Entries carry IDs,
// labels and slide canvas/page facts; transfer hints (File/Bytes) stay empty
// for the exporter to fill.
func Manifest(doc *Document) SliceManifest {
	m := SliceManifest{
		Kind:   SliceManifestKind,
		Schema: SchemaVersion,
		Format: doc.Format,
		Source: doc.Source,
	}
	if groups, ok := pageSlicePlan(doc); ok {
		m.Slices = SliceKindPages
		for i := range groups {
			e := SliceEntry{
				ID:    fmt.Sprintf("page-%d", i+1),
				Label: fmt.Sprintf("Page %d", i+1),
			}
			if i < len(doc.Pages) {
				e.Width, e.Height = doc.Pages[i].Width, doc.Pages[i].Height
			}
			m.Entries = append(m.Entries, e)
		}
		return m
	}
	kind, roots, _ := sliceRoots(doc)
	m.Slices = kind
	if kind == SliceKindNone {
		m.Entries = []SliceEntry{{ID: "doc"}}
		return m
	}
	// Entry IDs use the singular unit name ("sheet-1", "slide-1", "chapter-1").
	unit := "doc"
	switch kind {
	case SliceKindSheets:
		unit = "sheet"
	case SliceKindSlides:
		unit = "slide"
	case SliceKindChapters:
		unit = "chapter"
	}
	for i, id := range roots {
		n := doc.Node(id)
		e := SliceEntry{
			ID:    fmt.Sprintf("%s-%d", unit, i+1),
			Label: n.Group.Label,
		}
		if kind == SliceKindSlides && i < len(doc.Pages) {
			e.Width, e.Height = doc.Pages[i].Width, doc.Pages[i].Height
		}
		m.Entries = append(m.Entries, e)
	}
	return m
}

// Slice extracts slice i as a standalone document: a fresh node pool
// containing only that unit's subtree (re-parented under a virtual root),
// its media remapped, and slide and page slices carrying their page fact.
// The result shares no mutable state with the source document. Flow
// documents have exactly one slice (i == 0), a full copy. i out of range
// returns nil.
func Slice(doc *Document, i int) *Document {
	if doc == nil {
		return nil
	}
	if groups, ok := pageSlicePlan(doc); ok {
		if i < 0 || i >= len(groups) {
			return nil
		}
		return newSliceBuilder(doc).extractPage(groups[i], doc.Pages[i])
	}
	kind, roots, extras := sliceRoots(doc)
	switch kind {
	case SliceKindSheets, SliceKindSlides, SliceKindChapters:
		if i < 0 || i >= len(roots) {
			return nil
		}
		return newSliceBuilder(doc).extract(kind, roots, extras, i)
	default:
		if i != 0 {
			return nil
		}
		return cloneDocument(doc)
	}
}

// SliceJSON encodes slice i as IR JSON (same schema, self-contained). Flow
// documents have exactly one slice (i == 0), equivalent to MarshalJSON of
// the whole document.
func SliceJSON(doc *Document, i int) ([]byte, error) {
	if doc == nil {
		return nil, ErrEmptySource
	}
	if groups, ok := pageSlicePlan(doc); ok {
		if i < 0 || i >= len(groups) {
			return nil, ErrSliceRange
		}
		return MarshalJSON(newSliceBuilder(doc).extractPage(groups[i], doc.Pages[i]))
	}
	kind, roots, extras := sliceRoots(doc)
	if kind == SliceKindNone {
		if i != 0 {
			return nil, ErrSliceRange
		}
		return MarshalJSON(doc)
	}
	if i < 0 || i >= len(roots) {
		return nil, ErrSliceRange
	}
	return MarshalJSON(newSliceBuilder(doc).extract(kind, roots, extras, i))
}

// sliceBuilder projects one slice of a source document into a fresh
// document, remapping node pool and media indices.
type sliceBuilder struct {
	src      *Document
	out      *Document
	idmap    map[NodeID]NodeID // source node ID -> slice node ID
	srcIDs   []NodeID          // slice node ID -> source node ID
	mediamap map[int]int       // source media index -> slice media index
}

func newSliceBuilder(doc *Document) *sliceBuilder {
	return &sliceBuilder{src: doc, mediamap: map[int]int{}}
}

// extract projects the index-th group of roots into a fresh document.
func (b *sliceBuilder) extract(kind SliceKind, roots, extras []NodeID, index int) *Document {
	srcRoot := b.src.Node(b.src.Root)
	outRoot := &Node{ID: 0, Type: srcRoot.Type, Layer: srcRoot.Layer}
	if srcRoot.Group != nil {
		g := *srcRoot.Group
		outRoot.Group = &g
	}
	b.out = &Document{
		Schema: SchemaVersion,
		Source: b.src.Source,
		Format: b.src.Format,
		Root:   0,
		Ext:    b.src.Ext,
		Nodes:  []*Node{outRoot},
	}
	b.srcIDs = []NodeID{b.src.Root}
	b.idmap = map[NodeID]NodeID{b.src.Root: 0}

	// Breadth-first walk of the slice's subtree, assigning slice IDs in
	// stable order. Slice 0 additionally carries the non-group root children
	// (see sliceRoots).
	queue := []NodeID{roots[index]}
	if index == 0 {
		queue = append(queue, extras...)
	}
	for head := 0; head < len(queue); head++ {
		b.visit(queue[head])
		for _, c := range b.src.Node(queue[head]).Children {
			if b.src.Node(c) != nil && b.idmap[c] == 0 {
				queue = append(queue, c)
			}
		}
	}

	// Link fixup: parent/children point into the slice pool now that all
	// IDs are assigned.
	for id := 1; id < len(b.out.Nodes); id++ {
		src := b.src.Node(b.srcIDs[id])
		n := b.out.Nodes[id]
		n.Parent = b.idmap[src.Parent]
		for _, c := range src.Children {
			if m, ok := b.idmap[c]; ok {
				n.Children = append(n.Children, m)
			}
		}
	}
	// Root children follow source order: non-group extras (slice 0 only),
	// then the slice's own group.
	outRoot = b.out.Nodes[0]
	if index == 0 {
		for _, c := range extras {
			if m, ok := b.idmap[c]; ok {
				outRoot.Children = append(outRoot.Children, m)
			}
		}
	}
	if m, ok := b.idmap[roots[index]]; ok {
		outRoot.Children = append(outRoot.Children, m)
	}

	if kind == SliceKindSlides && index < len(b.src.Pages) {
		b.out.Pages = []Page{b.src.Pages[index]}
	}
	return b.out
}

// extractPage projects a set of root children (all belonging to one page) into
// a fresh document carrying a single page fact.
func (b *sliceBuilder) extractPage(roots []NodeID, page Page) *Document {
	srcRoot := b.src.Node(b.src.Root)
	outRoot := &Node{ID: 0, Type: srcRoot.Type, Layer: srcRoot.Layer}
	if srcRoot.Group != nil {
		g := *srcRoot.Group
		outRoot.Group = &g
	}
	b.out = &Document{
		Schema: SchemaVersion,
		Source: b.src.Source,
		Format: b.src.Format,
		Root:   0,
		Ext:    b.src.Ext,
		Pages:  []Page{page},
		Nodes:  []*Node{outRoot},
	}
	b.srcIDs = []NodeID{b.src.Root}
	b.idmap = map[NodeID]NodeID{b.src.Root: 0}

	queue := append([]NodeID(nil), roots...)
	for head := 0; head < len(queue); head++ {
		b.visit(queue[head])
		for _, c := range b.src.Node(queue[head]).Children {
			if _, ok := b.idmap[c]; !ok && b.src.Node(c) != nil {
				queue = append(queue, c)
			}
		}
	}
	for id := 1; id < len(b.out.Nodes); id++ {
		src := b.src.Node(b.srcIDs[id])
		n := b.out.Nodes[id]
		n.Parent = b.idmap[src.Parent]
		for _, c := range src.Children {
			if m, ok := b.idmap[c]; ok {
				n.Children = append(n.Children, m)
			}
		}
	}
	outRoot = b.out.Nodes[0]
	for _, r := range roots {
		if m, ok := b.idmap[r]; ok {
			outRoot.Children = append(outRoot.Children, m)
		}
	}
	return b.out
}

// visit projects one source node into the slice pool (without links; the
// fixup pass in extract fills parent/children once IDs are final).
func (b *sliceBuilder) visit(old NodeID) {
	n := b.src.Node(old)
	id := NodeID(len(b.out.Nodes))
	b.idmap[old] = id
	b.srcIDs = append(b.srcIDs, old)
	out := &Node{
		ID:    id,
		Type:  n.Type,
		Layer: n.Layer,
		Text:  n.Text,
		Level: n.Level,
	}
	if n.Group != nil {
		g := *n.Group
		out.Group = &g
	}
	if n.Style != nil {
		st := *n.Style
		out.Style = &st
	}
	out.Table = cloneTable(n.Table)
	out.Media = b.remapMedia(n.Media)
	out.Links = append([]string(nil), n.Links...)
	out.Prov = cloneProv(n.Prov)
	out.Attrs = cloneAttrs(n.Attrs)
	b.out.Nodes = append(b.out.Nodes, out)
}

// remapMedia translates a source MediaRef into the slice's media index,
// appending the referenced metadata on first use.
func (b *sliceBuilder) remapMedia(ref *MediaRef) *MediaRef {
	if ref == nil {
		return nil
	}
	idx, ok := b.mediamap[ref.Index]
	if !ok {
		idx = len(b.out.Media)
		b.mediamap[ref.Index] = idx
		if ref.Index < len(b.src.Media) {
			b.out.Media = append(b.out.Media, b.src.Media[ref.Index])
		}
	}
	out := *ref
	out.Index = idx
	return &out
}

// cloneTable deep-copies a cell grid, decoupling styles, borders, attrs and
// nested tables from the source document.
func cloneTable(td *TableData) *TableData {
	if td == nil {
		return nil
	}
	out := &TableData{Rows: td.Rows, Cols: td.Cols}
	if td.Cells != nil {
		out.Cells = make([][]Cell, len(td.Cells))
		for i, row := range td.Cells {
			out.Cells[i] = make([]Cell, len(row))
			for j := range row {
				out.Cells[i][j] = cloneCell(row[j])
			}
		}
	}
	return out
}

// cloneCell deep-copies one cell.
func cloneCell(c Cell) Cell {
	if c.Style != nil {
		st := *c.Style
		c.Style = &st
	}
	if c.Borders != nil {
		b := *c.Borders
		c.Borders = &b
	}
	c.StyleRef = nil
	c.Attrs = cloneAttrs(c.Attrs)
	if len(c.NestedTables) > 0 {
		nt := make([]*TableData, len(c.NestedTables))
		for i, t := range c.NestedTables {
			nt[i] = cloneTable(t)
		}
		c.NestedTables = nt
	}
	return c
}

// cloneProv copies provenance entries by value.
func cloneProv(prov []Provenance) []Provenance {
	if prov == nil {
		return nil
	}
	out := make([]Provenance, len(prov))
	for i, p := range prov {
		p.Locators = append([]Locator(nil), p.Locators...)
		out[i] = p
	}
	return out
}

// cloneAttrs copies an attribute map so slice and source never share it.
func cloneAttrs(a Attrs) Attrs {
	if a == nil {
		return nil
	}
	out := make(Attrs, len(a))
	for k, v := range a {
		out[k] = v
	}
	return out
}

// cloneDocument copies a flow document wholesale (single-slice case). Node
// IDs are preserved, so the pool clones in place without remapping.
func cloneDocument(doc *Document) *Document {
	out := &Document{
		Schema: doc.Schema,
		Source: doc.Source,
		Format: doc.Format,
		Root:   doc.Root,
		Ext:    doc.Ext,
	}
	out.Nodes = make([]*Node, len(doc.Nodes))
	for i, n := range doc.Nodes {
		if n == nil {
			continue
		}
		c := *n
		if n.Group != nil {
			g := *n.Group
			c.Group = &g
		}
		c.Style = nil
		if n.Style != nil {
			st := *n.Style
			c.Style = &st
		}
		c.Table = cloneTable(n.Table)
		if n.Media != nil {
			m := *n.Media
			c.Media = &m
		}
		c.Links = append([]string(nil), n.Links...)
		c.Prov = cloneProv(n.Prov)
		c.Attrs = cloneAttrs(n.Attrs)
		if n.Children != nil {
			c.Children = append([]NodeID(nil), n.Children...)
		}
		out.Nodes[i] = &c
	}
	if doc.Pages != nil {
		out.Pages = append([]Page(nil), doc.Pages...)
	}
	if doc.Media != nil {
		out.Media = append([]Media(nil), doc.Media...)
	}
	return out
}
