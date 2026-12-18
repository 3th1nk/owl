package owl

import (
	"strings"
	"testing"
)

func TestParseMarkdownHeadings(t *testing.T) {
	doc := parseSource(t, "a.md", "# Document Title\n\n## Section One\n\nBody paragraph.")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 3 {
		t.Fatalf("node count = %d, want 3", len(nodes))
	}
	if nodes[0].Type != LabelTitle || nodes[0].Level != 1 || nodes[0].Text != "Document Title" {
		t.Errorf("level-1 title mismatch: %+v", nodes[0])
	}
	if nodes[1].Type != LabelSectionHeader || nodes[1].Level != 2 || nodes[1].Text != "Section One" {
		t.Errorf("level-2 title mismatch: %+v", nodes[1])
	}
	if nodes[2].Type != LabelText || nodes[2].Text != "Body paragraph." {
		t.Errorf("paragraph mismatch: %+v", nodes[2])
	}
}

func TestParseMarkdownList(t *testing.T) {
	doc := parseSource(t, "b.md", "- A\n- B\n\n1. First\n2. Second")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("top-level node count = %d, want 2", len(nodes))
	}
	list, ordered := nodes[0], nodes[1]
	if list.Type != LabelGroup || list.Group.Kind != GroupList {
		t.Fatalf("unordered list container mismatch: %+v", list)
	}
	if ordered.Attrs["md.ordered"] != true {
		t.Errorf("ordered list md.ordered = %v, want true", ordered.Attrs["md.ordered"])
	}
	if len(list.Children) != 2 || doc.Node(list.Children[0]).Text != "A" {
		t.Errorf("unordered list item mismatch: %+v", list.Children)
	}
	if len(ordered.Children) != 2 || doc.Node(ordered.Children[1]).Text != "Second" {
		t.Errorf("ordered list item mismatch: %+v", ordered.Children)
	}
}

func TestParseMarkdownCodeAndTable(t *testing.T) {
	doc := parseSource(t, "c.md", "```go\nfmt.Println(\"hi\")\n```\n\n| Col1 | Col2 |\n| --- | --- |\n| A | B |")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("top-level node count = %d, want 2", len(nodes))
	}
	code := nodes[0]
	if code.Type != LabelCode || code.Attrs["md.lang"] != "go" {
		t.Errorf("code block mismatch: %+v", code)
	}
	if !strings.Contains(code.Text, `fmt.Println("hi")`) {
		t.Errorf("code content missing: %q", code.Text)
	}
	td := nodes[1].Table
	if td == nil || td.Rows != 2 || td.Cols != 2 {
		t.Fatalf("table size mismatch: %+v", td)
	}
	if !td.Cells[0][0].Header || td.Cells[0][0].Text != "Col1" {
		t.Errorf("header mismatch: %+v", td.Cells[0])
	}
	if td.Cells[1][1].Text != "B" {
		t.Errorf("cell mismatch: %+v", td.Cells[1])
	}
}

func TestParseMarkdownImageAndLink(t *testing.T) {
	doc := parseSource(t, "d.md", "See [website](https://owl.dev) and image:\n\n![Logo](https://owl.dev/logo.png)")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("top-level node count = %d, want 2", len(nodes))
	}
	if nodes[0].Text != "See website and image:" {
		t.Errorf("link text extraction mismatch: %q", nodes[0].Text)
	}
	if len(doc.Media) != 1 || doc.Media[0].Ref != "https://owl.dev/logo.png" {
		t.Errorf("media registration mismatch: %+v", doc.Media)
	}
	// The picture is attached under its enclosing paragraph node.
	para := nodes[1]
	if para.Type != LabelText || para.Text != "" {
		t.Fatalf("image paragraph mismatch: %+v", para)
	}
	if len(para.Children) != 1 {
		t.Fatalf("image paragraph child count = %d, want 1", len(para.Children))
	}
	pic := doc.Node(para.Children[0])
	if pic.Type != LabelPicture {
		t.Fatalf("image node type = %q, want %q", pic.Type, LabelPicture)
	}
	if pic.Media.Index != 0 || pic.Media.Desc != "Logo" {
		t.Errorf("image reference mismatch: %+v", pic.Media)
	}
}

func TestParseMarkdownBlockquoteLifted(t *testing.T) {
	doc := parseSource(t, "e.md", "> Quoted content.")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 1 || nodes[0].Type != LabelText || nodes[0].Text != "Quoted content." {
		t.Errorf("blockquote should be lifted to body text: %+v", nodes)
	}
}

func TestParseMarkdownLinkAttrs(t *testing.T) {
	doc := parseSource(t, "links.md", "See [docs](https://owl.dev/doc) and [repo](https://github.com/3th1nk/owl).")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 1 || nodes[0].Type != LabelText {
		t.Fatalf("paragraph mismatch: %+v", nodes)
	}
	links := nodes[0].Links
	if len(links) != 2 || links[0] != "https://owl.dev/doc" || links[1] != "https://github.com/3th1nk/owl" {
		t.Errorf("Node.Links mismatch: %v", links)
	}
	if nodes[0].Text != "See docs and repo." {
		t.Errorf("link text extraction mismatch: %q", nodes[0].Text)
	}
}
