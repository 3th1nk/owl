package ppt

// PPT 形状几何、图片与表格恢复（对照 DocVortex ppt/parser.py）：
// OfficeArt SpContainer 递归收集叶子 shape（继承 SpgrContainer 的
// group 坐标映射），按 BStore 的 1 基序号取图片（Pictures 流延迟存储
// 优先、BSE 内嵌兜底）；fIsTable 形状组按矩形单元格边界聚类恢复
// 含合并跨度的逻辑网格（非 fIsTable 组也尝试恢复，优先权威组）。

import (
	"encoding/binary"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/3th1nk/owl/internal/officeart"
	"github.com/3th1nk/owl/internal/xls"
)

// recPPDrawing 为幻灯片内的 PPDrawing 容器记录类型。
const recPPDrawing = 0x040C

// Image 为 PPT 图片载荷。
type Image struct {
	Data []byte
	Ext  string
	MIME string
}

// TableCell 为 PPT 表格恢复出的持有格（起点行列 + 跨度 + 文本）。
type TableCell struct {
	Row, Col         int
	RowSpan, ColSpan int
	Text             string
}

// Table 为 PPT 形状组恢复出的表格网格。
type Table struct {
	Rows  int
	Cols  int
	Cells []TableCell
}

// Element 为按形状遍历序输出的幻灯片元素。
type Element struct {
	Kind    ElementKind
	Block   Block
	Table   *Table
	Picture *Image
	Chart   *xls.ChartTable
}

// ElementKind 为元素类型。
type ElementKind int

const (
	ElementText ElementKind = iota
	ElementTable
	ElementPicture
	ElementChart
)

// groupSpace 为 SpgrContainer 的坐标映射（子坐标 → 幻灯片坐标）。
type groupSpace struct {
	coordL, coordT, coordR, coordB float64
	absL, absT, absR, absB         float64
}

// shapeInfo 为收集到的叶子形状。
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
}

// groupInfo 为一个 SpgrContainer 组及其直接成员形状下标。
type groupInfo struct {
	order         int
	authoritative bool
	members       []int
}

// findContainerRecord 在 b 的 OfficeArt 容器树中查找首个指定类型记录。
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

// slideSize 从 DocumentAtom（0x03E9）读取幻灯片尺寸（master units）。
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

// pictureMap 按 BStore 的 1 基 BSE 序号建立图片资源映射。优先使用
// BSE payload 偏移 28 指向 Pictures 流中的记录；失败回退 BSE 内嵌。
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

// rawClientRect 解析 OfficeArtClientAnchor（top,left,right,bottom 四 int16）。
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

// rawChildRect 解析 OfficeArtChildAnchor（left,top,right,bottom 四 int32）。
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

// mapGroupRect 把组内坐标矩形线性映射到幻灯片坐标。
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

// groupSpaceOf 解析组成员形状的坐标系与它在父坐标系中的外框。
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

// shapeBBox 解析 shape 的锚点矩形并应用父组坐标映射。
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

// isBackgroundShape 判断 FSP 标志是否把 shape 标记为背景。
func isBackgroundShape(container officeart.Record) bool {
	for _, c := range officeart.Children(container.Payload) {
		if c.Type != officeart.RecordFSP || len(c.Payload) < 8 {
			continue
		}
		return binary.LittleEndian.Uint32(c.Payload[4:])&0x0000_0400 != 0
	}
	return false
}

// shapeTextBlocks 收集 shape 的 ClientTextbox 文本并按 StyleTextPropAtom
// 与母版默认样式解析为带样式/列表/链接的段落块；authTitle 表示文本类型
// 为权威标题（TextHeaderAtom 0/6）。多条文本内容按文档序拼接。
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

// markFirstTitle 把首个非列表段落标记为标题。
func markFirstTitle(blocks []Block) {
	for i := range blocks {
		if !blocks[i].List {
			blocks[i].Title = true
			return
		}
	}
}

// collectSlideShapes 递归收集 slide 的形状（含组坐标映射与组-成员关系）。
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

// clusterCoords 把坐标按聚类容差合并（取簇均值）。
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

// boundaryIndex 在边界数组中查找与 value 相差不超过 tolerance 的下标。
func boundaryIndex(boundaries []float64, value, tolerance float64) (int, bool) {
	for i, b := range boundaries {
		if d := b - value; d >= -tolerance && d <= tolerance {
			return i, true
		}
	}
	return 0, false
}

// isLineShapeType 判断 MSOSPT 类型是否只贡献边界、不作单元格。
func isLineShapeType(t int) bool {
	switch t {
	case 20, 32, 33, 34, 35, 36, 37, 38, 39, 40:
		return true
	}
	return false
}

// tableFromGroup 从一个形状组的矩形单元格恢复含合并跨度的网格。
// 返回表格与消耗的成员形状下标（失败返回 nil）。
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

// isSmallPicture 复用现代 PPTX 的装饰性小图阈值过滤。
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

// slideElements 从 slide 的 OfficeArt 形状提取有序元素（表格/文本/图片/图表）。
// 无法从形状获得任何文本/表格/图片时返回 nil，由旧文本原子路径兜底。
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
