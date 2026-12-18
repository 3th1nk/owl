package xls

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func oaRec(ver, inst int, typ uint16, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.LittleEndian.PutUint16(out, uint16(ver&0xF)|uint16(inst<<4))
	binary.LittleEndian.PutUint16(out[2:], typ)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(payload)))
	copy(out[8:], payload)
	return out
}

func objSub(sub uint16, body []byte) []byte {
	out := make([]byte, 4+len(body))
	binary.LittleEndian.PutUint16(out, sub)
	binary.LittleEndian.PutUint16(out[2:], uint16(len(body)))
	copy(out[4:], body)
	return out
}

func objPayload(objType, id uint16, checked *bool) []byte {
	cmo := make([]byte, 8)
	binary.LittleEndian.PutUint16(cmo, objType)
	binary.LittleEndian.PutUint16(cmo[2:], id)
	out := objSub(0x0015, cmo)
	if checked != nil {
		st := make([]byte, 8)
		if *checked {
			binary.LittleEndian.PutUint16(st, 1)
		}
		out = append(out, objSub(0x0012, st)...)
	}
	out = append(out, objSub(0, nil)...)
	return out
}

// TestParseXLSObject verifies parsing of object type and check state from OBJ
// subrecords.
func TestParseXLSObject(t *testing.T) {
	checked := true
	obj, ok := parseXLSObject(objPayload(0x000B, 3, &checked))
	if !ok {
		t.Fatal("parseXLSObject failed")
	}
	if obj.objType != objTypeCheckbox || obj.id != 3 || obj.checked == nil || !*obj.checked {
		t.Errorf("object parse mismatch: %+v", obj)
	}
}

// TestReadXLSTxoText verifies wide/narrow character CONTINUE decoding of TXO
// text.
func TestReadXLSTxoText(t *testing.T) {
	base := make([]byte, 14)
	binary.LittleEndian.PutUint16(base[10:], 5)
	cont := make([]byte, 1+5*2)
	cont[0] = 0x01
	for i, u := range utf16.Encode([]rune("Hello")) {
		binary.LittleEndian.PutUint16(cont[1+i*2:], u)
	}
	got, ok := readXLSTxoText(base, [][]byte{cont})
	if !ok || got != "Hello" {
		t.Fatalf("wide-char TXO = %q, ok=%v", got, ok)
	}
	narrow := append([]byte{0x00}, []byte("abcde")...)
	binary.LittleEndian.PutUint16(base[10:], 5)
	got, ok = readXLSTxoText(base, [][]byte{narrow})
	if !ok || got != "abcde" {
		t.Fatalf("narrow-char TXO = %q, ok=%v", got, ok)
	}
}

// excelAnchorPayload builds an XLS OfficeArtClientAnchor
// (start_col@2/start_row@6).
func excelAnchorPayload(startRow, startCol, endRow, endCol int) []byte {
	b := make([]byte, 18)
	binary.LittleEndian.PutUint16(b[2:], uint16(startCol))
	binary.LittleEndian.PutUint16(b[6:], uint16(startRow))
	binary.LittleEndian.PutUint16(b[10:], uint16(endCol))
	binary.LittleEndian.PutUint16(b[14:], uint16(endRow))
	return b
}

func excelShapeRec(shapeID uint32, startRow, startCol int, pib int, hidden bool) []byte {
	fsp := make([]byte, 8)
	binary.LittleEndian.PutUint32(fsp, shapeID)
	var fopt []byte
	props := 0
	var propBytes []byte
	if pib > 0 {
		p := make([]byte, 6)
		binary.LittleEndian.PutUint16(p, 0x0104)
		binary.LittleEndian.PutUint32(p[2:], uint32(pib))
		propBytes = append(propBytes, p...)
		props++
	}
	if hidden {
		p := make([]byte, 6)
		binary.LittleEndian.PutUint16(p, 0x03BF)
		binary.LittleEndian.PutUint32(p[2:], 0x0002_0002)
		propBytes = append(propBytes, p...)
		props++
	}
	fopt = oaRec(3, props, 0xF00B, propBytes)
	payload := oaRec(2, 1, 0xF00A, fsp)
	payload = append(payload, fopt...)
	payload = append(payload, oaRec(0, 0, 0xF010, excelAnchorPayload(startRow, startCol, startRow+1, startCol+1))...)
	return oaRec(0xF, 0, 0xF004, payload)
}

// TestBindXLSObjects verifies ordered shape/OBJ binding: text boxes merged into
// cells, checkbox markers, picture anchors, and hidden shapes skipped.
func TestBindXLSObjects(t *testing.T) {
	drawing := append(excelShapeRec(1, 0, 1, 0, false), excelShapeRec(2, 1, 0, 1, false)...)
	drawing = append(drawing, excelShapeRec(3, 2, 2, 0, false)...)
	drawing = append(drawing, excelShapeRec(4, 3, 0, 0, true)...)
	checked := true
	objects := []xlsObject{
		{objType: objTypeTextbox, text: "Hint text"},
		{objType: objTypePicture},
		{objType: objTypeCheckbox, checked: &checked, text: " Check "},
		{objType: objTypeTextbox, text: "hidden shape should not appear"},
	}
	bstore := map[int]Image{1: {Data: []byte{0x89, 'P', 'N', 'G'}, Ext: "png", MIME: "image/png"}}
	sb := &sheetBuilder{cells: map[int]map[int]rawCell{}}
	bindXLSObjects(sb, objects, drawing, bstore, nil, 0, nil)

	if got := sb.cells[0][1].text; got != "Hint text" {
		t.Errorf("text box text not merged into anchor cell: %q", got)
	}
	if got := sb.cells[2][2].text; got != "[x] Check" {
		t.Errorf("checkbox marker mismatch: %q", got)
	}
	if cells, ok := sb.cells[3]; ok && cells[0].text != "" {
		t.Errorf("hidden shape not skipped: %q", cells[0].text)
	}
	if len(sb.images) != 1 || sb.images[0].Row != 1 || sb.images[0].Col != 0 || sb.images[0].Ext != "png" {
		t.Errorf("picture anchor/payload mismatch: %+v", sb.images)
	}
}

// TestDecodeExcelBStore verifies decoding of BSE entries in MSODRAWINGGROUP by
// 1-based index.
func TestDecodeExcelBStore(t *testing.T) {
	// Build a minimal FBSE: offset 28 points to the embedded BLIP record;
	// DecodeBSE locates the embedded record at 36+nameLen.
	blip := oaRec(0, 0x6E0, 0xF01E, append(bytesRepeat(0x00, 16), append([]byte{0}, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}...)...))
	bse := make([]byte, 36)
	binary.LittleEndian.PutUint32(bse[28:], 0)
	bse = append(bse, blip...)
	group := oaRec(0xF, 0, 0xF001, oaRec(0, 0, 0xF007, bse))
	imgs := decodeExcelBStore(group)
	if len(imgs) != 1 {
		t.Fatalf("BStore decoded images = %d, want 1", len(imgs))
	}
	if img := imgs[1]; img.Ext != "png" || len(img.Data) == 0 {
		t.Errorf("BStore image decode mismatch: ext=%q len=%d", img.Ext, len(img.Data))
	}
}

func bytesRepeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}
