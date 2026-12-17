package owl

// 输入侧深度第二批测试：DOC 内联/浮动图片、RTF 嵌套表、
// ODF 图表（draw:object 子文档 → 数据表）、PPT 图片与表格。

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// TestSampleDOCImages DOC 内联（Data/PICF）与浮动（PlcfSpaMom/DggInfo）
// 图片：各产出 1 个 PNG 媒体与 picture 节点。
func TestSampleDOCImages(t *testing.T) {
	for _, tc := range []struct{ name, kind string }{
		{"sample-doc-image-inline.doc", "内联"},
		{"sample-doc-image-float.doc", "浮动"},
	} {
		data, err := os.ReadFile("testdata/doc/" + tc.name)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		store := newMemStore()
		doc, err := Parse(t.Context(), NewSource(tc.name, bytes.NewReader(data)), WithResourceStore(store))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		pics := 0
		var gotBox *Rect
		Walk(doc, func(n *Node) bool {
			if n.Type == LabelPicture {
				pics++
				if len(n.Prov) > 0 {
					gotBox = n.Prov[0].BBox
				}
			}
			return true
		})
		if pics != 1 {
			t.Errorf("%s（%s）picture 节点 = %d，期望 1", tc.name, tc.kind, pics)
		}
		if tc.kind == "浮动" {
			// SPA rca (4502,283,5701,1002) twips + 节边距（bx/by 栏首/段落顶：
			// 左 1134、上 567 twips 近似）→ pt：x=281.8, y=42.5。
			if gotBox == nil {
				t.Errorf("%s: 浮动图片缺 Prov.BBox", tc.name)
			} else {
				want := Rect{X0: 281.8, Y0: 42.5, X1: 341.75, Y1: 78.45}
				near := func(a, b float64) bool {
					d := a - b
					return d > -1e-6 && d < 1e-6
				}
				if !near(gotBox.X0, want.X0) || !near(gotBox.Y0, want.Y0) ||
					!near(gotBox.X1, want.X1) || !near(gotBox.Y1, want.Y1) {
					t.Errorf("%s: 浮动图片 BBox = %+v，期望 %+v", tc.name, *gotBox, want)
				}
			}
		} else if gotBox != nil {
			t.Errorf("%s（%s）不应有 Prov.BBox: %+v", tc.name, tc.kind, *gotBox)
		}
		if len(doc.Media) != 1 || doc.Media[0].MIMEType != "image/png" {
			t.Fatalf("%s（%s）Media = %+v", tc.name, tc.kind, doc.Media)
		}
		img := store.written["doc-img-0.png"]
		if !bytes.HasPrefix(img, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
			t.Errorf("%s（%s）图片字节非 PNG: % x", tc.name, tc.kind, img)
		}
		txt := collectText(doc)
		for _, want := range []string{"before", "after", "outer1"} {
			if !strings.Contains(txt, want) {
				t.Errorf("%s（%s）文本缺少 %q:\n%s", tc.name, tc.kind, want, txt)
			}
		}
	}
}

// TestSampleDOCNestedTable 验证 DOC tableDepth 递归组装为格内嵌套表。
func TestSampleDOCNestedTable(t *testing.T) {
	doc := parseFile(t, "testdata/doc/sample-doc-image-inline.doc")
	var outer, nested *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type != LabelTable || n.Table == nil {
			return true
		}
		for _, row := range n.Table.Cells {
			for _, c := range row {
				if len(c.NestedTables) > 0 {
					outer, nested = n.Table, c.NestedTables[0]
				}
			}
		}
		return true
	})
	if outer == nil || nested == nil {
		t.Fatalf("未找到 DOC 嵌套表:\n%s", collectText(doc))
	}
	if nested.Rows != 2 || nested.Cols != 2 {
		t.Errorf("嵌套表网格 = %dx%d，期望 2x2", nested.Rows, nested.Cols)
	}
	var inner []string
	for _, row := range nested.Cells {
		for _, c := range row {
			inner = append(inner, c.Text)
		}
	}
	joined := strings.Join(inner, "|")
	for _, want := range []string{"inner A", "inner B", "inner C", "inner D"} {
		if !strings.Contains(joined, want) {
			t.Errorf("嵌套表缺少 %q: %q", want, joined)
		}
	}
	if outer.Rows != 2 || outer.Cols != 2 {
		t.Errorf("外层网格 = %dx%d，期望 2x2", outer.Rows, outer.Cols)
	}
	txt := collectText(doc)
	for _, want := range []string{"outer1", "r2c1", "r2c2"} {
		if !strings.Contains(txt, want) {
			t.Errorf("外层表文本缺少 %q:\n%s", want, txt)
		}
	}
}

// TestSampleXLSBIFF5 验证 BIFF5（Excel 5.0/95）版本识别、代码页字节串、
// FORMAT/FONT/XF 与 LABEL/RK/NUMBER 单元格解析。
func TestSampleXLSBIFF5(t *testing.T) {
	doc := parseFile(t, "testdata/xls/sample-xls-biff5.xls")
	if doc.Format != FormatXLS {
		t.Fatalf("Format = %q", doc.Format)
	}
	var tbl *TableData
	var sheetName string
	Walk(doc, func(n *Node) bool {
		if n.Group != nil && n.Group.Kind == GroupSheet {
			sheetName = n.Group.Label
		}
		if n.Type == LabelTable {
			tbl = n.Table
		}
		return true
	})
	if sheetName != "Sheet" {
		t.Errorf("sheet 名 = %q，期望 Sheet", sheetName)
	}
	if tbl == nil || tbl.Rows != 3 || tbl.Cols != 2 {
		t.Fatalf("网格 = %+v", tbl)
	}
	want := [][]string{{"Title", ""}, {"café", "1234.5"}, {"42", "ok"}}
	for r := 0; r < 3; r++ {
		for c := 0; c < 2; c++ {
			if got := tbl.Cells[r][c].Text; got != want[r][c] {
				t.Errorf("BIFF5 单元格[%d][%d] = %q，期望 %q", r, c, got, want[r][c])
			}
		}
	}
	if st := tbl.Cells[1][0].Style; st == nil || st.FontName != "Arial" {
		t.Errorf("BIFF5 字体样式 = %+v，期望 Arial", st)
	}
}

// TestSampleRTFNestedTable 验证 \itap 深度嵌套表进入外层格
// Cell.NestedTables（2×2 内表）且外层网格与文本完整。
func TestSampleRTFNestedTable(t *testing.T) {
	doc := parseFile(t, "testdata/rtf/sample-rtf-nested.rtf")
	var outer, nested *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type != LabelTable || n.Table == nil {
			return true
		}
		for _, row := range n.Table.Cells {
			for _, c := range row {
				if len(c.NestedTables) > 0 {
					outer, nested = n.Table, c.NestedTables[0]
				}
			}
		}
		return true
	})
	if outer == nil || nested == nil {
		t.Fatalf("未找到嵌套表（外层或内层为空）:\n%s", collectText(doc))
	}
	if nested.Rows != 2 || nested.Cols != 2 {
		t.Errorf("嵌套表网格 = %dx%d，期望 2x2", nested.Rows, nested.Cols)
	}
	var nestedText []string
	for _, row := range nested.Cells {
		for _, c := range row {
			nestedText = append(nestedText, c.Text)
		}
	}
	joined := strings.Join(nestedText, "|")
	for _, want := range []string{"inner A", "inner B", "inner C", "inner D"} {
		if !strings.Contains(joined, want) {
			t.Errorf("嵌套表缺少 %q: %q", want, joined)
		}
	}
	if outer.Rows != 2 || outer.Cols != 2 {
		t.Errorf("外层网格 = %dx%d，期望 2x2", outer.Rows, outer.Cols)
	}
	txt := collectText(doc)
	for _, want := range []string{"outer1", "r2c1", "r2c2"} {
		if !strings.Contains(txt, want) {
			t.Errorf("外层表文本缺少 %q:\n%s", want, txt)
		}
	}
}

// TestParseODFChart 验证 draw:object 图表子文档按引用范围裁剪出数据表。
func TestParseODFChart(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink">
 <office:body><office:text>
  <text:p>前文</text:p>
  <draw:frame draw:name="Chart1"><draw:object xlink:href="Object 1/"/></draw:frame>
  <text:p>后文</text:p>
 </office:text></office:body>
</office:document-content>`
	obj := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:chart="urn:oasis:names:tc:opendocument:xmlns:chart:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0">
 <office:body><office:chart><chart:chart chart:class="chart:bar">
  <chart:plot-area>
   <chart:series chart:values-cell-range-address="local-table.$B$2:$C$3" chart:label-cell-address="local-table.$A$2:$A$3"/>
  </chart:plot-area>
  <table:table table:name="local-table">
   <table:table-row><table:table-cell><text:p>Header</text:p></table:table-cell><table:table-cell><text:p>S1</text:p></table:table-cell><table:table-cell><text:p>S2</text:p></table:table-cell><table:table-cell><text:p>Extra</text:p></table:table-cell></table:table-row>
   <table:table-row><table:table-cell><text:p>Row1</text:p></table:table-cell><table:table-cell><text:p>1</text:p></table:table-cell><table:table-cell><text:p>2</text:p></table:table-cell><table:table-cell><text:p>X</text:p></table:table-cell></table:table-row>
   <table:table-row><table:table-cell><text:p>Row2</text:p></table:table-cell><table:table-cell><text:p>3</text:p></table:table-cell><table:table-cell><text:p>4</text:p></table:table-cell><table:table-cell><text:p>Y</text:p></table:table-cell></table:table-row>
  </table:table>
 </chart:chart></office:chart></office:body>
</office:document-content>`
	data := buildODFZipFiles(t, "application/vnd.oasis.opendocument.text", content, map[string][]byte{
		"Object 1/content.xml": []byte(obj),
	})
	doc, err := Parse(t.Context(), NewSource("chart.odt", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var chart *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && n.Attrs != nil && n.Attrs["odf.part"] == "chart" {
			chart = n
		}
		return true
	})
	if chart == nil || chart.Table == nil {
		t.Fatalf("未产出图表表格节点:\n%s", collectText(doc))
	}
	td := chart.Table
	if td.Rows != 2 || td.Cols != 3 {
		t.Fatalf("图表裁剪网格 = %dx%d，期望 2x3", td.Rows, td.Cols)
	}
	var cells []string
	for _, row := range td.Cells {
		for _, c := range row {
			cells = append(cells, c.Text)
		}
	}
	joined := strings.Join(cells, "|")
	for _, want := range []string{"Row1", "Row2", "1", "2", "3", "4"} {
		if !strings.Contains(joined, want) {
			t.Errorf("图表表缺少 %q: %q", want, joined)
		}
	}
	for _, unwanted := range []string{"Header", "Extra", "X", "Y"} {
		if strings.Contains(joined, unwanted) {
			t.Errorf("图表表未按引用范围裁剪，残留 %q: %q", unwanted, joined)
		}
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "前文") || !strings.Contains(txt, "后文") {
		t.Errorf("图表前后正文丢失:\n%s", txt)
	}
}

// TestSamplePPTTableImage 验证 PPT 形状级图片与 fIsTable 表格恢复。
func TestSamplePPTTableImage(t *testing.T) {
	data, err := os.ReadFile("testdata/ppt/sample-ppt-table-image.ppt")
	if err != nil {
		t.Fatalf("读夹具: %v", err)
	}
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("sample.ppt", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var tbl *TableData
	pics := 0
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tbl = n.Table
		}
		if n.Type == LabelPicture {
			pics++
		}
		return true
	})
	if tbl == nil || tbl.Rows != 2 || tbl.Cols != 2 {
		t.Fatalf("PPT 表格 = %+v", tbl)
	}
	want := [][]string{{"A1", "B1"}, {"A2", "B2"}}
	for r := 0; r < 2; r++ {
		for c := 0; c < 2; c++ {
			if got := tbl.Cells[r][c].Text; got != want[r][c] {
				t.Errorf("PPT 表格[%d][%d] = %q，期望 %q", r, c, got, want[r][c])
			}
		}
	}
	if pics != 1 || len(doc.Media) != 1 || doc.Media[0].MIMEType != "image/png" {
		t.Fatalf("PPT 图片: pics=%d media=%+v", pics, doc.Media)
	}
	if img := store.written["ppt-img-0.png"]; !bytes.HasPrefix(img, []byte{0x89, 'P', 'N', 'G'}) {
		t.Errorf("PPT 图片字节非 PNG: % x", img)
	}
	if !strings.Contains(collectText(doc), "Slide Title") {
		t.Errorf("PPT 标题文本丢失:\n%s", collectText(doc))
	}
}

// TestParseODSCellChart 验证 ODS 单元格内 draw:object 图表对象投影为
// 数据表节点（附在 sheet 容器内）。
func TestParseODSCellChart(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink">
 <office:body><office:spreadsheet>
  <table:table table:name="Sheet1">
   <table:table-row>
    <table:table-cell><text:p>A1</text:p><draw:frame draw:name="Chart1"><draw:object xlink:href="Object 1/"/></draw:frame></table:table-cell>
    <table:table-cell><text:p>B1</text:p></table:table-cell>
   </table:table-row>
  </table:table>
 </office:spreadsheet></office:body>
</office:document-content>`
	obj := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:chart="urn:oasis:names:tc:opendocument:xmlns:chart:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0">
 <office:body><office:chart><chart:chart chart:class="chart:bar">
  <chart:plot-area>
   <chart:series chart:values-cell-range-address="local-table.$B$2:$B$3" chart:label-cell-address="local-table.$A$2:$A$3"/>
  </chart:plot-area>
  <table:table table:name="local-table">
   <table:table-row><table:table-cell><text:p>Name</text:p></table:table-cell><table:table-cell><text:p>Value</text:p></table:table-cell></table:table-row>
   <table:table-row><table:table-cell><text:p>甲</text:p></table:table-cell><table:table-cell><text:p>1</text:p></table:table-cell></table:table-row>
   <table:table-row><table:table-cell><text:p>乙</text:p></table:table-cell><table:table-cell><text:p>2</text:p></table:table-cell></table:table-row>
  </table:table>
 </chart:chart></office:chart></office:body>
</office:document-content>`
	data := buildODFZipFiles(t, "application/vnd.oasis.opendocument.spreadsheet", content, map[string][]byte{
		"Object 1/content.xml": []byte(obj),
	})
	doc, err := Parse(t.Context(), NewSource("cellchart.ods", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var chart, sheet *TableData
	var chartNode *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && n.Table != nil {
			if n.Attrs != nil && n.Attrs["odf.part"] == "chart" {
				chart = n.Table
				chartNode = n
			} else if sheet == nil {
				sheet = n.Table
			}
		}
		return true
	})
	if sheet == nil || sheet.Rows != 1 || len(sheet.Cells[0]) < 2 || sheet.Cells[0][0].Text != "A1" || sheet.Cells[0][1].Text != "B1" {
		t.Fatalf("工作表网格不符: %+v", sheet)
	}
	if chart == nil || chartNode == nil {
		t.Fatalf("ODS 单元格图表未产出数据表节点:\n%s", collectText(doc))
	}
	if chart.Rows != 2 || chart.Cols != 2 {
		t.Fatalf("图表网格 = %dx%d，期望 2x2: %+v", chart.Rows, chart.Cols, chart.Cells)
	}
	joined := chart.Cells[0][0].Text + "|" + chart.Cells[0][1].Text + "|" + chart.Cells[1][0].Text + "|" + chart.Cells[1][1].Text
	if joined != "甲|1|乙|2" {
		t.Errorf("图表裁剪内容不符: %q", joined)
	}
	if parent := doc.Node(chartNode.Parent); parent == nil || parent.Group == nil || parent.Group.Kind != GroupSheet {
		t.Errorf("ODS 图表节点未挂在 sheet 容器下: %+v", doc.Node(chartNode.Parent))
	}
}

// TestSamplePPTStyleListLinks 验证 PPT 的 StyleTextPropAtom 列表层级与
// 超链接（LO 导出夹具）：嵌套列表结构、链接与下划线属性。
func TestSamplePPTStyleListLinks(t *testing.T) {
	doc := parseFile(t, "testdata/ppt/sample-ppt-style-list.ppt")
	var (
		lists    []*Node
		items    []*Node
		linkItem *Node
	)
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupList {
			lists = append(lists, n)
		}
		if n.Type == LabelListItem {
			items = append(items, n)
			if n.Text == "链接" {
				linkItem = n
			}
		}
		return true
	})
	if len(lists) != 2 {
		t.Fatalf("列表容器数 = %d, 期望 2（外层 + 嵌套）: %s", len(lists), collectText(doc))
	}
	if len(items) != 3 {
		t.Fatalf("列表项数 = %d, 期望 3", len(items))
	}
	// 嵌套列表挂在 "第一项 加粗" 项下，子项在其内。
	var parentItem *Node
	for _, it := range items {
		if it.Text == "第一项 加粗" {
			parentItem = it
		}
	}
	if parentItem == nil || len(parentItem.Children) != 1 {
		t.Fatalf("嵌套列表未挂在首项下: %+v", parentItem)
	}
	nested := doc.Node(parentItem.Children[0])
	if nested == nil || nested.Type != LabelGroup || nested.Group == nil || nested.Group.Kind != GroupList {
		t.Fatalf("嵌套列表节点不符: %+v", nested)
	}
	if len(nested.Children) != 1 || doc.Node(nested.Children[0]).Text != "子项一" {
		t.Errorf("嵌套列表项不符: %+v", nested.Children)
	}
	if linkItem == nil {
		t.Fatal("未找到链接列表项")
	}
	links := linkItem.Links
	if len(links) != 1 || links[0] != "https://example.com/x" {
		t.Errorf("PPT 超链接不符: %v", links)
	}
	if linkItem.Style == nil || linkItem.Style.Underline != UnderlineSingle {
		t.Errorf("超链接下划线未落到 Style.Underline: %+v", linkItem.Style)
	}
}

// TestSampleXLSImage 验证 XLS 嵌入图片（MSODRAWINGGROUP BStore + MSODRAWING
// 形状锚点 + OBJ 绑定）：图片媒体与锚点属性。
func TestSampleXLSImage(t *testing.T) {
	data, err := os.ReadFile("testdata/xls/sample-xls-image.xls")
	if err != nil {
		t.Fatalf("读夹具: %v", err)
	}
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("sample.xls", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var pic *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pic = n
		}
		return true
	})
	if pic == nil {
		t.Fatalf("XLS 图片节点缺失:\n%s", collectText(doc))
	}
	if len(doc.Media) != 1 || doc.Media[0].MIMEType != "image/png" {
		t.Fatalf("XLS 图片媒体不符: %+v", doc.Media)
	}
	if img := store.written["xls-img-0.png"]; !bytes.HasPrefix(img, []byte{0x89, 'P', 'N', 'G'}) {
		t.Errorf("XLS 图片字节非 PNG: % x", img)
	}
	if row, _ := pic.Attrs["xls.row"].(int); row != 2 {
		t.Errorf("XLS 图片锚点行 = %v，期望 2: %v", pic.Attrs["xls.row"], pic.Attrs)
	}
	if !strings.Contains(collectText(doc), "带图") {
		t.Errorf("XLS 表格文本丢失:\n%s", collectText(doc))
	}
}

// TestSampleXLSChartAndComment 验证 XLS 内嵌图表（BRAI 源范围 → 图表
// 数据表节点）与单元格批注（NOTE + OBJ/TXO）。
func TestSampleXLSChartAndComment(t *testing.T) {
	doc := parseFile(t, "testdata/xls/sample-xls-chart.xls")
	var chart *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && n.Attrs != nil && n.Attrs["xls.part"] == "chart" {
			chart = n
		}
		return true
	})
	if chart == nil || chart.Table == nil {
		t.Fatalf("XLS 图表数据表缺失:\n%s", collectText(doc))
	}
	ct := chart.Table
	if ct.Rows != 3 || ct.Cols != 2 {
		t.Fatalf("图表数据表 = %dx%d, 期望 3x2", ct.Rows, ct.Cols)
	}
	want := [][]string{{"Name", "Value"}, {"A", "10"}, {"B", "20"}}
	for r := 0; r < 3; r++ {
		for c := 0; c < 2; c++ {
			if got := ct.Cells[r][c].Text; got != want[r][c] {
				t.Errorf("图表数据[%d][%d] = %q, 期望 %q", r, c, got, want[r][c])
			}
		}
	}
	if row, _ := chart.Attrs["xls.row"].(int); row != 1 {
		t.Errorf("XLS 图表锚点行 = %v, 期望 1: %v", chart.Attrs["xls.row"], chart.Attrs)
	}
	if col, _ := chart.Attrs["xls.col"].(int); col != 3 {
		t.Errorf("XLS 图表锚点列 = %v, 期望 3: %v", chart.Attrs["xls.col"], chart.Attrs)
	}

	doc2 := parseFile(t, "testdata/xls/sample-xls-comment.xls")
	var commentOK bool
	Walk(doc2, func(n *Node) bool {
		if n.Table == nil {
			return true
		}
		for _, row := range n.Table.Cells {
			for _, c := range row {
				if c.Text == "Hello" && c.Comment == "这是批注" && c.CommentAuthor == "Alice" {
					commentOK = true
				}
			}
		}
		return true
	})
	if !commentOK {
		t.Errorf("XLS 批注未落到 Cell.Comment/CommentAuthor:\n%s", collectText(doc2))
	}
}
