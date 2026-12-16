package owl

// 版面区域 → 公式/行内公式/表格的接线测试（扫描页 PDF 路径与原生图片路径）。
// 用桩件替代 OCR/版面/公式模型，只验证投影口径：节点类型、LaTeX 文本、行
// 剔除范围、行内替换与阅读序。

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// stubTextOCR 在 stubOCR 之上补上区域二次识别能力（行内公式定位用）。
type stubTextOCR struct {
	stubOCR
	text      string                // 区域二次识别返回的文本（缺省）
	textByBox map[[4]float64]string // 按区域框返回不同文本
	textCall  int
}

func (s *stubTextOCR) RecognizeTextRegion(w, h int, rgb []uint8, box [4]float64) (string, error) {
	s.textCall++
	if t, ok := s.textByBox[box]; ok {
		return t, nil
	}
	return s.text, nil
}

// stubLayout 实现 LayoutEngine：返回固定区域。
type stubLayout struct {
	regions []LayoutRegion
	calls   int
}

func (s *stubLayout) RecognizeLayoutPage(w, h int, rgb []uint8) ([]LayoutRegion, error) {
	s.calls++
	return s.regions, nil
}

// stubFormula 实现 FormulaRecognizer：按区域框返回固定 LaTeX。
type stubFormula struct {
	byBox    map[[4]float64]string // 区域框 → LaTeX
	formCall int
}

func (s *stubFormula) RecognizeFormulaRegion(w, h int, rgb []uint8, box [4]float64) (string, error) {
	s.formCall++
	return s.byBox[box], nil
}

// buildScanPDFSize 构造无文本层的单页图像 PDF：iw×ih 灰度位图
// （FlateDecode），MediaBox 400×200。
func buildScanPDFSize(t *testing.T, iw, ih int) []byte {
	t.Helper()
	pix := make([]byte, iw*ih)
	for i := range pix {
		pix[i] = byte(i % 251)
	}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write(pix)
	zw.Close()

	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dictFmt string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\nstream\n%s\nendstream\nendobj\n", num, fmt.Sprintf(dictFmt, len(data)))
		buf.Write(data)
		buf.WriteString("\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] /Resources << /XObject << /Im0 5 0 R >> >> /Contents 4 0 R >>`)
	writeStream(4, `<< /Length %d >>`, []byte("0 0 0 rg\n"))
	// 图像对象（字典随尺寸变，故不进 writeStream）
	offsets[5] = buf.Len()
	fmt.Fprintf(&buf, "5 0 obj\n<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n",
		iw, ih, comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	xref := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f\r\n")
	for n := 1; n <= 5; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// nodesOfType 收集指定类型的节点（文档序）。
func nodesOfType(doc *Document, typ Label) []*Node {
	var out []*Node
	Walk(doc, func(n *Node) bool {
		if n.Type == typ {
			out = append(out, n)
		}
		return true
	})
	return out
}

// TestScanPathFormulaAndInline 扫描页 PDF：版面公式区域出公式节点且区域内行
// 被剔除；行内公式区域把行文本中的公式字符替换为 $LaTeX$。
func TestScanPathFormulaAndInline(t *testing.T) {
	// 整页图 100×50 像素，页面 400×200（比例 4）
	stub := &stubTextOCR{stubOCR: stubOCR{lines: []OCRLine{
		{Poly: [4][2]float64{{10, 8}, {50, 8}, {50, 20}, {10, 20}}, Text: "当x>0时"},
		{Poly: [4][2]float64{{10, 30}, {90, 30}, {90, 40}, {10, 40}}, Text: "分式块"},
	}}, textByBox: map[[4]float64]string{
		{15, 8, 30, 20}: "x>0", // 行内公式区域
		{5, 25, 95, 45}: "1/2", // 独立公式区域
	}}
	layout := &stubLayout{regions: []LayoutRegion{
		// 行内公式区域：落在第一行内
		{Class: "inline_formula", Score: 0.9, Box: [4]float64{15, 8, 30, 20}},
		// 独立公式区域：覆盖第二行
		{Class: "display_formula", Score: 0.9, Box: [4]float64{5, 25, 95, 45}},
	}}
	form := &stubFormula{byBox: map[[4]float64]string{
		{5, 25, 95, 45}: `\frac{1}{2}`,
		{15, 8, 30, 20}: "x>0",
	}}

	doc, err := Parse(t.Context(), NewSource("scan.pdf", bytes.NewReader(buildScanPDFSize(t, 100, 50))),
		WithOCR(stub), WithLayout(layout), WithFormula(form))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// 独立公式节点
	forms := nodesOfType(doc, LabelFormula)
	if len(forms) != 1 {
		t.Fatalf("公式节点数 %d != 1", len(forms))
	}
	if forms[0].Text != `\frac{1}{2}` {
		t.Errorf("公式 LaTeX = %q", forms[0].Text)
	}
	// 公式区域内的行被剔除（"分式块" 不应出现）
	texts := nodesOfType(doc, LabelText)
	if len(texts) != 1 {
		t.Fatalf("正文节点数 %d != 1（公式区域行应被剔除）", len(texts))
	}
	// 行内公式：行文本中的公式字符被替换为 $LaTeX$
	if texts[0].Text != "当$x>0$时" {
		t.Errorf("行内公式替换后文本 = %q, 期望 %q", texts[0].Text, "当$x>0$时")
	}
	// 阅读序：正文行在上、公式块在下（公式区域顶边更低）
	if form.formCall != 2 {
		t.Errorf("公式识别调用 %d 次, 期望 2（独立 + 行内）", form.formCall)
	}
	if stub.textCall != 2 {
		t.Errorf("区域二次识别调用 %d 次, 期望 2（独立公式守卫 + 行内公式定位）", stub.textCall)
	}
	// 节点顺序：文本节点先于公式节点
	first := doc.Node(doc.Node(doc.Root).Children[0])
	second := doc.Node(doc.Node(doc.Root).Children[1])
	if first.Type != LabelText || second.Type != LabelFormula {
		t.Errorf("节点顺序不符: %v → %v", first.Type, second.Type)
	}
}

// TestImagePathLayoutAndInline 原生图片路径：接入版面模型后按区域升级标题，
// 行内公式替换行文本。
func TestImagePathLayoutAndInline(t *testing.T) {
	var buf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 100, 50))
	for y := 0; y < 50; y++ {
		for x := 0; x < 100; x++ {
			img.Set(x, y, color.White)
		}
	}
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	stub := &stubTextOCR{stubOCR: stubOCR{lines: []OCRLine{
		{Poly: [4][2]float64{{10, 5}, {60, 5}, {60, 18}, {10, 18}}, Text: "章节标题"},
		{Poly: [4][2]float64{{10, 25}, {80, 25}, {80, 38}, {10, 38}}, Text: "当x>0时"},
	}}, text: "x>0"}
	layout := &stubLayout{regions: []LayoutRegion{
		{Class: "paragraph_title", Score: 0.9, Box: [4]float64{5, 2, 70, 20}},
		{Class: "inline_formula", Score: 0.9, Box: [4]float64{20, 25, 40, 38}},
	}}
	form := &stubFormula{byBox: map[[4]float64]string{
		{20, 25, 40, 38}: "x>0",
	}}

	doc, err := Parse(t.Context(), NewSource("page.png", bytes.NewReader(buf.Bytes())),
		WithOCR(stub), WithLayout(layout), WithFormula(form))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if layout.calls != 1 {
		t.Fatalf("版面模型调用 %d 次, 期望 1", layout.calls)
	}
	titles := nodesOfType(doc, LabelTitle)
	if len(titles) != 1 || titles[0].Level != 2 {
		t.Fatalf("标题节点不符: %d 个, level=%v", len(titles), titles[0])
	}
	texts := nodesOfType(doc, LabelText)
	if len(texts) != 1 {
		t.Fatalf("正文节点数 %d != 1", len(texts))
	}
	if texts[0].Text != "当$x>0$时" {
		t.Errorf("行内公式替换后文本 = %q", texts[0].Text)
	}
	if texts[0].Attrs["image.part"] != "ocr" {
		t.Errorf("图片路径溯源标记缺失: %v", texts[0].Attrs)
	}
}

// TestScanPathTwoInlineFormulasSameLine 一行含两个行内公式：字符定位不得落进
// 前一个公式已写入的 LaTeX 里（后者须落在其后的位置）。
func TestScanPathTwoInlineFormulasSameLine(t *testing.T) {
	stub := &stubTextOCR{stubOCR: stubOCR{lines: []OCRLine{
		{Poly: [4][2]float64{{10, 8}, {90, 8}, {90, 20}, {10, 20}}, Text: "当x>0且y<1时"},
	}}, textByBox: map[[4]float64]string{
		{15, 8, 30, 20}: "x>0",
		{45, 8, 60, 20}: "y<1",
	}}
	layout := &stubLayout{regions: []LayoutRegion{
		{Class: "inline_formula", Score: 0.9, Box: [4]float64{15, 8, 30, 20}},
		{Class: "inline_formula", Score: 0.9, Box: [4]float64{45, 8, 60, 20}},
	}}
	form := &stubFormula{byBox: map[[4]float64]string{
		{15, 8, 30, 20}: "x>0",
		{45, 8, 60, 20}: "y<1",
	}}

	doc, err := Parse(t.Context(), NewSource("scan.pdf", bytes.NewReader(buildScanPDFSize(t, 100, 50))),
		WithOCR(stub), WithLayout(layout), WithFormula(form))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	texts := nodesOfType(doc, LabelText)
	if len(texts) != 1 {
		t.Fatalf("正文节点数 %d != 1", len(texts))
	}
	// 两个公式各就各位：第二个公式的定位不得落进第一个的 LaTeX 里
	if !strings.Contains(texts[0].Text, "$x>0$") || !strings.Contains(texts[0].Text, "$y<1$") {
		t.Errorf("行内公式文本 = %q, 期望含 $x>0$ 与 $y<1$", texts[0].Text)
	}
	if strings.Index(texts[0].Text, "$y<1$") < strings.Index(texts[0].Text, "$x>0$") {
		t.Errorf("公式顺序错位: %q", texts[0].Text)
	}
}

// TestScanPathLineOutsideRegion 未落在任何版面区域内的行：不得被 0 号区域
// 误认（区域下标缺省 0 会把未匹配行算进首个区域，导致公式/表格行剔除错位）。
func TestScanPathLineOutsideRegion(t *testing.T) {
	stub := &stubTextOCR{stubOCR: stubOCR{lines: []OCRLine{
		{Poly: [4][2]float64{{10, 8}, {50, 8}, {50, 20}, {10, 20}}, Text: "区域外的行"},
		{Poly: [4][2]float64{{10, 30}, {90, 30}, {90, 40}, {10, 40}}, Text: "公式块"},
	}}, textByBox: map[[4]float64]string{
		{5, 25, 95, 45}: "1/2",
	}}
	// 0 号区域是公式区域；第一行不在任何区域内
	layout := &stubLayout{regions: []LayoutRegion{
		{Class: "display_formula", Score: 0.9, Box: [4]float64{5, 25, 95, 45}},
	}}
	form := &stubFormula{byBox: map[[4]float64]string{
		{5, 25, 95, 45}: `\frac{1}{2}`,
	}}

	doc, err := Parse(t.Context(), NewSource("scan.pdf", bytes.NewReader(buildScanPDFSize(t, 100, 50))),
		WithOCR(stub), WithLayout(layout), WithFormula(form))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	texts := nodesOfType(doc, LabelText)
	if len(texts) != 1 {
		t.Fatalf("正文节点数 %d != 1（区域外的行应保留）", len(texts))
	}
	if texts[0].Text != "区域外的行" {
		t.Errorf("文本 = %q, 期望 %q", texts[0].Text, "区域外的行")
	}
}

// TestFormulaConsistent 相容性守卫：公式模型对过小/截断的裁剪图会幻觉出与
// 画面无关的 LaTeX，此时应否决（保留原 OCR 文本）。
func TestFormulaConsistent(t *testing.T) {
	cases := []struct {
		name    string
		ocr, lx string
		wantOK  bool
	}{
		{"一致", "x>0", "x > 0", true},
		{"分式相容", "1/2", `\frac{1}{2}`, true},
		{"带单位相容", "k = 50.1 L mol", `k = 50.1 L mol ^{-1} h ^{-1}`, true},
		{"幻觉否决", "∠MBN=∠a", `= 1 1 \div \square`, false},
		{"参照不足不否决", "BC", `\frac{12}{5}=\frac{5}{DC}`, true},
		{"参照不足不否决(真公式)", "((Xx", `\begin{aligned}{J_{k+1}-J_k}=h(X_{k+1})-h(X_k)`, true},
		{"空 OCR 不否决", "", `x`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formulaConsistent(c.ocr, c.lx); got != c.wantOK {
				t.Errorf("formulaConsistent(%q,%q)=%v 期望 %v", c.ocr, c.lx, got, c.wantOK)
			}
		})
	}
}
