package owl

// PDF 导出（写方向第三件）：IR → PDF 1.7。一期为行框版面保真——
// 正文节点按 Prov 包围盒放置文本（不做 reflow 排版）；西文走 base14
// 标准字体（零嵌入，度量复用 font.Base14Widths），CJK 经
// WithPDFFont 注入 TrueType 整字体嵌入（Type0/CIDFontType2 +
// Identity-H + ToUnicode，读方向的镜像形态，x/image sfnt 取
// cmap/字宽）；图片 JPEG 直嵌（DCTDecode）、PNG 解码转 Flate。
// 表格一期降级为文本行（IR 逻辑网格无格坐标，格线另期）。
// 输出字节确定（固定 ID 与对象序）。

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	// PNG 解码注册（图片嵌入 Flate 通道）。
	"image/jpeg"
	_ "image/png"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	xfont "golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"

	"github.com/3th1nk/owl/internal/pdf/font"
)

// pdfEpoch 不需要：PDF 无 zip 时间戳问题，确定性由对象序与定长小数保证。

// pdfCJK 为嵌入的 TrueType 字体及其用量。
type pdfCJK struct {
	font   *sfnt.Font
	raw    []byte // 原始 TTF 字节（FontFile2 整字体嵌入）
	buf    sfnt.Buffer
	units  float64
	used   map[rune]int // rune → 字形序号（写出阶段汇总 W/ToUnicode）
	misses int
}

// fontRaw 返回字体原始字节。
func (c *pdfCJK) fontRaw() []byte { return c.raw }

func (c *pdfCJK) glyphID(r rune) int {
	if g, ok := c.used[r]; ok {
		return g
	}
	g, err := c.font.GlyphIndex(&c.buf, r)
	if err != nil || g == 0 {
		c.misses++
		c.used[r] = 0
		return 0
	}
	c.used[r] = int(g)
	return int(g)
}

// advance 取 rune 的千分比宽度（相对字号 1000 单位）。
func (c *pdfCJK) advance(r rune) float64 {
	g := c.glyphID(r)
	if g == 0 {
		return 500
	}
	adv, err := c.font.GlyphAdvance(&c.buf, sfnt.GlyphIndex(g), fixed.Int26_6(0), xfont.HintingNone)
	if err != nil {
		return 500
	}
	return float64(adv) / 64 / c.units * 1000
}

// pdfRunCtx 为文本放置的度量上下文。
type pdfRunCtx struct {
	latin   *font.Widths
	bold    *font.Widths
	cjk     *pdfCJK
	encByte map[rune]byte // rune → WinAnsi 字节（西文运行）
}

// isCJKRun 判断 rune 是否走 CJK 字体（非 Latin-1 可表示范围）。
func isCJKRun(r rune) bool {
	return r > 0xFF
}

// runWidth 量测一段文本在指定字体/字号下的宽度（pt）。
func (c *pdfRunCtx) runWidth(runes []rune, bold bool, size float64) float64 {
	var sum float64
	i := 0
	for i < len(runes) {
		j := i
		if c.cjk != nil && isCJKRun(runes[i]) {
			for j < len(runes) && isCJKRun(runes[j]) {
				sum += c.cjk.advance(runes[j])
				j++
			}
			sum += sum / 1000 * size
			i = j
			continue
		}
		w := c.latin
		if bold {
			w = c.bold
		}
		for j < len(runes) && !isCJKRun(runes[j]) {
			r := runes[j]
			if code, ok := c.encByte[r]; ok {
				sum += w.GlyphWidth(int(code))
			} else {
				sum += 500
			}
			j++
		}
		sum += sum / 1000 * size
		i = j
	}
	return sum
}

// placeText 输出一行文本：按脚本分段，每段一个绝对定位的 BT/ET
// 块（x 依前段宽度推进）。返回结束 x。
func (c *pdfRunCtx) placeText(b *strings.Builder, text, fontRes string, bold bool, size, x, y float64) float64 {
	runes := []rune(text)
	i := 0
	cur := x
	for i < len(runes) {
		useCJK := c.cjk != nil && isCJKRun(runes[i])
		j := i
		for j < len(runes) && (c.cjk != nil && isCJKRun(runes[j])) == useCJK {
			j++
		}
		seg := runes[i:j]
		segW := c.runWidth(seg, bold, size)
		if useCJK {
			var hex strings.Builder
			for _, r := range seg {
				g := c.cjk.glyphID(r)
				fmt.Fprintf(&hex, "%04X", g)
			}
			fmt.Fprintf(b, "BT /F3 %s Tf %s %s Td <%s> Tj ET\n", num2s(size), num2s(cur), num2s(y), hex.String())
		} else {
			var hex strings.Builder
			for _, r := range seg {
				if code, ok := c.encByte[r]; ok {
					fmt.Fprintf(&hex, "%02X", code)
				} else {
					hex.WriteString("3F") // '?'
				}
			}
			f := fontRes
			if bold {
				f = "/F2"
			}
			fmt.Fprintf(b, "BT %s %s Tf %s %s Td <%s> Tj ET\n", f, num2s(size), num2s(cur), num2s(y), hex.String())
		}
		cur += segW
		i = j
	}
	return cur
}

// pdfImage 为内嵌图片载荷。
type pdfImage struct {
	name string
	data []byte
	w, h int
	jpeg bool
}

// pdfPage 为一页渲染载荷。
type pdfPage struct {
	w, h    float64
	content strings.Builder
}

// PDF 把文档投影为 PDF 写入 w。分页格式的页面尺寸取 doc.Pages；
// 无页面事实按 A4 单页。正文节点按 Prov 包围盒放置（无包围盒按序
// 排在页尾文本流）。含非拉丁文本而未注入 WithPDFFont 时返回错误。
func PDF(doc *Document, w io.Writer, opts ...Option) error {
	if doc == nil {
		return ErrEmptySource
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	readMedia := func(ref string) ([]byte, error) {
		if o.mediaSource != nil {
			return o.mediaSource(ref)
		}
		return os.ReadFile(ref)
	}

	// 嵌入字体。
	var cjk *pdfCJK
	if o.pdfFontPath != "" {
		data, err := os.ReadFile(o.pdfFontPath)
		if err != nil {
			return fmt.Errorf("pdf: 读取嵌入字体: %w", err)
		}
		f, err := sfnt.Parse(data)
		if err != nil {
			return fmt.Errorf("pdf: 解析嵌入字体: %w", err)
		}
		cjk = &pdfCJK{font: f, raw: data, units: float64(f.UnitsPerEm()), used: map[rune]int{}}
	}

	// 页面。
	pages := doc.Pages
	if len(pages) == 0 {
		pages = []Page{{Width: 595, Height: 842}}
	}
	pp := make([]pdfPage, len(pages))
	for i, p := range pages {
		pp[i].w, pp[i].h = p.Width, p.Height
	}

	// 非拉丁检查（fail fast）。
	needCJK := false
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		for _, r := range n.Text {
			if r > 0xFF {
				needCJK = true
				return false
			}
		}
		return true
	})
	if needCJK && cjk == nil {
		return fmt.Errorf("pdf: 文档含非拉丁文本，需 WithPDFFont 提供 CJK 嵌入字体")
	}

	// 西文度量与编码桥。
	latin := font.Base14Widths("Helvetica", "WinAnsiEncoding", nil)
	bold := font.Base14Widths("Helvetica-Bold", "WinAnsiEncoding", nil)
	encTable := font.WinAnsiRunes()
	encByte := map[rune]byte{}
	for code := 0; code < 256; code++ {
		if r := encTable[code]; r > 0 {
			if _, exists := encByte[r]; !exists {
				encByte[r] = byte(code)
			}
		}
	}

	// 图片收集（JPEG 直嵌 / PNG 解码转 Flate；其余族跳过）。
	var imgs []pdfImage
	imgName := map[int]string{}
	{
		seen := map[int]bool{}
		var order []int
		Walk(doc, func(n *Node) bool {
			switch n.Layer {
			case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
				return false
			}
			if n.Type == LabelPicture && n.Media != nil {
				mi := n.Media.Index
				if mi >= 0 && mi < len(doc.Media) && !seen[mi] {
					seen[mi] = true
					order = append(order, mi)
				}
			}
			return true
		})
		for _, mi := range order {
			m := doc.Media[mi]
			data, err := readMedia(m.Ref)
			if err != nil || len(data) == 0 {
				continue
			}
			im := pdfImage{name: fmt.Sprintf("/Im%d", len(imgs)+1)}
			if cfg, e := jpeg.DecodeConfig(bytes.NewReader(data)); e == nil && cfg.Width > 0 {
				im.w, im.h, im.jpeg, im.data = cfg.Width, cfg.Height, true, data
			} else if raw, e := decodeImageRGB(data); e == nil {
				im.w, im.h, im.data = raw.w, raw.h, raw.raw
			} else {
				continue
			}
			imgName[mi] = im.name
			imgs = append(imgs, im)
		}
	}

	// 节点归页（保阅读序；非分页文档全部进首页）。
	paginated := len(doc.Pages) > 0
	var perPage [][]*Node
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		if n.Type == LabelGroup {
			return true
		}
		// 表格节点 Text 为空但有 Table 载荷（一期降级为行文本）。
		if n.Text == "" && n.Type != LabelPicture && n.Type != LabelTable {
			return true
		}
		pi := 0
		if paginated && len(n.Prov) > 0 && n.Prov[0].Page > 0 && n.Prov[0].Page <= len(pages) {
			pi = n.Prov[0].Page - 1
		}
		for len(perPage) <= pi {
			perPage = append(perPage, nil)
		}
		perPage[pi] = append(perPage[pi], n)
		return true
	})

	// 逐页渲染内容流。
	rc := &pdfRunCtx{latin: latin, bold: bold, cjk: cjk, encByte: encByte}
	for pi := range pp {
		pageH := pp[pi].h
		fallbackY := 60.0
		for _, n := range perPage[pi] {
			if n.Type == LabelPicture {
				mi := picMediaIdx(n)
				if name, ok := imgName[mi]; ok && len(n.Prov) > 0 && n.Prov[0].BBox != nil {
					bb := n.Prov[0].BBox
					fmt.Fprintf(&pp[pi].content, "q %s 0 0 %s %s %s cm %s Do Q\n",
						num2s(bb.X1-bb.X0), num2s(bb.Y1-bb.Y0), num2s(bb.X0), num2s(pageH-bb.Y1), name)
					continue
				}
				alt := ""
				if n.Media != nil {
					alt = n.Media.Desc
				}
				if alt != "" {
					rc.placeLine(&pp[pi].content, alt, false, 10, 40, pageH-fallbackY)
					fallbackY += 14
				}
				continue
			}
			text := n.Text
			if n.Type == LabelTable {
				text = pdfTableText(n)
			}
			if text == "" {
				continue
			}
			bold := n.Type == LabelTitle || n.Type == LabelSectionHeader
			size := 10.0
			x, y := 40.0, 0.0
			if len(n.Prov) > 0 && n.Prov[0].BBox != nil {
				bb := n.Prov[0].BBox
				h := bb.Y1 - bb.Y0
				if h > 2 && h < 400 {
					size = h / 1.1
				}
				if bold && size < 14 {
					size = 14
				}
				x = bb.X0
				y = pageH - bb.Y1 + 0.8*h // 基线（prov 构造的镜像）
				if y < 8 {
					y = 8
				}
			} else {
				y = pageH - fallbackY
				fallbackY += size * 1.4
			}
			rc.placeLine(&pp[pi].content, text, bold, size, x, y)
		}
	}

	return pdfWrite(w, doc, pp, cjk, imgs)
}

// placeLine 放置一行（按行内换行拆多段基线，行距 1.25）。
func (c *pdfRunCtx) placeLine(b *strings.Builder, text string, bold bool, size, x, y float64) {
	lines := strings.Split(text, "\n")
	cur := y
	for i, line := range lines {
		if i > 0 {
			cur -= size * 1.25
		}
		if line == "" {
			continue
		}
		c.placeText(b, line, "/F1", bold, size, x, cur)
	}
}

// pdfTableText 表格降级为行文本（格内换行转空格，行内格用空格连接）。
func pdfTableText(n *Node) string {
	td := n.Table
	if td == nil {
		return ""
	}
	var rows []string
	var walk func(td *TableData)
	walk = func(td *TableData) {
		for _, row := range td.Cells {
			cells := make([]string, len(row))
			for j, cell := range row {
				cells[j] = strings.ReplaceAll(cell.Text, "\n", " ")
				for _, nt := range cell.NestedTables { // 嵌套平铺保持文本形态
					walk(nt)
				}
			}
			for len(cells) > 0 && cells[len(cells)-1] == "" {
				cells = cells[:len(cells)-1]
			}
			if len(cells) > 0 {
				rows = append(rows, strings.Join(cells, "  "))
			}
		}
	}
	walk(td)
	return strings.Join(rows, "\n")
}

func picMediaIdx(n *Node) int {
	if n.Media != nil {
		return n.Media.Index
	}
	return -1
}

// imageRGB 为解码后的原始 RGB 行。
type imageRGB struct {
	w, h int
	raw  []byte
}

// decodeImageRGB 解码 PNG（标准库注册族）为 RGB 行。
func decodeImageRGB(data []byte) (imageRGB, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return imageRGB{}, err
	}
	b := img.Bounds()
	out := make([]byte, b.Dx()*b.Dy()*3)
	i := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, _ := img.At(x, y).RGBA()
			out[i], out[i+1], out[i+2] = byte(r>>8), byte(g>>8), byte(bl>>8)
			i += 3
		}
	}
	return imageRGB{w: b.Dx(), h: b.Dy(), raw: out}, nil
}

// num2s 定长两位小数（避免浮点尾数破坏确定性）。
func num2s(v float64) string {
	return strconv.FormatFloat(v, 'f', 2, 64)
}

// pdfWrite 组装对象、xref 与 trailer。对象号分配（写前算好保证引用
// 一致）：1 Catalog，2 Pages，3.. 每页内容流+页对象，随后西文字体 ×2、
// CJK 四件套（Type0/Descendant/FontDescriptor/ToUnicode）、图片、Info。
func pdfWrite(w io.Writer, doc *Document, pp []pdfPage, cjk *pdfCJK, imgs []pdfImage) error {
	var out bytes.Buffer
	out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")
	offsets := make([]int, 0, 16)
	startObj := func() int {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n", len(offsets))
		return len(offsets)
	}
	endObj := func() { out.WriteString("endobj\n") }

	firstPageObj := 3
	contentObjs := make([]int, len(pp))
	pageObjs := make([]int, len(pp))
	for i := range pp {
		contentObjs[i] = firstPageObj + i*2
		pageObjs[i] = firstPageObj + i*2 + 1
	}
	fontHelv := firstPageObj + len(pp)*2
	fontBold := fontHelv + 1
	nextObj := fontBold + 1
	fontCJK, cjkDesc, cjkFD, cjkFile, cjkToUni := 0, 0, 0, 0, 0
	if cjk != nil {
		fontCJK, cjkDesc, cjkFD, cjkFile, cjkToUni = nextObj, nextObj+1, nextObj+2, nextObj+3, nextObj+4
		nextObj += 5
	}
	imgObjs := make([]int, len(imgs))
	for i := range imgs {
		imgObjs[i] = nextObj
		nextObj++
	}
	infoObj := nextObj
	nextObj++

	// 1 Catalog / 2 Pages。
	startObj()
	out.WriteString("<< /Type /Catalog /Pages 2 0 R >>\n")
	endObj()
	startObj()
	kids := make([]string, len(pp))
	for i := range pp {
		kids[i] = fmt.Sprintf("%d 0 R", pageObjs[i])
	}
	fmt.Fprintf(&out, "<< /Type /Pages /Kids [%s] /Count %d >>\n", strings.Join(kids, " "), len(pp))
	endObj()

	// 页（资源字典引用后置对象号——对象账本已定）。
	for pi := range pp {
		startObj()
		stream := pp[pi].content.String()
		fmt.Fprintf(&out, "<< /Length %d >>\nstream\n%s\nendstream\n", len(stream), stream)
		endObj()
		startObj()
		res := "<< /Font << /F1 " + itoa(fontHelv) + " 0 R /F2 " + itoa(fontBold) + " 0 R"
		if cjk != nil {
			res += " /F3 " + itoa(fontCJK) + " 0 R"
		}
		res += " >>"
		if len(imgs) > 0 {
			res += " /XObject <<"
			for i := range imgs {
				res += " " + imgs[i].name + " " + itoa(imgObjs[i]) + " 0 R"
			}
			res += " >>"
		}
		res += " >>"
		fmt.Fprintf(&out, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %s %s] /Resources %s /Contents %d 0 R >>\n",
			num2s(pp[pi].w), num2s(pp[pi].h), res, contentObjs[pi])
		endObj()
	}

	// 西文字体（base14 零嵌入）。
	startObj()
	out.WriteString("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>\n")
	endObj()
	startObj()
	out.WriteString("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>\n")
	endObj()

	// CJK Type0 四件套。
	glyphs := []pdfGlyph{}
	if cjk != nil {
		for r, gid := range cjk.used {
			if gid > 0 {
				glyphs = append(glyphs, pdfGlyph{gid: gid, r: r, w: cjk.advance(r)})
			}
		}
		sort.Slice(glyphs, func(i, j int) bool { return glyphs[i].gid < glyphs[j].gid })
		var wArr strings.Builder
		wArr.WriteString("[")
		for i := 0; i < len(glyphs); {
			j := i
			for j+1 < len(glyphs) && glyphs[j+1].gid == glyphs[j].gid+1 && glyphs[j+1].w == glyphs[j].w {
				j++
			}
			fmt.Fprintf(&wArr, "%d[%d]", glyphs[i].gid, int(glyphs[i].w))
			i = j + 1
		}
		wArr.WriteString("]")
		startObj()
		fmt.Fprintf(&out, "<< /Type /Font /Subtype /Type0 /BaseFont /UTCJK+Owl /Encoding /Identity-H /DescendantFonts [%d 0 R] /ToUnicode %d 0 R >>\n", cjkDesc, cjkToUni)
		endObj()
		startObj()
		fmt.Fprintf(&out, "<< /Type /Font /Subtype /CIDFontType2 /BaseFont /UTCJK+Owl /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> "+
			"/FontDescriptor %d 0 R /DW 1000 /W %s >>\n", cjkFD, wArr.String())
		endObj()
		startObj()
		fmt.Fprintf(&out, "<< /Type /FontDescriptor /FontName /UTCJK+Owl /Flags 4 /FontBBox [0 -200 1000 900] /ItalicAngle 0 /Ascent 800 /Descent -200 /CapHeight 700 /StemV 80 /FontFile2 %d 0 R >>\n", cjkFile)
		endObj()
		// FontFile2（整字体嵌入）。
		startObj()
		fmt.Fprintf(&out, "<< /Length %d /Length1 %d >>\nstream\n", len(cjk.fontRaw()), len(cjk.fontRaw()))
		out.Write(cjk.fontRaw())
		out.WriteString("\nendstream\n")
		endObj()
		startObj()
		out.WriteString(pdfToUnicode(glyphs))
		endObj()
	}

	// 图片。
	for i, im := range imgs {
		startObj()
		if im.jpeg {
			fmt.Fprintf(&out, "<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n", im.w, im.h, len(im.data))
			out.Write(im.data)
			out.WriteString("\nendstream\n")
		} else {
			var z bytes.Buffer
			zw := zlib.NewWriter(&z)
			zw.Write(im.data)
			zw.Close()
			fmt.Fprintf(&out, "<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n", im.w, im.h, z.Len())
			out.Write(z.Bytes())
			out.WriteString("\nendstream\n")
		}
		endObj()
		_ = imgObjs[i]
	}

	// Info。
	startObj()
	fmt.Fprintf(&out, "<< /Producer (owl) /Title (%s) >>\n", pdfEscapeText(firstTitle(doc)))
	endObj()

	xref := out.Len()
	total := nextObj - 1
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f\r\n", total+1)
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n\r\n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", total+1, xref)
	_, err := w.Write(out.Bytes())
	_ = infoObj
	return err
}

// pdfGlyph 为 ToUnicode/W 数组条目。
type pdfGlyph struct {
	gid int
	r   rune
	w   float64
}

// pdfToUnicode 生成 ToUnicode CMap 流对象体。
func pdfToUnicode(glyphs []pdfGlyph) string {
	var b strings.Builder
	b.WriteString("/CIDInit /ProcSet findresource begin\n12 dict begin\nbegincmap\n")
	b.WriteString("/CIDSystemInfo << /Registry (Adobe) /Ordering (UCS) /Supplement 0 >> def\n")
	b.WriteString("/CMapName /Adobe-Identity-UCS def\n/CMapType 2 def\n")
	b.WriteString("1 begincodespacerange\n<0000> <FFFF>\nendcodespacerange\n")
	const batch = 100
	for start := 0; start < len(glyphs); start += batch {
		end := start + batch
		if end > len(glyphs) {
			end = len(glyphs)
		}
		fmt.Fprintf(&b, "%d beginbfchar\n", end-start)
		for _, g := range glyphs[start:end] {
			if g.r > 0xFFFF {
				// 代理对（增补平面）。
				r := g.r - 0x10000
				fmt.Fprintf(&b, "<%04X> <D%03X DC%03X>\n", g.gid, 0x800|(r>>10), 0xDC00|(r&0x3FF))
				continue
			}
			fmt.Fprintf(&b, "<%04X> <%04X>\n", g.gid, g.r)
		}
		b.WriteString("endbfchar\n")
	}
	b.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
	return "<< /Length " + strconv.Itoa(b.Len()) + " >>\nstream\n" + b.String() + "endstream"
}

// pdfEscapeText 转义 Info 字典字符串（括号与反斜杠）。
func pdfEscapeText(s string) string {
	return strings.NewReplacer("\\", "\\\\", "(", "\\(", ")", "\\)", "\r", " ").Replace(s)
}

func itoa(v int) string { return strconv.Itoa(v) }
