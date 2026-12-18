package owl

// PDF reflow 导出测试：reflow（无版面几何文档的换行/分页/表格格线/
// 列表/代码/图片/降级替代文本）、CJK 子集嵌入往返与体积、WinAnsi
// 高位字符免字体导出、几何路径表格格线。

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"
)

// pdfTestSqueeze 去掉所有空白，便于对折行后的提取文本做包含断言。
func pdfTestSqueeze(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch r {
		case ' ', '\n', '\t', '\r', '\u00a0':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// pdfFlowDoc 构造无版面几何的文档（标题/段落/嵌套列表/代码/表格/
// 图片/公式），小页面强制分页。
func pdfFlowDoc(t *testing.T) (*Document, func(string) ([]byte, error)) {
	t.Helper()
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "flow.pdf", SHA256: "0123456789abcdef"}
	doc.Pages = []Page{{Width: 320, Height: 280}}
	add := func(typ Label, text string) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, typ, text
		doc.AddChild(doc.Root, id)
		return n
	}
	add(LabelTitle, "Flow Title").Level = 1
	add(LabelSectionHeader, "Section One").Level = 2
	add(LabelText, strings.Repeat("This paragraph contains enough words to wrap across multiple lines. ", 8))

	list := doc.NewNode()
	ln := doc.Node(list)
	ln.Layer, ln.Type = LayerBody, LabelGroup
	ln.Group = &Group{Kind: GroupList}
	ln.Attrs = Attrs{"md.ordered": true}
	doc.AddChild(doc.Root, list)
	addItem := func(parent NodeID, text string) NodeID {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelListItem, text
		doc.AddChild(parent, id)
		return id
	}
	first := addItem(list, "First item text that is long enough to wrap onto a second line in the narrow page")
	second := addItem(list, "Second item")
	_ = second
	nested := doc.NewNode()
	nn := doc.Node(nested)
	nn.Layer, nn.Type = LayerBody, LabelGroup
	nn.Group = &Group{Kind: GroupList}
	doc.AddChild(first, nested)
	addItem(nested, "Nested item alpha")

	add(LabelCode, "package main\nfunc main() {\n\tprintln(\"hello world\")\n}")

	tbl := doc.NewNode()
	tn := doc.Node(tbl)
	tn.Layer, tn.Type = LayerBody, LabelTable
	tn.Table = &TableData{Rows: 3, Cols: 3, Cells: [][]Cell{
		{{Text: "Name", Header: true, ColSpan: 2}, {}, {Text: "Value", Header: true}},
		{{Text: "Alpha", RowSpan: 2}, {Text: "Beta"}, {Text: "1"}},
		{{}, {Text: "Gamma"}, {Text: "2"}},
	}}
	doc.AddChild(doc.Root, tbl)
	add(LabelFormula, "E = mc^2")

	// 图片：真实 4×3 PNG；第二张媒体缺失走替代文本降级。
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	for x := 0; x < 4; x++ {
		for y := 0; y < 3; y++ {
			img.Set(x, y, color.RGBA{uint8(x * 60), uint8(y * 80), 200, 255})
		}
	}
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	doc.Media = []Media{
		{Ref: "pic.png", MIMEType: "image/png"},
		{Ref: "missing.png", MIMEType: "image/png"},
	}
	for i, desc := range []string{"figure alt", "missing alt text"} {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type = LayerBody, LabelPicture
		n.Media = &MediaRef{Index: i, Desc: desc}
		doc.AddChild(doc.Root, id)
	}
	src := func(ref string) ([]byte, error) {
		if ref == "pic.png" {
			return pngBuf.Bytes(), nil
		}
		return nil, errors.New("missing")
	}
	return doc, src
}

func TestPDFExportReflow(t *testing.T) {
	doc, src := pdfFlowDoc(t)
	var a, b bytes.Buffer
	if err := PDF(doc, &a, WithMediaSource(src)); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if err := PDF(doc, &b, WithMediaSource(src)); err != nil {
		t.Fatalf("PDF 第二次: %v", err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("两次导出字节不一致")
	}
	out := a.String()
	for _, want := range []string{"/F4", "/F2", " re S", "/Subtype /Image", "/Im1 Do"} {
		if !strings.Contains(out, want) {
			t.Errorf("内容流缺少 %q", want)
		}
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(a.Bytes())))
	if err != nil {
		t.Fatalf("往返解析失败: %v", err)
	}
	if len(back.Pages) < 2 {
		t.Errorf("页数 = %d，期望小页面自动分页（多页）", len(back.Pages))
	}
	got := pdfTestSqueeze(Text(back))
	for _, want := range []string{
		"Flow Title", "Section One", "First item text", "Second item",
		"Nested item alpha", "package main", "func main", `println("hello world")`,
		"Name", "Value", "Alpha", "Beta", "Gamma", "E = mc^2", "missing alt text",
	} {
		if !strings.Contains(got, pdfTestSqueeze(want)) {
			t.Errorf("往返缺少 %q\n文本:\n%s", want, Text(back))
		}
	}
}

// TestPDFExportReflowCJK 中文 reflow + 字体子集嵌入：往返文本完整、
// 子集体积远小于原字体、带 CIDToGIDMap 与 Flate 压缩。
func TestPDFExportReflowCJK(t *testing.T) {
	if _, err := os.Stat(pdfTestFontPath); err != nil {
		t.Skipf("系统字体不可用: %v", err)
	}
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "中文.pdf", SHA256: "abcdef0123456789"}
	add := func(typ Label, text string) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, typ, text
		doc.AddChild(doc.Root, id)
		return n
	}
	add(LabelTitle, "中文文档标题").Level = 1
	add(LabelSectionHeader, "第一节").Level = 2
	add(LabelText, strings.Repeat("这是一个用于验证中文换行与标点避头尾的段落，包含（括号）与句号。", 12))
	lg := doc.NewNode()
	ln := doc.Node(lg)
	ln.Layer, ln.Type = LayerBody, LabelGroup
	ln.Group = &Group{Kind: GroupList}
	ln.Attrs = Attrs{"md.ordered": true}
	doc.AddChild(doc.Root, lg)
	for _, item := range []string{"第一项中文内容", "第二项中文内容"} {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelListItem, item
		doc.AddChild(lg, id)
	}
	add(LabelCode, "// 中文注释\nfmt.Println(\"你好\")")
	tbl := doc.NewNode()
	tn := doc.Node(tbl)
	tn.Layer, tn.Type = LayerBody, LabelTable
	tn.Table = &TableData{Rows: 2, Cols: 2, Cells: [][]Cell{
		{{Text: "名称", Header: true}, {Text: "数值", Header: true}},
		{{Text: "甲"}, {Text: "一百二十三"}},
	}}
	doc.AddChild(doc.Root, tbl)
	add(LabelFormula, "x^2 + y^2 = z^2")

	var buf bytes.Buffer
	if err := PDF(doc, &buf, WithPDFFont(pdfTestFontPath)); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if buf.Len() >= 1<<20 {
		t.Errorf("子集嵌入后体积 %d 字节，期望显著小于原字体（23MB）", buf.Len())
	}
	out := buf.String()
	for _, want := range []string{"/CIDToGIDMap", "/Filter /FlateDecode", "/OWLSUB+Owl"} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q", want)
		}
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("往返解析失败: %v", err)
	}
	got := pdfTestSqueeze(Text(back))
	for _, want := range []string{
		"中文文档标题", "第一节", "这是一个用于验证中文换行与标点避头尾的段落",
		"第一项中文内容", "第二项中文内容", "中文注释", "你好",
		"名称", "数值", "一百二十三", "x^2 + y^2 = z^2",
	} {
		if !strings.Contains(got, pdfTestSqueeze(want)) {
			t.Errorf("往返缺少 %q\n文本:\n%s", want, Text(back))
		}
	}
}

// TestPDFExportWinAnsiHighRunes WinAnsi 高位字符（—/•/… 与弯引号）
// 无需嵌入字体即可导出并往返还原（弯引号读取侧归一为 ASCII 直引号）。
func TestPDFExportWinAnsiHighRunes(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "ansi.pdf"}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer, n.Type, n.Text = LayerBody, LabelText, "Dash — bullet • ellipsis … It’s “quoted”"
	doc.AddChild(doc.Root, id)
	var buf bytes.Buffer
	if err := PDF(doc, &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("往返解析失败: %v", err)
	}
	got := Text(back)
	for _, want := range []string{"—", "•", "…", `It's "quoted"`} {
		if !strings.Contains(got, want) {
			t.Errorf("往返缺少 %q: %q", want, got)
		}
	}
}

// TestPDFExportGeometryTable 带版面几何的表格按 bbox 绘制真格线。
func TestPDFExportGeometryTable(t *testing.T) {
	raw, err := os.ReadFile("testdata/pdf/span-table.pdf")
	if err != nil {
		t.Skipf("夹具不可用: %v", err)
	}
	doc, err := Parse(t.Context(), NewSource("span-table.pdf", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("解析夹具: %v", err)
	}
	var buf bytes.Buffer
	if err := PDF(doc, &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if !strings.Contains(buf.String(), " re S") {
		t.Errorf("几何路径表格未绘制格线")
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("往返解析失败: %v", err)
	}
	got := pdfTestSqueeze(Text(back))
	for _, want := range []string{"A1+B1", "C1", "A2", "B2", "C4"} {
		if !strings.Contains(got, want) {
			t.Errorf("往返缺少 %q\n文本:\n%s", want, Text(back))
		}
	}
}
