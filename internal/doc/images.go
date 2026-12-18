package doc

// DOC image parsing (cf. DocVortex doc/images.py):
// Inline pictures: CHPX sprmCPicLocation points into the Data stream at
// PICFAndOfficeArtData (u32 total length + u16 header length + OfficeArt
// data), taking the first BLIP depth-first; for old formats without OfficeArt,
// scan the PICF tail for raw bitmaps by image magic.
// Floating pictures: FIB pair 40 (PlcfSpaMom, CP<->shapeId anchors) and pair
// 50 (DggInfo, OfficeArt drawing with BStore image assets) -> fetch the
// picture via the shape's pib and anchor it to a body CP.

import (
	"bytes"
	"encoding/binary"
	"sort"

	"github.com/3th1nk/owl/internal/officeart"
)

// Box is a floating shape rectangle (pt, page top-left origin, [MS-DOC] Rca).
type Box struct {
	X0, Y0 float64
	X1, Y1 float64
}

// Image is a DOC embedded/floating picture payload. Box is the SPA shape
// rectangle for floating pictures (pt; nil for inline pictures and dimensionless shapes).
type Image struct {
	Data []byte
	Ext  string
	MIME string
	Box  *Box
}

// positionedImage is a floating picture anchored by body CP.
type positionedImage struct {
	cp  int
	img Image
}

// inlinePicture decodes a picture from PICFAndOfficeArtData at offset in the Data stream.
func inlinePicture(data []byte, offset int) (Image, bool) {
	if data == nil || offset < 0 || offset+6 > len(data) {
		return Image{}, false
	}
	total := int(binary.LittleEndian.Uint32(data[offset:]))
	headerLen := int(binary.LittleEndian.Uint16(data[offset+4:]))
	if total <= 0 || headerLen < 0 || headerLen > total || offset+total > len(data) {
		return Image{}, false
	}
	picf := data[offset : offset+total]
	art := picf[headerLen:]
	if img, ok := officeart.FirstBLIP(art, nil); ok {
		return Image{Data: img.Data, Ext: img.Ext, MIME: img.MIME}, true
	}
	// A few old files place raw bitmaps directly in the PICF tail: best-effort preserve by magic number.
	sigs := []struct {
		magic     []byte
		ext, mime string
	}{
		{[]byte{0xD7, 0xCD, 0xC6, 0x9A}, "wmf", "image/x-wmf"},
		{[]byte("\x89PNG\r\n\x1a\n"), "png", "image/png"},
		{[]byte{0xFF, 0xD8, 0xFF}, "jpg", "image/jpeg"},
		{[]byte("GIF8"), "gif", "image/gif"},
		{[]byte("BM"), "bmp", "image/bmp"},
		{[]byte("II*\x00"), "tiff", "image/tiff"},
		{[]byte("MM\x00*"), "tiff", "image/tiff"},
	}
	for _, s := range sigs {
		if i := bytes.Index(art, s.magic); i >= 0 {
			return Image{Data: art[i:], Ext: s.ext, MIME: s.mime}, true
		}
	}
	return Image{}, false
}

// decodeBStore decodes picture assets in the drawing (DggInfo) keyed by 1-based BSE index.
func decodeBStore(drawing, delayStream []byte) map[int]Image {
	assets := map[int]Image{}
	idx := 0
	officeart.Walk(drawing, func(r officeart.Record) {
		if r.Type != officeart.RecordBSE {
			return
		}
		idx++
		if img, ok := officeart.DecodeBSE(r.Payload, delayStream); ok {
			assets[idx] = Image{Data: img.Data, Ext: img.Ext, MIME: img.MIME}
		}
	})
	return assets
}

// spaAnchor is one PlcfSpaMom entry: anchor CP, shape id, and shape rectangle.
type spaAnchor struct {
	shapeID int
	cp      int
	box     *Box
}

// parseSpaAnchors parses the CP array and 26-byte SPA items of PlcfSpaMom
// (FIB pair 40) ([MS-DOC] 2.8.27 PlcfSpa / 2.9.227 Spa): lid 4 + Rca 16
// (left/top/right/bottom, twips) + flags 2 (bx/by/wr/wrk...) + cTxbx 4.
// Rectangle origin depends on bx/by: page edges use rca directly; margin and
// column-first approximate with section left margin, page-top and paragraph-top
// with section top margin (DOC has no layout engine, so column-first and
// paragraph-top cannot be located exactly); twips -> pt divides by 20.
func parseSpaAnchors(wordDoc, table []byte) []spaAnchor {
	shapeFC, shapeLCB := fibPair(wordDoc, 40)
	if shapeLCB < 34 || shapeFC < 0 || shapeFC+shapeLCB > len(table) {
		return nil
	}
	plc := table[shapeFC : shapeFC+shapeLCB]
	n := (len(plc) - 4) / 30
	if n <= 0 || 4*(n+1)+n*26 > len(plc) {
		return nil
	}
	secs := sectionMargins(wordDoc, table)
	out := make([]spaAnchor, 0, n)
	for i := 0; i < n; i++ {
		cp := int(binary.LittleEndian.Uint32(plc[i*4:]))
		item := plc[4*(n+1)+i*26:]
		a := spaAnchor{
			shapeID: int(binary.LittleEndian.Uint32(item[0:])),
			cp:      cp,
		}
		a.box = spaBox(item, cp, secs)
		out = append(out, a)
	}
	return out
}

// spaBox converts a single SPA item's rca to a page rectangle (pt); empty rectangles return nil.
func spaBox(item []byte, cp int, secs []sectionMargin) *Box {
	left := int(int32(binary.LittleEndian.Uint32(item[4:])))
	top := int(int32(binary.LittleEndian.Uint32(item[8:])))
	right := int(int32(binary.LittleEndian.Uint32(item[12:])))
	bottom := int(int32(binary.LittleEndian.Uint32(item[16:])))
	if right <= left || bottom <= top {
		return nil
	}
	flags := binary.LittleEndian.Uint16(item[20:])
	bx := int(flags>>1) & 3
	by := int(flags>>3) & 3
	leftMargin, topMargin := marginsAt(secs, cp)
	var ox, oy float64
	switch bx {
	case 0, 2: // margin / column-first (approximated by section left margin)
		ox = float64(leftMargin) / 20
	}
	switch by {
	case 0, 2: // page top margin / paragraph top (approximated by section top margin)
		oy = float64(topMargin) / 20
	}
	return &Box{
		X0: float64(left)/20 + ox,
		Y0: float64(top)/20 + oy,
		X1: float64(right)/20 + ox,
		Y1: float64(bottom)/20 + oy,
	}
}

// sectionMargin is a section's (PlcfSed, FIB pair 6) page left/top margins (twips).
type sectionMargin struct {
	cp        int
	left, top int
}

// sectionMargins parses page margins from PlcfSed and each section's SEPX
// (WordDocument stream) via sprmSDxaLeft/sprmSDyaTop.
func sectionMargins(wordDoc, table []byte) []sectionMargin {
	fc, lcb := fibPair(wordDoc, 6)
	if lcb < 16 || fc < 0 || fc+lcb > len(table) {
		return nil
	}
	n := (lcb - 4) / 16
	if n <= 0 || 4*(n+1)+n*12 > lcb {
		return nil
	}
	out := make([]sectionMargin, 0, n)
	for i := 0; i < n; i++ {
		m := sectionMargin{cp: int(binary.LittleEndian.Uint32(table[fc+4*i:]))}
		item := table[fc+4*(n+1)+i*12:]
		fcSepx := int(binary.LittleEndian.Uint32(item[2:6]))
		if fcSepx >= 0 && fcSepx+2 <= len(wordDoc) {
			cb := int(binary.LittleEndian.Uint16(wordDoc[fcSepx:]))
			if end := fcSepx + 2 + cb; end <= len(wordDoc) {
				walkSprms(wordDoc[fcSepx+2:end], func(op uint16, operand []byte) {
					switch op {
					case 0xB021: // sprmSDxaLeft: section left margin
						if len(operand) >= 2 {
							m.left = int(binary.LittleEndian.Uint16(operand))
						}
					case 0x9023: // sprmSDyaTop: section top margin (negative = fixed margin, take abs)
						if len(operand) >= 2 {
							v := int(int16(binary.LittleEndian.Uint16(operand)))
							if v < 0 {
								v = -v
							}
							m.top = v
						}
					}
				})
			}
		}
		out = append(out, m)
	}
	return out
}

// marginsAt returns the margins of the section containing CP (PlcfSed CP is the section start).
func marginsAt(secs []sectionMargin, cp int) (left, top int) {
	for _, s := range secs {
		if s.cp <= cp {
			left, top = s.left, s.top
		}
	}
	return
}

// floatingPictures parses DOC floating pictures and returns them by anchor CP (hidden shapes skipped).
func floatingPictures(wordDoc, table []byte) []positionedImage {
	dggFC, dggLCB := fibPair(wordDoc, 50)
	if dggLCB <= 0 || dggFC < 0 || dggFC+dggLCB > len(table) {
		return nil
	}
	anchors := parseSpaAnchors(wordDoc, table)
	if len(anchors) == 0 {
		return nil
	}
	drawing := table[dggFC : dggFC+dggLCB]
	assets := decodeBStore(drawing, wordDoc)
	if len(assets) == 0 {
		return nil
	}
	shapes := map[int]officeart.Shape{}
	first, ok := officeart.ReadRecord(drawing, 0)
	cursor := len(drawing)
	if ok {
		cursor = first.Off + 8 + len(first.Payload)
	}
	for cursor < len(drawing) {
		cursor++ // OfficeArtWordDrawing has a leading marker byte before DgContainer
		container, ok := officeart.ReadRecord(drawing, cursor)
		if !ok {
			break
		}
		officeart.Walk(container.Payload, func(r officeart.Record) {
			if r.Type != officeart.RecordSpContainer {
				return
			}
			sh, ok := officeart.ShapeFromContainer(r.Payload)
			if !ok || !sh.HasID {
				return
			}
			if _, exists := shapes[sh.ID]; !exists {
				shapes[sh.ID] = sh
			}
		})
		cursor = container.Off + 8 + len(container.Payload)
	}
	ids := make([]int, 0, len(shapes))
	for id := range shapes {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	var out []positionedImage
	for _, id := range ids {
		sh := shapes[id]
		if sh.Hidden || !sh.HasPib {
			continue
		}
		img, ok := assets[sh.Pib]
		if !ok {
			continue
		}
		var anchor *spaAnchor
		for i := range anchors {
			if anchors[i].shapeID == id {
				anchor = &anchors[i]
				break
			}
		}
		if anchor == nil {
			for i := range anchors {
				if anchors[i].shapeID <= id && (anchor == nil || anchors[i].shapeID > anchor.shapeID) {
					anchor = &anchors[i]
				}
			}
		}
		if anchor == nil {
			continue
		}
		if anchor.box != nil {
			img.Box = anchor.box
		}
		out = append(out, positionedImage{cp: anchor.cp, img: img})
	}
	return out
}
