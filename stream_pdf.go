package owl

// Incremental PDF page streaming: interprets and projects one page at a time
// without building the whole-document IR, yielding a standalone single-page IR
// document per selected page. Input bytes are still read in full (Source
// contract). Pages are classified with document statistics accumulated from
// the pages seen so far (with a one-page lookahead for running-header evidence
// on the first page) and cross-page paragraph/table continuation merges use
// the next page as lookahead, matching Parse's conservative pairwise merge.
// Document-global evidence that only shows up later (a title size band
// introduced by a later page, a running header whose second occurrence is
// more than one page away, or structure-tree table segments continuing across
// three or more pages) can differ from Parse's whole-document result.

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"

	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/pdf/assemble"
	"github.com/3th1nk/owl/internal/pdf/interpret"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// PDFPage is one page emitted by StreamPDF. Number is the 1-based original
// document page number (WithPages keeps original numbers); Document is a
// standalone single-page IR document whose nodes, media and diagnostics belong
// to this page and whose Pages holds the page's own size fact.
type PDFPage struct {
	Number   int       `json:"number"`
	Width    float64   `json:"width"`
	Height   float64   `json:"height"`
	Document *Document `json:"document"`
}

// StreamPDF parses a PDF page by page, calling yield for each selected page in
// document order with a standalone single-page IR document. Returning a
// non-nil error from yield stops the stream and is returned unchanged. Only
// PDF input is supported; other formats return ErrUnsupported. Options behave
// as in Parse (WithPages, OCR/layout/formula, PDF media, password, media
// store). Cross-page paragraph/table continuation merges and structure-tree
// table segment merges use one page of lookahead; the first page is held
// until the next page is interpreted so page one's classification can see it.
func StreamPDF(ctx context.Context, src *Source, yield func(PDFPage) error, opts ...Option) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamPDF: nil yield callback")
	}
	data, err := src.ReadAll()
	if err != nil {
		return err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if o.store == nil && o.mediaDir != "" {
		o.store = &DirStore{Dir: filepath.Join(o.mediaDir, mediaScope(src))}
	}
	o.diags = &diagnosticSink{}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if Format(detect.Sniff(src.Name, data)) != FormatPDF {
		return fmt.Errorf("%w: StreamPDF supports PDF input only", ErrUnsupported)
	}
	state, err := newPDFParseCtx(ctx, data, o)
	if err != nil {
		return err
	}
	src.MIME = mimeOf(FormatPDF)
	s := &pdfStreamer{
		state:    state,
		yield:    yield,
		src:      src,
		classify: assemble.NewStreamClassifier(),
		firstAlt: map[int][4]float64{},
	}
	// Diagnostics recorded during document setup (e.g. xref recovery) belong
	// to the first emitted page (Parse records them with Page 0).
	s.globalDiags = state.opts.diags.list()
	if items := state.pdf.Outline(pageIndexOf(state.origPages)); len(items) > 0 {
		s.outline = items
	}
	if state.structData != nil {
		idx := pageIndexOf(state.origPages)
		s.altByPage = map[int][]pdfStreamAlt{}
		for _, it := range state.structData.AltItems {
			if it.Pg == nil {
				continue
			}
			pn, ok := idx[it.Pg]
			if !ok || pn < 1 {
				continue
			}
			s.altByPage[pn] = append(s.altByPage[pn], pdfStreamAlt{
				text:   it.Text,
				hasObj: it.HasObj,
				obj:    it.Obj.Num,
			})
		}
	}

	type heldPage struct {
		pi  int
		pg  *pdfPageScratch
		doc *Document
	}
	var held *heldPage
	var pending *PDFPage
	emit := func(p *PDFPage) error {
		// Final whole-document post-passes that are page-local in the
		// streaming contract: structure-tree first-row headers (after any
		// lookahead merge) and figure/table caption association.
		markStructTableHeaders(p.Document)
		associateCaptions(p.Document)
		if err := ctxErr(ctx); err != nil {
			return err
		}
		return yield(*p)
	}

	for pi := range state.pages {
		pg, doc, err := s.interpretPage(ctx, pi)
		if err != nil {
			return err
		}
		if pi == 0 {
			held = &heldPage{pi: pi, pg: pg, doc: doc}
			continue
		}
		if held != nil {
			// Page 0 waits for page 1's statistics (lookahead for repeated
			// running headers); project both now, merge the pair, emit page 0.
			if err := s.projectPage(ctx, held.pi, held.pg, held.doc); err != nil {
				return err
			}
			if err := s.projectPage(ctx, pi, pg, doc); err != nil {
				return err
			}
			mergePDFPagePair(held.doc, doc)
			if err := emit(&PDFPage{Number: state.pageNums[held.pi], Width: held.pg.size.Width, Height: held.pg.size.Height, Document: held.doc}); err != nil {
				return err
			}
			held = nil
			pending = &PDFPage{Number: state.pageNums[pi], Width: pg.size.Width, Height: pg.size.Height, Document: doc}
			continue
		}
		if err := s.projectPage(ctx, pi, pg, doc); err != nil {
			return err
		}
		mergePDFPagePair(pending.Document, doc)
		if err := emit(pending); err != nil {
			return err
		}
		pending = &PDFPage{Number: state.pageNums[pi], Width: pg.size.Width, Height: pg.size.Height, Document: doc}
	}
	if held != nil {
		if err := s.projectPage(ctx, held.pi, held.pg, held.doc); err != nil {
			return err
		}
		pending = &PDFPage{Number: state.pageNums[held.pi], Width: held.pg.size.Width, Height: held.pg.size.Height, Document: held.doc}
	}
	if pending != nil {
		if err := emit(pending); err != nil {
			return err
		}
	}
	return nil
}

type pdfStreamAlt struct {
	text   string
	hasObj bool
	obj    int
}

type pdfStreamer struct {
	state       *pdfParseCtx
	yield       func(PDFPage) error
	src         *Source
	classify    *assemble.StreamClassifier
	titles      pdfStreamTitleState
	outline     []syntax.OutlineItem
	altByPage   map[int][]pdfStreamAlt
	firstAlt    map[int][4]float64
	globalDiags []Diagnostic
}

// interpretPage runs the shared page pipeline for one page and records its
// classification statistics.
func (s *pdfStreamer) interpretPage(ctx context.Context, pi int) (*pdfPageScratch, *Document, error) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Format: FormatPDF}
	doc.Source = *s.src
	doc.newRoot()
	// Route diagnostics into a per-page sink; setup diagnostics were captured
	// separately in globalDiags.
	s.state.opts.diags = &diagnosticSink{}
	pg := &pdfPageScratch{}
	if err := s.state.runPage(ctx, doc, pi, pg); err != nil {
		return nil, nil, err
	}
	doc.Pages = []Page{pg.size}
	if diags := s.state.opts.diags.list(); len(diags) > 0 {
		if pi == 0 && len(s.globalDiags) > 0 {
			diags = append(append([]Diagnostic(nil), s.globalDiags...), diags...)
		}
		doc.Diagnostics = diags
	} else if pi == 0 && len(s.globalDiags) > 0 {
		doc.Diagnostics = append([]Diagnostic(nil), s.globalDiags...)
	}
	for ref, bbox := range pg.altGeom {
		if _, ok := s.firstAlt[ref]; !ok {
			s.firstAlt[ref] = bbox
		}
	}
	s.classify.AddPage(pg.rest)
	return pg, doc, nil
}

// projectPage classifies, builds page-local tables/alt/media and projects the
// page into its own document.
func (s *pdfStreamer) projectPage(ctx context.Context, pi int, pg *pdfPageScratch, doc *Document) error {
	lines := s.classifyPage(pg)
	var structTables []structTableOut
	if len(s.state.structTables) > 0 {
		structTables = buildStructTablesPage(pg.markGlyphs, s.state.structTables, pg.size, pg.pageNum)
		if len(pg.ruleGeom) > 0 {
			attachRuledTableGeometry(structTables, pg.ruleGeom, pg.size.Height)
		}
	}
	alts := s.altNodes(pg.pageNum, pg.size)
	var mediaNodes []mediaNode
	if s.state.opts.pdfMedia && s.state.opts.store != nil && len(pg.ocrLines) == 0 {
		mediaNodes = extractPageMedia(doc, s.state.pdf, ctx, pg.mediaPlacements, s.state.opts.store, map[int]mediaNode{}, pg.pageNum, pg.size.Height)
	}
	proj := &pdfProjector{doc: doc, dbg: s.state.opts.debug}
	projectPDFPageOCR(proj, pg.pageNum, pg.size, pg)
	projectPDFPageClassified(proj, pg.pageNum, pg.size, pg, lines, structTables, alts, mediaNodes)
	return nil
}

// classifyPage runs page-local assembly classification plus the three
// canonical heading sources (layout classes, structure tree, outline), keeping
// DocTitle assignment consistent with a streamed document.
func (s *pdfStreamer) classifyPage(pg *pdfPageScratch) []assemble.ClassifiedLine {
	lines := s.classify.ClassifyPage(pg.rest)
	if applyLayoutClassesPage(lines, pg.digClasses) {
		s.titles.resetPage(lines, s.classify)
	}
	if s.state.structData != nil {
		if applied, _ := assemble.ApplyStructLevelsPage(lines, s.state.structData.Headings); applied > 0 {
			s.titles.resetPage(lines, s.classify)
		}
		assemble.ApplyStructLists([][]assemble.ClassifiedLine{lines}, s.state.structData.Lists)
	}
	if len(s.outline) > 0 {
		assemble.ApplyOutlineLevels([][]assemble.ClassifiedLine{lines}, s.outline)
	}
	s.titles.observe(lines)
	for _, cl := range lines {
		if cl.DocTitle {
			s.titles.assigned = true
			s.classify.MarkDocTitleAssigned()
			break
		}
	}
	return lines
}

// pdfStreamTitleState tracks DocTitle assignment across streamed pages. Parse
// recomputes DocTitle over the whole document whenever layout/struct anchoring
// applies; streaming cannot revisit emitted pages, so a flag assigned on an
// earlier page is kept and later pages only assign when none exists yet.
type pdfStreamTitleState struct {
	assigned bool
	minLevel int
}

func (s *pdfStreamTitleState) observe(lines []assemble.ClassifiedLine) int {
	pageMin := 0
	for _, cl := range lines {
		if cl.Kind == assemble.KindTitle && cl.Level > 0 && (pageMin == 0 || cl.Level < pageMin) {
			pageMin = cl.Level
		}
	}
	if pageMin > 0 && (s.minLevel == 0 || pageMin < s.minLevel) {
		s.minLevel = pageMin
	}
	return pageMin
}

func (s *pdfStreamTitleState) resetPage(lines []assemble.ClassifiedLine, c *assemble.StreamClassifier) {
	pageMin := s.observe(lines)
	for i := range lines {
		lines[i].DocTitle = false
	}
	if pageMin == 0 {
		return
	}
	if s.assigned {
		return // an emitted page keeps the title; avoid a second one
	}
	assigned := false
	for i := range lines {
		if !assigned && lines[i].Kind == assemble.KindTitle && lines[i].Level == s.minLevel {
			lines[i].DocTitle = true
			assigned = true
		}
	}
	if assigned {
		s.assigned = true
		c.MarkDocTitleAssigned()
	} else {
		// Full Parse would place DocTitle on an earlier page (already
		// emitted); let later classification assign if none was emitted.
		c.ResetDocTitleAssigned()
	}
}

// altNodes builds the current page's /Alt text nodes; the geometry lookup uses
// the first placement seen across pages, matching Parse's document-order scan
// for pages within the one-page lookahead.
func (s *pdfStreamer) altNodes(pageNum int, size Page) []pdfAltNode {
	if s.state.structData == nil || s.state.opts.noAltText {
		return nil
	}
	items := s.altByPage[pageNum]
	if len(items) == 0 {
		return nil
	}
	out := make([]pdfAltNode, 0, len(items))
	for _, it := range items {
		an := pdfAltNode{text: it.text}
		if it.hasObj {
			if bbox, ok := s.firstAlt[it.obj]; ok {
				an.bbox = &Rect{X0: bbox[0], Y0: size.Height - bbox[3], X1: bbox[2], Y1: size.Height - bbox[1]}
			}
		}
		out = append(out, an)
	}
	return out
}

// buildStructTablesPage attributes structure-tree table rows to one page from
// that page's marked glyphs, mirroring buildStructTablesAll for a single page.
func buildStructTablesPage(markGlyphs map[int64][]interpret.Glyph, tables []*syntax.StructTable, size Page, pageNum int) []structTableOut {
	if markGlyphs == nil {
		return nil
	}
	var out []structTableOut
	for ti, tbl := range tables {
		var rows []*syntax.StructTR
		for _, row := range tbl.Rows {
			found := false
			for _, cell := range row.Cells {
				for _, k := range cell.Marks {
					if len(markGlyphs[k]) > 0 {
						found = true
						break
					}
				}
				if found {
					break
				}
			}
			if found {
				rows = append(rows, row)
			}
		}
		if len(rows) == 0 {
			continue
		}
		if td, bbox, ok := structTableGrid(markGlyphs, rows, pageNum, size.Width, size.Height); ok {
			out = append(out, structTableOut{td: td, bbox: bbox, owner: ti + 1})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].bbox.Y0 < out[j].bbox.Y0 })
	return out
}

// mergePDFPagePair applies mergeCrossPage's rules across two adjacent page
// documents: structure-tree table segments with the same owner join into the
// earlier page's table, then paragraph/table continuation joins the earlier
// page's last body candidate with the later page's body nodes.
func mergePDFPagePair(lead, next *Document) int {
	merged := mergeStructTablesAcross(lead, next)
	leadRoot, nextRoot := lead.Node(lead.Root), next.Node(next.Root)
	if leadRoot == nil || nextRoot == nil {
		return merged
	}
	var lastID NodeID
	var lastPage, lastKind int
	for _, id := range leadRoot.Children {
		n := lead.Node(id)
		if n == nil || n.Layer != LayerBody {
			continue
		}
		page := 0
		if len(n.Prov) > 0 {
			page = n.Prov[0].Page
		}
		switch {
		case textCandidate(n):
			lastID, lastPage, lastKind = id, page, 1
		case tableCandidate(n):
			lastID, lastPage, lastKind = id, page, 2
		default:
			lastID, lastPage, lastKind = 0, 0, 0
		}
	}
	keep := make([]NodeID, 0, len(nextRoot.Children))
	for _, id := range nextRoot.Children {
		n := next.Node(id)
		if n == nil || n.Layer != LayerBody {
			keep = append(keep, id)
			continue
		}
		page := 0
		if len(n.Prov) > 0 {
			page = n.Prov[0].Page
		}
		did := false
		if lastID != 0 && page == lastPage+1 {
			switch lastKind {
			case 1:
				did = joinParagraphs(lead.Node(lastID), n)
			case 2:
				did = mergeContinuedTable(lead.Node(lastID), n)
			}
		}
		if did {
			if node := lead.Node(lastID); node != nil {
				node.Prov = append(node.Prov, n.Prov...)
			}
			merged++
			continue
		}
		keep = append(keep, id)
		switch {
		case textCandidate(n):
			lastID, lastPage, lastKind = id, page, 1
		case tableCandidate(n):
			lastID, lastPage, lastKind = id, page, 2
		default:
			lastID, lastPage, lastKind = 0, 0, 0
		}
	}
	nextRoot.Children = keep
	if merged > 0 {
		compactNodes(next)
	}
	return merged
}

// mergeStructTablesAcross joins next's structure-tree table segments into
// lead's tables sharing the same owner, adopting the appended cells' media
// into lead's media list.
func mergeStructTablesAcross(lead, next *Document) int {
	leadRoot, nextRoot := lead.Node(lead.Root), next.Node(next.Root)
	if leadRoot == nil || nextRoot == nil {
		return 0
	}
	leads := map[int]NodeID{}
	for _, id := range leadRoot.Children {
		n := lead.Node(id)
		if n != nil && n.Type == LabelTable && n.Table != nil && n.structTableOwner != 0 {
			if _, ok := leads[n.structTableOwner]; !ok {
				leads[n.structTableOwner] = id
			}
		}
	}
	if len(leads) == 0 {
		return 0
	}
	merged := 0
	keep := make([]NodeID, 0, len(nextRoot.Children))
	for _, id := range nextRoot.Children {
		n := next.Node(id)
		if n != nil && n.Type == LabelTable && n.Table != nil && n.structTableOwner != 0 {
			if leadID, ok := leads[n.structTableOwner]; ok {
				leadNode := lead.Node(leadID)
				if leadNode != nil && leadNode.Table != nil && appendTableRowsWithMedia(lead, next, leadNode.Table, n.Table) {
					leadNode.Prov = append(leadNode.Prov, n.Prov...)
					merged++
					continue
				}
			}
		}
		keep = append(keep, id)
	}
	if merged > 0 {
		nextRoot.Children = keep
		compactNodes(next)
	}
	return merged
}

// appendTableRowsWithMedia is appendTableRows plus media-index adoption: rows
// moved from src's table into dst's table have their cell media references
// remapped into dst.Media.
func appendTableRowsWithMedia(dst, src *Document, at, bt *TableData) bool {
	before := len(at.Cells)
	if !appendTableRows(at, bt) {
		return false
	}
	for ri := before; ri < len(at.Cells); ri++ {
		row := make([]Cell, len(at.Cells[ri]))
		copy(row, at.Cells[ri])
		for ci := range row {
			remapCellMedia(dst, src, &row[ci])
		}
		at.Cells[ri] = row
	}
	return true
}

func remapCellMedia(dst, src *Document, c *Cell) {
	if len(c.Media) > 0 {
		for i, idx := range c.Media {
			if idx >= 0 && idx < len(src.Media) {
				dst.Media = append(dst.Media, src.Media[idx])
				c.Media[i] = len(dst.Media) - 1
			}
		}
	}
	for _, nt := range c.NestedTables {
		for _, row := range nt.Cells {
			for j := range row {
				remapCellMedia(dst, src, &row[j])
			}
		}
	}
}

// markStructTableHeaders applies the structure-tree first-row-text header
// convention to every remaining structure-tree table in the document.
func markStructTableHeaders(doc *Document) {
	root := doc.Node(doc.Root)
	if root == nil {
		return
	}
	for _, id := range root.Children {
		n := doc.Node(id)
		if n != nil && n.Type == LabelTable && n.Table != nil && n.structTableOwner != 0 {
			markStructHeader(n.Table)
		}
	}
}
