package doc

// DOC 图片解析（对照 DocVortex doc/images.py）：
// 内联图片：CHPX sprmCPicLocation 指向 Data 流中的 PICFAndOfficeArtData
// （u32 总长 + u16 头长 + OfficeArt 数据），深度优先取首个 BLIP；老格式
// 无 OfficeArt 时按图片魔数扫描 PICF 尾部的原始位图。
// 浮动图片：FIB 第 40 对（PlcfSpaMom，CP↔shapeId 锚点）与第 50 对
// （DggInfo，OfficeArt 绘图含 BStore 图片资源）→ 按 shape 的 pib 取出
// 图片并锚定到正文 CP。

import (
	"bytes"
	"encoding/binary"
	"sort"

	"github.com/3th1nk/owl/internal/officeart"
)

// Box 为浮动形状矩形（pt，页面左上原点，[MS-DOC] Rca）。
type Box struct {
	X0, Y0 float64
	X1, Y1 float64
}

// Image 为 DOC 内嵌/浮动图片载荷。Box 为浮动图片的 SPA 形状矩形
// （pt；内联图片与无量纲形状为 nil）。
type Image struct {
	Data []byte
	Ext  string
	MIME string
	Box  *Box
}

// positionedImage 为按正文 CP 锚定的浮动图片。
type positionedImage struct {
	cp  int
	img Image
}

// inlinePicture 从 Data 流 offset 处的 PICFAndOfficeArtData 解码图片。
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
	// 少量旧文件把原始位图直接放在 PICF 尾部：按魔数尽力保留。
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

// decodeBStore 按 1 基 BSE 序号解码绘图（DggInfo）中的图片资源。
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

// spaAnchor 为 PlcfSpaMom 中一项：锚点 CP、shape id 与形状矩形。
type spaAnchor struct {
	shapeID int
	cp      int
	box     *Box
}

// parseSpaAnchors 解析 PlcfSpaMom（FIB 第 40 对）的 CP 数组与 26 字节
// SPA 项（[MS-DOC] 2.8.27 PlcfSpa / 2.9.227 Spa）：lid 4 + Rca 16
// （left/top/right/bottom，twips）+ 位标志 2（bx/by/wr/wrk…）+ cTxbx 4。
// 矩形原点由 bx/by 决定：页边直接取 rca；页边距/栏首按节左边距、
// 上边距/段落顶按节上边距近似（DOC 无排版引擎，栏首与段落顶无法
// 精确定位），twips→pt 除以 20。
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

// spaBox 把单个 SPA 项的 rca 换算为页面矩形（pt）；空矩形返回 nil。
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
	case 0, 2: // 页边距 / 栏首（按节左边距近似）
		ox = float64(leftMargin) / 20
	}
	switch by {
	case 0, 2: // 页上边距 / 段落顶（按节上边距近似）
		oy = float64(topMargin) / 20
	}
	return &Box{
		X0: float64(left)/20 + ox,
		Y0: float64(top)/20 + oy,
		X1: float64(right)/20 + ox,
		Y1: float64(bottom)/20 + oy,
	}
}

// sectionMargin 为节（PlcfSed，FIB 第 6 对）的页面左/上边距（twips）。
type sectionMargin struct {
	cp        int
	left, top int
}

// sectionMargins 解析 PlcfSed 与各节 SEPX（WordDocument 流）中的
// sprmSDxaLeft/sprmSDyaTop 页面边距。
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
					case 0xB021: // sprmSDxaLeft：节左边距
						if len(operand) >= 2 {
							m.left = int(binary.LittleEndian.Uint16(operand))
						}
					case 0x9023: // sprmSDyaTop：节上边距（负值为固定边距，取绝对值）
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

// marginsAt 取包含 CP 的节边距（PlcfSed CP 为节起始）。
func marginsAt(secs []sectionMargin, cp int) (left, top int) {
	for _, s := range secs {
		if s.cp <= cp {
			left, top = s.left, s.top
		}
	}
	return
}

// floatingPictures 解析 DOC 浮动图片并按锚点 CP 返回（隐藏形状跳过）。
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
		cursor++ // OfficeArtWordDrawing 在 DgContainer 前有主/标签字节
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
