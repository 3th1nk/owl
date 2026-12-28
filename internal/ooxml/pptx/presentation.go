// Package pptx provides a PPTX (PresentationML) reader: slide order, slide
// shapes (placeholders/text/tables/images/charts/SmartArt), and speaker notes.
// Ported semantics reference craft-libs/craft-pptx (MIT OR Apache-2.0), see
// NOTICE; does not include layout/master placeholder fallback inheritance or animations.
package pptx

import (
	"fmt"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Slide is the parsed result of a single slide.
type Slide struct {
	Path   string // part path
	Shapes []Shape
	Notes  string // speaker notes text; empty if none
}

// Shape is a shape on a slide: text box (including SmartArt), image, table, or chart.
type Shape struct {
	PhType string // placeholder type (p:ph@type); empty string if no placeholder
	Idx    string // placeholder idx
	Name   string
	Paras  []Para // text box or SmartArt paragraphs
	Image  string // image part path inside the package; empty if not an image
	Table  *Table // table; nil if not a table
	Chart  *Chart // chart; nil if not a chart
}

// Chart is the title and data table of an embedded chart (DrawingML Chart).
type Chart struct {
	Title string
	Table *Table
}

// IsTitle reports whether the shape is a title placeholder (Title | CtrTitle, craft is_title semantics).
func (s *Shape) IsTitle() bool {
	return s.PhType == "title" || s.PhType == "ctrTitle"
}

// Para is a text box paragraph.
type Para struct {
	Text    string
	Bullet  bool   // a:buChar / a:buAutoNum present
	Ordered bool   // bullet is a:buAutoNum (auto-numbered); false for character bullets
	Level   int    // indentation level, 0-based
	Align   string // raw a:pPr algn val ("" when undeclared; mapped to IR Align by the projector)
}

// TCell is a table cell: gridSpan and hMerge/vMerge merge flags.
type TCell struct {
	Text   string
	Span   int  // gridSpan, default 1
	HMerge bool // horizontally merged into the cell on the left
	VMerge bool // vertically merged into the cell above
}

// TRow is a table row.
type TRow struct {
	Cells []TCell
}

// Table is a table.
type Table struct {
	Rows []TRow
}

// Read parses presentation.xml into slide order (sldIdLst + relationship
// resolution); paths are deduplicated by normalized form, preserving first
// occurrence order.
func Read(p *ooxml.Package) ([]string, error) {
	main := "ppt/presentation.xml"
	if target, ok := p.ByKind(p.RootRels(), "officeDocument"); ok {
		main = target
	}
	data, err := p.Part(main)
	if err != nil {
		return nil, fmt.Errorf("pptx: %w", err)
	}
	root, _ := ooxml.ParseTree(data)
	rels := p.RelsOf(main)

	var paths []string
	seen := map[string]bool{}
	for _, lst := range root.ChildrenOf("sldIdLst") {
		for _, id := range lst.ChildrenOf("sldId") {
			rid := id.Attr("id")
			rel, ok := rels.ByID(rid)
			if !ok || rel.External {
				continue
			}
			key := ooxml.NormalizeName(rel.Target)
			if seen[key] {
				continue
			}
			seen[key] = true
			paths = append(paths, rel.Target)
		}
	}
	return paths, nil
}
