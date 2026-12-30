package owl

import (
	"errors"
	"fmt"
)

// Region filters a parsed document to the content intersecting one page
// region, using the same page-local pt coordinates (top-left origin) as
// provenance BBoxes and the debug view. Crop semantics: any node whose
// provenance rectangle overlaps the region is kept with its full text (no
// mid-node clipping); containers survive when any descendant survives;
// export-hidden layers (furniture/background/invisible/notes) are dropped.
// It returns a new Document; the input is not modified. Diagnostics and media
// metadata carry over.
func Region(doc *Document, page int, r Rect) (*Document, error) {
	if doc == nil {
		return nil, ErrEmptySource
	}
	if len(doc.Pages) == 0 {
		return nil, errors.New("document has no page facts (region extraction needs paginated provenance)")
	}
	if page < 1 || page > len(doc.Pages) {
		return nil, fmt.Errorf("page %d out of range (document has %d pages)", page, len(doc.Pages))
	}

	keep := make([]bool, len(doc.Nodes))
	var visit func(id NodeID) bool
	visit = func(id NodeID) bool {
		n := doc.Node(id)
		if n == nil {
			return false
		}
		kept := false
		for _, c := range n.Children {
			if visit(c) {
				kept = true
			}
		}
		if !kept {
			kept = nodeInRegion(n, page, r)
		}
		keep[id] = kept
		return kept
	}
	visit(doc.Root)
	keep[doc.Root] = true

	out := &Document{
		Schema:      doc.Schema,
		Format:      doc.Format,
		Pages:       doc.Pages,
		Media:       doc.Media,
		Diagnostics: doc.Diagnostics,
	}
	out.Source = doc.Source
	remap := make([]NodeID, len(doc.Nodes))
	for id := range remap {
		remap[id] = -1
	}
	for id, n := range doc.Nodes {
		if !keep[id] {
			continue
		}
		cp := *n
		cp.Children = nil
		remap[id] = NodeID(len(out.Nodes))
		out.Nodes = append(out.Nodes, &cp)
	}
	for id, cp := range out.Nodes {
		src := doc.Nodes[id]
		for _, c := range src.Children {
			if rc := remap[c]; rc >= 0 {
				cp.Children = append(cp.Children, rc)
			}
		}
		cp.Parent = remap[src.Parent]
	}
	out.Root = remap[doc.Root]
	return out, nil
}

// nodeInRegion reports whether a node is content of the page inside the
// region. Nodes on the page without a provenance rectangle are kept
// (inclusive: geometry cannot exclude them); export-hidden layers are
// dropped regardless of geometry.
func nodeInRegion(n *Node, page int, r Rect) bool {
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return false
	}
	for _, p := range n.Prov {
		if p.Page != page {
			continue
		}
		if p.BBox == nil {
			return true
		}
		if rectsOverlap(*p.BBox, r) {
			return true
		}
	}
	return false
}

// rectsOverlap reports axis-aligned intersection (touching edges count).
func rectsOverlap(a, b Rect) bool {
	return a.X0 <= b.X1 && b.X0 <= a.X1 && a.Y0 <= b.Y1 && b.Y0 <= a.Y1
}
