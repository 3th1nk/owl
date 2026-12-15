package owl

import (
	"bytes"
	"context"
	"io"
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
	if !strings.Contains(md, "<td>指标</td>") || !strings.Contains(md, "<td>数值</td>") {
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

// buildGroupPptx 构造含 grpSp 分组（嵌套）与图片的 PPTX。
func buildGroupPptx(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Default Extension="png" ContentType="image/png"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/media/img1.png":              "\x89PNG-fake-bytes",
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a" xmlns:r="urn:r"><p:cSld><p:spTree>
<p:grpSp><p:nvGrpSpPr><p:cNvPr name="组一"/></p:nvGrpSpPr>
<p:sp><p:nvSpPr><p:cNvPr name="组内文本"/><p:nvPr/></p:nvSpPr><p:txBody><a:p><a:r><a:t>分组文本</a:t></a:r></a:p></p:txBody></p:sp>
<p:grpSp><p:nvGrpSpPr><p:cNvPr name="嵌套组"/></p:nvGrpSpPr>
<p:pic><p:nvPicPr><p:cNvPr name="组内图"/></p:nvPicPr><p:blipFill><a:blip r:embed="rI"/></p:blipFill></p:pic>
</p:grpSp>
</p:grpSp>
<p:pic><p:nvPicPr><p:cNvPr name="顶层图"/></p:nvPicPr><p:blipFill><a:blip r:embed="rI"/></p:blipFill></p:pic>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rI" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="../media/img1.png"/></Relationships>`,
	}
	return buildZipGeneric(t, entries)
}

// memStore 为 ResourceStore 的内存实现，记录写入内容。
type memStore struct {
	ctx     context.Context
	written map[string][]byte
}

func newMemStore() *memStore {
	return &memStore{ctx: context.Background(), written: map[string][]byte{}}
}

func (s *memStore) Put(_ context.Context, name string, r ReadSeeker) (string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	s.written[name] = data
	return "stored/" + name, nil
}

func TestPPTXResourceStoreAndGroup(t *testing.T) {
	data := buildGroupPptx(t)
	store := newMemStore()
	doc, err := Parse(context.Background(), NewSource("组.pptx", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	// grpSp 递归：组内文本、嵌套组内图、顶层图全部拍平。
	var texts, pics int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		if n.Text == "分组文本" {
			texts++
		}
		return true
	})
	if texts != 1 {
		t.Errorf("分组内文本节点 = %d, 期望 1", texts)
	}
	if pics != 2 {
		t.Errorf("图片节点 = %d, 期望 2（嵌套组内 + 顶层）", pics)
	}

	// ResourceStore：图片二进制写入并回填 Ref 与元数据。
	if len(store.written) != 1 {
		t.Fatalf("store 写入数 = %d, 期望 1", len(store.written))
	}
	b, ok := store.written["img1.png"]
	if !ok || string(b) != "\x89PNG-fake-bytes" {
		t.Errorf("store 内容不符: %v", store.written)
	}
	if len(doc.Media) != 1 {
		t.Fatalf("Media 数 = %d, 期望 1", len(doc.Media))
	}
	m := doc.Media[0]
	if m.Ref != "stored/img1.png" {
		t.Errorf("Ref = %q, 期望 stored/img1.png", m.Ref)
	}
	if m.MIMEType != "image/png" || m.Size != int64(len("\x89PNG-fake-bytes")) {
		t.Errorf("元数据不符: %+v", m)
	}
	if m.SHA256 == "" {
		t.Errorf("SHA256 未回填")
	}

	// 未提供 store 时保持包内路径。
	doc2, err := Parse(context.Background(), NewSource("组.pptx", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse 无 store: %v", err)
	}
	if doc2.Media[0].Ref != "ppt/media/img1.png" {
		t.Errorf("无 store Ref = %q, 期望包内路径", doc2.Media[0].Ref)
	}
}

func TestPPTXChartAndSmartArtEndToEnd(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":                     `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`,
		"[Content_Types].xml":             `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"ppt/presentation.xml":            `<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/></p:sldIdLst></p:presentation>`,
		"ppt/_rels/presentation.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`,
		"ppt/slides/slide1.xml": `<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a" xmlns:c="urn:c" xmlns:dgm="urn:dgm" xmlns:r="urn:r"><p:cSld><p:spTree>
<p:graphicFrame><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/chart"><c:chart r:id="rC1"/></a:graphicData></a:graphic></p:graphicFrame>
<p:graphicFrame><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/diagram"><dgm:relIds r:dm="rD1"/></a:graphicData></a:graphic></p:graphicFrame>
</p:spTree></p:cSld></p:sld>`,
		"ppt/slides/_rels/slide1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rC1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/chart" Target="../charts/chart1.xml"/>
<Relationship Id="rD1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/diagramData" Target="../diagrams/data1.xml"/>
</Relationships>`,
		"ppt/charts/chart1.xml": `<?xml version="1.0"?><c:chartSpace xmlns:c="urn:c" xmlns:a="urn:a"><c:chart>
<c:title><c:tx><c:rich><a:p><a:r><a:t>份额分布</a:t></a:r></a:p></c:rich></c:tx></c:title>
<c:plotArea><c:pieChart><c:ser>
  <c:tx><c:v>占比</c:v></c:tx>
  <c:cat><c:strRef><c:strCache><c:pt idx="0"><c:v>A</c:v></c:pt><c:pt idx="1"><c:v>B</c:v></c:pt></c:strCache></c:strRef></c:cat>
  <c:val><c:numRef><c:numCache><c:pt idx="0"><c:v>60</c:v></c:pt><c:pt idx="1"><c:v>40</c:v></c:pt></c:numCache></c:numRef></c:val>
</c:ser></c:pieChart></c:plotArea></c:chart></c:chartSpace>`,
		"ppt/diagrams/data1.xml": `<?xml version="1.0"?><dgm:dataModel xmlns:dgm="urn:dgm" xmlns:a="urn:a"><dgm:ptLst>
  <dgm:pt modelId="d" type="doc"/>
  <dgm:pt modelId="1"><dgm:t><a:p><a:r><a:t>输入</a:t></a:r></a:p></dgm:t></dgm:pt>
  <dgm:pt modelId="2"><dgm:t><a:p><a:r><a:t>输出</a:t></a:r></a:p></dgm:t></dgm:pt>
</dgm:ptLst><dgm:cxnLst>
  <dgm:cxn srcId="d" destId="1" srcOrd="0"/>
  <dgm:cxn srcId="d" destId="2" srcOrd="1"/>
</dgm:cxnLst></dgm:dataModel>`,
	})

	doc := parseSourceBytes(t, "图表.pptx", data)
	md := Markdown(doc)
	for _, want := range []string{"份额分布", "<th></th><th>占比</th>", "<td>A</td><td>60</td>", "<td>B</td><td>40</td>", "- 输入", "- 输出"} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown 缺少 %q:\n%s", want, md)
		}
	}
	var chartTitle, chartTbl bool
	Walk(doc, func(n *Node) bool {
		if n.Attrs["pptx.part"] == "chart.title" && n.Text == "份额分布" {
			chartTitle = true
		}
		if n.Attrs["pptx.part"] == "chart" && n.Type == LabelTable {
			chartTbl = true
		}
		return true
	})
	if !chartTitle || !chartTbl {
		t.Errorf("图表溯源标记缺失: title=%v table=%v", chartTitle, chartTbl)
	}
}
