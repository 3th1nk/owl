package owl

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// TestUnifiedListDepth: structural nesting and flat backend level attrs all
// feed one depth source across HTML/Markdown/EPUB exports.
func TestUnifiedListDepth(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	list := doc.NewNode()
	ln := doc.Node(list)
	ln.Layer, ln.Type = LayerBody, LabelGroup
	ln.Group = &Group{Kind: GroupList}
	doc.AddChild(doc.Root, list)
	addItem := func(text string, attrs Attrs) {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelListItem, text
		n.Attrs = attrs
		doc.AddChild(list, id)
	}
	addItem("A", nil)
	addItem("B", Attrs{"docx.level": 1})
	addItem("C", Attrs{"doc.level": 2})
	addItem("D", Attrs{"pdf.level": 1})
	addItem("E", Attrs{"pptx.level": 0})
	wantHTML := "<ul>\n<li>A<ul>\n<li>B<ul>\n<li>C</li>\n</ul>\n</li>\n<li>D</li>\n</ul>\n</li>\n<li>E</li>\n</ul>\n"
	if html := HTML(doc); !strings.Contains(html, wantHTML) {
		t.Errorf("HTML nested list mismatch:\nwant:\n%s\ngot:\n%s", wantHTML, html)
	}
	md := Markdown(doc)
	for _, want := range []string{"\n- A\n", "\n    - B\n", "\n        - C\n", "\n    - D\n", "\n- E\n"} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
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
	if !strings.Contains(content, "<li>A<ul>\n<li>B<ul>\n<li>C</li>") {
		t.Errorf("EPUB nested list mismatch:\n%s", content)
	}
}

// TestOrderedListNumberingByLevel: flat-level ordered lists number each
// (container, level) independently and reset nested levels under a new parent.
func TestOrderedListNumberingByLevel(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	list := doc.NewNode()
	ln := doc.Node(list)
	ln.Layer, ln.Type = LayerBody, LabelGroup
	ln.Group = &Group{Kind: GroupList}
	ln.Attrs = Attrs{"md.ordered": true}
	doc.AddChild(doc.Root, list)
	addItem := func(text string, attrs Attrs) {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelListItem, text
		n.Attrs = attrs
		doc.AddChild(list, id)
	}
	addItem("A", nil)
	addItem("B", Attrs{"docx.level": 1})
	addItem("C", Attrs{"pptx.level": 2})
	addItem("D", Attrs{"pdf.level": 1})
	addItem("E", nil)
	md := Markdown(doc)
	want := "\n1. A\n\n    1. B\n\n        1. C\n\n    2. D\n\n2. E\n"
	if !strings.Contains(md, want) {
		t.Errorf("Markdown ordered numbering mismatch:\nwant:\n%s\ngot:\n%s", want, md)
	}
	var pdf bytes.Buffer
	if err := PDF(doc, &pdf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	streams := pdfTestStreams(t, pdf.Bytes())
	if got := strings.Count(streams, "<312E>"); got != 3 {
		t.Errorf("PDF reflow \"1.\" markers = %d, want 3 (A, B, C)", got)
	}
	if got := strings.Count(streams, "<322E>"); got != 2 {
		t.Errorf("PDF reflow \"2.\" markers = %d, want 2 (D, E)", got)
	}
}
