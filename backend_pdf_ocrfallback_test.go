package owl

// Selective OCR fallback tests: a synthetic digital PDF whose text layer
// decodes through identity CID passthrough (no ToUnicode -- the
// complex_ttf_font garbage class). A stub engine plays the OCR side to verify
// the gates without model dependencies.

import (
	"bytes"
	"fmt"
	"testing"
)

// stubFallbackOCR is a TextRegionRecognizer with an optional scored variant.
type stubFallbackOCR struct {
	stubOCR
	text  string
	score float64
	calls int
}

func (s *stubFallbackOCR) RecognizeTextRegion(w, h int, rgb []uint8, box [4]float64) (string, error) {
	s.calls++
	return s.text, nil
}

func (s *stubFallbackOCR) RecognizeTextRegionScored(w, h int, rgb []uint8, box [4]float64) (string, float64, error) {
	s.calls++
	return s.text, s.score, nil
}

// buildIdentityPDF draws one line of 2-byte CID codes through a Type0 font
// without ToUnicode (identity passthrough decode). codes are the CIDs.
func buildIdentityPDF(t *testing.T, codes []uint16) []byte {
	t.Helper()
	var hex string
	for _, c := range codes {
		hex += fmt.Sprintf("%04X", c)
	}
	content := fmt.Sprintf("BT /F1 12 Tf 20 100 Td <%s> Tj ET", hex)
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>`)
	offsets[4] = buf.Len()
	fmt.Fprintf(&buf, "4 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj\n", len(content), content)
	writeObj(5, `<< /Type /Font /Subtype /Type0 /BaseFont /Synthetic-Garbage /Encoding /Identity-H >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f\r\n")
	for n := 1; n <= 5; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// docText concatenates all node text (document order).
func docText(t *testing.T, doc *Document) string {
	t.Helper()
	out := ""
	Walk(doc, func(n *Node) bool {
		out += n.Text
		return true
	})
	return out
}

// TestSelectiveOCRFallbackReplacesGarbage identity-passthrough garbage line:
// mixed exotic scripts trip the implausibility gate, the stub's confident
// recognition replaces the line text.
func TestSelectiveOCRFallbackReplacesGarbage(t *testing.T) {
	// Cyrillic U+04A8, Greek U+0386, Thai U+0E01 mixed: decode garbage look.
	pdf := buildIdentityPDF(t, []uint16{0x04A8, 0x0386, 0x0E01, 0x04A8, 0x0386, 0x0E01, 0x04A8, 0x0386})
	stub := &stubFallbackOCR{text: "Recognized body text", score: 0.99}
	doc, err := Parse(t.Context(), NewSource("garbage.pdf", bytes.NewReader(pdf)), WithOCR(stub))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := docText(t, doc); got != "Recognized body text" {
		t.Errorf("garbage line not replaced: %q", got)
	}
	if stub.calls == 0 {
		t.Errorf("region recognition not called")
	}
}

// TestSelectiveOCRFallbackKeepsPlausible identity passthrough with plausible
// ASCII text (the ThuluthFeatures/TAMReview class where identity IS correct):
// no re-recognition, original text kept.
func TestSelectiveOCRFallbackKeepsPlausible(t *testing.T) {
	pdf := buildIdentityPDF(t, []uint16{'H', 'e', 'l', 'l', 'o', ' ', 'w', 'o', 'r', 'l', 'd'})
	stub := &stubFallbackOCR{text: "should not appear", score: 0.99}
	doc, err := Parse(t.Context(), NewSource("ascii.pdf", bytes.NewReader(pdf)), WithOCR(stub))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := docText(t, doc); got != "Hello world" {
		t.Errorf("plausible identity text changed: %q", got)
	}
	if stub.calls != 0 {
		t.Errorf("region recognition called on plausible text (%d calls)", stub.calls)
	}
}

// TestSelectiveOCRFallbackLowScore garbage evidence but low recognition
// confidence: keep the original text (the fallback cannot fire when unsure).
func TestSelectiveOCRFallbackLowScore(t *testing.T) {
	pdf := buildIdentityPDF(t, []uint16{0x04A8, 0x0386, 0x0E01, 0x04A8, 0x0386, 0x0E01, 0x04A8, 0x0386})
	stub := &stubFallbackOCR{text: "unsure", score: 0.5}
	doc, err := Parse(t.Context(), NewSource("garbage.pdf", bytes.NewReader(pdf)), WithOCR(stub))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := docText(t, doc); got == "unsure" {
		t.Errorf("low-score recognition replaced the line")
	}
}

// TestSelectiveOCRFallbackEmptyRec empty recognition result: keep original.
func TestSelectiveOCRFallbackEmptyRec(t *testing.T) {
	pdf := buildIdentityPDF(t, []uint16{0x04A8, 0x0386, 0x0E01, 0x04A8, 0x0386, 0x0E01, 0x04A8, 0x0386})
	stub := &stubFallbackOCR{text: "", score: 0.99}
	doc, err := Parse(t.Context(), NewSource("garbage.pdf", bytes.NewReader(pdf)), WithOCR(stub))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := docText(t, doc); got == "" {
		t.Errorf("empty recognition replaced the line")
	}
}

// TestImplausibleLineText the statistical gate: garbage mixes scripts, real
// text is script-dominated.
func TestImplausibleLineText(t *testing.T) {
	cases := []struct {
		text        string
		implausible bool
	}{
		// CID-passthrough garbage: Cyrillic+Greek+Thai+Gurmukhi mixture.
		{"Ҩʤฏ͢¢ʸͱ੅੧Νਮ¢tatóࣧୡഁဎ", true},
		{"Ｎｏ Ｃｈａｎｇｅ", false},                 // fullwidth Latin: one class
		{"这是一段正常的中文正文内容", false},             // CJK
		{"在GNU/Linux环境下使用GTK+开发程序", false},   // CJK+Latin pair
		{"การเดินทางในกรุงเทพมหานคร", false}, // Thai
		{"Привет, мир", false},               // Cyrillic
		{"section 3.2 results", false},       // Latin + neutrals
		{"ab\uFFFDcd", true},                 // explicit unmapped evidence
		{"OK", false},                        // too short to judge
		{"  --- *** 123 ---", false},         // neutrals only
	}
	for _, c := range cases {
		if got := implausibleLineText(c.text); got != c.implausible {
			t.Errorf("implausibleLineText(%q) = %v, want %v", c.text, got, c.implausible)
		}
	}
}
