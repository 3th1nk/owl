package owl

import (
	"strings"
	"testing"
)

// buildTestPptx 构造端到端测试用的 PPTX 字节流。
func buildTestPptx(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/><p:sldId id="257" r:id="rS2"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/><Relationship Id="rS2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide2.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a" xmlns:r="urn:r"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="标题"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>项目评审</a:t></a:r></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr><p:txBody>
<a:p><a:pPr><a:buChar/></a:pPr><a:r><a:t>进展摘要</a:t></a:r></a:p>
<a:p><a:r><a:t>本页无列表的说明。</a:t></a:r></a:p>
</p:txBody></p:sp>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rN" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notes1.xml"/></Relationships>`,
		"ppt/slides/slide2.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a" xmlns:r="urn:r"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:cNvPr name="标题2"/><p:nvPr><p:ph type="ctrTitle"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>第二页标题</a:t></a:r></a:p></p:txBody></p:sp>
<p:graphicFrame><a:graphic><a:graphicData><a:tbl>
<a:tr><a:tc><a:txBody><a:p><a:r><a:t>指标</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:t>数值</a:t></a:r></a:p></a:txBody></a:tc></a:tr>
<a:tr><a:tc><a:txBody><a:p><a:r><a:t>覆盖率</a:t></a:r></a:p></a:txBody></a:tc><a:tc><a:txBody><a:p><a:r><a:t>82%</a:t></a:r></a:p></a:txBody></a:tc></a:tr>
</a:tbl></a:graphicData></a:graphic></p:graphicFrame>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide2.xml.rels":      `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rN" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/notesSlide" Target="../notesSlides/notes1.xml"/></Relationships>`,
		"ppt/notesSlides/_rels/notes1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>`,
		"ppt/notesSlides/notes1.xml": `<?xml version="1.0"?><p:notes xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="sldImg"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:t>缩略图</a:t></a:p></p:txBody></p:sp>
<p:sp><p:nvSpPr><p:nvPr><p:ph type="body"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:t>口头补充细节</a:t></a:p></p:txBody></p:sp>
</p:spTree></p:cSld></p:notes>`,
	}
	return buildZipGeneric(t, entries)
}

func TestParsePPTXProjection(t *testing.T) {
	doc := parseSourceBytes(t, "汇报.pptx", buildTestPptx(t))
	if doc.Format != FormatPPTX {
		t.Fatalf("format = %q, 期望 pptx", doc.Format)
	}

	root := doc.Node(doc.Root)
	if len(root.Children) != 2 {
		t.Fatalf("页数 = %d, 期望 2", len(root.Children))
	}
	slide1 := doc.Node(root.Children[0])
	if slide1.Type != LabelGroup || slide1.Group.Kind != GroupSlide {
		t.Errorf("页容器不符: %+v", slide1.Group)
	}

	// 页一：标题 + 列表项 + 正文；备注层。
	var title, notes *Node
	listItems := 0
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle && title == nil:
			title = n
		case n.Type == LabelListItem:
			listItems++
		case n.Layer == LayerNotes && notes == nil:
			notes = n
		}
		return true
	})
	if title == nil || title.Text != "项目评审" || title.Level != 1 {
		t.Errorf("标题不符: %+v", title)
	}
	if listItems != 1 {
		t.Errorf("列表项数 = %d, 期望 1", listItems)
	}
	if notes == nil || notes.Text != "口头补充细节" {
		t.Errorf("备注不符: %+v", notes)
	}

	// 页二：ctrTitle 也是标题；表格投影。
	var slide2Table *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && doc.Node(n.Parent).Group.Label == "slide-2" {
			slide2Table = n.Table
			return false
		}
		return true
	})
	if slide2Table == nil {
		t.Fatal("页二表格缺失")
	}
	if slide2Table.Cells[0][0].Text != "指标" || slide2Table.Cells[1][1].Text != "82%" {
		t.Errorf("表格内容不符: %+v", slide2Table.Cells)
	}

	// 导出核对。
	md := Markdown(doc)
	if !strings.Contains(md, "# 项目评审") || !strings.Contains(md, "# 第二页标题") {
		t.Errorf("Markdown 导出缺标题:\n%s", md)
	}
	if !strings.Contains(md, "| 指标 | 数值 |") {
		t.Errorf("Markdown 导出缺表格:\n%s", md)
	}
}

func TestPPTXJSONRoundTrip(t *testing.T) {
	doc := parseSourceBytes(t, "汇报.pptx", buildTestPptx(t))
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
