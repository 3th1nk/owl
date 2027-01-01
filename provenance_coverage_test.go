package owl

// Cross-format provenance completeness check: every content node of every
// format must carry source provenance (a bounding box and/or locators), so
// exported passages and chunks can always be traced back to their origin.
// The table below asserts per-format minimum coverage; a format failing the
// check names the uncovered nodes.

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

// provFixture is one format's representative fixture in the coverage table.
type provFixture struct {
	name string
	path string // empty: content is inline
	data string
}

// provContentNodes reports the document's content nodes: nodes carrying text,
// a table or media, excluding structural groups and invisible layers.
func provContentNodes(doc *Document) []*Node {
	var out []*Node
	Walk(doc, func(n *Node) bool {
		if n.Text != "" || n.Table != nil || n.Media != nil {
			if n.Type != LabelGroup && n.Layer != LayerInvisible {
				out = append(out, n)
			}
		}
		return true
	})
	return out
}

// provLocated reports whether a node's provenance actually locates it: at
// least one entry with a bounding box or locators.
func provLocated(n *Node) bool {
	for i := range n.Prov {
		if n.Prov[i].BBox != nil || len(n.Prov[i].Locators) > 0 {
			return true
		}
	}
	return false
}

// TestProvenanceCoverageCrossFormat: content nodes across formats carry
// provenance (bbox or locators). Minimum coverage is asserted per format;
// failures list sample uncovered nodes so gaps can be named and fixed.
func TestProvenanceCoverageCrossFormat(t *testing.T) {
	fixtures := []provFixture{
		{"pdf", "testdata/pdf/span-table.pdf", ""},
		{"docx", "testdata/docx/poi-table.docx", ""},
		{"doc", "testdata/doc/sample-doc.doc", ""},
		{"rtf", "testdata/rtf/sample-rtf.rtf", ""},
		{"odt", "testdata/odt/sample-odt.odt", ""},
		{"ods", "testdata/ods/sample-ods.ods", ""},
		{"odp", "testdata/odp/sample-odp.odp", ""},
		{"xlsx", "testdata/xlsx/sample-xlsx-multisheet.xlsx", ""},
		{"xls", "testdata/xls/sample-xls.xls", ""},
		{"xlsb", "testdata/xlsb/poi-sample.xlsb", ""},
		{"pptx", "testdata/pptx/poi-picture-transparency.pptx", ""},
		{"ppt", "testdata/ppt/poi-basic.ppt", ""},
		{"eml", "testdata/eml/sample-attachments.eml", ""},
		{"ofd", "testdata/ofd/ofdrw-helloworld.ofd", ""},
		{"html", "", "<html><head><title>t</title></head><body><h1>Heading</h1><p>Paragraph one.</p><table><tr><td>cell</td></tr></table></body></html>"},
		{"markdown", "", "# Heading\n\nParagraph one.\n\n| a | b |\n|---|---|\n| 1 | 2 |\n"},
		{"txt", "", "first line\nsecond line\n"},
		{"csv", "", "a,b\n1,2\n"},
		{"msg", "", "msg"}, // built below (CFB writer)
		{"zip", "", "zip"}, // built below (archive/zip)
		{"tar", "", "tar"}, // built below (archive/tar)
	}
	for _, fx := range fixtures {
		t.Run(fx.name, func(t *testing.T) {
			var doc *Document
			switch fx.name {
			case "msg":
				xlsx, err := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
				if err != nil {
					t.Fatalf("attachment payload: %v", err)
				}
				fx.data = string(buildMSG(t, "季度报价单", "李四", []byte("请查收报价。"), map[string][]byte{"quotes.xlsx": xlsx}))
			case "zip":
				var buf bytes.Buffer
				zw := zip.NewWriter(&buf)
				w, _ := zw.Create("readme.txt")
				w.Write([]byte("readme"))
				zw.Close()
				fx.data = buf.String()
			case "tar":
				fx.data = string(buildTARArchive(t, false, tarFile{"readme.txt", []byte("readme"), false}))
			}
			if fx.path != "" {
				data, err := os.ReadFile(fx.path)
				if err != nil {
					t.Fatalf("read %s: %v", fx.path, err)
				}
				var perr error
				doc, perr = Parse(context.Background(), NewSource(fx.path, bytes.NewReader(data)))
				if perr != nil {
					t.Fatalf("Parse %s: %v", fx.path, perr)
				}
			} else {
				var perr error
				doc, perr = Parse(context.Background(), NewSource("prov."+fx.name, strings.NewReader(fx.data)))
				if perr != nil {
					t.Fatalf("Parse %s: %v", fx.name, perr)
				}
			}
			nodes := provContentNodes(doc)
			if len(nodes) == 0 {
				t.Fatal("no content nodes parsed")
			}
			var missing []string
			for _, n := range nodes {
				if !provLocated(n) {
					missing = append(missing, strings.TrimSpace(string(n.Type)+" "+n.Text))
				}
			}
			covered := len(nodes) - len(missing)
			percent := 100 * covered / len(nodes)
			t.Logf("%s: %d/%d content nodes located (%d%%)", fx.name, covered, len(nodes), percent)
			if len(missing) > 0 {
				sample := missing
				if len(sample) > 5 {
					sample = sample[:5]
				}
				t.Errorf("%s provenance coverage %d%% (%d/%d uncovered), want 100%%; sample uncovered: %q",
					fx.name, percent, len(missing), len(nodes), sample)
			}
		})
	}
}
