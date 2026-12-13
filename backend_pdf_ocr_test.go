package owl

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"testing"
)

// stubOCR 实现 OCR 接口：记录调用并回填固定文本行。
type stubOCR struct {
	calls int
	imgW  int
	imgH  int
	lines []OCRLine
}

func (s *stubOCR) RecognizePage(w, h int, _ []uint8) ([]OCRLine, error) {
	s.calls++
	s.imgW, s.imgH = w, h
	return s.lines, nil
}

// buildScanPDF 构造无文本层的单页图像 PDF：4×4 DeviceGray 位图
// （FlateDecode），MediaBox 400×200。
func buildScanPDF(t *testing.T) []byte {
	t.Helper()
	pix := []byte{16, 32, 64, 128, 200, 240, 8, 48, 96, 160, 220, 250, 4, 12, 20, 28}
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
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, fmt.Sprintf(dictFmt, len(data)))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] /Resources << /XObject << /Im0 5 0 R >> >> /Contents 4 0 R >>`)
	writeStream(4, `<< /Length %d >>`, []byte("0 0 0 rg\n"))
	writeStream(5, `<< /Type /XObject /Subtype /Image /Width 4 /Height 4 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>`, comp.Bytes())

	xref := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f\r\n")
	for n := 1; n <= 5; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFOCRScanPage(t *testing.T) {
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{1, 1}, {3, 1}, {3, 3}, {1, 3}},
		Text: "hello ocr",
	}}}
	doc, err := Parse(t.Context(), NewSource("scan.pdf", bytes.NewReader(buildScanPDF(t))), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 1 || stub.imgW != 4 || stub.imgH != 4 {
		t.Fatalf("OCR 触发不符: calls=%d img=%dx%d, 期望 1 次 4x4", stub.calls, stub.imgW, stub.imgH)
	}

	var got *Node
	Walk(doc, func(n *Node) bool {
		if n.Attrs["pdf.part"] == "ocr" {
			got = n
		}
		return true
	})
	if got == nil {
		t.Fatal("缺少 pdf.part=ocr 节点")
	}
	if got.Text != "hello ocr" || got.Layer != LayerBody {
		t.Errorf("节点不符: text=%q layer=%v", got.Text, got.Layer)
	}
	// 坐标换算：像素 (1,1)-(3,3) → 用户空间 X∈[100,300]、行中心 Y=100
	// （页高 200 - 中心 2×比例 50），prov BBox 按 Y±Size 附近取值。
	if got.Prov == nil || got.Prov[0].BBox == nil {
		t.Fatalf("溯源缺失: %+v", got.Prov)
	}
	bb := got.Prov[0].BBox
	if bb.X0 != 100 || bb.X1 != 300 {
		t.Errorf("BBox 横向不符: %v", bb)
	}
	if bb.Y0 != 70 || bb.Y1 != 180 { // Y=100，Size=100 → [Y-30, Y+80]
		t.Errorf("BBox 纵向不符: %v", bb)
	}
}

// 有文本层的页面不得触发 OCR。
func TestParsePDFOCRNotTriggeredOnTextPage(t *testing.T) {
	stub := &stubOCR{}
	if _, err := Parse(t.Context(), NewSource("文档.pdf", bytes.NewReader(buildTestPDF(t))), WithOCR(stub)); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 0 {
		t.Errorf("文本页触发了 OCR（%d 次），期望 0 次", stub.calls)
	}
}

// 未注入引擎时图像页静默跳过（与现状行为一致）。
func TestParsePDFOCRNotConfigured(t *testing.T) {
	if _, err := Parse(t.Context(), NewSource("scan.pdf", bytes.NewReader(buildScanPDF(t)))); err != nil {
		t.Fatalf("Parse: %v", err)
	}
}
