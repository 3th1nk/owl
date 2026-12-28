package xls

import (
	"encoding/binary"
	"reflect"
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

// TestParseSSTRichRuns verifies that SST rich strings yield their formatting
// runs and that the cursor stays aligned for the strings that follow (runs and
// ExtRst payload must be skipped exactly).
func TestParseSSTRichRuns(t *testing.T) {
	var b []byte
	put16 := func(v int) { b = binary.LittleEndian.AppendUint16(b, uint16(v)) }
	put32 := func(v uint32) { b = binary.LittleEndian.AppendUint32(b, v) }
	put32(3) // cstTotal
	put32(3) // cstUnique
	// String 1: rich, compressed (flags 0x08), cch=5, cRun=2 (cRun precedes the
	// character data), then the two FormatRun entries.
	put16(5)
	b = append(b, 0x08)
	put16(2)
	b = append(b, "Hello"...)
	put16(0)
	put16(1)
	put16(3)
	put16(2)
	// String 2: plain with ExtRst (flags 0x04), cch=3, cbExtRst=2 before the
	// character data, then the ExtRst payload.
	put16(3)
	b = append(b, 0x04)
	put32(2)
	b = append(b, "abc"...)
	b = append(b, 0xAA, 0xBB)
	// String 3: plain; parses only when the cursor stayed aligned.
	put16(2)
	b = append(b, 0x00)
	b = append(b, "ok"...)

	got := parseSST([][]byte{b})
	if len(got) != 3 {
		t.Fatalf("parseSST len = %d, want 3: %+v", len(got), got)
	}
	if got[0].text != "Hello" {
		t.Errorf("string[0] = %q", got[0].text)
	}
	if want := []RichRun{{Start: 0, Font: 1}, {Start: 3, Font: 2}}; !reflect.DeepEqual(got[0].runs, want) {
		t.Errorf("runs[0] = %+v, want %+v", got[0].runs, want)
	}
	if got[1].text != "abc" || got[1].runs != nil {
		t.Errorf("string[1] = %+v", got[1])
	}
	if got[2].text != "ok" {
		t.Errorf("string[2] = %q (cursor misaligned after the rich string)", got[2].text)
	}
}

// TestRStringRuns verifies the formatting runs of a BIFF8 RSTRING record body
// (cch + flags + characters, then cRun and cRun FormatRun entries).
func TestRStringRuns(t *testing.T) {
	body := binary.LittleEndian.AppendUint16(nil, 4) // cch
	body = append(body, 0x01)                        // high byte
	for _, u := range utf16.Encode([]rune("Rich")) {
		body = binary.LittleEndian.AppendUint16(body, u)
	}
	body = binary.LittleEndian.AppendUint16(body, 2) // cRun
	body = binary.LittleEndian.AppendUint16(body, 0)
	body = binary.LittleEndian.AppendUint16(body, 3)
	body = binary.LittleEndian.AppendUint16(body, 2)
	body = binary.LittleEndian.AppendUint16(body, 1)
	want := []RichRun{{Start: 0, Font: 3}, {Start: 2, Font: 1}}
	if got := rstringRuns(body, true); !reflect.DeepEqual(got, want) {
		t.Errorf("rstringRuns = %+v, want %+v", got, want)
	}
	plain := binary.LittleEndian.AppendUint16(nil, 2)
	plain = append(plain, 0x00)
	plain = append(plain, "ab"...)
	if got := rstringRuns(plain, true); got != nil {
		t.Errorf("rstringRuns(plain) = %+v, want nil", got)
	}
	if got := rstringRuns(body, false); got != nil {
		t.Errorf("rstringRuns(BIFF5) = %+v, want nil", got)
	}
}

// TestResolveRuns verifies UTF-16 to rune offset conversion and font table
// resolution (out-of-range indices yield a nil font, offsets clamp).
func TestResolveRuns(t *testing.T) {
	fonts := []Font{{Name: "Arial", Size: 11}, {Name: "Courier", Size: 9, Bold: true}}
	text := "a😀b" // UTF-16 units: a=0, 😀=1..2, b=3
	got := resolveRuns(text, []RichRun{{Start: 0, Font: 1}, {Start: 3, Font: 7}, {Start: 99, Font: 0}}, fonts, true)
	if len(got) != 3 {
		t.Fatalf("resolveRuns len = %d, want 3", len(got))
	}
	if got[0].Start != 0 || got[0].Font == nil || got[0].Font.Name != "Courier" || !got[0].Font.Bold {
		t.Errorf("run[0] = %+v", got[0])
	}
	if got[1].Start != 2 || got[1].Font != nil {
		t.Errorf("run[1] = %+v, want rune offset 2 and nil font", got[1])
	}
	if got[2].Start != 3 || got[2].Font == nil || got[2].Font.Name != "Arial" {
		t.Errorf("run[2] = %+v, want clamped offset 3", got[2])
	}
	if resolveRuns(text, nil, fonts, true) != nil {
		t.Errorf("resolveRuns(nil runs) should be nil")
	}
}

// TestFontAt verifies the BIFF8 font index gap ("there is no 4"): indices >= 4
// map one position earlier in the file-order font list, BIFF5 uses them as is.
func TestFontAt(t *testing.T) {
	fonts := []Font{{Name: "F0"}, {Name: "F1"}, {Name: "F2"}, {Name: "F3"}, {Name: "F5"}, {Name: "F6"}}
	cases := []struct {
		idx   int
		biff8 bool
		want  string
		ok    bool
	}{
		{3, true, "F3", true},
		{4, true, "F3", true}, // index 4 does not exist; it resolves to the 4th record
		{5, true, "F5", true},
		{6, true, "F6", true},
		{7, true, "", false},
		{4, false, "F5", true},
		{5, false, "F6", true},
		{6, false, "", false},
		{-1, true, "", false},
	}
	for _, c := range cases {
		f, ok := fontAt(fonts, c.idx, c.biff8)
		if ok != c.ok || (ok && f.Name != c.want) {
			t.Errorf("fontAt(%d, biff8=%v) = %+v, %v; want %q, %v", c.idx, c.biff8, f, ok, c.want, c.ok)
		}
	}
}
