package owl

// End-to-end nested table (true nesting semantics) tests: DOCX read side
// extracts in-cell w:tbl into Cell.NestedTables (cell Text no longer
// includes nested content), HTML/EPUB export true nesting, md/text flatten
// compatibility, content_list table_body nesting, DOCX export round-trip.

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// buildNestedTableDOCX builds a DOCX with a true nested table: outer 2x2
// table, cell (1,0) embeds a 2x1 child table (native Word shape).
func buildNestedTableDOCX(t *testing.T) []byte {
	t.Helper()
	files := map[string]string{
		"[Content_Types].xml": `<?xml version="1.0" encoding="utf-8" standalone="yes"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"_rels/.rels": `<?xml version="1.0" encoding="utf-8" standalone="yes"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"word/document.xml": `<?xml version="1.0" encoding="utf-8" standalone="yes"?>
<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body>
<w:p><w:pPr><w:pStyle w:val="Heading1"/></w:pPr><w:r><w:t>Nested Doc</w:t></w:r></w:p>
<w:tbl><w:tblPr/><w:tblGrid><w:gridCol/><w:gridCol/></w:tblGrid>
<w:tr><w:tc><w:p><w:r><w:t>outer-A</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>outer-B</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc>
<w:p><w:r><w:t>host cell</w:t></w:r></w:p>
<w:tbl><w:tblPr/><w:tblGrid><w:gridCol/><w:gridCol/></w:tblGrid>
<w:tr><w:tc><w:p><w:r><w:t>inner-1</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>inner-2</w:t></w:r></w:p></w:tc></w:tr>
</w:tbl>
</w:tc><w:tc><w:p><w:r><w:t>outer-C</w:t></w:r></w:p></w:tc></w:tr>
</w:tbl>
</w:body></w:document.xml>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		fh := &zip.FileHeader{Name: name, Method: zip.Deflate}
		fw, err := zw.CreateHeader(fh)
		if err != nil {
			t.Fatalf("zip: %v", err)
		}
		if _, err := fw.Write([]byte(data)); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// TestNestedTableRead: nested table extraction -- the host cell's
// NestedTables holds the child table (2 rows, 1 row), and host cell Text
// excludes nested content.
func TestNestedTableRead(t *testing.T) {
	doc, err := Parse(t.Context(), NewSource("nested.docx", bytes.NewReader(buildNestedTableDOCX(t))))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var sawNested int
	Walk(doc, func(n *Node) bool {
		if n.Type != LabelTable || n.Table == nil {
			return true
		}
		sawNested++
		td := n.Table
		if td.Rows != 2 || td.Cols != 2 {
			t.Errorf("outer grid %dx%d, want 2x2", td.Rows, td.Cols)
			return true
		}
		host := td.Cells[1][0]
		if host.Text != "host cell" {
			t.Errorf("host cell text leaks nested content: %q", host.Text)
		}
		if len(host.NestedTables) != 1 {
			t.Fatalf("host cell nested tables = %d, want 1", len(host.NestedTables))
		}
		nt := host.NestedTables[0]
		if nt.Rows != 1 || nt.Cols != 2 {
			t.Errorf("nested grid %dx%d, want 1x2", nt.Rows, nt.Cols)
		} else {
			if nt.Cells[0][0].Text != "inner-1" || nt.Cells[0][1].Text != "inner-2" {
				t.Errorf("nested cell text mismatch: %q/%q", nt.Cells[0][0].Text, nt.Cells[0][1].Text)
			}
		}
		if td.Cells[1][1].Text != "outer-C" {
			t.Errorf("vMerge same-row cell text mismatch: %q", td.Cells[1][1].Text)
		}
		return true
	})
	if sawNested != 1 {
		t.Fatalf("outer tables = %d, want 1", sawNested)
	}
}

// TestNestedTableExports: nested shapes across backends -- HTML/EPUB true
// <table> nesting, md/text flatten compatibility (no content loss).
func TestNestedTableExports(t *testing.T) {
	doc, err := Parse(t.Context(), NewSource("nested.docx", bytes.NewReader(buildNestedTableDOCX(t))))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	// HTML: true nesting <td>...<table>.
	html := HTML(doc)
	if !strings.Contains(html, "<td>host cell\n<table>") && !strings.Contains(html, "<td>host cell<table>") {
		t.Errorf("HTML missing nested table in cell:\n%s", html)
	}
	if !strings.Contains(html, "inner-1") || !strings.Contains(html, "inner-2") {
		t.Errorf("HTML lost nested content")
	}

	// EPUB same channel.
	var epubBuf bytes.Buffer
	if err := EPUB(doc, &epubBuf); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(epubBuf.Bytes()), int64(epubBuf.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	content := string(mustZipFile(zr, "OEBPS/content.xhtml"))
	if !strings.Contains(content, "<table>") || !strings.Contains(content, "inner-1") {
		t.Errorf("EPUB lost nested table")
	}

	// md: flatten compatibility -- nested content not lost (joined with <br/>).
	md := Markdown(doc)
	if !strings.Contains(md, "inner-1") || !strings.Contains(md, "inner-2") {
		t.Errorf("md lost nested content:\n%s", md)
	}

	// text: flatten compatibility.
	txt := Text(doc)
	if !strings.Contains(txt, "inner-1") || !strings.Contains(txt, "inner-2") {
		t.Errorf("text lost nested content:\n%s", txt)
	}

	// content_list: table_body nests through tableHTML.
	data, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	if !strings.Contains(string(data), "inner-1") {
		t.Errorf("content_list lost nested content")
	}

	// PDF export: table degrades to flattened text that includes nested content.
	var pdfBuf bytes.Buffer
	if err := PDF(doc, &pdfBuf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(pdfBuf.Bytes())))
	if err != nil {
		t.Fatalf("PDF readback parse: %v", err)
	}
	if !strings.Contains(Text(back), "inner-1") {
		t.Errorf("PDF export lost nested content:\n%s", Text(back))
	}
}

// TestNestedTableDOCXRoundTrip: DOCX export round-trip -- nested structure
// is preserved after reading back true nested w:tbl.
func TestNestedTableDOCXRoundTrip(t *testing.T) {
	doc, err := Parse(t.Context(), NewSource("nested.docx", bytes.NewReader(buildNestedTableDOCX(t))))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var buf bytes.Buffer
	if err := DOCX(doc, &buf); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("out.docx", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("readback parse: %v", err)
	}
	Walk(back, func(n *Node) bool {
		if n.Type == LabelTable && n.Table != nil && n.Table.Rows == 2 {
			host := n.Table.Cells[1][0]
			if len(host.NestedTables) != 1 {
				t.Fatalf("DOCX round-trip nested tables = %d, want 1", len(host.NestedTables))
			}
			nt := host.NestedTables[0]
			if nt.Cells[0][0].Text != "inner-1" || nt.Cells[0][1].Text != "inner-2" {
				t.Errorf("DOCX round-trip nested text mismatch: %q/%q", nt.Cells[0][0].Text, nt.Cells[0][1].Text)
			}
			// The empty w:p after a nested table is a Word structural
			// requirement (a cell cannot end with a table); the trailing empty
			// paragraph produced by \n splitting on the read side is structural noise.
			if strings.TrimRight(host.Text, "\n") != "host cell" {
				t.Errorf("DOCX round-trip host cell text mismatch: %q", host.Text)
			}
		}
		return true
	})
}
