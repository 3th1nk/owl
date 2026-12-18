package xls

// XLS embedded objects (cross-checked against DocVortex xls/parser.py and
// legacy/officeart.py): BStore images in MSODRAWINGGROUP, shape anchors in
// MSODRAWING, and OBJ records binding text boxes/checkboxes/pictures; TXO
// provides the visible text of text boxes.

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

// Image is a picture embedded in a worksheet (top-left anchor cell + decoded
// payload).
type Image struct {
	Row  int
	Col  int
	Data []byte
	Ext  string
	MIME string
}

// decodeExcelBStore decodes picture resources in MSODRAWINGGROUP keyed by
// 1-based BSE index.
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

// excelShape is a shape in MSODRAWING that can be bound to an OBJ in order.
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

// extractExcelShapes extracts SpContainer shapes (including anchor and pib) in
// drawing order.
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

// xlsObject is an OBJ record and its trailing TXO text.
type xlsObject struct {
	objType int
	id      int
	checked *bool
	text    string
}

// parseXLSObject parses object type, id and check state from OBJ subrecords.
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

// cleanXLSText normalizes newlines and removes invisible control characters
// (keeping \t and \n).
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

// readXLSTxoText reads TXO record text: the character count is at offset 10 of
// base, and the text lives in subsequent CONTINUE segments (bit0 of each
// segment's first byte indicates UTF-16 wide characters).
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

// appendCellText appends drawing-object text to the anchor cell (multiple
// segments joined by newlines).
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

// bindXLSObjects binds text boxes, checkboxes, pictures and embedded charts in
// drawing/OBJ order.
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

// bindXLSNotes finds the TXO text of the OBJ matching NOTE.idObj (comment
// object 0x19) and binds it to the cell comment (one NOTE per comment; the
// text is in the TXO following that OBJ).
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
