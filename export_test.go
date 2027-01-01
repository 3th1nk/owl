package owl

import (
	"archive/zip"
	"bytes"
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
		"th, td { border: 1px solid #999; padding: 4px 8px; text-align: left; vertical-align: top; }",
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

// TestLinkExport: single-target node/cell links become native hyperlinks in
// Markdown, HTML, EPUB and DOCX exports.
func TestLinkExport(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "links.pdf", SHA256: "0123456789abcdef"}
	mk := func(typ Label, text string, links []string) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, typ, text
		n.Links = links
		doc.AddChild(doc.Root, id)
		return n
	}
	head := doc.NewNode()
	hn := doc.Node(head)
	hn.Layer, hn.Type, hn.Text = LayerBody, LabelSectionHeader, "Section One"
	hn.Level = 2
	doc.AddChild(doc.Root, head)
	mk(LabelText, "Visit site", []string{"https://example.com/a?b=1&c=2"})
	mk(LabelText, "Jump", []string{"#section-one"})
	list := doc.NewNode()
	ln := doc.Node(list)
	ln.Layer, ln.Type = LayerBody, LabelGroup
	ln.Group = &Group{Kind: GroupList}
	doc.AddChild(doc.Root, list)
	item := doc.NewNode()
	in := doc.Node(item)
	in.Layer, in.Type, in.Text = LayerBody, LabelListItem, "Linked item"
	in.Links = []string{"https://example.com/item"}
	doc.AddChild(list, item)
	tbl := doc.NewNode()
	tn := doc.Node(tbl)
	tn.Layer, tn.Type = LayerBody, LabelTable
	tn.Table = &TableData{Rows: 1, Cols: 1, Cells: [][]Cell{{{Text: "Cell", Links: []string{"https://example.com/cell"}}}}}
	doc.AddChild(doc.Root, tbl)

	md := Markdown(doc)
	for _, want := range []string{
		"[Visit site](https://example.com/a?b=1&c=2)",
		"[Jump](#section-one)",
		"- [Linked item](https://example.com/item)",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
		}
	}
	html := HTML(doc)
	for _, want := range []string{
		`<h2>Section One</h2>`,
		`<p><a href="https://example.com/a?b=1&amp;c=2">Visit site</a></p>`,
		`<p><a href="#section-one">Jump</a></p>`,
		`<li><a href="https://example.com/item">Linked item</a></li>`,
		`<td><a href="https://example.com/cell">Cell</a></td>`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("HTML missing %q:\n%s", want, html)
		}
	}
	var eb bytes.Buffer
	if err := EPUB(doc, &eb); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(eb.Bytes()), int64(eb.Len()))
	if err != nil {
		t.Fatalf("epub zip: %v", err)
	}
	content := string(mustZipFile(zr, "OEBPS/content.xhtml"))
	if !strings.Contains(content, `<a href="https://example.com/a?b=1&amp;c=2">Visit site</a>`) {
		t.Errorf("EPUB content missing hyperlink:\n%s", content)
	}
	var db bytes.Buffer
	if err := DOCX(doc, &db); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	zr, err = zip.NewReader(bytes.NewReader(db.Bytes()), int64(db.Len()))
	if err != nil {
		t.Fatalf("docx zip: %v", err)
	}
	docXML := string(mustZipFile(zr, "word/document.xml"))
	for _, want := range []string{
		`<w:bookmarkStart w:id="1" w:name="section_one"/>`,
		`<w:bookmarkEnd w:id="1"/>`,
		`<w:hyperlink r:id="rId3"><w:r><w:t xml:space="preserve">Visit site</w:t></w:r></w:hyperlink>`,
		`<w:hyperlink w:anchor="section_one"><w:r><w:t xml:space="preserve">Jump</w:t></w:r></w:hyperlink>`,
		`<w:hyperlink r:id="rId5"><w:r><w:t xml:space="preserve">Cell</w:t></w:r></w:hyperlink>`,
	} {
		if !strings.Contains(docXML, want) {
			t.Errorf("DOCX document missing %q:\n%s", want, docXML)
		}
	}
	rels := string(mustZipFile(zr, "word/_rels/document.xml.rels"))
	for _, want := range []string{
		`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/a?b=1&amp;c=2" TargetMode="External"`,
		`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com/cell" TargetMode="External"`,
	} {
		if !strings.Contains(rels, want) {
			t.Errorf("DOCX rels missing %q:\n%s", want, rels)
		}
	}
	if strings.Contains(rels, "#section-one") {
		t.Errorf("internal anchor must not allocate an external relationship:\n%s", rels)
	}
}

// TestMarkdownLinkEscaping: brackets/emphasis characters in the label and
// spaces/parens in the destination use the escaped/angle-bracket forms.
func TestMarkdownLinkEscaping(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer, n.Type, n.Text = LayerBody, LabelText, "a [b] *c* _d_"
	n.Links = []string{"https://example.com/a (b)"}
	doc.AddChild(doc.Root, id)
	md := Markdown(doc)
	want := `[a \[b\] \*c\* \_d\_](<https://example.com/a (b)>)`
	if !strings.Contains(md, want) {
		t.Errorf("Markdown missing escaped link %q:\n%s", want, md)
	}
}

// TestDOCXBookmarkAnchors: bookmark names are Word-valid (letter start,
// underscore separators), matching fragments resolve to w:anchor, and
// unmatched fragments remain internal w:anchor links (no external rel).
func TestDOCXBookmarkAnchors(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	add := func(typ Label, text string, links []string) {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, typ, text
		n.Level = 2
		n.Links = links
		doc.AddChild(doc.Root, id)
	}
	add(LabelSectionHeader, "2024 报告", nil)
	add(LabelText, "Jump2", []string{"#2024-报告"})
	add(LabelText, "Missing", []string{"#missing"})
	var buf bytes.Buffer
	if err := DOCX(doc, &buf); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("docx zip: %v", err)
	}
	docXML := string(mustZipFile(zr, "word/document.xml"))
	for _, want := range []string{
		`<w:bookmarkStart w:id="1" w:name="h_2024_报告"/>`,
		`<w:hyperlink w:anchor="h_2024_报告"><w:r><w:t xml:space="preserve">Jump2</w:t></w:r></w:hyperlink>`,
		`<w:hyperlink w:anchor="missing"><w:r><w:t xml:space="preserve">Missing</w:t></w:r></w:hyperlink>`,
	} {
		if !strings.Contains(docXML, want) {
			t.Errorf("DOCX document missing %q:\n%s", want, docXML)
		}
	}
	rels := string(mustZipFile(zr, "word/_rels/document.xml.rels"))
	if strings.Contains(rels, `#missing`) {
		t.Errorf("internal fragment must not allocate an external rel:\n%s", rels)
	}
}
