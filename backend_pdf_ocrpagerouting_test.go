package owl

// Page-level text-layer routing tests: pages whose font decode is broken at
// page scale (workload vs production evidence) take the OCR pipeline, whose
// output replaces the page's native text. Fixtures synthesize the corpus
// class: a ToUnicode that covers only a few CIDs, so most show segments decode
// to nothing (TAMReview's broken-CMap signature). A stub engine plays the OCR
// side so no model runs.

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// buildPartialCMapPDF builds a one-page PDF whose Type0 font's ToUnicode maps
// only hitCID -> hitDst; every other CID decodes to nothing. codes are emitted
// one <XXXX> Tj segment each. A small bitmap image backs the page so the OCR
// input selection finds raster content (routing requires it).
func buildPartialCMapPDF(t *testing.T, codes []uint16, hitCID uint16, hitDst string) []byte {
	t.Helper()
	content := ""
	for _, c := range codes {
		content += fmt.Sprintf("BT /F1 12 Tf 20 100 Td <%04X> Tj ET\n", c)
	}
	content += "q 400 0 0 200 0 0 cm /Im0 Do Q\n"
	pix := make([]byte, 16)
	for i := range pix {
		pix[i] = 200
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
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] /Resources << /Font << /F1 5 0 R >> /XObject << /Im0 7 0 R >> >> /Contents 4 0 R >>`)
	offsets[4] = buf.Len()
	fmt.Fprintf(&buf, "4 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n", len(content), content)
	writeObj(5, `<< /Type /Font /Subtype /Type0 /BaseFont /Synthetic-Broken /Encoding /Identity-H /ToUnicode 6 0 R >>`)
	cmapStream := fmt.Sprintf(`/CIDInit /ProcSet findresource begin
1 begin
beginbfchar
<%04X> <%s>
endbfchar
end
end`, hitCID, hitDst)
	offsets[6] = buf.Len()
	fmt.Fprintf(&buf, "6 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n", len(cmapStream), cmapStream)
	offsets[7] = buf.Len()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Type /XObject /Subtype /Image /Width 4 /Height 4 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n", comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for _, n := range []int{1, 2, 3, 4, 5, 6, 7} {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestPageTextLayerBrokenGate(t *testing.T) {
	cases := []struct {
		name  string
		ts    interpret.TextStats
		glyph []interpret.Glyph
		want  bool
	}{
		// Corpus class: TAMReview broken pages (46-90% empty segments).
		{"empty-majority fires", interpret.TextStats{ShowSegs: 30, ShowBytes: 60, EmptyDecodes: 25, EmittedChars: 40, FFFDChars: 10}, nil, true},
		// Below the 40% ratio: normal 2-byte CJK page with occasional misses.
		{"empty minority stays", interpret.TextStats{ShowSegs: 200, ShowBytes: 4000, EmptyDecodes: 30, EmittedChars: 1800}, nil, false},
		// Too little workload to judge (C1's byte floor keeps sparse pages native).
		{"few segments stay", interpret.TextStats{ShowSegs: 5, ShowBytes: 100, EmptyDecodes: 4, EmittedChars: 1}, nil, false},
		// Silent-empty: real bytes, (near-)no production.
		{"silent-empty fires", interpret.TextStats{ShowSegs: 2, ShowBytes: 400, EmptyDecodes: 2}, nil, true},
		// FFFD majority (ToUnicode maps to U+FFFD; mapping source "hits").
		{"fffd-majority fires", interpret.TextStats{ShowSegs: 4, ShowBytes: 80, EmittedChars: 40, FFFDChars: 20}, nil, true},
		// Scattered FFFD among good text: span fallback territory, not page routing.
		{"scattered fffd stays", interpret.TextStats{ShowSegs: 100, ShowBytes: 2000, EmittedChars: 900, FFFDChars: 45}, nil, false},
		// Too few produced characters to judge the FFFD share.
		{"short fffd stays", interpret.TextStats{ShowSegs: 4, ShowBytes: 8, EmittedChars: 24, FFFDChars: 12}, nil, false},
		// Healthy page.
		{"healthy stays", interpret.TextStats{ShowSegs: 500, ShowBytes: 12000, EmittedChars: 5600}, nil, false},
		// Rotated-dominated pages stay native (recognition is weakest there).
		{"rotated stays", interpret.TextStats{ShowSegs: 30, ShowBytes: 60, EmptyDecodes: 25},
			[]interpret.Glyph{{Text: "abc", Rotated: true}, {Text: "def", Rotated: true}}, false},
	}
	for _, tc := range cases {
		got, _ := pageTextLayerBroken(tc.glyph, tc.ts)
		if got != tc.want {
			t.Errorf("%s: got %v, want %v (stats %+v)", tc.name, got, tc.want, tc.ts)
		}
	}
}

func TestParsePDFOCRRoutesBrokenTextLayer(t *testing.T) {
	// 30 segments: 25 miss the ToUnicode (empty decodes), 5 hit -> "A".
	codes := make([]uint16, 0, 30)
	for i := 0; i < 25; i++ {
		codes = append(codes, 0xFFFE)
	}
	for i := 0; i < 5; i++ {
		codes = append(codes, 0x0041)
	}
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{10, 10}, {100, 10}, {100, 20}, {10, 20}},
		Text: "ocr replacement",
	}}}
	doc, err := Parse(t.Context(), NewSource("broken.pdf", bytes.NewReader(buildPartialCMapPDF(t, codes, 0x0041, "0041"))), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 1 {
		t.Fatalf("routing did not reach OCR: stub calls=%d, want 1", stub.calls)
	}
	text := docText(t, doc)
	if !strings.Contains(text, "ocr replacement") {
		t.Errorf("OCR replacement text missing from output: %q", text)
	}
	// The five native "A" glyphs are gone with the routed page (whole-page
	// replacement); no run of native As survives.
	if strings.Contains(text, "AAAAA") {
		t.Errorf("native text survived routing: %q", text)
	}
}

func TestParsePDFHealthyTextLayerStaysNative(t *testing.T) {
	// Same shape, but every segment hits the ToUnicode: no routing, OCR untouched.
	codes := make([]uint16, 0, 30)
	for i := 0; i < 30; i++ {
		codes = append(codes, 0x0041)
	}
	stub := &stubOCR{}
	doc, err := Parse(t.Context(), NewSource("healthy.pdf", bytes.NewReader(buildPartialCMapPDF(t, codes, 0x0041, "0041"))), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if stub.calls != 0 {
		t.Fatalf("healthy page routed to OCR: stub calls=%d, want 0", stub.calls)
	}
	// Identical repeated glyphs at one position dedup to a single "A".
	if text := docText(t, doc); !strings.Contains(text, "A") {
		t.Errorf("native text lost: %q", text)
	}
}
