package owl

// DOCX export tests: round-trip verification (owl's own DOCX reader parses the
// exported output and cross-checks source IR semantics), OPC structure,
// determinism, media embedding and fallback.

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// docxFixture mirrors the EPUB fixture: title/paragraphs/list/table/formula/images.
func docxFixture(t *testing.T) (*Document, func(ref string) ([]byte, error)) {
	t.Helper()
	store := &mapStore{files: map[string][]byte{
		"img-0.jpg": append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0xAA}, 32)...),
		"img-1.png": append([]byte{0x89, 'P', 'N', 'G'}, bytes.Repeat([]byte{0xBB}, 32)...),
	}}
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "manual.pdf", SHA256: "0123456789abcdef"}
	mk := func(typ Label, text string) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, typ, text
		doc.AddChild(doc.Root, id)
		return n
	}
	t1 := mk(LabelTitle, "Manual")
	t1.Level = 1
	t1.Prov = []Provenance{{Page: 1}}
	mk(LabelSectionHeader, "Getting Started").Level = 2
	mk(LabelText, "Call directly after installation.")

	list := doc.NewNode()
	ln := doc.Node(list)
	ln.Layer, ln.Type = LayerBody, LabelGroup
	ln.Group = &Group{Kind: GroupList}
	ln.Attrs = Attrs{"md.ordered": true}
	doc.AddChild(doc.Root, list)
	for _, item := range []string{"Step A", "Step B"} {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelListItem, item
		doc.AddChild(list, id)
	}

	tbl := doc.NewNode()
	tn := doc.Node(tbl)
	tn.Layer, tn.Type = LayerBody, LabelTable
	tn.Table = &TableData{Rows: 3, Cols: 3, Cells: [][]Cell{
		{{Text: "Name", Header: true, ColSpan: 2}, {}, {Text: "Value", Header: true}},
		{{Text: "A", RowSpan: 2}, {Text: "B"}, {Text: "1"}},
		{{}, {Text: "C"}, {Text: "2"}},
	}}
	tn.Prov = []Provenance{{Page: 1}}
	doc.AddChild(doc.Root, tbl)
	f := mk(LabelFormula, `a &\\ b = c`)
	f.Prov = []Provenance{{Page: 2}} // page boundary: export should insert a page break before the formula block

	for i, desc := range []string{"Figure 1", "Figure 2"} {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type = LayerBody, LabelPicture
		n.Media = &MediaRef{Index: i, Desc: desc}
		n.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 60, Y0: 100, X1: 180, Y1: 160}}}
		doc.AddChild(doc.Root, id)
	}
	doc.Pages = []Page{{Width: 400, Height: 300}}
	doc.Media = []Media{
		{Ref: "stored/img-0.jpg", MIMEType: "image/jpeg", Size: 36},
		{Ref: "stored/img-1.png", MIMEType: "image/png", Size: 36},
	}
	return doc, store.mediaSource()
}

// TestDOCXRoundTrip round-trips: owl's DOCX reader parses the exported output
// and cross-checks semantics (heading levels/lists/tables/formulas/images).
func TestDOCXRoundTrip(t *testing.T) {
	doc, src := docxFixture(t)
	var buf bytes.Buffer
	if err := DOCX(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("manual.docx", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("parse readback: %v", err)
	}
	if back.Format != FormatDOCX {
		t.Fatalf("readback format = %v, want docx", back.Format)
	}
	// Semantic assertions: heading levels, lists, tables, formulas, images.
	var sawTitle, sawList, sawTable, sawFormula, sawPic int
	Walk(back, func(n *Node) bool {
		switch n.Type {
		case LabelTitle:
			sawTitle++
			if n.Level != 1 {
				t.Errorf("heading level = %d, want 1", n.Level)
			}
			if n.Text != "Manual" {
				t.Errorf("title text = %q", n.Text)
			}
		case LabelSectionHeader:
			if n.Level != 2 || n.Text != "Getting Started" {
				t.Errorf("section mismatch: %q L%d", n.Text, n.Level)
			}
		case LabelListItem:
			sawList++
		case LabelTable:
			sawTable++
			td := n.Table
			if td == nil || td.Rows != 3 || td.Cols != 3 {
				t.Fatalf("table grid mismatch: %+v", td)
			}
			if td.Cells[0][0].ColSpan != 2 {
				t.Errorf("gridSpan round-trip mismatch: %+v", td.Cells[0][0])
			}
			if td.Cells[1][0].RowSpan != 2 {
				t.Errorf("vMerge round-trip mismatch: %+v", td.Cells[1][0])
			}
			if td.Cells[1][1].Text != "B" {
				t.Errorf("cell text mismatch: %q", td.Cells[1][1].Text)
			}
		case LabelFormula:
			sawFormula++ // embedded OMML is restored to latex by the read-direction omml.go
		case LabelPicture:
			sawPic++
		}
		return true
	})
	if sawTitle != 1 || sawList != 2 || sawTable != 1 || sawFormula != 1 || sawPic != 2 {
		t.Errorf("block counts mismatch: title=%d list=%d table=%d formula=%d pic=%d", sawTitle, sawList, sawTable, sawFormula, sawPic)
	}
}

// TestDOCXStructure checks OPC structure and determinism.
func TestDOCXStructure(t *testing.T) {
	doc, src := docxFixture(t)
	var a, b bytes.Buffer
	if err := DOCX(doc, &a, WithMediaSource(src)); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	if err := DOCX(doc, &b, WithMediaSource(src)); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("two exports differ")
	}
	zr, err := zip.NewReader(bytes.NewReader(a.Bytes()), int64(a.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	for _, name := range []string{
		"[Content_Types].xml", "_rels/.rels", "word/document.xml",
		"word/_rels/document.xml.rels", "word/styles.xml", "word/numbering.xml",
		"word/media/image1.jpeg", "word/media/image2.png",
	} {
		found := false
		for _, f := range zr.File {
			if f.Name == name {
				found = true
			}
		}
		if !found {
			t.Errorf("missing entry %s", name)
		}
	}
	document := string(mustZipFile(zr, "word/document.xml"))
	for _, want := range []string{
		`<w:pStyle w:val="Heading1"/>`, `<w:outlineLvl w:val="0"/>`,
		`<w:numId w:val="1"/>`, `<w:gridSpan`, `<w:tblHeader/>`,
		`r:embed="rId3"`, `<w:br w:type="page"/>`,
	} {
		if !strings.Contains(document, want) {
			t.Errorf("document.xml missing %q", want)
		}
	}
}

// TestDOCXMediaDegraded media read failure: images fall back to alt text, no dead links.
func TestDOCXMediaDegraded(t *testing.T) {
	doc, _ := docxFixture(t)
	var buf bytes.Buffer
	if err := DOCX(doc, &buf); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "word/media/") {
			t.Errorf("failed media read should not be embedded: %s", f.Name)
		}
	}
	document := string(mustZipFile(zr, "word/document.xml"))
	if strings.Contains(document, "r:embed") {
		t.Errorf("blip reference should not remain after degradation")
	}
	if !strings.Contains(document, "Figure 1") || !strings.Contains(document, "Figure 2") {
		t.Errorf("missing fallback alt text")
	}
}
