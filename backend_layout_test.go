package owl

// Wiring tests for layout regions -> formulas/inline formulas/tables (scanned-page
// PDF path and native image path). Stubs replace the OCR/layout/formula models to
// verify only the projection conventions: node types, LaTeX text, line exclusion
// ranges, inline replacement, and reading order.

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// stubTextOCR adds region re-recognition to stubOCR (used for inline-formula localization).
type stubTextOCR struct {
	stubOCR
	text      string                // text returned by region re-recognition (default)
	textByBox map[[4]float64]string // return different text by region box
	textCall  int
}

func (s *stubTextOCR) RecognizeTextRegion(w, h int, rgb []uint8, box [4]float64) (string, error) {
	s.textCall++
	if t, ok := s.textByBox[box]; ok {
		return t, nil
	}
	return s.text, nil
}

// stubLayout implements LayoutEngine: returns fixed regions.
type stubLayout struct {
	regions []LayoutRegion
	calls   int
}

func (s *stubLayout) RecognizeLayoutPage(_ context.Context, w, h int, rgb []uint8) ([]LayoutRegion, error) {
	s.calls++
	return s.regions, nil
}

// stubFormula implements FormulaRecognizer: returns fixed LaTeX per region box.
type stubFormula struct {
	byBox    map[[4]float64]string // region box -> LaTeX
	formCall int
}

func (s *stubFormula) RecognizeFormulaRegion(w, h int, rgb []uint8, box [4]float64) (string, error) {
	s.formCall++
	return s.byBox[box], nil
}

// buildScanPDFSize builds a single-page image PDF with no text layer: an iw x ih
// grayscale bitmap (FlateDecode), MediaBox 400x200.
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
	// Image object (dictionary varies with dimensions, so not via writeStream)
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

// nodesOfType collects nodes of the given type (document order).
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

// TestScanPathFormulaAndInline scanned-page PDF: layout formula regions emit
// formula nodes and lines inside the region are excluded; inline formula regions
// replace formula text in line text with $LaTeX$.
func TestScanPathFormulaAndInline(t *testing.T) {
	// Full-page image 100x50 pixels, page 400x200 (scale 4)
	stub := &stubTextOCR{stubOCR: stubOCR{lines: []OCRLine{
		{Poly: [4][2]float64{{10, 8}, {50, 8}, {50, 20}, {10, 20}}, Text: "when x>0"},
		{Poly: [4][2]float64{{10, 30}, {90, 30}, {90, 40}, {10, 40}}, Text: "fraction block"},
	}}, textByBox: map[[4]float64]string{
		{15, 8, 30, 20}: "x>0", // inline formula region
		{5, 25, 95, 45}: "1/2", // display formula region
	}}
	layout := &stubLayout{regions: []LayoutRegion{
		// Inline formula region: falls within the first line
		{Class: "inline_formula", Score: 0.9, Box: [4]float64{15, 8, 30, 20}},
		// Display formula region: covers the second line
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
	// Display formula node
	forms := nodesOfType(doc, LabelFormula)
	if len(forms) != 1 {
		t.Fatalf("formula node count %d != 1", len(forms))
	}
	if forms[0].Text != `\frac{1}{2}` {
		t.Errorf("formula LaTeX = %q", forms[0].Text)
	}
	// Lines inside the formula region are excluded (the second line's text should not appear)
	texts := nodesOfType(doc, LabelText)
	if len(texts) != 1 {
		t.Fatalf("body node count %d != 1 (lines inside formula region should be excluded)", len(texts))
	}
	// Inline formula: formula text in the line is replaced with $LaTeX$
	if texts[0].Text != "when $x>0$" {
		t.Errorf("text after inline formula replacement = %q, want %q", texts[0].Text, "when $x>0$")
	}
	// Reading order: body line above, formula block below (the formula region's top edge is lower)
	if form.formCall != 2 {
		t.Errorf("formula recognition calls = %d, want 2 (display + inline)", form.formCall)
	}
	if stub.textCall != 2 {
		t.Errorf("region re-recognition calls = %d, want 2 (display formula guard + inline formula localization)", stub.textCall)
	}
	// Node order: text node before formula node
	first := doc.Node(doc.Node(doc.Root).Children[0])
	second := doc.Node(doc.Node(doc.Root).Children[1])
	if first.Type != LabelText || second.Type != LabelFormula {
		t.Errorf("node order mismatch: %v -> %v", first.Type, second.Type)
	}
}

// TestImagePathLayoutAndInline native image path: with the layout model attached,
// regions upgrade headings and inline formulas replace line text.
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
		{Poly: [4][2]float64{{10, 5}, {60, 5}, {60, 18}, {10, 18}}, Text: "Section Title"},
		{Poly: [4][2]float64{{10, 25}, {80, 25}, {80, 38}, {10, 38}}, Text: "when x>0"},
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
		t.Fatalf("layout model calls = %d, want 1", layout.calls)
	}
	titles := nodesOfType(doc, LabelTitle)
	if len(titles) != 1 || titles[0].Level != 2 {
		t.Fatalf("title node mismatch: %d nodes, level=%v", len(titles), titles[0])
	}
	texts := nodesOfType(doc, LabelText)
	if len(texts) != 1 {
		t.Fatalf("body node count %d != 1", len(texts))
	}
	if texts[0].Text != "when $x>0$" {
		t.Errorf("text after inline formula replacement = %q", texts[0].Text)
	}
	if texts[0].Attrs["image.part"] != "ocr" {
		t.Errorf("image path provenance marker missing: %v", texts[0].Attrs)
	}
}

// TestScanPathTwoInlineFormulasSameLine one line contains two inline formulas:
// character localization must not land inside the LaTeX already written for the
// previous formula (the latter must land after it).
func TestScanPathTwoInlineFormulasSameLine(t *testing.T) {
	stub := &stubTextOCR{stubOCR: stubOCR{lines: []OCRLine{
		{Poly: [4][2]float64{{10, 8}, {90, 8}, {90, 20}, {10, 20}}, Text: "when x>0 and y<1"},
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
		t.Fatalf("body node count %d != 1", len(texts))
	}
	// Each formula in its own position: the second formula's position must not land inside the first formula's LaTeX
	if !strings.Contains(texts[0].Text, "$x>0$") || !strings.Contains(texts[0].Text, "$y<1$") {
		t.Errorf("inline formula text = %q, want $x>0$ and $y<1$", texts[0].Text)
	}
	if strings.Index(texts[0].Text, "$y<1$") < strings.Index(texts[0].Text, "$x>0$") {
		t.Errorf("formula order wrong: %q", texts[0].Text)
	}
}

// TestScanPathLineOutsideRegion lines not inside any layout region: must not be
// misattributed to region 0 (a default region index of 0 would count unmatched
// lines into the first region, misaligning formula/table line exclusion).
func TestScanPathLineOutsideRegion(t *testing.T) {
	stub := &stubTextOCR{stubOCR: stubOCR{lines: []OCRLine{
		{Poly: [4][2]float64{{10, 8}, {50, 8}, {50, 20}, {10, 20}}, Text: "line outside region"},
		{Poly: [4][2]float64{{10, 30}, {90, 30}, {90, 40}, {10, 40}}, Text: "formula block"},
	}}, textByBox: map[[4]float64]string{
		{5, 25, 95, 45}: "1/2",
	}}
	// Region 0 is a formula region; the first line is not inside any region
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
		t.Fatalf("body node count %d != 1 (line outside region should be kept)", len(texts))
	}
	if texts[0].Text != "line outside region" {
		t.Errorf("text = %q, want %q", texts[0].Text, "line outside region")
	}
}

// TestScanPathLineOutsideRegionKeepsReadingOrder a line outside every region
// (a stray label just beyond a region box) keeps body class and is ordered
// with its nearest region: the model's reading order still applies to the page.
func TestScanPathLineOutsideRegionKeepsReadingOrder(t *testing.T) {
	stub := &stubOCR{lines: []OCRLine{
		{Poly: [4][2]float64{{10, 8}, {50, 8}, {50, 20}, {10, 20}}, Text: "in A"},
		{Poly: [4][2]float64{{10, 30}, {90, 30}, {90, 40}, {10, 40}}, Text: "in B"},
		{Poly: [4][2]float64{{96, 30}, {99, 30}, {99, 40}, {96, 40}}, Text: "stray label"}, // 1 px right of region B
	}}
	// Region B reads first (OrderA 0), region A second.
	layout := &stubLayout{regions: []LayoutRegion{
		{Class: "text", Score: 0.9, Box: [4]float64{5, 5, 95, 20}, OrderA: 1},
		{Class: "text", Score: 0.9, Box: [4]float64{5, 30, 95, 45}, OrderA: 0},
	}}
	doc, err := Parse(t.Context(), NewSource("scan.pdf", bytes.NewReader(buildScanPDFSize(t, 100, 50))),
		WithOCR(stub), WithLayout(layout))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	texts := nodesOfType(doc, LabelText)
	want := []string{"in B", "stray label", "in A"}
	if len(texts) != len(want) {
		t.Fatalf("body nodes = %d, want %d", len(texts), len(want))
	}
	for i, w := range want {
		if texts[i].Text != w {
			t.Errorf("body node %d = %q, want %q", i, texts[i].Text, w)
		}
	}
	if _, ok := texts[1].Attrs["layout.class"]; ok {
		t.Errorf("stray label must keep the body class, got %v", texts[1].Attrs)
	}
	if texts[0].Attrs["layout.class"] != "text" {
		t.Errorf("covered line lost its layout class: %v", texts[0].Attrs)
	}
}

// TestFormulaConsistent consistency guard: on overly small/truncated crops the
// formula model can hallucinate LaTeX unrelated to the image; in that case reject
// it (keep the original OCR text).
func TestFormulaConsistent(t *testing.T) {
	cases := []struct {
		name    string
		ocr, lx string
		wantOK  bool
	}{
		{"consistent", "x>0", "x > 0", true},
		{"fraction compatible", "1/2", `\frac{1}{2}`, true},
		{"unit compatible", "k = 50.1 L mol", `k = 50.1 L mol ^{-1} h ^{-1}`, true},
		{"hallucination rejected", "∠MBN=∠a", `= 1 1 \div \square`, false},
		{"insufficient reference not rejected", "BC", `\frac{12}{5}=\frac{5}{DC}`, true},
		{"insufficient reference not rejected (real formula)", "((Xx", `\begin{aligned}{J_{k+1}-J_k}=h(X_{k+1})-h(X_k)`, true},
		{"empty OCR not rejected", "", `x`, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formulaConsistent(c.ocr, c.lx); got != c.wantOK {
				t.Errorf("formulaConsistent(%q,%q)=%v, want %v", c.ocr, c.lx, got, c.wantOK)
			}
		})
	}
}

// TestScanPathQuadRouting quad-predicting layout models route lines by
// point-in-quadrilateral: a line whose centroid lies inside the region AABB but
// outside the quad itself is not routed to the region.
func TestScanPathQuadRouting(t *testing.T) {
	stub := &stubOCR{lines: []OCRLine{
		{Poly: [4][2]float64{{10, 8}, {30, 8}, {30, 20}, {10, 20}}, Text: "inside"},  // centroid (20,14): inside the quad
		{Poly: [4][2]float64{{30, 8}, {50, 8}, {50, 20}, {30, 20}}, Text: "outside"}, // centroid (40,14): in the AABB, outside the quad
	}}
	layout := &stubLayout{regions: []LayoutRegion{
		// Wedge-shaped quad: wide at the top, tapering down-left; its AABB is
		// (10,8)-(50,18) and covers both line centroids.
		{Class: "paragraph_title", Score: 0.9,
			Box:  [4]float64{10, 8, 50, 18},
			Poly: [4][2]float64{{10, 8}, {50, 8}, {50, 10}, {10, 18}}},
	}}
	doc, err := Parse(t.Context(), NewSource("scan.pdf", bytes.NewReader(buildScanPDFSize(t, 100, 50))),
		WithOCR(stub), WithLayout(layout))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	titles := nodesOfType(doc, LabelTitle)
	if len(titles) != 1 || titles[0].Level != 2 || titles[0].Text != "inside" {
		t.Fatalf("title nodes = %d, want 1 (inside): %+v", len(titles), titles)
	}
	texts := nodesOfType(doc, LabelText)
	if len(texts) != 1 || texts[0].Text != "outside" {
		t.Fatalf("body nodes = %d, want 1 (outside)", len(texts))
	}
}

// buildDigitalLayoutPDF builds a single-page text PDF (digital, no images):
// an 18pt title at 72,700, a 12pt line at 72,660 and a 10pt body line at
// 72,600 on a 612x792 MediaBox.
func buildDigitalLayoutPDF(t *testing.T) []byte {
	t.Helper()
	content := "BT /F1 18 Tf 72 700 Td (Model Title) Tj ET\n" +
		"BT /F1 12 Tf 72 660 Td (Layout Section) Tj ET\n" +
		"BT /F1 10 Tf 72 600 Td (Regular body text line) Tj ET\n"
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
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding /BaseFont /Helvetica >>`)
	writeStream(5, `<< /Length %d >>`, []byte(content))
	xref := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f\r\n")
	for n := 1; n <= 5; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFDigitalPageLayout verifies the digital-page layout path: with
// WithLayout injected (no OCR), page lines route through the layout model in
// rendered image pixels; doc_title/paragraph_title regions promote titles
// without touching the body line.
func TestPDFDigitalPageLayout(t *testing.T) {
	// Page rendered at 200 dpi: 612x792pt -> 1700x2200px; line image-y bands:
	// title (700pt -> ~255), section (660pt -> ~367), body (600pt -> ~533).
	layout := &stubLayout{regions: []LayoutRegion{
		{Class: "doc_title", Score: 0.9, Box: [4]float64{0, 200, 1700, 300}},
		{Class: "paragraph_title", Score: 0.9, Box: [4]float64{0, 330, 1700, 400}},
	}}
	doc, err := Parse(t.Context(), NewSource("digital.pdf", bytes.NewReader(buildDigitalLayoutPDF(t))), WithLayout(layout))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if layout.calls != 1 {
		t.Fatalf("layout model calls = %d, want 1", layout.calls)
	}
	var docTitle, section bool
	bodies := 0
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle && n.Text == "Model Title":
			docTitle = n.Level == 1 // DocTitle projects as LabelTitle
		case n.Type == LabelSectionHeader && n.Text == "Layout Section":
			section = n.Level == 2
		case n.Type == LabelText && n.Text == "Regular body text line":
			bodies++
		}
		return true
	})
	if !docTitle || !section {
		t.Fatalf("title anchoring failed: docTitle=%v section=%v", docTitle, section)
	}
	if bodies != 1 {
		t.Fatalf("body line count = %d, want 1", bodies)
	}
}

// TestScanPathRegionCrops: scanned-page image regions crop out of the rendered
// pixels into picture nodes with page-unit provenance.
func TestScanPathRegionCrops(t *testing.T) {
	// Full-page image 100x50 pixels, page 400x200 (scale 4).
	layout := &stubLayout{regions: []LayoutRegion{
		{Class: "image", Score: 0.9, Box: [4]float64{10, 10, 90, 40}},
	}}
	store := &mapStore{}
	doc, err := Parse(t.Context(), NewSource("scan.pdf", bytes.NewReader(buildScanPDFSize(t, 100, 50))),
		WithOCR(&stubOCR{}), WithLayout(layout), WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	pics := nodesOfType(doc, LabelPicture)
	if len(pics) != 1 {
		t.Fatalf("picture nodes = %d, want 1", len(pics))
	}
	if pics[0].Attrs["image.part"] != "crop" || pics[0].Attrs["layout.class"] != "image" {
		t.Errorf("crop attrs = %v", pics[0].Attrs)
	}
	// Pixel box (10,10)-(90,40) scaled 4x into page units (top origin).
	if bb := pics[0].Prov[0].BBox; bb.X0 != 40 || bb.Y0 != 40 || bb.X1 != 360 || bb.Y1 != 160 {
		t.Errorf("crop bbox = %+v, want page units (40,40)-(360,160)", bb)
	}
	if len(store.files) != 1 {
		t.Fatalf("stored crops = %d, want 1", len(store.files))
	}
}
