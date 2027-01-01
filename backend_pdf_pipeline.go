package owl

// Shared PDF page pipeline: document setup and one-page interpretation used by
// both parsePDF (whole-document IR) and StreamPDF (page-by-page standalone
// documents). Keeping the page loop in one place keeps the two entry points'
// content identical.

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/assemble"
	"github.com/3th1nk/owl/internal/pdf/interpret"
	"github.com/3th1nk/owl/internal/pdf/raster"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// pdfParseCtx holds the document-level PDF parse setup shared by Parse and
// StreamPDF.
type pdfParseCtx struct {
	pdf          *syntax.Document
	opts         parseOptions
	pages        []*syntax.Dict
	origPages    []*syntax.Dict
	pageNums     []int
	structData   *syntax.StructTreeData
	spOf         func(any) int
	propsOf      func(any, string) *syntax.Dict
	structTables []*syntax.StructTable
	tableMarks   map[int64]bool
	headingMarks map[int64]bool
}

// newPDFParseCtx opens the PDF object layer, resolves the page tree (honoring
// WithPages and keeping original page numbers) and extracts the structure-tree
// table/heading context shared by all pages.
func newPDFParseCtx(ctx context.Context, data []byte, opts parseOptions) (*pdfParseCtx, error) {
	// One byte above the attachment entry cap so an embedded-file stream that
	// expands past the cap is observable as an over-cap length instead of being
	// truncated to exactly the cap by the filter layer (same bound as
	// OpenAttachments).
	limits := syntax.DefaultLimits()
	limits.MaxStream = attachmentEntryReadCap + 1
	pdf, err := syntax.OpenWithContext(ctx, data, limits, opts.password)
	if err != nil {
		return nil, err
	}
	if notes := pdf.RepairNotes(); len(notes) > 0 {
		opts.diags.add("pdf.xref.recovered", SeverityWarning, 0, strings.Join(notes, "; "))
	}
	root := pdf.Root()
	if root == nil {
		return nil, fmt.Errorf("pdf: missing document catalog")
	}
	pagesDict, ok := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
	if !ok {
		return nil, fmt.Errorf("pdf: missing page tree")
	}
	pages := collectPages(pdf, pagesDict, 0)
	if len(pages) == 0 {
		return nil, fmt.Errorf("pdf: no pages")
	}
	// Page selection (WithPages): parse only selected pages (including skipping
	// their OCR inference); IR page numbers keep the original document page
	// numbers (RAG provenance convention). Outline and structure-tree /Pg page
	// indices are built from the original page order and must be captured before filtering.
	origPages := pages
	pageNums := make([]int, len(pages))
	for i := range pageNums {
		pageNums[i] = i + 1
	}
	if opts.pages != "" {
		sel, err := parsePageSpec(opts.pages)
		if err != nil {
			return nil, err
		}
		var filtered []*syntax.Dict
		pageNums = pageNums[:0]
		for i, pd := range origPages {
			if sel[i+1] {
				filtered = append(filtered, pd)
				pageNums = append(pageNums, i+1)
			}
		}
		if len(filtered) == 0 {
			return nil, fmt.Errorf("pdf: page selection %q matched no pages (document has %d)", opts.pages, len(origPages))
		}
		pages = filtered
	}
	// Tagged PDF structure tree (if any): structure heading marks let assembly
	// anchor levels, and the interpreter enables marked-content tracking (Glyphs carry SP/MCID).
	structData := pdf.StructTree()
	spOf, propsOf := structParentResolvers(pdf)
	// Structure-tree table filter: 1x1 single-cell and multi-column single-content
	// layout tables (e.g. LO/Word "empty spacer column + body column" layout blocks)
	// give no table benefit for RAG and fall back to text flow.
	var structTables []*syntax.StructTable
	if structData != nil {
		for _, tbl := range structData.Tables {
			if tableIsLayoutLike(tbl) {
				continue
			}
			structTables = append(structTables, tbl)
		}
	}
	// Content-item key set of structure-tree tables: matching lines are excluded from ruled-table detection and text flow.
	var tableMarks map[int64]bool
	if len(structTables) > 0 {
		tableMarks = map[int64]bool{}
		for _, tbl := range structTables {
			for _, row := range tbl.Rows {
				for _, cell := range row.Cells {
					for _, k := range cell.Marks {
						tableMarks[k] = true
					}
				}
			}
		}
	}
	// Structure-tree heading marks: lines carrying an H-role key stay out of
	// ruled/stream table input and in the text flow (mirroring the struct-table
	// row exclusion: heading node + table without its heading row), so
	// ApplyStructLevels can promote them instead of losing them to table
	// detection (arXiv/LO tagged corpus: contract-table headings were consumed
	// by ruled tables and never reached classification).
	var headingMarks map[int64]bool
	if structData != nil && len(structData.Headings) > 0 {
		headingMarks = make(map[int64]bool, len(structData.Headings))
		for k := range structData.Headings {
			headingMarks[k] = true
		}
	}
	return &pdfParseCtx{
		pdf:          pdf,
		opts:         opts,
		pages:        pages,
		origPages:    origPages,
		pageNums:     pageNums,
		structData:   structData,
		spOf:         spOf,
		propsOf:      propsOf,
		structTables: structTables,
		tableMarks:   tableMarks,
		headingMarks: headingMarks,
	}, nil
}

// pdfPageScratch is one page's interpretation output: everything projection
// and cross-page merging need for that page.
type pdfPageScratch struct {
	pageNum         int
	size            Page
	tables          []*assemble.Table
	ruleGeom        []*assemble.Table // ruled grids under structure-tree tables (geometry only)
	markGlyphs      map[int64][]interpret.Glyph
	annotTexts      []string
	ocrLines        []assemble.Line
	ocrClasses      []string
	ocrRegion       []int
	ocrLineOls      []int
	ocrTableSkip    []bool
	ocrFormulas     []ocrFormula
	ocrFormulaSkip  []bool
	pageIW, pageIH  int
	ocrTables       []*assemble.Table
	ocrCropNodes    []ocrPic
	digClasses      []string
	rest            []assemble.Line
	altGeom         map[int][4]float64
	mediaPlacements []mediaPlacement
}

// runPage interprets one page (pageNums[pi]) into pg. doc receives media side
// effects (crop-region media on the OCR path); Parse passes the whole-document
// IR and StreamPDF passes the page's own document.
func (p *pdfParseCtx) runPage(ctx context.Context, doc *Document, pi int, pg *pdfPageScratch) error {
	pdf, opts := p.pdf, p.opts
	pageDict := p.pages[pi]
	pageNum := p.pageNums[pi]
	pg.pageNum = pageNum
	if err := pdf.Context().Err(); err != nil {
		return err // G4: inter-page checkpoint; pathological documents abort on time
	}
	altHook := func() func(int, [4]float64) {
		if p.structData == nil || len(p.structData.AltItems) == 0 {
			return nil
		}
		return func(refNum int, bbox [4]float64) {
			if pg.altGeom == nil {
				pg.altGeom = map[int][4]float64{}
			}
			if _, dup := pg.altGeom[refNum]; !dup {
				pg.altGeom[refNum] = bbox
			}
		}
	}()
	mediaHook := func() func(int, [4]float64, interpret.ImagePlacementState) {
		if !opts.pdfMedia || opts.store == nil {
			return nil
		}
		return func(refNum int, bbox [4]float64, st interpret.ImagePlacementState) {
			pg.mediaPlacements = append(pg.mediaPlacements, mediaPlacement{refNum: refNum, bbox: bbox, alpha: st.Alpha, rotated: st.Rotated})
		}
	}()
	w, h := pageBox(pdf, pageDict)
	pg.size = Page{Width: w, Height: h}
	fonts := pageFonts(pdf, pageDict, opts)
	glyphs, paths, ts := pageGlyphs(pdf, pageDict, fonts, opts, pageNum, p.structData != nil, p.spOf, p.propsOf, altHook, mediaHook)
	// /ActualText replacement text is applied before annotation glyphs are merged (annotation glyphs carry no marks).
	if p.structData != nil && len(p.structData.ActualTexts) > 0 {
		applyActualText(glyphs, p.structData.ActualTexts)
	}
	var ag []interpret.Glyph
	pg.annotTexts, ag = pageAnnotations(pdf, pageDict, fonts, opts, pageNum)
	glyphs = append(glyphs, ag...)
	// OCR: scanned pages without a text layer (enabled when WithOCR is injected),
	// plus pages whose text-layer decode is broken at page scale (WithOCR
	// required either way): the OCR output replaces the page's native text for
	// that page only (Marker/Docling/MinerU whole-page replacement semantics).
	// A single full-page image takes the native pixel fast path (existing
	// behavior); multi-image/mixed text-image/Form-wrapped image/JBIG2/JPX/
	// rotated or cropped pages are first rasterized as a full page, then OCR'd.
	var routed bool
	var routeReason string
	hadText := len(glyphs) > 0
	if opts.ocr != nil && hadText {
		routed, routeReason = pageTextLayerBroken(glyphs, ts)
		if routed && ocrDebugEnabled {
			fmt.Printf("[dbg] page routing: %s text layer (page %d, stats %+v)\n", routeReason, pageNum, ts)
		}
	}
	if (len(glyphs) == 0 || routed) && opts.ocr != nil {
		iw, ih, rgb, ok, warns, stats := selectOCRPageImage(pdf, pageDict, opts, &w, &h, &pg.size)
		for k, n := range warns {
			opts.diags.addCount("pdf.render.degraded", SeverityWarning, pageNum, n, "rendering degradation: "+k)
		}
		if !hadText && !ok && stats != nil {
			// Textless page whose pixels cannot be acquired: distinguish blank from scan.
			if stats.Images == 0 && stats.PathPaints == 0 && stats.Annotations == 0 {
				opts.diags.add("pdf.page.blank", SeverityInfo, pageNum, "page draws no text, image or path content")
			} else if stats.Images > 0 {
				opts.diags.add("pdf.page.scan_no_ocr", SeverityWarning, pageNum, "image content could not be rasterized for OCR")
			}
		}
		// Routing requires real raster content (selectOCRPageImage): pages
		// whose pixels would come only from substitute-font rendering are
		// measured net-negative for recognition (corpus A/B, 3/3 worse than
		// their partial native text) and stay native.
		var ols []OCRLine
		if ok {
			var err error
			ols, err = opts.ocr.RecognizePage(ctx, iw, ih, rgb)
			if err != nil {
				return fmt.Errorf("pdf: OCR page %d: %w", pageNum, err)
			}
		}
		// Whole-page replacement is gated on the recognition actually
		// covering the page (the "cannot fire when unsure" principle of the
		// span fallback): OCR that covers under half of the page's native
		// text volume (a render missing the body content, or detection
		// failing on it) keeps the native assembly. Routed pages drop their
		// glyph/path facts only on replacement: downstream native assembly
		// (line grouping, tables, classification, digital layout) then
		// no-ops exactly as it does for glyphless pages.
		if routed && (!ok || !ocrReplacementViable(ols, glyphVisibleChars(glyphs))) {
			routed = false
			if !ok {
				opts.diags.add("pdf.page.ocr_reverted", SeverityWarning, pageNum,
					"routed page has no raster content; kept native text")
			} else {
				opts.diags.add("pdf.page.ocr_reverted", SeverityWarning, pageNum,
					fmt.Sprintf("OCR coverage below the replacement gate (native=%d produced=%d); kept native text",
						glyphVisibleChars(glyphs), ocrProducedChars(ols)))
			}
			if ocrDebugEnabled {
				fmt.Printf("[dbg] page routing: kept native text (page %d, native=%d produced=%d)\n", pageNum, glyphVisibleChars(glyphs), ocrProducedChars(ols))
			}
		} else if ok {
			if routed && ocrDebugEnabled {
				fmt.Printf("[dbg] page routing: replaced (page %d, native=%d produced=%d)\n", pageNum, glyphVisibleChars(glyphs), ocrProducedChars(ols))
			}
			if routed {
				glyphs, paths = nil, nil
				opts.diags.add("pdf.page.ocr_routed", SeverityInfo, pageNum,
					"broken text layer ("+routeReason+") replaced by whole-page OCR")
			} else if !hadText {
				opts.diags.add("pdf.page.ocr_scan", SeverityInfo, pageNum,
					"page has no text layer; content recognized by OCR")
			}
			// Layout model (WithLayout injected): region routing and reading order
			var regions []LayoutRegion
			if opts.layout != nil {
				var err error
				regions, err = opts.layout.RecognizeLayoutPage(ctx, iw, ih, rgb)
				if err != nil {
					return fmt.Errorf("pdf: layout page %d: %w", pageNum, err)
				}
				// Image/chart/seal regions crop out of the page pixels (same
				// opt-in as the digital image extraction).
				if opts.pdfMedia && opts.store != nil {
					pg.ocrCropNodes = cropRegionMedia(doc, ctx, opts.store, iw, ih, rgb, regions, w, h, pageNum)
				}
			}
			pg.pageIW, pg.pageIH = iw, ih
			pg.ocrLines, pg.ocrClasses, pg.ocrRegion, pg.ocrLineOls = ocrAssembleRegions(ols, regions, w, h, iw, ih, pageNum)
			// Layout table regions -> SLANet logical grid (optional owl.TableRecognizer interface)
			if tr, ok := opts.layout.(TableRecognizer); ok {
				sx0, sy0 := w/float64(iw), h/float64(ih)
				emitted := map[int]bool{}
				for ri, r := range regions {
					if r.Class != "table" || r.Box[2]-r.Box[0] < 80 || r.Box[3]-r.Box[1] < 80 {
						continue
					}
					if layoutDebugEnabled {
						fmt.Println("[dbg] table region triggered", r.Box, "ols", len(ols))
					}
					cells, err := tr.RecognizeTableRegion(iw, ih, rgb, r.Box, ols)
					if layoutDebugEnabled {
						fmt.Println("[dbg] table recognize cells", len(cells), "err", err)
					}
					if err != nil || len(cells) == 0 {
						opts.diags.addLoc("pdf.table.recognition_failed", SeverityWarning, pageNum,
							boxToPageRect(r.Box, sx0, sy0, h), fmt.Sprintf("layout table region produced no grid: %v", err))
						continue
					}
					rows, cols := 0, 0
					for _, c := range cells {
						if c.Row+c.RowSpan > rows {
							rows = c.Row + c.RowSpan
						}
						if c.Col+c.ColSpan > cols {
							cols = c.Col + c.ColSpan
						}
					}
					if rows == 0 || cols == 0 || rows > 200 || cols > 200 {
						continue
					}
					grid := make([][]assemble.TableCell, rows)
					for i := range grid {
						grid[i] = make([]assemble.TableCell, cols)
					}
					for _, c := range cells {
						grid[c.Row][c.Col] = assemble.TableCell{Text: c.Text, RowSpan: c.RowSpan, ColSpan: c.ColSpan}
					}
					bx := r.Box
					pg.ocrTables = append(pg.ocrTables, &assemble.Table{
						X0: float64(bx[0]) * sx0, X1: float64(bx[2]) * sx0,
						Y0: h - float64(bx[3])*sy0, Y1: h - float64(bx[1])*sy0,
						Cells: grid,
					})
					emitted[ri] = true
				}
				if len(emitted) > 0 {
					skip := make([]bool, len(pg.ocrLines))
					for li, ri := range pg.ocrRegion {
						if ri >= 0 && emitted[ri] {
							skip[li] = true
						} else if li < len(pg.ocrClasses) && pg.ocrClasses[li] == "table" {
							pg.ocrClasses[li] = "" // table region produced no table: line falls back to body
						}
					}
					pg.ocrTableSkip = skip
				}
			}
			// Layout formula regions -> formula recognition (optional owl.FormulaRecognizer interface):
			// LaTeX text generates LabelFormula nodes at the region bbox; lines in the region are dropped
			if _, ok := opts.formula.(FormulaRecognizer); ok && opts.formula != nil {
				fSkip := make([]bool, len(pg.ocrLines))
				anyF := false
				for ri, r := range regions {
					if layoutDebugEnabled {
						fmt.Println("[dbg] formula candidate", r.Class, r.Score, r.Box)
					}
					if r.Class != "display_formula" || r.Score < 0.4 {
						continue
					}
					bw, bh := r.Box[2]-r.Box[0], r.Box[3]-r.Box[1]
					if bw < 24 || bh < 12 {
						continue
					}
					latex, err := opts.formula.RecognizeFormulaRegion(iw, ih, rgb, r.Box)
					if layoutDebugEnabled {
						latexShort := latex
						if len(latexShort) > 60 {
							latexShort = latexShort[:60] + ".."
						}
						fmt.Println("[dbg] formula recognize", err, len(latex), latexShort)
					}
					if err != nil || latex == "" {
						// recognition failed: region lines stay as body fallback
						opts.diags.addLoc("pdf.formula.recognition_failed", SeverityWarning, pageNum,
							boxToPageRect(r.Box, w/float64(iw), h/float64(ih), h), fmt.Sprintf("display formula region not recognized: %v", err))
						continue
					}
					// Compatibility guard: the formula model hallucinates LaTeX unrelated to the
					// image on too-small/truncated crops (observed "BC" -> "\frac{12}{5}=...");
					// keeping the original OCR text is safer (a second region recognition serves as reference).
					if tr, ok := opts.ocr.(TextRegionRecognizer); ok {
						if ftext, terr := tr.RecognizeTextRegion(iw, ih, rgb, r.Box); terr == nil && ftext != "" {
							if !formulaConsistent(ftext, latex) {
								if layoutDebugEnabled {
									fmt.Println("[dbg] formula rejected visual:", ftext, "| recognized:", latex)
								}
								opts.diags.addLoc("pdf.formula.recognition_failed", SeverityWarning, pageNum,
									boxToPageRect(r.Box, w/float64(iw), h/float64(ih), h), "formula rejected by visual consistency guard; region text stays in the body flow")
								continue
							}
						}
					}
					pg.ocrFormulas = append(pg.ocrFormulas, ocrFormula{box: r.Box, latex: latex})
					anyF = true
					// Line removal applies only to this region: previously it scanned all regions
					// by class, so any successful formula recognition dropped lines of every
					// display_formula region, contradicting "recognition failed: region lines stay as body fallback" above.
					for li, rIdx := range pg.ocrRegion {
						if rIdx == ri {
							fSkip[li] = true
						}
					}
				}
				if anyF {
					pg.ocrFormulaSkip = fSkip
				}
				// Layout inline_formula regions -> inline formulas: formula LaTeX is written
				// back into the line text for the characters of that region ("$LaTeX$", same
				// form as ground truth/evaluation contract). Requires a second region
				// recognition capability (TextRegionRecognizer) to locate the character span.
				if tr, ok := opts.ocr.(TextRegionRecognizer); ok {
					n := ocrInlineFormula(inlineFormulaCtx{
						ols: ols, olsIdx: pg.ocrLineOls, lines: pg.ocrLines,
						regions: regions, w: iw, h: ih, rgb: rgb,
						formula: opts.formula, text: tr,
					})
					if layoutDebugEnabled && n > 0 {
						fmt.Println("[dbg] inline formula rewritten lines", n)
					}
				}
			}
		}
	}
	// Textless page without OCR: distinguish a blank page from a scan that
	// needs OCR (analyze-only page walk; no bitmap produced).
	if len(glyphs) == 0 && opts.ocr == nil {
		if stats, aerr := raster.AnalyzePage(pdf, pageDict); aerr == nil && stats != nil {
			if stats.Images == 0 && stats.PathPaints == 0 && stats.Annotations == 0 {
				opts.diags.add("pdf.page.blank", SeverityInfo, pageNum, "page draws no text, image or path content")
			} else if stats.Images > 0 {
				opts.diags.add("pdf.page.scan_no_ocr", SeverityWarning, pageNum, "page has no text layer and image content; enable OCR to extract it")
			}
		}
	}
	// Routed pages reach here with nil glyph facts (OCR input secured);
	// native assembly then no-ops exactly as it does for glyphless pages.
	lines := assemble.GroupLinesOrdered(glyphs, pageNum, w, h)
	// Selective OCR fallback (WithOCR injected): lines whose text-layer
	// Unicode mapping is unreliable per decode-layer evidence are
	// re-recognized from the rendered page, one crop per line; every gate
	// keeps the original text on doubt (see applySelectiveOCRFallback).
	if opts.ocr != nil && len(lines) > 0 {
		lines = applySelectiveOCRFallback(pdf, pageDict, opts, pageNum, lines, w, h)
	}
	// Structure-tree table lines are claimed first (>= half coverage): excluded from ruled-table detection and text flow.
	var unclaimed []assemble.Line
	structLines := false
	if p.tableMarks != nil {
		for _, ln := range lines {
			total, claimed := 0, 0
			for k, n := range ln.Marks {
				total += n
				if p.tableMarks[k] {
					claimed += n
				}
			}
			if total > 0 && claimed*2 >= total {
				structLines = true
				continue
			}
			unclaimed = append(unclaimed, ln)
		}
	} else {
		unclaimed = lines
	}
	detect := unclaimed
	var detectIdx []int
	if p.headingMarks != nil {
		detect = make([]assemble.Line, 0, len(unclaimed))
		detectIdx = make([]int, 0, len(unclaimed))
		for i, ln := range unclaimed {
			if lineHasHeadingMark(ln, p.headingMarks) {
				continue
			}
			detectIdx = append(detectIdx, i)
			detect = append(detect, ln)
		}
	}
	var consumed map[int]bool
	pg.tables, consumed = assemble.DetectTables(paths, glyphs, detect, w, h)
	if structLines {
		// The structure-tree pass claimed this table's lines, so ruled detection
		// above saw none inside its cells. Run a geometry-only pass with all
		// lines to recover the rule grid for the same table (projection uses the
		// structure semantics; this supplies the real bbox and column grid).
		pg.ruleGeom, _ = assemble.DetectTables(paths, glyphs, lines, w, h)
	}
	if detectIdx != nil {
		mapped := make(map[int]bool, len(unclaimed))
		for i, c := range consumed {
			mapped[detectIdx[i]] = c
		}
		consumed = mapped
	}
	// Borderless tables (stream alignment): run column-alignment detection on lines
	// not consumed by ruled tables (conservative guards in assemble/tables_stream.go;
	// semantic changes are batched).
	{
		var remaining []assemble.Line
		remIdx := map[int]int{}
		for i, ln := range unclaimed {
			if consumed[i] {
				continue
			}
			remIdx[len(remaining)] = i
			remaining = append(remaining, ln)
		}
		if streamTables, streamConsumed := assemble.DetectStreamTables(remaining, glyphs, w, h); len(streamTables) > 0 {
			for i, c := range streamConsumed {
				if c {
					consumed[remIdx[i]] = true
				}
			}
			pg.tables = append(pg.tables, streamTables...)
		}
	}
	// OCR layout table region blocks do not go into pageTables: scanned pages have
	// no vector paths, so DetectTables is always empty; table blocks and text lines
	// interleave by top edge in the OCR projection section (previously they sat
	// after all body text, breaking reading order).
	// Lines consumed by tables do not participate in later classification.
	for i, ln := range unclaimed {
		if !consumed[i] {
			pg.rest = append(pg.rest, ln)
		}
	}
	// Digital-page layout (WithLayout injected): route the page's text lines
	// through the layout model (page render + region routing + reading-order
	// reorder); scanned pages above already ran their own layout pass. On
	// cancellation applyDigitalLayout returns early and the check below
	// aborts before the truncated lines are used.
	if opts.layout != nil && len(pg.rest) > 0 && len(glyphs) > 0 {
		pg.rest, pg.digClasses = applyDigitalLayout(ctx, pdf, pageDict, opts, pg.rest, w, h)
		if err := ctxErr(ctx); err != nil {
			return err
		}
	}
	// Per-page marked glyph index: structure-tree table row page attribution relies on it (cross-page continued tables).
	if p.structTables != nil {
		pg.markGlyphs = markGlyphIndex(glyphs)
	}
	return nil
}

// pdfAltNode is one Tagged PDF /Alt text item attributed to a page.
type pdfAltNode struct {
	text string
	bbox *Rect // top-origin coordinates; nil means no geometry
}

// projectPDFPageOCR projects one page's annotation notes and OCR-path content
// (layout formula regions, layout table regions, OCR lines and cropped region
// pictures) into proj.doc. Parse calls it for every page before the classified
// pass (preserving whole-document phase order); StreamPDF calls it per page.
func projectPDFPageOCR(proj *pdfProjector, pageNum int, size Page, pg *pdfPageScratch) {
	proj.pageNum = pageNum
	proj.curPage = size
	proj.lineNum = 0
	for _, text := range pg.annotTexts {
		proj.annotation(text, pageNum)
	}
	// OCR-path blocks (layout formula regions, layout table regions) interleave
	// with text lines by top edge: previously formulas preceded all page body
	// and tables followed all body text, breaking reading order.
	blocks := ocrPageBlocks(pg.ocrFormulas, pg.ocrTables, pg.ocrCropNodes, size.Height, pg.pageIH, false)
	bi := 0
	for li, ln := range pg.ocrLines {
		if li < len(pg.ocrTableSkip) && pg.ocrTableSkip[li] {
			continue // already projected as a table block
		}
		if li < len(pg.ocrFormulaSkip) && pg.ocrFormulaSkip[li] {
			continue // already projected as a formula block
		}
		// Project blocks above the current line's top edge (Y-down page coordinates) first
		lineTop := 0.0
		if size.Height > 0 {
			lineTop = size.Height - ln.Y - ln.Size*0.8
		}
		for bi < len(blocks) && blocks[bi].top <= lineTop {
			proj.ocrBlock(blocks[bi], pg.pageIW, pg.pageIH)
			bi++
		}
		proj.lineNum++
		cls := ""
		if li < len(pg.ocrClasses) {
			cls = pg.ocrClasses[li]
		}
		proj.ocrLine(ln, cls)
	}
	for ; bi < len(blocks); bi++ {
		proj.ocrBlock(blocks[bi], pg.pageIW, pg.pageIH)
	}
}

// projectPDFPageClassified projects one page's classified digital lines
// interleaved with ruled/stream tables, structure-tree tables, Alt text and
// pictures in reading order.
func projectPDFPageClassified(proj *pdfProjector, pageNum int, size Page, pg *pdfPageScratch, classified []assemble.ClassifiedLine, structTables []structTableOut, altNodes []pdfAltNode, mediaNodes []mediaNode) {
	proj.pageNum = pageNum
	proj.curPage = size
	proj.lineNum = 0
	proj.resetList() // list container breaks at page boundaries
	// Reading order across a page's tables: ruled tables arrive sorted
	// top-down from DetectTables, but borderless stream tables are appended
	// afterwards; restore the top-down order for interleaving.
	tb := pg.tables
	sort.SliceStable(tb, func(i, j int) bool { return tb[i].Y1 > tb[j].Y1 })
	// Structure-tree tables, ruled tables and Alt images insert in reading
	// order: project them when the current line's top edge passes theirs
	// (observed on bug2014080: caption text above a table was moved after
	// it, edit-distance similarity 68% -> 17%). Top edges use the same
	// flipped page coordinates.
	sti, ai, mi, ti := 0, 0, 0, 0
	for _, cl := range classified {
		lineTop := 0.0
		if size.Height > 0 {
			lineTop = size.Height - cl.Y - cl.Size*0.8
		}
		for ti < len(tb) && size.Height-tb[ti].Y1 <= lineTop {
			proj.table(tb[ti], mediaNodes)
			ti++
		}
		for sti < len(structTables) && structTables[sti].bbox.Y0 <= lineTop {
			proj.dataTable(structTables[sti])
			sti++
		}
		for ai < len(altNodes) && altNodes[ai].bbox != nil && altNodes[ai].bbox.Y0 <= lineTop {
			proj.altText(altNodes[ai].text, pageNum, altNodes[ai].bbox)
			ai++
		}
		for mi < len(mediaNodes) && mediaNodes[mi].bbox.Y0 <= lineTop {
			proj.picture(mediaNodes[mi])
			mi++
		}
		proj.lineNum++
		switch {
		case cl.Kind == assemble.KindHeader:
			proj.furniture(cl.Text, "header", cl.Line)
		case cl.Kind == assemble.KindFooter:
			proj.furniture(cl.Text, "footer", cl.Line)
		case cl.Kind == assemble.KindTitle:
			proj.heading(cl)
		case cl.List:
			proj.listItem(cl)
		default:
			proj.body(cl.ListText, cl.Line)
		}
	}
	for ; ti < len(tb); ti++ {
		proj.table(tb[ti], mediaNodes) // tables whose top edge is below the last line
	}
	for ; sti < len(structTables); sti++ {
		proj.dataTable(structTables[sti])
	}
	// Picture node tail fallback (images whose top edge is below the last line).
	for ; mi < len(mediaNodes); mi++ {
		proj.picture(mediaNodes[mi])
	}
	// Geometry-less Alt page-end fallback (those with geometry were inserted in reading order).
	for ; ai < len(altNodes); ai++ {
		if altNodes[ai].bbox == nil {
			proj.altText(altNodes[ai].text, pageNum, nil)
		}
	}
}
