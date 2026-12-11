package owl

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// buildTestXlsx 构造端到端测试用的 XLSX 字节流。
func buildTestXlsx(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml": `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheets>
<sheet name="表一" sheetId="1" r:id="rS1" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"/>
<sheet name="隐藏表" sheetId="2" r:id="rS2" state="hidden" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"/>
</sheets></workbook>`,
		"xl/sharedStrings.xml": `<?xml version="1.0"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>名称</t></si><si><t>数量</t></si><si><t>苹果</t></si></sst>`,
		"xl/styles.xml":        `<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cellStyleXfs><xf numFmtId="0"/></cellStyleXfs><cellXfs><xf numFmtId="0"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="urn:r"><sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
<row r="2"><c r="A2" t="s"><v>2</v></c><c r="B2"><v>12</v></c><c r="C2"><f>B2*2</f><v>24</v></c></row>
<row r="3"><c r="A3" t="s"><v>2</v></c><c r="B3"><v>8</v></c></row>
</sheetData><mergeCells><mergeCell ref="A2:C2"/></mergeCells><hyperlinks><hyperlink ref="B1" r:id="rL1"/></hyperlinks></worksheet>`,
		"xl/worksheets/_rels/sheet1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rL1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com" TargetMode="External"/><Relationship Id="rCm1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments" Target="../comments1.xml"/></Relationships>`,
		"xl/comments1.xml":                    `<?xml version="1.0"?><comments xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><authors><author>测试者</author></authors><commentList><comment ref="A1" authorId="0"><text><r><t>注意这个单元格</t></r></text></comment></commentList></comments>`,
		"xl/_rels/workbook.xml.rels":          `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rS2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/><Relationship Id="rCm" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments" Target="comments1.xml"/></Relationships>`,
		"xl/worksheets/sheet2.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row r="1"><c r="A1" t="inlineStr"><is><t>备注内容</t></is></c></row>
</sheetData></worksheet>`,
	}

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

func TestParseXLSXSheets(t *testing.T) {
	doc := parseSourceBytes(t, "销售.xlsx", buildTestXlsx(t))
	if doc.Format != FormatXLSX {
		t.Fatalf("format = %q, 期望 xlsx", doc.Format)
	}

	root := doc.Node(doc.Root)
	if len(root.Children) != 2 {
		t.Fatalf("sheet 数 = %d, 期望 2", len(root.Children))
	}
	g1 := doc.Node(root.Children[0])
	if g1.Type != LabelGroup || g1.Group.Kind != GroupSheet || g1.Group.Label != "表一" {
		t.Errorf("sheet 容器不符: %+v", g1.Group)
	}
	g2 := doc.Node(root.Children[1])
	if g2.Attrs["xlsx.state"] != "hidden" {
		t.Errorf("隐藏表未标注: %+v", g2.Attrs)
	}

	// 表一：数据、合并与表头。
	var table *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && doc.Node(n.Parent).Group.Label == "表一" {
			table = n.Table
			return false
		}
		return true
	})
	if table == nil {
		t.Fatal("未找到表一的表格")
	}
	if table.Rows != 3 {
		t.Errorf("行数 = %d, 期望 3", table.Rows)
	}
	if table.Cols != 3 {
		t.Errorf("列数 = %d, 期望 3", table.Cols)
	}
	if table.Cells[0][0].Text != "名称" || !table.Cells[0][0].Header {
		t.Errorf("表头不符: %+v", table.Cells[0])
	}
	// 合并 A2:C2：A2 持有值与跨度，B2/C2 置空。
	if table.Cells[1][0].Text != "苹果" || table.Cells[1][0].ColSpan != 3 {
		t.Errorf("合并左上格不符: %+v", table.Cells[1][0])
	}
	if table.Cells[1][1].Text != "" || table.Cells[1][2].Text != "" {
		t.Errorf("合并覆盖格应为空: %+v", table.Cells[1])
	}
	if table.Cells[1][0].Header {
		t.Error("数据行不应为表头")
	}
	// 公式缓存值在 C2？——C2 已被合并 A2:C2 覆盖置空，公式信息随覆盖丢弃；
	// 合并区域内左上格优先，属预期行为。
	if table.Cells[2][1].Text != "8" {
		t.Errorf("数据行不符: %+v", table.Cells[2])
	}
}

func TestParseXLSXHyperlinkAndComments(t *testing.T) {
	doc := parseSourceBytes(t, "销售.xlsx", buildTestXlsx(t))
	// 超链接：B1 的链接（合并 A2:C2 不影响 B1）。
	var linkCell *Cell
	var notes int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && doc.Node(n.Parent).Group.Label == "表一" {
			for _, row := range n.Table.Cells {
				for _, c := range row {
					if c.Attrs != nil && c.Attrs["xlsx.link"] == "https://example.com" {
						linkCell = &c
					}
				}
			}
		}
		if n.Layer == LayerNotes && n.Attrs["xlsx.part"] == "comment" {
			notes++
		}
		return true
	})
	if linkCell == nil {
		t.Error("超链接未记录到单元格 Attrs")
	}
	if notes != 1 {
		t.Errorf("批注数 = %d, 期望 1", notes)
	}
}

func TestParseXLSXTextExport(t *testing.T) {
	doc := parseSourceBytes(t, "销售.xlsx", buildTestXlsx(t))
	out := Text(doc)
	for _, want := range []string{"名称", "数量", "苹果", "备注内容"} {
		if !strings.Contains(out, want) {
			t.Errorf("纯文本导出缺少 %q:\n%s", want, out)
		}
	}
}

func TestXLSXJSONRoundTrip(t *testing.T) {
	doc := parseSourceBytes(t, "销售.xlsx", buildTestXlsx(t))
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
