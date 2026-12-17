package owl

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// buildODFZip 构造最小 ODF 包（mimetype 明文首条目 + content.xml）。
func buildODFZip(t *testing.T, mimetype, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	w.Write([]byte(mimetype))
	w, err = zw.Create("content.xml")
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	w.Write([]byte(content))
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func TestParseODT(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0">
<office:automatic-styles>
 <text:list-style style:name="L1"><text:list-level-style-bullet text:level="1" text:bullet-char="•"/></text:list-style>
 <text:list-style style:name="L2"><text:list-level-style-number text:level="1"/></text:list-style>
</office:automatic-styles>
<office:body><office:text>
 <text:h text:outline-level="1">标题一</text:h>
 <text:p>正文<text:s text:c="2"/>段落<text:tab/>尾</text:p>
 <text:list text:style-name="L1">
  <text:list-item><text:p>项目甲</text:p></text:list-item>
  <text:list-item><text:p>项目乙</text:p><text:list text:style-name="L2"><text:list-item><text:p>子项</text:p></text:list-item></text:list></text:list-item>
 </text:list>
 <table:table>
  <table:table-header-rows><table:table-row>
   <table:table-cell><text:p>列A</text:p></table:table-cell>
   <table:table-cell><text:p>列B</text:p></table:table-cell>
  </table:table-row></table:table-header-rows>
  <table:table-row>
   <table:table-cell table:number-columns-spanned="2"><text:p>宽格</text:p></table:table-cell>
   <table:covered-table-cell/>
  </table:table-row>
 </table:table>
</office:text></office:body></office:document-content>`
	doc := parseSourceBytes(t, "a.odt", buildODFZip(t, "application/vnd.oasis.opendocument.text", content))
	if doc.Format != FormatODT {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) < 4 {
		t.Fatalf("顶层节点数 = %d: %+v", len(root.Children), root.Children)
	}
	h := doc.Node(root.Children[0])
	if h.Type != LabelTitle || h.Level != 1 || h.Text != "标题一" {
		t.Errorf("标题不符: %+v", h)
	}
	p := doc.Node(root.Children[1])
	if p.Type != LabelText || p.Text != "正文  段落\t尾" {
		t.Errorf("段落行内元素不符: %q", p.Text)
	}
	g := doc.Node(root.Children[2])
	if g.Type != LabelGroup || g.Group.Kind != GroupList || g.Attrs["odf.ordered"] != false {
		t.Fatalf("列表容器不符: %+v", g)
	}
	if len(g.Children) != 2 {
		t.Fatalf("列表项数 = %d, 期望 2", len(g.Children))
	}
	item := doc.Node(g.Children[0])
	if item.Type != LabelListItem || item.Text != "项目甲" {
		t.Errorf("列表项不符: %+v", item)
	}
	// 第二项带嵌套有序子列表
	item2 := doc.Node(g.Children[1])
	if len(item2.Children) != 1 {
		t.Fatalf("列表项应带嵌套子列表: %+v", item2.Children)
	}
	nested := doc.Node(item2.Children[0])
	if nested.Type != LabelGroup || nested.Group.Kind != GroupList || nested.Attrs["odf.ordered"] != true {
		t.Errorf("嵌套列表有序性不符: %+v", nested)
	}
	tbl := doc.Node(root.Children[3])
	if tbl.Type != LabelTable || tbl.Table == nil {
		t.Fatalf("表格节点不符: %+v", tbl)
	}
	td := tbl.Table
	if td.Rows != 2 || td.Cols != 2 {
		t.Fatalf("表格规模 = %dx%d: %+v", td.Rows, td.Cols, td.Cells)
	}
	if !td.Cells[0][0].Header || td.Cells[0][0].Text != "列A" {
		t.Errorf("表头不符: %+v", td.Cells[0])
	}
	if td.Cells[1][0].ColSpan != 2 || td.Cells[1][0].Text != "宽格" || td.Cells[1][1].Text != "" {
		t.Errorf("跨列与覆盖占位不符: %+v", td.Cells[1])
	}
}

func TestParseODS(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0">
<office:body><office:spreadsheet>
 <table:table table:name="销售">
  <table:table-row>
   <table:table-cell office:value-type="string"><text:p>名称</text:p></table:table-cell>
   <table:table-cell office:value-type="string"><text:p>数量</text:p></table:table-cell>
   <table:table-cell table:number-columns-repeated="1000"/>
  </table:table-row>
  <table:table-row>
   <table:table-cell office:value-type="string"><text:p>苹果</text:p></table:table-cell>
   <table:table-cell office:value-type="float" office:value="12"><text:p>12</text:p></table:table-cell>
   <table:table-cell table:number-columns-repeated="1000"/>
  </table:table-row>
  <table:table-row>
   <table:table-cell table:number-columns-spanned="2" office:value-type="string"><text:p>合并</text:p></table:table-cell>
   <table:covered-table-cell/>
  </table:table-row>
 </table:table>
</office:spreadsheet></office:body></office:document-content>`
	doc := parseSourceBytes(t, "a.ods", buildODFZip(t, "application/vnd.oasis.opendocument.spreadsheet", content))
	if doc.Format != FormatODS {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("sheet 数 = %d", len(root.Children))
	}
	g := doc.Node(root.Children[0])
	if g.Type != LabelGroup || g.Group.Kind != GroupSheet || g.Group.Label != "销售" {
		t.Fatalf("sheet 容器不符: %+v", g)
	}
	tbl := doc.Node(g.Children[0])
	if tbl.Type != LabelTable || tbl.Table == nil {
		t.Fatalf("表格节点不符: %+v", tbl)
	}
	td := tbl.Table
	if td.Rows != 3 || td.Cols != 2 {
		t.Fatalf("表格规模 = %dx%d: %+v", td.Rows, td.Cols, td.Cells)
	}
	if !td.Cells[0][0].Header || !td.Cells[0][1].Header {
		t.Errorf("首行应判为表头: %+v", td.Cells[0])
	}
	if td.Cells[1][0].Text != "苹果" || td.Cells[1][1].Text != "12" {
		t.Errorf("数据行不符: %+v", td.Cells[1])
	}
	if td.Cells[2][0].ColSpan != 2 || td.Cells[2][0].Text != "合并" || td.Cells[2][1].Text != "" {
		t.Errorf("跨列行不符: %+v", td.Cells[2])
	}
}

func TestParseODP(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:presentation="urn:oasis:names:tc:opendocument:xmlns:presentation:1.0">
<office:body><office:presentation>
 <draw:page draw:name="第一页">
  <draw:frame presentation:class="title"><draw:text-box><text:p>演示标题</text:p></draw:text-box></draw:frame>
  <draw:frame presentation:class="outline"><draw:text-box><text:p>要点一</text:p><text:p>要点二</text:p></draw:text-box></draw:frame>
  <presentation:notes>
   <draw:frame presentation:class="notes"><draw:text-box><text:p>演讲备注</text:p></draw:text-box></draw:frame>
   <draw:frame presentation:class="page-number"><draw:text-box><text:p>1</text:p></draw:text-box></draw:frame>
  </presentation:notes>
 </draw:page>
</office:presentation></office:body></office:document-content>`
	doc := parseSourceBytes(t, "a.odp", buildODFZip(t, "application/vnd.oasis.opendocument.presentation", content))
	if doc.Format != FormatODP {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("slide 数 = %d", len(root.Children))
	}
	g := doc.Node(root.Children[0])
	if g.Type != LabelGroup || g.Group.Kind != GroupSlide || g.Group.Label != "第一页" {
		t.Fatalf("slide 容器不符: %+v", g)
	}
	var title, notes string
	var items int
	for _, id := range g.Children {
		n := doc.Node(id)
		switch {
		case n.Type == LabelTitle && n.Text != "":
			title = n.Text
		case n.Type == LabelGroup && n.Group.Kind == GroupList:
			items = len(n.Children)
		case n.Layer == LayerNotes:
			notes = n.Text
		}
	}
	if title != "演示标题" || items != 2 || notes != "演讲备注" {
		t.Errorf("slide 投影不符: title=%q items=%d notes=%q", title, items, notes)
	}
	if strings.Contains(Text(doc), "1\n") && strings.Contains(Text(doc), "page-number") {
		t.Errorf("页码占位不应输出")
	}
}
