package owl

// PDF reflow layout: documents without page geometry (DOCX/HTML/Markdown/
// EPUB parse results) paginate automatically in flowing layout -- A4 (or the
// document's first-page size), margins, metric-based line wrapping (CJK
// breaks per character, punctuation line-start/line-end avoidance), heading
// level font sizes, list hanging indent, monospace font for code blocks,
// centered formulas, aspect-preserving scaled images, tables drawn with real
// grid lines (row/column spans, header shading and bold, in-cell newlines,
// automatic pagination).

import (
	"fmt"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/font"
)

const (
	pdfFlowMargin   = 56.0 // page margin (pt, about 2cm)
	pdfBodySize     = 11.0 // body font size
	pdfBodyLead     = 1.45 // body line spacing multiplier
	pdfTableSize    = 9.5  // table font size
	pdfTableCellPad = 4.0  // cell padding
)

// pdfHeadingSizes holds font sizes (pt) for heading levels 1-6.
var pdfHeadingSizes = [...]float64{20, 17, 15, 13, 12, 11}

// pdfReflow is the flowing layout engine: holds the page list and current
// page cursor (top is distance from page top in pt), and collects heading
// bookmarks, single-target URI link annotations, and the tagged-PDF structure
// tree while laying out.
type pdfReflow struct {
	doc      *Document
	rc       *pdfRunCtx
	pages    []*pdfPage
	idx      int
	pageW    float64
	pageH    float64
	margin   float64
	top      float64
	width    float64
	imgName  map[int]string
	imgSize  map[int][2]int
	outlines []pdfOutline
	annots   []pdfAnnot
	tb       *taggedBuilder
	slideOff bool // a GroupSlide container was laid out (next one starts a fresh page)
	// repeatTableHeaders repeats header rows on continuation pages (default true).
	repeatTableHeaders bool
	listCounters       map[listCounterKey]int
}

func newPDFReflow(doc *Document, rc *pdfRunCtx, pageW, pageH float64, imgName map[int]string, imgSize map[int][2]int, tb *taggedBuilder) *pdfReflow {
	f := &pdfReflow{doc: doc, rc: rc, pageW: pageW, pageH: pageH, margin: pdfFlowMargin, imgName: imgName, imgSize: imgSize, tb: tb, repeatTableHeaders: true}
	f.width = pageW - 2*pdfFlowMargin
	if f.width < 72 {
		f.width = 72
	}
	f.pages = []*pdfPage{{w: pageW, h: pageH}}
	f.top = pdfFlowMargin
	return f
}

// newPage appends a page and moves the cursor back to the top margin.
func (f *pdfReflow) newPage() {
	f.pages = append(f.pages, &pdfPage{w: f.pageW, h: f.pageH})
	f.idx = len(f.pages) - 1
	f.top = f.margin
}

// ensure ensures the current page has h remaining height (starts a new page if not).
func (f *pdfReflow) ensure(h float64) {
	if f.top+h > f.pageH-f.margin && f.top > f.margin+0.01 {
		f.newPage()
	}
}

// drawLine draws a line of text at top on the current page (baseline = top + 0.8*size).
func (f *pdfReflow) drawLine(text string, lat *font.Widths, res string, size, x float64, bold bool) {
	base := f.pageH - (f.top + size*0.8)
	f.rc.placeText(&f.pages[f.idx].content, text, res, lat, size, x, base, bold)
}

// layout walks document blocks and lays them out.
func (f *pdfReflow) layout() {
	f.body(f.doc.Root)
}

func (f *pdfReflow) body(id NodeID) {
	n := f.doc.Node(id)
	if n == nil {
		return
	}
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return
	}
	switch n.Type {
	case LabelTitle, LabelSectionHeader:
		f.heading(n)
	case LabelText, LabelUnknown:
		f.paragraph(n)
	case LabelListItem:
		if p := f.doc.Node(n.Parent); p == nil || p.Group == nil || p.Group.Kind != GroupList {
			f.paragraph(n)
		}
	case LabelCode:
		f.code(n.Text)
	case LabelTable:
		f.table(n.Table)
	case LabelPicture:
		f.picture(n)
	case LabelFormula:
		f.formula(n.Text)
	case LabelGroup:
		if n.Group != nil && n.Group.Kind == GroupList {
			f.list(n)
			return
		}
		// Deck containers (PPTX/ODP/PPT slides) each start on a fresh page; the
		// first slide uses the initial page. Content taller than one slide page
		// still spills onto continuation pages (content preservation).
		if n.Group != nil && n.Group.Kind == GroupSlide {
			if f.slideOff {
				f.newPage()
			}
			f.slideOff = true
		}
	}
	for _, c := range n.Children {
		f.body(c)
	}
}

// heading lays out a heading: font size by Level, bold, space before and
// after. Records a bookmark (first rendered line position) and, for
// single-target headings, a link annotation over the heading block.
func (f *pdfReflow) heading(n *Node) {
	text := strings.TrimSpace(n.Text)
	if text == "" {
		return
	}
	lvl := n.Level
	if lvl < 1 {
		lvl = 1
	}
	if lvl > len(pdfHeadingSizes) {
		lvl = len(pdfHeadingSizes)
	}
	size := pdfHeadingSizes[lvl-1]
	lead := size * 1.3
	lines := pdfWrapLines(f.rc, text, f.rc.bold, size, f.width)
	align := nodeAlign(n)
	if f.top > f.margin+0.01 {
		f.top += size * 0.5
	}
	topStart := f.top
	role := pdfStructRole(n)
	el := f.tb.push(role)
	var outlined bool
	var mcPage, mcid int
	mcOpen := false
	for _, line := range lines {
		f.ensure(lead)
		if line != "" {
			if !outlined {
				outlined = true
				f.outlines = append(f.outlines, pdfOutline{level: lvl, title: pdfOutlineTitle(text), page: f.idx, y: f.pageH - f.top})
			}
			if !mcOpen || mcPage != f.idx {
				if mcOpen {
					bdcClose(&f.pages[mcPage].content)
				}
				mcid = f.tb.mark(el, f.idx)
				mcPage = f.idx
				bdcOpen(&f.pages[mcPage].content, role, mcid)
				mcOpen = true
			}
			x := f.margin
			if align == AlignCenter || align == AlignRight {
				w := f.rc.runWidth([]rune(line), f.rc.bold, size)
				x = f.margin + (f.width-w)/2
				if align == AlignRight {
					x = f.margin + f.width - w
				}
			}
			f.drawLine(line, f.rc.bold, "/F2", size, x, true)
		}
		f.top += lead
	}
	if mcOpen {
		bdcClose(&f.pages[mcPage].content)
	}
	f.tb.pop()
	f.top += size * 0.3
	if len(n.Links) == 1 {
		f.annots = append(f.annots, pdfAnnot{page: f.idx, rect: [4]float64{f.margin, f.pageH - f.top, f.margin + f.width, f.pageH - topStart}, uri: n.Links[0]})
	}
}

// paragraph lays out a body paragraph (auto wrap, small space after); a
// single hyperlink target on the node becomes a link annotation over the
// whole paragraph block, and Style.Align drives center/right/justify
// placement (justify stretches every line except the last; lines without
// spaces fall back to left alignment).
func (f *pdfReflow) paragraph(n *Node) {
	text := strings.Trim(n.Text, " \t\r\n")
	if text == "" {
		return
	}
	align := nodeAlign(n)
	startTop := f.top
	firstPage := -1
	lead := pdfBodySize * pdfBodyLead
	lines := pdfWrapLines(f.rc, text, f.rc.latin, pdfBodySize, f.width)
	last := len(lines) - 1
	el := f.tb.push("P")
	var mcPage, mcid int
	mcOpen := false
	for i, line := range lines {
		f.ensure(lead)
		if firstPage < 0 {
			firstPage = f.idx
		}
		if line != "" {
			if !mcOpen || mcPage != f.idx {
				if mcOpen {
					bdcClose(&f.pages[mcPage].content)
				}
				mcid = f.tb.mark(el, f.idx)
				mcPage = f.idx
				bdcOpen(&f.pages[mcPage].content, "P", mcid)
				mcOpen = true
			}
			switch {
			case align == AlignCenter || align == AlignRight:
				w := f.rc.runWidth([]rune(line), f.rc.latin, pdfBodySize)
				x := f.margin + (f.width-w)/2
				if align == AlignRight {
					x = f.margin + f.width - w
				}
				f.drawLine(line, f.rc.latin, "/F1", pdfBodySize, x, false)
			case align == AlignJustify && i < last:
				base := f.pageH - (f.top + pdfBodySize*0.8)
				f.rc.placeTextJustify(&f.pages[f.idx].content, line, "/F1", f.rc.latin, pdfBodySize, f.margin, base, f.width)
			default:
				f.drawLine(line, f.rc.latin, "/F1", pdfBodySize, f.margin, false)
			}
		}
		f.top += lead
	}
	if mcOpen {
		bdcClose(&f.pages[mcPage].content)
	}
	f.tb.pop()
	f.top += 4
	if len(n.Links) == 1 && firstPage >= 0 {
		f.annots = append(f.annots, pdfAnnot{page: firstPage, rect: [4]float64{f.margin, f.pageH - f.top, f.margin + f.width, f.pageH - startTop}, uri: n.Links[0]})
	}
}

// nodeAlign returns the node's horizontal alignment from Style.Align ("" =
// left/default).
func nodeAlign(n *Node) string {
	if n != nil && n.Style != nil {
		return n.Style.Align
	}
	return ""
}

// cellAlign returns a table cell's horizontal alignment ("" = left/default;
// justify is not meaningful in a narrow cell and falls back to left).
func cellAlign(c *Cell) string {
	if c != nil && c.Style != nil && c.Style.Align != AlignJustify {
		return c.Style.Align
	}
	return ""
}

// list lays out a list container: each item has a marker and hanging indent;
// item depth comes from listItemLevel (structural nesting or backend level attrs).
func (f *pdfReflow) list(g *Node) {
	ordered, _ := g.Attrs["md.ordered"].(bool)
	if f.listCounters == nil {
		f.listCounters = map[listCounterKey]int{}
	}
	f.tb.push("L")
	defer f.tb.pop()
	for _, ch := range g.Children {
		cn := f.doc.Node(ch)
		if cn == nil {
			continue
		}
		if cn.Type == LabelGroup && cn.Group != nil && cn.Group.Kind == GroupList {
			f.list(cn)
			continue
		}
		itemLevel := listItemLevel(f.doc, cn)
		marker := ""
		if m, _ := cn.Attrs["docx.marker"].(string); m != "" {
			marker = m
		} else if ordered {
			num := nextOrderedListNumber(f.listCounters, g.ID, itemLevel)
			marker = fmt.Sprintf("%d.", num)
		} else {
			bullets := [...]string{"•", "–", "·"}
			marker = bullets[itemLevel%len(bullets)]
		}
		if cn.Type == LabelListItem || cn.Text != "" {
			f.listItem(marker, cn.Text, cn.Links, nodeAlign(cn), itemLevel)
		}
		for _, gc := range cn.Children {
			gcn := f.doc.Node(gc)
			if gcn == nil {
				continue
			}
			if gcn.Type == LabelGroup && gcn.Group != nil && gcn.Group.Kind == GroupList {
				f.list(gcn)
			} else {
				f.body(gc)
			}
		}
	}
}

// listItem lays out a single list item: the marker hangs left of the text
// column so the item text stays aligned with the document margin (nested
// levels indent both), wrapped and continuation lines align with the text
// start; a single hyperlink target covers the item's text block, and
// center/right alignment applies to the text area (justify falls back to left).
func (f *pdfReflow) listItem(marker, text string, links []string, align string, level int) {
	size := pdfBodySize
	lead := size * pdfBodyLead
	indent := float64(level) * 18
	textX := f.margin + indent
	markerW := f.rc.runWidth([]rune(marker), f.rc.latin, size)
	gap := size * 0.5
	markerX := textX - markerW - gap
	avail := f.width - indent
	if avail < 24 {
		avail = 24
	}
	text = strings.Trim(text, " \t\r\n")
	var lines []string
	if text == "" {
		lines = []string{""}
	} else {
		lines = pdfWrapLines(f.rc, text, f.rc.latin, size, avail)
	}
	startTop := f.top
	f.tb.push("LI")
	bodyEl := -1
	bodyOpen, bodyPage, bodyMc := false, 0, 0
	for i, line := range lines {
		f.ensure(lead)
		if i == 0 && marker != "" {
			lblEl := f.tb.push("Lbl")
			lblMc := f.tb.mark(lblEl, f.idx)
			bdcOpen(&f.pages[f.idx].content, "Lbl", lblMc)
			f.drawLine(marker, f.rc.latin, "/F1", size, markerX, false)
			bdcClose(&f.pages[f.idx].content)
			f.tb.pop()
		}
		if line != "" {
			if bodyEl < 0 {
				bodyEl = f.tb.push("LBody")
			}
			if !bodyOpen || bodyPage != f.idx {
				if bodyOpen {
					bdcClose(&f.pages[bodyPage].content)
				}
				bodyMc = f.tb.mark(bodyEl, f.idx)
				bodyPage = f.idx
				bdcOpen(&f.pages[bodyPage].content, "LBody", bodyMc)
				bodyOpen = true
			}
			tx := textX
			if align == AlignCenter || align == AlignRight {
				w := f.rc.runWidth([]rune(line), f.rc.latin, size)
				tx = textX + (avail-w)/2
				if align == AlignRight {
					tx = textX + avail - w
				}
			}
			f.drawLine(line, f.rc.latin, "/F1", size, tx, false)
		}
		f.top += lead
	}
	if bodyOpen {
		bdcClose(&f.pages[bodyPage].content)
	}
	if bodyEl >= 0 {
		f.tb.pop()
	}
	f.tb.pop()
	f.top += 2
	if len(links) == 1 && text != "" {
		f.annots = append(f.annots, pdfAnnot{page: f.idx, rect: [4]float64{f.margin, f.pageH - f.top, f.margin + f.width, f.pageH - startTop}, uri: links[0]})
	}
}

// code lays out a code block: Courier monospace, original lines preserved,
// overlong lines hard-wrapped.
func (f *pdfReflow) code(text string) {
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return
	}
	size := 9.0
	lead := size * 1.35
	f.top += 2
	el := f.tb.push("Code")
	mcOpen, mcPage, mcid := false, 0, 0
	for _, line := range strings.Split(text, "\n") {
		line = strings.ReplaceAll(line, "\t", "    ")
		for _, seg := range pdfWrapHard(f.rc, line, f.rc.mono, size, f.width) {
			f.ensure(lead)
			if seg != "" {
				if !mcOpen || mcPage != f.idx {
					if mcOpen {
						bdcClose(&f.pages[mcPage].content)
					}
					mcid = f.tb.mark(el, f.idx)
					mcPage = f.idx
					bdcOpen(&f.pages[mcPage].content, "Code", mcid)
					mcOpen = true
				}
				f.drawLine(seg, f.rc.mono, "/F4", size, f.margin, false)
			}
			f.top += lead
		}
	}
	if mcOpen {
		bdcClose(&f.pages[mcPage].content)
	}
	f.tb.pop()
	f.top += 5
}

// formula lays out a formula block: centered, wraps when too wide.
func (f *pdfReflow) formula(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	lead := pdfBodySize * pdfBodyLead
	avail := f.width - 40
	if avail < 40 {
		avail = 40
	}
	lines := pdfWrapLines(f.rc, text, f.rc.latin, pdfBodySize, avail)
	f.top += 3
	el := f.tb.push("P")
	mcOpen, mcPage, mcid := false, 0, 0
	for _, line := range lines {
		f.ensure(lead)
		if line != "" {
			if !mcOpen || mcPage != f.idx {
				if mcOpen {
					bdcClose(&f.pages[mcPage].content)
				}
				mcid = f.tb.mark(el, f.idx)
				mcPage = f.idx
				bdcOpen(&f.pages[mcPage].content, "P", mcid)
				mcOpen = true
			}
			w := f.rc.runWidth([]rune(line), f.rc.latin, pdfBodySize)
			x := f.margin + (f.width-w)/2
			if x < f.margin {
				x = f.margin
			}
			f.drawLine(line, f.rc.latin, "/F1", pdfBodySize, x, false)
		}
		f.top += lead
	}
	if mcOpen {
		bdcClose(&f.pages[mcPage].content)
	}
	f.tb.pop()
	f.top += 5
}

// picture lays out an image: aspect-preserving fit to content width by
// intrinsic size (max 90% page height), centered; missing media degrades to
// an alt-text paragraph.
func (f *pdfReflow) picture(n *Node) {
	if n.Media != nil {
		if name, ok := f.imgName[n.Media.Index]; ok && name != "" {
			if dims, ok := f.imgSize[n.Media.Index]; ok && dims[0] > 0 && dims[1] > 0 {
				w, h := float64(dims[0]), float64(dims[1])
				scale := 1.0
				if w > f.width {
					scale = f.width / w
				}
				maxH := (f.pageH - 2*f.margin) * 0.9
				if h*scale > maxH && maxH > 0 {
					scale = maxH / h
				}
				w *= scale
				h *= scale
				f.ensure(h + 8)
				x := f.margin + (f.width-w)/2
				y := f.pageH - (f.top + h)
				el := f.tb.push("Figure")
				bbox := [4]float64{x, y, x + w, y + h}
				alt := ""
				if n.Media != nil {
					alt = n.Media.Desc
				}
				f.tb.setFigure(el, alt, &bbox)
				mcid := f.tb.mark(el, f.idx)
				bdcOpen(&f.pages[f.idx].content, "Figure", mcid)
				fmt.Fprintf(&f.pages[f.idx].content, "q %s 0 0 %s %s %s cm %s Do Q\n",
					num2s(w), num2s(h), num2s(x), num2s(y), name)
				bdcClose(&f.pages[f.idx].content)
				f.tb.pop()
				f.top += h + 8
				return
			}
		}
	}
	if n.Media != nil && n.Media.Desc != "" {
		f.paragraph(&Node{Text: n.Media.Desc})
	}
}

// table lays out a table: compute overall layout first (column widths, row
// heights, wrapping), then paginate and draw row by row; when a table splits
// across pages the header rows repeat at the top of the continuation page.
func (f *pdfReflow) table(td *TableData) {
	tl := pdfLayoutTable(f.rc, td, f.width, pdfTableSize)
	if tl == nil {
		return
	}
	f.top += 2
	tableEl := f.tb.push("Table")
	rowNeed := func(r int) float64 {
		need := tl.rowH[r]
		for _, hi := range tl.holdByRow[r] {
			if hh := tl.holderHeight(&tl.hold[hi]); hh > need {
				need = hh
			}
		}
		return need
	}
	headerH := 0.0
	head := tl.head
	if !f.repeatTableHeaders {
		head = 0
	}
	if head > tl.rows {
		head = tl.rows
	}
	for r := 0; r < head; r++ {
		headerH += tl.rowH[r]
	}
	if head > 0 && head < tl.rows {
		f.ensure(headerH + rowNeed(head))
	}
	headerCells := make([][]int, head)
	pageOfRow := -1
	for r := 0; r < tl.rows; r++ {
		need := rowNeed(r)
		repeatHeader := head > 0 && r >= head
		if repeatHeader {
			if f.top+headerH+need > f.pageH-f.margin && f.top > f.margin+0.01 {
				f.newPage()
			}
		} else {
			f.ensure(need)
		}
		if f.idx != pageOfRow {
			if pageOfRow >= 0 && repeatHeader {
				for hr := 0; hr < head; hr++ {
					drawPDFTableRow(&f.pages[f.idx].content, f.pageH, f.margin, f.top, tl, hr, f.rc, f.tb, tableEl, f.idx, headerCells[hr], head)
					f.top += tl.rowH[hr]
				}
			}
			pageOfRow = f.idx
		}
		cells := drawPDFTableRow(&f.pages[f.idx].content, f.pageH, f.margin, f.top, tl, r, f.rc, f.tb, tableEl, f.idx, nil, 0)
		if r < head {
			headerCells[r] = cells
		}
		f.top += tl.rowH[r]
	}
	f.tb.pop()
	f.top += 8
}

// pdfTableCell is an owning cell (origin + spans + pre-wrapped lines).
type pdfTableCell struct {
	row, col int
	rs, cs   int
	text     string
	lines    []string
	bold     bool
	align    string // cell text alignment ("" = left; justify falls back to left)
}

// pdfTableLayout is the table layout result (column widths, row heights,
// per-cell wrapped lines).
type pdfTableLayout struct {
	rows, cols, head int
	colW, rowH       []float64
	hold             []pdfTableCell
	holdByRow        [][]int
	size, lead, pad  float64
}

// spanWidth returns the total width of cs columns starting at col.
func (tl *pdfTableLayout) spanWidth(col, cs int) float64 {
	var w float64
	for j := col; j < col+cs && j < tl.cols; j++ {
		w += tl.colW[j]
	}
	return w
}

// holderHeight returns the total height of an owning cell (including row spans).
func (tl *pdfTableLayout) holderHeight(h *pdfTableCell) float64 {
	var hh float64
	for r := h.row; r < h.row+h.rs && r < tl.rows; r++ {
		hh += tl.rowH[r]
	}
	return hh
}

// holderHeightClipped returns the holder height clipped to rows before limitRow;
// repeated header cells that rowspan into the body must not overdraw the body.
func (tl *pdfTableLayout) holderHeightClipped(h *pdfTableCell, limitRow int) float64 {
	end := h.row + h.rs
	if end > limitRow {
		end = limitRow
	}
	var hh float64
	for r := h.row; r < end && r < tl.rows; r++ {
		hh += tl.rowH[r]
	}
	return hh
}

// pdfTableHeight returns the total table height.
func pdfTableHeight(tl *pdfTableLayout) float64 {
	if tl == nil {
		return 0
	}
	var h float64
	for _, v := range tl.rowH {
		h += v
	}
	return h
}

// pdfFitTable picks the largest font size that fits the table within the
// given height (geometry path; if none fit, uses the smallest size).
func pdfFitTable(rc *pdfRunCtx, td *TableData, width, maxH float64) *pdfTableLayout {
	var best *pdfTableLayout
	for _, sz := range []float64{9, 8.5, 8, 7.5, 7, 6.5, 6, 5.5, 5} {
		tl := pdfLayoutTable(rc, td, width, sz)
		if tl == nil {
			return nil
		}
		best = tl
		if pdfTableHeight(tl) <= maxH {
			return tl
		}
	}
	return best
}

// pdfCellText returns the cell layout text: cell text + nested tables
// flattened to row text (no content loss).
func pdfCellText(cell *Cell) string {
	t := strings.TrimRight(cell.Text, "\n")
	for _, nt := range cell.NestedTables {
		sub := pdfTableText(&Node{Table: nt})
		if sub == "" {
			continue
		}
		if strings.TrimSpace(t) != "" {
			t += "\n"
		}
		t += sub
	}
	return t
}

// pdfLayoutTable computes table layout: occupancy grid (spans), column
// widths normalized from single-column cell natural widths to width,
// per-cell wrapping, row heights with row-spanning cell compensation.
func pdfLayoutTable(rc *pdfRunCtx, td *TableData, width, size float64) *pdfTableLayout {
	if td == nil {
		return nil
	}
	rows := len(td.Cells)
	if td.Rows > rows {
		rows = td.Rows
	}
	if rows == 0 {
		return nil
	}
	cols := td.Cols
	for _, row := range td.Cells {
		if len(row) > cols {
			cols = len(row)
		}
	}
	if cols == 0 {
		return nil
	}
	tl := &pdfTableLayout{rows: rows, cols: cols, size: size, lead: size * 1.3, pad: pdfTableCellPad}
	occ := make([][]bool, rows)
	for i := range occ {
		occ[i] = make([]bool, cols)
	}
	head := 0
	for head < len(td.Cells) && rowHasHeader(td.Cells[head]) {
		head++
	}
	tl.head = head
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			if occ[r][c] {
				continue
			}
			var cell Cell
			if r < len(td.Cells) && c < len(td.Cells[r]) {
				cell = td.Cells[r][c]
			}
			rs, cs := cell.RowSpan, cell.ColSpan
			if rs < 1 {
				rs = 1
			}
			if cs < 1 {
				cs = 1
			}
			if r+rs > rows {
				rs = rows - r
			}
			if c+cs > cols {
				cs = cols - c
			}
			for i := 0; i < rs; i++ {
				for j := 0; j < cs; j++ {
					if i+j > 0 {
						occ[r+i][c+j] = true
					}
				}
			}
			tl.hold = append(tl.hold, pdfTableCell{
				row: r, col: c, rs: rs, cs: cs,
				text:  pdfCellText(&cell),
				bold:  cell.Header || r < head,
				align: cellAlign(&cell),
			})
		}
	}
	tl.holdByRow = make([][]int, rows)
	for i := range tl.hold {
		tl.holdByRow[tl.hold[i].row] = append(tl.holdByRow[tl.hold[i].row], i)
	}

	// Column widths: single-column cell natural width (longest unwrapped line) normalized to available width.
	nat := make([]float64, cols)
	for j := range nat {
		nat[j] = 24
	}
	for _, h := range tl.hold {
		if h.cs != 1 {
			continue
		}
		lat := rc.latin
		if h.bold {
			lat = rc.bold
		}
		for _, line := range strings.Split(h.text, "\n") {
			if w := rc.runWidth([]rune(line), lat, size) + 2*tl.pad; w > nat[h.col] {
				nat[h.col] = w
			}
		}
	}
	total := 0.0
	for _, w := range nat {
		total += w
	}
	if width <= 0 || total <= 0 {
		return nil
	}
	tl.colW = make([]float64, cols)
	for j := range tl.colW {
		tl.colW[j] = nat[j] * width / total
	}

	// Per-cell wrapping and row heights: single-row cells set height first; row-spanning cells top up the last row when short.
	tl.rowH = make([]float64, rows)
	minH := tl.lead + 2*tl.pad
	for r := range tl.rowH {
		tl.rowH[r] = minH
	}
	type spanNeed struct {
		idx  int
		need float64
	}
	var spans []spanNeed
	for i := range tl.hold {
		h := &tl.hold[i]
		cw := tl.spanWidth(h.col, h.cs) - 2*tl.pad
		if cw < 8 {
			cw = 8
		}
		lat := rc.latin
		if h.bold {
			lat = rc.bold
		}
		if strings.TrimSpace(h.text) == "" {
			h.lines = []string{""}
		} else {
			h.lines = pdfWrapLines(rc, h.text, lat, size, cw)
		}
		need := float64(len(h.lines))*tl.lead + 2*tl.pad
		if h.rs == 1 {
			if need > tl.rowH[h.row] {
				tl.rowH[h.row] = need
			}
		} else {
			spans = append(spans, spanNeed{idx: i, need: need})
		}
	}
	for _, sn := range spans {
		h := &tl.hold[sn.idx]
		sum := 0.0
		for r := h.row; r < h.row+h.rs; r++ {
			sum += tl.rowH[r]
		}
		if sum < sn.need {
			tl.rowH[h.row+h.rs-1] += sn.need - sum
		}
	}
	return tl
}

// drawPDFTableRow draws all owning cells starting at row (borders, header
// shading, and text, including row/column spans). top is the row top's
// distance from page top. Decorative ruling stays outside the structure
// marks; each cell's text is one TH/TD content item. When reuse is non-nil
// (repeated header rows on a continuation page) no new structure elements are
// created: the existing cell elements receive a fresh mark on the new page.
// Returns the row's cell element indices on a normal draw.
func drawPDFTableRow(b *strings.Builder, pageH, x, top float64, tl *pdfTableLayout, row int, rc *pdfRunCtx, tb *taggedBuilder, tableEl, page int, reuse []int, limitRow int) []int {
	if reuse == nil {
		rowEl := tb.push("TR")
		_ = rowEl
		_ = tableEl
		defer tb.pop()
	}
	var cells []int
	for j, hi := range tl.holdByRow[row] {
		h := &tl.hold[hi]
		cx := x
		for col := 0; col < h.col; col++ {
			cx += tl.colW[col]
		}
		cw := tl.spanWidth(h.col, h.cs)
		hh := tl.holderHeight(h)
		clipped := false
		if limitRow > 0 && h.row+h.rs > limitRow {
			hh = tl.holderHeightClipped(h, limitRow)
			clipped = true
		}
		y := pageH - (top + hh)
		if h.bold {
			fmt.Fprintf(b, "q 0.94 g %s %s %s %s re f Q\n", num2s(cx), num2s(y), num2s(cw), num2s(hh))
		}
		fmt.Fprintf(b, "q 0.5 G 0.4 w %s %s %s %s re S Q\n", num2s(cx), num2s(y), num2s(cw), num2s(hh))
		lat, res := rc.latin, "/F1"
		if h.bold {
			lat, res = rc.bold, "/F2"
		}
		role := "TD"
		if h.bold {
			role = "TH"
		}
		cellEl := 0
		pushed := false
		if reuse != nil && j < len(reuse) {
			cellEl = reuse[j]
		} else {
			cellEl = tb.push(role)
			pushed = true
		}
		mcid := tb.mark(cellEl, page)
		bdcOpen(b, role, mcid)
		lines := h.lines
		if clipped {
			maxLines := 0
			if hh > 2*tl.pad {
				maxLines = int((hh - 2*tl.pad + 0.01) / tl.lead)
			}
			if maxLines < len(lines) {
				lines = lines[:maxLines]
			}
		}
		for i, line := range lines {
			if line == "" {
				continue
			}
			baseline := pageH - (top + tl.pad + float64(i)*tl.lead + tl.size*0.8)
			tx := cx + tl.pad
			if h.align == AlignCenter || h.align == AlignRight {
				w := rc.runWidth([]rune(line), lat, tl.size)
				avail := cw - 2*tl.pad
				if avail < 8 {
					avail = 8
				}
				tx = cx + tl.pad + (avail-w)/2
				if h.align == AlignRight {
					tx = cx + tl.pad + avail - w
				}
			}
			rc.placeText(b, line, res, lat, tl.size, tx, baseline, h.bold)
		}
		bdcClose(b)
		if pushed {
			cells = append(cells, cellEl)
			tb.pop()
		}
	}
	return cells
}

// pdfWrapLines wraps text into multiple lines by width (newlines force
// segments). lat is the Latin metrics table (regular/bold/mono passed by
// caller).
func pdfWrapLines(rc *pdfRunCtx, text string, lat *font.Widths, size, maxW float64) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ReplaceAll(text, "\t", "    ")
	var out []string
	for _, para := range strings.Split(text, "\n") {
		out = append(out, pdfWrapParagraph(rc, para, lat, size, maxW)...)
	}
	if len(out) == 0 {
		out = []string{""}
	}
	return out
}

// pdfWrapParagraph greedily wraps a single paragraph (no newlines): breaks
// at spaces and between CJK characters, disallowing closing punctuation at
// line start and opening punctuation at line end (kinsoku; slight overflow
// allowed when necessary).
func pdfWrapParagraph(rc *pdfRunCtx, para string, lat *font.Widths, size, maxW float64) []string {
	if para == "" {
		return []string{""}
	}
	if maxW <= 0 {
		return []string{para}
	}
	runes := []rune(para)
	var lines []string
	var cur []rune
	curW := 0.0
	flush := func() {
		lines = append(lines, strings.TrimRight(string(cur), " "))
		cur = cur[:0]
		curW = 0
	}
	for i := 0; i < len(runes); {
		r := runes[i]
		var tok []rune
		if r == ' ' {
			j := i
			for j < len(runes) && runes[j] == ' ' {
				j++
			}
			tok = runes[i:j]
			i = j
		} else if pdfCJKRune(r) {
			tok = runes[i : i+1]
			i++
		} else {
			j := i
			for j < len(runes) && runes[j] != ' ' && !pdfCJKRune(runes[j]) {
				j++
			}
			tok = runes[i:j]
			i = j
		}
		tw := rc.runWidth(tok, lat, size)
		if r == ' ' {
			if len(cur) == 0 {
				continue // drop leading spaces on a line
			}
			cur = append(cur, tok...)
			curW += tw
			continue
		}
		if len(cur) > 0 && curW+tw > maxW+0.01 && pdfAllowBreak(cur, tok) {
			flush()
		}
		if len(cur) == 0 && tw > maxW+0.01 {
			// Single token wider than maxW: hard-wrap per character.
			for _, cr := range tok {
				cw := rc.runWidth([]rune{cr}, lat, size)
				if len(cur) > 0 && curW+cw > maxW+0.01 {
					flush()
				}
				cur = append(cur, cr)
				curW += cw
			}
			continue
		}
		cur = append(cur, tok...)
		curW += tw
	}
	if len(cur) > 0 || len(lines) == 0 {
		flush()
	}
	return lines
}

// pdfAllowBreak reports whether breaking after cur and before tok is legal (kinsoku).
func pdfAllowBreak(cur, tok []rune) bool {
	if len(tok) > 0 && pdfClosingPunct(tok[0]) {
		return false
	}
	j := len(cur)
	for j > 0 && cur[j-1] == ' ' {
		j--
	}
	if j > 0 && pdfOpeningPunct(cur[j-1]) {
		return false
	}
	return true
}

// pdfWrapHard hard-wraps by rune (for code blocks, not by word).
func pdfWrapHard(rc *pdfRunCtx, line string, lat *font.Widths, size, maxW float64) []string {
	runes := []rune(line)
	if len(runes) == 0 {
		return []string{""}
	}
	if maxW <= 0 {
		return []string{line}
	}
	var out []string
	start := 0
	w := 0.0
	for i, r := range runes {
		rw := rc.runWidth([]rune{r}, lat, size)
		if i > start && w+rw > maxW+0.01 {
			out = append(out, string(runes[start:i]))
			start = i
			w = 0
		}
		w += rw
	}
	out = append(out, string(runes[start:]))
	return out
}

// pdfCJKRune reports whether the rune is a CJK-family character that can
// break per character (including kana, Hangul, fullwidth punctuation).
func pdfCJKRune(r rune) bool {
	switch {
	case r >= 0x2E80 && r <= 0x9FFF:
		return true
	case r >= 0xAC00 && r <= 0xD7AF:
		return true
	case r >= 0xF900 && r <= 0xFAFF:
		return true
	case r >= 0xFF00 && r <= 0xFFEF:
		return true
	}
	return false
}

const (
	pdfClosingPuncts = "，。、；：？！）】》」』〕〉”’…,.;:?!)]}»"
	pdfOpeningPuncts = "（【《「『〔〈“‘([{«"
)

func pdfClosingPunct(r rune) bool { return strings.ContainsRune(pdfClosingPuncts, r) }
func pdfOpeningPunct(r rune) bool { return strings.ContainsRune(pdfOpeningPuncts, r) }
