package owl

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func buildTestOFD(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"OFD.xml":                        `<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`,
		"Doc_0/Document.xml":             `<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:TemplatePage ID="2" BaseLoc="Tpls/Tpl_0/Content.xml"/><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`,
		"Doc_0/Tpls/Tpl_0/Content.xml":   `<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content><ofd:Layer ID="1"><ofd:TextObject ID="2" Boundary="10 10 50 5"><ofd:TextCode X="0" Y="4">表头标签</ofd:TextCode></ofd:TextObject></ofd:Layer></ofd:Content></ofd:Page>`,
		"Doc_0/Pages/Page_0/Content.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Template TemplateID="2"/><ofd:Content><ofd:Layer ID="3"><ofd:TextObject ID="4" Boundary="70 10 50 5"><ofd:TextCode X="0" Y="4">右上</ofd:TextCode></ofd:TextObject><ofd:TextObject ID="5" Boundary="10 30 60 5"><ofd:TextCode X="0" Y="4">正文一</ofd:TextCode></ofd:TextObject></ofd:Layer></ofd:Content></ofd:Page>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create: %v", err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func TestParseOFD(t *testing.T) {
	doc := parseSourceBytes(t, "sample.ofd", buildTestOFD(t))
	if doc.Format != FormatOFD {
		t.Fatalf("Format = %q, 期望 ofd", doc.Format)
	}
	if doc.Source.MIME != "application/ofd" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	if len(doc.Pages) != 1 {
		t.Fatalf("Pages = %d, 期望 1", len(doc.Pages))
	}
	if doc.Pages[0].Width < 590 || doc.Pages[0].Width > 600 {
		t.Errorf("页宽 = %v pt, 期望约 595", doc.Pages[0].Width)
	}
	nodes := bodyNodes(t, doc)
	var texts []string
	for _, n := range nodes {
		if n.Text != "" {
			texts = append(texts, n.Text)
		}
	}
	if len(texts) != 3 {
		t.Fatalf("文本行数 = %d, 期望 3: %q", len(texts), texts)
	}
	// 同一行内按 x 排序：模板左侧「表头标签」在页面右侧「右上」前；两段
	// 间隙超过 0.8 倍字高不拼接（多栏保序），各自成行。
	if texts[0] != "表头标签" || texts[1] != "右上" || texts[2] != "正文一" {
		t.Errorf("文本行序不符: %q", texts)
	}
	if len(nodes[0].Prov) == 0 || nodes[0].Prov[0].Page != 1 || nodes[0].Prov[0].BBox == nil {
		t.Errorf("溯源不符: %+v", nodes[0].Prov)
	}
}

// TestParseOFDImage 验证 OFD ImageObject + PublicRes MultiMedia 资源解析
// （媒体字节写入 ResourceStore、picture 节点与 Prov 包围盒）。
func TestParseOFDImage(t *testing.T) {
	png := testPNG(t)
	entries := map[string][]byte{
		"OFD.xml":                        []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`),
		"Doc_0/Document.xml":             []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:PublicRes>PublicRes.xml</ofd:PublicRes><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`),
		"Doc_0/PublicRes.xml":            []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Res xmlns:ofd="http://www.ofdspec.org/2016" BaseLoc="Res"><ofd:MultiMedia ID="7" Type="Image" Format="PNG"><ofd:MediaFile>img.png</ofd:MediaFile></ofd:MultiMedia></ofd:Res>`),
		"Doc_0/Res/img.png":              png,
		"Doc_0/Pages/Page_0/Content.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content><ofd:Layer ID="1"><ofd:TextObject ID="2" Boundary="10 10 40 5"><ofd:TextCode X="0" Y="4">页面文字</ofd:TextCode></ofd:TextObject><ofd:ImageObject ID="3" Boundary="20 30 40 20" ResourceID="7"/></ofd:Layer></ofd:Content></ofd:Page>`),
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip: %v", err)
		}
		w.Write(body)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("img.ofd", bytes.NewReader(buf.Bytes())), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if txt := collectText(doc); !strings.Contains(txt, "页面文字") {
		t.Errorf("OFD 文本缺失: %q", txt)
	}
	if len(doc.Media) != 1 {
		t.Fatalf("Media = %+v", doc.Media)
	}
	m := doc.Media[0]
	if m.Ref != "stored/img.png" || m.Name != "img.png" || m.MIMEType != "image/png" || m.SHA256 == "" {
		t.Errorf("OFD 图片媒体元数据不符: %+v", m)
	}
	if string(store.written["img.png"]) != string(png) {
		t.Errorf("OFD 图片字节未写入存储: %d 字节", len(store.written["img.png"]))
	}
	var pic *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pic = n
		}
		return true
	})
	if pic == nil || pic.Media == nil || pic.Media.Index != 0 {
		t.Fatalf("OFD picture 节点不符: %+v", pic)
	}
	if len(pic.Prov) == 0 || pic.Prov[0].Page != 1 || pic.Prov[0].BBox == nil {
		t.Fatalf("OFD picture 溯源不符: %+v", pic.Prov)
	}
	bb := pic.Prov[0].BBox
	if bb.X0 < 56 || bb.X0 > 58 || bb.Y0 < 84 || bb.Y0 > 86 || bb.X1 < 169 || bb.X1 > 171 || bb.Y1 < 140 || bb.Y1 > 143 {
		t.Errorf("OFD picture BBox 不符: %+v", bb)
	}
}

// buildOFDPageZip 构造单页 OFD 包；pageContent 为 Page Content.xml 的
// Content XML（含 ofd 命名空间声明前缀）。
func buildOFDPageZip(t *testing.T, pageContent string) []byte {
	t.Helper()
	const ns = `xmlns:ofd="http://www.ofdspec.org/2016"`
	entries := map[string]string{
		"OFD.xml":                        `<?xml version="1.0" encoding="UTF-8"?><ofd:OFD ` + ns + ` Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`,
		"Doc_0/Document.xml":             `<?xml version="1.0" encoding="UTF-8"?><ofd:Document ` + ns + `><ofd:CommonData><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`,
		"Doc_0/Pages/Page_0/Content.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Page ` + ns + `><ofd:Content><ofd:Layer ID="1">` + pageContent + `</ofd:Layer></ofd:Content></ofd:Page>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip: %v", err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

// TestParseOFDTable 验证 OFD PathObject 轴线段 + 文本恢复边框表格，
// 表格内的文字行被单元格消费，并按 XYCut 阅读序投影（标题/表/尾注）。
func TestParseOFDTable(t *testing.T) {
	page := `
 <ofd:TextObject ID="2" Boundary="10 10 190 8"><ofd:TextCode X="0" Y="6">Report</ofd:TextCode></ofd:TextObject>
 <ofd:PathObject ID="3" Boundary="10 30 100 40" LineWidth="0.5" Stroke="true" Fill="false"><ofd:AbbreviatedData>M 0 0 L 100 0 M 0 20 L 100 20 M 0 40 L 100 40 M 0 0 L 0 40 M 50 0 L 50 40 M 100 0 L 100 40</ofd:AbbreviatedData></ofd:PathObject>
 <ofd:TextObject ID="4" Boundary="14 35 40 5"><ofd:TextCode X="0" Y="4">H1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="5" Boundary="64 35 40 5"><ofd:TextCode X="0" Y="4">H2</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="6" Boundary="14 55 40 5"><ofd:TextCode X="0" Y="4">A1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="7" Boundary="64 55 40 5"><ofd:TextCode X="0" Y="4">B1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="8" Boundary="10 90 60 5"><ofd:TextCode X="0" Y="4">Footer</ofd:TextCode></ofd:TextObject>`
	doc := parseSourceBytes(t, "table.ofd", buildOFDPageZip(t, page))
	root := doc.Node(doc.Root)
	if len(root.Children) != 3 {
		t.Fatalf("顶层节点数 = %d, 期望 3（标题/表/尾注）: %s", len(root.Children), collectText(doc))
	}
	title := doc.Node(root.Children[0])
	if title.Type != LabelText || title.Text != "Report" {
		t.Errorf("首节点应为标题: %+v", title)
	}
	tbl := doc.Node(root.Children[1])
	if tbl.Type != LabelTable || tbl.Table == nil {
		t.Fatalf("第二节点应为表格: %+v", tbl)
	}
	td := tbl.Table
	if td.Rows != 2 || td.Cols != 2 {
		t.Fatalf("表格规模 = %dx%d, 期望 2x2: %+v", td.Rows, td.Cols, td.Cells)
	}
	want := [][]string{{"H1", "H2"}, {"A1", "B1"}}
	for r := 0; r < 2; r++ {
		for c := 0; c < 2; c++ {
			if got := td.Cells[r][c].Text; got != want[r][c] {
				t.Errorf("表格[%d][%d] = %q, 期望 %q", r, c, got, want[r][c])
			}
		}
	}
	if len(tbl.Prov) == 0 || tbl.Prov[0].BBox == nil || tbl.Prov[0].Page != 1 {
		t.Errorf("表格溯源不符: %+v", tbl.Prov)
	}
	footer := doc.Node(root.Children[2])
	if footer.Type != LabelText || footer.Text != "Footer" {
		t.Errorf("末节点应为尾注: %+v", footer)
	}
}

// TestParseOFDMergedCellTable 验证缺失内部边合并的单元格恢复为跨度
// （下方两格合并为 ColSpan=2）。
func TestParseOFDMergedCellTable(t *testing.T) {
	page := `
 <ofd:PathObject ID="2" Boundary="10 30 100 40" LineWidth="0.5" Stroke="true" Fill="false"><ofd:AbbreviatedData>M 0 0 L 100 0 M 0 20 L 100 20 M 0 40 L 100 40 M 0 0 L 0 40 M 100 0 L 100 40 M 50 0 L 50 20</ofd:AbbreviatedData></ofd:PathObject>
 <ofd:TextObject ID="3" Boundary="14 35 30 5"><ofd:TextCode X="0" Y="4">A</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="4" Boundary="64 35 30 5"><ofd:TextCode X="0" Y="4">B</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="5" Boundary="54 55 30 5"><ofd:TextCode X="0" Y="4">C</ofd:TextCode></ofd:TextObject>`
	doc := parseSourceBytes(t, "merge.ofd", buildOFDPageZip(t, page))
	var tbl *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tbl = n.Table
			return false
		}
		return true
	})
	if tbl == nil || tbl.Rows != 2 || tbl.Cols != 2 {
		t.Fatalf("表格未恢复: %+v", tbl)
	}
	if got := tbl.Cells[0][0].Text; got != "A" {
		t.Errorf("上左格 = %q, 期望 A", got)
	}
	if got := tbl.Cells[0][1].Text; got != "B" {
		t.Errorf("上右格 = %q, 期望 B", got)
	}
	c := tbl.Cells[1][0]
	if c.Text != "C" || c.ColSpan != 2 {
		t.Errorf("合并格不符: %+v", c)
	}
	if tbl.Cells[1][1].Text != "" {
		t.Errorf("合并格占位应为空: %+v", tbl.Cells[1])
	}
}

// TestParseOFDReadOrderColumns 验证多栏页面 XYCut 阅读序：
// 跨栏标题 → 左栏逐行 → 右栏逐行。
func TestParseOFDReadOrderColumns(t *testing.T) {
	page := `
 <ofd:TextObject ID="2" Boundary="10 10 190 8"><ofd:TextCode X="0" Y="6">Full Title</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="3" Boundary="10 30 80 5"><ofd:TextCode X="0" Y="4">L1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="4" Boundary="10 40 80 5"><ofd:TextCode X="0" Y="4">L2</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="5" Boundary="10 50 80 5"><ofd:TextCode X="0" Y="4">L3</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="6" Boundary="110 30 80 5"><ofd:TextCode X="0" Y="4">R1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="7" Boundary="110 40 80 5"><ofd:TextCode X="0" Y="4">R2</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="8" Boundary="110 50 80 5"><ofd:TextCode X="0" Y="4">R3</ofd:TextCode></ofd:TextObject>`
	doc := parseSourceBytes(t, "cols.ofd", buildOFDPageZip(t, page))
	nodes := bodyNodes(t, doc)
	var got []string
	for _, n := range nodes {
		if n.Text != "" {
			got = append(got, n.Text)
		}
	}
	want := []string{"Full Title", "L1", "L2", "L3", "R1", "R2", "R3"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("多栏阅读序 = %v, 期望 %v", got, want)
	}
}
