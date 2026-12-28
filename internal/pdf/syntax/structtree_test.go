package syntax

// Structure-tree traversal robustness: /K cycles must terminate (seen pruning),
// and integer MCID children inside the cycle still enter the maps.

import (
	"bytes"
	"fmt"
	"testing"
)

// Fixture: El6(H1, has /Pg) -> El7(Span, no /Pg, K=[int 0, back-ref to El6])
// -- covers cycle reference + /Pg ancestor fallback + integer MCID inside the
// cycle in one case.
func buildTaggedCyclePDF(t *testing.T) []byte {
	t.Helper()
	content := "/H1<</MCID 0>>BDC BT /F1 10 Tf 72 700 Td (Head) Tj ET EMC\n"
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /StructTreeRoot 4 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 0 /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /StructTreeRoot /K [6 0 R] >>`)
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeStream(5, []byte(content))
	writeObj(6, `<< /Type /StructElem /S /H1 /P 4 0 R /Pg 3 0 R /K [7 0 R] >>`)
	writeObj(7, `<< /Type /StructElem /S /Span /P 6 0 R /K [0 6 0 R] >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestStructTreeCycle(t *testing.T) {
	d, err := OpenWithContext(t.Context(), buildTaggedCyclePDF(t), DefaultLimits(), "")
	if err != nil {
		t.Fatal(err)
	}
	data := d.StructTree()
	if data == nil || len(data.Headings) != 1 {
		t.Fatalf("Headings = %v, want exactly 1 entry (MCID 0 -> H1)", data)
	}
	for k, lvl := range data.Headings {
		if int(uint32(k)) != 0 || int(uint64(k)>>32) != 0 || lvl != 1 {
			t.Errorf("key mismatch: key=%d (sp=%d mcid=%d) lvl=%d, want sp=0 mcid=0 lvl=1",
				k, int(uint64(k)>>32), int(uint32(k)), lvl)
		}
	}
	if len(data.Lists) != 0 || len(data.Tables) != 0 {
		t.Errorf("fixture should have no list/table semantics, Lists=%v Tables=%v", data.Lists, data.Tables)
	}
}

// Fixture: StructTreeRoot with /ClassMap {/Cell2 -> << /O /Table /ColSpan 2 >>,
// /NumList -> << /O /List /ListNumbering /Decimal >>, /Syn -> /H2}. Cell 8 takes
// its span from the class, cell 9 overrides it with an explicit /A, the list
// takes ListNumbering from the class through the array form of /C, and a /P
// element carries a name-valued class (structure type, no attributes).
func buildTaggedClassMapPDF(t *testing.T) []byte {
	t.Helper()
	content := "/P<</MCID 0>>BDC EMC /P<</MCID 1>>BDC EMC /P<</MCID 2>>BDC EMC /P<</MCID 3>>BDC EMC\n"
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /StructTreeRoot 4 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 0 /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /StructTreeRoot /K [6 0 R 10 0 R 13 0 R] /ClassMap << /Cell2 << /O /Table /ColSpan 2 >> /NumList << /O /List /ListNumbering /Decimal >> /Syn /H2 >> >>`)
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeStream(5, []byte(content))
	writeObj(6, `<< /Type /StructElem /S /Table /P 4 0 R /K [7 0 R] >>`)
	writeObj(7, `<< /Type /StructElem /S /TR /P 6 0 R /K [8 0 R 9 0 R] >>`)
	writeObj(8, `<< /Type /StructElem /S /TD /P 7 0 R /Pg 3 0 R /C /Cell2 /K [0] >>`)
	writeObj(9, `<< /Type /StructElem /S /TD /P 7 0 R /Pg 3 0 R /C /Cell2 /A << /O /Table /ColSpan 3 >> /K [1] >>`)
	writeObj(10, `<< /Type /StructElem /S /L /P 4 0 R /Pg 3 0 R /C [/NumList] /K [11 0 R] >>`)
	writeObj(11, `<< /Type /StructElem /S /LI /P 10 0 R /K [12 0 R] >>`)
	writeObj(12, `<< /Type /StructElem /S /LBody /P 11 0 R /Pg 3 0 R /K [2] >>`)
	writeObj(13, `<< /Type /StructElem /S /P /P 4 0 R /Pg 3 0 R /C /Syn /K [3] >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 14\n0000000000 65535 f\r\n")
	for n := 1; n <= 13; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 14 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestStructTreeClassMap(t *testing.T) {
	d, err := OpenWithContext(t.Context(), buildTaggedClassMapPDF(t), DefaultLimits(), "")
	if err != nil {
		t.Fatal(err)
	}
	data := d.StructTree()
	if data == nil {
		t.Fatal("StructTree = nil")
	}
	if len(data.Tables) != 1 || len(data.Tables[0].Rows) != 1 || len(data.Tables[0].Rows[0].Cells) != 2 {
		t.Fatalf("tables = %+v, want one table with one row of two cells", data.Tables)
	}
	cells := data.Tables[0].Rows[0].Cells
	if cells[0].ColSpan != 2 {
		t.Errorf("cell[0] ColSpan = %d, want 2 (class attribute)", cells[0].ColSpan)
	}
	if cells[1].ColSpan != 3 {
		t.Errorf("cell[1] ColSpan = %d, want 3 (explicit /A overrides the class)", cells[1].ColSpan)
	}
	lm, ok := data.Lists[MarkKey(0, 2)]
	if !ok || !lm.Ordered {
		t.Errorf("list mark = %+v (ok=%v), want ordered from the class ListNumbering", lm, ok)
	}
	if len(data.Headings) != 0 {
		t.Errorf("name-valued class must not create headings: %v", data.Headings)
	}
}
