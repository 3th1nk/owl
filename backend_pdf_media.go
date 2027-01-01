package owl

// PDF embedded image extraction (WithPDFMedia + ResourceStore): image Do
// streams are stored by filter form -- JPEG (DCTDecode chain) bytes pass
// through, other decoded-filter bitmaps (8bpc gray/RGB/Indexed and 1bpp,
// CCITT handled in the filter layer) are decoded and converted to PNG;
// ImageMask, JBIG2/JPX, and pathological declarations are skipped. The same
// object shares one Media across pages. Matches MinerU's img_path form
// (content_list image blocks).

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"math"
	"sort"
	"strconv"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// mediaPlacement is an image placement collected within a page: object number
// and user-space bbox (origin bottom-left).
type mediaPlacement struct {
	refNum  int
	bbox    [4]float64
	alpha   float64 // non-stroking alpha (ExtGState /ca) in effect at the Do; 1 = opaque
	rotated bool    // CTM carries rotation/skew at the Do
}

// mediaNode is the pending picture node payload: index into doc.Media, page
// number, and top-origin bbox (for reading-order insertion).
type mediaNode struct {
	mediaIdx int
	pageNum  int
	bbox     Rect
}

// Watermark collapse signals for image placements (digital PDFs have no
// semantic watermark concept; these read the drawing conventions document
// watermarks follow). Photos, signatures and seals pasted into table cells are
// opaque and axis-aligned, which is what the thresholds protect:
//
//   - watermarkAlpha: drawing alpha below this (ExtGState /ca < 1) is
//     watermark-shaped. Primary signal, count-independent: semi-transparent
//     placements collapse to the first per object however few there are.
//   - rotation repetition: 3+ rotated (CTM skew/rotation) placements of one
//     object on one page is tiling, not content -- rotated stamps/signatures
//     pasted into cells appear once or twice per row, so fewer are kept whole.
//   - maxObjectPlacementsPerPage: degenerate-stream guard (not a watermark
//     signal): beyond this many placements of one object the page is
//     pathological (a flood of one XObject) and only the first is recorded.
const watermarkAlpha = 0.99

const rotatedTilingMin = 3

const maxObjectPlacementsPerPage = 64

// extractPageMedia extracts image placements collected for one page:
// decode/pass through, write to store, register in doc.Media, and return
// pending payloads sorted by top edge Y0. shared maps object number -> existing
// payload (repeated placement of the same object, e.g. a cross-page logo or a
// signature pasted into several cells, reuses the same Media entry while each
// placement keeps its own node and anchor).
func extractPageMedia(doc *Document, pdf *syntax.Document, ctx context.Context, placements []mediaPlacement, store ResourceStore, shared map[int]mediaNode, pageNum int, pageH float64) []mediaNode {
	if store == nil || len(placements) == 0 {
		return nil
	}
	rotatedCounts := make(map[int]int, len(placements))
	axisCounts := make(map[int]int, len(placements))
	for _, mp := range placements {
		if mp.alpha >= watermarkAlpha {
			if mp.rotated {
				rotatedCounts[mp.refNum]++
			} else {
				axisCounts[mp.refNum]++
			}
		}
	}
	var out []mediaNode
	firstOpaque := map[int]bool{}
	firstTransparent := map[int]bool{}
	for _, mp := range placements {
		if mp.alpha < watermarkAlpha {
			// Semi-transparent placement: keep the first per object, drop the
			// rest -- however few there are.
			if firstTransparent[mp.refNum] {
				continue
			}
			firstTransparent[mp.refNum] = true
		} else if mp.rotated {
			// Opaque but rotated: repetition marks tiling, not content.
			if rotatedCounts[mp.refNum] >= rotatedTilingMin && firstOpaque[mp.refNum] {
				continue
			}
			firstOpaque[mp.refNum] = true
		} else if axisCounts[mp.refNum] > maxObjectPlacementsPerPage && firstOpaque[mp.refNum] {
			// Degenerate flood of one axis-aligned XObject.
			continue
		} else {
			firstOpaque[mp.refNum] = true
		}
		if mn, ok := shared[mp.refNum]; ok {
			cp := mn
			cp.pageNum, cp.bbox = pageNum, flipBBox(mp.bbox, pageH)
			out = append(out, cp)
			continue
		}
		stm, ok := pdf.Resolve(syntax.Ref{Num: mp.refNum}).(*syntax.Stream)
		if !ok || stm.Subtype() != "Image" || stm.Dict.Get("ImageMask") != nil {
			continue
		}
		iw, ih := int(toFloat(stm.Dict.Get("Width"))), int(toFloat(stm.Dict.Get("Height")))
		if iw <= 0 || ih <= 0 || iw*ih > 1<<28 {
			continue // cap ~268M pixels to guard against pathological declarations
		}
		data, ext := mediaBytes(pdf, stm, iw, ih)
		if len(data) == 0 {
			continue
		}
		m := Media{}
		storeMedia(ctx, store, &m, "img-"+strconv.Itoa(mp.refNum)+"."+ext, data)
		if m.Ref == "" {
			continue // write failed: a picture node with no stored ref has no downstream value
		}
		mn := mediaNode{
			mediaIdx: len(doc.Media),
			pageNum:  pageNum,
			bbox:     flipBBox(mp.bbox, pageH),
		}
		doc.Media = append(doc.Media, m)
		shared[mp.refNum] = mn
		out = append(out, mn)
	}
	sortMediaNodes(out)
	return out
}

// mediaBytes returns the bytes to store for an image stream: JPEG chains pass
// through the raw bytes (the filter chain stops at DCT after decoding
// preceding ASCIIHex/ASCII85/Flate), otherwise the decoded-filter pixels are
// decoded to RGB and encoded as PNG. Returns nil on failure.
func mediaBytes(pdf *syntax.Document, stm *syntax.Stream, iw, ih int) ([]byte, string) {
	data := pdf.ReadStreamData(stm)
	if len(data) == 0 {
		return nil, ""
	}
	if filterHasDCT(stm.Dict) {
		return data, "jpg"
	}
	rgb, ok := decodePageImage(pdf, stm, iw, ih)
	if !ok {
		return nil, ""
	}
	rgba := image.NewRGBA(image.Rect(0, 0, iw, ih))
	for i, j := 0, 0; i < len(rgb); i, j = i+3, j+4 {
		rgba.Pix[j], rgba.Pix[j+1], rgba.Pix[j+2], rgba.Pix[j+3] = rgb[i], rgb[i+1], rgb[i+2], 0xff
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, rgba); err != nil {
		return nil, ""
	}
	return buf.Bytes(), "png"
}

// flipBBox flips a user-space bbox (origin bottom-left) to IR top-origin coordinates.
func flipBBox(b [4]float64, pageH float64) Rect {
	return Rect{X0: b[0], Y0: pageH - b[3], X1: b[2], Y1: pageH - b[1]}
}

// sortMediaNodes sorts by top edge Y0 (reading-order insertion advances by top edge).
func sortMediaNodes(nodes []mediaNode) {
	mn := mediaNodeSlice(nodes)
	sort.Sort(mn)
}

type mediaNodeSlice []mediaNode

func (s mediaNodeSlice) Len() int           { return len(s) }
func (s mediaNodeSlice) Less(i, j int) bool { return s[i].bbox.Y0 < s[j].bbox.Y0 }
func (s mediaNodeSlice) Swap(i, j int)      { s[i], s[j] = s[j], s[i] }

// picture projects a picture node (Media already extracted and stored; caption
// text was recorded into pdf.caption by associateCaptions).
func (p *pdfProjector) picture(mn mediaNode) {
	p.resetList()
	id := p.doc.NewNode()
	n := p.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: mn.mediaIdx}
	n.Prov = []Provenance{{Page: mn.pageNum, BBox: &mn.bbox}}
	p.doc.AddChild(p.doc.Root, id)
}

// associateCaptions associates figure/table captions (one pass over the full
// tree after projection):
//   - pictures (produced by WithPDFMedia; naturally empty with no picture
//     nodes): the first body line touching the bottom edge -> pdf.caption
//     (read by content_list image_caption);
//   - tables (ruled/struct-tree/layout tables, always on -- metadata only,
//     body flow unchanged, zero effect on cross-checks): the first body line
//     touching the top edge -> pdf.table_caption (MinerU table_caption
//     convention; table titles are above the table).
//
// Body flow is unchanged; each body line belongs to at most one figure/table
// (pictures claim first).
func associateCaptions(doc *Document) {
	const (
		maxImageGap = 16.0 // pt, max gap between picture bottom edge and caption line top edge
		maxTableGap = 10.0 // pt, max gap between table top edge and title line bottom edge
		edgeOverlap = 2.0  // pt, tolerated edge overlap
	)
	var pics, tables []*Node
	texts := map[*Node]bool{}
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		if len(n.Prov) == 0 || n.Prov[0].BBox == nil {
			return true
		}
		switch n.Type {
		case LabelPicture:
			pics = append(pics, n)
		case LabelTable:
			tables = append(tables, n)
		case LabelText, LabelUnknown:
			if n.Layer == LayerBody && n.Text != "" {
				texts[n] = true
			}
		}
		return true
	})
	// nearestClaim finds and claims the closest candidate caption line touching the figure/table bbox.
	nearestClaim := func(blocks []*Node, attr string, maxGap float64, above bool) {
		for _, blk := range blocks {
			bb := blk.Prov[0].BBox
			best, bestGap := (*Node)(nil), math.Inf(1)
			for n := range texts {
				tb := n.Prov[0].BBox
				// horizontal overlap must exceed half (a caption line spans the figure, not sidebar text)
				ov := math.Min(bb.X1, tb.X1) - math.Max(bb.X0, tb.X0)
				if ov < 0.5*(tb.X1-tb.X0) {
					continue
				}
				var gap float64
				if above { // table title: table top edge - line bottom edge
					gap = bb.Y0 - tb.Y1
				} else { // picture caption: line top edge - picture bottom edge
					gap = tb.Y0 - bb.Y1
				}
				if gap < -edgeOverlap || gap > maxGap {
					continue
				}
				// Ties break to the earlier node (document order): map iteration
				// order must not decide which caption line is claimed.
				if gap < bestGap || (gap == bestGap && (best == nil || n.ID < best.ID)) {
					best, bestGap = n, gap
				}
			}
			if best != nil {
				if blk.Attrs == nil {
					blk.Attrs = Attrs{}
				}
				blk.Attrs[attr] = best.Text
				delete(texts, best) // a caption line belongs to one figure/table only
			}
		}
	}
	nearestClaim(pics, "pdf.caption", maxImageGap, false)
	nearestClaim(tables, "pdf.table_caption", maxTableGap, true)
}
