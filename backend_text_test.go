package owl

import (
	"bytes"
	"testing"
)

// parseSource builds input and parses it; shared convenience entry for tests.
func parseSource(t *testing.T, name, content string) *Document {
	t.Helper()
	return parseSourceBytes(t, name, []byte(content))
}

// parseSourceBytes is the byte-stream version of the test entry.
func parseSourceBytes(t *testing.T, name string, content []byte) *Document {
	t.Helper()
	doc, err := Parse(t.Context(), NewSource(name, bytes.NewReader(content)))
	if err != nil {
		t.Fatalf("Parse(%q): %v", name, err)
	}
	return doc
}

// bodyNodes returns body child nodes under the root.
func bodyNodes(t *testing.T, doc *Document) []*Node {
	t.Helper()
	root := doc.Node(doc.Root)
	if root == nil {
		t.Fatal("root node missing")
	}
	var nodes []*Node
	for _, id := range root.Children {
		n := doc.Node(id)
		if n != nil {
			nodes = append(nodes, n)
		}
	}
	return nodes
}

func TestParseTextParagraphs(t *testing.T) {
	doc := parseSource(t, "a.txt", "First paragraph.\n\nSecond paragraph.\nMulti-line paragraph.\n\nThird paragraph.")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 3 {
		t.Fatalf("paragraph count = %d, want 3", len(nodes))
	}
	for i, want := range []string{"First paragraph.", "Second paragraph.\nMulti-line paragraph.", "Third paragraph."} {
		if nodes[i].Text != want {
			t.Errorf("paragraph %d = %q, want %q", i, nodes[i].Text, want)
		}
		if nodes[i].Type != LabelText {
			t.Errorf("paragraph %d type = %q, want %q", i, nodes[i].Type, LabelText)
		}
	}
}

func TestParseTextHeadings(t *testing.T) {
	doc := parseSource(t, "b.txt", "第一章 总则\n\n1. 范围\n\n1.2 引用标准\n\n第一节 说明\n\n普通正文，无标题。")
	nodes := bodyNodes(t, doc)
	wantLevels := []int{1, 1, 2, 2, 0}
	if len(nodes) != len(wantLevels) {
		t.Fatalf("node count = %d, want %d", len(nodes), len(wantLevels))
	}
	for i, n := range nodes {
		if wantLevels[i] == 0 {
			if n.Type != LabelText {
				t.Errorf("node %d should be body text, got %q", i, n.Type)
			}
			continue
		}
		if n.Type != LabelSectionHeader {
			t.Errorf("node %d should be a heading, got %q", i, n.Type)
		}
		if n.Level != wantLevels[i] {
			t.Errorf("node %d level = %d, want %d", i, n.Level, wantLevels[i])
		}
	}
}

func TestParseTextProvenance(t *testing.T) {
	doc := parseSource(t, "c.txt", "First line\n\nThird line")
	nodes := bodyNodes(t, doc)
	if len(nodes) != 2 {
		t.Fatalf("paragraph count = %d, want 2", len(nodes))
	}
	if got := nodes[0].Prov[0].Locators[0].Value; got != "1" {
		t.Errorf("first paragraph line = %q, want \"1\"", got)
	}
	if got := nodes[1].Prov[0].Locators[0].Value; got != "3" {
		t.Errorf("second paragraph line = %q, want \"3\"", got)
	}
}
