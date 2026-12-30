package owl

// Cross-page merge contract tests: synthetic two-page PDFs for the paragraph
// guards (continuation, terminal punctuation, hyphenation, headings breaking
// the chain) and IR-level construction for table continuations.

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"
)

// buildTwoPagePDF builds a two-page WinAnsi PDF; each page takes lines of
// (fontSize, y, text). Object layout: 1 catalog, 2 pages, 3-4 page dicts,
// 5-6 contents, 7 font.
func buildTwoPagePDF(t *testing.T, page1, page2 [][3]any) []byte {
	t.Helper()
	content := func(lines [][3]any) []byte {
		var b strings.Builder
		for _, l := range lines {
			size := l[0].(int)
			y := l[1].(int)
			text := l[2].(string)
			fmt.Fprintf(&b, "BT /F1 %d Tf 72 %d Td (%s) Tj ET\n", size, y, text)
		}
		var comp bytes.Buffer
		zw := zlib.NewWriter(&comp)
		zw.Write([]byte(b.String()))
		zw.Close()
		return comp.Bytes()
	}
	c1, c2 := content(page1), content(page2)
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 7 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 7 0 R >> >> /Contents 6 0 R >>`)
	writeStream(5, c1)
	writeStream(6, c2)
	writeObj(7, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 8\n")
	fmt.Fprintf(&buf, "0000000000 65535 f \n")
	for n := 1; n <= 7; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[n])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func bodyTextNodes(t *testing.T, doc *Document) []*Node {
	t.Helper()
	var out []*Node
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerBody && n.Type == LabelText && n.Text != "" {
			out = append(out, n)
		}
		return true
	})
	return out
}

func TestCrossPageParagraphMerge(t *testing.T) {
	data := buildTwoPagePDF3(t,
		[][3]any{
			{18, 720, "Chapter One"},
			{12, 700, "First paragraph ends here."},
			{12, 660, "The quick brown fox jumps over the lazy con-"},
		},
		[][3]any{
			{12, 720, "tinued across the page boundary."},
			{12, 660, "Second paragraph continues without a break"},
		},
		[][3]any{
			{12, 720, "and finishes on the third page."},
		},
	)
	doc := parseSourceBytes(t, "crosspage.pdf", data)
	nodes := bodyTextNodes(t, doc)

	// Expected reading order after merges:
	//   First paragraph ends here.
	//   The quick brown fox jumps over the lazy continued across the page boundary.
	//   Second paragraph continues without a break and finishes on the third page.
	if len(nodes) != 3 {
		for i, n := range nodes {
			t.Logf("body[%d] = %q", i, n.Text)
		}
		t.Fatalf("body text nodes = %d, want 3", len(nodes))
	}
	if !strings.Contains(nodes[1].Text, "lazy continued across the page boundary.") {
		t.Errorf("hyphenated cross-page merge wrong: %q", nodes[1].Text)
	}
	if !strings.Contains(nodes[2].Text, "without a break and finishes on the third page.") {
		t.Errorf("cross-page paragraph merge wrong: %q", nodes[2].Text)
	}
	// Provenance stays on the leading page.
	if len(nodes[1].Prov) == 0 || nodes[1].Prov[0].Page != 1 {
		t.Errorf("merged paragraph provenance = %+v", nodes[1].Prov)
	}
	// IR JSON stays orphan-free: pool size equals the reachable walk count.
	count := 0
	Walk(doc, func(n *Node) bool {
		count++
		return true
	})
	if count != len(doc.Nodes) {
		t.Errorf("orphan nodes remain: walk %d vs pool %d", count, len(doc.Nodes))
	}
}

// buildTwoPagePDF3 is buildTwoPagePDF with three pages (1 catalog, 2 pages,
// 3-5 page dicts, 6-8 contents, 9 font).
func buildTwoPagePDF3(t *testing.T, p1, p2, p3 [][3]any) []byte {
	t.Helper()
	content := func(lines [][3]any) []byte {
		var b strings.Builder
		for _, l := range lines {
			fmt.Fprintf(&b, "BT /F1 %d Tf 72 %d Td (%s) Tj ET\n", l[0].(int), l[1].(int), l[2].(string))
		}
		var comp bytes.Buffer
		zw := zlib.NewWriter(&comp)
		zw.Write([]byte(b.String()))
		zw.Close()
		return comp.Bytes()
	}
	pages := [][]byte{content(p1), content(p2), content(p3)}
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 4 0 R 5 0 R] /Count 3 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 9 0 R >> >> /Contents 6 0 R >>`)
	writeObj(4, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 9 0 R >> >> /Contents 7 0 R >>`)
	writeObj(5, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 9 0 R >> >> /Contents 8 0 R >>`)
	writeStream(6, pages[0])
	writeStream(7, pages[1])
	writeStream(8, pages[2])
	writeObj(9, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 10\n")
	fmt.Fprintf(&buf, "0000000000 65535 f \n")
	for n := 1; n <= 9; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[n])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 10 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestCrossPageParagraphNoMerge(t *testing.T) {
	// Page 1's last body ends with terminal punctuation; page 2 starts a new
	// sentence: no merge, both nodes survive.
	data := buildTwoPagePDF(t,
		[][3]any{
			{12, 720, "First paragraph ends here."},
		},
		[][3]any{
			{12, 720, "Second page starts a new sentence."},
		},
	)
	doc := parseSourceBytes(t, "crosspage-nomerge.pdf", data)
	nodes := bodyTextNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("body text nodes = %d, want 2 (no merge across terminal punctuation)", len(nodes))
	}
	if nodes[0].Text != "First paragraph ends here." || nodes[1].Text != "Second page starts a new sentence." {
		t.Errorf("text mismatch: %q / %q", nodes[0].Text, nodes[1].Text)
	}
}

func TestCrossPageTableMerge(t *testing.T) {
	// IR-level: two tables on consecutive pages with matching columns and a
	// repeated header row; a third table with different columns stays separate.
	doc := &Document{Format: FormatPDF, Schema: SchemaVersion, Nodes: []*Node{}, Root: 0}
	doc.newRoot()
	mkTable := func(page int, cols int, rows [][]string, x float64) NodeID {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelTable
		td := &TableData{Rows: len(rows), Cols: cols}
		for i, row := range rows {
			cells := make([]Cell, cols)
			for j := 0; j < cols && j < len(row); j++ {
				cells[j] = Cell{Text: row[j]}
				if i == 0 {
					cells[j].Header = true
				}
			}
			td.Cells = append(td.Cells, cells)
		}
		n.Table = td
		n.Prov = []Provenance{{Page: page, BBox: &Rect{X0: x, X1: x + 200, Y0: 100, Y1: 700}}}
		doc.AddChild(doc.Root, id)
		return id
	}
	mkTable(1, 2, [][]string{{"Name", "Value"}, {"a", "1"}}, 72)
	mkTable(2, 2, [][]string{{"Name", "Value"}, {"b", "2"}}, 72)
	id3 := mkTable(3, 3, [][]string{{"X", "Y", "Z"}, {"c", "3", "d"}}, 72)
	_ = id3
	mergeCrossPage(doc)

	// After compaction the stale IDs are invalid: re-locate the tables by
	// shape (merged 2-col grid with 3 rows; the 3-col table untouched).
	var t1, t3 *TableData
	for _, n := range doc.Nodes {
		if n.Type != LabelTable || n.Table == nil {
			continue
		}
		if n.Table.Cols == 2 {
			t1 = n.Table
		}
		if n.Table.Cols == 3 {
			t3 = n.Table
		}
	}
	if t1 == nil || t1.Rows != 3 {
		t.Fatalf("merged table = %+v, want 3 rows (header deduped)", t1)
	}
	if t1.Cells[2][0].Text != "b" || t1.Cells[2][1].Text != "2" {
		t.Errorf("appended row wrong: %+v", t1.Cells[2])
	}
	if !t1.Cells[0][0].Header {
		t.Errorf("header flag lost")
	}
	if t3 == nil || t3.Rows != 2 || t3.Cols != 3 {
		t.Errorf("unrelated table modified: %v", t3)
	}
	// Absorbed node compacted out of the pool: exactly two table nodes remain.
	tables := 0
	for _, n := range doc.Nodes {
		if n.Type == LabelTable {
			tables++
		}
	}
	if tables != 2 {
		t.Errorf("table nodes in pool = %d, want 2", tables)
	}
	// After compaction every pool node must be reachable: pool size equals the
	// walk count.
	count := 0
	Walk(doc, func(n *Node) bool {
		count++
		return true
	})
	if count != len(doc.Nodes) {
		t.Errorf("orphan nodes remain: walk %d vs pool %d", count, len(doc.Nodes))
	}
}

// TestCrossPageTableColXGuard: continued tables with aligned column
// boundaries merge; boundary misalignment beyond 3pt rejects the merge (two
// independent same-column-count tables must not fuse).
func TestCrossPageTableColXGuard(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Pages: []Page{{Width: 612, Height: 792}, {Width: 612, Height: 792}}}
	doc.newRoot()
	build := func(colx []float64, page int) NodeID {
		t.Helper()
		n := doc.NewNode()
		doc.Node(n).Type = LabelTable
		doc.Node(n).Layer = LayerBody
		doc.Node(n).Table = &TableData{
			Rows: 2, Cols: 2, ColX: colx,
			Cells: [][]Cell{{{Text: "A1"}, {Text: "B1"}}, {{Text: "A2"}, {Text: "B2"}}},
		}
		doc.Node(n).Prov = []Provenance{{Page: page}}
		doc.AddChild(doc.Root, n)
		return n
	}
	// Lead page 1, next page 2 with aligned boundaries: merges.
	lead := build([]float64{72, 300, 528}, 1)
	next := build([]float64{72, 300.5, 528}, 2)
	if !mergeContinuedTable(doc.Node(lead), doc.Node(next)) {
		t.Errorf("aligned continuation rejected")
	}
	// Fresh pair with misaligned internal boundary: rejected.
	lead2 := build([]float64{72, 300, 528}, 1)
	next2 := build([]float64{72, 380, 528}, 2)
	if mergeContinuedTable(doc.Node(lead2), doc.Node(next2)) {
		t.Errorf("misaligned columns merged")
	}
}
