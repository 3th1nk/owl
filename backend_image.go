package owl

// Image format backend: JPEG/PNG/GIF/BMP/TIFF/WebP are decoded and OCR'd per
// page, with recognized lines projected into the body layer. Images have no
// native text layer, so an engine must be injected via owl.WithOCR; without it
// this errors -- the entire content is an image, and silently emitting an empty
// document only misleads downstream.
// Pixel conversion and provenance assembly reuse the PDF scanned-page path
// (backend_pdf_ocr.go).
// Supports JPEG EXIF orientation (1-8), TIFF orientation and multi-frame TIFF
// (one page per main frame, thumbnail subframes skipped automatically); GIF uses
// the first frame.

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"io"
	"strconv"
	"strings"

	_ "image/gif" // register decoder
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"github.com/3th1nk/owl/internal/pdf/assemble"
)

// maxTIFFPages caps the page count of multi-frame TIFF to prevent malformed or cyclic IFDs from exhausting resources.
const maxTIFFPages = 10000

// imageFrame is a decoded single-frame image and its EXIF/TIFF orientation tag (1-8).
type imageFrame struct {
	img    image.Image
	orient int
}

// parseImage decodes an image and produces a document via OCR (multi-frame TIFF
// yields multiple pages, others one). Page dimensions are in pixels; provenance
// BBox is in pixel coordinates (top-left origin), unlike the bottom-left-origin
// user space of the PDF path. With a layout model injected (owl.WithLayout), it
// routes classes, headings, and reading order by layout region and enables table
// structure recognition and formula recognition -- the same capability as PDF
// scanned pages.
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

		ols, err := o.ocr.RecognizePage(ctx, w, h, rgb)
		if err != nil {
			return fmt.Errorf("owl: image OCR: %w", err)
		}
		pageNum := pageIdx + 1

		// Layout model: region routing, heading promotion, and reading order
		var regions []LayoutRegion
		if o.layout != nil {
			regions, err = o.layout.RecognizeLayoutPage(ctx, w, h, rgb)
			if err != nil {
				return fmt.Errorf("owl: image layout: %w", err)
			}
		}
		lines, olsIdx := ocrLinesToAssemblyPix(ols, pageNum, w, h)
		classes, regionIdx, orderA, orderB, covered := ocrRouteRegions(ols, olsIdx, regions)
		if covered > 0 && covered == len(lines) {
			lines, classes, regionIdx, olsIdx = ocrOrderLines(lines, classes, regionIdx, olsIdx, orderA, orderB)
		}

		// Layout table regions -> table structure recognition (SLANet)
		tables, tableRegions := imageTables(o, regions, w, h, rgb, ols)
		// Layout formula regions -> formula recognition (display formula blocks + inline formula replacement)
		forms, formRegions := imageFormulas(o, regions, w, h, rgb, ols, olsIdx, lines)
		// Layout image/chart/seal regions crop out of the page pixels (same
		// opt-in as the digital image extraction).
		var crops []ocrPic
		if o.pdfMedia && o.store != nil {
			crops = cropRegionMedia(doc, ctx, o.store, w, h, rgb, regions, float64(w), float64(h), pageNum)
		}

		// Projection: blocks (formula/table/crop) and text lines mixed by top edge
		blocks := ocrPageBlocks(forms, tables, crops, float64(h), h, true)
		bi := 0
		lineNum := 0
		for li, ln := range lines {
			ri := regionIdx[li]
			if ri >= 0 && (tableRegions[ri] || formRegions[ri]) {
				continue // already projected as table/formula blocks
			}
			if ri >= 0 && ri < len(regions) && regions[ri].Class == "table" {
				classes[li] = "" // table region produced no table: lines fall back to body text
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

// imageTables recognizes logical grids for layout table regions. Returns table
// blocks and the set of "regions that produced a table" (lines in the set do
// not enter the text flow).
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

// imageFormulas recognizes layout formula regions: display formula blocks
// (display_formula) and inline formulas (inline_formula written back into line
// text). Returns formula blocks and the set of "regions that produced a formula".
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
			continue // recognition failed: region lines remain body-text fallback
		}
		// Consistency guard: when the recognition result is unrelated to the image
		// chars (model hallucination), keep the original OCR text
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
	// Inline formulas: write formula LaTeX back into the region's chars in line text
	if tr, ok := o.ocr.(TextRegionRecognizer); ok {
		ocrInlineFormula(inlineFormulaCtx{
			ols: ols, olsIdx: olsIdx, lines: lines,
			regions: regions, w: w, h: h, rgb: rgb,
			formula: o.formula, text: tr,
		})
	}
	return forms, out
}

// projectImageLine projects an OCR line of an image page as a node: furniture
// classes go to the furniture layer, heading classes are promoted, the rest is
// body text. Provenance BBox is pixel coordinates (top-left origin).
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

// projectImageBlock projects block-level nodes of an image page: formula
// regions yield LabelFormula, table regions yield LabelTable, cropped regions
// yield LabelPicture. Provenance BBox is pixel coordinates (top-left origin).
func projectImageBlock(doc *Document, b ocrBlock, pageNum int) {
	switch {
	case b.pic != nil:
		appendCropPicture(doc, b.pic, pageNum)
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

// ocrLinesToAssemblyPix converts OCR lines to assembly lines with coordinates in
// image pixel space (Y down, top-left origin) -- the native image path's page
// coordinates are pixels, unlike PDF user space (Y up).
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

// decodeImageFrames decodes single-frame or multi-frame (TIFF) images, returning
// the sub-format name and each frame's orientation.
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

// tiffIFD records a TIFF IFD's offset and metadata.
type tiffIFD struct {
	offset uint32
	orient int
	thumb  bool
}

// decodeTIFFFrames recognizes the standard TIFF container and decodes every main
// frame (x/image/tiff reads only the first frame by default; here it walks the
// IFD chain and decodes frame by frame by overwriting the first IFD offset in
// the header over a zero-copy ReaderAt). Non-TIFF data returns ok=false, leaving
// dispatch to image.Decode.
func decodeTIFFFrames(ctx context.Context, data []byte) ([]imageFrame, bool, error) {
	bo, firstOff, ok := parseTIFFHeader(data)
	if !ok {
		return nil, false, nil
	}
	ifds := scanTIFFIFDs(data, bo, firstOff)
	if len(ifds) == 0 {
		// Malformed TIFF: leave error reporting to the standard decode path.
		img, err := tiff.Decode(bytes.NewReader(data))
		if err != nil {
			return nil, true, err
		}
		return []imageFrame{{img: img, orient: 1}}, true, nil
	}

	// When both main images and thumbnails (NewSubfileType bit 0) exist, filter
	// thumbnails to avoid duplicate OCR.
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

// parseTIFFHeader parses the Classic TIFF 8-byte file header (II*\x00 or MM\x00*).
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

// scanTIFFIFDs walks the TIFF IFD chain, extracting each frame's offset,
// Orientation, and thumbnail flag; prunes cyclic chains with a visited-offset
// set and caps max pages.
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

// readTIFFIFD parses one IFD's Orientation (0x0112), NewSubfileType (0x00FE),
// and next IFD offset.
func readTIFFIFD(data []byte, bo binary.ByteOrder, off uint64) (orient int, thumb bool, nextOff uint32, ok bool) {
	orient = 1
	nData := uint64(len(data))
	if off < 8 || off+2 > nData {
		return 1, false, 0, false
	}
	count := uint64(bo.Uint16(data[off : off+2]))
	entriesStart := off + 2
	// TIFF 6.0 requires at least 1 entry per IFD; also guards against multiplication overflow from malicious count.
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

// tiffFrameReader is a zero-copy wrapper over the raw TIFF byte stream that only
// replaces firstIFDOffset at bytes 4..7 in the header with the target frame
// offset, so x/image/tiff can decode any frame directly.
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

// jpegEXIFOrientation reads the Orientation tag (0x0112, values 1-8) from TIFF
// IFD0 in JPEG APP1 ("Exif\x00\x00"). Returns 1 (no rotation) if EXIF is missing
// or the segment is malformed.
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
		// EOI / SOS: compressed scan data follows; stop searching segment headers.
		if marker == 0xD9 || marker == 0xDA {
			return 1
		}
		// Standalone lengthless markers (TEM / RST0-RST7 / SOI).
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

// orientRGB transforms an RGB24 pixel buffer by EXIF/TIFF Orientation (1-8),
// returning corrected width, height, and pixel slice. orient=1 or invalid values
// return zero-copy as-is.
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
			case 2: // horizontal flip
				sx, sy = w-1-dx, dy
			case 3: // rotate 180
				sx, sy = w-1-dx, h-1-dy
			case 4: // vertical flip
				sx, sy = dx, h-1-dy
			case 5: // transpose main diagonal
				sx, sy = dy, dx
			case 6: // rotate 90 clockwise
				sx, sy = dy, h-1-dx
			case 7: // transpose anti-diagonal
				sx, sy = w-1-dy, h-1-dx
			case 8: // rotate 90 counter-clockwise (270 clockwise)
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
