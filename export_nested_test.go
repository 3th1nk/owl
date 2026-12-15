package owl

// 嵌套表格（真嵌套语义）全链路测试：DOCX 读侧格内 w:tbl 拆出为
// Cell.NestedTables（格 Text 不再含嵌套文本）、HTML/EPUB 导出真嵌套、
// md/text 平铺兼容、content_list table_body 嵌套、DOCX 导出往返。

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// buildNestedTableDOCX 构造含真嵌套表的 DOCX：外层 2×2 表，格 (1,0)
// 内嵌 2×1 子表（Word 原生形态）。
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

// TestNestedTableRead 嵌套表拆出：宿主格 NestedTables 持子表（2 行
// 1 行），宿主格 Text 不含嵌套内容。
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
			t.Errorf("外层网格 %dx%d，期望 2x2", td.Rows, td.Cols)
			return true
		}
		host := td.Cells[1][0]
		if host.Text != "host cell" {
			t.Errorf("宿主格文本含嵌套内容泄漏: %q", host.Text)
		}
		if len(host.NestedTables) != 1 {
			t.Fatalf("宿主格嵌套表 %d 个，期望 1", len(host.NestedTables))
		}
		nt := host.NestedTables[0]
		if nt.Rows != 1 || nt.Cols != 2 {
			t.Errorf("嵌套网格 %dx%d，期望 1x2", nt.Rows, nt.Cols)
		} else {
			if nt.Cells[0][0].Text != "inner-1" || nt.Cells[0][1].Text != "inner-2" {
				t.Errorf("嵌套格文本不符: %q/%q", nt.Cells[0][0].Text, nt.Cells[0][1].Text)
			}
		}
		if td.Cells[1][1].Text != "outer-C" {
			t.Errorf("vMerge 同行格文本不符: %q", td.Cells[1][1].Text)
		}
		return true
	})
	if sawNested != 1 {
		t.Fatalf("外层表 %d 个，期望 1", sawNested)
	}
}

// TestNestedTableExports 四后端嵌套形态：HTML/EPUB 真 <table> 嵌套、
// md/text 平铺兼容（内容不丢失）。
func TestNestedTableExports(t *testing.T) {
	doc, err := Parse(t.Context(), NewSource("nested.docx", bytes.NewReader(buildNestedTableDOCX(t))))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	// HTML：真嵌套 <td>…<table>。
	html := HTML(doc)
	if !strings.Contains(html, "<td>host cell\n<table>") && !strings.Contains(html, "<td>host cell<table>") {
		t.Errorf("HTML 缺少格内嵌套表:\n%s", html)
	}
	if !strings.Contains(html, "inner-1") || !strings.Contains(html, "inner-2") {
		t.Errorf("HTML 嵌套内容丢失")
	}

	// EPUB 同通道。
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
		t.Errorf("EPUB 嵌套表丢失")
	}

	// md：平铺兼容——嵌套内容不丢失（<br/> 连接）。
	md := Markdown(doc)
	if !strings.Contains(md, "inner-1") || !strings.Contains(md, "inner-2") {
		t.Errorf("md 嵌套内容丢失:\n%s", md)
	}

	// text：平铺兼容。
	txt := Text(doc)
	if !strings.Contains(txt, "inner-1") || !strings.Contains(txt, "inner-2") {
		t.Errorf("text 嵌套内容丢失:\n%s", txt)
	}

	// content_list：table_body 经 tableHTML 嵌套。
	data, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	if !strings.Contains(string(data), "inner-1") {
		t.Errorf("content_list 嵌套内容丢失")
	}

	// PDF 导出：表格降级文本平铺含嵌套。
	var pdfBuf bytes.Buffer
	if err := PDF(doc, &pdfBuf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(pdfBuf.Bytes())))
	if err != nil {
		t.Fatalf("PDF 往返解析: %v", err)
	}
	if !strings.Contains(Text(back), "inner-1") {
		t.Errorf("PDF 导出嵌套内容丢失:\n%s", Text(back))
	}
}

// TestNestedTableDOCXRoundTrip DOCX 导出往返：真嵌套 w:tbl 回读后
// 嵌套结构保持。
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
		t.Fatalf("往返解析: %v", err)
	}
	Walk(back, func(n *Node) bool {
		if n.Type == LabelTable && n.Table != nil && n.Table.Rows == 2 {
			host := n.Table.Cells[1][0]
			if len(host.NestedTables) != 1 {
				t.Fatalf("DOCX 往返嵌套表 %d 个，期望 1", len(host.NestedTables))
			}
			nt := host.NestedTables[0]
			if nt.Cells[0][0].Text != "inner-1" || nt.Cells[0][1].Text != "inner-2" {
				t.Errorf("DOCX 往返嵌套文本不符: %q/%q", nt.Cells[0][0].Text, nt.Cells[0][1].Text)
			}
			// 嵌套表后的空 w:p 是 Word 结构要求（格不能以表收尾），
			// 读侧以 \n 分段产生的尾空段为结构噪声。
			if strings.TrimRight(host.Text, "\n") != "host cell" {
				t.Errorf("DOCX 往返宿主格文本不符: %q", host.Text)
			}
		}
		return true
	})
}
