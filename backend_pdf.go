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
	"github.com/3th1nk/owl/internal/pdf/raster"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// parsePDF projects the PDF text layer into IR: expands the page tree into
// page facts, interprets content streams into glyph facts grouped into lines,
// orders reading by column, then runs structural assembly to distinguish
// header/footer, heading levels, lists, and ruled tables. With an OCR engine
// injected, scanned pages without a text layer are recognized separately and
// fed into layout/table/formula assembly.
func parsePDF(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	pdf, err := syntax.OpenWithContext(ctx, data, syntax.DefaultLimits(), opts.password)
	if err != nil {
		return err
	}
	if notes := pdf.RepairNotes(); len(notes) > 0 {
		opts.diags.add("pdf.xref.recovered", SeverityWarning, 0, strings.Join(notes, "; "))
	}
	root := pdf.Root()
	if root == nil {
		return fmt.Errorf("pdf: missing document catalog")
	}
	pagesDict, ok := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
	if !ok {
		return fmt.Errorf("pdf: missing page tree")
	}
	pages := collectPages(pdf, pagesDict, 0)
	if len(pages) == 0 {
		return fmt.Errorf("pdf: no pages")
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
			return err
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
			return fmt.Errorf("pdf: page selection %q matched no pages (document has %d)", opts.pages, len(origPages))
		}
		pages = filtered
	}
	// Tagged PDF structure tree (if any): structure heading marks let assembly
	// anchor levels, and the interpreter enables marked-content tracking (Glyphs carry SP/MCID).
	structData := pdf.StructTree()
	spOf, propsOf := structParentResolvers(pdf)
	// /Alt geometry collection: image placements (object number -> bbox) accumulated per page.
	pageAltGeom := make([]map[int][4]float64, len(pages))
	altHook := func(pi int) func(int, [4]float64) {
		if structData == nil || len(structData.AltItems) == 0 {
			return nil
		}
		placements := map[int][4]float64{}
		pageAltGeom[pi] = placements
		return func(refNum int, bbox [4]float64) {
			if _, dup := placements[refNum]; !dup {
				placements[refNum] = bbox
			}
		}
	}
	// PDF embedded image extraction (enabled with WithPDFMedia + ResourceStore):
	// image Do placements (object number -> bbox + watermark signals) are
	// collected per page; the second pass extracts and stores them and emits
	// picture nodes in reading order. Every placement is kept here: repeated
	// photos/signatures pasted into several table cells need their
	// per-placement anchors, and the watermark collapse is extractPageMedia's
	// job (transparency, rotation repetition, degenerate-stream guard).
	pageMediaPlacements := make([][]mediaPlacement, len(pages))
	mediaHook := func(pi int) func(int, [4]float64, interpret.ImagePlacementState) {
		if !opts.pdfMedia || opts.store == nil {
			return nil
		}
		return func(refNum int, bbox [4]float64, st interpret.ImagePlacementState) {
			pageMediaPlacements[pi] = append(pageMediaPlacements[pi], mediaPlacement{refNum: refNum, bbox: bbox, alpha: st.Alpha, rotated: st.Rotated})
		}
	}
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

	// First pass: interpret content streams page by page, group line facts, and detect ruled tables.
	var allLines [][]assemble.Line
	pageSizes := make([]Page, len(pages))
	pageTables := make([][]*assemble.Table, len(pages))
	pageStructTables := make([][]structTableOut, len(pages))
	pageMarkGlyphs := make([]map[int64][]interpret.Glyph, len(pages))

	consumed := make([]map[int]bool, len(pages))
	annotTexts := make([][]string, len(pages))
	ocrLines := make([][]assemble.Line, len(pages))
	ocrClasses := make([][]string, len(pages))
	ocrRegion := make([][]int, len(pages))
	ocrLineOls := make([][]int, len(pages))         // original OCR line index for each assembled line
	ocrTableSkip := make([][]bool, len(pages))      // lines emitted by layout table regions: excluded from text flow
	ocrFormulas := make([][]ocrFormula, len(pages)) // layout formula region recognition results
	ocrFormulaSkip := make([][]bool, len(pages))    // lines inside formula regions: excluded from text flow
	pageIW := make([]int, len(pages))               // full-page image size of OCR pages (for formula region scaling)
	pageIH := make([]int, len(pages))
	ocrTables := make([][]*assemble.Table, len(pages))
	ocrCropNodes := make([][]ocrPic, len(pages)) // cropped image/chart/seal regions (WithPDFMedia)
	digClasses := make([][]string, len(pages))   // digital-page layout region classes (WithLayout injected)
	pageTextStats := make([]interpret.TextStats, len(pages))
	var ag []interpret.Glyph
	for pi, pageDict := range pages {
		if err := pdf.Context().Err(); err != nil {
			return err // G4: inter-page checkpoint; pathological documents abort on time
		}
		w, h := pageBox(pdf, pageDict)
		pageSizes[pi] = Page{Width: w, Height: h}
		fonts := pageFonts(pdf, pageDict, opts)
		glyphs, paths, ts := pageGlyphs(pdf, pageDict, fonts, opts, pageNums[pi], structData != nil, spOf, propsOf, altHook(pi), mediaHook(pi))
		pageTextStats[pi] = ts
		// /ActualText replacement text is applied before annotation glyphs are merged (annotation glyphs carry no marks).
		if structData != nil && len(structData.ActualTexts) > 0 {
			applyActualText(glyphs, structData.ActualTexts)
		}
		annotTexts[pi], ag = pageAnnotations(pdf, pageDict, fonts, opts, pageNums[pi])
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
			routed, routeReason = pageTextLayerBroken(glyphs, pageTextStats[pi])
			if routed && ocrDebugEnabled {
				fmt.Printf("[dbg] page routing: %s text layer (page %d, stats %+v)\n", routeReason, pageNums[pi], pageTextStats[pi])
			}
		}
		if (len(glyphs) == 0 || routed) && opts.ocr != nil {
			iw, ih, rgb, ok, warns, stats := selectOCRPageImage(pdf, pageDict, opts, &w, &h, &pageSizes[pi])
			for k, n := range warns {
				opts.diags.addCount("pdf.render.degraded", SeverityWarning, pageNums[pi], n, "rendering degradation: "+k)
			}
			if !hadText && !ok && stats != nil {
				// Textless page whose pixels cannot be acquired: distinguish blank from scan.
				if stats.Images == 0 && stats.PathPaints == 0 && stats.Annotations == 0 {
					opts.diags.add("pdf.page.blank", SeverityInfo, pageNums[pi], "page draws no text, image or path content")
				} else if stats.Images > 0 {
					opts.diags.add("pdf.page.scan_no_ocr", SeverityWarning, pageNums[pi], "image content could not be rasterized for OCR")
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
					return fmt.Errorf("pdf: OCR page %d: %w", pageNums[pi], err)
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
					opts.diags.add("pdf.page.ocr_reverted", SeverityWarning, pageNums[pi],
						"routed page has no raster content; kept native text")
				} else {
					opts.diags.add("pdf.page.ocr_reverted", SeverityWarning, pageNums[pi],
						fmt.Sprintf("OCR coverage below the replacement gate (native=%d produced=%d); kept native text",
							glyphVisibleChars(glyphs), ocrProducedChars(ols)))
				}
				if ocrDebugEnabled {
					fmt.Printf("[dbg] page routing: kept native text (page %d, native=%d produced=%d)\n", pageNums[pi], glyphVisibleChars(glyphs), ocrProducedChars(ols))
				}
			} else if ok {
				if routed && ocrDebugEnabled {
					fmt.Printf("[dbg] page routing: replaced (page %d, native=%d produced=%d)\n", pageNums[pi], glyphVisibleChars(glyphs), ocrProducedChars(ols))
				}
				if routed {
					glyphs, paths = nil, nil
					opts.diags.add("pdf.page.ocr_routed", SeverityInfo, pageNums[pi],
						"broken text layer ("+routeReason+") replaced by whole-page OCR")
				} else if !hadText {
					opts.diags.add("pdf.page.ocr_scan", SeverityInfo, pageNums[pi],
						"page has no text layer; content recognized by OCR")
				}
				// Layout model (WithLayout injected): region routing and reading order
				var regions []LayoutRegion
				if opts.layout != nil {
					regions, err = opts.layout.RecognizeLayoutPage(ctx, iw, ih, rgb)
					if err != nil {
						return fmt.Errorf("pdf: layout page %d: %w", pageNums[pi], err)
					}
					// Image/chart/seal regions crop out of the page pixels (same
					// opt-in as the digital image extraction).
					if opts.pdfMedia && opts.store != nil {
						ocrCropNodes[pi] = cropRegionMedia(doc, ctx, opts.store, iw, ih, rgb, regions, w, h, pageNums[pi])
					}
				}
				pageIW[pi], pageIH[pi] = iw, ih
				ocrLines[pi], ocrClasses[pi], ocrRegion[pi], ocrLineOls[pi] = ocrAssembleRegions(ols, regions, w, h, iw, ih, pageNums[pi])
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
							opts.diags.addLoc("pdf.table.recognition_failed", SeverityWarning, pageNums[pi],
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
						ocrTables[pi] = append(ocrTables[pi], &assemble.Table{
							X0: float64(bx[0]) * sx0, X1: float64(bx[2]) * sx0,
							Y0: h - float64(bx[3])*sy0, Y1: h - float64(bx[1])*sy0,
							Cells: grid,
						})
						emitted[ri] = true
					}
					if len(emitted) > 0 {
						skip := make([]bool, len(ocrLines[pi]))
						for li, ri := range ocrRegion[pi] {
							if ri >= 0 && emitted[ri] {
								skip[li] = true
							} else if li < len(ocrClasses[pi]) && ocrClasses[pi][li] == "table" {
								ocrClasses[pi][li] = "" // table region produced no table: line falls back to body
							}
						}
						ocrTableSkip[pi] = skip
					}
				}
				// Layout formula regions -> formula recognition (optional owl.FormulaRecognizer interface):
				// LaTeX text generates LabelFormula nodes at the region bbox; lines in the region are dropped
				if _, ok := opts.formula.(FormulaRecognizer); ok && opts.formula != nil {
					fSkip := make([]bool, len(ocrLines[pi]))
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
							opts.diags.addLoc("pdf.formula.recognition_failed", SeverityWarning, pageNums[pi],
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
									opts.diags.addLoc("pdf.formula.recognition_failed", SeverityWarning, pageNums[pi],
										boxToPageRect(r.Box, w/float64(iw), h/float64(ih), h), "formula rejected by visual consistency guard; region text stays in the body flow")
									continue
								}
							}
						}
						ocrFormulas[pi] = append(ocrFormulas[pi], ocrFormula{box: r.Box, latex: latex})
						anyF = true
						// Line removal applies only to this region: previously it scanned all regions
						// by class, so any successful formula recognition dropped lines of every
						// display_formula region, contradicting "recognition failed: region lines stay as body fallback" above.
						for li, rIdx := range ocrRegion[pi] {
							if rIdx == ri {
								fSkip[li] = true
							}
						}
					}
					if anyF {
						ocrFormulaSkip[pi] = fSkip
					}
					// Layout inline_formula regions -> inline formulas: formula LaTeX is written
					// back into the line text for the characters of that region ("$LaTeX$", same
					// form as ground truth/evaluation contract). Requires a second region
					// recognition capability (TextRegionRecognizer) to locate the character span.
					if tr, ok := opts.ocr.(TextRegionRecognizer); ok {
						n := ocrInlineFormula(inlineFormulaCtx{
							ols: ols, olsIdx: ocrLineOls[pi], lines: ocrLines[pi],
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
					opts.diags.add("pdf.page.blank", SeverityInfo, pageNums[pi], "page draws no text, image or path content")
				} else if stats.Images > 0 {
					opts.diags.add("pdf.page.scan_no_ocr", SeverityWarning, pageNums[pi], "page has no text layer and image content; enable OCR to extract it")
				}
			}
		}
		// Routed pages reach here with nil glyph facts (OCR input secured);
		// native assembly then no-ops exactly as it does for glyphless pages.
		lines := assemble.GroupLinesOrdered(glyphs, pageNums[pi], w, h)
		// Selective OCR fallback (WithOCR injected): lines whose text-layer
		// Unicode mapping is unreliable per decode-layer evidence are
		// re-recognized from the rendered page, one crop per line; every gate
		// keeps the original text on doubt (see applySelectiveOCRFallback).
		if opts.ocr != nil && len(lines) > 0 {
			lines = applySelectiveOCRFallback(pdf, pageDict, opts, pageNums[pi], lines, w, h)
		}
		// Structure-tree table lines are claimed first (>= half coverage): excluded from ruled-table detection and text flow.
		var unclaimed []assemble.Line
		if tableMarks != nil {
			for _, ln := range lines {
				total, claimed := 0, 0
				for k, n := range ln.Marks {
					total += n
					if tableMarks[k] {
						claimed += n
					}
				}
				if total > 0 && claimed*2 >= total {
					continue
				}
				unclaimed = append(unclaimed, ln)
			}
		} else {
			unclaimed = lines
		}
		detect := unclaimed
		var detectIdx []int
		if headingMarks != nil {
			detect = make([]assemble.Line, 0, len(unclaimed))
			detectIdx = make([]int, 0, len(unclaimed))
			for i, ln := range unclaimed {
				if lineHasHeadingMark(ln, headingMarks) {
					continue
				}
				detectIdx = append(detectIdx, i)
				detect = append(detect, ln)
			}
		}
		pageTables[pi], consumed[pi] = assemble.DetectTables(paths, glyphs, detect, w, h)
		if detectIdx != nil {
			mapped := make(map[int]bool, len(unclaimed))
			for i, c := range consumed[pi] {
				mapped[detectIdx[i]] = c
			}
			consumed[pi] = mapped
		}
		// Borderless tables (stream alignment): run column-alignment detection on lines
		// not consumed by ruled tables (conservative guards in assemble/tables_stream.go;
		// semantic changes are batched).
		{
			var remaining []assemble.Line
			remIdx := map[int]int{}
			for i, ln := range unclaimed {
				if consumed[pi][i] {
					continue
				}
				remIdx[len(remaining)] = i
				remaining = append(remaining, ln)
			}
			if streamTables, streamConsumed := assemble.DetectStreamTables(remaining, glyphs, w, h); len(streamTables) > 0 {
				for i, c := range streamConsumed {
					if c {
						consumed[pi][remIdx[i]] = true
					}
				}
				pageTables[pi] = append(pageTables[pi], streamTables...)
			}
		}
		// OCR layout table region blocks do not go into pageTables: scanned pages have
		// no vector paths, so DetectTables is always empty; table blocks and text lines
		// interleave by top edge in the OCR projection section (previously they sat
		// after all body text, breaking reading order).
		// Lines consumed by tables do not participate in later classification.
		var rest []assemble.Line
		for i, ln := range unclaimed {
			if !consumed[pi][i] {
				rest = append(rest, ln)
			}
		}
		// Digital-page layout (WithLayout injected): route the page's text lines
		// through the layout model (page render + region routing + reading-order
		// reorder); scanned pages above already ran their own layout pass. On
		// cancellation applyDigitalLayout returns early and the check below
		// aborts before the truncated lines are used.
		if opts.layout != nil && len(rest) > 0 && len(glyphs) > 0 {
			rest, digClasses[pi] = applyDigitalLayout(ctx, pdf, pageDict, opts, rest, w, h)
			if err := ctxErr(ctx); err != nil {
				return err
			}
		}
		allLines = append(allLines, rest)
		// Per-page marked glyph index: structure-tree table row page attribution relies on it (cross-page continued tables).
		if structTables != nil {
			pageMarkGlyphs[pi] = markGlyphIndex(glyphs)
		}
	}
	doc.Pages = pageSizes
	// Structure-tree tables: rows belong to the page of their glyphs; contiguous
	// same-page row runs form separate segments (cross-page continued tables are
	// split and emitted per segment), and reading-order insertion runs per segment.
	if structTables != nil {
		pageStructTables = buildStructTablesAll(pageMarkGlyphs, structTables, pageSizes)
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
	type altNode struct {
		text string
		bbox *Rect // top-origin coordinates; nil means no geometry
	}
	pageAltNodes := make([][]altNode, len(pages))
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
			an := altNode{text: it.Text}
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
	proj := &pdfProjector{doc: doc, sizes: pageSizes, dbg: opts.debug}
	for pi := range pages {
		for _, text := range annotTexts[pi] {
			proj.annotation(text, pageNums[pi])
		}
		proj.pageNum = pageNums[pi]
		proj.curPage = pageSizes[pi]
		proj.lineNum = 0
		// OCR-path blocks (layout formula regions, layout table regions) interleave
		// with text lines by top edge: previously formulas preceded all page body
		// and tables followed all body text, breaking reading order.
		blocks := ocrPageBlocks(ocrFormulas[pi], ocrTables[pi], ocrCropNodes[pi], pageSizes[pi].Height, pageIH[pi], false)
		bi := 0
		for li, ln := range ocrLines[pi] {
			if li < len(ocrTableSkip[pi]) && ocrTableSkip[pi][li] {
				continue // already projected as a table block
			}
			if li < len(ocrFormulaSkip[pi]) && ocrFormulaSkip[pi][li] {
				continue // already projected as a formula block
			}
			// Project blocks above the current line's top edge (Y-down page coordinates) first
			lineTop := 0.0
			if page := proj.sizes[pi]; page.Height > 0 {
				lineTop = page.Height - ln.Y - ln.Size*0.8
			}
			for bi < len(blocks) && blocks[bi].top <= lineTop {
				proj.ocrBlock(blocks[bi], pageIW[pi], pageIH[pi])
				bi++
			}
			proj.lineNum++
			cls := ""
			if li < len(ocrClasses[pi]) {
				cls = ocrClasses[pi][li]
			}
			proj.ocrLine(ln, cls)
		}
		for ; bi < len(blocks); bi++ {
			proj.ocrBlock(blocks[bi], pageIW[pi], pageIH[pi])
		}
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
		proj.pageNum = pageNums[pi]
		proj.curPage = pageSizes[pi]
		proj.lineNum = 0
		proj.list = 0 // list container breaks at page boundaries
		// Reading order across a page's tables: ruled tables arrive sorted
		// top-down from DetectTables, but borderless stream tables are appended
		// afterwards; restore the top-down order for interleaving.
		tb := pageTables[pi]
		sort.SliceStable(tb, func(i, j int) bool { return tb[i].Y1 > tb[j].Y1 })
		// Structure-tree tables, ruled tables and Alt images insert in reading
		// order: project them when the current line's top edge passes theirs
		// (observed on bug2014080: caption text above a table was moved after
		// it, edit-distance similarity 68% -> 17%). Top edges use the same
		// flipped page coordinates.
		sti, ai, mi, ti := 0, 0, 0, 0
		for _, cl := range lines {
			lineTop := 0.0
			if page := proj.sizes[pi]; page.Height > 0 {
				lineTop = page.Height - cl.Y - cl.Size*0.8
			}
			for ti < len(tb) && proj.sizes[pi].Height-tb[ti].Y1 <= lineTop {
				proj.table(tb[ti], pageMediaNodes[pi])
				ti++
			}
			for sti < len(pageStructTables[pi]) && pageStructTables[pi][sti].bbox.Y0 <= lineTop {
				proj.dataTable(pageStructTables[pi][sti].td, pageStructTables[pi][sti].bbox, pageStructTables[pi][sti].owner)
				sti++
			}
			alts := pageAltNodes[pi]
			for ai < len(alts) && alts[ai].bbox != nil && alts[ai].bbox.Y0 <= lineTop {
				proj.altText(alts[ai].text, pageNums[pi], alts[ai].bbox)
				ai++
			}
			for mi < len(pageMediaNodes[pi]) && pageMediaNodes[pi][mi].bbox.Y0 <= lineTop {
				proj.picture(pageMediaNodes[pi][mi])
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
			proj.table(tb[ti], pageMediaNodes[pi]) // tables whose top edge is below the last line
		}
		for sti < len(pageStructTables[pi]) {
			proj.dataTable(pageStructTables[pi][sti].td, pageStructTables[pi][sti].bbox, pageStructTables[pi][sti].owner)
			sti++
		}
		// Picture node tail fallback (images whose top edge is below the last line).
		for mi < len(pageMediaNodes[pi]) {
			proj.picture(pageMediaNodes[pi][mi])
			mi++
		}
		// Geometry-less Alt page-end fallback (those with geometry were inserted in reading order).
		for ai < len(pageAltNodes[pi]) {
			if an := pageAltNodes[pi][ai]; an.bbox == nil {
				proj.altText(an.text, pageNums[pi], nil)
			}
			ai++
		}
	}
	// Cross-page merging: paragraphs continuing onto the next page and tables
	// continued across a break join into single nodes (conservative guards;
	// runs before caption association so captions bind to merged tables).
	mergeCrossPage(doc)
	// Figure/table caption association: picture captions (when WithPDFMedia
	// produced picture nodes) and table titles (always on; metadata only, body flow unchanged).
	associateCaptions(doc)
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

// pdfProjector holds the second-pass projection context.
type pdfProjector struct {
	doc     *Document
	sizes   []Page
	pageNum int  // IR page number (original page number under WithPages, no renumbering)
	curPage Page // current page size (for Y flips in prov/table; decoupled from sizes index under page selection)
	lineNum int
	list    NodeID // current contiguous list container, 0 means none
	// listOrdered mirrors the container's ordered flag for the run-split rule.
	listOrdered bool
	dbg         *debugTrace // optional layout-geometry trace (nil = no collection)
}

// prov builds line provenance: page number, flipped line rect, and line number.
func (p *pdfProjector) prov(ln assemble.Line) []Provenance {
	page := p.curPage
	return []Provenance{{
		Page: p.pageNum,
		BBox: &Rect{
			X0: ln.X0,
			Y0: page.Height - ln.Y - ln.Size*0.3,
			X1: ln.X1,
			Y1: page.Height - ln.Y + ln.Size*0.8,
		},
		Locators: []Locator{{Kind: LocatorLine, Value: strconv.Itoa(p.lineNum)}},
	}}
}

// furniture projects a header/footer line into the furniture layer.
func (p *pdfProjector) furniture(text, part string, ln assemble.Line) {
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
	p.list, p.listOrdered = 0, false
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

// listItem projects a list item: consecutive items share one container, broken
// at page boundaries and when the ordered flag changes (a numbered run and a
// bullet run are distinct lists).
func (p *pdfProjector) listItem(cl assemble.ClassifiedLine) {
	if p.list == 0 || p.listOrdered != cl.ListOrdered {
		id := p.doc.NewNode()
		g := p.doc.Node(id)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupList}
		g.Attrs = Attrs{"pdf.ordered": cl.ListOrdered, "md.ordered": cl.ListOrdered}
		p.doc.AddChild(p.doc.Root, id)
		p.list = id
		p.listOrdered = cl.ListOrdered
	}
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelListItem
	n.Text = cl.ListText
	if cl.ListLevel > 0 {
		n.Attrs = Attrs{"pdf.level": cl.ListLevel}
	}
	n.Prov = p.prov(cl.Line)
	p.doc.AddChild(p.list, id)
}

// structTableOut is a structure-tree table ready for projection.
type structTableOut struct {
	td    *TableData
	bbox  Rect
	owner int // 1-based source structure-tree table identity for cross-page merging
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
// and header flags, and the bbox is accumulated from cell glyphs (used by
// callers in page order). owner carries the source Table identity so
// cross-page segments merge unambiguously.
func (p *pdfProjector) dataTable(td *TableData, bbox Rect, owner int) {
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelTable
	n.Table = td
	n.Prov = []Provenance{{Page: p.pageNum, BBox: &bbox}}
	n.structTableOwner = owner
	p.doc.AddChild(p.doc.Root, id)
}

// body projects a body line.
func (p *pdfProjector) body(text string, ln assemble.Line) {
	p.list, p.listOrdered = 0, false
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
