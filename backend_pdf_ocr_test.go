package owl

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"image"
	"math"
	"testing"
)

// stubOCR implements the OCR interface: records calls and returns fixed text lines.
type stubOCR struct {
	calls int
	imgW  int
	imgH  int
	lines []OCRLine
}

func (s *stubOCR) RecognizePage(_ context.Context, w, h int, _ []uint8) ([]OCRLine, error) {
	s.calls++
	s.imgW, s.imgH = w, h
	return s.lines, nil
}

// buildScanPDF builds a text-less single-page image PDF: 4x4 DeviceGray
// bitmap (FlateDecode), MediaBox 400x200.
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
		t.Fatalf("OCR trigger mismatch: calls=%d img=%dx%d, want 1 call at 4x4", stub.calls, stub.imgW, stub.imgH)
	}

	var got *Node
	Walk(doc, func(n *Node) bool {
		if n.Attrs["pdf.part"] == "ocr" {
			got = n
		}
		return true
	})
	if got == nil {
		t.Fatal("missing pdf.part=ocr node")
	}
	if got.Text != "hello ocr" || got.Layer != LayerBody {
		t.Errorf("node mismatch: text=%q layer=%v", got.Text, got.Layer)
	}
	// Coordinate mapping: pixels (1,1)-(3,3) -> user space X in [100,300], line
	// center Y=100 (page height 200 - center 2 x scale 50); prov BBox is around
	// Y+-Size.
	if got.Prov == nil || got.Prov[0].BBox == nil {
		t.Fatalf("missing provenance: %+v", got.Prov)
	}
	bb := got.Prov[0].BBox
	if bb.X0 != 100 || bb.X1 != 300 {
		t.Errorf("BBox horizontal mismatch: %v", bb)
	}
	if math.Abs(bb.Y0-45) > 0.5 || math.Abs(bb.Y1-155) > 0.5 { // Y=100, Size=100 -> centered 1.1em box [Y-55, Y+55]
		t.Errorf("BBox vertical mismatch: %v", bb)
	}
}

// Pages with a text layer must not trigger OCR.
func TestParsePDFOCRNotTriggeredOnTextPage(t *testing.T) {
	stub := &stubOCR{}
	if _, err := Parse(t.Context(), NewSource("doc.pdf", bytes.NewReader(buildTestPDF(t))), WithOCR(stub)); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 0 {
		t.Errorf("text page triggered OCR (%d calls), want 0", stub.calls)
	}
}

// When no engine is injected, image pages are skipped silently (unchanged behavior).
func TestParsePDFOCRNotConfigured(t *testing.T) {
	if _, err := Parse(t.Context(), NewSource("scan.pdf", bytes.NewReader(buildScanPDF(t)))); err != nil {
		t.Fatalf("Parse: %v", err)
	}
}

// buildCCITTScanPDF builds a scanned PDF with a CCITTFaxDecode 1bpp full-page
// image: 16x2 bitmap, both rows white4 black4 white8 (G4 2D code stream),
// MediaBox 320x40.
func buildCCITTScanPDF(t *testing.T) []byte {
	t.Helper()
	// Row code stream: H + white4 + black4 + V0 (trailing white 8);
	// row 2 = V0 x3 copy. Bit writer: MSB-first (matching the G4 code stream).
	var raw []byte
	var cur byte
	var n int
	put := func(bits, cw int) {
		for i := bits - 1; i >= 0; i-- {
			cur = cur<<1 | byte((cw>>uint(i))&1)
			n++
			if n == 8 {
				raw = append(raw, cur)
				cur, n = 0, 0
			}
		}
	}
	put(3, 0b001)  // H
	put(4, 0b1011) // white 4
	put(3, 0b011)  // black 4
	for i := 0; i < 4; i++ {
		put(1, 0b1) // V0: 1 for row 1 tail + 3 copies for row 2
	}
	if n > 0 {
		raw = append(raw, cur<<(8-uint(n)))
	}

	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dict string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 320 40] /Resources << /XObject << /Im0 5 0 R >> >> /Contents 4 0 R >>`)
	writeStream(4, `<< /Length 8 >>`, []byte("0 0 0 rg\n"))
	imgDict := "<< /Type /XObject /Subtype /Image /Width 16 /Height 2 /ColorSpace /DeviceGray /BitsPerComponent 1 /Filter /CCITTFaxDecode /DecodeParms << /K -1 /Columns 16 >> /Length " + fmt.Sprint(len(raw)) + " >>"
	writeStream(5, imgDict, raw)

	xref := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f\r\n")
	for n := 1; n <= 5; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// A CCITT fax scan page enters the OCR path: 1bpp bitmap expanded to gray by polarity.
func TestParsePDFOCRCCITTScan(t *testing.T) {
	stub := &stubOCR{}
	doc, err := Parse(t.Context(), NewSource("fax.pdf", bytes.NewReader(buildCCITTScanPDF(t))), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 1 {
		t.Fatalf("OCR calls = %d, want 1", stub.calls)
	}
	if stub.imgW != 16 || stub.imgH != 2 {
		t.Errorf("image size = %dx%d, want 16x2", stub.imgW, stub.imgH)
	}
	_ = doc
}

// TestCropRegionMedia: image/chart/seal regions crop into the media store
// with page-unit bboxes; slivers, whole-page regions and non-crop classes are
// skipped; payloads sort by top edge.
func TestCropRegionMedia(t *testing.T) {
	iw, ih := 100, 80
	rgb := make([]uint8, iw*ih*3)
	for i := range rgb {
		rgb[i] = uint8(i % 251)
	}
	regions := []LayoutRegion{
		{Class: "text", Score: 0.9, Box: [4]float64{0, 0, 40, 10}},   // non-crop class
		{Class: "image", Score: 0.9, Box: [4]float64{60, 5, 95, 35}}, // crop, top
		{Class: "seal", Score: 0.9, Box: [4]float64{10, 40, 45, 70}}, // crop, below
		{Class: "chart", Score: 0.9, Box: [4]float64{0, 0, 10, 5}},   // sliver: skipped
		{Class: "image", Score: 0.9, Box: [4]float64{0, 0, 100, 80}}, // whole page: skipped
	}
	store := &mapStore{}
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	pics := cropRegionMedia(doc, t.Context(), store, iw, ih, rgb, regions, 200, 160, 1)
	if len(pics) != 2 {
		t.Fatalf("crops = %d, want 2 (image+seal; text/sliver/whole-page skipped)", len(pics))
	}
	// Sorted by top edge: the image region (top 5px -> 10 page units) precedes the seal (40px -> 80).
	if pics[0].class != "image" || pics[0].bbox.Y0 != 10 || pics[0].bbox.Y1 != 70 || pics[0].bbox.X0 != 120 {
		t.Errorf("image crop mismatch: %+v", pics[0])
	}
	if pics[1].class != "seal" || pics[1].bbox.Y0 != 80 {
		t.Errorf("seal crop mismatch: %+v", pics[1])
	}
	if len(doc.Media) != 2 {
		t.Fatalf("media entries = %d, want 2", len(doc.Media))
	}
	if len(store.files) != 2 {
		t.Fatalf("stored files = %d, want 2: %v", len(store.files), keysOf(store.files))
	}
	// Stored bytes are valid PNGs sized to the region.
	for name, data := range store.files {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s is not a decodable PNG: %v", name, err)
		}
		if cfg.Width < cropRegionMinSide || cfg.Height < cropRegionMinSide {
			t.Errorf("%s crop size %dx%d below the minimum", name, cfg.Width, cfg.Height)
		}
	}
}
