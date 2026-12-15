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
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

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
// 比例映射到用户空间（原点左下），Y 取行中心。
func ocrLinesToAssembly(ols []OCRLine, pw, ph float64, iw, ih int, page int) []assemble.Line {
	sx, sy := pw/float64(iw), ph/float64(ih)
	out := make([]assemble.Line, 0, len(ols))
	for _, ol := range ols {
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
	}
	return out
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
// 返回与行平行的类别切片（空串 = 未匹配区域）。行有未被任何区域覆盖时
// 整页回退原行序（保留类别路由），区域阅读序仅在全覆盖时启用——
// 版面模型对文本页近乎全覆盖，未覆盖页多为图表页，行序退化安全。
func ocrAssembleRegions(ols []OCRLine, regions []LayoutRegion, pw, ph float64, iw, ih int, page int) ([]assemble.Line, []string, []int) {
	lines := ocrLinesToAssembly(ols, pw, ph, iw, ih, page)
	classes := make([]string, len(lines))
	regionIdx := make([]int, len(lines))
	if len(regions) == 0 || len(lines) == 0 {
		return lines, classes, regionIdx
	}
	// 行中心（图像像素坐标）→ 区域匹配；行 i 的图像中心由 OCRLine 多边形取均值
	type hit struct {
		class        string
		orderA, ordB float64
	}
	hits := make([]hit, len(lines))
	covered := 0
	for li, ol := range ols {
		if li >= len(lines) || ol.Text == "" {
			continue
		}
		cx, cy := 0.0, 0.0
		for _, pt := range ol.Poly {
			cx += pt[0]
			cy += pt[1]
		}
		cx /= float64(len(ol.Poly))
		cy /= float64(len(ol.Poly))
		for ri, r := range regions {
			if cx >= r.Box[0] && cx <= r.Box[2] && cy >= r.Box[1] && cy <= r.Box[3] {
				hits[li] = hit{r.Class, r.OrderA, r.OrderB}
				classes[li] = r.Class
				regionIdx[li] = ri
				covered++
				break
			}
		}
	}
	if covered < len(lines) {
		return lines, classes, regionIdx // 未全覆盖：保留原行序（类别路由仍生效）
	}
	// 区域组排序：(orderA 升序, orderB 降序)，同组保持原行序
	type group struct {
		orderA, ordB float64
		idx          []int
	}
	groups := map[[2]float64]*group{}
	var keyOrder [][2]float64
	for i, hh := range hits {
		k := [2]float64{hh.orderA, hh.ordB}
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
	for _, k := range keyOrder {
		for _, i := range groups[k].idx {
			out = append(out, lines[i])
			outClass = append(outClass, classes[i])
			outRegion = append(outRegion, regionIdx[i])
		}
	}
	return out, outClass, outRegion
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
