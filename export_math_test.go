package owl

// 根包侧公式导出测试：MathML 渲染形态、DOCX 公式 OMML 内嵌回读
// （升级为 LabelFormula）、HTML/EPUB MathML 内嵌与降级。

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// TestDOCXFormulaOMMLRoundTrip DOCX 导出公式为 OMML，owl 读方向回读
// 升级为 LabelFormula 且文本还原（reader 符号为 Unicode 形态）。
func TestDOCXFormulaOMMLRoundTrip(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "math.pdf", SHA256: "aabb"}
	f := doc.NewNode()
	fn := doc.Node(f)
	fn.Layer, fn.Type, fn.Text = LayerBody, LabelFormula, `\frac{a}{b}+\alpha`
	fn.Prov = []Provenance{{Page: 1}}
	doc.AddChild(doc.Root, f)

	var buf bytes.Buffer
	if err := DOCX(doc, &buf); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("math.docx", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("回读解析失败: %v", err)
	}
	formulas := 0
	Walk(back, func(n *Node) bool {
		if n.Type == LabelFormula {
			formulas++
			if n.Text != `\frac{a}{b}+\alpha` { // reader 输出规范形态为宏
				t.Errorf("公式往返不符: %q（reader 符号为 Unicode 形态）", n.Text)
			}
		}
		return true
	})
	if formulas != 1 {
		t.Errorf("公式块 %d 个，期望 1", formulas)
	}
}

// TestHTMLFormulaMathML HTML 导出公式为 MathML（解析失败降级原文）。
func TestHTMLFormulaMathML(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "m"}
	mk := func(text string) {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelFormula, text
		doc.AddChild(doc.Root, id)
	}
	mk(`\frac{a}{b}`)
	mk(`{未闭合`)
	out := HTML(doc)
	if !strings.Contains(out, `<math xmlns="http://www.w3.org/1998/Math/MathML">`) {
		t.Errorf("HTML 缺少 MathML:\n%s", out)
	}
	if !strings.Contains(out, "<mfrac><mrow>") {
		t.Errorf("HTML 缺少 mfrac")
	}
	if !strings.Contains(out, "$${未闭合$$") {
		t.Errorf("解析失败公式应降级为原文")
	}
	// EPUB 同通道：MathML 片段进 content.xhtml（zip 条目 deflate 压缩，
	// 须解压后查——对压缩字节找明文是假阴性）。
	var buf bytes.Buffer
	if err := EPUB(doc, &buf); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	content := string(mustZipFile(zr, "OEBPS/content.xhtml"))
	if !strings.Contains(content, "<mfrac><mrow>") {
		t.Errorf("EPUB 缺少 MathML:\n%s", content)
	}
}

// TestLatexToMathMLExported 公开入口基础形态（mn/mi/msup 分标签）。
func TestLatexToMathMLExported(t *testing.T) {
	mml := LatexToMathML(`x^{2}`)
	if !strings.Contains(mml, "<msup>") || !strings.Contains(mml, "<mi>x</mi>") || !strings.Contains(mml, "<mn>2</mn>") {
		t.Errorf("MathML 形态不符: %s", mml)
	}
	if LatexToMathML(`\frac`) != "" {
		t.Errorf("非法输入应返回空串")
	}
}
