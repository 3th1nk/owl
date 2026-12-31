package owl

// Structure-tree tail-feature fixtures: orphan elements (reachable only via
// ParentTree), /Alt alternate text, /ActualText replacement, and cross-page
// tables (rows split into segments by the page their glyphs live on).

import (
	"bytes"
	"fmt"
	"testing"
)

// buildTaggedTailPDF builds one page: body P (reachable via /K), orphan H1
// (reachable only via ParentTree), ActualText replacement line, Figure /Alt
// (no text content).
func buildTaggedTailPDF(t *testing.T) []byte {
	t.Helper()

	content := "/P<</MCID 0>>BDC BT /F1 10 Tf 72 700 Td (Plain body paragraph) Tj ET EMC\n" +
		"/H1<</MCID 1>>BDC BT /F1 10 Tf 72 650 Td (Orphan Heading Text) Tj ET EMC\n" +
		"/P<</MCID 2>>BDC BT /F1 10 Tf 72 600 Td (Raw Glyphs) Tj ET EMC\n"

	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /StructTreeRoot 6 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 0 /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, []byte(content))
	// /K only includes docEl; orphanEl is reachable only via ParentTree;
	// figureEl is under /K (/Alt); actualEl is under /K (/ActualText).
	writeObj(6, `<< /Type /StructTreeRoot /K [7 0 R 10 0 R 11 0 R 13 0 R 14 0 R] /ParentTree 12 0 R >>`)
	writeObj(7, `<< /Type /StructElem /S /Document /P 6 0 R /K [8 0 R] >>`)
	writeObj(8, `<< /Type /StructElem /S /P /P 7 0 R /Pg 3 0 R /K 0 >>`)
	// Orphan H1: unreachable from the /K tree; second item in ParentTree key 0's array.
	writeObj(9, `<< /Type /StructElem /S /H1 /P 6 0 R /Pg 3 0 R /K 1 >>`)
	writeObj(10, `<< /Type /StructElem /S /Figure /P 6 0 R /Pg 3 0 R /Alt (Quarterly results chart) /K 2 >>`)
	writeObj(13, `<< /Type /StructElem /S /Figure /P 6 0 R /Pg 3 0 R /Alt (bullet) /K 2 >>`)
	writeObj(14, `<< /Type /StructElem /S /Figure /P 6 0 R /Pg 3 0 R /Alt (bullet) /K 2 >>`)
	writeObj(11, `<< /Type /StructElem /S /P /P 6 0 R /Pg 3 0 R /ActualText (Replaced Text) /K 2 >>`)
	// ParentTree: key 0 (page /StructParents) -> array of element refs (docEl's
	// P and orphan H1; the orphan is reachable here).
	writeObj(12, `<< /Type /NumberTree /Nums [0 [9 0 R 8 0 R]] >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 15\n0000000000 65535 f\r\n")
	for n := 1; n <= 14; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 15 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestPDFStructTail(t *testing.T) {
	doc := parseSourceBytes(t, "tagged-tail.pdf", buildTaggedTailPDF(t))
	texts := map[string]bool{}
	alts := map[string]bool{}
	Walk(doc, func(n *Node) bool {
		if n.Text != "" {
			texts[n.Text] = true
			if n.Attrs["pdf.part"] == "alt" {
				alts[n.Text] = true
			}
		}
		return true
	})
	// Orphan element: H1 unreachable via /K is still promoted to a title.
	found := false
	Walk(doc, func(n *Node) bool {
		if n.Text == "Orphan Heading Text" && (n.Type == LabelTitle || n.Type == LabelSectionHeader) {
			found = true
		}
		return true
	})
	if !found {
		t.Errorf("orphan H1 not promoted to heading; detected set: %v", texts)
	}
	// /ActualText: replacement text present, raw glyph text absent.
	if !texts["Replaced Text"] {
		t.Errorf("/ActualText replacement text missing: %v", texts)
	}
	if texts["Raw Glyphs"] {
		t.Errorf("/ActualText raw glyph text should be replaced: %v", texts)
	}
	// /Alt: alternate text emitted in the body layer with pdf.part=alt.
	if !alts["Quarterly results chart"] {
		t.Errorf("/Alt alternate text not projected (pdf.part=alt): %v", alts)
	}
	// Decorative filter: alternate text repeated >=2 times is not projected at all.
	if alts["bullet"] {
		t.Errorf("decorative Alt (same text twice) should be filtered: %v", alts)
	}
	_ = fmt.Sprintf
}

// buildTaggedCrossPagePDF builds a 2-page cross-page table: Table has three
// rows -- first row glyphs on page 1, last two rows on page 2; expect two
// tables split into segments by page.
func buildTaggedCrossPagePDF(t *testing.T) []byte {
	t.Helper()

	content1 := "/TD<</MCID 0>>BDC BT /F1 10 Tf 72 700 Td (P1 cell) Tj ET EMC\n"
	content2 := "/TD<</MCID 1>>BDC BT /F1 10 Tf 72 700 Td (P2 first) Tj ET EMC\n" +
		"/TD<</MCID 2>>BDC BT /F1 10 Tf 72 660 Td (P2 second) Tj ET EMC\n"

	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /StructTreeRoot 6 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 7 0 R] /Count 2 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 0 /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, []byte(content1))
	writeObj(6, `<< /Type /StructTreeRoot /K [9 0 R] >>`)
	writeObj(7, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 1 /Resources << /Font << /F1 4 0 R >> >> /Contents 8 0 R >>`)
	writeStream(8, []byte(content2))
	writeObj(9, `<< /Type /StructElem /S /Table /P 6 0 R /K [10 0 R 11 0 R 12 0 R] >>`)
	writeObj(10, `<< /Type /StructElem /S /TR /P 9 0 R /K [13 0 R] >>`)
	writeObj(11, `<< /Type /StructElem /S /TR /P 9 0 R /K [14 0 R] >>`)
	writeObj(12, `<< /Type /StructElem /S /TR /P 9 0 R /K [15 0 R] >>`)
	writeObj(13, `<< /Type /StructElem /S /TD /P 10 0 R /Pg 3 0 R /K 0 >>`)
	writeObj(14, `<< /Type /StructElem /S /TD /P 11 0 R /Pg 7 0 R /K 1 >>`)
	writeObj(15, `<< /Type /StructElem /S /TD /P 12 0 R /Pg 7 0 R /K 2 >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 16\n0000000000 65535 f\r\n")
	for n := 1; n <= 15; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 16 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFStructCrossPageTable checks a continued cross-page table: one
// structure-tree /Table whose rows span pages 1 and 2 merges back into a
// single table with multi-page provenance, and keeps the first-row-text
// header convention when the producer emitted no /TH.
func TestPDFStructCrossPageTable(t *testing.T) {
	doc := parseSourceBytes(t, "tagged-crosspage.pdf", buildTaggedCrossPagePDF(t))
	var tables []*TableData
	var provs [][]Provenance
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tables = append(tables, n.Table)
			provs = append(provs, n.Prov)
		}
		return true
	})
	if len(tables) != 1 {
		t.Fatalf("table count = %d, want 1 (merged across pages)", len(tables))
	}
	if tables[0].Rows != 3 || tables[0].Cols != 1 {
		t.Fatalf("merged table = %dx%d, want 3x1", tables[0].Rows, tables[0].Cols)
	}
	for i, want := range []string{"P1 cell", "P2 first", "P2 second"} {
		if got := tables[0].Cells[i][0].Text; got != want {
			t.Errorf("row %d = %q, want %q", i, got, want)
		}
	}
	if !tables[0].Cells[0][0].Header {
		t.Errorf("first row not marked as header by the first-row-text convention")
	}
	if len(provs[0]) != 2 || provs[0][0].Page != 1 || provs[0][1].Page != 2 {
		t.Errorf("provenance pages = %+v, want pages 1 and 2", provs[0])
	}
}

// TestMarkStructHeader checks the structure-tree header fallback: first-row
// textual cells become header cells, numeric first rows stay body, and
// explicit /TH headers are left untouched.
func TestMarkStructHeader(t *testing.T) {
	mk := func(first ...string) *TableData {
		td := &TableData{Rows: 2, Cols: len(first)}
		td.Cells = [][]Cell{
			make([]Cell, len(first)),
			make([]Cell, len(first)),
		}
		for i, s := range first {
			td.Cells[0][i].Text = s
			td.Cells[1][i].Text = "body"
		}
		return td
	}
	textTD := mk("Name", "Age")
	markStructHeader(textTD)
	if !textTD.Cells[0][0].Header || !textTD.Cells[0][1].Header || textTD.Cells[1][0].Header {
		t.Errorf("textual first row not marked as header: %+v", textTD.Cells)
	}
	numTD := mk("1", "2")
	markStructHeader(numTD)
	if numTD.Cells[0][0].Header || numTD.Cells[0][1].Header {
		t.Errorf("numeric first row marked as header: %+v", numTD.Cells)
	}
	explicit := mk("1", "2")
	explicit.Cells[0][0].Header = true
	markStructHeader(explicit)
	if !explicit.Cells[0][0].Header || explicit.Cells[0][1].Header {
		t.Errorf("explicit /TH header modified: %+v", explicit.Cells)
	}
}

// buildTaggedAltGeomPDF: /Alt geometry fixture -- image XObject (Im0, data not
// decoded) positioned and drawn via cm; Figure /Alt points at Im0 via OBJR
// /Obj -- expect the Alt node to carry the placement bounding box and project
// in reading order (before the body line below).
func buildTaggedAltGeomPDF(t *testing.T) []byte {
	t.Helper()

	content := "q 100 0 0 80 200 500 cm /Im0 Do Q\n" +
		"/P<</MCID 0>>BDC BT /F1 10 Tf 72 450 Td (Below the chart) Tj ET EMC\n"

	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dict string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< %s /Length %d >>\nstream\n", num, dict, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /StructTreeRoot 6 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 0 /Resources << /Font << /F1 4 0 R >> /XObject << /Im0 7 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, ``, []byte(content))
	writeObj(6, `<< /Type /StructTreeRoot /K [8 0 R] >>`)
	// Image data need not be valid (owl does not decode images), just a placeholder.
	writeStream(7, `/Type /XObject /Subtype /Image /Width 2 /Height 2 /BitsPerComponent 8 /ColorSpace /DeviceRGB`, []byte("000000000000"))
	writeObj(8, `<< /Type /StructElem /S /Figure /P 6 0 R /Pg 3 0 R /Alt (Results chart) /K [9 0 R] >>`)
	writeObj(9, `<< /Type /StructElem /Type /OBJR /P 8 0 R /Pg 3 0 R /Obj 7 0 R >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 10\n0000000000 65535 f\r\n")
	for n := 1; n <= 9; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 10 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFStructAltGeometry checks /Alt geometry: OBJR->image Do placement bbox
// fills the Alt node (flipped to 200/212/300/292+-1), and it projects in
// reading order before the body line below.
func TestPDFStructAltGeometry(t *testing.T) {
	doc := parseSourceBytes(t, "tagged-altgeom.pdf", buildTaggedAltGeomPDF(t))
	var order []string
	var altBBox *Rect
	Walk(doc, func(n *Node) bool {
		if n.Attrs["pdf.part"] == "alt" {
			order = append(order, "alt:"+n.Text)
			if n.Prov != nil && n.Prov[0].BBox != nil {
				altBBox = n.Prov[0].BBox
			}
			return true
		}
		if n.Text == "Below the chart" {
			order = append(order, "body")
		}
		return true
	})
	if altBBox == nil {
		t.Fatalf("/Alt node has no bounding box")
	}
	want := Rect{X0: 200, Y0: 792 - 580, X1: 300, Y1: 792 - 500}
	if diff := (Rect{X0: altBBox.X0 - want.X0, Y0: altBBox.Y0 - want.Y0,
		X1: altBBox.X1 - want.X1, Y1: altBBox.Y1 - want.Y1}); diff.X0 > 1 || diff.Y0 > 1 ||
		diff.X1 < -1 || diff.X1 > 1 || diff.Y1 < -1 || diff.Y1 > 1 {
		t.Errorf("/Alt bbox = %v, want ~%v", *altBBox, want)
	}
	altIdx, bodyIdx := -1, -1
	for i, s := range order {
		if s == "alt:Results chart" {
			altIdx = i
		}
		if s == "body" {
			bodyIdx = i
		}
	}
	if altIdx < 0 || bodyIdx < 0 || altIdx > bodyIdx {
		t.Errorf("/Alt should precede the body line below in reading order; order: %v", order)
	}
}

// TestPDFStructLayoutTableAndSpacerCols checks deep layout-table detection and
// pure-empty spacer column trimming: (1) a 2-column layout table ("empty column
// + body column") degrades back to text flow (no table, text preserved); (2) a
// real 3-column table (with a fully empty spacer middle column and a full-width
// merged header) shrinks to 2 columns with ColSpan adjusted.
func TestPDFStructLayoutTableAndSpacerCols(t *testing.T) {
	// 1. Build a Tagged PDF with a 2-column, single-content-column layout table;
	// verify no LabelTable is emitted and text flows back to body.
	content := "/TD<</MCID 0>>BDC BT /F1 10 Tf 180 700 Td (Layout para one) Tj ET EMC\n" +
		"/TD<</MCID 1>>BDC BT /F1 10 Tf 180 680 Td (Layout para two) Tj ET EMC\n"
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /StructTreeRoot 6 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 0 /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, []byte(content))
	writeObj(6, `<< /Type /StructTreeRoot /K [7 0 R] >>`)
	writeObj(7, `<< /Type /StructElem /S /Table /P 6 0 R /K [8 0 R 9 0 R] >>`)
	// Each row has two cells: left cell empty (no MCID), right cell holds body text.
	writeObj(8, `<< /Type /StructElem /S /TR /P 7 0 R /K [10 0 R 11 0 R] >>`)
	writeObj(9, `<< /Type /StructElem /S /TR /P 7 0 R /K [12 0 R 13 0 R] >>`)
	writeObj(10, `<< /Type /StructElem /S /TD /P 8 0 R >>`)
	writeObj(11, `<< /Type /StructElem /S /TD /P 8 0 R /Pg 3 0 R /K 0 >>`)
	writeObj(12, `<< /Type /StructElem /S /TD /P 9 0 R >>`)
	writeObj(13, `<< /Type /StructElem /S /TD /P 9 0 R /Pg 3 0 R /K 1 >>`)
	xref := buf.Len()
	buf.WriteString("xref\n0 14\n0000000000 65535 f\r\n")
	for n := 1; n <= 13; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 14 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)

	doc := parseSourceBytes(t, "layout-table.pdf", buf.Bytes())
	var tables int
	var texts []string
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tables++
		}
		if n.Type == LabelText {
			texts = append(texts, n.Text)
		}
		return true
	})
	if tables != 0 {
		t.Errorf("single-content-column layout table should degrade to text flow, got %d tables", tables)
	}
	if len(texts) < 2 || texts[0] != "Layout para one" || texts[1] != "Layout para two" {
		t.Errorf("body text missing after layout table degradation: %v", texts)
	}

	// 2. stripSpacerCols: column 1 of 3 is a pure-empty spacer column; row 0
	// spans all 3 columns -> trimmed to 2 columns with ColSpan=2.
	td := &TableData{
		Rows: 3,
		Cols: 3,
		Cells: [][]Cell{
			{{Text: "Title", ColSpan: 3, Header: true}, {}, {}},
			{{Text: "K1"}, {}, {Text: "V1"}},
			{{Text: "K2"}, {}, {Text: "V2"}},
		},
	}
	stripSpacerCols(td)
	if td.Cols != 2 || len(td.Cells[0]) != 2 || td.Cells[0][0].ColSpan != 2 {
		t.Fatalf("spacer column trimming mismatch: Cols=%d Row0=%+v", td.Cols, td.Cells[0])
	}
	if td.Cells[1][0].Text != "K1" || td.Cells[1][1].Text != "V1" || td.Cells[2][1].Text != "V2" {
		t.Errorf("data misplaced after trimming: %+v", td.Cells)
	}
}
