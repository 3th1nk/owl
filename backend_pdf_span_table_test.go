package owl

// Merged cells in a ruled table (line geometry): span-table.pdf was converted by
// LibreOffice from a hand-built docx with gridSpan+vMerge (construction script
// in session notes; SHA-256 in testdata/README.md). LO renders 4 physical
// columns: A1+B1 spans c0+c1 (separator vertical line missing in first row),
// B2/B3/B4 span c1+c2 (separator vertical line only in first row), A2 spans
// rows r1-r2 (inner horizontal line missing in left segment).

import (
	"os"
	"testing"
)

func TestPDFSpanTable(t *testing.T) {
	raw, err := os.ReadFile("testdata/pdf/span-table.pdf")
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}
	doc := parseSourceBytes(t, "span-table.pdf", raw)
	var tables []*TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tables = append(tables, n.Table)
		}
		return true
	})
	if len(tables) != 1 {
		t.Fatalf("table count = %d, want 1", len(tables))
	}
	td := tables[0]
	if td.Rows != 4 || td.Cols != 4 {
		t.Fatalf("grid = %dx%d, want 4x4", td.Rows, td.Cols)
	}
	want := []struct {
		r, c   int
		text   string
		rs, cs int
	}{
		// LO rendering of conflicting gridSpan/tcW: 4 physical columns; first
		// row A1+B1 spans c0+c1 and C1 spans c2+c3 (vertical lines 170.7/270.7
		// both missing in first row); B cells in r1-r3 span c1+c2 (vertical line
		// 220.7 only in first row); A2 spans r1-r2 vertically.
		{0, 0, "A1+B1", 1, 2},
		{0, 2, "C1", 1, 2},
		{1, 0, "A2", 2, 1},
		{1, 1, "B2", 1, 2},
		{2, 1, "B3", 1, 2},
		{3, 0, "A4", 1, 1},
		{3, 1, "B4", 1, 2},
		{3, 3, "C4", 1, 1},
	}
	for _, w := range want {
		c := td.Cells[w.r][w.c]
		if c.Text != w.text || c.RowSpan != w.rs || c.ColSpan != w.cs {
			t.Errorf("cell(%d,%d) = %q span %dx%d, want %q span %dx%d",
				w.r, w.c, c.Text, c.RowSpan, c.ColSpan, w.text, w.rs, w.cs)
		}
	}
	// Placeholder cell spot checks: A2's rowspan covers r2c0; A1+B1's colspan covers r0c1
	if td.Cells[2][0].RowSpan != 0 || td.Cells[2][0].Text != "" {
		t.Errorf("r2c0 should be the placeholder cell for A2's rowspan: %+v", td.Cells[2][0])
	}
	if td.Cells[0][1].ColSpan != 0 || td.Cells[0][1].Text != "" {
		t.Errorf("r0c1 should be the placeholder cell for A1+B1's colspan: %+v", td.Cells[0][1])
	}
	// C2/C3 are in column c3 (LO's 4 physical columns; c2 is the second half of B's span)
	if td.Cells[1][3].Text != "C2" || td.Cells[2][3].Text != "C3" {
		t.Errorf("C column placement mismatch: %+v %+v", td.Cells[1][3], td.Cells[2][3])
	}
}
