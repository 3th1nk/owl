package owl

import (
	"bytes"
	"strings"
	"testing"
)

func TestJSONLExport(t *testing.T) {
	doc := parseSource(t, "manual.md", mdSample)
	var buf bytes.Buffer
	if err := JSONL(doc, &buf); err != nil {
		t.Fatalf("JSONL: %v", err)
	}
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	// Two headings, paragraph, list, code, table — one JSON object per line.
	if len(lines) != 6 {
		t.Fatalf("JSONL lines = %d, want 6:\n%s", len(lines), buf.String())
	}
	if !strings.Contains(lines[0], `"text":"User Manual"`) || !strings.Contains(lines[0], `"text_level":1`) {
		t.Errorf("first line not the title block: %s", lines[0])
	}
	if !strings.Contains(lines[5], `"table_body"`) {
		t.Errorf("table block missing: %s", lines[5])
	}
}

func TestJSONLStreamsEmptyDoc(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	var buf bytes.Buffer
	if err := JSONL(doc, &buf); err != nil {
		t.Fatalf("JSONL: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("empty document should stream nothing, got:\n%s", buf.String())
	}
}

func buildSpanTableDoc(t *testing.T) *Document {
	t.Helper()
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	tbl := doc.NewNode()
	doc.Node(tbl).Type = LabelTable
	doc.Node(tbl).Table = &TableData{
		Rows: 3, Cols: 3,
		Cells: [][]Cell{
			{{Text: "Name", Header: true, ColSpan: 2}, {}, {Text: "Value", Header: true}},
			{{Text: "A", RowSpan: 2}, {Text: "B, \"quoted\""}, {Text: "1"}},
			{{}, {Text: "C\nnext"}, {Text: "2"}},
		},
	}
	doc.AddChild(doc.Root, tbl)
	return doc
}

func TestCSVTableExport(t *testing.T) {
	doc := buildSpanTableDoc(t)
	tables := Tables(doc)
	if len(tables) != 1 {
		t.Fatalf("Tables = %d, want 1", len(tables))
	}
	got := string(CSVTable(tables[0]))
	want := "Name,,Value\n" +
		"A,\"B, \"\"quoted\"\"\",1\n" +
		",\"C\nnext\",2\n"
	if got != want {
		t.Errorf("CSV mismatch.\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestTSVTableExport(t *testing.T) {
	doc := buildSpanTableDoc(t)
	got := string(TSVTable(Tables(doc)[0]))
	// Tab/newline-free cells keep verbatim text; the in-cell newline folds to a space.
	want := "Name\t\tValue\n" +
		"A\tB, \"quoted\"\t1\n" +
		"\tC next\t2\n"
	if got != want {
		t.Errorf("TSV mismatch.\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestTablesSkipsNotesLayer(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	tbl := doc.NewNode()
	doc.Node(tbl).Layer = LayerNotes
	doc.Node(tbl).Type = LabelTable
	doc.Node(tbl).Table = &TableData{Rows: 1, Cols: 1, Cells: [][]Cell{{{Text: "hidden"}}}}
	doc.AddChild(doc.Root, tbl)
	if tables := Tables(doc); len(tables) != 0 {
		t.Errorf("notes-layer table leaked into Tables: %d", len(tables))
	}
}

func TestGFMTableExport(t *testing.T) {
	doc := parseSource(t, "manual.md", mdSample)
	// Default keeps the HTML-in-Markdown convention (evaluation baseline).
	if out := Markdown(doc); !strings.Contains(out, "<table>") || strings.Contains(out, "| Name |") {
		t.Errorf("default Markdown must keep HTML tables:\n%s", out)
	}
	out := Markdown(doc, WithGFMTables(true))
	// Full block order: header, separator, data rows.
	if !strings.Contains(out, "\n| Name | Value |\n| --- | --- |\n| A | 1 |\n") {
		t.Errorf("GFM table row order wrong:\n%s", out)
	}
	for _, want := range []string{
		"| Name | Value |",
		"| --- | --- |",
		"| A | 1 |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("GFM export missing %q.\nfull output:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<table>") {
		t.Errorf("GFM table still rendered as HTML:\n%s", out)
	}
}

func TestGFMTableFallbackAndHeaderless(t *testing.T) {
	doc := buildSpanTableDoc(t)
	// The span table keeps HTML even with GFM enabled.
	if out := Markdown(doc, WithGFMTables(true)); !strings.Contains(out, "<table>") {
		t.Errorf("span table should fall back to HTML:\n%s", out)
	}
	// A headerless plain table synthesizes an empty header row.
	doc2 := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	tbl := doc2.NewNode()
	doc2.Node(tbl).Type = LabelTable
	doc2.Node(tbl).Table = &TableData{Rows: 2, Cols: 2, Cells: [][]Cell{
		{{Text: "a|b"}, {Text: "line1\nline2"}},
		{{Text: "c"}, {Text: "d"}},
	}}
	doc2.AddChild(doc2.Root, tbl)
	out := Markdown(doc2, WithGFMTables(true))
	for _, want := range []string{
		"|   |   |\n| --- | --- |",
		`| a\|b | line1<br/>line2 |`,
		"| c | d |",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("headerless GFM table missing %q.\nfull output:\n%s", want, out)
		}
	}
}

func TestMarkdownMapped(t *testing.T) {
	doc := parseSource(t, "manual.md", mdSample)
	md, spans := MarkdownMapped(doc)
	// The mapped projection is byte-identical to the plain one.
	if md != Markdown(doc) {
		t.Errorf("MarkdownMapped output differs from Markdown")
	}
	// title, h2, paragraph, two list items, code, table — in output order.
	if len(spans) != 7 {
		t.Fatalf("spans = %d, want 7: %+v", len(spans), spans)
	}
	prevEnd := 0
	for i, s := range spans {
		if s.Start < prevEnd {
			t.Errorf("span %d overlaps the previous one: [%d,%d)", i, s.Start, s.End)
		}
		if s.End <= s.Start || s.End > len(md) {
			t.Errorf("span %d out of bounds: [%d,%d) len=%d", i, s.Start, s.End, len(md))
		}
		prevEnd = s.End
	}
	if text := md[spans[0].Start:spans[0].End]; !strings.Contains(text, "User Manual") {
		t.Errorf("first span not the title: %q", text)
	}
	if text := md[spans[len(spans)-1].Start:spans[len(spans)-1].End]; !strings.Contains(text, "<table>") {
		t.Errorf("last span not the table: %q", text)
	}
	// Markdown input carries source line locators on every block.
	for i, s := range spans {
		hasLine := false
		for _, p := range s.Prov {
			for _, l := range p.Locators {
				if l.Kind == LocatorLine {
					hasLine = true
				}
			}
		}
		if !hasLine {
			t.Errorf("span %d has no line locator: %+v", i, s.Prov)
		}
	}
}
