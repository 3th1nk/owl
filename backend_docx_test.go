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

// TestDOCXNumbering 编号还原端到端：多级模板标签、编号标题并入文本、
// Markdown 有序导出用真实标签而非合成计数。
func TestDOCXNumbering(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
<w:p><w:pPr><w:pStyle w:val="H1"/><w:numPr><w:numId w:val="2"/></w:numPr></w:pPr><w:r><w:t>总则</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>下载</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:ilvl w:val="1"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>校验和</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:ilvl w:val="1"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>签名</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>安装</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="3"/></w:numPr></w:pPr><w:r><w:t>要点</w:t></w:r></w:p>
</w:body></w:document>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rN" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/></Relationships>`,
		"word/numbering.xml": `<?xml version="1.0"?><w:numbering xmlns:w="urn:test">
<w:abstractNum w:abstractNumId="0">
<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl>
<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="lowerLetter"/><w:lvlText w:val="%2)"/></w:lvl>
</w:abstractNum>
<w:abstractNum w:abstractNumId="1">
<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl>
<w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1.%2."/></w:lvl>
</w:abstractNum>
<w:abstractNum w:abstractNumId="2">
<w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="bullet"/></w:lvl>
</w:abstractNum>
<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num>
<w:num w:numId="2"><w:abstractNumId w:val="1"/></w:num>
<w:num w:numId="3"><w:abstractNumId w:val="2"/></w:num>
</w:numbering>`,
		"word/styles.xml": `<?xml version="1.0"?><w:styles xmlns:w="urn:test"><w:style w:type="paragraph" w:styleId="H1"><w:name w:val="heading 1"/></w:style></w:styles>`,
	})
	doc := parseSourceBytes(t, "编号.docx", data)
	out := Text(doc)
	for _, want := range []string{
		"1. 总则", // 编号标题并入文本
		"1. 下载",
		"a) 校验和", // 深层复位后从 start 计数
		"b) 签名",
		"2. 安装",
		"要点", // 项目符号：无标签
	} {
		if !strings.Contains(out, want) {
			t.Errorf("纯文本缺少 %q:\n%s", want, out)
		}
	}
	md := Markdown(doc)
	for _, want := range []string{"# 1. 总则", "\n1. 下载\n", "\na) 校验和\n", "\nb) 签名\n", "\n2. 安装\n", "\n- 要点\n"} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown 缺少 %q:\n%s", want, md)
		}
	}
}

// TestDOCXRevisionsEndToEnd 修订接受视图：删除/移走文本、换行、图片、链接、
// 文本框及已删表格行均不进入最终输出；插入/移入保留。
func TestDOCXRevisionsEndToEnd(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":                  `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml":          `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rImg" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/del.png"/></Relationships>`,
		"word/media/del.png":           "\x89PNG",
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test" xmlns:r="urn:r"><w:body>
	<w:p><w:r><w:t>前言</w:t></w:r><w:del><w:r><w:delText>旧词</w:delText><w:br/><w:drawing><a:blip r:embed="rImg"/></w:drawing></w:r></w:del><w:ins><w:r><w:t>新词</w:t></w:r></w:ins></w:p>
	<w:p><w:moveFrom><w:r><w:t>重复来源</w:t></w:r><w:r><w:drawing><wps:txbx><w:txbxContent><w:p><w:r><w:t>移走文本框</w:t></w:r></w:p></w:txbxContent></wps:txbx></w:drawing></w:r></w:moveFrom><w:moveTo><w:r><w:t>目标位置</w:t></w:r></w:moveTo></w:p>
	<w:tbl>
	<w:tr><w:trPr><w:del/></w:trPr><w:tc><w:p><w:r><w:t>废行</w:t></w:r></w:p></w:tc></w:tr>
	<w:ins><w:tr><w:tc><w:p><w:r><w:t>新增行</w:t></w:r></w:p></w:tc></w:tr></w:ins>
	</w:tbl>
	</w:body></w:document>`,
	})
	doc := parseSourceBytes(t, "修订.docx", data)
	out := Text(doc)
	for _, want := range []string{"前言新词", "目标位置", "新增行"} {
		if !strings.Contains(out, want) {
			t.Errorf("缺少期望文本 %q:\n%s", want, out)
		}
	}
	for _, bad := range []string{"旧词", "重复来源", "移走文本框", "废行"} {
		if strings.Contains(out, bad) {
			t.Errorf("已删除/移走内容泄漏 %q:\n%s", bad, out)
		}
	}
	if len(doc.Media) != 0 {
		t.Errorf("w:del 内图片不应被收集, 实际 Media=%d", len(doc.Media))
	}
}

// TestDOCXTableGridBeforeAndVMerge 表格逻辑列对齐：前置 gridSpan 与行首
// gridBefore 存在时，vMerge 仍按逻辑列准确计算 RowSpan 并清空续格。
func TestDOCXTableGridBeforeAndVMerge(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
	<w:tbl>
	<w:tr>
	  <w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>合并头</w:t></w:r></w:p></w:tc>
	  <w:tc><w:tcPr><w:vMerge w:val="restart"/></w:tcPr><w:p><w:r><w:t>右竖</w:t></w:r></w:p></w:tc>
	</w:tr>
	<w:tr>
	  <w:trPr><w:gridBefore w:val="1"/></w:trPr>
	  <w:tc><w:p><w:r><w:t>中下</w:t></w:r></w:p></w:tc>
	  <w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p><w:r><w:t>噪声续1</w:t></w:r></w:p></w:tc>
	</w:tr>
	<w:tr>
	  <w:tc><w:p><w:r><w:t>左下</w:t></w:r></w:p></w:tc>
	  <w:tc><w:p><w:r><w:t>中底</w:t></w:r></w:p></w:tc>
	  <w:tc><w:tcPr><w:vMerge w:val="continue"/></w:tcPr><w:p><w:r><w:t>噪声续2</w:t></w:r></w:p></w:tc>
	</w:tr>
	</w:tbl>
	</w:body></w:document>`,
	})
	doc := parseSourceBytes(t, "合并.docx", data)
	var td *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			td = n.Table
			return false
		}
		return true
	})
	if td == nil || len(td.Cells) != 3 {
		t.Fatalf("表格不符: %+v", td)
	}
	// 第 0 行："合并头"(ColSpan=2)，"右竖"(RowSpan=3)
	if td.Cells[0][0].ColSpan != 2 || td.Cells[0][1].Text != "右竖" || td.Cells[0][1].RowSpan != 3 {
		t.Errorf("第 0 行合并跨度不符: %+v", td.Cells[0])
	}
	// 第 1 行：前导空位 + "中下" + 清空续格
	if len(td.Cells[1]) != 3 || td.Cells[1][0].Text != "" || td.Cells[1][1].Text != "中下" || td.Cells[1][2].Text != "" {
		t.Errorf("第 1 行不符（gridBefore 与续格）: %+v", td.Cells[1])
	}
	// 第 2 行："左下" + "中底" + 清空续格
	if len(td.Cells[2]) != 3 || td.Cells[2][0].Text != "左下" || td.Cells[2][1].Text != "中底" || td.Cells[2][2].Text != "" {
		t.Errorf("第 2 行不符: %+v", td.Cells[2])
	}
}

// TestDOCXOMMLFormulas 端到端验证 DOCX OMML 公式：块级公式投影为
// LabelFormula（Markdown 输出 $$...$$），行内公式以 $...$ 嵌入正文，
// 格内公式正确转写，修订删除中的公式跳过。
func TestDOCXOMMLFormulas(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test" xmlns:m="urn:m"><w:body>
<w:p><w:r><w:t>行内能量公式 </w:t></w:r><m:oMath><m:r><m:t>E=m</m:t></m:r><m:sSup><m:e><m:r><m:t>c</m:t></m:r></m:e><m:sup><m:r><m:t>2</m:t></m:r></m:sup></m:sSup></m:oMath><w:r><w:t> 成立。</w:t></w:r></w:p>
<w:p><m:oMathPara><m:oMath><m:f><m:num><m:r><m:t>a+b</m:t></m:r></m:num><m:den><m:r><m:t>2</m:t></m:r></m:den></m:f></m:oMath></m:oMathPara></w:p>
<w:p><w:del><m:oMath><m:r><m:t>del=1</m:t></m:r></m:oMath></w:del></w:p>
<w:tbl><w:tr><w:tc><w:p><m:oMath><m:rad><m:e><m:r><m:t>x</m:t></m:r></m:e></m:rad></m:oMath></w:p></w:tc></w:tr></w:tbl>
</w:body></w:document>`,
	})
	doc := parseSourceBytes(t, "公式.docx", data)
	var formula *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelFormula {
			formula = n
		}
		return true
	})
	if formula == nil || formula.Text != `\frac{a+b}{2}` {
		t.Fatalf("块级公式节点不符: %+v", formula)
	}
	md := Markdown(doc)
	for _, want := range []string{`行内能量公式 $E=mc^{2}$ 成立。`, `$$\frac{a+b}{2}$$`, `<td>$\sqrt{x}$</td>`} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown 缺少 %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "del=1") {
		t.Errorf("w:del 内公式不应输出:\n%s", md)
	}
}
