package owl

// Retrieval-chunking tests: heading paths, budget splitting, oversized-table
// row splitting with header repetition, spreadsheet range provenance, and
// layer filtering.

import (
	"strings"
	"testing"
)

func chunkTexts(chunks []Chunk) []string {
	out := make([]string, len(chunks))
	for i, c := range chunks {
		out[i] = c.Text
	}
	return out
}

func TestChunksHeadingPath(t *testing.T) {
	doc := parseSource(t, "doc.md", "# Alpha\n\nintro paragraph\n\n## Beta\n\nbeta body one\n\nbeta body two\n\n### Gamma\n\ngamma body\n")
	chunks := Chunks(doc, ChunkOptions{})
	// Unbudgeted: one passage per section; headings live in paths only.
	if len(chunks) != 3 {
		t.Fatalf("chunks = %d, want 3: %+v", len(chunks), chunkTexts(chunks))
	}
	if chunks[0].Text != "intro paragraph" || !equalStrings(chunks[0].HeadingPath, []string{"Alpha"}) {
		t.Errorf("chunk 0 wrong: %+v", chunks[0])
	}
	if chunks[1].Text != "beta body one\nbeta body two" {
		t.Errorf("section content not joined in order: %q", chunks[1].Text)
	}
	if !equalStrings(chunks[1].HeadingPath, []string{"Alpha", "Beta"}) {
		t.Errorf("chunk 1 path wrong: %+v", chunks[1].HeadingPath)
	}
	if !equalStrings(chunks[2].HeadingPath, []string{"Alpha", "Beta", "Gamma"}) {
		t.Errorf("gamma path wrong: %+v", chunks[2].HeadingPath)
	}
	// Heading texts never duplicate into Text.
	for i, c := range chunks {
		for _, h := range c.HeadingPath {
			if strings.Contains(c.Text, h) {
				t.Errorf("chunk %d text duplicates heading %q: %q", i, h, c.Text)
			}
		}
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestChunksBudgetSplit(t *testing.T) {
	// Eight short paragraphs of ~10 chars each; budget 30 groups ~2 per chunk.
	var b strings.Builder
	b.WriteString("# Doc\n\n")
	for i := 0; i < 8; i++ {
		b.WriteString(strings.Repeat("word ", 2) + "\n\n")
	}
	doc := parseSource(t, "doc.md", b.String())
	chunks := Chunks(doc, ChunkOptions{Budget: 30})
	if len(chunks) < 3 {
		t.Fatalf("budget produced %d chunks, want >= 3", len(chunks))
	}
	for i, c := range chunks {
		if c.Oversized {
			t.Errorf("chunk %d unexpectedly oversized", i)
		}
		if !equalStrings(c.HeadingPath, []string{"Doc"}) {
			t.Errorf("chunk %d lost its heading path: %+v", i, c.HeadingPath)
		}
	}
	// Caller-supplied token counting: a field counter drives the same budget.
	chunks2 := Chunks(parseSource(t, "doc2.md", b.String()), ChunkOptions{Budget: 5, Count: func(s string) int { return len(strings.Fields(s)) }})
	if len(chunks2) < 3 {
		t.Errorf("token budget produced %d chunks, want >= 3", len(chunks2))
	}
}

func TestChunksOversizedParagraph(t *testing.T) {
	src := "# Doc\n\n" + strings.Repeat("long ", 200) + "\n"
	doc := parseSource(t, "doc.md", src)
	chunks := Chunks(doc, ChunkOptions{Budget: 100})
	if len(chunks) != 1 || !chunks[0].Oversized {
		t.Fatalf("oversized paragraph not kept whole: %+v", chunks)
	}
	if !strings.Contains(chunks[0].Text, "long long long") {
		t.Errorf("oversized text lost: %q", chunks[0].Text[:40])
	}
}

func buildChunkTableDoc(t *testing.T) (*Document, NodeID) {
	t.Helper()
	doc := &Document{Schema: SchemaVersion, Root: 0, Format: FormatXLSX, Pages: nil}
	doc.newRoot()
	sheet := doc.NewNode()
	doc.Node(sheet).Type = LabelGroup
	doc.Node(sheet).Group = &Group{Kind: GroupSheet, Label: "Sales"}
	doc.Node(sheet).Prov = []Provenance{{Locators: []Locator{{Kind: LocatorSheet, Value: "Sales"}}}}
	doc.AddChild(doc.Root, sheet)
	tbl := doc.NewNode()
	doc.Node(tbl).Type = LabelTable
	doc.Node(tbl).Layer = LayerBody
	rows := [][]Cell{{{Text: "Item", Header: true}, {Text: "Qty", Header: true}}}
	for r := 0; r < 6; r++ {
		rows = append(rows, []Cell{{Text: string(rune('A' + r))}, {Text: "1"}})
	}
	doc.Node(tbl).Table = &TableData{Rows: len(rows), Cols: 2, Cells: rows}
	doc.AddChild(sheet, tbl)
	return doc, tbl
}

func TestChunksTableSplitReconstructs(t *testing.T) {
	doc, _ := buildChunkTableDoc(t)
	chunks := Chunks(doc, ChunkOptions{Budget: 20})
	if len(chunks) < 2 {
		t.Fatalf("table split produced %d chunks, want >= 2", len(chunks))
	}
	var rebuilt []string
	for i, c := range chunks {
		if c.Context != "Item\tQty" {
			t.Errorf("chunk %d context = %q, want repeated header", i, c.Context)
		}
		if !equalStrings(c.HeadingPath, []string{"Sales"}) {
			t.Errorf("chunk %d heading path = %v, want the sheet label", i, c.HeadingPath)
		}
		rebuilt = append(rebuilt, strings.Split(c.Text, "\n")...)
	}
	// Removing the repeated context reconstructs the source data rows in
	// order, without omissions or duplicates (the header stays in Context).
	want := []string{"A\t1", "B\t1", "C\t1", "D\t1", "E\t1", "F\t1"}
	if !equalStrings(rebuilt, want) {
		t.Errorf("reconstruction mismatch:\ngot  %v\nwant %v", rebuilt, want)
	}
	// Range provenance covers each split's own source rows (grid rows of the
	// grouped data rows, columns A..B): the first group spans grid rows 2..6,
	// the last row 7.
	ranges := []string{}
	for _, c := range chunks {
		for _, p := range c.Prov {
			for _, l := range p.Locators {
				if l.Kind == LocatorRange {
					ranges = append(ranges, l.Value)
				}
				if l.Kind == LocatorSheet && l.Value != "Sales" {
					t.Errorf("sheet locator = %q, want Sales", l.Value)
				}
			}
		}
	}
	if len(ranges) == 0 {
		t.Fatalf("synthesized range locators missing")
	}
	if ranges[0] != "A2:B4" || ranges[len(ranges)-1] != "A5:B7" {
		t.Errorf("range locators = %v, want [A2:B4 A5:B7]", ranges)
	}
}

func TestChunksOversizedRow(t *testing.T) {
	doc, tbl := buildChunkTableDoc(t)
	doc.Node(tbl).Table.Cells[3] = []Cell{{Text: strings.Repeat("wide ", 60)}, {Text: "9"}} // row C exceeds any budget
	chunks := Chunks(doc, ChunkOptions{Budget: 30})
	oversized := 0
	for _, c := range chunks {
		if c.Oversized {
			oversized++
			if !strings.Contains(c.Text, "wide") {
				t.Errorf("oversized row chunk lost its text: %q", c.Text[:30])
			}
		}
	}
	if oversized != 1 {
		t.Errorf("oversized rows = %d, want 1", oversized)
	}
}

func TestChunksSkipsHiddenLayers(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0}
	doc.newRoot()
	note := doc.NewNode()
	doc.Node(note).Type = LabelText
	doc.Node(note).Layer = LayerNotes
	doc.Node(note).Text = "comment body"
	doc.AddChild(doc.Root, note)
	head := doc.NewNode()
	doc.Node(head).Type = LabelText
	doc.Node(head).Layer = LayerFurniture
	doc.Node(head).Text = "running header"
	doc.AddChild(doc.Root, doc.Node(head).ID)
	body := doc.NewNode()
	doc.Node(body).Type = LabelText
	doc.Node(body).Layer = LayerBody
	doc.Node(body).Text = "visible"
	doc.AddChild(doc.Root, body)
	chunks := Chunks(doc, ChunkOptions{})
	if len(chunks) != 1 || chunks[0].Text != "visible" {
		t.Errorf("hidden layers leaked into chunks: %+v", chunkTexts(chunks))
	}
}

func TestChunksUnbudgetedSectionsStayWhole(t *testing.T) {
	doc := parseSource(t, "doc.md", "# A\n\none\n\ntwo\n\n# B\n\nthree\n")
	chunks := Chunks(doc, ChunkOptions{})
	if len(chunks) != 2 {
		t.Fatalf("unbudgeted sections = %d chunks, want 2", len(chunks))
	}
	if chunks[0].Text != "one\ntwo" {
		t.Errorf("section content not joined in order: %q", chunks[0].Text)
	}
}

// The milestone acceptance check: a paragraph spanning two PDF pages traces
// to both page regions (the cross-page merge accumulates the absorbed
// node's provenance).
func TestChunksCrossPageParagraphTracesBothPages(t *testing.T) {
	data := buildTwoPagePDF(t,
		[][3]any{{12, 700, "The quick brown fox jumps over the lazy con-"}},
		[][3]any{{12, 720, "tinued across the page boundary."}},
	)
	doc := parseSourceBytes(t, "crosspage.pdf", data)
	chunks := Chunks(doc, ChunkOptions{})
	merged := -1
	for i, c := range chunks {
		if strings.Contains(c.Text, "continued across the page boundary") {
			merged = i
		}
	}
	if merged < 0 {
		t.Fatalf("cross-page paragraph not found in chunks: %+v", chunkTexts(chunks))
	}
	pages := map[int]bool{}
	boxes := 0
	for _, p := range chunks[merged].Prov {
		if p.Page > 0 {
			pages[p.Page] = true
		}
		if p.BBox != nil {
			boxes++
		}
	}
	if !pages[1] || !pages[2] || boxes < 2 {
		t.Errorf("merged paragraph traces to pages %v with %d boxes, want pages 1+2 with >=2 boxes", pages, boxes)
	}
}
