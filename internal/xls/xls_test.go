package xls

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func TestParseFont(t *testing.T) {
	data := make([]byte, 16+5)
	binary.LittleEndian.PutUint16(data[0:], 280)    // height 14pt (twips/20)
	binary.LittleEndian.PutUint16(data[2:], 0x0002) // grbit italic
	binary.LittleEndian.PutUint16(data[6:], 700)    // weight bold
	data[14] = 5
	data[15] = 0 // compressed single-byte name
	copy(data[16:], "Arial")
	f := parseFont(data, true, 1252)
	if f.Name != "Arial" || f.Size != 14 || !f.Bold || !f.Italic {
		t.Errorf("parseFont = %+v", f)
	}
	// BIFF5: 14-byte header + cch u8 + codepage single-byte name.
	legacy := make([]byte, 15+5)
	binary.LittleEndian.PutUint16(legacy[0:], 220)
	binary.LittleEndian.PutUint16(legacy[6:], 700)
	legacy[14] = 5
	copy(legacy[15:], "Arial")
	lf := parseFont(legacy, false, 1252)
	if lf.Name != "Arial" || lf.Size != 11 || !lf.Bold || lf.Italic {
		t.Errorf("parseFont BIFF5 = %+v", lf)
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
		t.Errorf("readHyperlinkTarget = %q, want %q", got, url)
	}
}

// TestXlsHorizAlign verifies the 3-bit alc mapping for BIFF8 XF bytes.
func TestXlsHorizAlign(t *testing.T) {
	cases := map[int]string{0: "", 1: "left", 2: "center", 3: "right", 4: "", 5: "justify", 6: "", 7: ""}
	for v, want := range cases {
		if got := xlsHorizAlign(v); got != want {
			t.Errorf("xlsHorizAlign(%d) = %q, want %q", v, got, want)
		}
	}
}
