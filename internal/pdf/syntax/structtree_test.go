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
