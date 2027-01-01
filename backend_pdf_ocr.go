package owl

// Scanned-page OCR: extraction/decoding of a single full-page image (O6 scope)
// and assembled recognition lines. Triggered by Parse auto mode when a page has
// no text layer (0 characters) and has a full-page image; recognized lines do
// not participate in digital-mode title/table inference. WithOCR also routes
// pages whose text-layer decode is broken at page scale to the same pipeline
// (pageTextLayerBroken).

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/3th1nk/owl/internal/pdf/assemble"
	"github.com/3th1nk/owl/internal/pdf/interpret"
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
// It also returns the render degradation warnings and the analyze-mode drawing
// statistics (nil when analysis failed), for parse diagnostics.
func selectOCRPageImage(pdf *syntax.Document, pageDict *syntax.Dict, opts parseOptions, w, h *float64, pgSize *Page) (iw, ih int, rgb []uint8, ok bool, warns map[string]int, stats *raster.PageStats) {
	stats, aerr := raster.AnalyzePage(pdf, pageDict)
	if aerr == nil {
		if stats == nil || stats.Images == 0 {
			// The page draws no image (including legacy fixture behavior where
			// resources list an image but the content stream never calls Do):
			// keep existing pageFullImage behavior.
			if fw, fh, fpix, fok := pageFullImage(pdf, pageDict); fok {
				return fw, fh, fpix, true, nil, stats
			}
			return 0, 0, nil, false, nil, stats
		}
		if stats.SimpleFullImage() {
			if fw, fh, fpix, fok := pageFullImage(pdf, pageDict); fok {
				return fw, fh, fpix, true, nil, stats
			}
		}
		pg, rerr := raster.RenderPage(pdf, pageDict, raster.Options{DPI: opts.renderDPI, Context: pdf.Context()})
		if rerr == nil && pg != nil && pg.Image != nil {
			*w, *h = pg.PageW, pg.PageH
			*pgSize = Page{Width: pg.PageW, Height: pg.PageH}
			return pg.Width, pg.Height, rgbaToRGB3(pg.Image), true, pg.Warnings, stats
		}
	}
	if fw, fh, fpix, fok := pageFullImage(pdf, pageDict); fok {
		return fw, fh, fpix, true, nil, stats
	}
	return 0, 0, nil, false, nil, stats
}

// boxToPageRect maps a pixel-coordinate layout box (x1,y1,x2,y2 in the OCR
// image) to a page-local pt rectangle (top-left origin, y down), matching the
// OCR table projection math.
func boxToPageRect(box [4]float64, sx, sy float64, pageH float64) *Rect {
	return &Rect{
		X0: box[0] * sx,
		X1: box[2] * sx,
		Y0: pageH - box[3]*sy,
		Y1: pageH - box[1]*sy,
	}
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
			CenterY:   true,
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
	p.resetList()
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
// line index for each assembly line. A line outside every region stays body
// text and is ordered with its nearest region, so one stray label (a chart
// axis value just outside its chart box) does not discard the model's reading
// order for the whole page.
func ocrAssembleRegions(ols []OCRLine, regions []LayoutRegion, pw, ph float64, iw, ih int, page int) ([]assemble.Line, []string, []int, []int) {
	lines, olsIdx := ocrLinesToAssembly(ols, pw, ph, iw, ih, page)
	classes, regionIdx, orderA, orderB, covered := ocrRouteRegions(ols, olsIdx, regions)
	if layoutDebugEnabled {
		fmt.Printf("[dbg] layout coverage: %d/%d lines\n", covered, len(lines))
	}
	out, outClass, outRegion, outIdx := ocrOrderLines(lines, classes, regionIdx, olsIdx, orderA, orderB)
	return out, outClass, outRegion, outIdx
}

// ocrRouteRegions matches layout regions by line center (image pixel
// coordinates): a line belongs to the region containing its center. Returns
// each line's region class, region index, the region's reading-order pair, and
// the number of covered lines. A line outside every region keeps an empty
// class and index -1 but takes the reading-order pair of its nearest region.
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
		ri := -1
		for i, r := range regions {
			if regionContains(r, cx, cy) {
				ri = i
				break
			}
		}
		if ri < 0 {
			// Outside every region: body text (region index stays -1), ordered
			// with the nearest region by center-to-box distance.
			best := math.Inf(1)
			for i, r := range regions {
				if d := regionDistance(r, cx, cy); d < best {
					best, ri = d, i
				}
			}
			if ri >= 0 {
				orderA[li], orderB[li] = regions[ri].OrderA, regions[ri].OrderB
			}
			continue
		}
		r := regions[ri]
		classes[li] = r.Class
		regionIdx[li] = ri
		orderA[li] = r.OrderA
		orderB[li] = r.OrderB
		covered++
	}
	return
}

// regionDistance returns the squared distance from point (x,y) to the region's
// AABB (zero inside).
func regionDistance(r LayoutRegion, x, y float64) float64 {
	dx := math.Max(0, math.Max(r.Box[0]-x, x-r.Box[2]))
	dy := math.Max(0, math.Max(r.Box[1]-y, y-r.Box[3]))
	return dx*dx + dy*dy
}

// regionContains reports whether point (x,y) falls in the region: the
// quadrilateral for quad-predicting models (LayoutRegion.Poly non-zero), the
// AABB otherwise.
func regionContains(r LayoutRegion, x, y float64) bool {
	if r.Poly == ([4][2]float64{}) {
		return x >= r.Box[0] && x <= r.Box[2] && y >= r.Box[1] && y <= r.Box[3]
	}
	return pointInQuad(r.Poly, x, y)
}

// pointInQuad is an even-odd ray-cast test against the four corners.
func pointInQuad(q [4][2]float64, x, y float64) bool {
	inside := false
	for i := 0; i < 4; i++ {
		a, b := q[i], q[(i+1)%4]
		if (a[1] > y) != (b[1] > y) {
			if x < a[0]+(b[0]-a[0])*(y-a[1])/(b[1]-a[1]) {
				inside = !inside
			}
		}
	}
	return inside
}

// applyDigitalLayout routes digitally-assembled lines through the injected
// layout model: the page is rendered at the OCR render DPI, regions are
// detected, and each line's mapped centroid picks its region class (the same
// point-in-region rule as the scanned path). On full coverage the page is
// reordered by the regions' reading-order keys; partial coverage keeps the
// native assembly order, which is already column-aware, where the scanned
// path falls back to a plain OCR line order and therefore also orders
// partial pages (ocrAssembleRegions).
// Layout is an enhancement on this path: render or inference failures keep the
// original assembly (classes nil), unlike the scanned path where OCR is the
// only text source. Returns the possibly reordered lines and per-line region
// classes aligned with them.
// applyDigitalLayout routes a digital page's assembled lines through the
// layout model (render + region routing + reading-order reorder). ctx may be
// nil; when canceled it returns early — the caller must check ctxErr before
// using the truncated result.
func applyDigitalLayout(ctx context.Context, pdf *syntax.Document, pageDict *syntax.Dict, opts parseOptions, lines []assemble.Line, pw, ph float64) ([]assemble.Line, []string) {
	if err := ctx.Err(); err != nil {
		return lines, nil
	}
	pg, err := raster.RenderPage(pdf, pageDict, raster.Options{DPI: opts.renderDPI, Context: pdf.Context()})
	if err != nil || pg == nil || pg.Image == nil {
		if layoutDebugEnabled {
			fmt.Println("[dbg] digital layout: page render failed:", err)
		}
		return lines, nil
	}
	iw, ih := pg.Width, pg.Height
	rgb := rgbaToRGB3(pg.Image)
	regions, err := opts.layout.RecognizeLayoutPage(ctx, iw, ih, rgb)
	if err != nil {
		// Region-detection failure degrades to plain line assembly — but a
		// cancellation is not a detection failure; the caller's ctxErr check
		// turns it into an abort.
		if layoutDebugEnabled {
			fmt.Println("[dbg] digital layout: region detect failed:", err)
		}
		return lines, nil
	}
	// Synthesize OCR lines in image pixels for the shared region routing:
	// line Y is the center in page units (y up), Poly maps the line's AABB.
	sx, sy := float64(iw)/pw, float64(ih)/ph
	ols := make([]OCRLine, len(lines))
	idx := make([]int, len(lines))
	for i, ln := range lines {
		half := ln.Size / 2
		cyTop := (ph - (ln.Y + half)) * sy
		cyBot := (ph - (ln.Y - half)) * sy
		ols[i] = OCRLine{Poly: [4][2]float64{
			{ln.X0 * sx, cyTop}, {ln.X1 * sx, cyTop}, {ln.X1 * sx, cyBot}, {ln.X0 * sx, cyBot},
		}, Text: ln.Text}
		idx[i] = i
	}
	classes, regionIdx, orderA, orderB, covered := ocrRouteRegions(ols, idx, regions)
	if covered < len(lines) {
		return lines, classes // not fully covered: keep original line order (class routing still active)
	}
	out, outClass, _, _ := ocrOrderLines(lines, classes, regionIdx, idx, orderA, orderB)
	return out, outClass
}

// applyLayoutClasses anchors digital-page classification from the layout
// model's region classes (applyDigitalLayout): doc_title/paragraph_title
// become titles (level 1/2); furniture classes become header/footer kinds when
// position/repetition did not already claim the line. Applied right after
// Classify and before structure-tree/outline anchoring, so the canonical
// sources still win; promotion-only -- heuristic titles are not demoted.
// Reports whether any anchoring took effect; on effect DocTitle is recomputed
// the same way ApplyStructLevels does (first title of the smallest level).
func applyLayoutClasses(classified [][]assemble.ClassifiedLine, digClasses [][]string) bool {
	anchored := false
	for pi := range classified {
		if applyLayoutClassesPage(classified[pi], digClasses[pi]) {
			anchored = true
		}
	}
	if !anchored {
		return false
	}
	minLvl := 1 << 30
	for _, lines := range classified {
		for _, cl := range lines {
			if cl.Kind == assemble.KindTitle && cl.Level > 0 && cl.Level < minLvl {
				minLvl = cl.Level
			}
		}
	}
	assigned := false
	for _, lines := range classified {
		for li := range lines {
			cl := &lines[li]
			cl.DocTitle = false
			if !assigned && cl.Kind == assemble.KindTitle && cl.Level == minLvl {
				cl.DocTitle = true
				assigned = true
			}
		}
	}
	return true
}

// applyLayoutClassesPage applies layout region classes to one page's
// classified lines and reports whether any title anchoring took effect.
func applyLayoutClassesPage(lines []assemble.ClassifiedLine, classes []string) bool {
	if len(classes) == 0 || len(classes) != len(lines) {
		return false
	}
	anchored := false
	for i := range lines {
		switch classes[i] {
		case "doc_title":
			lines[i].Kind, lines[i].Level = assemble.KindTitle, 1
			anchored = true
		case "paragraph_title":
			lines[i].Kind, lines[i].Level = assemble.KindTitle, 2
			anchored = true
		case "header", "footer", "number", "aside_text", "header_image", "footer_image":
			if lines[i].Kind == assemble.KindBody {
				if classes[i] == "footer" {
					lines[i].Kind = assemble.KindFooter
				} else {
					lines[i].Kind = assemble.KindHeader
				}
			}
		}
	}
	return anchored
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
				Header:  tc.Header,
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

// ocrPic is a cropped layout region (image/chart/seal) on the OCR path: the
// region cropped from the page pixels, PNG-encoded into the media store, with
// its bbox already in page units (top origin -- the same Prov space as other
// OCR-path nodes).
type ocrPic struct {
	bbox     Rect
	class    string
	mediaIdx int
}

// ocrBlock is a block payload on the OCR path: a layout formula region, a
// layout table region, or a cropped image/chart/seal region. top is the top
// edge in Y-down page coordinates, used to interleave with text lines in
// reading order.
type ocrBlock struct {
	top   float64
	form  *ocrFormula
	table *assemble.Table
	pic   *ocrPic
}

// ocrPageBlocks collects a page's formula, table and crop blocks, sorted by
// top edge (stable). When table coordinates are in PDF user space (Y up), top
// is computed as pageH-Y1; when yDown is true, table coordinates are already
// Y-down pixel coordinates (native image path), so take Y0 directly.
func ocrPageBlocks(forms []ocrFormula, tables []*assemble.Table, pics []ocrPic, pageH float64, ih int, yDown bool) []ocrBlock {
	out := make([]ocrBlock, 0, len(forms)+len(tables)+len(pics))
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
	for i := range pics {
		out = append(out, ocrBlock{top: pics[i].bbox.Y0, pic: &pics[i]})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].top < out[b].top })
	return out
}

// ocrBlock projects one OCR-path block: formula regions emit a LabelFormula
// node, table regions emit a table node, cropped regions emit a picture node.
func (p *pdfProjector) ocrBlock(b ocrBlock, iw, ih int) {
	switch {
	case b.pic != nil:
		appendCropPicture(p.doc, b.pic, p.pageNum)
	case b.form != nil:
		p.formulaRegion(b.form.box, b.form.latex, iw, ih)
	case b.table != nil:
		p.table(b.table, nil) // scanned tables carry no cell geometry: no cell attribution
	}
}

// cropRegionClasses are the layout classes cropped from page pixels on the
// OCR path (body-layer visual content; header/footer images are furniture).
var cropRegionClasses = map[string]bool{"image": true, "chart": true, "seal": true}

// cropRegionMinSide is the minimum crop width/height in pixels; slivers below
// it are detection noise.
const cropRegionMinSide = 16

// cropRegionMedia crops image/chart/seal layout regions out of the rendered
// page pixels (scanned pages and image-format input), PNG-encodes each into
// the media store, and returns the pending picture payloads sorted by top edge
// (bbox in page units). Regions covering ~95% of the page are the scan itself
// and are skipped (a whole-page crop would duplicate the page). Same opt-in as
// the digital image extraction: WithPDFMedia plus a resource store.
func cropRegionMedia(doc *Document, ctx context.Context, store ResourceStore, iw, ih int, rgb []uint8, regions []LayoutRegion, pageW, pageH float64, pageNum int) []ocrPic {
	if store == nil || len(rgb) < iw*ih*3 {
		return nil
	}
	var out []ocrPic
	for _, r := range regions {
		if !cropRegionClasses[r.Class] {
			continue
		}
		x0, y0, x1, y1 := int(math.Ceil(r.Box[0])), int(math.Ceil(r.Box[1])), int(math.Floor(r.Box[2])), int(math.Floor(r.Box[3]))
		x0, y0 = max(x0, 0), max(y0, 0)
		x1, y1 = min(x1, iw), min(y1, ih)
		if x1-x0 < cropRegionMinSide || y1-y0 < cropRegionMinSide {
			continue
		}
		if float64(x1-x0)*float64(y1-y0) >= 0.95*float64(iw)*float64(ih) {
			continue
		}
		data, ok := encodeRegionPNG(rgb, iw, x0, y0, x1, y1)
		if !ok {
			continue
		}
		m := Media{}
		storeMedia(ctx, store, &m, fmt.Sprintf("crop-p%d-%d.png", pageNum, len(out)+1), data)
		if m.Ref == "" {
			continue // write failed: a picture node with no stored ref has no downstream value
		}
		doc.Media = append(doc.Media, m)
		sx, sy := pageW/float64(iw), pageH/float64(ih)
		out = append(out, ocrPic{
			bbox:     Rect{X0: float64(x0) * sx, Y0: float64(y0) * sy, X1: float64(x1) * sx, Y1: float64(y1) * sy},
			class:    r.Class,
			mediaIdx: len(doc.Media) - 1,
		})
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].bbox.Y0 < out[b].bbox.Y0 })
	return out
}

// encodeRegionPNG crops [x0,y0)-(x1,y1) out of the row-major HxWx3 RGB buffer
// and PNG-encodes it.
func encodeRegionPNG(rgb []uint8, iw, x0, y0, x1, y1 int) ([]byte, bool) {
	if x0 < 0 || y0 < 0 || x1 > iw || x1 <= x0 || y1 <= y0 {
		return nil, false
	}
	img := image.NewRGBA(image.Rect(0, 0, x1-x0, y1-y0))
	for y := y0; y < y1; y++ {
		row := rgb[y*iw*3 : y*iw*3+x1*3]
		for x := x0; x < x1; x++ {
			i := x * 3
			img.SetRGBA(x-x0, y-y0, color.RGBA{row[i], row[i+1], row[i+2], 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}

// appendCropPicture projects a cropped-region picture node (scanned and image
// paths): body layer, media reference, crop attrs, provenance in page units.
func appendCropPicture(doc *Document, pic *ocrPic, pageNum int) {
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: pic.mediaIdx}
	n.Attrs = Attrs{"image.part": "crop", "layout.class": pic.class}
	n.Prov = []Provenance{{Page: pageNum, BBox: &pic.bbox}}
	doc.AddChild(doc.Root, id)
}

// Page-level text-layer routing: thresholds for pageTextLayerBroken. Every
// gate carries an absolute workload floor so sparse or degenerate pages stay
// native (unsure -> native, matching Docling's replace_broken_text_layer
// conservatism).
const (
	// routeSilentEmptyMinBytes / routeSilentEmptyMaxChars: a real text layer's
	// decode workload with (near-)zero production — the stripped-subset class
	// (glyph names unparseable -> skipped glyphs leave no line to rescue).
	routeSilentEmptyMinBytes = 256
	routeSilentEmptyMaxChars = 8
	// routeEmptyMajorityMinSegs and the 2/5 ratio: most show segments decode to
	// nothing while the workload is substantial (broken ToUnicode maps:
	// corpus-calibrated, the 30-40% band is empty on pdf.js-1130).
	routeEmptyMajorityMinSegs = 20
	// routeFFFDMinChars and the 1/2 share: replacement characters dominate the
	// produced text (ToUnicode maps glyphs to U+FFFD; the untrusted marker does
	// not fire because the mapping source exists and "hits").
	routeFFFDMinChars = 32
)

// glyphVisibleChars counts non-space runes carried by the page's glyphs.
func glyphVisibleChars(glyphs []interpret.Glyph) int {
	n := 0
	for _, g := range glyphs {
		for _, r := range g.Text {
			if !unicode.IsSpace(r) {
				n++
			}
		}
	}
	return n
}

// pageTextLayerBroken reports whether a page's text-layer decode is
// demonstrably broken at page scale, so the OCR pipeline should replace the
// page's text (whole-page replacement follows Marker's whole-page promotion,
// Docling's replace_broken_text_layer and MinerU's post-OCR fallback). The
// evidence is decode workload vs production (interpret.TextStats), never the
// untrusted marker alone: unproven-but-correct identity mappings are common
// (the pdf.js corpus has 415 pages decoding correctly at >=90% untrusted
// chars) and must stay native. Rotated-dominated pages stay native too:
// recognition is weakest exactly where their text lives.
func pageTextLayerBroken(glyphs []interpret.Glyph, ts interpret.TextStats) (bool, string) {
	rotated, visible := 0, 0
	for _, g := range glyphs {
		for _, r := range g.Text {
			if !unicode.IsSpace(r) {
				visible++
				if g.Rotated {
					rotated++
				}
			}
		}
	}
	if rotated*2 >= visible && visible > 0 {
		return false, ""
	}
	if ts.ShowBytes >= routeSilentEmptyMinBytes && ts.EmittedChars <= routeSilentEmptyMaxChars {
		return true, "silent-empty"
	}
	if ts.ShowSegs >= routeEmptyMajorityMinSegs && ts.EmptyDecodes*5 >= ts.ShowSegs*2 {
		return true, "empty-majority"
	}
	if ts.EmittedChars >= routeFFFDMinChars && ts.FFFDChars*2 >= ts.EmittedChars {
		return true, "fffd-majority"
	}
	return false, ""
}

// ocrReplacementViable gates whole-page replacement: recognition that covers
// under half of the page's native text volume is a failed recognition, not a
// replacement -- the page keeps its native text (the same "cannot fire when
// unsure" principle as the selective span fallback). Pages with (near-)no
// native text only need some production.
func ocrReplacementViable(ols []OCRLine, nativeVisible int) bool {
	if nativeVisible <= routeSilentEmptyMaxChars {
		return ocrProducedChars(ols) > 0
	}
	return ocrProducedChars(ols)*2 >= nativeVisible
}

// ocrProducedChars counts non-space recognition output runes.
func ocrProducedChars(ols []OCRLine) int {
	n := 0
	for _, ln := range ols {
		for _, r := range ln.Text {
			if !unicode.IsSpace(r) {
				n++
			}
		}
	}
	return n
}

// Selective OCR fallback for unreliable text-layer Unicode mappings.
const (
	// ocrFallbackMinChars is the smallest line (decoded characters) considered
	// for re-recognition: shorter lines carry too little evidence to judge.
	ocrFallbackMinChars = 4
	// ocrFallbackMinScore is the recognition confidence a replacement must reach
	// (mean per-character CTC probability from the rec model).
	ocrFallbackMinScore = 0.85
	// Implausibility gate: a line whose strongest single script class falls
	// below ocrFallbackScriptShare of its letter characters is garbage-looking
	// (mixed exotic scripts), unless CJK and Latin jointly cover
	// ocrFallbackCJKLatinShare (normal technical prose). Lines with fewer than
	// ocrFallbackMinLetters letter characters are never implausible.
	ocrFallbackScriptShare   = 0.6
	ocrFallbackCJKLatinShare = 0.85
	ocrFallbackMinLetters    = 6
)

// scoredRegionRecognizer is the optional confidence-reporting variant of
// TextRegionRecognizer (implemented by ocr.Engine); without it the fallback
// falls back to length sanity checks instead of the confidence gate.
type scoredRegionRecognizer interface {
	RecognizeTextRegionScored(w, h int, rgb []uint8, box [4]float64) (string, float64, error)
}

// applySelectiveOCRFallback re-recognizes lines whose text-layer Unicode
// mapping is unreliable (decode-layer evidence carried per glyph: a Unicode
// source that missed, or identity CID passthrough with no Unicode source; see
// interpret.Glyph.Untrusted) from the rendered page, one crop per line, and
// replaces the line text when the recognition passes every gate: untrusted
// dominance in the line, statistically implausible original text, non-empty
// recognition, confidence (when reported) and length sanity. Any gate failing
// keeps the original text, so the fallback cannot fire when OCR is absent,
// wrong or unsure. Like applyDigitalLayout this is an enhancement path: render
// or recognition failures keep the original assembly.
func applySelectiveOCRFallback(pdf *syntax.Document, pageDict *syntax.Dict, opts parseOptions, pageNum int, lines []assemble.Line, pw, ph float64) []assemble.Line {
	tr, ok := opts.ocr.(TextRegionRecognizer)
	if !ok {
		return lines
	}
	sr, hasScore := opts.ocr.(scoredRegionRecognizer)
	idx := make([]int, 0, len(lines))
	for i, ln := range lines {
		if ocrFallbackCandidate(ln) {
			idx = append(idx, i)
		}
	}
	if len(idx) == 0 {
		return lines
	}
	pg, err := raster.RenderPage(pdf, pageDict, raster.Options{DPI: opts.renderDPI, Context: pdf.Context()})
	if err != nil || pg == nil || pg.Image == nil {
		if ocrDebugEnabled {
			fmt.Println("[dbg] ocr fallback: page render failed:", err)
		}
		return lines
	}
	iw, ih := pg.Width, pg.Height
	rgb := rgbaToRGB3(pg.Image)
	sx, sy := float64(iw)/pw, float64(ih)/ph
	dbg := ocrDebugEnabled
	rescued := 0
	for _, i := range idx {
		ln := &lines[i]
		text, score, reason := ocrFallbackLine(tr, sr, hasScore, iw, ih, rgb, sx, sy, *ln)
		if text == "" {
			if dbg {
				fmt.Printf("[dbg] ocr fallback: keep original (%s): %q\n", reason, ln.Text)
			}
			continue
		}
		if dbg {
			fmt.Printf("[dbg] ocr fallback: %q -> %q (score %.3f)\n", ln.Text, text, score)
		}
		ln.Text = text
		rescued++
	}
	if rescued > 0 {
		opts.diags.addCount("pdf.ocr.line_fallback", SeverityInfo, pageNum, rescued,
			"spans with unreliable text-layer mappings re-recognized by OCR")
	}
	return lines
}

// ocrFallbackCandidate reports whether a line is a re-recognition candidate:
// dominated by untrusted decodes, long enough to judge, horizontal, and
// statistically implausible as text.
func ocrFallbackCandidate(ln assemble.Line) bool {
	if ln.Rotated || ln.Chars < ocrFallbackMinChars {
		return false
	}
	return ln.UntrustedChars*2 >= ln.Chars && implausibleLineText(ln.Text)
}

// inkExtent refines a line crop's horizontal bounds by the actual ink in the
// band rows: it returns the first/last ink column within the scan window (plus
// a small margin), clamped to the image. rgb is row-major HxWx3. When the band
// has no ink (blank/invisible text) the scan bounds are returned unchanged.
func inkExtent(rgb []uint8, w int, row0, row1 int, scan0, scan1 float64) (float64, float64) {
	if row0 < 0 {
		row0 = 0
	}
	gx0, gx1 := int(scan0)-4, int(scan1)+4
	if gx0 < 0 {
		gx0 = 0
	}
	if gx1 > w {
		gx1 = w
	}
	if gx0 >= gx1 {
		return scan0, scan1
	}
	first, last := -1, -1
	for y := row0; y <= row1 && y*w*3 < len(rgb); y++ {
		base := y * w * 3
		for x := gx0; x < gx1; x++ {
			off := base + x*3
			if off+2 < len(rgb) && (rgb[off] < 160 || rgb[off+1] < 160 || rgb[off+2] < 160) {
				// Both bounds take min/max over the whole band: rows only catch
				// parts of the line (ascender tops, sparse below-baseline marks),
				// so a single row's first/last column would clip the extent.
				if first < 0 || x < first {
					first = x
				}
				if x > last {
					last = x
				}
			}
		}
	}
	if first < 0 {
		return scan0, scan1
	}
	out0, out1 := float64(first)-4, float64(last+1)+4
	if out0 < 0 {
		out0 = 0
	}
	if out1 > float64(w) {
		out1 = float64(w)
	}
	return out0, out1
}

// ocrFallbackLine re-recognizes one line's crop and returns the replacement
// text ("" = keep the original), its confidence, and the rejection reason when
// empty (for OWL_OCR_DEBUG observability).
func ocrFallbackLine(tr TextRegionRecognizer, sr scoredRegionRecognizer, hasScore bool, iw, ih int, rgb []uint8, sx, sy float64, ln assemble.Line) (string, float64, string) {
	// Crop the line with vertical margins around the baseline center (ascender/
	// descender room; recognition tolerates moderate slack). Horizontal padding
	// scales with the line width: rendering lays out glyphs with the substitute
	// font's metrics, which drifts against the text layer's declared widths over
	// a long line. User space is y-up, pixels are y-down.
	asc, desc := 1.1*ln.Size, 0.4*ln.Size
	pad := 16 * sx
	if p := 0.10 * (ln.X1 - ln.X0) * sx; p > pad {
		pad = p
	}
	x0 := ln.X0*sx - pad
	x1 := ln.X1*sx + pad
	y0 := float64(ih) - (ln.Y+asc)*sy
	y1 := float64(ih) - (ln.Y-desc)*sy
	if y1 < y0 {
		y0, y1 = y1, y0
	}
	// Refine the horizontal extent by the band's actual ink: rendering lays out
	// glyphs with its own metrics, so the rendered line can drift far from the
	// text layer's declared extents (lines without usable advance widths render
	// spread over the full page while their decoded X range stays tiny). The
	// scan window covers the decoded span widened by the decoded character
	// count, and the band's first/last ink columns are the line's true extent.
	// The line's y-band contains no other content, so no run selection is
	// needed. No ink (blank/invisible text): the padded guess stands.
	scan := float64(ln.Chars) * ln.Size * sx
	x0, x1 = inkExtent(rgb, iw, int(y0), int(y1), x0-scan, x1+scan)
	box := [4]float64{x0, y0, x1, y1}
	if ocrDebugEnabled {
		fmt.Printf("[dbg] ocr fallback crop: %v (image %dx%d) chars=%d size=%.2f x=[%.1f %.1f] for %q\n", box, iw, ih, ln.Chars, ln.Size, ln.X0, ln.X1, ln.Text)
	}
	if hasScore {
		text, score, err := sr.RecognizeTextRegionScored(iw, ih, rgb, box)
		if err != nil {
			return "", 0, "rec error: " + err.Error()
		}
		if text == "" {
			return "", 0, "rec empty"
		}
		if score < ocrFallbackMinScore {
			return "", 0, fmt.Sprintf("rec score %.3f < %.2f", score, ocrFallbackMinScore)
		}
		return strings.TrimSpace(text), score, ""
	}
	// No confidence available: rely on non-empty plus length sanity (the
	// recognition must not collapse or wildly inflate the line).
	text, err := tr.RecognizeTextRegion(iw, ih, rgb, box)
	if err != nil {
		return "", 0, "rec error: " + err.Error()
	}
	if text == "" {
		return "", 0, "rec empty"
	}
	if n, m := utf8.RuneCountInString(strings.TrimSpace(text)), ln.Chars; n*4 < m || n > m*3+4 {
		return "", 0, fmt.Sprintf("rec length %d vs %d decoded chars", n, m)
	}
	return strings.TrimSpace(text), 0, ""
}

// Script classes for the implausibility gate.
const (
	clsLatin = iota
	clsGreek
	clsCyrillic
	clsCJK // East Asian: ideographs, kana, hangul, fullwidth forms
	clsArabic
	clsHebrew
	clsIndic
	clsSEA // Thai, Lao, Myanmar, Khmer
	clsOtherLetter
)

// scriptClass buckets a rune into a script class; -1 for neutral characters
// (spaces, digits, punctuation, symbols) that do not vote in the gate.
func scriptClass(r rune) int {
	switch {
	case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z',
		r >= 0x00C0 && r <= 0x024F, // Latin-1 supplement, extended A/B, IPA modifiers
		r >= 0x1E00 && r <= 0x1EFF, // Latin extended additional (Vietnamese etc.)
		r >= 0x2C60 && r <= 0x2C7F: // Latin extended-C
		return clsLatin
	case r >= 0x0370 && r <= 0x03FF, r >= 0x1F00 && r <= 0x1FFF:
		return clsGreek
	case r >= 0x0400 && r <= 0x052F:
		return clsCyrillic
	case r >= 0x2E80 && r <= 0x9FFF, r >= 0xAC00 && r <= 0xD7AF,
		r >= 0xF900 && r <= 0xFAFF, r >= 0xFF00 && r <= 0xFFEF,
		r >= 0x1100 && r <= 0x11FF, r >= 0x20000 && r <= 0x2FFFF:
		return clsCJK
	case r >= 0x0600 && r <= 0x077F, r >= 0xFB50 && r <= 0xFDFF, r >= 0xFE70 && r <= 0xFEFF:
		return clsArabic
	case r >= 0x0590 && r <= 0x05FF, r >= 0xFB1D && r <= 0xFB4F:
		return clsHebrew
	case r >= 0x0900 && r <= 0x0DFF, r >= 0x0F00 && r <= 0x0FFF:
		return clsIndic
	case r >= 0x0E00 && r <= 0x0EFF, r >= 0x1000 && r <= 0x109F, r >= 0x1780 && r <= 0x17FF:
		return clsSEA
	case unicode.IsLetter(r):
		return clsOtherLetter
	default:
		return -1 // spaces, digits, punctuation, symbols: neutral
	}
}

// implausibleLineText reports whether a line reads as decode garbage rather
// than real text: real text is dominated by one script (or the common CJK+Latin
// technical-prose pairing), while CID-passthrough garbage mixes scripts from
// glyph idents with no script consistency.
func implausibleLineText(s string) bool {
	var counts [clsOtherLetter + 1]int
	letters := 0
	for _, r := range s {
		if r == 0xFFFD {
			return true // explicit unmapped-glyph evidence
		}
		if c := scriptClass(r); c >= 0 {
			counts[c]++
			letters++
		}
	}
	if letters < ocrFallbackMinLetters {
		return false
	}
	best, secondBest, bestCls, secondCls := 0, 0, -1, -1
	for c, n := range counts {
		if n > best {
			secondBest, secondCls = best, bestCls
			best, bestCls = n, c
		} else if n > secondBest {
			secondBest, secondCls = n, c
		}
	}
	if float64(best) >= ocrFallbackScriptShare*float64(letters) {
		return false
	}
	pair := (bestCls == clsCJK && secondCls == clsLatin) || (bestCls == clsLatin && secondCls == clsCJK)
	if pair && float64(best+secondBest) >= ocrFallbackCJKLatinShare*float64(letters) {
		return false
	}
	return true
}

// formulaRegion projects a layout formula region to a LabelFormula node. box is
// in image pixel coordinates and converted to user space (Y flipped, top-left
// origin, matching the BBox convention); LaTeX is stored in Node.Text.
func (p *pdfProjector) formulaRegion(box [4]float64, latex string, iw, ih int) {
	p.resetList()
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
