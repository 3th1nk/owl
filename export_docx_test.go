package owl

// DOCX 导出测试：往返验证（owl 自身 DOCX 读取器解析导出产物对拍
// 源 IR 语义）、OPC 结构、确定性、媒体内嵌与降级。

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// docxFixture 与 EPUB 夹具同构：标题/段落/列表/表格/公式/图片。
func docxFixture(t *testing.T) (*Document, func(ref string) ([]byte, error)) {
	t.Helper()
	store := &mapStore{files: map[string][]byte{
		"img-0.jpg": append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0xAA}, 32)...),
		"img-1.png": append([]byte{0x89, 'P', 'N', 'G'}, bytes.Repeat([]byte{0xBB}, 32)...),
	}}
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "手册.pdf", SHA256: "0123456789abcdef"}
	mk := func(typ Label, text string) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, typ, text
		doc.AddChild(doc.Root, id)
		return n
	}
	t1 := mk(LabelTitle, "手册")
	t1.Level = 1
	t1.Prov = []Provenance{{Page: 1}}
	mk(LabelSectionHeader, "快速开始").Level = 2
	mk(LabelText, "安装后直接调用。")

	list := doc.NewNode()
	ln := doc.Node(list)
	ln.Layer, ln.Type = LayerBody, LabelGroup
	ln.Group = &Group{Kind: GroupList}
	ln.Attrs = Attrs{"md.ordered": true}
	doc.AddChild(doc.Root, list)
	for _, item := range []string{"步骤甲", "步骤乙"} {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelListItem, item
		doc.AddChild(list, id)
	}

	tbl := doc.NewNode()
	tn := doc.Node(tbl)
	tn.Layer, tn.Type = LayerBody, LabelTable
	tn.Table = &TableData{Rows: 3, Cols: 3, Cells: [][]Cell{
		{{Text: "名称", Header: true, ColSpan: 2}, {}, {Text: "值", Header: true}},
		{{Text: "甲", RowSpan: 2}, {Text: "乙"}, {Text: "1"}},
		{{}, {Text: "丙"}, {Text: "2"}},
	}}
	tn.Prov = []Provenance{{Page: 1}}
	doc.AddChild(doc.Root, tbl)
	f := mk(LabelFormula, `a &\\ b = c`)
	f.Prov = []Provenance{{Page: 2}} // 页边界：导出应在公式块前插分页符

	for i, desc := range []string{"图一", "图二"} {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type = LayerBody, LabelPicture
		n.Media = &MediaRef{Index: i, Desc: desc}
		n.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 60, Y0: 100, X1: 180, Y1: 160}}}
		doc.AddChild(doc.Root, id)
	}
	doc.Pages = []Page{{Width: 400, Height: 300}}
	doc.Media = []Media{
		{Ref: "stored/img-0.jpg", MIMEType: "image/jpeg", Size: 36},
		{Ref: "stored/img-1.png", MIMEType: "image/png", Size: 36},
	}
	return doc, store.mediaSource()
}

// TestDOCXRoundTrip 往返：owl DOCX 读取器解析导出产物，语义对拍
// （标题层级/列表/表格/公式/图片）。
func TestDOCXRoundTrip(t *testing.T) {
	doc, src := docxFixture(t)
	var buf bytes.Buffer
	if err := DOCX(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("手册.docx", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("回读解析失败: %v", err)
	}
	if back.Format != FormatDOCX {
		t.Fatalf("回读格式 %v，期望 docx", back.Format)
	}
	// 语义断言：标题层级、列表、表格、公式、图片。
	var sawTitle, sawList, sawTable, sawFormula, sawPic int
	Walk(back, func(n *Node) bool {
		switch n.Type {
		case LabelTitle:
			sawTitle++
			if n.Level != 1 {
				t.Errorf("标题层级 %d，期望 1", n.Level)
			}
			if n.Text != "手册" {
				t.Errorf("标题文本 %q", n.Text)
			}
		case LabelSectionHeader:
			if n.Level != 2 || n.Text != "快速开始" {
				t.Errorf("小节不符: %q L%d", n.Text, n.Level)
			}
		case LabelListItem:
			sawList++
		case LabelTable:
			sawTable++
			td := n.Table
			if td == nil || td.Rows != 3 || td.Cols != 3 {
				t.Fatalf("表格网格不符: %+v", td)
			}
			if td.Cells[0][0].ColSpan != 2 {
				t.Errorf("gridSpan 往返不符: %+v", td.Cells[0][0])
			}
			if td.Cells[1][0].RowSpan != 2 {
				t.Errorf("vMerge 往返不符: %+v", td.Cells[1][0])
			}
			if td.Cells[1][1].Text != "乙" {
				t.Errorf("单元格文本不符: %q", td.Cells[1][1].Text)
			}
		case LabelText:
			if strings.Contains(n.Text, "$$a") {
				sawFormula++
			}
		case LabelPicture:
			sawPic++
		}
		return true
	})
	if sawTitle != 1 || sawList != 2 || sawTable != 1 || sawFormula != 1 || sawPic != 2 {
		t.Errorf("块计数不符: title=%d list=%d table=%d formula=%d pic=%d", sawTitle, sawList, sawTable, sawFormula, sawPic)
	}
}

// TestDOCXStructure OPC 结构与确定性。
func TestDOCXStructure(t *testing.T) {
	doc, src := docxFixture(t)
	var a, b bytes.Buffer
	if err := DOCX(doc, &a, WithMediaSource(src)); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	if err := DOCX(doc, &b, WithMediaSource(src)); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("两次导出字节不一致")
	}
	zr, err := zip.NewReader(bytes.NewReader(a.Bytes()), int64(a.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	for _, name := range []string{
		"[Content_Types].xml", "_rels/.rels", "word/document.xml",
		"word/_rels/document.xml.rels", "word/styles.xml", "word/numbering.xml",
		"word/media/image1.jpeg", "word/media/image2.png",
	} {
		found := false
		for _, f := range zr.File {
			if f.Name == name {
				found = true
			}
		}
		if !found {
			t.Errorf("缺少条目 %s", name)
		}
	}
	document := string(mustZipFile(zr, "word/document.xml"))
	for _, want := range []string{
		`<w:pStyle w:val="Heading1"/>`, `<w:outlineLvl w:val="0"/>`,
		`<w:numId w:val="1"/>`, `<w:gridSpan`, `<w:tblHeader/>`,
		`r:embed="rId3"`, `<w:br w:type="page"/>`,
	} {
		if !strings.Contains(document, want) {
			t.Errorf("document.xml 缺少 %q", want)
		}
	}
}

// TestDOCXMediaDegraded 媒体读取失败：图片降级替代文本、无死链。
func TestDOCXMediaDegraded(t *testing.T) {
	doc, _ := docxFixture(t)
	var buf bytes.Buffer
	if err := DOCX(doc, &buf); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "word/media/") {
			t.Errorf("读取失败的媒体不应内嵌: %s", f.Name)
		}
	}
	document := string(mustZipFile(zr, "word/document.xml"))
	if strings.Contains(document, "r:embed") {
		t.Errorf("降级后不应残留 blip 引用")
	}
	if !strings.Contains(document, "图一") || !strings.Contains(document, "图二") {
		t.Errorf("降级替代文本缺失")
	}
}
