package owl

// PDF reflow export tests: reflow (wrapping/pagination/table grid lines/
// lists/code/images/degraded alt text for documents without page geometry),
// CJK subset embedding round-trip and size, WinAnsi high-byte characters
// exported without a font, and grid lines for geometry-path tables.

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// pdfTestSqueeze strips all whitespace to allow contains assertions on
// extracted text after wrapping.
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

// pdfTestStreams concatenates the decoded content streams of all pages in a
// generated PDF, via owl's own syntax parser (content-stream token assertions
// run on decompressed data; doubles as a parse check of the output).
func pdfTestStreams(t *testing.T, pdf []byte) string {
	t.Helper()
	sd, err := syntax.Open(pdf, syntax.DefaultLimits())
	if err != nil {
		t.Fatalf("syntax open: %v", err)
	}
	pagesDict, ok := sd.Resolve(sd.Root().Get("Pages")).(*syntax.Dict)
	if !ok {
		t.Fatalf("missing page tree")
	}
	var b strings.Builder
	for _, pd := range collectPages(sd, pagesDict, 0) {
		stm, ok := sd.Resolve(pd.Get("Contents")).(*syntax.Stream)
		if !ok {
			continue
		}
		if data := sd.ReadStreamData(stm); data != nil {
			b.Write(data)
		}
	}
	return b.String()
}

// pdfFlowDoc builds a document without page geometry (title/paragraph/
// nested list/code/table/image/formula); a small page forces pagination.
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

	// Images: real 4x3 PNG; the second media entry is missing and uses alt-text fallback.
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
		t.Fatalf("second PDF export: %v", err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("two exports differ in bytes")
	}
	out := a.String()
	for _, want := range []string{"/F4", "/F2", "/Subtype /Image"} {
		if !strings.Contains(out, want) {
			t.Errorf("object dictionaries missing %q", want)
		}
	}
	streams := pdfTestStreams(t, a.Bytes())
	for _, want := range []string{" re S", "/Im1 Do"} {
		if !strings.Contains(streams, want) {
			t.Errorf("content stream missing %q", want)
		}
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(a.Bytes())))
	if err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
	if len(back.Pages) < 2 {
		t.Errorf("page count = %d, want multiple pages from automatic pagination on a small page", len(back.Pages))
	}
	got := pdfTestSqueeze(Text(back))
	for _, want := range []string{
		"Flow Title", "Section One", "First item text", "Second item",
		"Nested item alpha", "package main", "func main", `println("hello world")`,
		"Name", "Value", "Alpha", "Beta", "Gamma", "E = mc^2", "missing alt text",
	} {
		if !strings.Contains(got, pdfTestSqueeze(want)) {
			t.Errorf("round-trip missing %q\ntext:\n%s", want, Text(back))
		}
	}
}

// TestPDFExportReflowCJK: Chinese reflow + font subset embedding --
// round-trip text complete, subset size far smaller than the original font,
// with CIDToGIDMap and Flate compression.
func TestPDFExportReflowCJK(t *testing.T) {
	if _, err := os.Stat(pdfTestFontPath); err != nil {
		t.Skipf("system font unavailable: %v", err)
	}
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "cn.pdf", SHA256: "abcdef0123456789"}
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
		t.Errorf("subset-embedded size %d bytes, want far smaller than original font (23MB)", buf.Len())
	}
	out := buf.String()
	for _, want := range []string{"/CIDToGIDMap", "/Filter /FlateDecode", "/OWLSUB+Owl"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q", want)
		}
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
	got := pdfTestSqueeze(Text(back))
	for _, want := range []string{
		"中文文档标题", "第一节", "这是一个用于验证中文换行与标点避头尾的段落",
		"第一项中文内容", "第二项中文内容", "中文注释", "你好",
		"名称", "数值", "一百二十三", "x^2 + y^2 = z^2",
	} {
		if !strings.Contains(got, pdfTestSqueeze(want)) {
			t.Errorf("round-trip missing %q\ntext:\n%s", want, Text(back))
		}
	}
}

// TestPDFExportWinAnsiHighRunes: WinAnsi high-byte characters (dash, bullet,
// ellipsis, and curly quotes) export without embedding a font and round-trip
// (curly quotes normalize to ASCII straight quotes on the read side).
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
		t.Fatalf("round-trip parse failed: %v", err)
	}
	got := Text(back)
	for _, want := range []string{"—", "•", "…", `It's "quoted"`} {
		if !strings.Contains(got, want) {
			t.Errorf("round-trip missing %q: %q", want, got)
		}
	}
}

// TestPDFExportGeometryTable: a table with page geometry draws real grid
// lines from its bbox.
func TestPDFExportGeometryTable(t *testing.T) {
	raw, err := os.ReadFile("testdata/pdf/span-table.pdf")
	if err != nil {
		t.Skipf("fixture unavailable: %v", err)
	}
	doc, err := Parse(t.Context(), NewSource("span-table.pdf", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	var buf bytes.Buffer
	if err := PDF(doc, &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if !strings.Contains(pdfTestStreams(t, buf.Bytes()), " re S") {
		t.Errorf("geometry-path table did not draw grid lines")
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
	got := pdfTestSqueeze(Text(back))
	for _, want := range []string{"A1+B1", "C1", "A2", "B2", "C4"} {
		if !strings.Contains(got, want) {
			t.Errorf("round-trip missing %q\ntext:\n%s", want, Text(back))
		}
	}
}
