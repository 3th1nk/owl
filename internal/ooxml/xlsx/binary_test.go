package xlsx

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"testing"
	"unicode/utf16"

	"github.com/3th1nk/owl/internal/ooxml"
)

func TestBinaryValues(t *testing.T) {
	for _, tc := range []struct {
		id   int
		b    []byte
		want string
	}{
		{2, little.AppendUint32(nil, 12345<<2|3), "123.45"},
		{2, little.AppendUint32(nil, uint32(math.Float64bits(1.5)>>32)), "1.5"},
		{6, []byte{2, 0, 0, 0, ' ', 0, 'A', 0}, " A"},
		{8, []byte{1, 0, 0, 0, 'Z', 0, 0, 0}, "Z"},
		{9, little.AppendUint64(nil, math.Float64bits(9.5)), "9.5"},
		{10, []byte{0}, "false"}, {11, []byte{7}, "#DIV/0!"},
		{0x3e, []byte{1, 1, 0, 0, 0, 'A', 0}, "A"},
	} {
		var c Cell
		if err := binaryValue(&c, tc.id, tc.b, nil, nil); err != nil || c.Text != tc.want {
			t.Errorf("record %d: %q (%v), want %q", tc.id, c.Text, err, tc.want)
		}
	}
	st := &Styles{Date1904: true, xfFmtIDs: []uint64{14}}
	st.indexFormats()
	var c Cell
	if err := binaryValue(&c, 2, []byte{6, 0, 0, 0}, nil, st); err != nil || c.Text != "1904-01-02" {
		t.Fatalf("1904 date: %+v %v", c, err)
	}
}

func TestBinaryRejectsInvalidData(t *testing.T) {
	visit := func(int, []byte) error { return nil }
	for _, b := range [][]byte{nil, {0x83, 1, 0}, {0x83, 1, 0x80}, {0x83, 1, 0xff, 0xff, 0xff, 0xff, 0}, {0x83, 1, 3, 0}, {0x83, 0x81, 0, 0}} {
		if records(t.Context(), b, 0x83, 0x84, visit) == nil {
			t.Errorf("accepted %x", b)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := records(ctx, []byte{0x83, 1, 0, 0x84, 1, 0}, 0x83, 0x84, visit); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, id := range []int{2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 0x3e} {
		if binaryValue(&Cell{}, id, nil, nil, nil) == nil {
			t.Errorf("accepted truncated cell %d", id)
		}
	}
	if _, _, err := wide([]byte{0xfe, 0xff, 0xff, 0xff}); err == nil {
		t.Fatal("oversized string")
	}
}

func TestBinarySparseLimit(t *testing.T) {
	// Two rows implied by one cell at B2; the projection needs four slots.
	data := []byte{0x81, 1, 0, 0x91, 1, 0, 0, 4, 1, 0, 0, 0, 4, 9, 1, 0, 0, 0, 0, 0, 0, 0, 1, 0x92, 1, 0, 0x82, 1, 0}
	pkg, err := ooxml.Open(buildXlsx(t, map[string]string{"sheet.bin": string(data)}), ooxml.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	entry := &SheetEntry{Path: "sheet.bin"}
	budget := 3
	if _, err := ReadBinarySheet(t.Context(), pkg, entry, nil, nil, &budget); err == nil {
		t.Fatal("ignored budget")
	}
	budget = 4
	sh, err := ReadBinarySheet(t.Context(), pkg, entry, nil, nil, &budget)
	if err != nil {
		t.Fatal(err)
	}
	if budget != 0 || len(sh.Rows) != 2 || sh.Rows[1].Cells[1].Text != "true" {
		t.Fatalf("bad projection: %+v", sh)
	}
}

func TestBinaryTablePart(t *testing.T) {
	wideString := func(s string) []byte {
		out := little.AppendUint32(nil, uint32(len([]rune(s))))
		for _, r := range s {
			out = little.AppendUint16(out, uint16(r))
		}
		return out
	}
	record := func(out []byte, id int, body []byte) []byte {
		out = binary.AppendUvarint(out, uint64(id))
		out = binary.AppendUvarint(out, uint64(len(body)))
		return append(out, body...)
	}
	begin := make([]byte, 0, 60)
	for _, n := range []uint32{0, 3, 1, 2, 0, 7, 1, 1, 0} {
		begin = little.AppendUint32(begin, n)
	}
	for range 6 {
		begin = little.AppendUint32(begin, ^uint32(0))
	}
	begin = little.AppendUint32(begin, 0)
	for _, s := range []string{"Orders", "Sales", "", "", "", ""} {
		begin = append(begin, wideString(s)...)
	}
	table := record(nil, brtBeginList, begin)
	table = record(table, brtBeginListCols, little.AppendUint32(nil, 2))
	for i, name := range []string{"SKU", "Units"} {
		col := make([]byte, 24)
		little.PutUint32(col, uint32(i+1))
		col = append(col, wideString(name)...)
		col = append(col, wideString(name)...)
		for range 4 {
			col = append(col, wideString("")...)
		}
		table = record(table, brtBeginListCol, col)
		table = record(table, brtEndListCol, nil)
	}
	table = record(table, brtEndListCols, nil)
	table = record(table, brtEndList, nil)

	sheet := record(nil, 0x81, nil)
	sheet = record(sheet, brtListPart, wideString("rId1"))
	sheet = record(sheet, 0x82, nil)
	rels := `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/table" Target="../tables/table1.bin"/></Relationships>`
	pkgData := buildXlsx(t, map[string]string{
		"xl/worksheets/sheet1.bin":            string(sheet),
		"xl/worksheets/_rels/sheet1.bin.rels": rels,
		"xl/tables/table1.bin":                string(table),
	})
	pkg, err := ooxml.Open(pkgData, ooxml.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	remaining := BinaryCellLimit
	sh, err := ReadBinarySheet(t.Context(), pkg, &SheetEntry{Name: "Sales", Path: "xl/worksheets/sheet1.bin"}, nil, nil, &remaining)
	if err != nil {
		t.Fatal(err)
	}
	if len(sh.Tables) != 1 {
		t.Fatalf("got %d table parts, want 1", len(sh.Tables))
	}
	tablePart := sh.Tables[0]
	if tablePart.Name != "Orders" || tablePart.DisplayName != "Sales" || tablePart.Ref != "B1:C4" || tablePart.HeaderRows != 1 || tablePart.TotalsRows != 1 {
		t.Fatalf("table metadata = %+v", tablePart)
	}
	if len(tablePart.Columns) != 2 || tablePart.Columns[0] != "SKU" || tablePart.Columns[1] != "Units" {
		t.Fatalf("table columns = %v", tablePart.Columns)
	}
}

// TestXlsHorizAlign verifies the shared 3-bit alc mapping (used by both the
// BIFF8 XF and the MS-XLSB XF alignment byte).
func TestXlsHorizAlign(t *testing.T) {
	cases := map[int]string{0: "", 1: "left", 2: "center", 3: "right", 4: "", 5: "justify", 6: "", 7: ""}
	for v, want := range cases {
		if got := xlsHorizAlign(v); got != want {
			t.Errorf("xlsHorizAlign(%d) = %q, want %q", v, got, want)
		}
	}
}

// TestRichRuns verifies XLSB RichStr run parsing (flags bit 0 fRichStr,
// dwSizeStrRun + StrRun entries), truncation tolerance and font resolution.
func TestRichRuns(t *testing.T) {
	wideBytes := func(s string) []byte {
		u := utf16.Encode([]rune(s))
		b := little.AppendUint32(nil, uint32(len(u)))
		for _, c := range u {
			b = little.AppendUint16(b, c)
		}
		return b
	}
	item := append([]byte{0x01}, wideBytes("a😀b")...)
	item = little.AppendUint32(item, 2) // dwSizeStrRun
	item = little.AppendUint16(item, 0) // ich
	item = little.AppendUint16(item, 1) // ifnt
	item = little.AppendUint16(item, 3) // ich: UTF-16 units a=0, 😀=1..2, b=3
	item = little.AppendUint16(item, 9) // ifnt out of range
	text, runs, err := rich(item)
	if err != nil {
		t.Fatalf("rich: %v", err)
	}
	if text != "a😀b" {
		t.Errorf("text = %q", text)
	}
	if len(runs) != 2 || runs[0] != (biffRun{0, 1}) || runs[1] != (biffRun{3, 9}) {
		t.Fatalf("runs = %+v", runs)
	}
	styles := &Styles{fonts: []FontStyle{{Name: "Arial"}, {Name: "Courier", Bold: true}}}
	got := resolveBiffRuns(text, runs, styles)
	if len(got) != 2 {
		t.Fatalf("resolved runs = %+v", got)
	}
	if got[0].Start != 0 || got[0].Font == nil || got[0].Font.Name != "Courier" {
		t.Errorf("run[0] = %+v", got[0])
	}
	if got[1].Start != 2 || got[1].Font != nil {
		t.Errorf("run[1] = %+v, want rune offset 2 and nil font", got[1])
	}
	// A truncated run array is clamped rather than failing the record.
	trunc := append([]byte{0x01}, wideBytes("ab")...)
	trunc = little.AppendUint32(trunc, 5)
	trunc = little.AppendUint16(trunc, 0)
	trunc = little.AppendUint16(trunc, 1)
	text, runs, err = rich(trunc)
	if err != nil || text != "ab" || len(runs) != 1 {
		t.Errorf("truncated runs: %q %+v (%v)", text, runs, err)
	}
}

// TestBinaryCommentsAuthor verifies the XLSB comment records: the author table
// (BrtCommentAuthor) precedes the comments, BrtBeginComment carries the author
// index before the cell range, and BrtEndComment closes one comment.
func TestBinaryCommentsAuthor(t *testing.T) {
	wideString := func(s string) []byte {
		u := utf16.Encode([]rune(s))
		b := little.AppendUint32(nil, uint32(len(u)))
		for _, c := range u {
			b = little.AppendUint16(b, c)
		}
		return b
	}
	record := func(out []byte, id int, body []byte) []byte {
		out = binary.AppendUvarint(out, uint64(id))
		out = binary.AppendUvarint(out, uint64(len(body)))
		return append(out, body...)
	}
	rangeBytes := func(top, bottom, left, right uint32) []byte {
		b := little.AppendUint32(nil, top)
		b = little.AppendUint32(b, bottom)
		b = little.AppendUint32(b, left)
		return little.AppendUint32(b, right)
	}
	var bin []byte
	bin = record(bin, 0x274, nil)                                                            // BrtBeginComments
	bin = record(bin, 0x278, wideString("Alice"))                                            // BrtCommentAuthor
	bin = record(bin, 0x278, wideString("Bob"))                                              // BrtCommentAuthor
	bin = record(bin, 0x27b, append(little.AppendUint32(nil, 1), rangeBytes(0, 0, 1, 1)...)) // Bob, B1
	bin = record(bin, 0x27d, append([]byte{0x00}, wideString("Hello")...))                   // BrtCommentText
	bin = record(bin, 0x27c, nil)                                                            // BrtEndComment
	bin = record(bin, 0x275, nil)                                                            // BrtEndComments

	entries := map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml":     `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"/>`,
		"xl/comments.bin":     string(bin),
	}
	pkg, err := ooxml.Open(buildXlsx(t, entries), ooxml.DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	comments := BinaryComments(t.Context(), pkg, "xl/comments.bin")
	if len(comments) != 1 {
		t.Fatalf("comments = %+v, want 1", comments)
	}
	c := comments[0]
	if c.Ref != "B1" || c.Text != "Hello" || c.Author != "Bob" {
		t.Errorf("comment = %+v, want B1/Hello/Bob", c)
	}
}
