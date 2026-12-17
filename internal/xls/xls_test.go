package xls

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func TestParseFont(t *testing.T) {
	data := make([]byte, 16+5)
	binary.LittleEndian.PutUint16(data[0:], 280)    // 高度 14pt（twips/20）
	binary.LittleEndian.PutUint16(data[2:], 0x0002) // grbit italic
	binary.LittleEndian.PutUint16(data[6:], 700)    // 字重 bold
	data[14] = 5
	data[15] = 0 // 压缩单字节名字
	copy(data[16:], "Arial")
	f := parseFont(data)
	if f.Name != "Arial" || f.Size != 14 || !f.Bold || !f.Italic {
		t.Errorf("parseFont = %+v", f)
	}
}

func TestReadHyperlinkTarget(t *testing.T) {
	url := "https://example.com/x"
	u := utf16.Encode([]rune(url))
	payload := make([]byte, 36+len(u)*2)
	binary.LittleEndian.PutUint32(payload[24:], 2)           // version
	binary.LittleEndian.PutUint32(payload[28:], 0x01|0x0100) // hyperlink + unicode target
	binary.LittleEndian.PutUint32(payload[32:], uint32(len(u)))
	for i, c := range u {
		binary.LittleEndian.PutUint16(payload[36+i*2:], c)
	}
	if got := readHyperlinkTarget(payload); got != url {
		t.Errorf("readHyperlinkTarget = %q, 期望 %q", got, url)
	}
}
