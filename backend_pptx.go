package owl

import (
	"context"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/pptx"
)

// parsePPTX projects a presentation into IR: one container node per slide, with
// placeholder title, body, lists, tables and pictures under it; speaker notes go
// to the notes layer.
func parsePPTX(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	pkg, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		return err
	}
	paths, err := pptx.Read(pkg)
	if err != nil {
		return err
	}
	// Slide canvas geometry (p:sldSz): one page fact per slide, so PDF export
	// reflows onto the slide size (16:9 decks stop becoming A4 documents).
	if w, h, ok := pptx.SlideSize(pkg); ok {
		for range paths {
			doc.Pages = append(doc.Pages, Page{Width: w, Height: h})
		}
	}

	seenNotes := map[string]bool{} // shared notesSlide attaches only to the first page seen
	for i, path := range paths {
		if err := projectPPTXSlide(ctx, doc, pkg, path, i+1, opts, seenNotes); err != nil {
			return err
		}
	}
	if opts.recursion != nil {
		if err := projectOOXMLAttachments(ctx, doc, pkg, "pptx", opts); err != nil {
			return err
		}
	}
	return nil
}

// projectPPTXSlide projects one slide (path, 1-based slideNum) into doc as a
// GroupSlide root child. Shared by parsePPTX and StreamPPTX.
func projectPPTXSlide(ctx context.Context, doc *Document, pkg *ooxml.Package, path string, slideNum int, opts parseOptions, seenNotes map[string]bool) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	groupID := doc.NewNode()
	group := doc.Node(groupID)
	group.Layer = LayerBody
	group.Type = LabelGroup
	group.Group = &Group{Kind: GroupSlide, Label: "slide-" + strconv.Itoa(slideNum)}
	group.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "slide:" + strconv.Itoa(slideNum)}}}}
	doc.AddChild(doc.Root, groupID)

	slide := pptx.ReadSlide(pkg, path)
	proj := pptxProjector{doc: doc, parent: groupID, ctx: ctx, store: opts.store, pkg: pkg, media: map[string]int{}, slide: slideNum}
	titleDone := false
	for _, sh := range slide.Shapes {
		proj.box = sh.Box
		switch {
		case sh.Image != "":
			proj.picture(sh.Image)
		case sh.Table != nil:
			proj.table(sh.Table)
		case sh.Chart != nil:
			proj.chart(sh.Chart)
		default:
			proj.textShape(sh, &titleDone)
		}
	}
	// Notes: when the same notesSlide part is referenced by multiple slides,
	// attach it only to the first page seen.
	if slide.Notes != "" && !seenNotes[normalizeNotePath(pkg, path)] {
		seenNotes[normalizeNotePath(pkg, path)] = true
		notesID := doc.NewNode()
		n := doc.Node(notesID)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = slide.Notes
		n.Attrs = Attrs{"pptx.notes": true}
		doc.AddChild(groupID, notesID)
	}
	return nil
}

// normalizeNotePath returns the normalized notesSlide path for a slide part.
// Falls back to the slide path on read failure to keep the dedup key stable.
func normalizeNotePath(pkg *ooxml.Package, slidePath string) string {
	rel, ok := pkg.RelsOf(slidePath).First("notesSlide")
	if !ok || rel.External {
		return slidePath
	}
	return ooxml.NormalizeName(rel.Target)
}

// pptxProjector holds per-slide projection context.
type pptxProjector struct {
	doc    *Document
	parent NodeID
	ctx    context.Context
	store  ResourceStore
	pkg    *ooxml.Package
	media  map[string]int // package path -> Media index (same image referenced multiple times shares one entry)
	slide  int            // 1-based slide number for shape provenance
	box    *pptx.Geom     // bounding box of the shape being projected (nil when absent)
}

// shapeProv builds the provenance of a node created for the shape being
// projected: the slide page plus the shape's bounding box (nil when the shape
// carries no geometry).
func (pj *pptxProjector) shapeProv() []Provenance {
	if pj.box == nil {
		return nil
	}
	return []Provenance{{Page: pj.slide, BBox: &Rect{
		X0: pj.box.X, Y0: pj.box.Y, X1: pj.box.X + pj.box.W, Y1: pj.box.Y + pj.box.H,
	}}}
}

// textShape projects a text box: title placeholder or regular body, including bullet paragraphs.
func (pj *pptxProjector) textShape(sh pptx.Shape, titleDone *bool) {
	if len(sh.Paras) == 0 {
		return
	}
	// First title placeholder -> title node.
	if sh.IsTitle() && !*titleDone {
		var lines []string
		var links []string
		for _, para := range sh.Paras {
			lines = append(lines, para.Text)
			links = append(links, para.Links...)
		}
		text := strings.Join(lines, "\n")
		if strings.TrimSpace(text) == "" {
			return
		}
		*titleDone = true
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelTitle
		n.Level = 1
		n.Text = text
		n.Links = dedupeStrings(links)
		n.Prov = pj.shapeProv()
		n.Style = joinParaStyle(uniformParaFmt(sh.Paras), uniformAlign(sh.Paras))
		if sh.Anchor != "" {
			n.Attrs = Attrs{"pptx.anchor": sh.Anchor}
		}
		pj.doc.AddChild(pj.parent, id)
		return
	}

	// Project paragraphs one by one: bullet paragraphs become list items
	// (consecutive ones share one container, split when the ordered flag
	// changes), the rest merge into one body node.
	var list NodeID
	var listOrdered, hasList bool
	var plain []string
	var plainParas []pptx.Para
	var plainLinks []string
	for _, para := range sh.Paras {
		if strings.TrimSpace(para.Text) == "" {
			continue
		}
		if para.Bullet {
			if !hasList || listOrdered != para.Ordered {
				list = pj.newList(para.Ordered)
				listOrdered, hasList = para.Ordered, true
			}
			pj.listItem(list, para, sh.Anchor)
		} else {
			plain = append(plain, para.Text)
			plainParas = append(plainParas, para)
			plainLinks = append(plainLinks, para.Links...)
		}
	}
	if len(plain) > 0 {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelText
		n.Text = strings.Join(plain, "\n")
		n.Links = dedupeStrings(plainLinks)
		n.Prov = pj.shapeProv()
		n.Style = joinParaStyle(uniformParaFmt(plainParas), uniformAlign(plainParas))
		if sh.Anchor != "" {
			n.Attrs = Attrs{"pptx.anchor": sh.Anchor}
		}
		pj.doc.AddChild(pj.parent, id)
	}
}

// uniformAlign returns the common IR alignment when every non-empty paragraph
// declares the same one; empty when none declares alignment or the values
// differ (a joined node cannot express per-paragraph alignment).
func uniformAlign(paras []pptx.Para) string {
	var out string
	for _, p := range paras {
		if strings.TrimSpace(p.Text) == "" {
			continue
		}
		a := alignStyle(p.Align)
		if a == "" {
			continue
		}
		if out == "" {
			out = a
		} else if out != a {
			return ""
		}
	}
	return out
}

// joinParaStyle combines uniform paragraph character formatting with an
// alignment token into one node-level Style (nil when neither applies).
func joinParaStyle(f *pptx.ParaFmt, align string) *Style {
	var st *Style
	if f != nil {
		st = &Style{FontSize: f.FontSize, FontName: f.FontName}
		if f.Bold != nil {
			st.Bold = *f.Bold
		}
		if f.Italic != nil {
			st.Italic = *f.Italic
		}
		if f.Color != "" {
			st.Color = "#" + f.Color
		}
		if *st == (Style{}) {
			st = nil
		}
	}
	if a := alignStyle(align); a != "" {
		if st == nil {
			st = &Style{}
		}
		st.Align = a
	} else if f != nil && f.Align != "" {
		// Alignment inherited through the placeholder chain.
		if st == nil {
			st = &Style{}
		}
		st.Align = alignStyle(f.Align)
	}
	return st
}

// uniformParaFmt collapses per-paragraph formatting of a joined node: every
// paragraph must declare the same character formatting (alignment is
// handled separately through uniformAlign).
func uniformParaFmt(paras []pptx.Para) *pptx.ParaFmt {
	var out *pptx.ParaFmt
	for _, p := range paras {
		if strings.TrimSpace(p.Text) == "" {
			continue
		}
		if p.Style == nil {
			return nil // an undeclared paragraph clears the joined style
		}
		cp := *p.Style
		cp.Align = ""
		if out == nil {
			out = &cp
			continue
		}
		if !out.Equal(cp) {
			return nil
		}
	}
	if out == nil || !out.Has() {
		return nil
	}
	out.Align = ""
	return out
}

// newList creates a list container under the current slide; ordered records
// the a:buAutoNum bullet form in both the format-specific and the canonical
// ordering flag the exporters read.
func (pj *pptxProjector) newList(ordered bool) NodeID {
	id := pj.doc.NewNode()
	g := pj.doc.Node(id)
	g.Layer = LayerBody
	g.Type = LabelGroup
	g.Group = &Group{Kind: GroupList}
	g.Attrs = Attrs{"pptx.ordered": ordered, "md.ordered": ordered}
	g.Prov = pj.shapeProv()
	pj.doc.AddChild(pj.parent, id)
	return id
}

// listItem projects a list item, recording level in attributes. anchor is
// the shape's vertical text anchor (a:bodyPr), projected as an attribute.
func (pj *pptxProjector) listItem(list NodeID, para pptx.Para, anchor string) {
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelListItem
	n.Text = para.Text
	n.Links = para.Links
	if para.Level > 0 {
		n.Attrs = Attrs{"pptx.level": para.Level}
	}
	n.Style = joinParaStyle(uniformParaFmt([]pptx.Para{para}), alignStyle(para.Align))
	if anchor != "" {
		if n.Attrs == nil {
			n.Attrs = Attrs{}
		}
		n.Attrs["pptx.anchor"] = anchor
	}
	pj.doc.AddChild(list, id)
}

// table projects a table: gridSpan maps directly, hMerge/vMerge cells become
// empty placeholders, returns the new node ID.
func (pj *pptxProjector) table(t *pptx.Table) NodeID {
	td := &TableData{}
	for _, row := range t.Rows {
		cells := make([]Cell, len(row.Cells))
		for i, c := range row.Cells {
			oc := Cell{Text: c.Text}
			if c.Span > 1 {
				oc.ColSpan = c.Span
			}
			oc.Links = c.Links
			cells[i] = oc
		}
		td.Cells = append(td.Cells, cells)
	}
	td.Rows = len(td.Cells)
	for _, row := range td.Cells {
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
	}
	// hMerge: merged into left cell -> add span to left cell, clear this cell.
	// vMerge: merged into upper cell -> add span to upper cell, clear this cell.
	for ri, row := range t.Rows {
		ci := 0 // expanded column position
		for _, c := range row.Cells {
			tdIdx := ci
			if tdIdx < len(td.Cells[ri]) {
				if c.HMerge && tdIdx > 0 {
					td.Cells[ri][tdIdx-1].ColSpan += c.Span
					td.Cells[ri][tdIdx] = Cell{}
				}
				if c.VMerge && ri > 0 && tdIdx < len(td.Cells[ri-1]) {
					td.Cells[ri-1][tdIdx].RowSpan++
					td.Cells[ri][tdIdx] = Cell{}
				}
			}
			ci += c.Span
		}
	}

	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelTable
	n.Table = td
	n.Prov = pj.shapeProv()
	pj.doc.AddChild(pj.parent, id)
	return id
}

// chart projects a chart: title as a body node (with pptx.part=chart.title),
// data series as a table node (with pptx.part=chart), marking the first row as
// header.
func (pj *pptxProjector) chart(ch *pptx.Chart) {
	if ch.Title != "" {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelText
		n.Text = ch.Title
		n.Attrs = Attrs{"pptx.part": "chart.title"}
		n.Prov = pj.shapeProv()
		pj.doc.AddChild(pj.parent, id)
	}
	if ch.Table != nil {
		id := pj.table(ch.Table)
		n := pj.doc.Node(id)
		markHeaderRow(n.Table)
		n.Attrs = Attrs{"pptx.part": "chart"}
	}
}

// picture registers media and creates a picture node.
func (pj *pptxProjector) picture(ref string) {
	if idx, ok := pj.media[ref]; ok {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelPicture
		n.Media = &MediaRef{Index: idx}
		n.Prov = pj.shapeProv()
		pj.doc.AddChild(pj.parent, id)
		return
	}
	idx := len(pj.doc.Media)
	m := Media{Ref: ref}
	if data, err := pj.pkg.Part(ref); err == nil {
		storeMedia(pj.ctx, pj.store, &m, ref, data)
	}
	pj.media[ref] = idx
	pj.doc.Media = append(pj.doc.Media, m)

	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: idx}
	n.Prov = pj.shapeProv()
	pj.doc.AddChild(pj.parent, id)
}
