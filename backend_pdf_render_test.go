package owl

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"math"
	"testing"
)

// buildRenderTestPDF builds a minimal text-less PDF with the given content stream and objects.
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
	// 2x2 RGB image (red/green/blue/white)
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

// TestParsePDFSingleFullImageKeepsNativePixels verifies a regular single
// full-page image still takes the native-pixel fast path (OCR receives 2x2
// original image size, not the 200 DPI rendered size).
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
		t.Fatalf("single full-page image should use native pixels: calls=%d img=%dx%d", stub.calls, stub.imgW, stub.imgH)
	}
	if len(doc.Nodes) == 0 {
		t.Fatalf("no nodes")
	}
}

// TestParsePDFMixedPageRenderedOCR verifies a mixed text/image page (image +
// vector path) renders the whole page before OCR and maps pixels->page
// coordinates correctly (render size by DPI, node BBox within page).
func TestParsePDFMixedPageRenderedOCR(t *testing.T) {
	content := "q 80 0 0 80 0 0 cm /Im1 Do Q 0 0 1 rg 150 10 30 30 re f\n"
	data := buildRenderTestPDF(t, content, "", nil)
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{20, 10}, {120, 10}, {120, 30}, {20, 30}},
		Text: "mixed page text",
	}}}
	doc, err := Parse(t.Context(), NewSource("mixed.pdf", bytes.NewReader(data)),
		WithOCR(stub), WithRenderDPI(72))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 1 {
		t.Fatalf("OCR calls = %d, want 1", stub.calls)
	}
	if stub.imgW != 200 || stub.imgH != 100 {
		t.Fatalf("rendered size = %dx%d, want 200x100 (72 DPI)", stub.imgW, stub.imgH)
	}
	var got *Node
	Walk(doc, func(n *Node) bool {
		if n.Text == "mixed page text" {
			got = n
		}
		return true
	})
	if got == nil {
		t.Fatalf("OCR line node not found")
	}
	if len(got.Prov) == 0 || got.Prov[0].BBox == nil {
		t.Fatalf("OCR line missing BBox")
	}
	bb := got.Prov[0].BBox
	// Pixels y=10..30 -> user space y=70..90; OCR lines carry the center Y=80
	// and font height 20, so the 1.1em box is centered at 80: [100-80-11, 100-80+11].
	for name, pair := range map[string][2]float64{
		"X0": {bb.X0, 20}, "X1": {bb.X1, 120}, "Y0": {bb.Y0, 9}, "Y1": {bb.Y1, 31},
	} {
		if math.Abs(pair[0]-pair[1]) > 1.5 {
			t.Fatalf("BBox.%s=%.2f, want ~%.2f (full BBox: %+v)", name, pair[0], pair[1], bb)
		}
	}
}

// TestParsePDFMultiImagePageRenderedOCR verifies a multi-image page (two
// stitched images) no longer picks the largest single image, but renders the
// whole page before OCR.
func TestParsePDFMultiImagePageRenderedOCR(t *testing.T) {
	content := "q 100 0 0 100 0 0 cm /Im1 Do Q q 100 0 0 100 100 0 cm /Im2 Do Q\n"
	data := buildRenderTestPDF(t, content, "", nil)
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{10, 10}, {190, 10}, {190, 30}, {10, 30}},
		Text: "stitched image page",
	}}}
	doc, err := Parse(t.Context(), NewSource("multi.pdf", bytes.NewReader(data)),
		WithOCR(stub), WithRenderDPI(72))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 1 || stub.imgW != 200 || stub.imgH != 100 {
		t.Fatalf("multi-image page should render the full page: calls=%d img=%dx%d", stub.calls, stub.imgW, stub.imgH)
	}
	found := false
	Walk(doc, func(n *Node) bool {
		if n.Text == "stitched image page" {
			found = true
		}
		return true
	})
	if !found {
		t.Fatalf("OCR text node not found")
	}
}

// TestParsePDFRotatedMixedPageRenderedOCR verifies a /Rotate 90 mixed page
// renders in display orientation (display dimensions swapped), OCR text
// coordinates map to the display coordinate system, and IR page size is updated.
func TestParsePDFRotatedMixedPageRenderedOCR(t *testing.T) {
	content := "q 80 0 0 80 0 0 cm /Im1 Do Q 0 0 1 rg 150 10 30 30 re f\n"
	data := buildRenderTestPDF(t, content, "/Rotate 90", nil)
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{10, 10}, {90, 10}, {90, 30}, {10, 30}},
		Text: "rotated mixed page",
	}}}
	doc, err := Parse(t.Context(), NewSource("rot.pdf", bytes.NewReader(data)),
		WithOCR(stub), WithRenderDPI(72))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.imgW != 100 || stub.imgH != 200 {
		t.Fatalf("rotated page rendered size = %dx%d, want 100x200 (display orientation)", stub.imgW, stub.imgH)
	}
	if len(doc.Pages) != 1 || doc.Pages[0].Width != 100 || doc.Pages[0].Height != 200 {
		t.Fatalf("IR page size not updated for rotation: %+v", doc.Pages)
	}
	var got *Node
	Walk(doc, func(n *Node) bool {
		if n.Text == "rotated mixed page" {
			got = n
		}
		return true
	})
	if got == nil || len(got.Prov) == 0 || got.Prov[0].BBox == nil {
		t.Fatalf("OCR line or its BBox not found")
	}
	bb := got.Prov[0].BBox
	// Display page 100x200: pixels y=10..30 -> line center y=180, font size 20 ->
	// centered 1.1em box Y0 = 200-180-11 = 9, Y1 = 31, X0=10, X1=90.
	if math.Abs(bb.X0-10) > 1.5 || math.Abs(bb.X1-90) > 1.5 || math.Abs(bb.Y0-9) > 1.5 || math.Abs(bb.Y1-31) > 1.5 {
		t.Fatalf("rotated page BBox mapping wrong: %+v", bb)
	}
}
