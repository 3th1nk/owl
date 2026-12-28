package owl

import (
	"strings"
	"testing"
)

const mdSample = `# User Manual

## Getting Started

Call it directly after installation.

- Step A
- Step B

` + "```go\nprintln(\"hi\")\n```" + `

| Name | Value |
| --- | --- |
| A | 1 |
`

func TestMarkdownExportRoundTrip(t *testing.T) {
	doc := parseSource(t, "manual.md", mdSample)
	out := Markdown(doc)

	for _, want := range []string{
		"# User Manual",
		"## Getting Started",
		"Call it directly after installation.",
		"- Step A",
		"- Step B",
		"```go\nprintln(\"hi\")\n```",
		// Table HTML-in-md: official evaluation convention (header in thead/th, data rows in tbody/td).
		"<table>",
		"<th>Name</th>",
		"<td>A</td>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("export missing %q.\nfull output:\n%s", want, out)
		}
	}
}

func TestTextExport(t *testing.T) {
	doc := parseSource(t, "manual.md", mdSample)
	out := Text(doc)
	for _, want := range []string{"User Manual", "Getting Started", "Step A", "Name\tValue"} {
		if !strings.Contains(out, want) {
			t.Errorf("text export missing %q.\nfull output:\n%s", want, out)
		}
	}
}

func TestTextExportTable(t *testing.T) {
	doc := parseSource(t, "table.csv", "a,b\n1,2\n")
	out := Text(doc)
	if !strings.Contains(out, "a\tb") || !strings.Contains(out, "1\t2") {
		t.Errorf("CSV table export mismatch:\n%s", out)
	}
}

// In-cell line breaks are expressed as inline <br/> in the md embedded HTML
// table (GT table in-cell breaks are br nodes, the evaluator preserves br
// during normalization; cellHTMLText escapes uniformly and converts newlines
// to br).
func TestMarkdownTableCellBreak(t *testing.T) {
	td := &TableData{Rows: 2, Cols: 1, Cells: [][]Cell{
		{{Text: "A", Header: true}},
		{{Text: "Line 1\nLine 2"}},
	}}
	out := tableHTML(td)
	if !strings.Contains(out, "Line 1<br/>Line 2") || strings.Contains(out, "Line 1\n") {
		t.Errorf("in-cell newline should render as <br/>:\n%s", out)
	}
}

func TestWalkVisitsAll(t *testing.T) {
	doc := parseSource(t, "manual.md", mdSample)
	count := 0
	Walk(doc, func(n *Node) bool {
		count++
		return true
	})
	// At least root + 2 headings + paragraph + 1 list container + 2 list items + code + table.
	if count < 9 {
		t.Errorf("visited node count = %d, too few", count)
	}
}

func TestHTMLExport(t *testing.T) {
	doc := parseSource(t, "manual.md", mdSample)
	out := HTML(doc)
	for _, want := range []string{
		"<title>User Manual</title>",
		"<h1>User Manual</h1>",
		"<h2>Getting Started</h2>",
		"<p>Call it directly after installation.</p>",
		"<ul>", "<li>Step A</li>", "<li>Step B</li>",
		"<pre><code class=\"language-go\">println(&quot;hi&quot;)</code></pre>",
		"<table>", "<th>Name</th>", "<td>A</td>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML export missing %q.\nfull output:\n%s", want, out)
		}
	}
}

func TestHTMLTableHeadSpan(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	root := doc.Root
	tbl := doc.NewNode()
	doc.Node(tbl).Type = LabelTable
	doc.Node(tbl).Table = &TableData{
		Rows: 2, Cols: 3,
		Cells: [][]Cell{
			{{Text: "Name", Header: true, ColSpan: 2}, {}, {Text: "Value", Header: true}},
			{{Text: "A", RowSpan: 2}, {Text: "B"}, {Text: "1"}},
			{{}, {Text: "C"}, {Text: "2"}},
		},
	}
	doc.AddChild(root, tbl)
	out := HTML(doc)
	for _, want := range []string{
		"<thead>",
		`<th colspan="2">Name</th>`,
		"<th>Value</th>",
		`<td rowspan="2">A</td>`,
		"</thead>",
		"<tbody>",
		"<td>C</td>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("HTML table export missing %q.\nfull output:\n%s", want, out)
		}
	}
	// Zero-value cells covered by spans must not emit extra cells (4 real cells excluding the rowspan cell).
	if strings.Count(out, "<td>") != 4 {
		t.Errorf("covered cells emitted more than once:\n%s", out)
	}
}

func TestContentListExport(t *testing.T) {
	doc := parseSource(t, "manual.md", mdSample)
	data, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	out := string(data)
	for _, want := range []string{
		`"type": "text"`,
		`"text_level": 1`,
		`"type": "list"`,
		`"list_items"`,
		`"type": "table"`,
		`"table_body": "<table>`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("content_list missing %q.\nfull output:\n%s", want, out)
		}
	}
}

// TestContentListItemNestedBlocks: blocks nested inside list items (tables,
// images) are emitted after the list block instead of being dropped with it.
func TestContentListItemNestedBlocks(t *testing.T) {
	src := `<html><body><ol><li>Item with a table<table><tr><td>Cell A</td><td>Cell B</td></tr></table></li><li>Plain item</li></ol></body></html>`
	doc := parseSource(t, "nested_li.html", src)
	data, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	out := string(data)
	if !strings.Contains(out, `"list_items"`) || !strings.Contains(out, "Item with a table") || !strings.Contains(out, "Plain item") {
		t.Errorf("list items missing.\nfull output:\n%s", out)
	}
	if !strings.Contains(out, `"type": "table"`) || !strings.Contains(out, "Cell A") {
		t.Errorf("nested table block missing.\nfull output:\n%s", out)
	}
	// Reading order: the list block comes before the nested table block.
	if strings.Index(out, `"type": "list"`) > strings.Index(out, `"type": "table"`) {
		t.Errorf("nested table should follow the list block.\nfull output:\n%s", out)
	}
}
