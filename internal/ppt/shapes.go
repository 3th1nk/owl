package ppt

// PPT shape geometry, image and table recovery (compare DocVortex ppt/parser.py):
// recursively collect leaf shapes from OfficeArt SpContainers (inheriting the SpgrContainer
// group coordinate mapping), fetch images by 1-based BStore index (Pictures stream deferred
// storage first, embedded BSE fallback); fIsTable shape groups cluster rectangular cell
// boundaries into a logical grid with merge spans (non-fIsTable groups are also attempted,
// authoritative groups take priority).

import (
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/3th1nk/owl/internal/officeart"
	"github.com/3th1nk/owl/internal/xls"
)

// recPPDrawing is the PPDrawing container record type within a slide.
const recPPDrawing = 0x040C

// Image is a PPT image payload.
type Image struct {
	Data []byte
	Ext  string
	MIME string
}

// TableCell is a recovered PPT table cell (start row/col + spans + text).
type TableCell struct {
	Row, Col         int
	RowSpan, ColSpan int
	Text             string
}

// Table is a table grid recovered from a PPT shape group.
type Table struct {
	Rows  int
	Cols  int
	Cells []TableCell
}

// Element is a slide element emitted in shape traversal order.
type Element struct {
	Kind    ElementKind
	Block   Block
	Table   *Table
	Picture *Image
	Chart   *xls.ChartTable
}

// ElementKind is the element kind.
type ElementKind int

const (
	ElementText ElementKind = iota
	ElementTable
	ElementPicture
	ElementChart
)

// groupSpace is the SpgrContainer coordinate mapping (child coords -> slide coords).
type groupSpace struct {
	coordL, coordT, coordR, coordB float64
	absL, absT, absR, absB         float64
}

// shapeInfo is a collected leaf shape.
type shapeInfo struct {
	order       int
	container   officeart.Record
	sh          officeart.Shape
	bbox        [4]float64 // left,top,right,bottom
	hasBox      bool
	text        []Block
	authTitle   bool
	placeholder bool
	background  bool
	exObjID     uint32
	fill        string // shape fill color hex ("" undeclared)
}

// groupInfo is an SpgrContainer group and indices of its direct member shapes.
type groupInfo struct {
	order         int
	authoritative bool
	members       []int
}

// findContainerRecord finds the first record of the given type in b's OfficeArt container tree.
func findContainerRecord(b []byte, typ uint16, depth int) (officeart.Record, bool) {
	if depth > 8 {
		return officeart.Record{}, false
	}
	for _, r := range officeart.Children(b) {
		if r.Type == typ {
			return r, true
		}
		if r.Ver == officeart.ContainerVersion {
			if q, ok := findContainerRecord(r.Payload, typ, depth+1); ok {
				return q, true
			}
		}
	}
	return officeart.Record{}, false
}

// slideSize reads slide dimensions (master units) from DocumentAtom (0x03E9).
func slideSize(documentData []byte) (float64, float64) {
	w, h := 5760.0, 4320.0
	officeart.Walk(documentData, func(r officeart.Record) {
		if r.Type != 0x03E9 || len(r.Payload) < 8 {
			return
		}
		vw := binary.LittleEndian.Uint32(r.Payload[0:])
		vh := binary.LittleEndian.Uint32(r.Payload[4:])
		if vw > 0 && vh > 0 && vw < 100000 && vh < 100000 {
			w, h = float64(vw), float64(vh)
		}
	})
	return w, h
}

// pictureMap builds the image resource map keyed by 1-based BStore BSE index. Prefers the
// record in the Pictures stream pointed to by BSE payload offset 28; falls back to the embedded BSE on failure.
func pictureMap(documentData, pictures []byte) map[int]Image {
	out := map[int]Image{}
	idx := 0
	officeart.Walk(documentData, func(r officeart.Record) {
		if r.Type != officeart.RecordBSE {
			return
		}
		idx++
		var img officeart.Image
		ok := false
		if len(r.Payload) >= 32 {
			off := int(binary.LittleEndian.Uint32(r.Payload[28:]))
			if off >= 0 && off < len(pictures) {
				if pr, okr := officeart.ReadRecord(pictures, off); okr {
					if pr.Type == officeart.RecordBSE {
						img, ok = officeart.DecodeBSE(pr.Payload, nil)
					} else {
						img, ok = officeart.DecodeBLIP(pr)
					}
				}
			}
		}
		if !ok {
			img, ok = officeart.DecodeBSE(r.Payload, nil)
		}
		if ok {
			out[idx] = Image{Data: img.Data, Ext: img.Ext, MIME: img.MIME}
		}
	})
	return out
}

// rawClientRect parses OfficeArtClientAnchor (top,left,right,bottom as four int16).
func rawClientRect(payload []byte) ([4]float64, bool) {
	if len(payload) < 8 {
		return [4]float64{}, false
	}
	top := int16(binary.LittleEndian.Uint16(payload[0:]))
	left := int16(binary.LittleEndian.Uint16(payload[2:]))
	right := int16(binary.LittleEndian.Uint16(payload[4:]))
	bottom := int16(binary.LittleEndian.Uint16(payload[6:]))
	return [4]float64{float64(left), float64(top), float64(right), float64(bottom)}, true
}

// rawChildRect parses OfficeArtChildAnchor (left,top,right,bottom as four int32).
func rawChildRect(payload []byte) ([4]float64, bool) {
	if len(payload) < 16 {
		return [4]float64{}, false
	}
	left := int32(binary.LittleEndian.Uint32(payload[0:]))
	top := int32(binary.LittleEndian.Uint32(payload[4:]))
	right := int32(binary.LittleEndian.Uint32(payload[8:]))
	bottom := int32(binary.LittleEndian.Uint32(payload[12:]))
	return [4]float64{float64(left), float64(top), float64(right), float64(bottom)}, true
}

// mapGroupRect linearly maps a group-coordinate rect to slide coordinates.
func mapGroupRect(rect [4]float64, sp *groupSpace) [4]float64 {
	cw, ch := sp.coordR-sp.coordL, sp.coordB-sp.coordT
	if cw < 1 {
		cw = 1
	}
	if ch < 1 {
		ch = 1
	}
	sx := (sp.absR - sp.absL) / cw
	sy := (sp.absB - sp.absT) / ch
	left, top, right, bottom := rect[0], rect[1], rect[2], rect[3]
	return [4]float64{
		sp.absL + (left-sp.coordL)*sx,
		sp.absT + (top-sp.coordT)*sy,
		sp.absL + (right-sp.coordL)*sx,
		sp.absT + (bottom-sp.coordT)*sy,
	}
}

// groupSpaceOf resolves a group member's coordinate space and its outer rect in parent coordinates.
func groupSpaceOf(groupShape officeart.Record, parent *groupSpace) *groupSpace {
	children := officeart.Children(groupShape.Payload)
	var coordL, coordT, coordR, coordB float64
	hasFSPGR := false
	for _, c := range children {
		if c.Type != officeart.RecordFSPGR || len(c.Payload) < 16 {
			continue
		}
		coordL = float64(int32(binary.LittleEndian.Uint32(c.Payload[0:])))
		coordT = float64(int32(binary.LittleEndian.Uint32(c.Payload[4:])))
		coordR = float64(int32(binary.LittleEndian.Uint32(c.Payload[8:])))
		coordB = float64(int32(binary.LittleEndian.Uint32(c.Payload[12:])))
		hasFSPGR = true
		break
	}
	if !hasFSPGR || coordR <= coordL || coordB <= coordT {
		return parent
	}
	var raw [4]float64
	hasRaw := false
	for _, c := range children {
		if c.Type == officeart.RecordClientAnchor {
			if r, ok := rawClientRect(c.Payload); ok {
				raw, hasRaw = r, true
				break
			}
		}
	}
	if !hasRaw {
		for _, c := range children {
			if c.Type == officeart.RecordChildAnchor {
				if r, ok := rawChildRect(c.Payload); ok {
					raw, hasRaw = r, true
					break
				}
			}
		}
	}
	if !hasRaw {
		return parent
	}
	rect := raw
	if parent != nil {
		rect = mapGroupRect(raw, parent)
	}
	return &groupSpace{
		coordL: coordL, coordT: coordT, coordR: coordR, coordB: coordB,
		absL: rect[0], absT: rect[1], absR: rect[2], absB: rect[3],
	}
}

// shapeBBox resolves the shape's anchor rect and applies the parent group coordinate mapping.
func shapeBBox(container officeart.Record, space *groupSpace) ([4]float64, bool) {
	children := officeart.Children(container.Payload)
	for _, c := range children {
		if c.Type == officeart.RecordClientAnchor {
			if r, ok := rawClientRect(c.Payload); ok {
				return r, true
			}
		}
	}
	for _, c := range children {
		if c.Type != officeart.RecordChildAnchor {
			continue
		}
		r, ok := rawChildRect(c.Payload)
		if !ok {
			continue
		}
		if space != nil {
			return mapGroupRect(r, space), true
		}
		maxAbs := 0.0
		for _, v := range r {
			if v < 0 {
				v = -v
			}
			if v > maxAbs {
				maxAbs = v
			}
		}
		if maxAbs > 100000 {
			const scale = 576.0 / 914400.0
			return [4]float64{r[0] * scale, r[1] * scale, r[2] * scale, r[3] * scale}, true
		}
		return r, true
	}
	return [4]float64{}, false
}

// isBackgroundShape reports whether the FSP flags mark the shape as background.
func isBackgroundShape(container officeart.Record) bool {
	for _, c := range officeart.Children(container.Payload) {
		if c.Type != officeart.RecordFSP || len(c.Payload) < 8 {
			continue
		}
		return binary.LittleEndian.Uint32(c.Payload[4:])&0x0000_0400 != 0
	}
	return false
}

// shapeTextBlocks collects the shape's ClientTextbox text and resolves it via StyleTextPropAtom
// and master default styles into styled/list/link paragraph blocks; authTitle means the text type
// is an authoritative title (TextHeaderAtom 0/6). Multiple text contents are concatenated in document order.
func shapeTextBlocks(containerPayload []byte, masters map[int][]masterLevel, hyperlinks map[uint32]string) ([]Block, bool) {
	for _, c := range officeartChildren(containerPayload) {
		if c.Type != officeart.RecordClientTextbox {
			continue
		}
		var recs []officeartRecord
		flattenOfficeArt(c.Payload, &recs)
		numbering := shapeNumberingStyles(containerPayload)
		var out []Block
		textType := uint32(4)
		auth := false
		for i := 0; i < len(recs); i++ {
			r := recs[i]
			if r.Type == recTextHeaderAtom {
				if len(r.Payload) >= 4 {
					textType = binary.LittleEndian.Uint32(r.Payload)
				}
				continue
			}
			var text string
			switch r.Type {
			case recTextCharsAtom:
				text = decodeUTF16LE(r.Payload)
			case recTextBytesAtom:
				text = decodeBytes(r.Payload)
			default:
				continue
			}
			j := i + 1
			for ; j < len(recs); j++ {
				t := recs[j].Type
				if t == recTextCharsAtom || t == recTextBytesAtom || t == recSlidePersistAtom {
					break
				}
			}
			related := recs[i+1 : j]
			var styles styleRuns
			for _, rel := range related {
				if rel.Type == recStyleTextPropAtom {
					styles = parseStyleText(rel.Payload, utf16Width(text))
					break
				}
			}
			spans := interactiveSpans(related, hyperlinks)
			blocks := buildParagraphBlocks(text, styles, masters[int(textType)], spans, numbering)
			if textType == 0 || textType == 6 {
				auth = true
			}
			out = append(out, blocks...)
			i = j - 1
		}
		if auth {
			markFirstTitle(out)
		}
		return out, auth
	}
	return nil, false
}

// markFirstTitle marks the first non-list paragraph as a title.
func markFirstTitle(blocks []Block) {
	for i := range blocks {
		if !blocks[i].List {
			blocks[i].Title = true
			return
		}
	}
}

// collectSlideShapes recursively collects slide shapes (including group coordinate mapping and group-member relations).
func collectSlideShapes(slideData []byte, masters map[int][]masterLevel, hyperlinks map[uint32]string) ([]shapeInfo, []groupInfo) {
	ppd, ok := findContainerRecord(slideData, recPPDrawing, 0)
	if !ok {
		return nil, nil
	}
	spgr, ok := findContainerRecord(ppd.Payload, officeart.RecordSpgrContainer, 0)
	if !ok {
		return nil, nil
	}
	var shapes []shapeInfo
	var groups []groupInfo
	var walk func(payload []byte, space *groupSpace)
	walk = func(payload []byte, space *groupSpace) {
		children := officeart.Children(payload)
		if len(children) == 0 {
			return
		}
		groupRec := children[0]
		if groupRec.Type != officeart.RecordSpContainer {
			return
		}
		groupProps := officeart.ShapeProps(groupRec.Payload)
		gIdx := len(groups)
		groups = append(groups, groupInfo{
			order:         len(shapes),
			authoritative: groupProps[officeart.FOPTTableProperties]&1 != 0,
		})
		newSpace := groupSpaceOf(groupRec, space)
		for _, c := range children[1:] {
			switch c.Type {
			case officeart.RecordSpgrContainer:
				walk(c.Payload, newSpace)
			case officeart.RecordSpContainer:
				sh, ok := officeart.ShapeFromContainer(c.Payload)
				if !ok {
					continue
				}
				bbox, has := shapeBBox(c, newSpace)
				text, authTitle := shapeTextBlocks(c.Payload, masters, hyperlinks)
				fill := shapeFillColorHex(c)
				for i := range text {
					text[i].FillColor = fill
				}
				shapes = append(shapes, shapeInfo{
					order:       len(shapes),
					container:   c,
					sh:          sh,
					bbox:        bbox,
					hasBox:      has,
					text:        text,
					authTitle:   authTitle,
					placeholder: isPlaceholderShape(c.Payload),
					background:  isBackgroundShape(c),
					exObjID:     shapeExternalObjectID(c.Payload),
				})
				groups[gIdx].members = append(groups[gIdx].members, len(shapes)-1)
			}
		}
	}
	walk(spgr.Payload, nil)
	return shapes, groups
}

// clusterCoords merges coordinates within the clustering tolerance (taking the cluster mean).
func clusterCoords(values []float64, tolerance float64) []float64 {
	if len(values) == 0 {
		return nil
	}
	sort.Float64s(values)
	var clusters [][]float64
	for _, v := range values {
		if n := len(clusters); n > 0 {
			last := clusters[n-1]
			sum := 0.0
			for _, x := range last {
				sum += x
			}
			if d := v - sum/float64(len(last)); d >= -tolerance && d <= tolerance {
				clusters[n-1] = append(last, v)
				continue
			}
		}
		clusters = append(clusters, []float64{v})
	}
	out := make([]float64, len(clusters))
	for i, c := range clusters {
		sum := 0.0
		for _, x := range c {
			sum += x
		}
		out[i] = sum / float64(len(c))
	}
	return out
}

// boundaryIndex finds the index in boundaries within tolerance of value.
func boundaryIndex(boundaries []float64, value, tolerance float64) (int, bool) {
	for i, b := range boundaries {
		if d := b - value; d >= -tolerance && d <= tolerance {
			return i, true
		}
	}
	return 0, false
}

// isLineShapeType reports whether an MSOSPT type only contributes boundaries and is not a cell.
func isLineShapeType(t int) bool {
	switch t {
	case 20, 32, 33, 34, 35, 36, 37, 38, 39, 40:
		return true
	}
	return false
}

// tableFromGroup recovers a grid with merge spans from a shape group's rectangular cells.
// Returns the table and consumed member shape indices (nil on failure).
func tableFromGroup(members []int, shapes []shapeInfo) (*Table, []int) {
	var cellShapes []int
	var xvals, yvals []float64
	for _, si := range members {
		sh := shapes[si]
		if !sh.hasBox {
			continue
		}
		left, top, right, bottom := sh.bbox[0], sh.bbox[1], sh.bbox[2], sh.bbox[3]
		width, height := right-left, bottom-top
		if isLineShapeType(sh.sh.Type) || width <= 2 || height <= 2 {
			if width <= 2 {
				xvals = append(xvals, left, right)
			}
			if height <= 2 {
				yvals = append(yvals, top, bottom)
			}
			continue
		}
		if sh.sh.Type != 1 {
			continue
		}
		cellShapes = append(cellShapes, si)
		xvals = append(xvals, left, right)
		yvals = append(yvals, top, bottom)
	}
	if len(cellShapes) < 4 {
		return nil, nil
	}
	xb := clusterCoords(xvals, 8)
	yb := clusterCoords(yvals, 8)
	rows, cols := len(yb)-1, len(xb)-1
	if rows < 2 || cols < 2 || int64(rows)*int64(cols) > 4_000_000 {
		return nil, nil
	}
	occ := make([][]bool, rows)
	for i := range occ {
		occ[i] = make([]bool, cols)
	}
	var cells []TableCell
	for _, si := range cellShapes {
		sh := shapes[si]
		left, top, right, bottom := sh.bbox[0], sh.bbox[1], sh.bbox[2], sh.bbox[3]
		c0, ok1 := boundaryIndex(xb, left, 16)
		c1, ok2 := boundaryIndex(xb, right, 16)
		r0, ok3 := boundaryIndex(yb, top, 16)
		r1, ok4 := boundaryIndex(yb, bottom, 16)
		if !ok1 || !ok2 || !ok3 || !ok4 || c1 <= c0 || r1 <= r0 {
			return nil, nil
		}
		for r := r0; r < r1 && r < rows; r++ {
			for c := c0; c < c1 && c < cols; c++ {
				if occ[r][c] {
					return nil, nil
				}
				occ[r][c] = true
			}
		}
		var parts []string
		for _, b := range sh.text {
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		cells = append(cells, TableCell{
			Row: r0, Col: c0, RowSpan: r1 - r0, ColSpan: c1 - c0,
			Text: joinBlocks(parts),
		})
	}
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			if !occ[r][c] {
				return nil, nil
			}
		}
	}
	sort.Slice(cells, func(i, j int) bool {
		if cells[i].Row != cells[j].Row {
			return cells[i].Row < cells[j].Row
		}
		return cells[i].Col < cells[j].Col
	})
	return &Table{Rows: rows, Cols: cols, Cells: cells}, cellShapes
}

func joinBlocks(parts []string) string {
	if len(parts) == 1 {
		return parts[0]
	}
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += "\n"
		}
		out += p
	}
	return out
}

// isSmallPicture reuses the modern PPTX threshold filter for decorative small images.
func isSmallPicture(b [4]float64, slideW, slideH float64) bool {
	w, h := b[2]-b[0], b[3]-b[1]
	if w <= 0 || h <= 0 || slideW <= 0 || slideH <= 0 {
		return false
	}
	if w < 0.1*slideW || h < 0.1*slideH {
		return true
	}
	return w*h/(slideW*slideH) < 0.01
}

// slideElements extracts ordered elements (table/text/picture/chart) from the slide's OfficeArt shapes.
// Returns nil when no text/table/picture is obtained from shapes, letting the legacy text atom path act as fallback.
func slideElements(slideData []byte, images map[int]Image, slideW, slideH float64, masters map[int][]masterLevel, hyperlinks map[uint32]string, charts map[uint32]*xls.ChartTable) []Element {
	shapes, groups := collectSlideShapes(slideData, masters, hyperlinks)
	if len(shapes) == 0 {
		return nil
	}
	type orderedGroup struct {
		idx int
		g   groupInfo
	}
	gs := make([]orderedGroup, len(groups))
	for i, g := range groups {
		gs[i] = orderedGroup{idx: i, g: g}
	}
	sort.SliceStable(gs, func(i, j int) bool {
		if gs[i].g.authoritative != gs[j].g.authoritative {
			return gs[i].g.authoritative
		}
		return gs[i].g.order < gs[j].g.order
	})
	consumed := map[int]bool{}
	type orderedElement struct {
		order int
		el    Element
	}
	var elems []orderedElement
	for _, og := range gs {
		g := og.g
		skip := false
		for _, m := range g.members {
			if consumed[m] {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		tbl, used := tableFromGroup(g.members, shapes)
		if tbl == nil {
			continue
		}
		for _, m := range used {
			consumed[m] = true
		}
		elems = append(elems, orderedElement{order: g.order, el: Element{Kind: ElementTable, Table: tbl}})
	}
	textSeen := false
	for i := range shapes {
		if consumed[i] || shapes[i].background {
			continue
		}
		sh := &shapes[i]
		if sh.exObjID != 0 {
			if ct := charts[sh.exObjID]; ct != nil {
				elems = append(elems, orderedElement{order: sh.order, el: Element{Kind: ElementChart, Chart: ct}})
				if sh.sh.HasPib && sh.hasBox {
					if img, ok := images[sh.sh.Pib]; ok {
						im := img
						elems = append(elems, orderedElement{order: sh.order, el: Element{Kind: ElementPicture, Picture: &im}})
					}
				}
				continue
			}
		}
		if len(sh.text) > 0 {
			if !textSeen && !sh.authTitle && sh.placeholder && sh.hasBox && sh.bbox[1] <= slideH*0.35 &&
				!sh.text[0].List && utf8.RuneCountInString(strings.TrimSpace(sh.text[0].Text)) <= 200 {
				markFirstTitle(sh.text)
			}
			for _, b := range sh.text {
				elems = append(elems, orderedElement{order: sh.order, el: Element{Kind: ElementText, Block: b}})
			}
			textSeen = true
		}
		if sh.sh.HasPib && sh.hasBox {
			img, ok := images[sh.sh.Pib]
			if !ok {
				continue
			}
			if isSmallPicture(sh.bbox, slideW, slideH) {
				continue
			}
			im := img
			elems = append(elems, orderedElement{order: sh.order, el: Element{Kind: ElementPicture, Picture: &im}})
		}
	}
	if len(elems) == 0 {
		return nil
	}
	sort.SliceStable(elems, func(i, j int) bool { return elems[i].order < elems[j].order })
	out := make([]Element, len(elems))
	for i, e := range elems {
		out[i] = e.el
	}
	return out
}

// shapeFillColorHex reads the shape fill color from FOPT property 385
// (fillColor, COLORREF 0x00bbggrr). Scheme-index fills (0x08000000 flag)
// need the slide color scheme and are skipped.
func shapeFillColorHex(container officeart.Record) string {
	props := officeart.ShapeProps(container.Payload)
	v, ok := props[385]
	if !ok || v&0x08000000 != 0 {
		return ""
	}
	rgb := v & 0xFFFFFF
	r := rgb & 0xFF
	g := (rgb >> 8) & 0xFF
	b := (rgb >> 16) & 0xFF
	return fmt.Sprintf("%02X%02X%02X", r, g, b)
}

// placeholderPlacementID extracts the OEPlaceholderAtom placement id from a
// shape's ClientData (ok=false for non-placeholder shapes).
func placeholderPlacementID(containerPayload []byte) (int, bool) {
	for _, c := range officeartChildren(containerPayload) {
		if c.Type != 0xF011 { // OfficeArtClientData
			continue
		}
		var recs []officeartRecord
		if c.Ver == 0xF {
			flattenOfficeArt(c.Payload, &recs)
		} else {
			for _, d := range officeartChildren(c.Payload) {
				recs = append(recs, d.officeartRecord)
			}
		}
		for _, r := range recs {
			if r.Type == recOEPlaceholderAtom && len(r.Payload) >= 4 {
				id := int(int32(uint32(r.Payload[0]) | uint32(r.Payload[1])<<8 | uint32(r.Payload[2])<<16 | uint32(r.Payload[3])<<24))
				return id, true
			}
		}
	}
	return 0, false
}
