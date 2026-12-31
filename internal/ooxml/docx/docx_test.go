package docx

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/ooxml"
)

// buildDocx builds a minimal DOCX package.
func buildDocx(t *testing.T, entries map[string]string) *ooxml.Package {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create: %v", err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	p, err := ooxml.Open(buf.Bytes(), ooxml.DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return p
}

const relsXML = `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`

const stylesXML = `<?xml version="1.0"?><styles xmlns:w="urn:test">
<w:style w:type="paragraph" w:styleId="T1"><w:name w:val="heading 1"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style>
<w:style w:type="paragraph" w:styleId="T2"><w:name w:val="heading 2"/></w:style>
<w:style w:type="paragraph" w:styleId="H9"><w:name w:val="heading 9"/></w:style>
<w:style w:type="paragraph" w:styleId="Body" w:customStyle="1"><w:name w:val="heading 5"/></w:style>
</styles>`

const documentXML = `<?xml version="1.0"?><doc xmlns:w="urn:test"><w:body>
<w:p><w:pPr><w:pStyle w:val="T1"/></w:pPr><w:r><w:t>Document Title</w:t></w:r></w:p>
<w:p><w:r><w:t>Body text</w:t></w:r><w:r><w:t> with end</w:t></w:r><w:r><w:tab/><w:t>Tab</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:ilvl w:val="1"/><w:numId w:val="7"/></w:numPr></w:pPr><w:r><w:t>List A</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="7"/></w:numPr></w:pPr><w:r><w:t>List B</w:t></w:r></w:p>
<w:p><w:r><w:drawing><a:blip r:embed="rImg1"/></w:drawing></w:r></w:p>
<w:tbl><w:tr>
<w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>Span cell</w:t></w:r></w:p></w:tc>
<w:tc><w:tcPr><w:vMerge w:val="restart"/></w:tcPr><w:p><w:r><w:t>VMerge start</w:t></w:r></w:p></w:tc>
</w:tr><w:tr>
<w:tc><w:p><w:r><w:t>Plain cell</w:t></w:r></w:p></w:tc>
<w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p><w:r><w:t>Continuation cell</w:t></w:r></w:p></w:tc>
</w:tr></w:tbl>
<w:sdt><w:sdtContent><w:p><w:r><w:t>SDT text</w:t></w:r></w:p></w:sdtContent></w:sdt>
<w:sectPr><w:headerReference w:type="default" r:id="rH1"/></w:sectPr>
</body></doc>`

// Revisions (final view after accepting revisions): w:ins/w:moveTo are body
// text, w:del/w:moveFrom are dropped; table row/cell-level del are likewise
// dropped; gridBefore at the row start is recorded in TRow.GridBefore.
const revisionXML = `<?xml version="1.0"?><doc xmlns:w="urn:test"><w:body>
<w:p><w:ins><w:r><w:t>Inserted </w:t></w:r><w:del><w:r><w:delText>Deleted in paragraph</w:delText></w:r></w:del><w:moveFrom><w:r><w:t>Moved from</w:t></w:r></w:moveFrom><w:moveTo><w:r><w:t>Moved here</w:t></w:r></w:moveTo></w:p>
<w:p><w:r><w:t>Kept paragraph</w:t></w:r></w:p>
<w:del><w:p><w:r><w:t>Deleted paragraph</w:t></w:r></w:p></w:del>
<w:p><w:r><w:drawing><wps:txbx><w:txbxContent><w:p><w:del><w:r><w:t>Deleted in box</w:t></w:r></w:del></w:p><w:p><w:r><w:t>Kept in box</w:t></w:r></w:p></w:txbxContent></wps:txbx></w:drawing></w:r></w:p>
<w:tbl><w:tr><w:trPr><w:del/></w:trPr><w:tc><w:p><w:r><w:t>Deleted row</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:trPr><w:gridBefore w:val="2"/></w:trPr><w:tc><w:p><w:r><w:t>Indented cell</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:tcPr><w:cellDel/></w:tcPr><w:p><w:r><w:t>Deleted cell</w:t></w:r></w:p></w:tc><w:tc><w:del><w:p><w:r><w:t>Deleted in cell</w:t></w:r></w:p></w:del><w:p><w:r><w:t>Kept in cell</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
</body></doc>`

func testPackage(t *testing.T) *ooxml.Package {
	return buildDocx(t, map[string]string{
		"_rels/.rels":                  relsXML,
		"[Content_Types].xml":          `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml":            documentXML,
		"word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rImg1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/><Relationship Id="rH1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/header" Target="header1.xml"/><Relationship Id="rC1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments" Target="comments.xml"/><Relationship Id="rFn1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footnotes" Target="footnotes.xml"/></Relationships>`,
		"word/styles.xml":              stylesXML,
		"word/header1.xml":             `<?xml version="1.0"?><hdr xmlns:w="urn:test"><w:p><w:r><w:t>Header text</w:t></w:r></w:p></hdr>`,
		"word/comments.xml":            `<?xml version="1.0"?><comments xmlns:w="urn:test"><w:comment w:id="1"><w:p><w:r><w:t>Comment text</w:t></w:r></w:p></w:comment></comments>`,
		"word/footnotes.xml":           `<?xml version="1.0"?><footnotes xmlns:w="urn:test"><w:footnote w:type="separator" w:id="-1"><w:p/></w:footnote><w:footnote w:id="1"><w:p><w:r><w:t>Footnote text</w:t></w:r></w:p></w:footnote></footnotes>`,
	})
}

func TestStylesHeadingLevels(t *testing.T) {
	p := testPackage(t)
	s := ReadStyles(p, "word/document.xml")
	cases := map[string]int{"T1": 0, "T2": 1, "H9": 8, "Body": -1, "Missing": -1}
	for id, want := range cases {
		if got := s.OutlineLevel(id); got != want {
			t.Errorf("OutlineLevel(%q) = %d, want %d", id, got, want)
		}
	}
	// styleId fallback: styles.xml has no "Heading3" style, so test the matching function directly.
	if got := styleIDHeadingLevel("Heading3"); got != 2 {
		t.Errorf("styleIDHeadingLevel(Heading3) = %d", got)
	}
	if got := builtinHeadingLevel("  HEADING 2 "); got != 1 {
		t.Errorf("builtinHeadingLevel case and whitespace = %d", got)
	}
	if got := builtinHeadingLevel("heading 12"); got != -1 {
		t.Errorf("multi-digit heading number should be rejected = %d", got)
	}
}

func TestReadDocumentBlocks(t *testing.T) {
	p := testPackage(t)
	dx, styles, err := Read(nil, p)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(dx.Blocks) != 7 {
		t.Fatalf("block count = %d, want 7 (including sdt descent paragraph)", len(dx.Blocks))
	}
	b0 := dx.Blocks[0].Para
	if styles.OutlineLevel(b0.StyleID) != 0 || b0.Text != "Document Title" {
		t.Errorf("heading paragraph mismatch: %+v", b0)
	}
	// Text cleaning: tab is preserved.
	if got := dx.Blocks[1].Para.Text; got != "Body text with end\tTab" {
		t.Errorf("body text = %q", got)
	}
	// List items: consecutive numPr.
	l1, l2 := dx.Blocks[2].Para, dx.Blocks[3].Para
	if !l1.IsListItem() || l1.NumID != 7 || l1.Level != 1 {
		t.Errorf("List A mismatch: %+v", l1)
	}
	if !l2.IsListItem() || l2.Level != 0 {
		t.Errorf("List B mismatch: %+v", l2)
	}
	// Image references resolved via relationships.
	if got := dx.Blocks[4].Para.Images; len(got) != 1 || got[0] != "word/media/image1.png" {
		t.Errorf("image references = %v", got)
	}
	// Table: horizontal span and vertical merge flags.
	tb := dx.Blocks[5].Table
	if tb.Rows[0].Cells[0].Span != 2 || tb.Rows[0].Cells[1].VMerge != "restart" {
		t.Errorf("table merge flags mismatch: %+v", tb.Rows[0].Cells)
	}
	if tb.Rows[1].Cells[1].VMerge != "continue" {
		t.Errorf("continuation cell default val should be continue: %+v", tb.Rows[1].Cells[1])
	}
	// sdt descent.
	if got := dx.Blocks[5]; got.Table == nil {
		t.Errorf("last block should be table")
	}
	// Header text.
	if len(dx.Headers) != 1 || dx.Headers[0] != "Header text" {
		t.Errorf("header mismatch: %v", dx.Headers)
	}
	// Comments and footnotes (separator is skipped).
	if len(dx.Comments) != 1 || dx.Comments[0] != "Comment text" {
		t.Errorf("comment mismatch: %v", dx.Comments)
	}
	if len(dx.Footnotes) != 1 || dx.Footnotes[0] != "Footnote text" {
		t.Errorf("footnote mismatch: %v", dx.Footnotes)
	}
}

func TestReadDocumentRevisions(t *testing.T) {
	dx, _, err := Read(nil, buildDocx(t, map[string]string{
		"_rels/.rels":       relsXML,
		"word/document.xml": revisionXML,
	}))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	var texts []string
	for _, b := range dx.Blocks {
		if b.Para != nil {
			texts = append(texts, b.Para.Text)
		}
	}
	want := []string{
		"Inserted Moved here", // del/moveFrom dropped, ins/moveTo descended
		"Kept paragraph",
		"", // text-box host paragraph has no text
		"", // whole paragraph deleted inside box leaves only an empty paragraph (skipped by projection layer)
		"Kept in box",
	}
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Errorf("revision paragraphs = %q, want %q", texts, want)
	}
	// Table: deleted rows dropped; gridBefore row has 2 leading columns; cellDel cells dropped.
	var tbl *Table
	for _, b := range dx.Blocks {
		if b.Table != nil {
			tbl = b.Table
		}
	}
	if tbl == nil {
		t.Fatal("table missing")
	}
	if len(tbl.Rows) != 2 {
		t.Fatalf("table rows = %d, want 2 (deleted rows dropped)", len(tbl.Rows))
	}
	if tbl.Rows[0].GridBefore != 2 || len(tbl.Rows[0].Cells) != 1 || tbl.Rows[0].Cells[0].Text != "Indented cell" {
		t.Errorf("gridBefore row mismatch: %+v", tbl.Rows[0])
	}
	if len(tbl.Rows[1].Cells) != 1 || tbl.Rows[1].Cells[0].Text != "Kept in cell" {
		t.Errorf("cellDel cell should be dropped: %+v", tbl.Rows[1].Cells)
	}
}

// Paragraphs in a text box (w:txbxContent) are separate text blocks and are
// not merged into the host paragraph (merging would glue their text together,
// POI shapes-with-text.docx); Choice and Fallback of mc:AlternateContent are
// two carriers of the same text box, only one is collected; a text box with
// only w:drawing and no Fallback must also be collected; in-cell text boxes
// merge into the cell text.
func TestTextBoxParagraphs(t *testing.T) {
	const body = `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
<w:p><w:r><w:t>Host paragraph</w:t></w:r><w:r><mc:AlternateContent><mc:Choice Requires="wps"><w:drawing><wps:txbx><w:txbxContent>
<w:p><w:r><w:t>Text box 1</w:t></w:r></w:p><w:p><w:r><w:t>Text box 2</w:t></w:r></w:p>
</w:txbxContent></wps:txbx></w:drawing></mc:Choice><mc:Fallback><w:pict><v:textbox><w:txbxContent>
<w:p><w:r><w:t>Text box 1</w:t></w:r></w:p><w:p><w:r><w:t>Text box 2</w:t></w:r></w:p>
</w:txbxContent></v:textbox></w:pict></mc:Fallback></mc:AlternateContent></w:r></w:p>
<w:p><w:r><w:drawing><wps:txbx><w:txbxContent><w:p><w:r><w:t>Drawing-only text box</w:t></w:r></w:p></w:txbxContent></wps:txbx></w:drawing></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>In cell</w:t></w:r><w:pict><v:textbox><w:txbxContent><w:p><w:r><w:t>Cell text box</w:t></w:r></w:p></w:txbxContent></v:textbox></pict></w:r></w:p></w:tc></w:tr></w:tbl>
</w:body></w:document>`
	dx, _, err := Read(nil, buildDocx(t, map[string]string{
		"_rels/.rels":       relsXML,
		"word/document.xml": body,
	}))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	var texts []string
	var cell string
	for _, b := range dx.Blocks {
		switch {
		case b.Para != nil:
			texts = append(texts, b.Para.Text)
		case b.Table != nil:
			cell = b.Table.Rows[0].Cells[0].Text
		}
	}
	// The third host paragraph has no text of its own and is an empty block (like an image-only paragraph, skipped by the backend).
	want := []string{"Host paragraph", "Text box 1", "Text box 2", "", "Drawing-only text box"}
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Errorf("paragraph blocks = %q, want %q", texts, want)
	}
	if cell != "In cell\nCell text box" {
		t.Errorf("cell text box = %q, want host paragraph and text box paragraphs newline-separated", cell)
	}
}
