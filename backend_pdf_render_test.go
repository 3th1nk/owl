package owl

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"math"
	"testing"
)

// buildRenderTestPDF 构造无文本层、含指定内容流与对象的最小 PDF。
func buildRenderTestPDF(t *testing.T, content, pageExtra string, extraObjs map[int]string) []byte {
	t.Helper()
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
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] `+pageExtra+` /Resources << /XObject << /Im1 5 0 R /Im2 6 0 R >> >> /Contents 4 0 R >>`)
	writeStream(4, `<< /Length %d >>`, []byte(content))
	// 2×2 RGB 图像（红/绿/蓝/白）
	pix := []byte{255, 0, 0, 0, 255, 0, 0, 0, 255, 255, 255, 255}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write(pix)
	zw.Close()
	writeStream(5, `<< /Type /XObject /Subtype /Image /Width 2 /Height 2 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>`, comp.Bytes())
	writeStream(6, `<< /Type /XObject /Subtype /Image /Width 2 /Height 2 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>`, comp.Bytes())
	maxNum := 6
	for n, body := range extraObjs {
		if n > maxNum {
			maxNum = n
		}
		offsets[n] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", n, body)
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \r\n", maxNum+1)
	for n := 1; n <= maxNum; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", maxNum+1, xref)
	return buf.Bytes()
}

// TestParsePDFSingleFullImageKeepsNativePixels 验证规整整页单图仍走原生
// 像素快路径（OCR 收到 2×2 原始图像尺寸，而非 200 DPI 渲染尺寸）。
func TestParsePDFSingleFullImageKeepsNativePixels(t *testing.T) {
	content := "q 200 0 0 100 0 0 cm /Im1 Do Q\n"
	data := buildRenderTestPDF(t, content, "", nil)
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{0, 0}, {2, 0}, {2, 2}, {0, 2}},
		Text: "native",
	}}}
	doc, err := Parse(t.Context(), NewSource("scan.pdf", bytes.NewReader(data)), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 1 || stub.imgW != 2 || stub.imgH != 2 {
		t.Fatalf("整页单图应走原生像素: calls=%d img=%dx%d", stub.calls, stub.imgW, stub.imgH)
	}
	if len(doc.Nodes) == 0 {
		t.Fatalf("无节点")
	}
}

// TestParsePDFMixedPageRenderedOCR 验证图文混排页（图像 + 矢量路径）走整页
// 渲染后 OCR，且像素→页面坐标映射正确（渲染尺寸按 DPI、节点 BBox 位于页内）。
func TestParsePDFMixedPageRenderedOCR(t *testing.T) {
	content := "q 80 0 0 80 0 0 cm /Im1 Do Q 0 0 1 rg 150 10 30 30 re f\n"
	data := buildRenderTestPDF(t, content, "", nil)
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{20, 10}, {120, 10}, {120, 30}, {20, 30}},
		Text: "混排页文本",
	}}}
	doc, err := Parse(t.Context(), NewSource("mixed.pdf", bytes.NewReader(data)),
		WithOCR(stub), WithRenderDPI(72))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 1 {
		t.Fatalf("OCR 调用次数 %d != 1", stub.calls)
	}
	if stub.imgW != 200 || stub.imgH != 100 {
		t.Fatalf("渲染尺寸 %dx%d，期望 200x100（72 DPI）", stub.imgW, stub.imgH)
	}
	var got *Node
	Walk(doc, func(n *Node) bool {
		if n.Text == "混排页文本" {
			got = n
		}
		return true
	})
	if got == nil {
		t.Fatalf("未找到 OCR 行节点")
	}
	if len(got.Prov) == 0 || got.Prov[0].BBox == nil {
		t.Fatalf("OCR 行缺 BBox")
	}
	bb := got.Prov[0].BBox
	// 像素 y=10..30 → 用户空间 y=70..90；行中心 y=80，字号高 20。
	// Prov BBox Y0 = pageH - Y - size*0.3 = 100-80-6 = 14，Y1 = 100-80+16 = 36。
	for name, pair := range map[string][2]float64{
		"X0": {bb.X0, 20}, "X1": {bb.X1, 120}, "Y0": {bb.Y0, 14}, "Y1": {bb.Y1, 36},
	} {
		if math.Abs(pair[0]-pair[1]) > 1.5 {
			t.Fatalf("BBox.%s=%.2f，期望≈%.2f（完整 BBox: %+v）", name, pair[0], pair[1], bb)
		}
	}
}

// TestParsePDFMultiImagePageRenderedOCR 验证多图页（两张图像拼接）不再误取
// 最大单图，而是整页渲染后 OCR。
func TestParsePDFMultiImagePageRenderedOCR(t *testing.T) {
	content := "q 100 0 0 100 0 0 cm /Im1 Do Q q 100 0 0 100 100 0 cm /Im2 Do Q\n"
	data := buildRenderTestPDF(t, content, "", nil)
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{10, 10}, {190, 10}, {190, 30}, {10, 30}},
		Text: "双图拼接页",
	}}}
	doc, err := Parse(t.Context(), NewSource("multi.pdf", bytes.NewReader(data)),
		WithOCR(stub), WithRenderDPI(72))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 1 || stub.imgW != 200 || stub.imgH != 100 {
		t.Fatalf("多图页应整页渲染: calls=%d img=%dx%d", stub.calls, stub.imgW, stub.imgH)
	}
	found := false
	Walk(doc, func(n *Node) bool {
		if n.Text == "双图拼接页" {
			found = true
		}
		return true
	})
	if !found {
		t.Fatalf("未找到 OCR 文本节点")
	}
}

// TestParsePDFRotatedMixedPageRenderedOCR 验证 /Rotate 90 混排页按显示方向
// 渲染（页面显示尺寸交换），OCR 文本坐标映射到显示坐标系并更新 IR 页面尺寸。
func TestParsePDFRotatedMixedPageRenderedOCR(t *testing.T) {
	content := "q 80 0 0 80 0 0 cm /Im1 Do Q 0 0 1 rg 150 10 30 30 re f\n"
	data := buildRenderTestPDF(t, content, "/Rotate 90", nil)
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{10, 10}, {90, 10}, {90, 30}, {10, 30}},
		Text: "旋转混排",
	}}}
	doc, err := Parse(t.Context(), NewSource("rot.pdf", bytes.NewReader(data)),
		WithOCR(stub), WithRenderDPI(72))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.imgW != 100 || stub.imgH != 200 {
		t.Fatalf("旋转页渲染尺寸 %dx%d，期望 100x200（显示方向）", stub.imgW, stub.imgH)
	}
	if len(doc.Pages) != 1 || doc.Pages[0].Width != 100 || doc.Pages[0].Height != 200 {
		t.Fatalf("IR 页面尺寸未随旋转更新: %+v", doc.Pages)
	}
	var got *Node
	Walk(doc, func(n *Node) bool {
		if n.Text == "旋转混排" {
			got = n
		}
		return true
	})
	if got == nil || len(got.Prov) == 0 || got.Prov[0].BBox == nil {
		t.Fatalf("未找到 OCR 行或其 BBox")
	}
	bb := got.Prov[0].BBox
	// 显示页 100x200：像素 y=10..30 → 行中心 y=180，字号 20 →
	// Prov Y0 = 200-180-6 = 14，X0=10，X1=90。
	if math.Abs(bb.X0-10) > 1.5 || math.Abs(bb.X1-90) > 1.5 || math.Abs(bb.Y0-14) > 1.5 || math.Abs(bb.Y1-36) > 1.5 {
		t.Fatalf("旋转页 BBox 映射不对: %+v", bb)
	}
}
