package owl

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/assemble"
	"github.com/3th1nk/owl/internal/pdf/font"
	"github.com/3th1nk/owl/internal/pdf/interpret"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// parsePDF projects the PDF text layer into IR: expands the page tree into
// page facts, interprets content streams into glyph facts grouped into lines,
// orders reading by column, then runs structural assembly to distinguish
// header/footer, heading levels, lists, and ruled tables. With an OCR engine
// injected, scanned pages without a text layer are recognized separately and
// fed into layout/table/formula assembly.
func parsePDF(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	state, err := newPDFParseCtx(ctx, data, opts)
	if err != nil {
		return err
	}
	pdf := state.pdf
	origPages := state.origPages
	pageNums := state.pageNums
	structData := state.structData
	structTables := state.structTables
	pages := state.pages

	// First pass: interpret content streams page by page, group line facts, and detect ruled tables.
	var allLines [][]assemble.Line
	pageSizes := make([]Page, len(pages))
	pageStructTables := make([][]structTableOut, len(pages))
	pageMarkGlyphs := make([]map[int64][]interpret.Glyph, len(pages))
	ocrLines := make([][]assemble.Line, len(pages))
	digClasses := make([][]string, len(pages))
	pageAltGeom := make([]map[int][4]float64, len(pages))
	pageMediaPlacements := make([][]mediaPlacement, len(pages))
	scratches := make([]*pdfPageScratch, len(pages))
	for pi := range pages {
		pg := &pdfPageScratch{}
		if err := state.runPage(ctx, doc, pi, pg); err != nil {
			return err
		}
		scratches[pi] = pg
		pageSizes[pi] = pg.size
		pageMarkGlyphs[pi] = pg.markGlyphs
		ocrLines[pi] = pg.ocrLines
		digClasses[pi] = pg.digClasses
		pageAltGeom[pi] = pg.altGeom
		pageMediaPlacements[pi] = pg.mediaPlacements
		allLines = append(allLines, pg.rest)
	}
	doc.Pages = pageSizes
	// Structure-tree tables: rows belong to the page of their glyphs; contiguous
	// same-page row runs form separate segments (cross-page continued tables are
	// split and emitted per segment), and reading-order insertion runs per segment.
	if structTables != nil {
		pageStructTables = buildStructTablesAll(pageMarkGlyphs, structTables, pageSizes)
		for pi := range pageStructTables {
			if scratches[pi] != nil && len(scratches[pi].ruleGeom) > 0 {
				attachRuledTableGeometry(pageStructTables[pi], scratches[pi].ruleGeom, pageSizes[pi].Height)
			}
		}
	}
	// /Alt geometry: OBJR /Obj object number <-> image placement bbox (collected in the page loop).
	if structData != nil {
		for _, it := range structData.AltItems {
			if !it.HasObj {
				continue
			}
			for pi := range pageAltGeom {
				if pageAltGeom[pi] == nil {
					continue
				}
				if bbox, ok := pageAltGeom[pi][it.Obj.Num]; ok {
					it.BBox = &bbox
					break
				}
			}
		}
	}
	// /Alt text is attributed to pages by element /Pg -> page number; not
	// projected when WithAltText is disabled. Items with geometry (OBJR -> image
	// placement bbox) participate in reading-order insertion; those without keep
	// the page-end fallback.
	pageAltNodes := make([][]pdfAltNode, len(pages))
	if structData != nil && !opts.noAltText {
		idx := pageIndexOf(origPages)
		for _, it := range structData.AltItems {
			if it.Pg == nil {
				continue
			}
			pi, ok := idx[it.Pg]
			if !ok || pi < 1 {
				continue
			}
			an := pdfAltNode{text: it.Text}
			if it.BBox != nil {
				hgt := pageSizes[pi-1].Height
				an.bbox = &Rect{X0: it.BBox[0], Y0: hgt - it.BBox[3], X1: it.BBox[2], Y1: hgt - it.BBox[1]}
			}
			pageAltNodes[pi-1] = append(pageAltNodes[pi-1], an)
		}
	}
	// Second pass: project after whole-document assembly classification (tables
	// before classified lines). Heading levels anchor in three layers: the
	// structure tree is detected first and supplies default levels (the canonical
	// answer for tagged documents, filling headings missed by heuristics);
	// outlines then anchor as usual -- the depth of a strong same-page outline
	// match corrects the label level, a per-pair rewrite for the LibreOffice-style
	// generator defect of mapping labels by style-name number rather than outline
	// level (the outline tree comes from outline levels, i.e. the intended
	// structure the author sees in the navigation pane; it is a no-op when
	// Word/Acrobat exports agree on both sources); with neither, the heuristic
	// tier from Classify is kept.
	classified := assemble.Classify(allLines)
	// Layout classes anchor digital-page headings/furniture before the canonical
	// sources (structure tree, outline) apply on top.
	applyLayoutClasses(classified, digClasses)
	if structData != nil {
		assemble.ApplyStructLevels(classified, structData.Headings)
		assemble.ApplyStructLists(classified, structData.Lists)
	}
	if items := pdf.Outline(pageIndexOf(origPages)); len(items) > 0 {
		assemble.ApplyOutlineLevels(classified, items)
	}
	proj := &pdfProjector{doc: doc, dbg: opts.debug}
	for pi := range pages {
		projectPDFPageOCR(proj, pageNums[pi], pageSizes[pi], scratches[pi])
	}
	// Image extraction pre-run (WithPDFMedia): decode/store and build reading-order
	// payloads; OCR-path pages are skipped (full-page images are already emitted as text lines).
	sharedMedia := map[int]mediaNode{}
	pageMediaNodes := make([][]mediaNode, len(pages))
	if opts.pdfMedia && opts.store != nil {
		for pi := range pages {
			if len(ocrLines[pi]) > 0 {
				continue
			}
			pageMediaNodes[pi] = extractPageMedia(doc, pdf, ctx, pageMediaPlacements[pi], opts.store, sharedMedia, pageNums[pi], pageSizes[pi].Height)
		}
	}
	for pi, lines := range classified {
		projectPDFPageClassified(proj, pageNums[pi], pageSizes[pi], scratches[pi], lines, pageStructTables[pi], pageAltNodes[pi], pageMediaNodes[pi])
	}
	// Cross-page merging: paragraphs continuing onto the next page and tables
	// continued across a break join into single nodes (conservative guards;
	// runs before caption association so captions bind to merged tables).
	mergeCrossPage(doc)
	// Figure/table caption association: picture captions (when WithPDFMedia
	// produced picture nodes) and table titles (always on; metadata only, body flow unchanged).
	associateCaptions(doc)
	// Opt-in recursion: embedded files (/Names/EmbeddedFiles) surface as
	// attachment nodes and fold their parsed content into the document.
	if opts.recursion != nil {
		if err := projectPDFAttachments(ctx, doc, pdf, opts); err != nil {
			return err
		}
	}
	return nil
}

// lineHasHeadingMark reports whether any of the line's marks carries a
// structure-tree heading level.
func lineHasHeadingMark(ln assemble.Line, headingMarks map[int64]bool) bool {
	for k := range ln.Marks {
		if headingMarks[k] {
			return true
		}
	}
	return false
}

// parsePageSpec parses a page selection expression "1,3-5" (1-based original
// document pages, comma-separated, ranges with hyphens, unordered and
// overlapping allowed) and returns the selected page set.
func parsePageSpec(spec string) (map[int]bool, error) {
	sel := map[int]bool{}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if a, b, ok := strings.Cut(part, "-"); ok && strings.TrimSpace(a) != "" && strings.TrimSpace(b) != "" {
			from, err1 := strconv.Atoi(strings.TrimSpace(a))
			to, err2 := strconv.Atoi(strings.TrimSpace(b))
			if err1 != nil || err2 != nil || from < 1 || to < from {
				return nil, fmt.Errorf("pdf: invalid page range %q (pages start at 1)", part)
			}
			for p := from; p <= to; p++ {
				sel[p] = true
			}
			continue
		}
		p, err := strconv.Atoi(part)
		if err != nil || p < 1 {
			return nil, fmt.Errorf("pdf: invalid page %q (pages start at 1)", part)
		}
		sel[p] = true
	}
	if len(sel) == 0 {
		return nil, fmt.Errorf("pdf: empty page selection %q", spec)
	}
	return sel, nil
}

// pageIndexOf builds a page-dict pointer -> 1-based page number map (document order) for outline target resolution.
func pageIndexOf(pages []*syntax.Dict) map[*syntax.Dict]int {
	idx := make(map[*syntax.Dict]int, len(pages))
	for pi, pd := range pages {
		idx[pd] = pi + 1
	}
	return idx
}

// pdfListFrame is one open list container by nesting depth: listItem nests
// sublists under the preceding item at the parent depth, matching the HTML
// backend convention, so every exporter renders nesting natively.
type pdfListFrame struct {
	group    NodeID
	ordered  bool
	lastItem NodeID
}

// pdfProjector holds the second-pass projection context.
type pdfProjector struct {
	doc     *Document
	pageNum int  // IR page number (original page number under WithPages, no renumbering)
	curPage Page // current page size (for Y flips in prov/table)
	lineNum int
	lists   []pdfListFrame // open list containers by nesting level
	dbg     *debugTrace    // optional layout-geometry trace (nil = no collection)
}

// resetList breaks the current list run.
func (p *pdfProjector) resetList() { p.lists = p.lists[:0] }

// prov builds line provenance: page number, flipped line rect, and line number.
// Digital lines carry a baseline (ascent 0.8em, descent 0.3em); OCR lines carry
// the line-box center (box height 1.1em, matching the scale used by the PDF
// export baseline recovery).
func (p *pdfProjector) prov(ln assemble.Line) []Provenance {
	page := p.curPage
	above, below := 0.8, 0.3
	if ln.CenterY {
		above, below = 0.55, 0.55
	}
	return []Provenance{{
		Page: p.pageNum,
		BBox: &Rect{
			X0: ln.X0,
			Y0: page.Height - ln.Y - ln.Size*above,
			X1: ln.X1,
			Y1: page.Height - ln.Y + ln.Size*below,
		},
		Locators: []Locator{{Kind: LocatorLine, Value: strconv.Itoa(p.lineNum)}},
	}}
}

// furniture projects a header/footer line into the furniture layer.
func (p *pdfProjector) furniture(text, part string, ln assemble.Line) {
	p.resetList()
	if strings.TrimSpace(text) == "" {
		return
	}
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerFurniture
	n.Type = LabelText
	n.Text = text
	n.Attrs = Attrs{"pdf.part": part}
	n.Prov = p.prov(ln)
	p.doc.AddChild(p.doc.Root, id)
}

// annotation projects annotation text into the notes layer.
func (p *pdfProjector) annotation(text string, pageNum int) {
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerNotes
	n.Type = LabelText
	n.Text = text
	n.Attrs = Attrs{"pdf.part": "annotation"}
	n.Prov = []Provenance{{Page: pageNum}}
	p.doc.AddChild(p.doc.Root, id)
}

// heading projects a heading (the first top-tier one is the document title).
func (p *pdfProjector) heading(cl assemble.ClassifiedLine) {
	p.resetList()
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelSectionHeader
	if cl.DocTitle {
		n.Type = LabelTitle
	}
	n.Level = cl.Level
	n.Text = cl.Text
	n.Prov = p.prov(cl.Line)
	p.doc.AddChild(p.doc.Root, id)
}

// newListGroup creates a list container node with its ordering flags.
func (p *pdfProjector) newListGroup(ordered bool) NodeID {
	id := p.doc.NewNode()
	g := p.doc.Node(id)
	g.Layer = LayerBody
	g.Type = LabelGroup
	g.Group = &Group{Kind: GroupList}
	g.Attrs = Attrs{"pdf.ordered": ordered, "md.ordered": ordered}
	return id
}

// listItem projects a list item: consecutive items share one container, nested
// levels become sublists under the parent item, and an ordered-flag change
// starts a sibling list (a numbered run and a bullet run are distinct lists).
func (p *pdfProjector) listItem(cl assemble.ClassifiedLine) {
	level := cl.ListLevel
	if level < 0 {
		level = 0
	}
	if level > len(p.lists) {
		level = len(p.lists)
	}
	for level > 0 && p.lists[level-1].lastItem == 0 {
		level--
	}
	if len(p.lists) > level+1 {
		p.lists = p.lists[:level+1]
	}
	parent := p.doc.Root
	if level > 0 {
		parent = p.lists[level-1].lastItem
	}
	if len(p.lists) == level {
		p.lists = append(p.lists, pdfListFrame{group: p.newListGroup(cl.ListOrdered), ordered: cl.ListOrdered})
		p.doc.AddChild(parent, p.lists[level].group)
	} else if p.lists[level].ordered != cl.ListOrdered {
		p.lists[level] = pdfListFrame{group: p.newListGroup(cl.ListOrdered), ordered: cl.ListOrdered}
		p.doc.AddChild(parent, p.lists[level].group)
	}
	frame := &p.lists[level]
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelListItem
	n.Text = cl.ListText
	if cl.ListLevel > 0 {
		n.Attrs = Attrs{"pdf.level": cl.ListLevel}
	}
	n.Prov = p.prov(cl.Line)
	p.doc.AddChild(frame.group, id)
	frame.lastItem = id
}

// structTableOut is a structure-tree table ready for projection.
type structTableOut struct {
	td    *TableData
	bbox  Rect
	owner int       // 1-based source structure-tree table identity for cross-page merging
	rowY  []float64 // ruled row boundaries (user space, descending) when the table is visibly ruled
	colX  []float64 // ruled column boundaries (user space, ascending)
}

// tableIsLayoutLike detects layout tables: a 1x1 single cell, or a multi-column
// structure (at least one row with >= 2 cells) where every row has at most 1
// cell with content items (typically "empty spacer column + body column" layout
// tables, which fall back to text flow). Pure single-column multi-row tables
// and genuine multi-column multi-content tables (label:value pairs, data tables)
// do not match.
func tableIsLayoutLike(tbl *syntax.StructTable) bool {
	if len(tbl.Rows) == 0 {
		return true
	}
	if len(tbl.Rows) == 1 && len(tbl.Rows[0].Cells) <= 1 {
		return true
	}
	multiCol := false
	for _, row := range tbl.Rows {
		if len(row.Cells) >= 2 {
			multiCol = true
		}
		n := 0
		for _, c := range row.Cells {
			if len(c.Marks) > 0 {
				n++
			}
		}
		if n > 1 {
			return false
		}
	}
	return multiCol
}

// markGlyphIndex indexes page glyphs by (SP,MCID) key.
func markGlyphIndex(glyphs []interpret.Glyph) map[int64][]interpret.Glyph {
	m := make(map[int64][]interpret.Glyph)
	for i := range glyphs {
		if glyphs[i].SP < 0 || glyphs[i].MCID < 0 {
			continue
		}
		k := syntax.MarkKey(glyphs[i].SP, glyphs[i].MCID)
		m[k] = append(m[k], glyphs[i])
	}
	return m
}

// applyActualText writes structure-tree /ActualText replacement text into
// content-item glyphs: the first glyph of a key carries the replacement text
// and the rest are cleared (geometric advance is preserved -- ActualText is the
// authoritative reading, e.g. ligature expansion or word re-segmentation;
// glyph count no longer matching geometry one-to-one is intentional).
func applyActualText(glyphs []interpret.Glyph, ats map[int64]string) {
	done := map[int64]bool{}
	for i := range glyphs {
		if glyphs[i].SP < 0 || glyphs[i].MCID < 0 {
			continue
		}
		k := syntax.MarkKey(glyphs[i].SP, glyphs[i].MCID)
		s, ok := ats[k]
		if !ok {
			continue
		}
		if done[k] {
			glyphs[i].Text = ""
			continue
		}
		done[k] = true
		glyphs[i].Text = s
	}
}

// buildStructTablesAll converts structure-tree tables -> IR grids with
// cross-page support: rows belong to the page of their glyphs, contiguous
// same-page row runs form segments (cross-page continued tables are split and
// emitted per segment, preserving row order within a segment); all-empty rows
// are dropped (LO layout-spacing empty TRs).
func buildStructTablesAll(pageMarks []map[int64][]interpret.Glyph, tables []*syntax.StructTable, sizes []Page) [][]structTableOut {
	out := make([][]structTableOut, len(pageMarks))
	for ti, tbl := range tables {
		type seg struct {
			page int
			rows []*syntax.StructTR
		}
		var segs []seg
		for _, row := range tbl.Rows {
			pg := -1
			for pi := range pageMarks {
				if pageMarks[pi] == nil {
					continue
				}
				for _, cell := range row.Cells {
					for _, k := range cell.Marks {
						if len(pageMarks[pi][k]) > 0 {
							pg = pi
							break
						}
					}
					if pg >= 0 {
						break
					}
				}
				if pg >= 0 {
					break
				}
			}
			if pg < 0 {
				continue
			}
			if n := len(segs); n > 0 && segs[n-1].page == pg {
				segs[n-1].rows = append(segs[n-1].rows, row)
			} else {
				segs = append(segs, seg{page: pg, rows: []*syntax.StructTR{row}})
			}
		}
		for _, sg := range segs {
			w, h := sizes[sg.page].Width, sizes[sg.page].Height
			if td, bbox, ok := structTableGrid(pageMarks[sg.page], sg.rows, sg.page+1, w, h); ok {
				out[sg.page] = append(out[sg.page], structTableOut{td: td, bbox: bbox, owner: ti + 1})
			}
		}
	}
	// Reading order: top edge top-to-bottom, for sequential insertion by the projection loop.
	for pi := range out {
		sort.Slice(out[pi], func(i, j int) bool { return out[pi][i].bbox.Y0 < out[pi][j].bbox.Y0 })
	}
	return out
}

// attachRuledTableGeometry enriches structure-tree table segments with the
// ruled grid when the same table is also visibly ruled: the structure tree
// carries no cell geometry, so its bbox is text-tight (the debug view draws
// that box and it appears to cut through the last column). A ruled table
// matches when its grid dimensions agree and its rule bbox contains the glyph
// bbox; the ruled bbox and column boundaries then replace the glyph-derived
// ones.
func attachRuledTableGeometry(tables []structTableOut, ruled []*assemble.Table, pageH float64) {
	for i := range tables {
		st := &tables[i]
		rows, cols := len(st.td.Cells), st.td.Cols
		var best *assemble.Table
		bestArea := math.Inf(1)
		for _, tb := range ruled {
			if len(tb.Cells) != rows || len(tb.RowY) != rows+1 || len(tb.ColX) != cols+1 {
				continue
			}
			rect := ruledTableRect(tb, pageH)
			if rectOverlapFrac(st.bbox, rect) < 0.9 {
				continue
			}
			if area := (rect.X1 - rect.X0) * (rect.Y1 - rect.Y0); area < bestArea {
				best, bestArea = tb, area
			}
		}
		if best == nil {
			continue
		}
		st.bbox = ruledTableRect(best, pageH)
		st.rowY = append([]float64(nil), best.RowY...)
		st.colX = append([]float64(nil), best.ColX...)
		st.td.ColX = append([]float64(nil), best.ColX...)
	}
}

// ruledTableRect converts a ruled table's user-space bbox to page-local
// top-left coordinates.
func ruledTableRect(tb *assemble.Table, pageH float64) Rect {
	return Rect{X0: tb.X0, Y0: pageH - tb.Y1, X1: tb.X1, Y1: pageH - tb.Y0}
}

// rectOverlapFrac returns the fraction of a covered by b.
func rectOverlapFrac(a, b Rect) float64 {
	area := (a.X1 - a.X0) * (a.Y1 - a.Y0)
	if area <= 0 {
		return 0
	}
	w := math.Min(a.X1, b.X1) - math.Max(a.X0, b.X0)
	h := math.Min(a.Y1, b.Y1) - math.Max(a.Y0, b.Y0)
	if w <= 0 || h <= 0 {
		return 0
	}
	return w * h / area
}

// structTableGrid builds the grid for one structure-tree table. It first
// computes each cell's text and drops all-empty rows (LO-style generator tag
// trees contain many layout-spacing empty TRs; bug65649 measured 949 empty rows
// in one table), then places cells with occupancy: scan rows, skip rowspan
// slots above via a column cursor; spans are capped to prevent pathological
// values from blowing up the grid.
func structTableGrid(markGlyphs map[int64][]interpret.Glyph, rows []*syntax.StructTR, pageNum int, w, h float64) (*TableData, Rect, bool) {
	const maxSpan, maxCols = 1024, 1024
	minX, minY := math.Inf(1), math.Inf(1)
	maxX, maxY := math.Inf(-1), math.Inf(-1)
	anyGlyph := false
	cellText := make(map[*syntax.StructCell]string)
	for _, row := range rows {
		for _, cell := range row.Cells {
			var buf []interpret.Glyph
			for _, k := range cell.Marks {
				buf = append(buf, markGlyphs[k]...)
			}
			if len(buf) == 0 {
				continue
			}
			anyGlyph = true
			var parts []string
			for _, ln := range assemble.GroupLines(buf, pageNum, w, h) {
				parts = append(parts, ln.Text)
				if ln.X0 < minX {
					minX = ln.X0
				}
				if ln.X1 > maxX {
					maxX = ln.X1
				}
				if ln.Y-ln.Size*0.3 < minY {
					minY = ln.Y - ln.Size*0.3
				}
				if ln.Y+ln.Size*0.8 > maxY {
					maxY = ln.Y + ln.Size*0.8
				}
			}
			cellText[cell] = strings.Join(parts, "\n")
		}
	}
	if !anyGlyph {
		return nil, Rect{}, false
	}
	var kept []*syntax.StructTR
	for _, row := range rows {
		for _, cell := range row.Cells {
			if cellText[cell] != "" {
				kept = append(kept, row)
				break
			}
		}
	}
	if len(kept) == 0 {
		return nil, Rect{}, false
	}
	type placement struct {
		r, c int
		cell *syntax.StructCell
	}
	occupied := map[[2]int]bool{}
	var placements []placement
	cols := 0
	for r, row := range kept {
		col := 0
		for _, cell := range row.Cells {
			for occupied[[2]int{r, col}] && col < maxCols {
				col++
			}
			rs, cs := cell.RowSpan, cell.ColSpan
			if rs < 1 || rs > maxSpan {
				rs = 1
			}
			if cs < 1 || cs > maxSpan {
				cs = 1
			}
			placements = append(placements, placement{r, col, cell})
			for dr := 0; dr < rs && r+dr < len(kept); dr++ {
				for dc := 0; dc < cs && col+dc < maxCols; dc++ {
					occupied[[2]int{r + dr, col + dc}] = true
				}
			}
			col += cs
			if col > cols {
				cols = col
			}
		}
	}
	if cols == 0 || cols > maxCols {
		return nil, Rect{}, false
	}
	td := &TableData{Rows: len(kept), Cols: cols}
	td.Cells = make([][]Cell, len(kept))
	for i := range td.Cells {
		td.Cells[i] = make([]Cell, cols)
	}
	for _, pl := range placements {
		td.Cells[pl.r][pl.c] = Cell{
			Text:    cellText[pl.cell],
			RowSpan: pl.cell.RowSpan,
			ColSpan: pl.cell.ColSpan,
			Header:  pl.cell.Header,
		}
	}
	stripSpacerCols(td)
	return td, Rect{X0: minX, Y0: h - maxY, X1: maxX, Y1: h - minY}, true
}

// stripSpacerCols removes entirely empty spacer columns running through the
// table (typesetters commonly use empty columns for spacing): if a column has
// no text start and is not covered by a partial merged cell (1 < ColSpan <
// td.Cols) in any row, and at least 2 columns remain after removal, delete the
// column and shrink full-table-width merged cells' ColSpan proportionally.
func stripSpacerCols(td *TableData) {
	if td == nil || td.Cols <= 2 || len(td.Cells) == 0 {
		return
	}
	drop := make([]bool, td.Cols)
	for c := 0; c < td.Cols; c++ {
		drop[c] = true
	}
	for _, row := range td.Cells {
		for c, cell := range row {
			if strings.TrimSpace(cell.Text) != "" {
				drop[c] = false
			}
			cs := cell.ColSpan
			if cs > 1 {
				drop[c] = false
				if cs < td.Cols {
					// keep columns covered by partial merged cells to avoid breaking neighbor alignment semantics
					for k := c; k < c+cs && k < td.Cols; k++ {
						drop[k] = false
					}
				}
			}
		}
	}
	keepCount := 0
	for _, d := range drop {
		if !d {
			keepCount++
		}
	}
	if keepCount == td.Cols || keepCount < 2 {
		return
	}
	for r, row := range td.Cells {
		next := make([]Cell, 0, keepCount)
		for c, cell := range row {
			if drop[c] {
				continue
			}
			if cell.ColSpan > 1 {
				removed := 0
				for k := c + 1; k < c+cell.ColSpan && k < td.Cols; k++ {
					if drop[k] {
						removed++
					}
				}
				cell.ColSpan -= removed
				if cell.ColSpan <= 1 {
					cell.ColSpan = 0
				}
			}
			next = append(next, cell)
		}
		td.Cells[r] = next
	}
	td.Cols = keepCount
}

// table projects a ruled table: grid text is filled in order with coordinates flipped to top-left origin.
func (p *pdfProjector) table(tb *assemble.Table, media []mediaNode) {
	p.resetList()
	td := tableData(tb.Cells)
	td.ColX = append([]float64(nil), tb.ColX...)
	attachCellMedia(td, tb, media, p.curPage.Height)
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelTable
	n.Table = td
	page := p.curPage
	n.Prov = []Provenance{{
		Page: p.pageNum,
		BBox: &Rect{
			X0: tb.X0,
			Y0: page.Height - tb.Y1,
			X1: tb.X1,
			Y1: page.Height - tb.Y0,
		},
	}}
	if p.dbg != nil {
		p.dbg.addTableGrid(p.pageNum, *n.Prov[0].BBox, tb.RowY, tb.ColX, page.Height, len(tb.Cells), len(tb.Cells[0]))
	}
	p.doc.AddChild(p.doc.Root, id)
}

// attachCellMedia records picture placements that fall inside ruled-table
// cells: a placement whose center lies in the table bbox maps to its cell
// (spans resolve to the holder cell) and the media index lands in Cell.Media,
// giving downstream consumers the cell anchor (XLSX export). A placement
// larger than its holder cell (span-extended rectangle) is skipped: it crosses
// cells or sticks out of the table, and the center cell must not own it
// (pasted photos and signatures fit inside their cell; oversized images are
// watermarks, banners or decorations). Only ruled tables carry row/column
// geometry; structure-tree and scanned tables are skipped. Placement bboxes
// are top-origin while the table is in bottom-left user space, so the center
// is flipped back before the grid lookup.
func attachCellMedia(td *TableData, tb *assemble.Table, media []mediaNode, pageH float64) {
	if len(media) == 0 || len(tb.RowY) < 2 || len(tb.ColX) < 2 || len(td.Cells) != len(tb.RowY)-1 {
		return
	}
	for _, mn := range media {
		cx := (mn.bbox.X0 + mn.bbox.X1) / 2
		uy := pageH - (mn.bbox.Y0+mn.bbox.Y1)/2
		if cx < tb.X0 || cx > tb.X1 || uy > tb.RowY[0] || uy < tb.RowY[len(tb.RowY)-1] {
			continue
		}
		r, c := -1, -1
		for i := 0; i+1 < len(tb.RowY); i++ {
			if uy <= tb.RowY[i] && uy >= tb.RowY[i+1] {
				r = i
				break
			}
		}
		for j := 0; j+1 < len(tb.ColX); j++ {
			if cx >= tb.ColX[j] && cx <= tb.ColX[j+1] {
				c = j
				break
			}
		}
		if r < 0 || c < 0 {
			continue
		}
		hr, hc := holderCell(tb.Cells, r, c)
		if hr < 0 || hr >= len(td.Cells) || hc >= len(td.Cells[hr]) {
			continue
		}
		// Oversize guard: the image must fit its holder cell's span rectangle,
		// else it crosses cells or sticks out of the table and the center cell
		// must not own it (pasted photos and signatures fit their cell;
		// oversized ones are watermarks, banners or decorations). Cell height
		// comes straight from the descending RowY (user space, bottom-left
		// origin); the image bbox is top-origin but its extents are
		// orientation-free.
		rs, cs := tb.Cells[hr][hc].RowSpan, tb.Cells[hr][hc].ColSpan
		if rs < 1 {
			rs = 1
		}
		if cs < 1 {
			cs = 1
		}
		cellW := tb.ColX[min(hc+cs, len(tb.ColX)-1)] - tb.ColX[hc]
		cellH := tb.RowY[hr] - tb.RowY[min(hr+rs, len(tb.RowY)-1)]
		if mn.bbox.X1-mn.bbox.X0 > cellW || mn.bbox.Y1-mn.bbox.Y0 > cellH {
			continue
		}
		cell := &td.Cells[hr][hc]
		if !slices.Contains(cell.Media, mn.mediaIdx) {
			cell.Media = append(cell.Media, mn.mediaIdx)
		}
	}
}

// holderCell resolves grid position (r, c) to its holder cell: the nearest
// holder up-left whose span covers (r, c). Holders sit at the top-left of a
// span with RowSpan >= 1; placeholders covered by a merge are zero values.
func holderCell(cells [][]assemble.TableCell, r, c int) (int, int) {
	for rr := r; rr >= 0; rr-- {
		for cc := c; cc >= 0 && cc < len(cells[rr]); cc-- {
			h := cells[rr][cc]
			if h.RowSpan < 1 {
				continue // placeholder covered by a merged span
			}
			cs := h.ColSpan
			if cs < 1 {
				cs = 1
			}
			if rr+h.RowSpan > r && cc+cs > c {
				return rr, cc
			}
		}
	}
	return -1, -1
}

// altText projects /Alt text as a body node: owl does not extract PDF images,
// so readable image descriptions (common in Word/Acrobat exports) enter the
// text layer for RAG retrieval.
func (p *pdfProjector) altText(text string, pageNum int, bbox *Rect) {
	p.resetList()
	if strings.TrimSpace(text) == "" {
		return
	}
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelText
	n.Text = text
	n.Attrs = Attrs{"pdf.part": "alt"}
	pv := Provenance{Page: pageNum}
	if bbox != nil {
		pv.BBox = bbox
	}
	n.Prov = []Provenance{pv}
	p.doc.AddChild(p.doc.Root, id)
}

// dataTable projects a structure-tree table: the grid already contains spans
// and header flags, and the bbox comes from cell glyphs (or from the matching
// ruled grid when visibly ruled). owner carries the source Table identity so
// cross-page segments merge unambiguously.
func (p *pdfProjector) dataTable(st structTableOut) {
	p.resetList()
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelTable
	n.Table = st.td
	bbox := st.bbox
	n.Prov = []Provenance{{Page: p.pageNum, BBox: &bbox}}
	n.structTableOwner = st.owner
	if p.dbg != nil && len(st.colX) >= 2 && len(st.rowY) >= 2 {
		p.dbg.addTableGrid(p.pageNum, bbox, st.rowY, st.colX, p.curPage.Height, len(st.td.Cells), st.td.Cols)
	}
	p.doc.AddChild(p.doc.Root, id)
}

// body projects a body line.
func (p *pdfProjector) body(text string, ln assemble.Line) {
	p.resetList()
	if strings.TrimSpace(text) == "" {
		return
	}
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelText
	n.Text = text
	n.Prov = p.prov(ln)
	p.doc.AddChild(p.doc.Root, id)
}

// collectPages depth-first collects all /Page dictionaries in the page tree,
// filling inherited parent attributes (MediaBox/Resources) into missing
// entries; depth guards against page-tree cycles.
func collectPages(pdf *syntax.Document, node *syntax.Dict, depth int) []*syntax.Dict {
	if depth > 32 || node == nil {
		return nil
	}
	if nameOf(node.Get("Type")) == "Page" {
		return []*syntax.Dict{node}
	}
	var out []*syntax.Dict
	kids, ok := pdf.Resolve(node.Get("Kids")).(syntax.Array)
	if !ok {
		return nil
	}
	for _, k := range kids {
		if kid, ok := pdf.Resolve(k).(*syntax.Dict); ok {
			inheritEntry(kid, node, "MediaBox")
			inheritEntry(kid, node, "Resources")
			out = append(out, collectPages(pdf, kid, depth+1)...)
		}
	}
	return out
}

// inheritEntry fills a parent attribute into a missing child entry (page-tree inheritance semantics).
func inheritEntry(child, parent *syntax.Dict, name string) {
	if !child.Has(name) {
		child.Set(name, parent.Get(name))
	}
}

// pageBox returns the MediaBox width/height (default A4).
func pageBox(pdf *syntax.Document, pageDict *syntax.Dict) (w, h float64) {
	w, h = 595.28, 841.89
	if box, ok := pdf.Resolve(pageDict.Get("MediaBox")).(syntax.Array); ok && len(box) == 4 {
		x0, y0 := toFloat(box[0]), toFloat(box[1])
		x1, y1 := toFloat(box[2]), toFloat(box[3])
		w, h = x1-x0, y1-y0
		if w < 0 {
			w = -w
		}
		if h < 0 {
			h = -h
		}
	}
	return w, h
}

// nameOf returns the Name value of a syntax-layer object.
func nameOf(v syntax.Object) string {
	if n, ok := v.(syntax.Name); ok {
		return string(n)
	}
	return ""
}

// toFloat leniently extracts a numeric value.
func toFloat(v syntax.Object) float64 {
	switch t := v.(type) {
	case syntax.Int:
		return float64(t)
	case syntax.Real:
		return float64(t)
	}
	return 0
}

// pageFonts builds the page resource font table (resource name -> font).
func pageFonts(pdf *syntax.Document, pageDict *syntax.Dict, opts parseOptions) interpret.FontResolver {
	res, ok := pdf.Resolve(pageDict.Get("Resources")).(*syntax.Dict)
	if !ok {
		return nil
	}
	fontDicts, ok := pdf.Resolve(res.Get("Font")).(*syntax.Dict)
	if !ok {
		return nil
	}
	table := map[string]*font.Font{}
	for _, key := range fontDicts.Keys() {
		fd, ok := pdf.Resolve(fontDicts.Get(key)).(*syntax.Dict)
		if !ok {
			continue
		}
		subtype := nameOf(fd.Get("Subtype"))
		encoding, differences := parseFontEncoding(pdf, fd)
		widths := parseFontWidths(pdf, fd, subtype, encoding, differences)
		var cmapData []byte
		if tu, ok := pdf.Resolve(fd.Get("ToUnicode")).(*syntax.Stream); ok {
			cmapData = pdf.ReadStreamData(tu)
		}
		f := font.FromDict(subtype, encoding, differences, widths, cmapData, embeddedFontData(pdf, fd))
		f.Name = nameOf(pdf.Resolve(fd.Get("BaseFont")))
		attachBase14Encoding(f, encoding)
		f.DstLogical = opts.rtlDstMode == RTLDstLogical
		font.AttachPredef(f, encoding, cidOrdering(pdf, fd))
		attachEncodingCMap(pdf, fd, f)
		attachType3Matrix(pdf, fd, f)
		table[key] = f
	}
	return func(name string) *font.Font { return table[name] }
}

// attachBase14Encoding is the built-in encoding fallback for non-embedded
// base14 special fonts (Symbol/ZapfDingbats): without an /Encoding declaration
// it takes the symbol encoding table by font name -- poppler uses
// builtinFonts' defaultBaseEnc for non-embedded Type1 without encoding; Latin
// base14 defaults to Standard (already handled by simpleRune), not covered here.
func attachBase14Encoding(f *font.Font, encoding string) {
	if f != nil && f.Builtin == nil {
		f.Builtin = font.Base14BuiltinEncoding(f.Name, encoding)
	}
}

// embeddedFontData reads an embedded font program for built-in encoding
// parsing: /FontFile3 (only /Subtype /Type1C, CFF) and /FontFile (raw Type 1
// PS/PFB, issue6231_1); returns nil if not embedded or the form does not match.
func embeddedFontData(pdf *syntax.Document, fd *syntax.Dict) []byte {
	desc, ok := pdf.Resolve(fd.Get("FontDescriptor")).(*syntax.Dict)
	if !ok {
		return nil
	}
	if ff1, ok := pdf.Resolve(desc.Get("FontFile")).(*syntax.Stream); ok {
		return pdf.ReadStreamData(ff1)
	}
	ff3, ok := pdf.Resolve(desc.Get("FontFile3")).(*syntax.Stream)
	if !ok || ff3.Subtype() != "Type1C" {
		return nil
	}
	return pdf.ReadStreamData(ff3)
}

// attachEncodingCMap parses a Type0 embedded CMap stream into the generic
// decoding structure (longest-match codespace + code->CID, PerfSansCMap's
// mixed 1+2-byte form) and attaches it to f; identity single-byte and UTF-8
// variable-width forms use the code-width marker path and are not attached again.
func attachEncodingCMap(pdf *syntax.Document, fd *syntax.Dict, f *font.Font) {
	if f == nil {
		return
	}
	enc, ok := pdf.Resolve(fd.Get("Encoding")).(*syntax.Stream)
	if !ok {
		return
	}
	data := string(pdf.ReadStreamData(enc))
	name := nameOf(enc.Dict.Get("CMapName"))
	if strings.HasSuffix(name, "OneByteIdentityH") ||
		font.EncodingCMapIdentity(data) == 1 || font.EncodingCMapUtf8(data) {
		return
	}
	f.SetEncodingCMap(font.ParseEncodingCMap(data))
}

// attachType3Matrix sets the width conversion factor for Type 3 fonts from
// /FontMatrix[0] -- Widths are in glyph-space units, text advance = Widths x
// FontMatrix[0] x font size (french_diacritics: advance was once computed in
// thousandths, scrambling character positions and wrongly adding spaces between words).
func attachType3Matrix(pdf *syntax.Document, fd *syntax.Dict, f *font.Font) {
	if f == nil || nameOf(fd.Get("Subtype")) != "Type3" {
		return
	}
	if arr, ok := pdf.Resolve(fd.Get("FontMatrix")).(syntax.Array); ok && len(arr) >= 1 {
		f.SetAdvanceScale(toFloat(arr[0]))
	}
}

// cidOrdering reads /CIDSystemInfo /Ordering of DescendantFonts[0] for Type0
// fonts (e.g. Adobe-GB1 -> "GB1"); returns an empty string if missing.
func cidOrdering(pdf *syntax.Document, fd *syntax.Dict) string {
	dfs, ok := pdf.Resolve(fd.Get("DescendantFonts")).(syntax.Array)
	if !ok || len(dfs) == 0 {
		return ""
	}
	df, ok := pdf.Resolve(dfs[0]).(*syntax.Dict)
	if !ok {
		return ""
	}
	ci, ok := pdf.Resolve(df.Get("CIDSystemInfo")).(*syntax.Dict)
	if !ok {
		return ""
	}
	// The spec defines Registry/Ordering as text strings; Name form is also tolerated.
	switch v := ci.Get("Ordering").(type) {
	case syntax.String:
		return string(v)
	case syntax.Name:
		return string(v)
	}
	return ""
}

// parseFontEncoding parses /Encoding: a name is returned directly; a dict
// takes the /BaseEncoding name and parses the /Differences array (anchors +
// glyph name sequences) into a byte -> Rune map.
func parseFontEncoding(pdf *syntax.Document, fd *syntax.Dict) (string, map[byte]rune) {
	v := pdf.Resolve(fd.Get("Encoding"))
	switch enc := v.(type) {
	case syntax.Name:
		return string(enc), nil
	case *syntax.Stream:
		// Type0 embedded CMap streams: only OneByteIdentityH is recognized by name
		// (1-byte code width, identity mapping; issue13242/font_ascent_descent Calibri
		// form fonts); other CMap streams are judged by content -- a single codespace
		// width with linear identity code->CID (Prince-style generator 1-byte-code
		// Type0 with arbitrary CMapName, bug1019475_1) also decodes as 1-byte codes.
		name := nameOf(enc.Dict.Get("CMapName"))
		if strings.HasSuffix(name, "OneByteIdentityH") {
			return name, nil
		}
		data := pdf.ReadStreamData(enc)
		if font.EncodingCMapIdentity(string(data)) == 1 {
			return "OneByteIdentityH", nil
		}
		if font.EncodingCMapUtf8(string(data)) {
			return "UniUtf8", nil
		}
		return "", nil
	case *syntax.Dict:
		base := nameOf(enc.Get("BaseEncoding"))
		var diffs map[byte]rune
		arr, ok := pdf.Resolve(enc.Get("Differences")).(syntax.Array)
		if !ok {
			return base, nil
		}
		diffs = map[byte]rune{}
		code := -1
		for _, item := range arr {
			switch t := item.(type) {
			case syntax.Int:
				code = int(t)
			case syntax.Name:
				if code >= 0 && code <= 255 {
					if r := font.GlyphNameRune(string(t)); r >= 0 {
						diffs[byte(code)] = r
					}
					code++
				}
			}
		}
		return base, diffs
	}
	return "", nil
}

// pageGlyphs interprets the page content stream (/Contents as a stream or
// stream array) and returns glyph facts and vector segments. Fonts and XObjects
// resolve through page resources; Form XObjects recurse. When track is true,
// marked-content tracking is enabled (Tagged PDF: Glyphs carry SP/MCID; Form
// entry automatically switches by FormProvider object identity). Single-page
// fault isolation: an interpreter panic (triggered by bad corpus content)
// degrades to an empty page instead of failing the whole document.
func pageGlyphs(pdf *syntax.Document, pageDict *syntax.Dict, fonts interpret.FontResolver, opts parseOptions, pageNum int, track bool, spOf func(any) int, propsOf func(any, string) *syntax.Dict, altHook func(refNum int, bbox [4]float64), mediaHook func(refNum int, bbox [4]float64, st interpret.ImagePlacementState)) (glyphs []interpret.Glyph, paths []interpret.Seg, ts interpret.TextStats) {
	defer func() {
		if recover() != nil {
			glyphs, paths, ts = nil, nil, interpret.TextStats{}
			opts.diags.add("pdf.page.content_recovered", SeverityWarning, pageNum,
				"content stream interpreter panic; page text degraded to empty")
		}
	}()
	var content []byte
	switch c := pdf.Resolve(pageDict.Get("Contents")).(type) {
	case *syntax.Stream:
		content = pdf.ReadStreamData(c)
	case syntax.Array:
		for _, item := range c {
			if stm, ok := pdf.Resolve(item).(*syntax.Stream); ok {
				content = append(content, pdf.ReadStreamData(stm)...)
			}
		}
	}
	if len(content) == 0 {
		return nil, nil, interpret.TextStats{}
	}
	res, _ := pdf.Resolve(pageDict.Get("Resources")).(*syntax.Dict)
	in := interpret.New([6]float64{1, 0, 0, 1, 0, 0}, fonts, 200_000)
	in.SetContext(pdf.Context())
	in.SetForms(formResolver(pdf, res, fonts, opts))
	if altHook != nil || mediaHook != nil {
		// Image placement -> object number for stream lookup (/Alt links via OBJR /Obj;
		// Media extraction looks up streams by object number). Name -> object number is
		// resolved by the interpreter against the current stream: page-level is
		// injected here, while images inside Forms switch with runForm to the Form's
		// own XObject dictionary (tracemonkey-style layouts with all images in a Form
		// cannot resolve via the page-level dictionary).
		if res != nil {
			if xoDict, ok := pdf.Resolve(res.Get("XObject")).(*syntax.Dict); ok {
				in.SetXObjectRefs(func(n string) (syntax.Ref, bool) {
					r, ok := xoDict.Get(n).(syntax.Ref)
					return r, ok
				})
			}
			// ExtGState lookup for the gs operator (page-level dict; the alpha
			// feeds media extraction's watermark signal).
			if gsDict, ok := pdf.Resolve(res.Get("ExtGState")).(*syntax.Dict); ok {
				in.SetExtGStates(func(n string) syntax.Object {
					return gsDict.Get(n)
				})
			}
		}
		in.SetImagePlacement(func(name string, bbox [4]float64, ref syntax.Ref, st interpret.ImagePlacementState) {
			if altHook != nil {
				altHook(ref.Num, bbox)
			}
			if mediaHook != nil {
				mediaHook(ref.Num, bbox, st)
			}
		})
	}
	if track {
		in.SetStructParents(spOf)
		in.SetProperties(propsOf)
		in.SetIdentity(pageDict)
	}
	in.Run(content, pdf.Resolve)
	return in.Glyphs(), in.Paths(), in.TextStats()
}

// structParentResolvers builds the two marked-content tracking callbacks:
// object identity (page dictionary or Form stream) -> /StructParents; and the
// /Properties resource of the same identity (DP and named BDC property dicts).
// Returns -1/nil when untagged.
func structParentResolvers(pdf *syntax.Document) (func(any) int, func(any, string) *syntax.Dict) {
	spOf := func(id any) int {
		switch t := id.(type) {
		case *syntax.Dict:
			if v, ok := pdf.Resolve(t.Get("StructParents")).(syntax.Int); ok && int(v) >= 0 && int(v) < 1<<30 {
				return int(v)
			}
		case *syntax.Stream:
			if v, ok := pdf.Resolve(t.Dict.Get("StructParents")).(syntax.Int); ok && int(v) >= 0 && int(v) < 1<<30 {
				return int(v)
			}
		}
		return -1
	}
	propsOf := func(id any, name string) *syntax.Dict {
		var res syntax.Object
		switch t := id.(type) {
		case *syntax.Dict:
			res = t.Get("Resources")
		case *syntax.Stream:
			res = t.Dict.Get("Resources")
		}
		if rd, ok := pdf.Resolve(res).(*syntax.Dict); ok {
			if pd, ok := pdf.Resolve(rd.Get("Properties")).(*syntax.Dict); ok {
				if v, ok := pdf.Resolve(pd.Get(name)).(*syntax.Dict); ok {
					return v
				}
			}
		}
		return nil
	}
	return spOf, propsOf
}

// formResolver builds the Form XObject resolution callback: page
// /Resources/XObject name -> Form stream + local font table (missing
// /Resources inherits page fonts).
func formResolver(pdf *syntax.Document, res *syntax.Dict, pageFonts interpret.FontResolver, opts parseOptions) interpret.FormProvider {
	if res == nil {
		return nil
	}
	xoDict, _ := pdf.Resolve(res.Get("XObject")).(*syntax.Dict)
	if xoDict == nil {
		return nil
	}
	return xobjectProvider(pdf, xoDict, pageFonts, opts)
}

// xobjectProvider builds a Form resolution callback from an XObject dictionary.
// The returned child is the resolver for the Form's own /Resources/XObject:
// nested Do resolves against the Form's own resources (matching pdf.js's
// resource stack), otherwise same-name nested chains incorrectly fall back to
// page-level names (issue19484_1's three-level same-name Fm0 chain).
func xobjectProvider(pdf *syntax.Document, xoDict *syntax.Dict, pageFonts interpret.FontResolver, opts parseOptions) interpret.FormProvider {
	return func(name string) ([]byte, [6]float64, interpret.FontProvider, interpret.FormProvider, func(name string) (syntax.Ref, bool), any, bool) {
		stm, ok := pdf.Resolve(xoDict.Get(name)).(*syntax.Stream)
		if !ok || stm.Subtype() != "Form" {
			return nil, [6]float64{}, nil, nil, nil, nil, false
		}
		// /Matrix defaults to the identity matrix; missing /Resources inherits page fonts and name space.
		matrix := [6]float64{1, 0, 0, 1, 0, 0}
		if m, ok := pdf.Resolve(stm.Dict.Get("Matrix")).(syntax.Array); ok && len(m) == 6 {
			for i := 0; i < 6; i++ {
				matrix[i] = toFloat(m[i])
			}
		}
		localFonts := pageFonts
		var child interpret.FormProvider
		var xoRef func(name string) (syntax.Ref, bool)
		if localRes, ok := pdf.Resolve(stm.Dict.Get("Resources")).(*syntax.Dict); ok {
			if fd, ok := pdf.Resolve(localRes.Get("Font")).(*syntax.Dict); ok {
				table := map[string]*font.Font{}
				for _, key := range fd.Keys() {
					if fdict, ok := pdf.Resolve(fd.Get(key)).(*syntax.Dict); ok {
						subtype := nameOf(fdict.Get("Subtype"))
						encoding, differences := parseFontEncoding(pdf, fdict)
						widths := parseFontWidths(pdf, fdict, subtype, encoding, differences)
						var cmapData []byte
						if tu, ok := pdf.Resolve(fdict.Get("ToUnicode")).(*syntax.Stream); ok {
							cmapData = pdf.ReadStreamData(tu)
						}
						f := font.FromDict(subtype, encoding, differences, widths, cmapData, embeddedFontData(pdf, fdict))
						f.Name = nameOf(pdf.Resolve(fdict.Get("BaseFont")))
						attachBase14Encoding(f, encoding)
						f.DstLogical = opts.rtlDstMode == RTLDstLogical
						font.AttachPredef(f, encoding, cidOrdering(pdf, fdict))
						attachEncodingCMap(pdf, fdict, f)
						attachType3Matrix(pdf, fdict, f)
						table[key] = f
					}
				}
				localFonts = func(n string) *font.Font { return table[n] }
			}
			if xod, ok := pdf.Resolve(localRes.Get("XObject")).(*syntax.Dict); ok {
				child = xobjectProvider(pdf, xod, localFonts, opts)
				xoRef = func(n string) (syntax.Ref, bool) {
					r, ok := xod.Get(n).(syntax.Ref)
					return r, ok
				}
			}
		}
		return pdf.ReadStreamData(stm), matrix, localFonts, child, xoRef, stm, true
	}
}

// pageAnnotations extracts page /Annots annotation text: /AP/N appearance
// streams are preferred (the actually rendered visible source, reusing the
// interpreter), falling back to /Contents when there is no appearance stream.
// If the appearance stream yields no text, fall back to /Contents (matching
// poppler's annotation-layer extraction).
func pageAnnotations(pdf *syntax.Document, pageDict *syntax.Dict, fonts interpret.FontResolver, opts parseOptions, pageNum int) ([]string, []interpret.Glyph) {
	annots, ok := pdf.Resolve(pageDict.Get("Annots")).(syntax.Array)
	if !ok {
		return nil, nil
	}
	var out []string
	var annotGlyphs []interpret.Glyph
	for _, ref := range annots {
		ann, ok := pdf.Resolve(ref).(*syntax.Dict)
		if !ok {
			continue
		}
		subtype := nameOf(ann.Get("Subtype"))
		// Popup and Link annotations have no text of their own.
		switch subtype {
		case "Popup", "Link":
			continue
		}
		if glyphs := annotGlyphsCTM(pdf, ann, fonts, opts, pageNum); len(glyphs) > 0 {
			// AP appearance stream glyphs (already transformed to page coordinates) merge
			// into the page geometry stream and participate by position in unified
			// grouping and reading sort (issue16500: separate blocks prepended wrongly
			// broke order).
			annotGlyphs = append(annotGlyphs, glyphs...)
			continue
		}
		text := annotationText(pdf, ann, fonts, opts, pageNum)
		if strings.TrimSpace(text) != "" {
			out = append(out, text)
		}
	}
	return out, annotGlyphs
}

// annotGlyphsCTM extracts AP/N appearance stream glyphs and transforms them to
// page coordinates (ISO 32000 12.5.5: map BBox to /Rect, including Form
// /Matrix premultiplication).
func annotGlyphsCTM(pdf *syntax.Document, ann *syntax.Dict, fonts interpret.FontResolver, opts parseOptions, pageNum int) []interpret.Glyph {
	ap, ok := pdf.Resolve(ann.Get("AP")).(*syntax.Dict)
	if !ok {
		return nil
	}
	n, ok := pdf.Resolve(ap.Get("N")).(*syntax.Stream)
	if !ok || n.Subtype() != "Form" {
		return nil
	}
	resources := annResources(pdf, n, opts)
	identity := [6]float64{1, 0, 0, 1, 0, 0}
	ctm := identity
	rect, ok := pdf.Resolve(ann.Get("Rect")).(syntax.Array)
	if ok && len(rect) == 4 && n.Dict != nil {
		if bbox, ok2 := pdf.Resolve(n.Dict.Get("BBox")).(syntax.Array); ok2 && len(bbox) == 4 {
			r := [4]float64{toFloat(rect[0]), toFloat(rect[1]), toFloat(rect[2]), toFloat(rect[3])}
			b := [4]float64{toFloat(bbox[0]), toFloat(bbox[1]), toFloat(bbox[2]), toFloat(bbox[3])}
			if r[2] != r[0] && r[3] != r[1] && b[2] != b[0] && b[3] != b[1] {
				sx := (r[2] - r[0]) / (b[2] - b[0])
				sy := (r[3] - r[1]) / (b[3] - b[1])
				ctm = [6]float64{sx, 0, 0, sy, r[0] - b[0]*sx, r[1] - b[1]*sy}
			}
		}
	}
	if fm, ok := pdf.Resolve(n.Dict.Get("Matrix")).(syntax.Array); ok && len(fm) == 6 {
		m := [6]float64{toFloat(fm[0]), toFloat(fm[1]), toFloat(fm[2]), toFloat(fm[3]), toFloat(fm[4]), toFloat(fm[5])}
		ctm = [6]float64{
			m[0]*ctm[0] + m[1]*ctm[2],
			m[0]*ctm[1] + m[1]*ctm[3],
			m[2]*ctm[0] + m[3]*ctm[2],
			m[2]*ctm[1] + m[3]*ctm[3],
			m[4]*ctm[0] + m[5]*ctm[2] + ctm[4],
			m[4]*ctm[1] + m[5]*ctm[3] + ctm[5],
		}
	}
	glyphs, _ := pageGlyphsStream(pdf, n, resources, fonts, ctm, opts, pageNum)
	return glyphs
}

// annotationText extracts the text of one annotation: /AP/N appearance stream first, /Contents fallback.
func annotationText(pdf *syntax.Document, ann *syntax.Dict, fonts interpret.FontResolver, opts parseOptions, pageNum int) string {
	if ap, ok := pdf.Resolve(ann.Get("AP")).(*syntax.Dict); ok {
		n, ok := pdf.Resolve(ap.Get("N")).(*syntax.Stream)
		if ok && n.Subtype() == "Form" {
			resources := annResources(pdf, n, opts)
			glyphs, _ := pageGlyphsStream(pdf, n, resources, fonts, [6]float64{1, 0, 0, 1, 0, 0}, opts, pageNum)
			var lines []string
			for _, g := range glyphs {
				if strings.TrimSpace(g.Text) != "" {
					lines = append(lines, g.Text)
				}
			}
			if len(lines) > 0 {
				return strings.Join(lines, "\n")
			}
		}
	}
	if s, ok := ann.Get("Contents").(syntax.String); ok {
		return strings.TrimSpace(syntax.TextString(s))
	}
	return ""
}

// annResources resolves appearance stream font resources: prefer the stream's
// own /Resources, inheriting page resources when missing.
func annResources(pdf *syntax.Document, stm *syntax.Stream, opts parseOptions) interpret.FontResolver {
	if res, ok := pdf.Resolve(stm.Dict.Get("Resources")).(*syntax.Dict); ok {
		return fontsFromResources(pdf, res, opts)
	}
	return nil
}

// fontsFromResources builds a font table from a resource dictionary.
func fontsFromResources(pdf *syntax.Document, res *syntax.Dict, opts parseOptions) interpret.FontResolver {
	fontDicts, ok := pdf.Resolve(res.Get("Font")).(*syntax.Dict)
	if !ok {
		return nil
	}
	table := map[string]*font.Font{}
	for _, key := range fontDicts.Keys() {
		fd, ok := pdf.Resolve(fontDicts.Get(key)).(*syntax.Dict)
		if !ok {
			continue
		}
		subtype := nameOf(fd.Get("Subtype"))
		encoding, differences := parseFontEncoding(pdf, fd)
		widths := parseFontWidths(pdf, fd, subtype, encoding, differences)
		var cmapData []byte
		if tu, ok := pdf.Resolve(fd.Get("ToUnicode")).(*syntax.Stream); ok {
			cmapData = pdf.ReadStreamData(tu)
		}
		f := font.FromDict(subtype, encoding, differences, widths, cmapData, embeddedFontData(pdf, fd))
		f.Name = nameOf(pdf.Resolve(fd.Get("BaseFont")))
		attachBase14Encoding(f, encoding)
		f.DstLogical = opts.rtlDstMode == RTLDstLogical
		font.AttachPredef(f, encoding, cidOrdering(pdf, fd))
		attachEncodingCMap(pdf, fd, f)
		attachType3Matrix(pdf, fd, f)
		table[key] = f
	}
	return func(name string) *font.Font { return table[name] }
}

// parseFontWidths parses font width metrics: simple fonts use /Widths +
// /FirstChar and /FontDescriptor /MissingWidth; Type0 uses DescendantFonts[0]
// /DW and /W. Non-Type3 simple fonts without /Widths fall back to base14
// built-in metrics (same order as poppler: /Widths wins if present, built-in
// table only when missing).
func parseFontWidths(pdf *syntax.Document, fd *syntax.Dict, subtype, encoding string, differences map[byte]rune) *font.Widths {
	if subtype == "Type0" {
		dw := 1000.0
		var entries []font.WidthEntry
		if dfs, ok := pdf.Resolve(fd.Get("DescendantFonts")).(syntax.Array); ok && len(dfs) > 0 {
			if df, ok := pdf.Resolve(dfs[0]).(*syntax.Dict); ok {
				if v, ok := pdf.Resolve(df.Get("DW")).(syntax.Int); ok && v > 0 {
					dw = float64(v)
				}
				entries = parseWArray(pdf, pdf.Resolve(df.Get("W")))
			}
		}
		return font.ParseCIDWidths(dw, entries)
	}

	first := 0
	if v, ok := pdf.Resolve(fd.Get("FirstChar")).(syntax.Int); ok {
		first = int(v)
	}
	var widths []float64
	if arr, ok := pdf.Resolve(fd.Get("Widths")).(syntax.Array); ok {
		for _, item := range arr {
			widths = append(widths, toFloat(item))
		}
	} else if subtype != "Type3" {
		// No /Widths: non-embedded base14 fonts (or metric-compatible aliases) use
		// built-in AFM metrics -- the 500 estimate advances 22% less than uppercase
		// glyphs (really 722), so line assembly judging word boundaries by gaps
		// produces phantom spaces after uppercase letters (issue10175).
		if w := font.Base14Widths(nameOf(pdf.Resolve(fd.Get("BaseFont"))), encoding, differences); w != nil {
			return w
		}
	}
	if subtype == "Type3" {
		// Type 3 true widths live in the CharProc's first d0/d1 (owl does not execute
		// glyph streams), so 0 entries in /Widths are treated as the default width --
		// advancing by 0 leaves X1 stationary and line assembly mistakes subsequent TJ
		// gaps for word boundaries, adding spaces (french_diacritics added a space
		// between every letter).
		for i := range widths {
			if widths[i] == 0 {
				widths[i] = 500
			}
		}
	}
	missing := 0.0
	if desc, ok := pdf.Resolve(fd.Get("FontDescriptor")).(*syntax.Dict); ok {
		if v, ok := pdf.Resolve(desc.Get("MissingWidth")).(syntax.Int); ok {
			missing = float64(v)
		}
	}
	return font.ParseSimpleWidths(first, widths, missing)
}

// parseWArray parses a Type0 /W array into a list of entries:
// `c [w1 ...]` and `c1 c2 w` forms.
func parseWArray(pdf *syntax.Document, v syntax.Object) []font.WidthEntry {
	arr, ok := v.(syntax.Array)
	if !ok {
		return nil
	}
	var out []font.WidthEntry
	var cids []int // pending number buffer: 1 is the start CID of list form, 2 is c1 c2 of a range
	flushRange := func(width float64) {
		if len(cids) >= 2 {
			out = append(out, font.RangeWidthEntry(cids[0], cids[1], width))
		}
		cids = cids[:0]
	}
	for _, item := range arr {
		switch t := item.(type) {
		case syntax.Int:
			if len(cids) == 2 {
				flushRange(toFloat(t))
				continue
			}
			cids = append(cids, int(t))
		case syntax.Array:
			if len(cids) >= 1 {
				var list []float64
				for _, w := range t {
					list = append(list, toFloat(w))
				}
				out = append(out, font.ListWidthEntry(cids[0], list))
			}
			cids = cids[:0]
		}
	}
	return out
}

// pageGlyphsStream interprets an arbitrary Form XObject stream.
func pageGlyphsStream(pdf *syntax.Document, stm *syntax.Stream, resources interpret.FontResolver, fallback interpret.FontResolver, initialCTM [6]float64, opts parseOptions, pageNum int) (glyphs []interpret.Glyph, paths []interpret.Seg) {
	// Same as pageGlyphs: single-page fault isolation for appearance stream interpretation.
	defer func() {
		if recover() != nil {
			glyphs, paths = nil, nil
			opts.diags.add("pdf.page.xobject_recovered", SeverityWarning, pageNum,
				"form XObject interpreter panic; its text degraded to empty")
		}
	}()
	content := pdf.ReadStreamData(stm)
	if len(content) == 0 {
		return nil, nil
	}
	fonts := resources
	if fonts == nil {
		fonts = fallback
	}
	in := interpret.New([6]float64{1, 0, 0, 1, 0, 0}, fonts, 200_000)
	in.SetContext(pdf.Context())
	in.Run(content, pdf.Resolve)
	return in.Glyphs(), in.Paths()
}
