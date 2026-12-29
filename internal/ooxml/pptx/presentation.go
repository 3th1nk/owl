// Package pptx provides a PPTX (PresentationML) reader: slide order, slide
// shapes (placeholders/text/tables/images/charts/SmartArt), and speaker notes.
// Ported semantics reference craft-libs/craft-pptx (MIT OR Apache-2.0), see
// NOTICE; does not include layout/master placeholder fallback inheritance or animations.
package pptx

import (
	"fmt"
	"strconv"
	"strings"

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

	// Box is the shape's axis-aligned bounding box on the slide in pt (a:xfrm
	// off/ext mapped through enclosing group child-space transforms; placeholder
	// geometry inherited from the layout/master counts). Rotation is not
	// applied: the unrotated frame is recorded.
	Box *Geom
	// Anchor is the vertical text anchor of the text body (a:bodyPr@anchor,
	// inherited from the layout/master placeholder): "t", "ctr" or "b";
	// "" when undeclared or not a text shape.
	Anchor string
}

// Geom is a rectangle in pt: position of the top-left corner and extent.
type Geom struct {
	X, Y, W, H float64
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
	Bullet  bool     // a:buChar / a:buAutoNum present
	Ordered bool     // bullet is a:buAutoNum (auto-numbered); false for character bullets
	Level   int      // indentation level, 0-based
	Align   string   // direct a:pPr algn val ("" when undeclared; mapped to IR Align by the projector)
	Style   *ParaFmt // formatting resolved through the lstStyle/txStyles chain (nil when nothing declared)
	Links   []string // hyperlink targets from a:hlinkClick, deduped in document order
}

// TCell is a table cell: gridSpan and hMerge/vMerge merge flags.
type TCell struct {
	Text   string
	Span   int      // gridSpan, default 1
	HMerge bool     // horizontally merged into the cell on the left
	VMerge bool     // vertically merged into the cell above
	Links  []string // hyperlink targets from the cell's paragraphs, deduped in document order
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
	paths, _, _, _, err := readPresentation(p)
	return paths, err
}

// SlideSize returns the slide canvas size in pt from p:sldSz (EMU / 12700);
// ok is false when the element is missing or implausible.
func SlideSize(p *ooxml.Package) (w, h float64, ok bool) {
	_, w, h, ok, _ = readPresentation(p)
	return w, h, ok
}

// readPresentation parses presentation.xml once: the slide order and the slide
// size (sizeOk reports a plausible p:sldSz).
func readPresentation(p *ooxml.Package) (slidePaths []string, w, h float64, sizeOk bool, err error) {
	main := "ppt/presentation.xml"
	if target, found := p.ByKind(p.RootRels(), "officeDocument"); found {
		main = target
	}
	data, err := p.Part(main)
	if err != nil {
		return nil, 0, 0, false, fmt.Errorf("pptx: %w", err)
	}
	root, _ := ooxml.ParseTree(data)
	rels := p.RelsOf(main)

	seen := map[string]bool{}
	for _, lst := range root.ChildrenOf("sldIdLst") {
		for _, id := range lst.ChildrenOf("sldId") {
			rid := id.Attr("id")
			rel, found := rels.ByID(rid)
			if !found || rel.External {
				continue
			}
			key := ooxml.NormalizeName(rel.Target)
			if seen[key] {
				continue
			}
			seen[key] = true
			slidePaths = append(slidePaths, rel.Target)
		}
	}
	for _, sz := range root.ChildrenOf("sldSz") {
		cx, errC := strconv.ParseFloat(strings.TrimSpace(sz.Attr("cx")), 64)
		cy, errH := strconv.ParseFloat(strings.TrimSpace(sz.Attr("cy")), 64)
		// Implausible sizes (negative, zero, over 100in) are treated as absent;
		// PowerPoint's own maximum slide size is 56in (914400 EMU per inch).
		if errC != nil || errH != nil || cx <= 0 || cy <= 0 || cx > 91440000 || cy > 91440000 {
			continue
		}
		w, h, sizeOk = cx/12700, cy/12700, true
	}
	return slidePaths, w, h, sizeOk, nil
}
