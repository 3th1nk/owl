package owl

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// newSliceFixture builds a synthetic two-sheet workbook document with media
// and slide variants for slice tests.
func newSliceFixture(t *testing.T) *Document {
	t.Helper()
	doc := &Document{Schema: SchemaVersion, Source: Source{Name: "book.xlsx"}, Format: "xlsx"}
	root := doc.NewNode()
	doc.Nodes[0].Type = LabelGroup
	doc.Nodes[0].Group = &Group{Kind: GroupRoot}
	doc.Root = root

	mkSheet := func(label string, text string) NodeID {
		g := doc.NewNode()
		doc.Nodes[g].Type = LabelGroup
		doc.Nodes[g].Group = &Group{Kind: GroupSheet, Label: label}
		doc.AddChild(root, g)
		tbl := doc.NewNode()
		doc.Nodes[tbl].Type = LabelTable
		doc.Nodes[tbl].Table = &TableData{Rows: 1, Cols: 2, Cells: [][]Cell{{
			{Text: text, Style: &Style{Bold: true}},
			{Text: "42", NumberFormat: "0.00"},
		}}}
		doc.AddChild(g, tbl)
		return g
	}
	g1 := mkSheet("Summary", "hello")
	g2 := mkSheet("Detail", "world")

	// media attached inside sheet 2
	pic := doc.NewNode()
	doc.Nodes[pic].Type = LabelPicture
	doc.Nodes[pic].Media = &MediaRef{Index: 0, Desc: "chart"}
	doc.AddChild(g2, pic)
	doc.Media = []Media{{Ref: "media/chart.png", MIMEType: "image/png"}}

	_ = g1
	return doc
}

func TestSliceCountAndManifest(t *testing.T) {
	doc := newSliceFixture(t)
	if got := SliceCount(doc); got != 2 {
		t.Fatalf("SliceCount = %d, want 2", got)
	}
	m := Manifest(doc)
	if m.Kind != SliceManifestKind || m.Slices != SliceKindSheets || m.Schema != SchemaVersion {
		t.Fatalf("manifest header wrong: %+v", m)
	}
	if len(m.Entries) != 2 || m.Entries[0].ID != "sheet-1" || m.Entries[0].Label != "Summary" || m.Entries[1].Label != "Detail" {
		t.Fatalf("manifest entries wrong: %+v", m.Entries)
	}

	// flow documents: exactly one slice
	flow := &Document{Schema: SchemaVersion, Format: "txt"}
	flow.NewNode()
	if got := SliceCount(flow); got != 1 {
		t.Fatalf("flow SliceCount = %d, want 1", got)
	}
	fm := Manifest(flow)
	if fm.Slices != SliceKindNone || fm.Entries[0].ID != "doc" {
		t.Fatalf("flow manifest wrong: %+v", fm)
	}
}

func TestSliceExtraction(t *testing.T) {
	doc := newSliceFixture(t)

	s1 := Slice(doc, 1)
	if s1 == nil {
		t.Fatal("Slice(1) nil")
	}
	if got := s1.Node(s1.Root).Children; len(got) != 1 {
		t.Fatalf("slice root children = %d, want 1", len(got))
	}
	g := s1.Node(s1.Node(s1.Root).Children[0])
	if g.Group == nil || g.Group.Label != "Detail" {
		t.Fatalf("slice 1 label = %+v, want Detail", g.Group)
	}
	// slice 1 must not contain sheet 1's text
	for _, n := range s1.Nodes {
		if n.Text == "hello" {
			t.Fatal("slice 1 leaked sheet 1 content")
		}
	}
	// media remapped into the slice
	if len(s1.Media) != 1 || s1.Media[0].Ref != "media/chart.png" {
		t.Fatalf("slice media = %+v", s1.Media)
	}
	var pic *Node
	for _, n := range s1.Nodes {
		if n.Type == LabelPicture {
			pic = n
		}
	}
	if pic == nil || pic.Media == nil || pic.Media.Index != 0 {
		t.Fatalf("picture media ref not remapped: %+v", pic)
	}

	// parent/children consistency across the whole slice pool
	for _, n := range s1.Nodes {
		if n.ID != 0 {
			if p := s1.Node(n.Parent); p == nil {
				t.Fatalf("node %d parent %d missing", n.ID, n.Parent)
			}
		}
		for _, c := range n.Children {
			if s1.Node(c) == nil || s1.Node(c).Parent != n.ID {
				t.Fatalf("node %d child %d link broken", n.ID, c)
			}
		}
	}
}

func TestSliceIsolation(t *testing.T) {
	doc := newSliceFixture(t)
	s0 := Slice(doc, 0)
	// mutate the slice: text, style, media metadata
	grp := s0.Node(s0.Node(s0.Root).Children[0])
	tbl := s0.Node(grp.Children[0]).Table
	tbl.Cells[0][0].Text = "MUTATED"
	tbl.Cells[0][0].Style.Bold = false
	s0.Media = append(s0.Media, Media{Ref: "media/extra.png"})
	srcGrp := doc.Node(doc.Node(doc.Root).Children[0])
	srcTbl := doc.Node(srcGrp.Children[0]).Table
	if srcTbl.Cells[0][0].Text != "hello" {
		t.Fatal("source leaked slice mutation (text)")
	}
	if !srcTbl.Cells[0][0].Style.Bold {
		t.Fatal("source leaked slice mutation (style)")
	}
	if len(doc.Media) != 1 {
		t.Fatal("source leaked slice mutation (media)")
	}
}

func TestSliceJSONRoundTrip(t *testing.T) {
	doc := newSliceFixture(t)
	data, err := SliceJSON(doc, 0)
	if err != nil {
		t.Fatalf("SliceJSON: %v", err)
	}
	back, err := UnmarshalJSON(data)
	if err != nil {
		t.Fatalf("round-trip: %v", err)
	}
	if back.Format != "xlsx" || len(back.Node(back.Root).Children) != 1 {
		t.Fatalf("round-trip document wrong: %+v", back)
	}
	// flow documents: slice 0 equals MarshalJSON of the whole document
	flow := &Document{Schema: SchemaVersion, Format: "txt"}
	n := flow.NewNode()
	flow.Nodes[n].Text = "hi"
	flowData, err := SliceJSON(flow, 0)
	if err != nil {
		t.Fatalf("flow SliceJSON: %v", err)
	}
	want, err := MarshalJSON(flow)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	if !bytes.Equal(flowData, want) {
		t.Fatal("flow slice JSON differs from MarshalJSON")
	}
	if _, err := SliceJSON(flow, 1); err != ErrSliceRange {
		t.Fatalf("flow SliceJSON(1) err = %v, want ErrSliceRange", err)
	}
	if _, err := SliceJSON(doc, 5); err != ErrSliceRange {
		t.Fatalf("SliceJSON(5) err = %v, want ErrSliceRange", err)
	}
}

func TestSliceSlides(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Source: Source{Name: "deck.pptx"}, Format: "pptx"}
	root := doc.NewNode()
	doc.Root = root
	doc.Nodes[0].Group = &Group{Kind: GroupRoot}
	for i := range 3 {
		g := doc.NewNode()
		doc.Nodes[g].Type = LabelGroup
		doc.Nodes[g].Group = &Group{Kind: GroupSlide, Label: "slide-" + itoa(i+1)}
		doc.AddChild(root, g)
		p := doc.NewNode()
		doc.Nodes[p].Text = itoa(i)
		doc.AddChild(g, p)
		doc.Pages = append(doc.Pages, Page{Width: 960, Height: 540})
	}
	if got := SliceCount(doc); got != 3 {
		t.Fatalf("SliceCount = %d, want 3", got)
	}
	m := Manifest(doc)
	if m.Slices != SliceKindSlides || m.Entries[2].Width != 960 || m.Entries[2].Height != 540 {
		t.Fatalf("slide manifest wrong: %+v", m.Entries)
	}
	s2 := Slice(doc, 2)
	if len(s2.Pages) != 1 || s2.Pages[0].Width != 960 {
		t.Fatalf("slide page fact missing: %+v", s2.Pages)
	}
	if g := s2.Node(s2.Node(s2.Root).Children[0]); g.Group.Label != "slide-3" {
		t.Fatal("wrong slide extracted")
	}
}

func TestSliceRealWorkbook(t *testing.T) {
	raw, err := os.ReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	if err != nil {
		t.Skipf("testdata missing: %v", err)
	}
	doc, err := Parse(t.Context(), NewSource("sample-xlsx-multisheet.xlsx", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := SliceCount(doc); got != 3 {
		t.Fatalf("SliceCount = %d, want 3", got)
	}
	m := Manifest(doc)
	labels := []string{}
	for _, e := range m.Entries {
		labels = append(labels, e.Label)
	}
	if labels[0] != "Summary" || labels[1] != "Detail" || labels[2] != "Notes" {
		t.Fatalf("sheet labels = %v", labels)
	}

	// slice 2 keeps only the Notes sheet, styles resolved, JSON round-trips
	data, err := SliceJSON(doc, 2)
	if err != nil {
		t.Fatalf("SliceJSON: %v", err)
	}
	s2, err := UnmarshalJSON(data)
	if err != nil {
		t.Fatalf("round-trip: %v", err)
	}
	found := false
	for _, n := range s2.Nodes {
		if n.Table == nil {
			continue
		}
		for _, row := range n.Table.Cells {
			for _, c := range row {
				switch c.Text {
				case "hello notes":
					found = true
				case "Quarter", "Revenue", "cell-1-1":
					t.Fatalf("slice 2 leaked other-sheet content: %q", c.Text)
				}
			}
		}
	}
	if !found {
		t.Fatal("slice 2 missing notes text")
	}

	// slice 0 keeps its number format after dictionary round-trip
	d0, err := SliceJSON(doc, 0)
	if err != nil {
		t.Fatalf("SliceJSON 0: %v", err)
	}
	s0, err := UnmarshalJSON(d0)
	if err != nil {
		t.Fatalf("round-trip 0: %v", err)
	}
	nfOK := false
	for _, n := range s0.Nodes {
		if n.Table == nil {
			continue
		}
		for _, row := range n.Table.Cells {
			for _, c := range row {
				if c.NumberFormat == "#,##0.00" {
					nfOK = true
				}
			}
		}
	}
	if !nfOK {
		t.Fatal("slice 0 lost number format through dictionary round-trip")
	}
}

func TestSlicePages(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Source: Source{Name: "doc.pdf"}, Format: FormatPDF,
		Media: []Media{{Ref: "media/img.png", MIMEType: "image/png"}}}
	root := doc.NewNode()
	doc.Root = root
	doc.Nodes[0].Type = LabelGroup
	doc.Nodes[0].Group = &Group{Kind: GroupRoot}
	addText := func(page int, text string, provs ...int) NodeID {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Type = LabelText
		n.Layer = LayerBody
		n.Text = text
		if len(provs) == 0 {
			provs = []int{page}
		}
		for _, p := range provs {
			n.Prov = append(n.Prov, Provenance{Page: p})
		}
		doc.AddChild(root, id)
		return id
	}
	doc.Pages = []Page{{Width: 612, Height: 792}, {Width: 612, Height: 792}, {Width: 612, Height: 792}}
	addText(0, "one")
	// A list container without its own provenance resolves through its child.
	listID := doc.NewNode()
	ln := doc.Node(listID)
	ln.Type = LabelGroup
	ln.Layer = LayerBody
	ln.Group = &Group{Kind: GroupList}
	doc.AddChild(root, listID)
	itemID := doc.NewNode()
	item := doc.Node(itemID)
	item.Type = LabelListItem
	item.Text = "item"
	item.Prov = []Provenance{{Page: 1}}
	doc.AddChild(listID, itemID)
	picID := doc.NewNode()
	pic := doc.Node(picID)
	pic.Type = LabelPicture
	pic.Media = &MediaRef{Index: 0}
	pic.Prov = []Provenance{{Page: 2}}
	doc.AddChild(root, picID)
	addText(2, "two")
	// A cross-page merged node belongs to its leading page.
	addText(0, "two-three", 2, 3)
	addText(3, "three")

	if got := SliceCount(doc); got != 3 {
		t.Fatalf("SliceCount = %d, want 3", got)
	}
	m := Manifest(doc)
	if m.Slices != SliceKindPages || len(m.Entries) != 3 {
		t.Fatalf("page manifest wrong: %+v", m)
	}
	if m.Entries[0].ID != "page-1" || m.Entries[0].Label != "Page 1" || m.Entries[1].Width != 612 || m.Entries[2].Height != 792 {
		t.Fatalf("page manifest entries wrong: %+v", m.Entries)
	}
	s0 := Slice(doc, 0)
	if len(s0.Pages) != 1 || s0.Pages[0].Width != 612 {
		t.Fatalf("page 0 facts: %+v", s0.Pages)
	}
	if !strings.Contains(collectText(s0), "one") || !strings.Contains(collectText(s0), "item") || strings.Contains(collectText(s0), "two") {
		t.Fatalf("page 0 text = %q", collectText(s0))
	}
	s1 := Slice(doc, 1)
	if len(s1.Pages) != 1 || len(s1.Media) != 1 || s1.Media[0].Ref != "media/img.png" {
		t.Fatalf("page 1 facts/media: %+v %+v", s1.Pages, s1.Media)
	}
	txt1 := collectText(s1)
	if strings.TrimSpace(txt1) != "two\ntwo-three" {
		t.Fatalf("page 1 text = %q, want only page 2 nodes", txt1)
	}
	data, err := SliceJSON(doc, 1)
	if err != nil {
		t.Fatalf("SliceJSON page: %v", err)
	}
	back, err := UnmarshalJSON(data)
	if err != nil {
		t.Fatalf("page JSON round-trip: %v", err)
	}
	if back.Format != FormatPDF || len(back.Pages) != 1 || !strings.Contains(collectText(back), "two") {
		t.Fatalf("round-tripped page slice wrong")
	}
	if _, err := SliceJSON(doc, 3); err != ErrSliceRange {
		t.Fatalf("SliceJSON(page out of range) = %v, want ErrSliceRange", err)
	}
}

func TestSlicePagesFallbackAndRealPDF(t *testing.T) {
	// Out-of-range page provenance (WithPages-like selection) falls back to one
	// flow slice.
	doc := &Document{Schema: SchemaVersion, Format: FormatPDF, Pages: []Page{{Width: 612, Height: 792}}}
	root := doc.NewNode()
	doc.Root = root
	doc.Nodes[0].Group = &Group{Kind: GroupRoot}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Text = "selected"
	n.Prov = []Provenance{{Page: 3}}
	doc.AddChild(root, id)
	if got := SliceCount(doc); got != 1 {
		t.Fatalf("fallback SliceCount = %d, want 1", got)
	}
	if m := Manifest(doc); m.Slices != SliceKindNone || m.Entries[0].ID != "doc" {
		t.Fatalf("fallback manifest wrong: %+v", m)
	}

	full := parseSourceBytes(t, "report.pdf", buildAssemblePDF(t))
	if got := SliceCount(full); got != 3 {
		t.Fatalf("PDF SliceCount = %d, want 3", got)
	}
	if m := Manifest(full); m.Slices != SliceKindPages || len(m.Entries) != 3 {
		t.Fatalf("PDF manifest = %+v", m)
	}
	page2 := Slice(full, 1)
	txt := collectText(page2)
	if !strings.Contains(txt, "Chapter Two") || strings.Contains(txt, "Annual Report") {
		t.Fatalf("PDF page 2 slice text = %q", txt)
	}
}
