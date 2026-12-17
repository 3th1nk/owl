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

// Image 为 DOC 内嵌/浮动图片载荷。
type Image struct {
	Data []byte
	Ext  string
	MIME string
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

// floatingPictures 解析 DOC 浮动图片并按锚点 CP 返回（隐藏形状跳过）。
func floatingPictures(wordDoc, table []byte) []positionedImage {
	shapeFC, shapeLCB := fibPair(wordDoc, 40)
	dggFC, dggLCB := fibPair(wordDoc, 50)
	if shapeLCB <= 0 || dggLCB <= 0 || shapeFC < 0 || dggFC < 0 ||
		shapeFC+shapeLCB > len(table) || dggFC+dggLCB > len(table) {
		return nil
	}
	plc := table[shapeFC : shapeFC+shapeLCB]
	n := (len(plc) - 4) / 30 // Plc：n+1 个 u32 CP + n 个 26 字节项
	if n <= 0 || 4*(n+1)+n*26 > len(plc) {
		return nil
	}
	cps := make([]int, n)
	for i := 0; i < n; i++ {
		cps[i] = int(binary.LittleEndian.Uint32(plc[i*4:]))
	}
	items := plc[4*(n+1):]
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
	anchors := make([][2]int, 0, n)
	for i := 0; i < n; i++ {
		item := items[i*26:]
		if len(item) < 4 {
			break
		}
		anchors = append(anchors, [2]int{int(binary.LittleEndian.Uint32(item)), cps[i]})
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
		anchorCP, found := 0, false
		for _, a := range anchors {
			if a[0] == id {
				anchorCP, found = a[1], true
				break
			}
		}
		if !found {
			bestID := -1
			for _, a := range anchors {
				if a[0] <= id && a[0] > bestID {
					bestID, anchorCP, found = a[0], a[1], true
				}
			}
		}
		if !found {
			continue
		}
		out = append(out, positionedImage{cp: anchorCP, img: img})
	}
	return out
}
