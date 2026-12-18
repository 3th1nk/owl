package owl

import (
	"context"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/assemble"
	"github.com/3th1nk/owl/internal/pdf/font"
	"github.com/3th1nk/owl/internal/pdf/interpret"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// parsePDF 把 PDF 的文本层投影为 IR：页树展开为页面事实，内容流
// 解释为字符事实并聚合成行，按栏排出阅读顺序，再经结构装配区分
// 页眉页脚、标题层级、列表与线框表格。注入 OCR 引擎后，无文本层的
// 扫描页另行识别并接入版面/表格/公式装配。
func parsePDF(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	pdf, err := syntax.OpenWithContext(ctx, data, syntax.DefaultLimits(), opts.password)
	if err != nil {
		return err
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
	// 页码选择（WithPages）：只解析选中的页（含跳过其 OCR 推理），
	// IR 页码保持原文档页码不重排（RAG 溯源口径）。书签与结构树
	// /Pg 的页定位索引按原始页序构建，须在过滤前留底。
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
	// Tagged PDF 结构树（若有）：结构标题标记供装配层锚定层级，
	// 解释器同步开启标记内容追踪（Glyph 携带 SP/MCID）。
	structData := pdf.StructTree()
	spOf, propsOf := structParentResolvers(pdf)
	// /Alt 几何收集:图像放置(对象号 → 包围盒)按页累积。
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
	// PDF 内嵌图片提取（WithPDFMedia + ResourceStore 注入时启用）：
	// 图像 Do 放置（对象号 → 包围盒）按页收集，第二遍投影时提取落盘
	// 并按阅读序产出图片节点。同对象同页去重（平铺水印类只记首处）。
	pageMediaPlacements := make([][]mediaPlacement, len(pages))
	mediaHook := func(pi int) func(int, [4]float64) {
		if !opts.pdfMedia || opts.store == nil {
			return nil
		}
		return func(refNum int, bbox [4]float64) {
			for _, mp := range pageMediaPlacements[pi] {
				if mp.refNum == refNum {
					return
				}
			}
			pageMediaPlacements[pi] = append(pageMediaPlacements[pi], mediaPlacement{refNum: refNum, bbox: bbox})
		}
	}
	// 结构树表格过滤：1×1 单格与多列单内容列布局表（如 LO/Word 的
	// "空白 spacer 列 + 正文列"版面块）对 RAG 无表格增益，降回文本流。
	var structTables []*syntax.StructTable
	if structData != nil {
		for _, tbl := range structData.Tables {
			if tableIsLayoutLike(tbl) {
				continue
			}
			structTables = append(structTables, tbl)
		}
	}
	// 结构树表格的内容项键集：命中行从线框检测与文本流中排除。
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

	// 第一遍：逐页解释内容流，聚合行事实并检测线框表格。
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
	ocrLineOls := make([][]int, len(pages))         // 每个装配行对应的原始 OCR 行下标
	ocrTableSkip := make([][]bool, len(pages))      // 版面表格区域已出表的行：文本流剔除
	ocrFormulas := make([][]ocrFormula, len(pages)) // 版面公式区域识别结果
	ocrFormulaSkip := make([][]bool, len(pages))    // 公式区域内的行：文本流剔除
	pageIW := make([]int, len(pages))               // OCR 页的整页图尺寸（公式区域换算用）
	pageIH := make([]int, len(pages))
	ocrTables := make([][]*assemble.Table, len(pages))
	var ag []interpret.Glyph
	for pi, pageDict := range pages {
		if err := pdf.Context().Err(); err != nil {
			return err // G4：页间检查点，病态文档按时中止
		}
		w, h := pageBox(pdf, pageDict)
		pageSizes[pi] = Page{Width: w, Height: h}
		fonts := pageFonts(pdf, pageDict, opts)
		glyphs, paths := pageGlyphs(pdf, pageDict, fonts, opts, structData != nil, spOf, propsOf, altHook(pi), mediaHook(pi))
		// /ActualText 替换文本在注释字形合并前应用（注释字形不带标记）。
		if structData != nil && len(structData.ActualTexts) > 0 {
			applyActualText(glyphs, structData.ActualTexts)
		}
		annotTexts[pi], ag = pageAnnotations(pdf, pageDict, fonts, opts)
		glyphs = append(glyphs, ag...)
		// OCR：无文本层的扫描页（WithOCR 注入时启用）。单张整页图像走
		// 原生像素快路径（既有行为）；多图/图文混排/Form 包裹图像/JBIG2/
		// JPX/旋转裁切页先整页栅格化再 OCR。
		if len(glyphs) == 0 && opts.ocr != nil {
			if iw, ih, rgb, ok := selectOCRPageImage(pdf, pageDict, opts, &w, &h, &pageSizes[pi]); ok {
				ols, err := opts.ocr.RecognizePage(iw, ih, rgb)
				if err != nil {
					return fmt.Errorf("pdf: OCR page %d: %w", pageNums[pi], err)
				}
				// 版面模型（WithLayout 注入）：区域路由与阅读序
				var regions []LayoutRegion
				if opts.layout != nil {
					regions, err = opts.layout.RecognizeLayoutPage(iw, ih, rgb)
					if err != nil {
						return fmt.Errorf("pdf: layout page %d: %w", pageNums[pi], err)
					}
				}
				pageIW[pi], pageIH[pi] = iw, ih
				ocrLines[pi], ocrClasses[pi], ocrRegion[pi], ocrLineOls[pi] = ocrAssembleRegions(ols, regions, w, h, iw, ih, pageNums[pi])
				// 版面表格区域 → SLANet 逻辑网格（owl.TableRecognizer 可选接口）
				if tr, ok := opts.layout.(TableRecognizer); ok {
					sx0, sy0 := w/float64(iw), h/float64(ih)
					emitted := map[int]bool{}
					for ri, r := range regions {
						if r.Class != "table" || r.Box[2]-r.Box[0] < 80 || r.Box[3]-r.Box[1] < 80 {
							continue
						}
						if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
							fmt.Println("[dbg] 表格区域触发", r.Box, "ols", len(ols))
						}
						cells, err := tr.RecognizeTableRegion(iw, ih, rgb, r.Box, ols)
						if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
							fmt.Println("[dbg] 表格识别 cells", len(cells), "err", err)
						}
						if err != nil || len(cells) == 0 {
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
								ocrClasses[pi][li] = "" // 表格区域未出表：行回退正文
							}
						}
						ocrTableSkip[pi] = skip
					}
				}
				// 版面公式区域 → 公式识别（owl.FormulaRecognizer 可选接口）：
				// LaTeX 文本按区域 bbox 生成 LabelFormula 节点，区域内行剔除
				if _, ok := opts.formula.(FormulaRecognizer); ok && opts.formula != nil {
					fSkip := make([]bool, len(ocrLines[pi]))
					anyF := false
					for ri, r := range regions {
						if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
							fmt.Println("[dbg] 公式候选", r.Class, r.Score, r.Box)
						}
						if r.Class != "display_formula" || r.Score < 0.4 {
							continue
						}
						bw, bh := r.Box[2]-r.Box[0], r.Box[3]-r.Box[1]
						if bw < 24 || bh < 12 {
							continue
						}
						latex, err := opts.formula.RecognizeFormulaRegion(iw, ih, rgb, r.Box)
						if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
							latexShort := latex
							if len(latexShort) > 60 {
								latexShort = latexShort[:60] + ".."
							}
							fmt.Println("[dbg] 公式识别", err, len(latex), latexShort)
						}
						if err != nil || latex == "" {
							continue // 识别失败：区域行保留正文兜底
						}
						// 相容性守卫：公式模型对过小/被截断的裁剪图会幻觉出与
						// 画面无关的 LaTeX（实测 "BC" → "\frac{12}{5}=..."），
						// 此时保留原 OCR 文本更稳（区域二次识别作参照）。
						if tr, ok := opts.ocr.(TextRegionRecognizer); ok {
							if ftext, terr := tr.RecognizeTextRegion(iw, ih, rgb, r.Box); terr == nil && ftext != "" {
								if !formulaConsistent(ftext, latex) {
									if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
										fmt.Println("[dbg] 公式否决 画面:", ftext, "| 识别:", latex)
									}
									continue
								}
							}
						}
						ocrFormulas[pi] = append(ocrFormulas[pi], ocrFormula{box: r.Box, latex: latex})
						anyF = true
						// 行剔除只针对本区域：此前按区域类别扫全表，任一公式
						// 识别成功即剔除全部 display_formula 区域行，与上面的
						// "识别失败：区域行保留正文兜底"自相矛盾。
						for li, rIdx := range ocrRegion[pi] {
							if rIdx == ri {
								fSkip[li] = true
							}
						}
					}
					if anyF {
						ocrFormulaSkip[pi] = fSkip
					}
					// 版面 inline_formula 区域 → 行内公式：公式 LaTeX 写回行
					// 文本中该区域的字符（"$LaTeX$"，与真值/评测契约同款）。
					// 需区域二次识别能力（TextRegionRecognizer）定位字符区间。
					if tr, ok := opts.ocr.(TextRegionRecognizer); ok {
						n := ocrInlineFormula(inlineFormulaCtx{
							ols: ols, olsIdx: ocrLineOls[pi], lines: ocrLines[pi],
							regions: regions, w: iw, h: ih, rgb: rgb,
							formula: opts.formula, text: tr,
						})
						if os.Getenv("OWL_LAYOUT_DEBUG") != "" && n > 0 {
							fmt.Println("[dbg] 行内公式改写行数", n)
						}
					}
				}
			}
		}
		lines := assemble.OrderColumns(assemble.GroupLines(glyphs, pageNums[pi], w, h), w)
		// 结构树表格行先行认领（≥半覆盖）：不进线框检测与文本流。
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
		pageTables[pi], consumed[pi] = assemble.DetectTables(paths, glyphs, unclaimed, w, h)
		// 无线框表格（stream 对齐）：线框未消耗的行做列对齐检测
		//（保守护栏见 assemble/tables_stream.go；语义变更随攒批量化）。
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
		// OCR 版面表格区域块不进 pageTables：扫描页无矢量路径，DetectTables
		// 恒空；表格块与文本行的混排在 OCR 投影段按顶边完成（此前排在全文
		// 正文之后，读序错位）。
		// 表格消耗的行不参与后续分类。
		var rest []assemble.Line
		for i, ln := range unclaimed {
			if !consumed[pi][i] {
				rest = append(rest, ln)
			}
		}
		allLines = append(allLines, rest)
		// 页内标记字形索引：结构树表格的行级页归属依赖它（跨页续表）。
		if structTables != nil {
			pageMarkGlyphs[pi] = markGlyphIndex(glyphs)
		}
	}
	doc.Pages = pageSizes
	// 结构树表格：行按其字形所在页归属，连续同页行段各成一段（跨页
	// 续表拆段输出），阅读序插入按段进行。
	if structTables != nil {
		pageStructTables = buildStructTablesAll(pageMarkGlyphs, structTables, pageSizes)
	}
	// /Alt 几何：OBJR /Obj 对象号 ↔ 图像放置包围盒（页循环收集）。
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
	// /Alt 替代文本按页归位（元素 /Pg → 页码）；WithAltText 关闭时
	// 不投影。有几何（OBJR→图像放置包围盒）的参与阅读序插入，无几何
	// 的保留页尾兜底。
	type altNode struct {
		text string
		bbox *Rect // 顶原点坐标；nil 为无几何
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
	// 第二遍：全文档装配分类后投影（表格先于分类行）。标题层级锚定
	// 三层：结构树先检出并给缺省层级（tagged 文档的规范答案，启发式
	// 漏检的标题由此补齐）；书签随后照常锚定——同页强匹配的书签深度
	// 校正标签层级，这是对 LibreOffice 类生成器"标签按样式名数字而非
	// outline 层级映射"缺陷的按对改写（书签树来自 outline 层级，即
	// 作者在导航窗格所见的意图结构；Word/Acrobat 导出两源一致时为
	// no-op）；两者皆无时保持 Classify 的启发式档位。
	classified := assemble.Classify(allLines)
	if structData != nil {
		assemble.ApplyStructLevels(classified, structData.Headings)
		assemble.ApplyStructLists(classified, structData.Lists)
	}
	if items := pdf.Outline(pageIndexOf(origPages)); len(items) > 0 {
		assemble.ApplyOutlineLevels(classified, items)
	}
	proj := &pdfProjector{doc: doc, sizes: pageSizes}
	for pi := range pages {
		for _, text := range annotTexts[pi] {
			proj.annotation(text, pageNums[pi])
		}
		proj.pageNum = pageNums[pi]
		proj.curPage = pageSizes[pi]
		proj.lineNum = 0
		// OCR 路径的块（版面公式区域、版面表格区域）与文本行按顶边混排：
		// 此前公式整体排在同页正文之前、表格排在全文正文之后，读序错位。
		blocks := ocrPageBlocks(ocrFormulas[pi], ocrTables[pi], pageSizes[pi].Height, pageIH[pi], false)
		bi := 0
		for li, ln := range ocrLines[pi] {
			if li < len(ocrTableSkip[pi]) && ocrTableSkip[pi][li] {
				continue // 已按表格块投影
			}
			if li < len(ocrFormulaSkip[pi]) && ocrFormulaSkip[pi][li] {
				continue // 已按公式块投影
			}
			// 当前行的顶边（Y 向下的页面坐标）之上的块先投影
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
	// 图片提取预跑（WithPDFMedia）：解码/落盘并构造阅读序载荷；OCR
	// 路径的页跳过（整页图已按文本行产出）。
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
		proj.list = 0 // 列表容器按页断开
		for _, tb := range pageTables[pi] {
			proj.table(tb)
		}
		// 结构树表格与 Alt 图像按阅读序插入：当前行的顶边越过其顶边
		// 时先投影（bug2014080 实测：表格上方的说明文字被后置，编辑
		// 距离相似度 68%→17%）。顶边同用翻转后的页面坐标。
		sti, ai, mi := 0, 0, 0
		for _, cl := range lines {
			lineTop := 0.0
			if page := proj.sizes[pi]; page.Height > 0 {
				lineTop = page.Height - cl.Y - cl.Size*0.8
			}
			for sti < len(pageStructTables[pi]) && pageStructTables[pi][sti].bbox.Y0 <= lineTop {
				proj.dataTable(pageStructTables[pi][sti].td, pageStructTables[pi][sti].bbox)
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
		for sti < len(pageStructTables[pi]) {
			proj.dataTable(pageStructTables[pi][sti].td, pageStructTables[pi][sti].bbox)
			sti++
		}
		// 图片节点尾部兜底（顶边低于最后一行的图）。
		for mi < len(pageMediaNodes[pi]) {
			proj.picture(pageMediaNodes[pi][mi])
			mi++
		}
		// 无几何 Alt 页尾兜底（有几何的已在阅读序插入）。
		for ai < len(pageAltNodes[pi]) {
			if an := pageAltNodes[pi][ai]; an.bbox == nil {
				proj.altText(an.text, pageNums[pi], nil)
			}
			ai++
		}
	}
	// 图表说明关联：图片 caption（WithPDFMedia 时有图片节点）与表格
	// 表题（常开，纯元数据不动正文流）。
	associateCaptions(doc)
	return nil
}

// parsePageSpec 解析页码选择表达式 "1,3-5"（1 基原文档页码，逗号
// 分隔，段可用连字符，允许乱序与重叠），返回选中页集合。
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

// pageIndexOf 构造页字典指针 → 1 基页码表（文档序），供书签目标解析。
func pageIndexOf(pages []*syntax.Dict) map[*syntax.Dict]int {
	idx := make(map[*syntax.Dict]int, len(pages))
	for pi, pd := range pages {
		idx[pd] = pi + 1
	}
	return idx
}

// pdfProjector 持有第二遍投影的上下文。
type pdfProjector struct {
	doc     *Document
	sizes   []Page
	pageNum int  // IR 页码（WithPages 下为原文档页码，不重排）
	curPage Page // 当前页尺寸（prov/table 翻 Y 用；页码选择下与 sizes 下标解耦）
	lineNum int
	list    NodeID // 当前连续列表容器，0 为无
}

// prov 构造行的溯源：页码、翻转后的行矩形与行号。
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

// furniture 投影页眉页脚行到家具层。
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

// annotation 投影注释文本到备注层。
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

// heading 投影标题（首个最高档为文档标题）。
func (p *pdfProjector) heading(cl assemble.ClassifiedLine) {
	p.list = 0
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

// listItem 投影列表项：连续项归同一容器，页界断开。
func (p *pdfProjector) listItem(cl assemble.ClassifiedLine) {
	if p.list == 0 {
		id := p.doc.NewNode()
		g := p.doc.Node(id)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupList}
		p.doc.AddChild(p.doc.Root, id)
		p.list = id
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

// structTableOut 为投影就绪的结构树表格。
type structTableOut struct {
	td   *TableData
	bbox Rect
}

// tableIsLayoutLike 布局表判别：1×1 单格，或多列结构（至少一行 ≥2 格）中
// 每一行至多 1 个带内容项的单元格（典型为"spacer 空列 + 正文列"布局表，
// 降回文本流）。纯单列多行表与多列多内容真表（标签:值对、统计表）不命中。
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

// markGlyphIndex 页内字形按 (SP,MCID) 键索引。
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

// applyActualText 把结构树 /ActualText 的替换文本写入内容项字形：
// 键的首个字形承载替换文本、其余字形清空（几何推进保留——ActualText
// 是权威读法，如连字展开、断词重组；字数与几何不再一一对应是有意
// 行为）。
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

// buildStructTablesAll 结构树表格 → IR 网格，支持跨页：行按其字形
// 所在页归属，连续同页行段各成一段（跨页续表拆段输出，段内行序保
// 持）；全空行丢弃（LO 布局间距空 TR）。
func buildStructTablesAll(pageMarks []map[int64][]interpret.Glyph, tables []*syntax.StructTable, sizes []Page) [][]structTableOut {
	out := make([][]structTableOut, len(pageMarks))
	for _, tbl := range tables {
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
				out[sg.page] = append(out[sg.page], structTableOut{td: td, bbox: bbox})
			}
		}
	}
	// 阅读序：顶边自上而下，供投影循环顺序插入。
	for pi := range out {
		sort.Slice(out[pi], func(i, j int) bool { return out[pi][i].bbox.Y0 < out[pi][j].bbox.Y0 })
	}
	return out
}

// structTableGrid 单张结构树表格的网格构建。先算各格文本，丢全空行
// （LO 类生成器的标签树含大量布局间距用空 TR，bug65649 单表 949 空
// 行实测），再占位放置：逐行扫描，列游标跳过上方 rowspan 占位；跨
// 度封顶防病态值灌爆网格。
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

// stripSpacerCols 裁剪贯穿全表的纯空 spacer 列（常见于排版器用空列做列间距）：
// 若某列所有行既无文本起点、也未被局部合并格（1 < ColSpan < td.Cols）覆盖，
// 且裁剪后仍保留 ≥2 列，则删除该列并按比例收缩全表宽合并格的 ColSpan。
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
					// 局部合并格覆盖的列保留，防破坏邻列对齐语义。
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

// table 投影线框表格：网格文本经坐标翻转到左上原点顺序填充。
func (p *pdfProjector) table(tb *assemble.Table) {
	td := tableData(tb.Cells)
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
	p.doc.AddChild(p.doc.Root, id)
}

// altText 投影 /Alt 替代文本为正文节点：owl 未提取 PDF 图像，图像
// 的可读描述（Word/Acrobat 导出常见）以此进入文本层供 RAG 检索。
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

// dataTable 投影结构树表格：网格已含跨度与表头标记，BBox 由单元格
// 字形累计（调用方页序下使用）。
func (p *pdfProjector) dataTable(td *TableData, bbox Rect) {
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelTable
	n.Table = td
	n.Prov = []Provenance{{Page: p.pageNum, BBox: &bbox}}
	p.doc.AddChild(p.doc.Root, id)
}

// body 投影正文行。
func (p *pdfProjector) body(text string, ln assemble.Line) {
	p.list = 0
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

// collectPages 深度优先收集页树全部 /Page 字典，父级可继承属性
// （MediaBox/Resources）回填到缺失处，depth 防页树环。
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

// inheritEntry 把父节点属性回填到子节点缺失处（页树继承语义）。
func inheritEntry(child, parent *syntax.Dict, name string) {
	if !child.Has(name) {
		child.Set(name, parent.Get(name))
	}
}

// pageBox 取 MediaBox 的宽高（缺省 A4）。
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

// nameOf 取语法层对象的 Name 值。
func nameOf(v syntax.Object) string {
	if n, ok := v.(syntax.Name); ok {
		return string(n)
	}
	return ""
}

// toFloat 宽容取数值。
func toFloat(v syntax.Object) float64 {
	switch t := v.(type) {
	case syntax.Int:
		return float64(t)
	case syntax.Real:
		return float64(t)
	}
	return 0
}

// pageFonts 构造页资源字体表（资源名 → 字体）。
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

// attachBase14Encoding 非嵌入 base14 特殊字体（Symbol/ZapfDingbats）
// 的内建编码兜底：无 /Encoding 声明时按字体名取符号编码表——poppler
// 对缺编码的非嵌入 Type1 取 builtinFonts 的 defaultBaseEnc，拉丁
// base14 的缺省编码是 Standard（simpleRune 已处理），不在此列。
func attachBase14Encoding(f *font.Font, encoding string) {
	if f != nil && f.Builtin == nil {
		f.Builtin = font.Base14BuiltinEncoding(f.Name, encoding)
	}
}

// embeddedFontData 读嵌入的字体程序供内建编码解析：/FontFile3
// （仅 /Subtype /Type1C，CFF）与 /FontFile（Type 1 裸 PS/PFB，
// issue6231_1）；无嵌入或形态不符返回 nil。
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

// attachEncodingCMap 解析 Type0 的嵌入 CMap 流为通用解码结构
// （codespace 最长匹配 + code→CID，PerfSansCMap 的 1+2 字节混合形态）
// 挂到 f；恒等单宽与 UTF-8 变长形态走码宽标记路径，不重复挂。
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

// attachType3Matrix 对 Type 3 字体读 /FontMatrix[0] 设宽度换算系数
// ——Widths 为 glyph 空间单位，文本推进 = Widths × FontMatrix[0] ×
// 字号（french_diacritics：曾按千分位算推进，字符位置全乱致误补
// 词间空格）。
func attachType3Matrix(pdf *syntax.Document, fd *syntax.Dict, f *font.Font) {
	if f == nil || nameOf(fd.Get("Subtype")) != "Type3" {
		return
	}
	if arr, ok := pdf.Resolve(fd.Get("FontMatrix")).(syntax.Array); ok && len(arr) >= 1 {
		f.SetAdvanceScale(toFloat(arr[0]))
	}
}

// cidOrdering 读 Type0 字体 DescendantFonts[0] 的 /CIDSystemInfo
// /Ordering（如 Adobe-GB1 → "GB1"）；缺失返回空串。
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
	// 规范里 Registry/Ordering 是 text string，也容忍 Name 写法。
	switch v := ci.Get("Ordering").(type) {
	case syntax.String:
		return string(v)
	case syntax.Name:
		return string(v)
	}
	return ""
}

// parseFontEncoding 解析 /Encoding：名字直接返回；字典时取
// /BaseEncoding 名并解析 /Differences 数组（锚点 + glyph 名序列）
// 为字节 → Rune 映射。
func parseFontEncoding(pdf *syntax.Document, fd *syntax.Dict) (string, map[byte]rune) {
	v := pdf.Resolve(fd.Get("Encoding"))
	switch enc := v.(type) {
	case syntax.Name:
		return string(enc), nil
	case *syntax.Stream:
		// Type0 的嵌入 CMap 流：仅认 OneByteIdentityH（1 字节码宽、
		// 恒等映射，issue13242/font_ascent_descent 的 Calibri 表单字
		// 体）；其余 CMap 流读内容判定——codespace 单一宽度且
		// code→CID 恒等线性（Prince 类生成器的 1 字节码 Type0，
		// CMapName 任意，bug1019475_1）时同样按 1 字节码宽解码。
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

// pageGlyphs 解释页内容流（/Contents 为流或流数组），返回字符事实
// 与矢量线段。字体与 XObject 经页资源解析，Form XObject 递归。
// track 为 true 时开启标记内容追踪（Tagged PDF：Glyph 携带 SP/MCID，
// Form 进入由 FormProvider 的对象身份自动换装）。
// 单页故障隔离：解释期 panic（语料坏内容触发）降级为空页，不炸整份文档。
func pageGlyphs(pdf *syntax.Document, pageDict *syntax.Dict, fonts interpret.FontResolver, opts parseOptions, track bool, spOf func(any) int, propsOf func(any, string) *syntax.Dict, altHook func(refNum int, bbox [4]float64), mediaHook func(refNum int, bbox [4]float64)) (glyphs []interpret.Glyph, paths []interpret.Seg) {
	defer func() {
		if recover() != nil {
			glyphs, paths = nil, nil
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
		return nil, nil
	}
	res, _ := pdf.Resolve(pageDict.Get("Resources")).(*syntax.Dict)
	in := interpret.New([6]float64{1, 0, 0, 1, 0, 0}, fonts, 200_000)
	in.SetContext(pdf.Context())
	in.SetForms(formResolver(pdf, res, fonts, opts))
	if altHook != nil || mediaHook != nil {
		// 图像放置 → 对象号取流（/Alt 经 OBJR /Obj 关联；Media 提取按
		// 对象号取流）。名字→对象号由解释器按当前流解析：页面级在此
		// 注入，Form 内图像随 runForm 换装用 Form 自己的 XObject 字典
		// （tracemonkey 类全图在 Form 内的版面，页面级字典解析不到）。
		if res != nil {
			if xoDict, ok := pdf.Resolve(res.Get("XObject")).(*syntax.Dict); ok {
				in.SetXObjectRefs(func(n string) (syntax.Ref, bool) {
					r, ok := xoDict.Get(n).(syntax.Ref)
					return r, ok
				})
			}
		}
		in.SetImagePlacement(func(name string, bbox [4]float64, ref syntax.Ref) {
			if altHook != nil {
				altHook(ref.Num, bbox)
			}
			if mediaHook != nil {
				mediaHook(ref.Num, bbox)
			}
		})
	}
	if track {
		in.SetStructParents(spOf)
		in.SetProperties(propsOf)
		in.SetIdentity(pageDict)
	}
	in.Run(content, pdf.Resolve)
	return in.Glyphs(), in.Paths()
}

// structParentResolvers 构造标记内容追踪的两个回调：对象身份（页面
// 字典或 Form 流）→ /StructParents；同一身份的 /Properties 资源
// （DP 与带名 BDC 的属性字典）。未标记返回 -1/nil。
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

// formResolver 构造 Form XObject 解析回调：页 /Resources/XObject 的
// 名字 → Form 流 + 局部字体表（/Resources 缺失继承页面字体）。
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

// xobjectProvider 按 XObject 字典构造 Form 解析回调。返回的 child
// 为该 Form 自身 /Resources/XObject 的解析器：嵌套 Do 用 Form 自己
// 的资源解析（对齐 pdf.js 资源栈），否则同名嵌套链会错误回落到
// 页面级名字（issue19484_1 的 Fm0 三层同名链即此）。
func xobjectProvider(pdf *syntax.Document, xoDict *syntax.Dict, pageFonts interpret.FontResolver, opts parseOptions) interpret.FormProvider {
	return func(name string) ([]byte, [6]float64, interpret.FontProvider, interpret.FormProvider, func(name string) (syntax.Ref, bool), any, bool) {
		stm, ok := pdf.Resolve(xoDict.Get(name)).(*syntax.Stream)
		if !ok || stm.Subtype() != "Form" {
			return nil, [6]float64{}, nil, nil, nil, nil, false
		}
		// /Matrix 缺省单位矩阵；/Resources 缺失继承页面字体与名字空间。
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

// pageAnnotations 提取页面 /Annots 的注释文本：优先 /AP/N 外观流
// （渲染实际可见的来源，复用解释器），无外观流时用 /Contents。
// 外观流无文本产出时回退 /Contents（对齐 poppler 的注释层提取）。
func pageAnnotations(pdf *syntax.Document, pageDict *syntax.Dict, fonts interpret.FontResolver, opts parseOptions) ([]string, []interpret.Glyph) {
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
		// 弹出式与链接类注释无自身文本。
		switch subtype {
		case "Popup", "Link":
			continue
		}
		if glyphs := annotGlyphsCTM(pdf, ann, fonts, opts); len(glyphs) > 0 {
			// AP 外观流字形（已变换到页面坐标）并入页几何流，按位置
			// 参与统一聚合与阅读排序（issue16500：独立块前置曾错序）。
			annotGlyphs = append(annotGlyphs, glyphs...)
			continue
		}
		text := annotationText(pdf, ann, fonts, opts)
		if strings.TrimSpace(text) != "" {
			out = append(out, text)
		}
	}
	return out, annotGlyphs
}

// annotGlyphsCTM 提取 AP/N 外观流字形并变换到页面坐标（ISO 32000
// 12.5.5：BBox 映射到 /Rect，含 Form /Matrix 前乘）。
func annotGlyphsCTM(pdf *syntax.Document, ann *syntax.Dict, fonts interpret.FontResolver, opts parseOptions) []interpret.Glyph {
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
	glyphs, _ := pageGlyphsStream(pdf, n, resources, fonts, ctm)
	return glyphs
}

// annotationText 提取单个注释的文本：/AP/N 外观流优先，/Contents 兜底。
func annotationText(pdf *syntax.Document, ann *syntax.Dict, fonts interpret.FontResolver, opts parseOptions) string {
	if ap, ok := pdf.Resolve(ann.Get("AP")).(*syntax.Dict); ok {
		n, ok := pdf.Resolve(ap.Get("N")).(*syntax.Stream)
		if ok && n.Subtype() == "Form" {
			resources := annResources(pdf, n, opts)
			glyphs, _ := pageGlyphsStream(pdf, n, resources, fonts, [6]float64{1, 0, 0, 1, 0, 0})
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

// annResources 解析外观流的字体资源：优先流自身 /Resources，
// 缺失时继承页面的。
func annResources(pdf *syntax.Document, stm *syntax.Stream, opts parseOptions) interpret.FontResolver {
	if res, ok := pdf.Resolve(stm.Dict.Get("Resources")).(*syntax.Dict); ok {
		return fontsFromResources(pdf, res, opts)
	}
	return nil
}

// fontsFromResources 由资源字典构造字体表。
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

// parseFontWidths 解析字体宽度度量：简单字体走 /Widths+/FirstChar
// 与 /FontDescriptor /MissingWidth；Type0 走 DescendantFonts[0] 的
// /DW 与 /W。无 /Widths 的非 Type3 简单字体以 base14 内置度量兜底
// （poppler 同序：/Widths 存在即优先，缺失才落内置表）。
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
		// 无 /Widths：非嵌入 base14 字体（或其度量兼容别名）用内置
		// AFM 度量——估值 500 对大写字形（真实 722）少推进 22%，
		// 行装配按间隙判词界时在大写后产生幻影空格（issue10175）。
		if w := font.Base14Widths(nameOf(pdf.Resolve(fd.Get("BaseFont"))), encoding, differences); w != nil {
			return w
		}
	}
	if subtype == "Type3" {
		// Type 3 的真实宽度在 CharProc 首个 d0/d1（owl 不执行字形流），
		// /Widths 的 0 值条目按缺省宽处理——按 0 推进会让 X1 不动、
		// 行装配把后续 TJ 间距误判为词界补空格（french_diacritics
		// 每字母间多一个空格）。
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

// parseWArray 解析 Type0 /W 数组为条目列表：
// `c [w1 …]` 与 `c1 c2 w` 两种格式。
func parseWArray(pdf *syntax.Document, v syntax.Object) []font.WidthEntry {
	arr, ok := v.(syntax.Array)
	if !ok {
		return nil
	}
	var out []font.WidthEntry
	var cids []int // 待定数字缓冲：1 个为列表格式的起始 CID，2 个为区间的 c1 c2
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

// pageGlyphsStream 解释任意 Form XObject 流。
func pageGlyphsStream(pdf *syntax.Document, stm *syntax.Stream, resources interpret.FontResolver, fallback interpret.FontResolver, initialCTM [6]float64) (glyphs []interpret.Glyph, paths []interpret.Seg) {
	// 同 pageGlyphs：外观流解释的单页故障隔离。
	defer func() {
		if recover() != nil {
			glyphs, paths = nil, nil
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
