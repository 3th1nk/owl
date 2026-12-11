package owl

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// buildTestDocx 构造端到端测试用的 DOCX 字节流。
func buildTestDocx(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
<w:p><w:pPr><w:pStyle w:val="H1"/></w:pPr><w:r><w:t>使用手册</w:t></w:r></w:p>
<w:p><w:r><w:t>本手册介绍安装与使用。</w:t></w:r></w:p>
<w:p><w:pPr><w:pStyle w:val="H2"/></w:pPr><w:r><w:t>安装步骤</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>下载安装包</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>执行安装</w:t></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>键</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>值</w:t></w:r></w:p></w:tc></w:tr><w:tr><w:tc><w:p><w:r><w:t>os</w:t></w:r></w:p></w:tc><w:tc><w:p><w:r><w:t>linux</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
<w:sectPr><w:footerReference w:type="default" r:id="rF1"/></w:sectPr>
</w:body></w:document>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rF1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footer" Target="footer1.xml"/></Relationships>`,
		"word/styles.xml":              `<?xml version="1.0"?><w:styles xmlns:w="urn:test"><w:style w:type="paragraph" w:styleId="H1"><w:name w:val="heading 1"/></w:style><w:style w:type="paragraph" w:styleId="H2"><w:name w:val="heading 2"/></w:style></w:styles>`,
		"word/footer1.xml":             `<?xml version="1.0"?><w:ftr xmlns:w="urn:test"><w:p><w:r><w:t>第 1 页</w:t></w:r></w:p></w:ftr>`,
	}
	return buildZipGeneric(t, entries)
}

// buildZipGeneric 通用 zip 构造（docx/pptx 测试共用）。
func buildZipGeneric(t *testing.T, entries map[string]string) []byte {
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
	return buf.Bytes()
}

func TestParseDOCXProjection(t *testing.T) {
	doc := parseSourceBytes(t, "手册.docx", buildTestDocx(t))
	if doc.Format != FormatDOCX {
		t.Fatalf("format = %q, 期望 docx", doc.Format)
	}

	// 标题层级：H1 → title，H2 → section_header。
	var title, section, footer *Node
	listItems, tableFound := 0, false
	Walk(doc, func(n *Node) bool {
		switch n.Type {
		case LabelTitle:
			if title == nil {
				title = n
			}
		case LabelSectionHeader:
			if section == nil {
				section = n
			}
		case LabelListItem:
			listItems++
		case LabelTable:
			tableFound = true
		case LabelText:
			if n.Layer == LayerFurniture {
				footer = n
			}
		}
		return true
	})
	if title == nil || title.Text != "使用手册" || title.Level != 1 {
		t.Errorf("文档标题不符: %+v", title)
	}
	if section == nil || section.Text != "安装步骤" || section.Level != 2 {
		t.Errorf("章节标题不符: %+v", section)
	}
	if listItems != 2 {
		t.Errorf("列表项数 = %d, 期望 2", listItems)
	}
	if !tableFound {
		t.Error("表格缺失")
	}
	if footer == nil || footer.Text != "第 1 页" {
		t.Errorf("页脚家具层不符: %+v", footer)
	}
	_ = doc

	// 导出：家具层不进 Markdown 投影。
	md := Markdown(doc)
	if !strings.Contains(md, "# 使用手册") || !strings.Contains(md, "## 安装步骤") {
		t.Errorf("Markdown 导出缺少标题:\n%s", md)
	}
	if strings.Contains(md, "第 1 页") {
		t.Error("页脚不应进入 Markdown 投影")
	}
}

func TestDOCXJSONRoundTrip(t *testing.T) {
	doc := parseSourceBytes(t, "手册.docx", buildTestDocx(t))
	data, err := MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	got, err := UnmarshalJSON(data)
	if err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if len(got.Nodes) != len(doc.Nodes) {
		t.Errorf("往返节点数不一致: %d vs %d", len(got.Nodes), len(doc.Nodes))
	}
}
