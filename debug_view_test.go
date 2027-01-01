package owl

import (
	"bytes"
	"strings"
	"testing"
)

func buildRegionDoc(t *testing.T) *Document {
	t.Helper()
	doc := &Document{Schema: SchemaVersion, Root: 0, Format: FormatPDF, Pages: []Page{{Width: 612, Height: 792}, {Width: 612, Height: 792}}}
	doc.newRoot()
	// Group container (no provenance of its own) holding two page-1 texts:
	// one inside the region, one outside.
	group := doc.NewNode()
	doc.Node(group).Type = LabelGroup
	doc.AddChild(doc.Root, group)
	inside := doc.NewNode()
	doc.Node(inside).Type = LabelText
	doc.Node(inside).Layer = LayerBody
	doc.Node(inside).Text = "inside text"
	doc.Node(inside).Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 100, Y0: 100, X1: 300, Y1: 120}}}
	doc.AddChild(group, inside)
	outside := doc.NewNode()
	doc.Node(outside).Type = LabelText
	doc.Node(outside).Layer = LayerBody
	doc.Node(outside).Text = "outside text"
	doc.Node(outside).Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 100, Y0: 700, X1: 300, Y1: 720}}}
	doc.AddChild(group, outside)
	// A page-2 table inside the region when filtering page 2.
	tbl := doc.NewNode()
	doc.Node(tbl).Type = LabelTable
	doc.Node(tbl).Layer = LayerBody
	doc.Node(tbl).Table = &TableData{Rows: 1, Cols: 1, Cells: [][]Cell{{{Text: "t"}}}}
	doc.Node(tbl).Prov = []Provenance{{Page: 2, BBox: &Rect{X0: 90, Y0: 90, X1: 200, Y1: 200}}}
	doc.AddChild(doc.Root, tbl)
	// An unlocated node on page 1 (no bbox): kept inclusive.
	loose := doc.NewNode()
	doc.Node(loose).Type = LabelText
	doc.Node(loose).Layer = LayerBody
	doc.Node(loose).Text = "unlocated"
	doc.Node(loose).Prov = []Provenance{{Page: 1}}
	doc.AddChild(group, loose)
	// A notes-layer node inside the region: dropped regardless.
	note := doc.NewNode()
	doc.Node(note).Type = LabelText
	doc.Node(note).Layer = LayerNotes
	doc.Node(note).Text = "footnote"
	doc.Node(note).Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 100, Y0: 100, X1: 200, Y1: 110}}}
	doc.AddChild(group, note)
	return doc
}

func regionTexts(t *testing.T, doc *Document) []string {
	t.Helper()
	var out []string
	Walk(doc, func(n *Node) bool {
		if n.Text != "" {
			out = append(out, n.Text)
		}
		return true
	})
	return out
}

func TestRegionFiltersByPageAndIntersection(t *testing.T) {
	doc := buildRegionDoc(t)
	sub, err := Region(doc, 1, Rect{X0: 50, Y0: 50, X1: 400, Y1: 200})
	if err != nil {
		t.Fatalf("Region: %v", err)
	}
	got := strings.Join(regionTexts(t, sub), "|")
	if !strings.Contains(got, "inside text") || !strings.Contains(got, "unlocated") {
		t.Errorf("region content missing: %q", got)
	}
	if strings.Contains(got, "outside text") || strings.Contains(got, "footnote") || strings.Contains(got, "t") && strings.Count(got, "t") == 1 && got == "t" {
		t.Errorf("region leaked excluded content: %q", got)
	}

	sub2, err := Region(doc, 2, Rect{X0: 0, Y0: 0, X1: 612, Y1: 792})
	if err != nil {
		t.Fatalf("Region page 2: %v", err)
	}
	// The page-2 region keeps exactly the table node (its text lives in the
	// TableData grid, not node text).
	tables := 0
	Walk(sub2, func(n *Node) bool {
		if n.Type == LabelTable {
			tables++
		}
		return true
	})
	if tables != 1 {
		t.Errorf("page-2 region table count = %d, want 1", tables)
	}
	// Input is not modified.
	if all := strings.Join(regionTexts(t, doc), "|"); !strings.Contains(all, "outside text") {
		t.Errorf("input document was modified: %q", all)
	}
}

func TestRegionErrors(t *testing.T) {
	doc := buildRegionDoc(t)
	if _, err := Region(doc, 3, Rect{}); err == nil {
		t.Errorf("page out of range must error")
	}
	bare := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	if _, err := Region(bare, 1, Rect{X0: 0, Y0: 0, X1: 10, Y1: 10}); err == nil {
		t.Errorf("non-paginated document must error")
	}
}

func TestDebugViewHTML(t *testing.T) {
	data := buildDiagnosticsPDF(t, true)
	var buf bytes.Buffer
	if err := DebugView(t.Context(), data, &buf); err != nil {
		t.Fatalf("DebugView: %v", err)
	}
	out := buf.String()
	for _, want := range []string{
		"data:image/png;base64,",
		"<svg ",
		"pdf.page.blank",
		"Plain readable body",
		"Page 1", "Page 2", "Page 3", "Page 4",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("debug view missing %q", want)
		}
	}
	// Block overlays reference the pt->px scale: the blank page has no blocks
	// but the scan page reports its diagnostic.
	if !strings.Contains(out, "pdf.page.scan_no_ocr") {
		t.Errorf("scan page diagnostic missing from debug view")
	}
}

func TestDebugViewPageSelection(t *testing.T) {
	data := buildDiagnosticsPDF(t, true)
	var buf bytes.Buffer
	if err := DebugView(t.Context(), data, &buf, WithPages("2")); err != nil {
		t.Fatalf("DebugView: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "Page 2") || strings.Contains(out, "Page 3") {
		t.Errorf("page selection not honored:\n%s", out[:min(len(out), 400)])
	}
}

func TestDebugTraceGridFlip(t *testing.T) {
	// User-space rows descend (y up); display rows must come out ascending.
	tr := &debugTrace{}
	tr.addTableGrid(1, Rect{X0: 0, Y0: 0, X1: 100, Y1: 80}, []float64{80, 60, 0}, []float64{0, 50, 100}, 792, 2, 2)
	g := tr.grids[0]
	if len(g.rowY) != 3 || g.rowY[0] != 792-80 || g.rowY[1] != 792-60 || g.rowY[2] != 792-0 {
		t.Errorf("row flip wrong: %v", g.rowY)
	}
	if g.colX[1] != 50 {
		t.Errorf("colX changed: %v", g.colX)
	}
}
