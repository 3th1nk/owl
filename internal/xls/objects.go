package xls

// XLS 嵌入对象（对照 DocVortex xls/parser.py 与 legacy/officeart.py）：
// MSODRAWINGGROUP 的 BStore 图片、MSODRAWING 形状锚点、OBJ 记录绑定
// 文本框/复选框/图片，TXO 提供文本框可见文本。

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"

	"github.com/3th1nk/owl/internal/officeart"
)

const (
	recMSODrawingGroup = 0x00EB
	recMSODrawing      = 0x00EC
	recObj             = 0x005D
	recTXO             = 0x01B6

	objTypeChart    = 0x0005
	objTypeTextbox  = 0x0006
	objTypePicture  = 0x0008
	objTypeCheckbox = 0x000B
)

// Image 为工作表嵌入图片（锚点左上角单元格 + 解码后的载荷）。
type Image struct {
	Row  int
	Col  int
	Data []byte
	Ext  string
	MIME string
}

// decodeExcelBStore 按 1 基 BSE 序号解码 MSODRAWINGGROUP 中的图片资源。
func decodeExcelBStore(groupData []byte) map[int]Image {
	out := map[int]Image{}
	if len(groupData) == 0 {
		return out
	}
	idx := 0
	officeart.Walk(groupData, func(r officeart.Record) {
		if r.Type != officeart.RecordBSE {
			return
		}
		idx++
		if img, ok := officeart.DecodeBSE(r.Payload, nil); ok {
			out[idx] = Image{Data: img.Data, Ext: img.Ext, MIME: img.MIME}
		}
	})
	return out
}

// excelShape 为 MSODRAWING 中可与 OBJ 按序绑定的形状。
type excelShape struct {
	hidden    bool
	hasAnchor bool
	startRow  int
	startCol  int
	endRow    int
	endCol    int
	pib       int
	hasPib    bool
}

// extractExcelShapes 按 drawing 顺序提取 SpContainer 形状（含锚点与 pib）。
func extractExcelShapes(data []byte) []excelShape {
	var out []excelShape
	if len(data) == 0 {
		return out
	}
	officeart.Walk(data, func(r officeart.Record) {
		if r.Type != officeart.RecordSpContainer {
			return
		}
		sh, ok := officeart.ShapeFromContainer(r.Payload)
		if !ok {
			return
		}
		var shape excelShape
		shape.hidden = sh.Hidden
		shape.pib, shape.hasPib = sh.Pib, sh.HasPib
		for _, c := range officeart.Children(r.Payload) {
			if c.Type == officeart.RecordClientAnchor && len(c.Payload) >= 18 {
				shape.startCol = int(binary.LittleEndian.Uint16(c.Payload[2:]))
				shape.startRow = int(binary.LittleEndian.Uint16(c.Payload[6:]))
				shape.endCol = int(binary.LittleEndian.Uint16(c.Payload[10:]))
				shape.endRow = int(binary.LittleEndian.Uint16(c.Payload[14:]))
				shape.hasAnchor = true
				break
			}
		}
		if !shape.hasAnchor && !shape.hasPib {
			return
		}
		out = append(out, shape)
	})
	return out
}

// xlsObject 为一个 OBJ 记录及其后续 TXO 文本。
type xlsObject struct {
	objType int
	id      int
	checked *bool
	text    string
}

// parseXLSObject 解析 OBJ subrecords 中的对象类型、id 与复选状态。
func parseXLSObject(payload []byte) (xlsObject, bool) {
	obj := xlsObject{objType: -1}
	pos := 0
	for pos+4 <= len(payload) {
		sub := binary.LittleEndian.Uint16(payload[pos:])
		ln := int(binary.LittleEndian.Uint16(payload[pos+2:]))
		pos += 4
		if pos+ln > len(payload) {
			break
		}
		body := payload[pos : pos+ln]
		switch sub {
		case 0x0015: // ftCmo
			if len(body) >= 4 {
				obj.objType = int(binary.LittleEndian.Uint16(body))
				obj.id = int(binary.LittleEndian.Uint16(body[2:]))
			}
		case 0x0012: // ftNmo / ctrl props
			if len(body) >= 2 {
				st := int(binary.LittleEndian.Uint16(body))
				if st == 0 || st == 1 {
					b := st == 1
					obj.checked = &b
				}
			}
		}
		pos += ln
		if sub == 0 {
			break
		}
	}
	if obj.objType < 0 {
		return xlsObject{}, false
	}
	return obj, true
}

// cleanXLSText 规范换行并移除不可见控制字符（保留 \t 与 \n）。
func cleanXLSText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimRight(s, "\x00")
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\t' || r == '\n' || r >= 0x20 {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// readXLSTxoText 读取 TXO 记录文本：字符数在 base 偏移 10，文本位于后续
// CONTINUE 段（每段首字节 bit0 表示 UTF-16 宽字符）。
func readXLSTxoText(base []byte, cont [][]byte) (string, bool) {
	if len(base) < 14 {
		return "", false
	}
	cch := int(binary.LittleEndian.Uint16(base[10:]))
	if cch <= 0 {
		return "", true
	}
	units := make([]uint16, 0, cch)
	remaining := cch
	for _, seg := range cont {
		if remaining <= 0 {
			break
		}
		if len(seg) == 0 {
			continue
		}
		wide := seg[0]&0x01 != 0
		payload := seg[1:]
		if wide {
			take := len(payload) / 2
			if take > remaining {
				take = remaining
			}
			for i := 0; i < take; i++ {
				units = append(units, binary.LittleEndian.Uint16(payload[i*2:]))
			}
			remaining -= take
		} else {
			take := len(payload)
			if take > remaining {
				take = remaining
			}
			for i := 0; i < take; i++ {
				units = append(units, uint16(payload[i]))
			}
			remaining -= take
		}
	}
	return cleanXLSText(string(utf16.Decode(units))), true
}

// appendCellText 把绘图对象文本追加到锚点单元格（多段以换行连接）。
func (sb *sheetBuilder) appendCellText(row, col int, text string) {
	if text == "" || row < 0 || col < 0 || row > 65535 || col > 255 {
		return
	}
	m := sb.cells[row]
	if m == nil {
		m = map[int]rawCell{}
		sb.cells[row] = m
	}
	c := m[col]
	if c.text != "" {
		c.text += "\n" + text
	} else {
		c.text = text
	}
	m[col] = c
}

// bindXLSObjects 按 drawing/OBJ 顺序绑定文本框、复选框、图片与内嵌图表。
func bindXLSObjects(sb *sheetBuilder, objects []xlsObject, drawing []byte, bstore map[int]Image, chartStreams [][]biffRecord, sheetIndex int, externSheets []int) {
	if len(objects) == 0 {
		return
	}
	shapes := extractExcelShapes(drawing)
	chartIdx := 0
	for i, obj := range objects {
		if i >= len(shapes) {
			break
		}
		sh := shapes[i]
		if obj.objType == objTypeChart {
			k := chartIdx
			chartIdx++
			if sh.hidden || !sh.hasAnchor || k >= len(chartStreams) {
				continue
			}
			if rows, cols, ok := chartSourceAxes(chartStreams[k], sheetIndex, externSheets); ok {
				sb.charts = append(sb.charts, xlsChartSpec{
					row: sh.startRow, col: sh.startCol,
					sourceSheet: sheetIndex, rows: rows, cols: cols,
				})
			}
			continue
		}
		if sh.hidden || !sh.hasAnchor {
			continue
		}
		row, col := sh.startRow, sh.startCol
		switch obj.objType {
		case objTypeTextbox:
			sb.appendCellText(row, col, obj.text)
		case objTypeCheckbox:
			if obj.checked != nil {
				marker := "[ ]"
				if *obj.checked {
					marker = "[x]"
				}
				line := marker
				if cap := strings.TrimSpace(obj.text); cap != "" {
					line += " " + cap
				}
				sb.appendCellText(row, col, line)
			}
		}
		if obj.objType == objTypePicture || sh.hasPib {
			if img, ok := bstore[sh.pib]; ok {
				sb.images = append(sb.images, Image{
					Row: row, Col: col,
					Data: img.Data, Ext: img.Ext, MIME: img.MIME,
				})
			}
		}
	}
}

// bindXLSNotes 按 NOTE.idObj 找到对应 OBJ（批注对象 0x19）的 TXO 文本，
// 绑定到单元格批注（一个批注一条 NOTE，文本在同 OBJ 之后的 TXO）。
func bindXLSNotes(sb *sheetBuilder, notes []xlsNote, objects []xlsObject) {
	if len(notes) == 0 {
		return
	}
	texts := map[int]string{}
	for _, obj := range objects {
		if obj.id != 0 {
			texts[obj.id] = obj.text
		}
	}
	for _, n := range notes {
		text := texts[n.idObj]
		if strings.TrimSpace(text) == "" {
			continue
		}
		sb.notes = append(sb.notes, xlsCellNote{row: n.row, col: n.col, text: text, author: n.author})
	}
}
