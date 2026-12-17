package owl

import (
	"archive/zip"
	"bytes"
	"os"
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

// buildODFZipFiles 构造最小 ODF 包并附带额外条目（如图片部件）。
func buildODFZipFiles(t *testing.T, mimetype, content string, files map[string][]byte) []byte {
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
	for name, data := range files {
		w, err = zw.Create(name)
		if err != nil {
			t.Fatalf("zip %s: %v", name, err)
		}
		w.Write(data)
	}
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

// TestSampleODTRich 验证 ODT 富样本：归档图片（媒体提取与 ResourceStore）、
// 段落级富文本样式、脚注（备注层）、有序/无序列表、表格表头与合并跨度。
func TestSampleODTRich(t *testing.T) {
	data, err := os.ReadFile("testdata/odt/sample-odt-rich.odt")
	if err != nil {
		t.Fatalf("读取样本: %v", err)
	}
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("rich.odt", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Format != FormatODT {
		t.Fatalf("Format = %q", doc.Format)
	}
	// 图片：Media 元数据回填 + 字节写入 + picture 节点。
	if len(doc.Media) != 1 {
		t.Fatalf("Media = %+v", doc.Media)
	}
	m := doc.Media[0]
	if m.Ref != "stored/logo.png" || m.Name != "logo.png" || m.MIMEType != "image/png" || m.SHA256 == "" || m.Size == 0 {
		t.Errorf("Media 元数据不符: %+v", m)
	}
	if img := store.written["logo.png"]; len(img) < 8 || string(img[:4]) != "\x89PNG" {
		t.Errorf("logo.png 字节不符: %d 字节", len(img))
	}
	var (
		styleOK      bool
		picOK        bool
		footnoteOK   bool
		furnHeaderOK bool
		furnFooterOK bool
		ordered      = map[bool]int{}
		tableCount   int
		mergedOK     bool
		headerOK     bool
	)
	Walk(doc, func(n *Node) bool {
		if n.Text == "粗斜正文加粗片段结束" && n.Style != nil {
			if n.Style.Bold && n.Style.Italic && n.Style.FontSize == 14 && n.Style.FontName == "Liberation Serif" {
				styleOK = true
			}
		}
		if n.Type == LabelPicture && n.Media != nil && n.Media.Index == 0 {
			picOK = true
		}
		if n.Layer == LayerNotes && n.Text == "脚注文字" && n.Attrs["odf.part"] == "footnote" {
			footnoteOK = true
		}
		if n.Layer == LayerFurniture && n.Attrs["odf.part"] == "header" && n.Text == "页眉文字" {
			furnHeaderOK = true
		}
		if n.Layer == LayerFurniture && n.Attrs["odf.part"] == "footer" && n.Text == "页脚文字" {
			furnFooterOK = true
		}
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupList {
			ordered[n.Attrs["odf.ordered"] == true] += len(n.Children)
		}
		if n.Table != nil {
			tableCount++
			td := n.Table
			if td.Rows == 3 && td.Cols == 3 && td.Cells[0][0].Text == "列A" && td.Cells[0][0].Header && td.Cells[1][0].Text == "甲1" && !td.Cells[1][0].Header {
				headerOK = true
			}
			if td.Rows == 3 && td.Cols == 3 && td.Cells[0][0].Text == "横跨两列" && td.Cells[0][0].ColSpan == 2 &&
				td.Cells[0][1].Text == "" && td.Cells[0][2].Text == "右" &&
				td.Cells[1][0].Text == "纵跨两行" && td.Cells[1][0].RowSpan == 2 && td.Cells[2][0].Text == "" {
				mergedOK = true
			}
		}
		return true
	})
	if !styleOK {
		t.Error("段落富文本样式未落到 Node.Style（bold/italic/14pt/字体名）")
	}
	if !picOK {
		t.Error("缺少引用 Media[0] 的 picture 节点")
	}
	if !footnoteOK {
		t.Error("脚注未进入 notes 层（odf.part=footnote）")
	}
	if !furnHeaderOK || !furnFooterOK {
		t.Errorf("master-page 页眉页脚未进家具层: header=%v footer=%v", furnHeaderOK, furnFooterOK)
	}
	if ordered[true] != 2 || ordered[false] != 2 {
		t.Errorf("有序/无序列表项数不符: %+v", ordered)
	}
	if tableCount != 2 {
		t.Errorf("表格数 = %d, 期望 2", tableCount)
	}
	if !headerOK {
		t.Error("表格表头行未标记 Header")
	}
	if !mergedOK {
		t.Error("合并单元格跨度/占位不符")
	}
}

// TestParseODTSpanStyle 验证行内 span 字符样式落到节点级 Style 及单元格样式。
func TestParseODTSpanStyle(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"
 xmlns:fo="urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0">
<office:automatic-styles>
 <style:style style:name="T1" style:family="text"><style:text-properties fo:font-weight="bold"/></style:style>
 <style:style style:name="P1" style:family="paragraph"><style:text-properties fo:font-style="italic" fo:font-size="12pt"/></style:style>
</office:automatic-styles>
<office:body><office:text>
 <text:p>普通<span text:style-name="T1">加粗</span></text:p>
 <text:p text:style-name="P1">斜体段落</text:p>
 <table:table><table:table-row><table:table-cell><text:p text:style-name="P1">单元格</text:p></table:table-cell></table:table-row></table:table>
</office:text></office:body></office:document-content>`
	doc := parseSourceBytes(t, "style.odt", buildODFZip(t, "application/vnd.oasis.opendocument.text", content))
	var spanOK, paraOK, cellOK bool
	Walk(doc, func(n *Node) bool {
		switch n.Text {
		case "普通加粗":
			spanOK = n.Style != nil && n.Style.Bold
		case "斜体段落":
			paraOK = n.Style != nil && n.Style.Italic && n.Style.FontSize == 12
		}
		if n.Table != nil && n.Table.Rows == 1 && n.Table.Cells[0][0].Text == "单元格" {
			cellOK = n.Table.Cells[0][0].Style != nil && n.Table.Cells[0][0].Style.Italic
		}
		return true
	})
	if !spanOK {
		t.Error("span 字符样式（bold）未落到节点 Style")
	}
	if !paraOK {
		t.Error("段落样式（italic/12pt）未落到节点 Style")
	}
	if !cellOK {
		t.Error("表格单元格样式未落到 Cell.Style")
	}
}

// TestParseODPImage 验证 ODP 幻灯片内 draw:image 的归档解析。
func TestParseODPImage(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:presentation="urn:oasis:names:tc:opendocument:xmlns:presentation:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink">
<office:body><office:presentation>
 <draw:page draw:name="第一页">
  <draw:frame presentation:class="title"><draw:text-box><text:p>标题</text:p></draw:text-box></draw:frame>
  <draw:frame draw:name="图片"><draw:image xlink:href="Pictures/p.png"/></draw:frame>
  <presentation:notes><draw:frame><draw:image xlink:href="Pictures/note.png"/></draw:frame></presentation:notes>
 </draw:page>
</office:presentation></office:body></office:document-content>`
	png := testPNG(t)
	data := buildODFZipFiles(t, "application/vnd.oasis.opendocument.presentation", content, map[string][]byte{
		"Pictures/p.png":    png,
		"Pictures/note.png": []byte("note-image"),
	})
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("p.odp", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Media) != 1 {
		t.Fatalf("Media 数 = %d（备注图片不应提取）: %+v", len(doc.Media), doc.Media)
	}
	if doc.Media[0].Ref != "stored/p.png" || !bytes.Equal(store.written["p.png"], png) {
		t.Errorf("ODP 图片媒体不符: %+v", doc.Media[0])
	}
	var pics int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture && n.Media != nil && n.Media.Index == 0 {
			pics++
		}
		return true
	})
	if pics != 1 {
		t.Errorf("picture 节点数 = %d, 期望 1", pics)
	}
}

// TestParseODSHiddenTable 验证隐藏工作表过滤：table:display 属性与
// 表格样式 display=false（含样式继承）均不产出。
func TestParseODSHiddenTable(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0">
<office:automatic-styles>
 <style:style style:name="taHid" style:family="table"><style:table-properties table:display="false"/></style:style>
 <style:style style:name="taHidChild" style:family="table" style:parent-style-name="taHid"/>
</office:automatic-styles>
<office:body><office:spreadsheet>
 <table:table table:name="可见">
  <table:table-row><table:table-cell><text:p>数据</text:p></table:table-cell></table:table-row>
 </table:table>
 <table:table table:name="隐藏1" table:display="false">
  <table:table-row><table:table-cell><text:p>属性隐藏</text:p></table:table-cell></table:table-row>
 </table:table>
 <table:table table:name="隐藏2" table:style-name="taHid">
  <table:table-row><table:table-cell><text:p>样式隐藏</text:p></table:table-cell></table:table-row>
 </table:table>
 <table:table table:name="隐藏3" table:style-name="taHidChild">
  <table:table-row><table:table-cell><text:p>继承隐藏</text:p></table:table-cell></table:table-row>
 </table:table>
</office:spreadsheet></office:body></office:document-content>`
	doc := parseSourceBytes(t, "hidden.ods", buildODFZip(t, "application/vnd.oasis.opendocument.spreadsheet", content))
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("可见工作表数 = %d, 期望 1", len(root.Children))
	}
	g := doc.Node(root.Children[0])
	if g.Group == nil || g.Group.Label != "可见" {
		t.Errorf("工作表名 = %+v", g.Group)
	}
	if txt := collectText(doc); strings.Contains(txt, "隐藏") {
		t.Errorf("隐藏表内容不应输出: %q", txt)
	}
}

// TestParseODPHiddenAndLinks 验证 ODP 隐藏页过滤（直接属性与 drawing-page
// 样式）、段落级样式与 text:a 链接属性。
func TestParseODPHiddenAndLinks(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"
 xmlns:fo="urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:presentation="urn:oasis:names:tc:opendocument:xmlns:presentation:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink">
<office:automatic-styles>
 <style:style style:name="P1" style:family="paragraph"><style:text-properties fo:font-weight="bold" fo:font-style="italic"/></style:style>
 <style:style style:name="dpHid" style:family="drawing-page"><style:drawing-page-properties presentation:visibility="hidden"/></style:style>
</office:automatic-styles>
<office:body><office:presentation>
 <draw:page draw:name="可见页">
  <draw:frame presentation:class="title"><draw:text-box><text:p text:style-name="P1">可见标题</text:p></draw:text-box></draw:frame>
  <draw:frame><draw:text-box><text:p>访问<text:a xlink:href="https://example.com/odp">链接文字</text:a></text:p></draw:text-box></draw:frame>
 </draw:page>
 <draw:page draw:name="隐藏页1" presentation:visibility="hidden">
  <draw:frame presentation:class="title"><draw:text-box><text:p>直接隐藏页文本</text:p></draw:text-box></draw:frame>
 </draw:page>
 <draw:page draw:name="隐藏页2" draw:style-name="dpHid">
  <draw:frame presentation:class="title"><draw:text-box><text:p>样式隐藏页文本</text:p></draw:text-box></draw:frame>
 </draw:page>
</office:presentation></office:body></office:document-content>`
	doc := parseSourceBytes(t, "hidden.odp", buildODFZip(t, "application/vnd.oasis.opendocument.presentation", content))
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("可见幻灯片数 = %d, 期望 1", len(root.Children))
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "可见标题") || !strings.Contains(txt, "链接文字") {
		t.Errorf("可见页文本缺失: %q", txt)
	}
	if strings.Contains(txt, "隐藏") {
		t.Errorf("隐藏页内容不应输出: %q", txt)
	}
	var styleOK, linkOK bool
	Walk(doc, func(n *Node) bool {
		if n.Text == "可见标题" && n.Style != nil && n.Style.Bold && n.Style.Italic {
			styleOK = true
		}
		if n.Text != "" && strings.Contains(n.Text, "链接文字") {
			if links, ok := n.Attrs["odf.links"].([]string); ok {
				for _, l := range links {
					if l == "https://example.com/odp" {
						linkOK = true
					}
				}
			}
		}
		return true
	})
	if !styleOK {
		t.Error("ODP 段落样式未落到节点 Style")
	}
	if !linkOK {
		t.Error("ODP text:a 链接未落到 odf.links")
	}
}

// TestParseODTMathAnnotation 验证 ODT 的 MathML（行内/纯公式/嵌入对象）
// → LaTeX、office:annotation 批注进 notes 层与表格内图片保留。
func TestParseODTMathAnnotation(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:math="http://www.w3.org/1998/Math/MathML"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink"
 xmlns:dc="http://purl.org/dc/elements/1.1/">
<office:body><office:text>
 <text:p>前文<math:math><math:mi>x</math:mi><math:mo>+</math:mo><math:mn>1</math:mn></math:math>后文</text:p>
 <text:p><math:math><math:mfrac><math:mn>1</math:mn><math:mn>2</math:mn></math:mfrac></math:math></text:p>
 <text:p><draw:frame><draw:object xlink:href="./Object 1"/></draw:frame></text:p>
 <text:p>正文<office:annotation><dc:creator>作者</dc:creator><text:p>批注内容</text:p></office:annotation></text:p>
 <table:table><table:table-row><table:table-cell><text:p>格<draw:frame><draw:image xlink:href="Pictures/t.png"/></draw:frame></text:p></table:table-cell></table:table-row></table:table>
</office:text></office:body></office:document-content>`
	png := testPNG(t)
	objMath := `<?xml version="1.0" encoding="UTF-8"?><math xmlns="http://www.w3.org/1998/Math/MathML"><msqrt><mi>a</mi></msqrt></math>`
	data := buildODFZipFiles(t, "application/vnd.oasis.opendocument.text", content, map[string][]byte{
		"Object 1/content.xml": []byte(objMath),
		"Pictures/t.png":       png,
	})
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("math.odt", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "前文$x+1$后文") {
		t.Errorf("行内公式未进入文本: %q", txt)
	}
	var formulas []string
	var annotOK, cellOK bool
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelFormula {
			formulas = append(formulas, n.Text)
		}
		if n.Layer == LayerNotes && n.Text == "批注内容" && n.Attrs["odf.part"] == "annotation" {
			annotOK = true
		}
		if n.Layer != LayerNotes && strings.Contains(n.Text, "批注内容") {
			t.Errorf("批注不应留在正文: %q", n.Text)
		}
		if n.Table != nil && n.Table.Rows == 1 && n.Table.Cells[0][0].Text == "格" {
			cellOK = true
		}
		return true
	})
	joined := strings.Join(formulas, "|")
	if !strings.Contains(joined, `\frac{1}{2}`) || !strings.Contains(joined, `\sqrt{a}`) {
		t.Errorf("公式块未转 LaTeX: %q", joined)
	}
	if !annotOK {
		t.Error("office:annotation 未进入 notes 层（odf.part=annotation）")
	}
	if !cellOK {
		t.Error("表格单元格文本缺失或受图干扰")
	}
	if len(doc.Media) != 1 || doc.Media[0].Ref != "stored/t.png" || !bytes.Equal(store.written["t.png"], png) {
		t.Errorf("表格内图片未保留: %+v", doc.Media)
	}
}
