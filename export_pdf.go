package owl

// PDF export: IR to PDF 1.7. Automatically selects the layout path based on
// whether the document carries page geometry (Prov.BBox on body/table
// nodes): with geometry, uses line-box layout fidelity (body nodes placed by
// their Prov bounding box); without geometry (DOCX/HTML/Markdown/EPUB parse
// results), uses reflow layout (see export_pdf_reflow.go). Latin text uses
// base14 standard fonts (zero embedding, metrics reused from
// font.Base14Widths; code blocks use Courier); CJK embeds a TrueType font
// injected via WithPDFFont as a dense subset of used glyphs
// (Type0/CIDFontType2 + Identity-H + CIDToGIDMap + ToUnicode), with an
// optional bold variant via WithPDFFontBold (/F5). Images: JPEG embedded
// directly (DCTDecode, color space from the stream's component count), PNG
// decoded and re-encoded as Flate with the alpha channel split into a
// separate /SMask object; decoding is capped against decompression bombs.
// Headings become hierarchical bookmarks; nodes with a single hyperlink
// target get URI link annotations. Page content streams are Flate-compressed.
// Output bytes are deterministic (fixed object order).

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	// Register PNG decoding (image embedding Flate path).
	"image/jpeg"
	"image/png"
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

// No pdfEpoch needed: PDF has no zip timestamp issue; determinism comes from
// object order and fixed-precision decimals.

// pdfCJK is the embedded TrueType font and its usage.
type pdfCJK struct {
	font   *sfnt.Font
	raw    []byte // raw TTF bytes (subset input; falls back to whole font when no glyf table)
	buf    sfnt.Buffer
	units  float64
	used   map[rune]int // rune -> glyph ID (aggregated at write time for W/ToUnicode)
	misses int
}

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

// advance returns the rune's width in 1/1000 units relative to font size.
// Passing unitsPerEm as ppem makes sfnt.GlyphAdvance return the advance in
// font units (ppem=0 returns 0 and cannot be used for font-unit widths).
func (c *pdfCJK) advance(r rune) float64 {
	g := c.glyphID(r)
	if g == 0 {
		return 500
	}
	adv, err := c.font.GlyphAdvance(&c.buf, sfnt.GlyphIndex(g), fixed.Int26_6(c.units), xfont.HintingNone)
	if err != nil {
		return 500
	}
	return float64(adv) / c.units * 1000
}

// pdfRunCtx is the metrics context for text placement.
type pdfRunCtx struct {
	latin   *font.Widths
	bold    *font.Widths
	mono    *font.Widths
	cjk     *pdfCJK
	cjkBold *pdfCJK       // optional bold variant (WithPDFFontBold); nil = bold CJK falls back to /F3
	encByte map[rune]byte // rune -> WinAnsi byte (Latin runs)
}

// canLatin reports whether the rune can be output by base14 fonts via
// WinAnsi encoding.
func (c *pdfRunCtx) canLatin(r rune) bool {
	_, ok := c.encByte[r]
	return ok
}

// useCJK reports whether the rune uses the embedded CJK font (non-WinAnsi
// characters outside Latin-1).
func (c *pdfRunCtx) useCJK(r rune) bool {
	return c.cjk != nil && r > 0xFF && !c.canLatin(r)
}

// runWidth measures the width (pt) of text at the given font/size.
func (c *pdfRunCtx) runWidth(runes []rune, lat *font.Widths, size float64) float64 {
	var units float64
	i := 0
	for i < len(runes) {
		j := i
		if c.useCJK(runes[i]) {
			for j < len(runes) && c.useCJK(runes[j]) {
				units += c.cjk.advance(runes[j])
				j++
			}
			i = j
			continue
		}
		for j < len(runes) && !c.useCJK(runes[j]) {
			r := runes[j]
			if code, ok := c.encByte[r]; ok {
				units += lat.GlyphWidth(int(code))
			} else {
				units += 500
			}
			j++
		}
		i = j
	}
	return units / 1000 * size
}

// placeText emits one line of text: split into script segments, each an
// absolutely positioned BT/ET block (x advances by the previous segment
// width). Returns the ending x. fontRes is the Latin font resource name
// (/F1 /F2 /F4), and lat is the corresponding metrics table. Bold CJK uses
// the /F5 bold variant when injected (glyphs collected from the bold font;
// advance metrics stay on the regular font -- same-family variants share
// widths), otherwise it falls back to /F3.
func (c *pdfRunCtx) placeText(b *strings.Builder, text, fontRes string, lat *font.Widths, size, x, y float64, bold bool) float64 {
	runes := []rune(text)
	i := 0
	cur := x
	for i < len(runes) {
		useCJK := c.useCJK(runes[i])
		j := i
		for j < len(runes) && c.useCJK(runes[j]) == useCJK {
			j++
		}
		seg := runes[i:j]
		segW := c.runWidth(seg, lat, size)
		if useCJK {
			src, res := c.cjk, "/F3"
			if bold && c.cjkBold != nil {
				src, res = c.cjkBold, "/F5"
			}
			var hex strings.Builder
			for _, r := range seg {
				g := src.glyphID(r)
				fmt.Fprintf(&hex, "%04X", g)
			}
			fmt.Fprintf(b, "BT %s %s Tf %s %s Td <%s> Tj ET\n", res, num2s(size), num2s(cur), num2s(y), hex.String())
		} else {
			var hex strings.Builder
			for _, r := range seg {
				if code, ok := c.encByte[r]; ok {
					fmt.Fprintf(&hex, "%02X", code)
				} else {
					hex.WriteString("3F") // '?'
				}
			}
			fmt.Fprintf(b, "BT %s %s Tf %s %s Td <%s> Tj ET\n", fontRes, num2s(size), num2s(cur), num2s(y), hex.String())
		}
		cur += segW
		i = j
	}
	return cur
}

// placeTextJustify emits a justified line: the leftover width (avail minus the
// natural line width) is distributed over the line's spaces by positioning
// each word segment; a line without spaces (pure CJK) or one that already
// fills the width falls back to plain left-aligned placement. Returns the
// ending x.
func (c *pdfRunCtx) placeTextJustify(b *strings.Builder, text, fontRes string, lat *font.Widths, size, x, y, avail float64) float64 {
	lineW := c.runWidth([]rune(text), lat, size)
	spaces := strings.Count(text, " ")
	if spaces == 0 || lineW >= avail-0.01 {
		return c.placeText(b, text, fontRes, lat, size, x, y, false)
	}
	gap := (avail - lineW) / float64(spaces)
	runes := []rune(text)
	cur := x
	start := 0
	for i := 0; i < len(runes); i++ {
		if runes[i] == ' ' {
			if i > start {
				cur = c.placeText(b, string(runes[start:i]), fontRes, lat, size, cur, y, false)
				cur += gap // the separating space plus its share of the stretch
			}
			start = i + 1
		}
	}
	if start < len(runes) {
		cur = c.placeText(b, string(runes[start:]), fontRes, lat, size, cur, y, false)
	}
	return cur
}

// pdfImage is an embedded image payload.
type pdfImage struct {
	name  string
	data  []byte
	w, h  int
	jpeg  bool
	cs    string // /ColorSpace value: JPEG component count (gray/rgb/cmyk); decoded images are DeviceRGB
	cmyk  bool   // CMYK JPEG: component values are stored inverted, needs /Decode reversal
	smask []byte // alpha rows (gray, 8-bit) for decoded images; nil when opaque
}

// pdfPage is a page render payload.
type pdfPage struct {
	w, h    float64
	content strings.Builder
}

// PDF projects the document into PDF written to w. Automatically selects
// layout: with geometry (Prov.BBox on body/table nodes) uses line-box
// layout fidelity (page sizes from doc.Pages, nodes placed by Prov bounding
// box, nodes without a box placed sequentially in a trailing text flow);
// without geometry uses reflow (A4 or first-page size, automatic pagination
// and line wrapping). Returns an error if the document contains non-Latin
// text without WithPDFFont injected.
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

	// Embedded fonts (regular is required for non-Latin text; bold is optional).
	var cjk *pdfCJK
	if o.pdfFontPath != "" {
		data, err := os.ReadFile(o.pdfFontPath)
		if err != nil {
			return fmt.Errorf("pdf: read embedded font: %w", err)
		}
		f, err := sfnt.Parse(data)
		if err != nil {
			return fmt.Errorf("pdf: parse embedded font: %w", err)
		}
		cjk = &pdfCJK{font: f, raw: data, units: float64(f.UnitsPerEm()), used: map[rune]int{}}
	}
	var cjkBold *pdfCJK
	if o.pdfFontBoldPath != "" {
		data, err := os.ReadFile(o.pdfFontBoldPath)
		if err != nil {
			return fmt.Errorf("pdf: read bold font: %w", err)
		}
		f, err := sfnt.Parse(data)
		if err != nil {
			return fmt.Errorf("pdf: parse bold font: %w", err)
		}
		cjkBold = &pdfCJK{font: f, raw: data, units: float64(f.UnitsPerEm()), used: map[rune]int{}}
	}

	// Latin metrics and encoding bridge (build tables first for non-Latin checks and layout measurement).
	latin := font.Base14Widths("Helvetica", "WinAnsiEncoding", nil)
	bold := font.Base14Widths("Helvetica-Bold", "WinAnsiEncoding", nil)
	mono := font.Base14Widths("Courier", "WinAnsiEncoding", nil)
	encTable := font.WinAnsiRunes()
	encByte := map[rune]byte{}
	for code := 0; code < 256; code++ {
		if r := encTable[code]; r > 0 {
			if _, exists := encByte[r]; !exists {
				encByte[r] = byte(code)
			}
		}
	}
	// WinAnsi read tables normalize curly quotes to ASCII straight quotes;
	// the write direction restores curly quote -> WinAnsi code points (common
	// in DOCX/HTML text) to avoid falsely requiring the embedded CJK font.
	for r, code := range map[rune]byte{0x2018: 0x91, 0x2019: 0x92, 0x201C: 0x93, 0x201D: 0x94} {
		encByte[r] = code
	}
	rc := &pdfRunCtx{latin: latin, bold: bold, mono: mono, cjk: cjk, cjkBold: cjkBold, encByte: encByte}

	// Image collection (JPEG embedded directly with its component color space /
	// PNG decoded to Flate with alpha split into an SMask; other formats and
	// oversized PNGs skipped).
	var imgs []pdfImage
	imgName := map[int]string{}
	imgSize := map[int][2]int{}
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
				switch cfg.ColorModel {
				case color.GrayModel:
					im.cs = "/DeviceGray"
				case color.CMYKModel:
					im.cs, im.cmyk = "/DeviceCMYK", true
				default:
					im.cs = "/DeviceRGB"
				}
			} else if raw, e := decodeImageRGBA(data); e == nil {
				im.w, im.h, im.data = raw.w, raw.h, raw.raw
				im.smask = raw.alpha
			} else {
				continue
			}
			imgName[mi] = im.name
			imgSize[mi] = [2]int{im.w, im.h}
			imgs = append(imgs, im)
		}
	}

	// Non-Latin check (fail fast; covers body text, table cells, and alt text shown on fallback).
	if pdfDocNeedsFont(doc, rc.canLatin, imgName) && cjk == nil {
		return fmt.Errorf("pdf: document contains non-Latin text; provide a CJK font via WithPDFFont")
	}

	// Navigation collected on both layout paths: heading bookmarks,
	// single-target URI link annotations, and the tagged-PDF structure tree.
	var outlines []pdfOutline
	var annots []pdfAnnot
	tb := newTaggedBuilder()

	// Pages.
	pages := doc.Pages
	if len(pages) == 0 {
		pages = []Page{{Width: 595, Height: 842}}
	}
	var pp []*pdfPage
	if pdfHasGeometry(doc) {
		// Line-box layout fidelity.
		pp = make([]*pdfPage, len(pages))
		for i, p := range pages {
			pp[i] = &pdfPage{w: p.Width, h: p.Height}
		}
		// Assign nodes to pages (preserving reading order; non-paginated documents put everything on the first page).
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
		// Render content streams page by page.
		listCounters := map[listCounterKey]int{}
		for pi := range pp {
			pageH := pp[pi].h
			fallbackY := 60.0
			for _, n := range perPage[pi] {
				if n.Type == LabelPicture {
					mi := picMediaIdx(n)
					if name, ok := imgName[mi]; ok && len(n.Prov) > 0 && n.Prov[0].BBox != nil {
						bb := n.Prov[0].BBox
						el := tb.push("Figure")
						bbox := [4]float64{bb.X0, pageH - bb.Y1, bb.X1, pageH - bb.Y0}
						alt := ""
						if n.Media != nil {
							alt = n.Media.Desc
						}
						tb.setFigure(el, alt, &bbox)
						mcid := tb.mark(el, pi)
						bdcOpen(&pp[pi].content, "Figure", mcid)
						fmt.Fprintf(&pp[pi].content, "q %s 0 0 %s %s %s cm %s Do Q\n",
							num2s(bb.X1-bb.X0), num2s(bb.Y1-bb.Y0), num2s(bb.X0), num2s(pageH-bb.Y1), name)
						bdcClose(&pp[pi].content)
						tb.pop()
						continue
					}
					alt := ""
					if n.Media != nil {
						alt = n.Media.Desc
					}
					if alt != "" {
						el := tb.push("P")
						mcid := tb.mark(el, pi)
						bdcOpen(&pp[pi].content, "P", mcid)
						rc.placeLine(&pp[pi].content, alt, false, 10, 40, pageH-fallbackY)
						bdcClose(&pp[pi].content)
						tb.pop()
						fallbackY += 14
					}
					continue
				}
				if n.Type == LabelTable && n.Table != nil && len(n.Prov) > 0 && n.Prov[0].BBox != nil {
					bb := n.Prov[0].BBox
					if bw := bb.X1 - bb.X0; bw > 10 {
						if tl := pdfFitTable(rc, n.Table, bw, bb.Y1-bb.Y0); tl != nil {
							tableEl := tb.push("Table")
							top := bb.Y0
							for r := 0; r < tl.rows; r++ {
								drawPDFTableRow(&pp[pi].content, pageH, bb.X0, top, tl, r, rc, tb, tableEl, pi, nil, 0)
								top += tl.rowH[r]
							}
							tb.pop()
							continue
						}
					}
				}
				text := n.Text
				if n.Type == LabelTable {
					text = pdfTableText(n)
				} else if n.Type == LabelListItem {
					if marker := pdfListMarker(doc, n, listCounters); marker != "" {
						text = marker + " " + text
					}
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
					y = pageH - bb.Y1 + 0.3*(h/1.1) // baseline (mirror of prov construction)
					if y < 8 {
						y = 8
					}
					if len(n.Links) == 1 {
						// Single hyperlink target: cover the node's bounding box (IR links
						// are node-level; multi-target nodes are skipped, not mis-mapped).
						annots = append(annots, pdfAnnot{page: pi, rect: [4]float64{bb.X0, bb.Y0, bb.X1, bb.Y1}, uri: n.Links[0]})
					}
				} else {
					y = pageH - fallbackY
					fallbackY += size * 1.4
				}
				if bold {
					outlines = append(outlines, pdfOutline{level: n.Level, title: pdfOutlineTitle(text), page: pi, y: y + 0.8*size})
				}
				role := pdfStructRole(n)
				el := tb.push(role)
				mcid := tb.mark(el, pi)
				bdcOpen(&pp[pi].content, role, mcid)
				rc.placeLine(&pp[pi].content, text, bold, size, x, y)
				bdcClose(&pp[pi].content)
				tb.pop()
			}
		}
	} else {
		rf := newPDFReflow(doc, rc, pages[0].Width, pages[0].Height, imgName, imgSize, tb)
		rf.repeatTableHeaders = !o.noPDFRepeatHeaders
		rf.layout()
		pp = rf.pages
		outlines = append(outlines, rf.outlines...)
		annots = append(annots, rf.annots...)
	}

	return pdfWrite(w, doc, pp, rc, imgs, outlines, annots, tb)
}

// pdfHasGeometry reports whether the document has usable page geometry
// (Prov.BBox on body/table nodes): with geometry uses line-box layout
// fidelity, otherwise reflow. Picture node BBox is used only for width and
// height (e.g. DOCX export fixture) and does not count as page geometry.
func pdfHasGeometry(doc *Document) bool {
	found := false
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		switch n.Type {
		case LabelPicture, LabelGroup:
			return true
		}
		if len(n.Prov) > 0 && n.Prov[0].BBox != nil {
			found = true
			return false
		}
		return true
	})
	return found
}

// pdfDocNeedsFont reports whether projected text contains runes base14/
// WinAnsi cannot represent (body text, table cells, and alt text of
// non-embedded media; the document title goes through the Info string and
// is not included).
func pdfDocNeedsFont(doc *Document, canLatin func(rune) bool, imgName map[int]string) bool {
	need := false
	check := func(s string) {
		if need {
			return
		}
		for _, r := range s {
			if r == '\n' || r == '\r' || r == '\t' {
				continue
			}
			if r > 0xFF && !canLatin(r) {
				need = true
				return
			}
		}
	}
	var checkTable func(td *TableData)
	checkTable = func(td *TableData) {
		if td == nil {
			return
		}
		for _, row := range td.Cells {
			for _, cell := range row {
				check(cell.Text)
				for _, nt := range cell.NestedTables {
					checkTable(nt)
				}
			}
		}
	}
	Walk(doc, func(n *Node) bool {
		if need {
			return false
		}
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		check(n.Text)
		if n.Table != nil {
			checkTable(n.Table)
		}
		if n.Media != nil && imgName[n.Media.Index] == "" {
			check(n.Media.Desc) // only check when media is not embedded (degraded to text)
		}
		return true
	})
	return need
}

// placeLine places one line (splits inline newlines into multiple
// baselines, line spacing 1.25).
func (c *pdfRunCtx) placeLine(b *strings.Builder, text string, bold bool, size, x, y float64) {
	lines := strings.Split(text, "\n")
	cur := y
	lat, res := c.latin, "/F1"
	if bold {
		lat, res = c.bold, "/F2"
	}
	for i, line := range lines {
		if i > 0 {
			cur -= size * 1.25
		}
		if line == "" {
			continue
		}
		c.placeText(b, line, res, lat, size, x, cur, bold)
	}
}

// pdfListMarker returns the target-format marker for a list item on the
// geometry path: PDF-derived list items carry marker-free text, so the marker
// is synthesized from the container's ordering and the item's nesting level.
func pdfListMarker(doc *Document, n *Node, counters map[listCounterKey]int) string {
	if m, _ := n.Attrs["docx.marker"].(string); m != "" {
		return m
	}
	parent := doc.Node(n.Parent)
	if parent == nil || parent.Group == nil || parent.Group.Kind != GroupList {
		return ""
	}
	level := listItemLevel(doc, n)
	if ordered, _ := parent.Attrs["md.ordered"].(bool); ordered {
		return strconv.Itoa(nextOrderedListNumber(counters, parent.ID, level)) + "."
	}
	bullets := [...]string{"•", "–", "·"}
	return bullets[level%len(bullets)]
}

// pdfTableText degrades a table to row text (in-cell newlines become spaces,
// cells in a row joined by spaces).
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
				for _, nt := range cell.NestedTables { // flatten nested tables to preserve text form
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

// maxPNGDecodePixels caps the decode path against decompression bombs
// (512 MiB worth of RGBA pixels); larger images are skipped.
const maxPNGDecodePixels = (512 << 20) / 4

// imageRGBA is a decoded raw RGB buffer plus its alpha channel (nil when
// fully opaque).
type imageRGBA struct {
	w, h  int
	raw   []byte
	alpha []byte
}

// decodeImageRGBA decodes PNG (standard library registered formats) into RGB
// rows plus alpha. The pixel count is capped from the PNG header before any
// pixel buffer is allocated.
func decodeImageRGBA(data []byte) (imageRGBA, error) {
	if cfg, e := png.DecodeConfig(bytes.NewReader(data)); e == nil && int64(cfg.Width)*int64(cfg.Height) > maxPNGDecodePixels {
		return imageRGBA{}, fmt.Errorf("png too large: %dx%d pixels", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return imageRGBA{}, err
	}
	b := img.Bounds()
	out := imageRGBA{w: b.Dx(), h: b.Dy(), raw: make([]byte, b.Dx()*b.Dy()*3), alpha: make([]byte, b.Dx()*b.Dy())}
	opaque := true
	i, k := 0, 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			out.raw[i], out.raw[i+1], out.raw[i+2] = byte(r>>8), byte(g>>8), byte(bl>>8)
			if a != 0xFFFF {
				opaque = false
			}
			out.alpha[k] = byte(a >> 8)
			i += 3
			k++
		}
	}
	if opaque {
		out.alpha = nil // keep fully opaque images on the plain RGB path
	}
	return out, nil
}

// num2s formats fixed two-decimal numbers (avoiding float noise breaking determinism).
func num2s(v float64) string {
	return strconv.FormatFloat(v, 'f', 2, 64)
}

// cjkObjs holds the pre-allocated object numbers of one Type0 font group.
type cjkObjs struct{ font, desc, fd, file, toUni, cidMap int }

// pdfOutlineTitle flattens a heading text into a single-line bookmark title.
func pdfOutlineTitle(s string) string {
	return strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
}

// prepareCJKFonts gathers the used-glyph list and subset data for one CJK font
// (nil or unused -> no group).
func prepareCJKFonts(c *pdfCJK) ([]pdfGlyph, []byte, []byte) {
	if c == nil || len(c.used) == 0 {
		return nil, nil, nil
	}
	var glyphs []pdfGlyph
	for r, gid := range c.used {
		if gid > 0 {
			glyphs = append(glyphs, pdfGlyph{gid: gid, r: r, w: c.advance(r)})
		}
	}
	sort.Slice(glyphs, func(i, j int) bool { return glyphs[i].gid < glyphs[j].gid })
	fontData := c.raw
	var cidToGid []byte
	if sub, oldToNew, ok := subsetTrueTypeFont(c.raw, c.used); ok {
		fontData = sub
		maxG := 0
		for _, g := range glyphs {
			if g.gid > maxG {
				maxG = g.gid
			}
		}
		cidToGid = make([]byte, (maxG+1)*2)
		for old, nw := range oldToNew {
			if old >= 0 && old <= maxG {
				binary.BigEndian.PutUint16(cidToGid[old*2:], uint16(nw))
			}
		}
	}
	return glyphs, fontData, cidToGid
}

// writeCJKFontGroup writes one Type0 font object group (Type0 / CIDFontType2 /
// FontDescriptor / FontFile2 / ToUnicode, plus CIDToGIDMap when subsetting
// remapped glyph ids) at pre-allocated numbers.
func writeCJKFontGroup(p *pdfWriter, base string, glyphs []pdfGlyph, fontData []byte, cidToGid []byte, o cjkObjs) {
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
	p.obj()
	fmt.Fprintf(&p.out, "<< /Type /Font /Subtype /Type0 /BaseFont /%s /Encoding /Identity-H /DescendantFonts [%d 0 R] /ToUnicode %d 0 R >>\n", base, o.desc, o.toUni)
	p.end()
	p.obj()
	cidMapEntry := ""
	if cidToGid != nil {
		cidMapEntry = fmt.Sprintf(" /CIDToGIDMap %d 0 R", o.cidMap)
	}
	fmt.Fprintf(&p.out, "<< /Type /Font /Subtype /CIDFontType2 /BaseFont /%s /CIDSystemInfo << /Registry (Adobe) /Ordering (Identity) /Supplement 0 >> "+
		"/FontDescriptor %d 0 R /DW 1000 /W %s%s >>\n", base, o.fd, wArr.String(), cidMapEntry)
	p.end()
	p.obj()
	fmt.Fprintf(&p.out, "<< /Type /FontDescriptor /FontName /%s /Flags 4 /FontBBox [0 -200 1000 900] /ItalicAngle 0 /Ascent 800 /Descent -200 /CapHeight 700 /StemV 80 /FontFile2 %d 0 R >>\n", base, o.file)
	p.end()
	var zf bytes.Buffer
	zw := zlib.NewWriter(&zf)
	zw.Write(fontData)
	zw.Close()
	p.obj()
	fmt.Fprintf(&p.out, "<< /Length %d /Length1 %d /Filter /FlateDecode >>\nstream\n", zf.Len(), len(fontData))
	p.out.Write(zf.Bytes())
	p.out.WriteString("\nendstream\n")
	p.end()
	p.obj()
	p.out.WriteString(pdfToUnicode(glyphs))
	p.end()
	if cidToGid != nil {
		p.obj()
		fmt.Fprintf(&p.out, "<< /Length %d >>\nstream\n", len(cidToGid))
		p.out.Write(cidToGid)
		p.out.WriteString("\nendstream\n")
		p.end()
	}
}

// pdfWrite assembles objects, xref, and trailer. Object number allocation
// (computed before writing to keep references consistent): 1 Catalog,
// 2 Pages, 3.. per-page content stream + page object, then 3 Latin fonts
// (Helvetica/Helvetica-Bold/Courier), the CJK object groups
// (Type0/Descendant/FontDescriptor/FontFile2/ToUnicode/CIDToGIDMap, regular
// and optional bold), images (plus an SMask object per transparent image),
// link annotations, the outlines tree, Info.
func pdfWrite(w io.Writer, doc *Document, pp []*pdfPage, rc *pdfRunCtx, imgs []pdfImage, outlines []pdfOutline, annots []pdfAnnot, tb *taggedBuilder) error {
	p := &pdfWriter{}
	p.out.WriteString("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n")

	// CJK glyph lists and dense subsets (computed once before writing; the object ledger depends on them).
	regGlyphs, regData, regCIDMap := prepareCJKFonts(rc.cjk)
	embedCJK := len(regGlyphs) > 0
	cjkBase := "Owl"
	if regCIDMap != nil {
		cjkBase = "OWLSUB+Owl" // subset font name: 6 uppercase letters prefix + "+"
	}
	boldGlyphs, boldData, boldCIDMap := prepareCJKFonts(rc.cjkBold)
	embedCJKBold := rc.cjkBold != nil && len(boldGlyphs) > 0
	boldBase := "Owl-Bold"
	if boldCIDMap != nil {
		boldBase = "OWLSUB+Owl-Bold"
	}

	firstPageObj := 3
	contentObjs := make([]int, len(pp))
	pageObjs := make([]int, len(pp))
	for i := range pp {
		contentObjs[i] = firstPageObj + i*2
		pageObjs[i] = firstPageObj + i*2 + 1
	}
	fontHelv := firstPageObj + len(pp)*2
	fontBold := fontHelv + 1
	fontMono := fontBold + 1
	nextObj := fontMono + 1
	var regObjs, boldObjs cjkObjs
	if embedCJK {
		regObjs = cjkObjs{font: nextObj, desc: nextObj + 1, fd: nextObj + 2, file: nextObj + 3, toUni: nextObj + 4}
		nextObj += 5
		if regCIDMap != nil {
			regObjs.cidMap = nextObj
			nextObj++
		}
	}
	if embedCJKBold {
		boldObjs = cjkObjs{font: nextObj, desc: nextObj + 1, fd: nextObj + 2, file: nextObj + 3, toUni: nextObj + 4}
		nextObj += 5
		if boldCIDMap != nil {
			boldObjs.cidMap = nextObj
			nextObj++
		}
	}
	imgObjs := make([]int, len(imgs))
	smaskObjs := make([]int, len(imgs))
	for i := range imgs {
		imgObjs[i] = nextObj
		nextObj++
		if imgs[i].smask != nil {
			smaskObjs[i] = nextObj
			nextObj++
		}
	}
	annotFirst := nextObj
	nextObj += len(annots)
	outlineRoot, outlineFirst := 0, 0
	if len(outlines) > 0 {
		// Items first, root last -- matching the physical write order.
		outlineFirst = nextObj
		outlineRoot = nextObj + len(outlines)
		nextObj += 1 + len(outlines)
	}
	structRoot := 0
	var structElems []int
	structParentsObj := 0
	if n := len(tb.elems); n > 0 {
		// Elements first, root and ParentTree last -- matching the physical
		// write order of writeStructTree.
		structElems = make([]int, n)
		for i := range structElems {
			structElems[i] = nextObj
			nextObj++
		}
		structRoot = nextObj
		structParentsObj = nextObj + 1
		nextObj += 2
	}
	infoObj := nextObj
	nextObj++

	// 1 Catalog / 2 Pages.
	p.obj()
	catalog := "<< /Type /Catalog /Pages 2 0 R"
	if outlineRoot != 0 {
		catalog += fmt.Sprintf(" /Outlines %d 0 R", outlineRoot)
	}
	if structRoot != 0 {
		catalog += fmt.Sprintf(" /StructTreeRoot %d 0 R /MarkInfo << /Marked true >>", structRoot)
	}
	p.out.WriteString(catalog + " >>\n")
	p.end()
	p.obj()
	kids := make([]string, len(pp))
	for i := range pp {
		kids[i] = fmt.Sprintf("%d 0 R", pageObjs[i])
	}
	fmt.Fprintf(&p.out, "<< /Type /Pages /Kids [%s] /Count %d >>\n", strings.Join(kids, " "), len(pp))
	p.end()

	// Annots grouped per page (annotation objects written later, numbers fixed).
	annotsByPage := map[int][]int{}
	for i, a := range annots {
		annotsByPage[a.page] = append(annotsByPage[a.page], annotFirst+i)
	}

	// Pages: Flate-compressed content stream + page object (the resource
	// dictionary references object numbers assigned later -- ledger already fixed).
	for pi := range pp {
		p.obj()
		stream := []byte(pp[pi].content.String())
		var z bytes.Buffer
		zw := zlib.NewWriter(&z)
		zw.Write(stream)
		zw.Close()
		fmt.Fprintf(&p.out, "<< /Length %d /Filter /FlateDecode >>\nstream\n", z.Len())
		p.out.Write(z.Bytes())
		p.out.WriteString("\nendstream\n")
		p.end()
		p.obj()
		res := "<< /Font << /F1 " + itoa(fontHelv) + " 0 R /F2 " + itoa(fontBold) + " 0 R /F4 " + itoa(fontMono) + " 0 R"
		if embedCJK {
			res += " /F3 " + itoa(regObjs.font) + " 0 R"
		}
		if embedCJKBold {
			res += " /F5 " + itoa(boldObjs.font) + " 0 R"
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
		annotsEntry := ""
		if obs := annotsByPage[pi]; len(obs) > 0 {
			parts := make([]string, len(obs))
			for i, o := range obs {
				parts[i] = fmt.Sprintf("%d 0 R", o)
			}
			annotsEntry = " /Annots [" + strings.Join(parts, " ") + "]"
		}
		structParents := ""
		if sp, ok := tb.pageSP[pi]; ok {
			structParents = fmt.Sprintf(" /StructParents %d", sp)
		}
		fmt.Fprintf(&p.out, "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 %s %s] /Resources %s%s%s /Contents %d 0 R >>\n",
			num2s(pp[pi].w), num2s(pp[pi].h), res, annotsEntry, structParents, contentObjs[pi])
		p.end()
	}

	// Latin fonts (base14, zero embedding).
	p.obj()
	p.out.WriteString("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>\n")
	p.end()
	p.obj()
	p.out.WriteString("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica-Bold /Encoding /WinAnsiEncoding >>\n")
	p.end()
	p.obj()
	p.out.WriteString("<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /WinAnsiEncoding >>\n")
	p.end()

	// CJK Type0 object groups (regular /F3, optional bold /F5).
	if embedCJK {
		writeCJKFontGroup(p, cjkBase, regGlyphs, regData, regCIDMap, regObjs)
	}
	if embedCJKBold {
		writeCJKFontGroup(p, boldBase, boldGlyphs, boldData, boldCIDMap, boldObjs)
	}

	// Images (JPEG DCTDecode passthrough; decoded images Flate + optional SMask).
	for i, im := range imgs {
		p.obj()
		if im.jpeg {
			decode := ""
			if im.cmyk {
				// Adobe CMYK JPEG stores inverted component values (ISO 32000 8.9.5.2).
				decode = " /Decode [1 0 1 0 1 0 1 0]"
			}
			fmt.Fprintf(&p.out, "<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent 8%s /Filter /DCTDecode /Length %d >>\nstream\n",
				im.w, im.h, im.cs, decode, len(im.data))
			p.out.Write(im.data)
			p.out.WriteString("\nendstream\n")
		} else {
			var z bytes.Buffer
			zw := zlib.NewWriter(&z)
			zw.Write(im.data)
			zw.Close()
			smask := ""
			if smaskObjs[i] != 0 {
				smask = fmt.Sprintf(" /SMask %d 0 R", smaskObjs[i])
			}
			fmt.Fprintf(&p.out, "<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceRGB /BitsPerComponent 8%s /Filter /FlateDecode /Length %d >>\nstream\n",
				im.w, im.h, smask, z.Len())
			p.out.Write(z.Bytes())
			p.out.WriteString("\nendstream\n")
		}
		p.end()
		if im.smask != nil {
			var z bytes.Buffer
			zw := zlib.NewWriter(&z)
			zw.Write(im.smask)
			zw.Close()
			p.obj()
			fmt.Fprintf(&p.out, "<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n",
				im.w, im.h, z.Len())
			p.out.Write(z.Bytes())
			p.out.WriteString("\nendstream\n")
			p.end()
		}
	}

	// Link annotation objects (numbers already referenced from page dicts).
	writeLinkAnnots(p, annots, annotFirst)

	// Outlines tree (bookmark entries then root, at pre-allocated numbers).
	if len(outlines) > 0 {
		writeOutlineTree(p, outlineRoot, outlineFirst, outlines, pageObjs)
	}

	// Structure tree (elements, root, ParentTree at pre-allocated numbers).
	if structRoot != 0 {
		writeStructTree(p, structTreeObjs{root: structRoot, elems: structElems, parents: structParentsObj}, tb, pageObjs, func(pg int) int { return tb.pageSP[pg] })
	}

	// Info.
	p.obj()
	fmt.Fprintf(&p.out, "<< /Producer (owl) /Title %s >>\n", pdfTextString(firstTitle(doc)))
	p.end()

	xref := p.out.Len()
	total := nextObj - 1
	fmt.Fprintf(&p.out, "xref\n0 %d\n0000000000 65535 f\r\n", total+1)
	for _, off := range p.offsets {
		fmt.Fprintf(&p.out, "%010d 00000 n\r\n", off)
	}
	fmt.Fprintf(&p.out, "trailer\n<< /Size %d /Root 1 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", total+1, infoObj, xref)
	_, err := w.Write(p.out.Bytes())
	return err
}

// pdfGlyph is a ToUnicode/W array entry.
type pdfGlyph struct {
	gid int
	r   rune
	w   float64
}

// pdfToUnicode generates the ToUnicode CMap stream object body.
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
				// Surrogate pair (supplementary planes).
				r := g.r - 0x10000
				fmt.Fprintf(&b, "<%04X> <D%03X DC%03X>\n", g.gid, 0x800|(r>>10), 0xDC00|(r&0x3FF))
				continue
			}
			fmt.Fprintf(&b, "<%04X> <%04X>\n", g.gid, g.r)
		}
		b.WriteString("endbfchar\n")
	}
	b.WriteString("endcmap\nCMapName currentdict /CMap defineresource pop\nend\nend\n")
	return "<< /Length " + strconv.Itoa(b.Len()) + " >>\nstream\n" + b.String() + "\nendstream\n"
}

// pdfEscapeText escapes Info dictionary strings (parentheses and backslash).
func pdfEscapeText(s string) string {
	return strings.NewReplacer("\\", "\\\\", "(", "\\(", ")", "\\)", "\r", " ").Replace(s)
}

// pdfTextString encodes text as a PDF text string: ASCII uses a literal
// string, non-ASCII uses UTF-16BE hex string (with BOM; ISO 32000 7.9.2.2).
func pdfTextString(s string) string {
	ascii := true
	for _, r := range s {
		if r < 0x20 || r > 0x7E {
			ascii = false
			break
		}
	}
	if ascii {
		return "(" + pdfEscapeText(s) + ")"
	}
	var b strings.Builder
	b.WriteString("<FEFF")
	for _, r := range s {
		if r > 0xFFFF {
			r -= 0x10000
			fmt.Fprintf(&b, "%04X%04X", 0xD800+(r>>10), 0xDC00+(r&0x3FF))
		} else {
			fmt.Fprintf(&b, "%04X", r)
		}
	}
	b.WriteString(">")
	return b.String()
}

func itoa(v int) string { return strconv.Itoa(v) }
