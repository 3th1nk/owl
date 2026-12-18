package owl

// Scanned-page OCR: extraction/decoding of a single full-page image (O6 scope)
// and assembled recognition lines. Triggered by Parse auto mode when a page has
// no text layer (0 characters) and has a full-page image; recognized lines do
// not participate in digital-mode title/table inference.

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

// selectOCRPageImage selects input pixels for scanned-page OCR: when Analyze
// identifies a single full-page image, it uses the existing pageFullImage
// native-pixel fast path; otherwise it renders the page (handling multi-image,
// mixed text/image, Form-wrapped, JBIG2/JPX, rotated/cropped content) and
// updates the page display size (w/h and IR Page) so OCR pixel coordinates map
// linearly back into the page in the display coordinate system. If both
// analysis and rendering fail, it falls back to the original pageFullImage.
func selectOCRPageImage(pdf *syntax.Document, pageDict *syntax.Dict, opts parseOptions, w, h *float64, pgSize *Page) (iw, ih int, rgb []uint8, ok bool) {
	stats, aerr := raster.AnalyzePage(pdf, pageDict)
	if aerr == nil {
		if stats == nil || stats.Images == 0 {
			// The page draws no image (including legacy fixture behavior where
			// resources list an image but the content stream never calls Do):
			// keep existing pageFullImage behavior.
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

// rgbaToRGB3 converts an opaque RGBA bitmap to the OCR layout (row-major HxWx3 RGB).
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

// pageFullImage extracts the image XObject with the most pixels and decodes it
// to RGB (row-major HxWx3). O6 scope: DCTDecode (JPEG, decoded by stdlib
// including its CMYK/Gray output conversion) and raw bitmaps for already
// decoded filters such as FlateDecode (1/3 components or Indexed); 1bpp
// bitmaps (CCITT fax scans, already decoded at the filter layer) are expanded
// bitwise. ImageMask, CMYK bitmaps and other color spaces return false so the
// page is skipped gracefully; JBIG2/JPX filters are not decoded by the filter
// layer and fall in the same bucket.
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
			continue // ImageMask is stencil data, not a color image
		}
		iw, ih := int(toFloat(stm.Dict.Get("Width"))), int(toFloat(stm.Dict.Get("Height")))
		if iw <= 0 || ih <= 0 || iw*ih <= best || iw*ih > 1<<28 {
			continue // cap at ~268M pixels against pathological dimensions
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

// decodePageImage decodes an image stream to RGB: JPEG via stdlib, 1bpp
// expanded MSB-first, and others assembled from raw pixels produced by decoded
// filters according to the color space.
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

// colorSpaceComponents returns the component count of a color space; Indexed
// also returns the palette (entries are RGB triples; base is 1 or 3 bytes per
// entry).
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

// baseComponents returns the component count of a base color space, or 0 if unknown.
func baseComponents(name string) int {
	switch name {
	case "DeviceRGB", "RGB":
		return 3
	case "DeviceGray", "G":
		return 1
	}
	return 0
}

// filterHasDCT reports whether the filter chain contains DCTDecode (JPEG passthrough).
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

// oneBitIsWhite reports whether 1bpp sample value 1 is white. The filter layer
// normalizes BlackIs1 (default 0=black, 1=white); when the first two /Decode
// entries are 1, 0, invert the result.
func oneBitIsWhite(pdf *syntax.Document, dict *syntax.Dict) bool {
	white := !syntax.BlackIs1(dict, pdf.Resolve)
	if arr, ok := pdf.Resolve(dict.Get("Decode")).(syntax.Array); ok && len(arr) >= 2 && toFloat(arr[0]) != 0 {
		white = !white
	}
	return white
}

// oneBitToRGB expands a 1bpp bitmap (MSB-first, rows padded to bytes) to RGB.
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

// imageToRGB converts a stdlib-decoded image to HxWx3 RGB.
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

// grayToRGB replicates a 1-component bitmap into RGB.
func grayToRGB(data []uint8) []uint8 {
	out := make([]uint8, len(data)*3)
	for i, g := range data {
		j := i * 3
		out[j], out[j+1], out[j+2] = g, g, g
	}
	return out
}

// indexedToRGB looks up palette entries to RGB; out-of-range indices (spec
// violation) use the last entry.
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

// ocrLinesToAssembly converts OCR recognition lines to assembly lines: pixel
// coordinates map to user space (origin bottom-left) by image/page size
// ratios, with Y at the line center. Empty text lines are skipped, so the ols
// index for each assembly line is also returned (used to locate inline
// formulas from the original line boxes).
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
			size = ph / 40 // fallback font size proportional to page when height is unavailable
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

// ocrLine projects an OCR recognition line into the body layer with provenance
// pdf.part=ocr. class is the layout region category (empty string = layout
// model not injected): furniture classes go to the furniture layer, title
// classes become LabelTitle (doc_title L1 / paragraph_title L2), and the rest
// are body text.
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

// ocrAssembleRegions classifies OCR lines by layout region and sorts them by
// the region reading-order pair. It returns a class slice parallel to lines
// (empty string = no matching region), region indices, and the original OCR
// line index for each assembly line. If any line is uncovered by all regions,
// the whole page falls back to original line order (keeping class routing);
// region reading order is enabled only on full coverage -- the layout model
// nearly covers text pages, while uncovered pages are mostly figure pages,
// where order degradation is safe.
func ocrAssembleRegions(ols []OCRLine, regions []LayoutRegion, pw, ph float64, iw, ih int, page int) ([]assemble.Line, []string, []int, []int) {
	lines, olsIdx := ocrLinesToAssembly(ols, pw, ph, iw, ih, page)
	classes, regionIdx, orderA, orderB, covered := ocrRouteRegions(ols, olsIdx, regions)
	if covered < len(lines) {
		return lines, classes, regionIdx, olsIdx // not fully covered: keep original line order (class routing still active)
	}
	out, outClass, outRegion, outIdx := ocrOrderLines(lines, classes, regionIdx, olsIdx, orderA, orderB)
	return out, outClass, outRegion, outIdx
}

// ocrRouteRegions matches layout regions by line center (image pixel
// coordinates): a line belongs to the region containing its center. Returns
// each line's region class, region index, the region's reading-order pair, and
// the number of covered lines.
func ocrRouteRegions(ols []OCRLine, olsIdx []int, regions []LayoutRegion) (classes []string, regionIdx []int, orderA, orderB []float64, covered int) {
	n := len(olsIdx)
	classes = make([]string, n)
	regionIdx = make([]int, n)
	orderA = make([]float64, n)
	orderB = make([]float64, n)
	// Lines without a matched region get region index -1 (default 0 would
	// misassign them to region 0).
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

// ocrOrderLines reorders lines by region reading-order pair: (orderA
// ascending, orderB descending), preserving original line order within a group.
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

// tableData converts an assembled table's logical grid into IR table data
// (newlines within cells folded to spaces).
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

// ocrFormula is a recognition result of a layout formula region: a box in image
// pixel coordinates plus LaTeX text.
type ocrFormula struct {
	box   [4]float64
	latex string
}

// ocrBlock is a block payload on the OCR path: a layout formula region or a
// layout table region. top is the top edge in Y-down page coordinates, used to
// interleave with text lines in reading order.
type ocrBlock struct {
	top   float64
	form  *ocrFormula
	table *assemble.Table
}

// ocrPageBlocks collects a page's formula and table blocks, sorted by top edge
// (stable). When table coordinates are in PDF user space (Y up), top is
// computed as pageH-Y1; when yDown is true, table coordinates are already
// Y-down pixel coordinates (native image path), so take Y0 directly.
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

// ocrBlock projects one OCR-path block: formula regions emit a LabelFormula
// node, table regions emit a table node.
func (p *pdfProjector) ocrBlock(b ocrBlock, iw, ih int) {
	switch {
	case b.form != nil:
		p.formulaRegion(b.form.box, b.form.latex, iw, ih)
	case b.table != nil:
		p.table(b.table)
	}
}

// formulaRegion projects a layout formula region to a LabelFormula node. box is
// in image pixel coordinates and converted to user space (Y flipped, top-left
// origin, matching the BBox convention); LaTeX is stored in Node.Text.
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
