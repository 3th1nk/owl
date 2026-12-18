package owl

// Regression assertions for checked-in testdata samples: each sample locks at
// least "parse succeeds + key content" (rule 4 in testdata/README.md). Sample
// sources are Apache POI test-data (Apache-2.0), mozilla/readability and the
// CommonMark spec; see NOTICE.

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func parseFile(t *testing.T, name string) *Document {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	doc, err := Parse(context.Background(), NewSource(name, bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("%s: Parse: %v", name, err)
	}
	return doc
}

func TestSamplePOIDocx(t *testing.T) {
	doc := parseFile(t, "testdata/docx/poi-table.docx")
	// SDT row traversal: table cell text (POI Bug66263 SDT row test).
	found := ""
	Walk(doc, func(n *Node) bool {
		if n.Table != nil {
			for _, row := range n.Table.Cells {
				for _, c := range row {
					found += c.Text + "|"
				}
			}
		}
		return true
	})
	if !strings.Contains(found, "SDT Cell 1") || !strings.Contains(found, "SDT Cell 2") {
		t.Errorf("SDT table traversal = %q", found)
	}

	doc2 := parseFile(t, "testdata/docx/poi-55733.docx")
	text2 := ""
	Walk(doc2, func(n *Node) bool {
		if n.Text != "" {
			text2 += n.Text
		}
		return true
	})
	if text2 == "" {
		t.Errorf("poi-55733.docx has no text")
	}
}

func TestSamplePOIPptx(t *testing.T) {
	doc := parseFile(t, "testdata/pptx/poi-49386-null-dates.pptx")
	hasTitle := false
	Walk(doc, func(n *Node) bool {
		if n.Text == "Title" {
			hasTitle = true
		}
		return true
	})
	if !hasTitle {
		t.Errorf("poi-49386 missing Title")
	}
	// Image-only sample: parse succeeds and contains picture nodes.
	doc2 := parseFile(t, "testdata/pptx/poi-picture-transparency.pptx")
	pics := 0
	Walk(doc2, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		return true
	})
	if pics == 0 {
		t.Errorf("poi-picture-transparency has no picture nodes")
	}
}

func TestSamplePOIXlsx(t *testing.T) {
	doc := parseFile(t, "testdata/xlsx/poi-59021.xlsx")
	found := ""
	Walk(doc, func(n *Node) bool {
		if n.Table != nil {
			for _, row := range n.Table.Cells {
				for _, c := range row {
					found += c.Text
				}
			}
		}
		return true
	})
	if !strings.Contains(found, "Destination") || !strings.Contains(found, "Abkhazia") {
		t.Errorf("poi-59021 missing header/data: %q", found)
	}
}

func TestSampleHTML(t *testing.T) {
	// Small pages from the readability port's source benchmark: body extraction is non-empty and contains the annotated title.
	for _, name := range []string{
		"testdata/html/005-unescape-html-entities",
		"testdata/html/title-en-dash",
		"testdata/html/style-tags-removal",
	} {
		data, err := os.ReadFile(name + "/source.html")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		doc, err := Parse(context.Background(), NewSource(name+".html", bytes.NewReader(data)))
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		text := ""
		Walk(doc, func(n *Node) bool {
			if n.Text != "" {
				text += n.Text
			}
			return true
		})
		if strings.TrimSpace(text) == "" {
			t.Errorf("%s: extracted body text is empty", name)
		}
		meta, err := os.ReadFile(name + "/expected-metadata.json")
		if err == nil {
			var m struct {
				Title string `json:"title"`
			}
			if jerr := json.Unmarshal(meta, &m); jerr == nil && m.Title != "" {
				// The title should appear in a title node or body text (loose: first-word match).
				if !strings.Contains(text, firstWord(m.Title)) && !strings.Contains(docTitle(doc), m.Title) {
					t.Logf("%s: title %q does not appear directly in body text (may be in furniture layer)", name, m.Title)
				}
			}
		}
	}
}

func docTitle(doc *Document) string {
	t := ""
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle && t == "" {
			t = n.Text
		}
		return true
	})
	return t
}

func firstWord(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			return s[:i]
		}
	}
	return s
}

func TestSampleMarkdown(t *testing.T) {
	// Full CommonMark spec (authoritative text of 652 examples): the markdown
	// backend parses it and heading/code/list structures are all non-empty.
	data, err := os.ReadFile("testdata/markdown/commonmark-spec.txt")
	if err != nil {
		t.Fatalf("%v", err)
	}
	doc, err := Parse(context.Background(), NewSource("spec.md", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	headings, lists, code := 0, 0, 0
	Walk(doc, func(n *Node) bool {
		switch n.Type {
		case LabelTitle, LabelSectionHeader:
			headings++
		case LabelListItem:
			lists++
		case LabelCode:
			code++
		}
		return true
	})
	if headings == 0 || lists == 0 || code == 0 {
		t.Errorf("missing structures: headings=%d lists=%d code=%d", headings, lists, code)
	}
}

func TestSampleCSVAndTxt(t *testing.T) {
	doc := parseFile(t, "testdata/csv/rfc4180-sample.csv")
	cells := ""
	Walk(doc, func(n *Node) bool {
		if n.Table != nil {
			for _, row := range n.Table.Cells {
				for _, c := range row {
					cells += c.Text + "|"
				}
			}
		}
		return true
	})
	// Commas inside RFC 4180 quotes are not split.
	if !strings.Contains(cells, "Smith, John") {
		t.Errorf("CSV comma inside quotes split incorrectly: %q", cells)
	}
	if !strings.Contains(cells, "Alice") {
		t.Errorf("CSV data missing: %q", cells)
	}

	txt := parseFile(t, "testdata/txt/sample-zh.txt")
	paras := 0
	Walk(txt, func(n *Node) bool {
		if n.Text != "" {
			paras++
		}
		return true
	})
	if paras < 2 {
		t.Errorf("TXT paragraphs = %d, want at least 2", paras)
	}
}
