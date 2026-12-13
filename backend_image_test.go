package owl

// 图片格式后端测试：探测→解码→OCR 投影的装配与守卫（stubOCR 复用
// backend_pdf_ocr_test.go 的实现）。

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"golang.org/x/image/bmp"
)

// buildTestImage 构造 8×4 白底测试图并按格式编码。
func buildTestImage(t *testing.T, encode func(*bytes.Buffer, image.Image) error) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.White)
		}
	}
	img.Set(3, 2, color.Black)
	var buf bytes.Buffer
	if err := encode(&buf, img); err != nil {
		t.Fatalf("编码: %v", err)
	}
	return buf.Bytes()
}

func TestParseImage(t *testing.T) {
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{1, 1}, {7, 1}, {7, 3}, {1, 3}},
		Text: "hello image",
	}}}
	data := buildTestImage(t, func(b *bytes.Buffer, img image.Image) error { return png.Encode(b, img) })
	doc, err := Parse(t.Context(), NewSource("scan.png", bytes.NewReader(data)), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Format != FormatImage {
		t.Errorf("Format = %q, 期望 image", doc.Format)
	}
	if doc.Source.MIME != "image/png" {
		t.Errorf("MIME = %q, 期望 image/png", doc.Source.MIME)
	}
	if stub.calls != 1 || stub.imgW != 8 || stub.imgH != 4 {
		t.Fatalf("OCR 触发不符: calls=%d img=%dx%d, 期望 1 次 8x4", stub.calls, stub.imgW, stub.imgH)
	}
	if len(doc.Pages) != 1 || doc.Pages[0].Width != 8 || doc.Pages[0].Height != 4 {
		t.Fatalf("页面不符: %+v", doc.Pages)
	}

	var got *Node
	Walk(doc, func(n *Node) bool {
		if n.Attrs["image.part"] == "ocr" {
			got = n
		}
		return true
	})
	if got == nil {
		t.Fatal("缺少 image.part=ocr 节点")
	}
	if got.Text != "hello image" || got.Layer != LayerBody {
		t.Errorf("节点不符: text=%q layer=%v", got.Text, got.Layer)
	}
	if got.Prov == nil || got.Prov[0].BBox == nil {
		t.Fatalf("溯源缺失: %+v", got.Prov)
	}
	bb := got.Prov[0].BBox
	if bb.X0 != 1 || bb.Y0 != 1 || bb.X1 != 7 || bb.Y1 != 3 {
		t.Errorf("BBox 不符(像素坐标): %v", bb)
	}
	if got.Prov[0].Page != 1 {
		t.Errorf("Page = %d, 期望 1", got.Prov[0].Page)
	}
}

// MIME 按实际子格式回填:BMP 编码的输入报 image/bmp。
func TestParseImageMIMEBMP(t *testing.T) {
	stub := &stubOCR{}
	data := buildTestImage(t, func(b *bytes.Buffer, img image.Image) error { return bmp.Encode(b, img) })
	doc, err := Parse(t.Context(), NewSource("scan.bmp", bytes.NewReader(data)), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Source.MIME != "image/bmp" {
		t.Errorf("MIME = %q, 期望 image/bmp", doc.Source.MIME)
	}
}

// 未注入 OCR 引擎:整份内容即图像,报错而非静默空文档。
func TestParseImageNotConfigured(t *testing.T) {
	data := buildTestImage(t, func(b *bytes.Buffer, img image.Image) error { return png.Encode(b, img) })
	if _, err := Parse(t.Context(), NewSource("scan.png", bytes.NewReader(data))); err == nil {
		t.Fatal("未注入 OCR 应报错")
	}
}

// 扩展名是图片但内容解码失败:报解码错误。
func TestParseImageBadData(t *testing.T) {
	if _, err := Parse(t.Context(), NewSource("x.png", bytes.NewReader([]byte("这不是图片"))), WithOCR(&stubOCR{})); err == nil {
		t.Fatal("解码失败应报错")
	}
}
