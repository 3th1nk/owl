package owl

// 图片格式后端：JPEG/PNG/GIF/BMP/TIFF/WebP 解码后按页走 OCR，识别行
// 投影正文层。图片天然无文本层，必须经 owl.WithOCR 注入引擎，未注入时
// 报错——整份内容就是图像，静默输出空文档只会误导下游。
// 像素转换与溯源装配复用 PDF 扫描页路径（backend_pdf_ocr.go）。
// 支持 JPEG EXIF 方向（1–8）、TIFF 方向与多帧 TIFF（每主帧一页，自动跳过
// 缩略图子帧）；GIF 取首帧。

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"strconv"
	"strings"

	_ "image/gif" // 注册解码器
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/3th1nk/owl/internal/pdf/assemble"
)

// maxTIFFPages 限制多帧 TIFF 的最大页数，防止畸形或环状 IFD 耗尽资源。
const maxTIFFPages = 10000

// imageFrame 表示单帧已解码图像及其 EXIF/TIFF 方向标记（1–8）。
type imageFrame struct {
	img    image.Image
	orient int
}

// parseImage 解码图片并经 OCR 产出文档（多帧 TIFF 产出多页，其余单页）。
// 页面尺寸单位为像素；溯源 BBox 为像素坐标（原点左上），与 PDF 路径的底部
// 原点用户空间不同。注入版面模型（owl.WithLayout）后按版面区域路由类别、
// 标题与阅读序，并接入表格结构识别与公式识别——与 PDF 扫描页同款能力。
func parseImage(ctx context.Context, doc *Document, data []byte, o parseOptions) error {
	if o.ocr == nil {
		return fmt.Errorf("owl: image format requires an OCR engine (inject via owl.WithOCR)")
	}
	frames, format, err := decodeImageFrames(ctx, data)
	if err != nil {
		return fmt.Errorf("owl: decode image: %w", err)
	}
	doc.Source.MIME = "image/" + format

	for pageIdx, fr := range frames {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		w, h := fr.img.Bounds().Dx(), fr.img.Bounds().Dy()
		rgb, ok := imageToRGB(fr.img)
		if !ok {
			return fmt.Errorf("owl: invalid image dimensions")
		}
		w, h, rgb = orientRGB(w, h, rgb, fr.orient)
		doc.Pages = append(doc.Pages, Page{Width: float64(w), Height: float64(h)})

		ols, err := o.ocr.RecognizePage(w, h, rgb)
		if err != nil {
			return fmt.Errorf("owl: image OCR: %w", err)
		}
		pageNum := pageIdx + 1

		// 版面模型：区域路由、标题升级与阅读序
		var regions []LayoutRegion
		if o.layout != nil {
			regions, err = o.layout.RecognizeLayoutPage(w, h, rgb)
			if err != nil {
				return fmt.Errorf("owl: image layout: %w", err)
			}
		}
		lines, olsIdx := ocrLinesToAssemblyPix(ols, pageNum, w, h)
		classes, regionIdx, orderA, orderB, covered := ocrRouteRegions(ols, olsIdx, regions)
		if covered > 0 && covered == len(lines) {
			lines, classes, regionIdx, olsIdx = ocrOrderLines(lines, classes, regionIdx, olsIdx, orderA, orderB)
		}

		// 版面表格区域 → 表格结构识别（SLANet）
		tables, tableRegions := imageTables(o, regions, w, h, rgb, ols)
		// 版面公式区域 → 公式识别（独立公式块 + 行内公式替换）
		forms, formRegions := imageFormulas(o, regions, w, h, rgb, ols, olsIdx, lines)

		// 投影：块（公式/表格）与文本行按顶边混排
		blocks := ocrPageBlocks(forms, tables, float64(h), h, true)
		bi := 0
		lineNum := 0
		for li, ln := range lines {
			ri := regionIdx[li]
			if ri >= 0 && (tableRegions[ri] || formRegions[ri]) {
				continue // 已按表格/公式块投影
			}
			if ri >= 0 && ri < len(regions) && regions[ri].Class == "table" {
				classes[li] = "" // 表格区域未出表：行回退正文
			}
			lineTop := ln.Y - ln.Size*0.8
			for bi < len(blocks) && blocks[bi].top <= lineTop {
				projectImageBlock(doc, blocks[bi], pageNum)
				bi++
			}
			lineNum++
			cls := ""
			if li < len(classes) {
				cls = classes[li]
			}
			projectImageLine(doc, ln, cls, ols[olsIdx[li]], pageNum, lineNum)
		}
		for ; bi < len(blocks); bi++ {
			projectImageBlock(doc, blocks[bi], pageNum)
		}
	}
	return nil
}

// imageTables 识别版面表格区域的逻辑网格。返回表格块与"已出表的区域下标"
// 集合（集合内的行不进文本流）。
func imageTables(o parseOptions, regions []LayoutRegion, w, h int, rgb []uint8, ols []OCRLine) ([]*assemble.Table, map[int]bool) {
	out := map[int]bool{}
	tr, ok := o.layout.(TableRecognizer)
	if !ok {
		return nil, out
	}
	var tables []*assemble.Table
	for ri, r := range regions {
		if r.Class != "table" || r.Box[2]-r.Box[0] < 80 || r.Box[3]-r.Box[1] < 80 {
			continue
		}
		cells, err := tr.RecognizeTableRegion(w, h, rgb, r.Box, ols)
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
		tables = append(tables, &assemble.Table{
			X0: r.Box[0], X1: r.Box[2], Y0: r.Box[1], Y1: r.Box[3], Cells: grid,
		})
		out[ri] = true
	}
	return tables, out
}

// imageFormulas 识别版面公式区域：独立公式块（display_formula）与行内公式
// （inline_formula 写回行文本）。返回公式块与"已出公式的区域下标"集合。
func imageFormulas(o parseOptions, regions []LayoutRegion, w, h int, rgb []uint8, ols []OCRLine, olsIdx []int, lines []assemble.Line) ([]ocrFormula, map[int]bool) {
	out := map[int]bool{}
	fr, ok := o.formula.(FormulaRecognizer)
	if !ok || o.formula == nil {
		return nil, out
	}
	var forms []ocrFormula
	for ri, r := range regions {
		if r.Class != "display_formula" || r.Score < 0.4 {
			continue
		}
		if r.Box[2]-r.Box[0] < 24 || r.Box[3]-r.Box[1] < 12 {
			continue
		}
		latex, err := fr.RecognizeFormulaRegion(w, h, rgb, r.Box)
		if err != nil || latex == "" {
			continue // 识别失败：区域行保留正文兜底
		}
		// 相容性守卫：识别结果与画面字符无关（模型幻觉）时保留原 OCR 文本
		if tr, ok := o.ocr.(TextRegionRecognizer); ok {
			if ftext, terr := tr.RecognizeTextRegion(w, h, rgb, r.Box); terr == nil && ftext != "" {
				if !formulaConsistent(ftext, latex) {
					continue
				}
			}
		}
		forms = append(forms, ocrFormula{box: r.Box, latex: latex})
		out[ri] = true
	}
	// 行内公式：公式 LaTeX 写回行文本中该区域的字符
	if tr, ok := o.ocr.(TextRegionRecognizer); ok {
		ocrInlineFormula(inlineFormulaCtx{
			ols: ols, olsIdx: olsIdx, lines: lines,
			regions: regions, w: w, h: h, rgb: rgb,
			formula: o.formula, text: tr,
		})
	}
	return forms, out
}

// projectImageLine 投影图片页的 OCR 行为节点：家具类进家具层，标题类升
// 标题，其余正文。溯源 BBox 为像素坐标（原点左上）。
func projectImageLine(doc *Document, ln assemble.Line, class string, ol OCRLine, pageNum, lineNum int) {
	text := strings.TrimSpace(ln.Text)
	if text == "" {
		return
	}
	id := doc.NewNode()
	n := doc.Node(id)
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
	n.Text = text
	n.Attrs = Attrs{"image.part": "ocr"}
	if class != "" {
		n.Attrs["layout.class"] = class
	}
	x0, x1, y0, y1 := polyBBox(ol.Poly)
	n.Prov = []Provenance{{
		Page:     pageNum,
		BBox:     &Rect{X0: x0, Y0: y0, X1: x1, Y1: y1},
		Locators: []Locator{{Kind: LocatorLine, Value: strconv.Itoa(lineNum)}},
	}}
	doc.AddChild(doc.Root, id)
}

// projectImageBlock 投影图片页的块级节点：公式区域出 LabelFormula，表格
// 区域出 LabelTable。溯源 BBox 为像素坐标（原点左上）。
func projectImageBlock(doc *Document, b ocrBlock, pageNum int) {
	switch {
	case b.form != nil:
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelFormula
		n.Text = b.form.latex
		n.Attrs = Attrs{"image.part": "ocr", "layout.class": "display_formula"}
		n.Prov = []Provenance{{
			Page: pageNum,
			BBox: &Rect{X0: b.form.box[0], Y0: b.form.box[1], X1: b.form.box[2], Y1: b.form.box[3]},
		}}
		doc.AddChild(doc.Root, id)
	case b.table != nil:
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelTable
		n.Table = tableData(b.table.Cells)
		n.Prov = []Provenance{{
			Page: pageNum,
			BBox: &Rect{X0: b.table.X0, Y0: b.table.Y0, X1: b.table.X1, Y1: b.table.Y1},
		}}
		doc.AddChild(doc.Root, id)
	}
}

// ocrLinesToAssemblyPix 把 OCR 识别行转为装配行，坐标留在图像像素空间
// （Y 向下，原点左上）——原生图片路径的页面坐标即像素，与 PDF 用户空间
// （Y 向上）不同。
func ocrLinesToAssemblyPix(ols []OCRLine, page, pw, ph int) ([]assemble.Line, []int) {
	out := make([]assemble.Line, 0, len(ols))
	idx := make([]int, 0, len(ols))
	for i, ol := range ols {
		text := strings.TrimSpace(ol.Text)
		if text == "" {
			continue
		}
		x0, x1, y0, y1 := polyBBox(ol.Poly)
		size := y1 - y0
		if size <= 0 {
			size = 1
		}
		out = append(out, assemble.Line{
			Text:       text,
			X0:         x0,
			X1:         x1,
			Y:          (y0 + y1) / 2,
			Size:       size,
			Page:       page,
			PageWidth:  float64(pw),
			PageHeight: float64(ph),
		})
		idx = append(idx, i)
	}
	return out, idx
}

// decodeImageFrames 解码单帧或多帧（TIFF）图像，并返回子格式名与每帧方向。
func decodeImageFrames(ctx context.Context, data []byte) ([]imageFrame, string, error) {
	if frames, ok, err := decodeTIFFFrames(ctx, data); ok {
		return frames, "tiff", err
	}
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	orient := 1
	if format == "jpeg" {
		orient = jpegEXIFOrientation(data)
	}
	return []imageFrame{{img: img, orient: orient}}, format, nil
}

// tiffIFD 记录单个 TIFF IFD 的偏移与元数据。
type tiffIFD struct {
	offset uint32
	orient int
	thumb  bool
}

// decodeTIFFFrames 识别标准 TIFF 容器并逐帧解码全部主帧（x/image/tiff 缺省
// 只读首帧，此处按 IFD 链表遍历并通过零拷贝 ReaderAt 覆写头内首个 IFD 偏移
// 逐帧解码）。非 TIFF 数据返回 ok=false，交由 image.Decode 常规分发。
func decodeTIFFFrames(ctx context.Context, data []byte) ([]imageFrame, bool, error) {
	bo, firstOff, ok := parseTIFFHeader(data)
	if !ok {
		return nil, false, nil
	}
	ifds := scanTIFFIFDs(data, bo, firstOff)
	if len(ifds) == 0 {
		// 畸形 TIFF 交给标准解码路径报告具体错误。
		img, err := tiff.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, true, err
		}
		return []imageFrame{{img: img, orient: 1}}, true, nil
	}

	// 若同时存在主图像与缩略图（NewSubfileType bit 0），过滤缩略图防重复 OCR。
	hasMain := false
	for _, d := range ifds {
		if !d.thumb {
			hasMain = true
			break
		}
	}

	var frames []imageFrame
	for _, d := range ifds {
		if hasMain && d.thumb {
			continue
		}
		if err := ctxErr(ctx); err != nil {
			return nil, true, err
		}
		r := newTIFFFrameReader(data, bo, d.offset)
		img, err := tiff.Decode(r)
		if err != nil {
			return nil, true, err
		}
		frames = append(frames, imageFrame{img: img, orient: d.orient})
	}
	return frames, true, nil
}

// parseTIFFHeader 解析 Classic TIFF 8 字节文件头（II*\x00 或 MM\x00*）。
func parseTIFFHeader(data []byte) (binary.ByteOrder, uint32, bool) {
	if len(data) < 8 {
		return nil, 0, false
	}
	var bo binary.ByteOrder
	switch {
	case bytes.HasPrefix(data, []byte("II*\x00")):
		bo = binary.LittleEndian
	case bytes.HasPrefix(data, []byte("MM\x00*")):
		bo = binary.BigEndian
	default:
		return nil, 0, false
	}
	return bo, bo.Uint32(data[4:8]), true
}

// scanTIFFIFDs 遍历 TIFF IFD 链表，提取每帧的偏移、Orientation 与缩略图标记；
// 带已访问偏移集剪枝环状链表并限制最大页数。
func scanTIFFIFDs(data []byte, bo binary.ByteOrder, firstOff uint32) []tiffIFD {
	seen := map[uint32]bool{}
	var out []tiffIFD
	off := firstOff
	for off != 0 && len(out) < maxTIFFPages {
		if seen[off] {
			break
		}
		seen[off] = true
		orient, thumb, nextOff, ok := readTIFFIFD(data, bo, uint64(off))
		if !ok {
			break
		}
		out = append(out, tiffIFD{offset: off, orient: orient, thumb: thumb})
		off = nextOff
	}
	return out
}

// readTIFFIFD 解析单个 IFD 的 Orientation（0x0112）、NewSubfileType（0x00FE）
// 与下一 IFD 偏移。
func readTIFFIFD(data []byte, bo binary.ByteOrder, off uint64) (orient int, thumb bool, nextOff uint32, ok bool) {
	orient = 1
	nData := uint64(len(data))
	if off < 8 || off+2 > nData {
		return 1, false, 0, false
	}
	count := uint64(bo.Uint16(data[off : off+2]))
	entriesStart := off + 2
	// TIFF 6.0 要求每个 IFD 至少包含 1 个条目，并防止恶意 count 导致乘法溢出。
	if count == 0 || count > (nData-entriesStart)/12 {
		return 1, false, 0, false
	}
	entriesEnd := entriesStart + count*12
	for i := uint64(0); i < count; i++ {
		e := data[entriesStart+i*12 : entriesStart+(i+1)*12]
		tag := bo.Uint16(e[0:2])
		typ := bo.Uint16(e[2:4])
		cnt := bo.Uint32(e[4:8])
		switch tag {
		case 0x0112: // Orientation (SHORT, 1..8)
			if typ == 3 && cnt >= 1 {
				var v uint16
				if cnt <= 2 {
					v = bo.Uint16(e[8:10])
				} else {
					valOff := uint64(bo.Uint32(e[8:12]))
					if valOff+2 <= nData {
						v = bo.Uint16(data[valOff : valOff+2])
					}
				}
				if v >= 1 && v <= 8 {
					orient = int(v)
				}
			}
		case 0x00FE: // NewSubfileType (LONG/SHORT, bit 0 = reduced-resolution)
			if cnt >= 1 {
				var v uint32
				switch typ {
				case 4:
					v = bo.Uint32(e[8:12])
				case 3:
					v = uint32(bo.Uint16(e[8:10]))
				}
				if v&1 != 0 {
					thumb = true
				}
			}
		}
	}
	if entriesEnd+4 <= nData {
		nextOff = bo.Uint32(data[entriesEnd : entriesEnd+4])
	}
	return orient, thumb, nextOff, true
}

// tiffFrameReader 零拷贝包装原始 TIFF 字节流，仅将头内 bytes 4..7 的
// firstIFDOffset 替换为目标帧偏移，使 x/image/tiff 可直接解码任意一帧。
type tiffFrameReader struct {
	data   []byte
	header [8]byte
	pos    int64
}

func newTIFFFrameReader(data []byte, bo binary.ByteOrder, ifdOffset uint32) *tiffFrameReader {
	r := &tiffFrameReader{data: data}
	copy(r.header[:], data[:8])
	bo.PutUint32(r.header[4:8], ifdOffset)
	return r
}

func (r *tiffFrameReader) Read(p []byte) (int, error) {
	n, err := r.ReadAt(p, r.pos)
	r.pos += int64(n)
	return n, err
}

func (r *tiffFrameReader) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, io.ErrUnexpectedEOF
	}
	if off >= int64(len(r.data)) {
		return 0, io.EOF
	}
	n := 0
	if off < 8 {
		copied := copy(p, r.header[off:])
		n += copied
		off += int64(copied)
	}
	if n < len(p) && off < int64(len(r.data)) {
		n += copy(p[n:], r.data[off:])
	}
	if n < len(p) {
		return n, io.EOF
	}
	return n, nil
}

// jpegEXIFOrientation 从 JPEG APP1（"Exif\x00\x00"）的 TIFF IFD0 读取
// Orientation 标签（0x0112，取值 1–8）。无 EXIF 或畸形段返回 1（不旋转）。
func jpegEXIFOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	pos := 2
	for pos < len(data) {
		if data[pos] != 0xFF {
			return 1
		}
		for pos < len(data) && data[pos] == 0xFF {
			pos++
		}
		if pos >= len(data) {
			return 1
		}
		marker := data[pos]
		pos++
		// EOI / SOS：之后进入扫描压缩数据，停止查找段头。
		if marker == 0xD9 || marker == 0xDA {
			return 1
		}
		// 独立无长度标记（TEM / RST0–RST7 / SOI）。
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD8) {
			continue
		}
		if pos+2 > len(data) {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(data) {
			return 1
		}
		if marker == 0xE1 && segLen >= 2+6+8 {
			payload := data[pos+2 : pos+segLen]
			if bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
				tiffData := payload[6:]
				if bo, firstOff, ok := parseTIFFHeader(tiffData); ok {
					if orient, _, _, ok := readTIFFIFD(tiffData, bo, uint64(firstOff)); ok && orient >= 1 && orient <= 8 {
						return orient
					}
				}
			}
		}
		pos += segLen
	}
	return 1
}

// orientRGB 按 EXIF/TIFF Orientation（1–8）变换 RGB24 像素缓冲，返回
// 校正后的宽、高与像素切片。orient=1 或非法值原样返回零拷贝。
func orientRGB(w, h int, rgb []uint8, orient int) (int, int, []uint8) {
	if orient <= 1 || orient > 8 || w <= 0 || h <= 0 || len(rgb) < w*h*3 {
		return w, h, rgb
	}
	dw, dh := w, h
	if orient >= 5 {
		dw, dh = h, w
	}
	dst := make([]uint8, dw*dh*3)
	for dy := 0; dy < dh; dy++ {
		for dx := 0; dx < dw; dx++ {
			var sx, sy int
			switch orient {
			case 2: // 水平翻转
				sx, sy = w-1-dx, dy
			case 3: // 旋转 180°
				sx, sy = w-1-dx, h-1-dy
			case 4: // 垂直翻转
				sx, sy = dx, h-1-dy
			case 5: // 主对角线转置
				sx, sy = dy, dx
			case 6: // 顺时针 90°
				sx, sy = dy, h-1-dx
			case 7: // 反对角线转置
				sx, sy = w-1-dy, h-1-dx
			case 8: // 逆时针 90°（顺时针 270°）
				sx, sy = w-1-dy, dx
			}
			si := (sy*w + sx) * 3
			di := (dy*dw + dx) * 3
			dst[di] = rgb[si]
			dst[di+1] = rgb[si+1]
			dst[di+2] = rgb[si+2]
		}
	}
	return dw, dh, dst
}
