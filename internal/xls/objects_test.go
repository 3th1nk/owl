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

// TestParseXLSObject 验证 OBJ subrecords 的对象类型/复选状态解析。
func TestParseXLSObject(t *testing.T) {
	checked := true
	obj, ok := parseXLSObject(objPayload(0x000B, 3, &checked))
	if !ok {
		t.Fatal("parseXLSObject 失败")
	}
	if obj.objType != objTypeCheckbox || obj.id != 3 || obj.checked == nil || !*obj.checked {
		t.Errorf("对象解析不符: %+v", obj)
	}
}

// TestReadXLSTxoText 验证 TXO 文本的宽字符/窄字符 CONTINUE 解码。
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
		t.Fatalf("宽字符 TXO = %q, ok=%v", got, ok)
	}
	narrow := append([]byte{0x00}, []byte("abcde")...)
	binary.LittleEndian.PutUint16(base[10:], 5)
	got, ok = readXLSTxoText(base, [][]byte{narrow})
	if !ok || got != "abcde" {
		t.Fatalf("窄字符 TXO = %q, ok=%v", got, ok)
	}
}

// excelAnchorPayload 构造 XLS OfficeArtClientAnchor（start_col@2/start_row@6）。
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

// TestBindXLSObjects 验证形状/OBJ 按序绑定：文本框并入单元格、复选框
// 标记、图片锚点与隐藏形状跳过。
func TestBindXLSObjects(t *testing.T) {
	drawing := append(excelShapeRec(1, 0, 1, 0, false), excelShapeRec(2, 1, 0, 1, false)...)
	drawing = append(drawing, excelShapeRec(3, 2, 2, 0, false)...)
	drawing = append(drawing, excelShapeRec(4, 3, 0, 0, true)...)
	checked := true
	objects := []xlsObject{
		{objType: objTypeTextbox, text: "提示文本"},
		{objType: objTypePicture},
		{objType: objTypeCheckbox, checked: &checked, text: " 勾选 "},
		{objType: objTypeTextbox, text: "隐藏形状不应出现"},
	}
	bstore := map[int]Image{1: {Data: []byte{0x89, 'P', 'N', 'G'}, Ext: "png", MIME: "image/png"}}
	sb := &sheetBuilder{cells: map[int]map[int]rawCell{}}
	bindXLSObjects(sb, objects, drawing, bstore, nil, 0, nil)

	if got := sb.cells[0][1].text; got != "提示文本" {
		t.Errorf("文本框文本未并入锚点格: %q", got)
	}
	if got := sb.cells[2][2].text; got != "[x] 勾选" {
		t.Errorf("复选框标记不符: %q", got)
	}
	if cells, ok := sb.cells[3]; ok && cells[0].text != "" {
		t.Errorf("隐藏形状未跳过: %q", cells[0].text)
	}
	if len(sb.images) != 1 || sb.images[0].Row != 1 || sb.images[0].Col != 0 || sb.images[0].Ext != "png" {
		t.Errorf("图片锚点/载荷不符: %+v", sb.images)
	}
}

// TestDecodeExcelBStore 验证 MSODRAWINGGROUP 内 BSE 按 1 基序号解码。
func TestDecodeExcelBStore(t *testing.T) {
	// 构造最小 FBSE：偏移 28 指向内嵌 BLIP 记录；DecodeBSE 按 36+nameLen
	// 找内嵌记录。
	blip := oaRec(0, 0x6E0, 0xF01E, append(bytesRepeat(0x00, 16), append([]byte{0}, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}...)...))
	bse := make([]byte, 36)
	binary.LittleEndian.PutUint32(bse[28:], 0)
	bse = append(bse, blip...)
	group := oaRec(0xF, 0, 0xF001, oaRec(0, 0, 0xF007, bse))
	imgs := decodeExcelBStore(group)
	if len(imgs) != 1 {
		t.Fatalf("BStore 解码图片数 = %d, 期望 1", len(imgs))
	}
	if img := imgs[1]; img.Ext != "png" || len(img.Data) == 0 {
		t.Errorf("BStore 图片解码不符: ext=%q len=%d", img.Ext, len(img.Data))
	}
}

func bytesRepeat(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}
