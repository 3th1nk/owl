package owl

// 扫描页 OCR：整页单图（O6 范围）的提取解码与识别行装配。
// 触发条件为 Parse 的 auto 模式——页面无文本层（字符数为 0）且存在
// 整页图像时，对该页图像做 OCR，识别行不参与数字版的标题/表格推断。

import (
	"bytes"
	"image"
	"image/draw"
	"image/jpeg"
	"math"
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/assemble"
	"github.com/3th1nk/owl/internal/pdf/raster"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// selectOCRPageImage 为扫描页 OCR 选择输入像素：Analyze 判定为单张整页
// 图像时沿用 pageFullImage 原生像素快路径（既有行为）；否则整页栅格化
// （处理多图/图文混排/Form 包裹/JBIG2/JPX/旋转裁切），并更新页面显示
// 尺寸（w/h 与 IR Page），使 OCR 像素坐标按显示坐标系线性映射回页内。
// 分析与渲染均失败时回退原 pageFullImage。
func selectOCRPageImage(pdf *syntax.Document, pageDict *syntax.Dict, opts parseOptions, w, h *float64, pgSize *Page) (iw, ih int, rgb []uint8, ok bool) {
	stats, aerr := raster.AnalyzePage(pdf, pageDict)
	if aerr == nil {
		if stats == nil || stats.Images == 0 {
			// 页面未实际绘制图像（含资源挂图但内容流未 Do 的历史夹具口径）：
			// 保持既有 pageFullImage 行为。
			if fw, fh, fpix, fok := pageFullImage(pdf, pageDict); fok {
				return fw, fh, fpix, true
			}
			return 0, 0, nil, false
		}
		if stats.SimpleFullImage() {
			if fw, fh, fpix, fok := pageFullImage(pdf, pageDict); fok {
				return fw, fh, fpix, true
			}
		}
		pg, rerr := raster.RenderPage(pdf, pageDict, raster.Options{DPI: opts.renderDPI, Context: pdf.Context()})
		if rerr == nil && pg != nil && pg.Image != nil {
			*w, *h = pg.PageW, pg.PageH
			*pgSize = Page{Width: pg.PageW, Height: pg.PageH}
			return pg.Width, pg.Height, rgbaToRGB3(pg.Image), true
		}
	}
	if fw, fh, fpix, fok := pageFullImage(pdf, pageDict); fok {
		return fw, fh, fpix, true
	}
	return 0, 0, nil, false
}

// rgbaToRGB3 将不透明 RGBA 位图转为 OCR 约定布局（行优先 H×W×3 RGB）。
func rgbaToRGB3(img *image.RGBA) []uint8 {
	if img == nil {
		return nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([]uint8, w*h*3)
	src := img.Pix
	stride := img.Stride
	for y := 0; y < h; y++ {
		row := src[y*stride:]
		dst := out[y*w*3:]
		for x := 0; x < w; x++ {
			so := x * 4
			do := x * 3
			dst[do], dst[do+1], dst[do+2] = row[so], row[so+1], row[so+2]
		}
	}
	return out
}

// pageFullImage 提取页内像素数最大的图像 XObject 并解码为 RGB（行优先
// H×W×3）。O6 范围：DCTDecode（JPEG，标准库解码，含其 CMYK/Gray 输出
// 的转换）与 FlateDecode 等已解滤镜的原始位图（组件数 1/3 或 Indexed），
// 1bpp 位图（CCITT 传真扫描件，滤镜层已解出）按位展开。ImageMask、
// CMYK 位图与其余色彩空间返回 false，页面优雅跳过；JBIG2/JPX 滤镜
// 未被滤镜层解出，同在此列。
func pageFullImage(pdf *syntax.Document, pageDict *syntax.Dict) (w, h int, rgb []uint8, ok bool) {
	res, _ := pdf.Resolve(pageDict.Get("Resources")).(*syntax.Dict)
	if res == nil {
		return 0, 0, nil, false
	}
	xo, _ := pdf.Resolve(res.Get("XObject")).(*syntax.Dict)
	if xo == nil {
		return 0, 0, nil, false
	}
	best := 0
	for _, name := range xo.Keys() {
		stm, isStm := pdf.Resolve(xo.Get(name)).(*syntax.Stream)
		if !isStm || stm.Subtype() != "Image" {
			continue
		}
		if stm.Dict.Get("ImageMask") != nil {
			continue // ImageMask 为模板数据，非色彩图像
		}
		iw, ih := int(toFloat(stm.Dict.Get("Width"))), int(toFloat(stm.Dict.Get("Height")))
		if iw <= 0 || ih <= 0 || iw*ih <= best || iw*ih > 1<<28 {
			continue // 上限约 268M 像素，防病态声明
		}
		bpc := int(toFloat(stm.Dict.Get("BitsPerComponent")))
		if bpc != 8 && bpc != 1 {
			continue
		}
		data, ok2 := decodePageImage(pdf, stm, iw, ih)
		if !ok2 {
			continue
		}
		w, h, rgb, ok = iw, ih, data, true
		best = iw * ih
	}
	return w, h, rgb, ok
}

// decodePageImage 解码图像流为 RGB：JPEG 走标准库，1bpp 按 MSB 在前
// 的位序展开，其余按已解滤镜产出的原始像素按色彩空间组装。
func decodePageImage(pdf *syntax.Document, stm *syntax.Stream, iw, ih int) ([]uint8, bool) {
	data := pdf.ReadStreamData(stm)
	if len(data) == 0 {
		return nil, false
	}
	if filterHasDCT(stm.Dict) {
		img, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, false
		}
		return imageToRGB(img)
	}
	if int(toFloat(stm.Dict.Get("BitsPerComponent"))) == 1 {
		rowBytes := (iw + 7) / 8
		if len(data) < ih*rowBytes {
			return nil, false
		}
		return oneBitToRGB(data, iw, ih, oneBitIsWhite(pdf, stm.Dict)), true
	}
	comps, pal := colorSpaceComponents(pdf, stm.Dict)
	switch {
	case pal != nil:
		if len(data) < iw*ih {
			return nil, false
		}
		return indexedToRGB(data[:iw*ih], pal), true
	case comps == 1:
		if len(data) < iw*ih {
			return nil, false
		}
		return grayToRGB(data[:iw*ih]), true
	case comps == 3:
		if len(data) < iw*ih*3 {
			return nil, false
		}
		return data[:iw*ih*3], true
	}
	return nil, false
}

// colorSpaceComponents 解析色彩空间的组件数；Indexed 另返回调色板
// （条目为 RGB 三元组，base 为每条目字节数 1 或 3）。
func colorSpaceComponents(pdf *syntax.Document, dict *syntax.Dict) (comps int, pal []byte) {
	cs := pdf.Resolve(dict.Get("ColorSpace"))
	switch v := cs.(type) {
	case syntax.Name:
		return baseComponents(string(v)), nil
	case syntax.Array:
		if len(v) == 0 {
			return 0, nil
		}
		switch nameOf(v[0]) {
		case "ICCBased":
			if len(v) < 2 {
				return 0, nil
			}
			stm, isStm := pdf.Resolve(v[1]).(*syntax.Stream)
			if !isStm {
				return 0, nil
			}
			return int(toFloat(stm.Dict.Get("N"))), nil
		case "CalRGB", "Lab", "RGB":
			return 3, nil
		case "CalGray", "G":
			return 1, nil
		case "Indexed":
			if len(v) < 4 {
				return 0, nil
			}
			base := baseComponents(nameOf(v[1]))
			hival := int(toFloat(v[2]))
			if base != 1 && base != 3 || hival < 0 || hival > 255 {
				return 0, nil
			}
			var lookup []byte
			if stm, isStm := pdf.Resolve(v[3]).(*syntax.Stream); isStm {
				lookup = pdf.ReadStreamData(stm)
			} else if s, isStr := v[3].(syntax.String); isStr {
				lookup = []byte(s)
			}
			if len(lookup) < (hival+1)*base {
				return 0, nil
			}
			return 1, lookup[:(hival+1)*base]
		}
	}
	return 0, nil
}

// baseComponents 基础色彩空间的组件数，未知返回 0。
func baseComponents(name string) int {
	switch name {
	case "DeviceRGB", "RGB":
		return 3
	case "DeviceGray", "G":
		return 1
	}
	return 0
}

// filterHasDCT 判断滤镜链是否含 DCTDecode（JPEG 数据透传）。
func filterHasDCT(dict *syntax.Dict) bool {
	switch f := dict.Get("Filter").(type) {
	case syntax.Name:
		return string(f) == "DCTDecode" || string(f) == "DCT"
	case syntax.Array:
		for _, x := range f {
			if n := nameOf(x); n == "DCTDecode" || n == "DCT" {
				return true
			}
		}
	}
	return false
}

// oneBitIsWhite 判断 1bpp 样本值 1 是否为白。滤镜层已按 BlackIs1 归一
// （缺省 0=黑 1=白），/Decode 数组前两项为 1、0 时再整体对调。
func oneBitIsWhite(pdf *syntax.Document, dict *syntax.Dict) bool {
	white := !syntax.BlackIs1(dict, pdf.Resolve)
	if arr, ok := pdf.Resolve(dict.Get("Decode")).(syntax.Array); ok && len(arr) >= 2 && toFloat(arr[0]) != 0 {
		white = !white
	}
	return white
}

// oneBitToRGB 展开 1bpp 位图（MSB 在前，行按字节补齐）为 RGB。
func oneBitToRGB(data []byte, w, h int, oneIsWhite bool) []uint8 {
	rowBytes := (w + 7) / 8
	out := make([]uint8, w*h*3)
	j := 0
	for y := 0; y < h; y++ {
		base := y * rowBytes
		for x := 0; x < w; x++ {
			bit := data[base+x/8] >> (7 - uint(x%8)) & 1
			var g uint8
			if (bit == 1) == oneIsWhite {
				g = 255
			}
			out[j], out[j+1], out[j+2] = g, g, g
			j += 3
		}
	}
	return out
}

// imageToRGB 把标准库解码结果统一转为 H×W×3 RGB。
func imageToRGB(img image.Image) ([]uint8, bool) {
	b := img.Bounds()
	if b.Dx() <= 0 || b.Dy() <= 0 {
		return nil, false
	}
	rgba := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	out := make([]uint8, b.Dx()*b.Dy()*3)
	for i, j := 0, 0; i < len(out); i, j = i+3, j+4 {
		out[i], out[i+1], out[i+2] = rgba.Pix[j], rgba.Pix[j+1], rgba.Pix[j+2]
	}
	return out, true
}

// grayToRGB 1 组件位图复制为 RGB。
func grayToRGB(data []uint8) []uint8 {
	out := make([]uint8, len(data)*3)
	for i, g := range data {
		j := i * 3
		out[j], out[j+1], out[j+2] = g, g, g
	}
	return out
}

// indexedToRGB 调色板查表转 RGB；越界索引（规范违例）按末条目取值。
func indexedToRGB(data []uint8, pal []uint8) []uint8 {
	base := len(pal) / 256
	if base != 1 && base != 3 {
		base = 3
	}
	last := len(pal) - base
	out := make([]uint8, len(data)*3)
	for i, idx := range data {
		o := int(idx) * base
		if o > last {
			o = last
		}
		j := i * 3
		if base == 1 {
			out[j], out[j+1], out[j+2] = pal[o], pal[o], pal[o]
		} else {
			out[j], out[j+1], out[j+2] = pal[o], pal[o+1], pal[o+2]
		}
	}
	return out
}

// ocrLinesToAssembly 把 OCR 识别行转为装配行：像素坐标按图像/页面尺寸
// 比例映射到用户空间（原点左下），Y 取行中心。空文本行被跳过，故同时返回
// 每个装配行对应的 ols 下标（供行内公式按原始行框定位）。
func ocrLinesToAssembly(ols []OCRLine, pw, ph float64, iw, ih int, page int) ([]assemble.Line, []int) {
	sx, sy := pw/float64(iw), ph/float64(ih)
	out := make([]assemble.Line, 0, len(ols))
	idx := make([]int, 0, len(ols))
	for i, ol := range ols {
		text := strings.TrimSpace(ol.Text)
		if text == "" {
			continue
		}
		x0, x1 := math.Inf(1), math.Inf(-1)
		y0, y1 := math.Inf(1), math.Inf(-1)
		for _, pt := range ol.Poly {
			x0 = math.Min(x0, pt[0])
			x1 = math.Max(x1, pt[0])
			y0 = math.Min(y0, pt[1])
			y1 = math.Max(y1, pt[1])
		}
		size := (y1 - y0) * sy
		if size <= 0 {
			size = ph / 40 // 无高信息时给一个页面比例的兜底字号
		}
		out = append(out, assemble.Line{
			Text:      text,
			X0:        x0 * sx,
			X1:        x1 * sx,
			Y:         ph - (y0+y1)/2*sy,
			Size:      size,
			Page:      page,
			PageWidth: pw, PageHeight: ph,
		})
		idx = append(idx, i)
	}
	return out, idx
}

// ocrLine 投影 OCR 识别行到正文层，溯源标记 pdf.part=ocr。class 为版面
// 区域类别（空串 = 未注入版面模型）：家具类进 furniture 层，标题类升
// LabelTitle（doc_title L1 / paragraph_title L2），其余正文。
func (p *pdfProjector) ocrLine(ln assemble.Line, class string) {
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelText
	switch class {
	case "header", "footer", "number", "aside_text", "header_image", "footer_image":
		n.Layer = LayerFurniture
	case "doc_title":
		n.Type = LabelTitle
		n.Level = 1
	case "paragraph_title":
		n.Type = LabelTitle
		n.Level = 2
	}
	n.Text = ln.Text
	n.Attrs = Attrs{"pdf.part": "ocr"}
	if class != "" {
		n.Attrs["layout.class"] = class
	}
	n.Prov = p.prov(ln)
	p.doc.AddChild(p.doc.Root, id)
}

// ocrAssembleRegions 把 OCR 行按版面区域归类并按阅读序双 key 排序。
// 返回与行平行的类别切片（空串 = 未匹配区域）、区域下标，以及每个装配行
// 对应的原始 OCR 行下标。行有未被任何区域覆盖时整页回退原行序（保留类别
// 路由），区域阅读序仅在全覆盖时启用——版面模型对文本页近乎全覆盖，未覆盖
// 页多为图表页，行序退化安全。
func ocrAssembleRegions(ols []OCRLine, regions []LayoutRegion, pw, ph float64, iw, ih int, page int) ([]assemble.Line, []string, []int, []int) {
	lines, olsIdx := ocrLinesToAssembly(ols, pw, ph, iw, ih, page)
	classes, regionIdx, orderA, orderB, covered := ocrRouteRegions(ols, olsIdx, regions)
	if covered < len(lines) {
		return lines, classes, regionIdx, olsIdx // 未全覆盖：保留原行序（类别路由仍生效）
	}
	out, outClass, outRegion, outIdx := ocrOrderLines(lines, classes, regionIdx, olsIdx, orderA, orderB)
	return out, outClass, outRegion, outIdx
}

// ocrRouteRegions 按行中心（图像像素坐标）匹配版面区域：行的中心落在哪个
// 区域就归哪个区域。返回每行的区域类别、区域下标、该区域的阅读序双 key，
// 以及被区域覆盖的行数。
func ocrRouteRegions(ols []OCRLine, olsIdx []int, regions []LayoutRegion) (classes []string, regionIdx []int, orderA, orderB []float64, covered int) {
	n := len(olsIdx)
	classes = make([]string, n)
	regionIdx = make([]int, n)
	orderA = make([]float64, n)
	orderB = make([]float64, n)
	// 未匹配区域的行：区域下标为 -1（缺省 0 会把未匹配行误算进 0 号区域）
	for i := range regionIdx {
		regionIdx[i] = -1
	}
	if len(regions) == 0 {
		return
	}
	for li := 0; li < n; li++ {
		ol := ols[olsIdx[li]]
		cx, cy := 0.0, 0.0
		for _, pt := range ol.Poly {
			cx += pt[0]
			cy += pt[1]
		}
		cx /= float64(len(ol.Poly))
		cy /= float64(len(ol.Poly))
		for ri, r := range regions {
			if cx >= r.Box[0] && cx <= r.Box[2] && cy >= r.Box[1] && cy <= r.Box[3] {
				classes[li] = r.Class
				regionIdx[li] = ri
				orderA[li] = r.OrderA
				orderB[li] = r.OrderB
				covered++
				break
			}
		}
	}
	return
}

// ocrOrderLines 按区域阅读序双 key 重排行：(orderA 升序, orderB 降序)，
// 同组保持原行序。
func ocrOrderLines(lines []assemble.Line, classes []string, regionIdx, olsIdx []int, orderA, orderB []float64) ([]assemble.Line, []string, []int, []int) {
	type group struct {
		orderA, ordB float64
		idx          []int
	}
	groups := map[[2]float64]*group{}
	var keyOrder [][2]float64
	for i := range lines {
		k := [2]float64{orderA[i], orderB[i]}
		g := groups[k]
		if g == nil {
			g = &group{orderA: k[0], ordB: k[1]}
			groups[k] = g
			keyOrder = append(keyOrder, k)
		}
		g.idx = append(g.idx, i)
	}
	sort.Slice(keyOrder, func(a, b int) bool {
		x, y := keyOrder[a], keyOrder[b]
		if x[0] != y[0] {
			return x[0] < y[0]
		}
		return x[1] > y[1]
	})
	out := make([]assemble.Line, 0, len(lines))
	outClass := make([]string, 0, len(lines))
	outRegion := make([]int, 0, len(lines))
	outIdx := make([]int, 0, len(lines))
	for _, k := range keyOrder {
		for _, i := range groups[k].idx {
			out = append(out, lines[i])
			outClass = append(outClass, classes[i])
			outRegion = append(outRegion, regionIdx[i])
			outIdx = append(outIdx, olsIdx[i])
		}
	}
	return out, outClass, outRegion, outIdx
}

// tableData 把装配表格的逻辑网格转成 IR 表格数据（格内换行折为空格）。
func tableData(cells [][]assemble.TableCell) *TableData {
	td := &TableData{Rows: len(cells), Cols: 0}
	for r, row := range cells {
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
		td.Cells = append(td.Cells, make([]Cell, len(row)))
		for c, tc := range row {
			td.Cells[r][c] = Cell{
				Text:    strings.ReplaceAll(tc.Text, "\n", " "),
				RowSpan: tc.RowSpan,
				ColSpan: tc.ColSpan,
			}
		}
	}
	return td
}

// ocrFormula 为版面公式区域的识别结果：图像像素坐标的框 + LaTeX 文本。
type ocrFormula struct {
	box   [4]float64
	latex string
}

// ocrBlock 为 OCR 路径的块级载荷：版面公式区域或版面表格区域。top 为 Y 向
// 下的页面坐标顶边，用于与文本行按阅读序混排。
type ocrBlock struct {
	top   float64
	form  *ocrFormula
	table *assemble.Table
}

// ocrPageBlocks 汇总一页的公式块与表格块，按顶边排序（稳定）。表格坐标为
// PDF 用户空间（Y 向上）时按 pageH-Y1 换算为顶边；yDown 为真时表格坐标已是
// Y 向下的像素坐标（原生图片路径），直接取 Y0。
func ocrPageBlocks(forms []ocrFormula, tables []*assemble.Table, pageH float64, ih int, yDown bool) []ocrBlock {
	out := make([]ocrBlock, 0, len(forms)+len(tables))
	for i := range forms {
		f := &forms[i]
		top := 0.0
		if ih > 0 {
			top = f.box[1] * pageH / float64(ih)
		}
		out = append(out, ocrBlock{top: top, form: f})
	}
	for _, tb := range tables {
		top := pageH - tb.Y1
		if yDown {
			top = tb.Y0
		}
		out = append(out, ocrBlock{top: top, table: tb})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].top < out[b].top })
	return out
}

// ocrBlock 投影一个 OCR 路径的块：公式区域出 LabelFormula 节点，表格区域
// 出表格节点。
func (p *pdfProjector) ocrBlock(b ocrBlock, iw, ih int) {
	switch {
	case b.form != nil:
		p.formulaRegion(b.form.box, b.form.latex, iw, ih)
	case b.table != nil:
		p.table(b.table)
	}
}

// formulaRegion 投影版面公式区域为 LabelFormula 节点。box 为图像像素坐标，
// 换算到用户空间（Y 翻转，左上原点，与 BBox 口径一致），LaTeX 存 Node.Text。
func (p *pdfProjector) formulaRegion(box [4]float64, latex string, iw, ih int) {
	page := p.curPage
	sx, sy := page.Width/float64(iw), page.Height/float64(ih)
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelFormula
	n.Text = latex
	n.Attrs = Attrs{"pdf.part": "ocr", "layout.class": "display_formula"}
	n.Prov = []Provenance{{
		Page: p.pageNum,
		BBox: &Rect{
			X0: box[0] * sx,
			Y0: box[1] * sy,
			X1: box[2] * sx,
			Y1: box[3] * sy,
		},
	}}
	p.doc.AddChild(p.doc.Root, id)
}
