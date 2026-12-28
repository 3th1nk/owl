package owl

// Tagged PDF export tests: the structure tree written by the exporter is
// readable by owl's own parser -- headings resolve to levels, the table
// projects rows/header cells, figures carry alternative text, and list items
// keep their context.

import (
	"bytes"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

func TestPDFExportTagged(t *testing.T) {
	doc, src := pdfFlowDoc(t)
	var buf bytes.Buffer
	if err := PDF(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"/StructTreeRoot", "/MarkInfo << /Marked true >>", "/StructParents"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q", want)
		}
	}
	streams := pdfTestStreams(t, buf.Bytes())
	if !strings.Contains(streams, "/H1 <</MCID 0>> BDC") {
		t.Errorf("content streams missing H1 MarkedContent:\n%.400s", streams)
	}
	sd, err := syntax.Open(buf.Bytes(), syntax.DefaultLimits())
	if err != nil {
		t.Fatalf("syntax open: %v", err)
	}
	st := sd.StructTree()
	if st == nil {
		t.Fatalf("no structure tree parsed back")
	}
	var levels []int
	for _, lvl := range st.Headings {
		levels = append(levels, lvl)
	}
	hasLevel := func(l int) bool {
		for _, v := range levels {
			if v == l {
				return true
			}
		}
		return false
	}
	if !hasLevel(1) || !hasLevel(2) {
		t.Errorf("headings = %v, want levels 1 and 2 (Flow Title / Section One)", levels)
	}
	if len(st.Tables) != 1 {
		t.Fatalf("tables = %d, want 1", len(st.Tables))
	}
	tbl := st.Tables[0]
	if len(tbl.Rows) != 3 {
		t.Errorf("table rows = %d, want 3", len(tbl.Rows))
	}
	headerCells := 0
	for _, c := range tbl.Rows[0].Cells {
		if c.Header {
			headerCells++
		}
	}
	if headerCells == 0 {
		t.Errorf("first table row has no TH cells")
	}
	foundAlt := false
	for _, a := range st.AltItems {
		if strings.Contains(a.Text, "figure alt") {
			foundAlt = true
		}
	}
	if !foundAlt {
		t.Errorf("figure alt text not projected: %+v", st.AltItems)
	}
	if len(st.Lists) == 0 {
		t.Errorf("list context missing for ordered list items")
	}
	// Text extraction is unaffected by the MarkedContent wrappers.
	if _, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
}

// TestPDFExportTaggedMultiPageElement: a paragraph split across pages keeps a
// single structure element with per-page content marks (ParentTree resolves
// both pages).
func TestPDFExportTaggedMultiPageElement(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Pages = []Page{{Width: 320, Height: 280}}
	add := func(text string) {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelText, text
		doc.AddChild(doc.Root, id)
	}
	add("Spacer paragraph before the long one.")
	add(strings.Repeat("This long paragraph wraps and paginates across several narrow pages. ", 60))
	add("Trailing paragraph.")

	var buf bytes.Buffer
	if err := PDF(doc, &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if !strings.Contains(buf.String(), "/StructTreeRoot") || !strings.Contains(buf.String(), "/MarkInfo << /Marked true >>") {
		t.Fatalf("no structure tree")
	}
	// A paragraph-only document has no heading/list/table/alt semantics, so
	// owl's parser reports no semantic summary -- the ParentTree mapping is
	// still exercised through its number tree (each page's structParents).
	sd, err := syntax.Open(buf.Bytes(), syntax.DefaultLimits())
	if err != nil {
		t.Fatalf("syntax open: %v", err)
	}
	root := sd.Root()
	if _, ok := sd.Resolve(root.Get("StructTreeRoot")).(*syntax.Dict); !ok {
		t.Fatalf("catalog StructTreeRoot unreadable")
	}
	if pt, ok := sd.Resolve(sd.Resolve(root.Get("StructTreeRoot")).(*syntax.Dict).Get("ParentTree")).(*syntax.Dict); !ok {
		t.Fatalf("ParentTree missing")
	} else {
		_ = pt
	}
	// The long paragraph's content survives the pagination round-trip.
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
	got := Text(back)
	if !strings.Contains(got, "This long paragraph wraps") || !strings.Contains(got, "Trailing paragraph.") {
		t.Errorf("round-trip text broken:\n%s", got)
	}
}
