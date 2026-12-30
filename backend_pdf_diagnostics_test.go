package owl

// Parse-diagnostics tests: per-page observable events (blank page vs scan,
// OCR use, routing, recovery) on a synthetic mixed PDF, with OCR enabled and
// disabled, mirroring the milestone-1 acceptance check. A stub engine plays
// the OCR side so no model runs.

import (
	"bytes"
	"compress/zlib"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// buildDiagnosticsPDF builds a four-page PDF: page 1 carries normal text,
// page 2 is blank, page 3 is image-only (scan shape), page 4 has a broken
// text layer (ToUnicode covers one CID of thirty). brokenPageImage controls
// whether page 4 also draws the image (routing then has raster content to
// replace with; without it the routing reverts).
func buildDiagnosticsPDF(t *testing.T, brokenPageImage bool) []byte {
	t.Helper()
	pix := []byte{16, 32, 64, 128, 200, 240, 8, 48, 96, 160, 220, 250, 4, 12, 20, 28}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write(pix)
	zw.Close()

	brokenContent := ""
	for i := 0; i < 25; i++ {
		brokenContent += "BT /F1 12 Tf 20 100 Td <FFFE> Tj ET\n"
	}
	for i := 0; i < 5; i++ {
		brokenContent += "BT /F1 12 Tf 20 100 Td <0041> Tj ET\n"
	}
	if brokenPageImage {
		brokenContent += "q 400 0 0 200 0 0 cm /Im0 Do Q\n"
	}
	contents := map[int]string{
		7:  "BT /F1 12 Tf 20 700 Td (Plain readable body) Tj ET",
		8:  "",
		9:  "q 400 0 0 200 0 0 cm /Im0 Do Q\n",
		10: brokenContent,
	}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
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
	p3Res := `/Resources << /XObject << /Im0 12 0 R >> >>`
	p4Res := `/Resources << /Font << /F1 13 0 R >>`
	if brokenPageImage {
		p4Res += ` /XObject << /Im0 12 0 R >>`
	}
	p4Res += ` >>`
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 4 0 R 5 0 R 6 0 R] /Count 4 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] /Resources << /Font << /F1 11 0 R >> /XObject << /Im0 12 0 R >> >> /Contents 7 0 R >>`)
	writeObj(4, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] /Contents 8 0 R >>`)
	writeObj(5, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] `+p3Res+` /Contents 9 0 R >>`)
	writeObj(6, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] `+p4Res+` /Contents 10 0 R >>`)
	for num, content := range contents {
		writeStream(num, fmt.Sprintf("<< /Length %d >>", len(content)), []byte(content))
	}
	writeObj(11, `<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>`)
	writeObj(12, fmt.Sprintf(`<< /Type /XObject /Subtype /Image /Width 4 /Height 4 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>`, comp.Len()))
	// The image stream body is written inline (writeStream handles it).
	writeObj(13, `<< /Type /Font /Subtype /Type0 /BaseFont /Synthetic-Broken /Encoding /Identity-H /ToUnicode 14 0 R >>`)
	cmap := `/CIDInit /ProcSet findresource begin
1 begin
beginbfchar
<0041> <0041>
endbfchar
end
end`
	writeStream(14, fmt.Sprintf("<< /Length %d >>", len(cmap)), []byte(cmap))
	offsets[12] = buf.Len()
	fmt.Fprintf(&buf, "12 0 obj\n<< /Type /XObject /Subtype /Image /Width 4 /Height 4 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>\nstream\n", comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	xref := buf.Len()
	buf.WriteString("xref\n0 15\n0000000000 65535 f\r\n")
	for _, n := range []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14} {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 15 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// diagCodesAt returns the diagnostic codes reported for one page.
func diagCodesAt(doc *Document, page int) (codes []string, sevs []Severity) {
	for _, d := range doc.Diagnostics {
		if d.Page == page {
			codes = append(codes, d.Code)
			sevs = append(sevs, d.Severity)
		}
	}
	return codes, sevs
}

func hasDiag(doc *Document, code string, page int) bool {
	for _, d := range doc.Diagnostics {
		if d.Code == code && d.Page == page {
			return true
		}
	}
	return false
}

func TestParsePDFDiagnosticsWithoutOCR(t *testing.T) {
	doc, err := Parse(t.Context(), NewSource("mixed.pdf", bytes.NewReader(buildDiagnosticsPDF(t, true))))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if codes, sevs := diagCodesAt(doc, 1); len(codes) != 0 {
		t.Errorf("healthy page reported events: %v %v", codes, sevs)
	}
	if !hasDiag(doc, "pdf.page.blank", 2) {
		t.Errorf("blank page not reported: %+v", doc.Diagnostics)
	}
	if !hasDiag(doc, "pdf.page.scan_no_ocr", 3) {
		t.Errorf("scan page without OCR not reported: %+v", doc.Diagnostics)
	}
	for _, d := range doc.Diagnostics {
		switch d.Code {
		case "pdf.page.blank":
			if d.Severity != SeverityInfo {
				t.Errorf("blank severity = %q, want info", d.Severity)
			}
		case "pdf.page.scan_no_ocr":
			if d.Severity != SeverityWarning {
				t.Errorf("scan_no_ocr severity = %q, want warning", d.Severity)
			}
			if !strings.Contains(d.Message, "OCR") {
				t.Errorf("scan_no_ocr message should point at OCR: %q", d.Message)
			}
		default:
			t.Errorf("unexpected diagnostic without OCR: %+v", d)
		}
	}
	// The broken-layer page keeps its native text without OCR (the five mapped
	// glyphs survive), so no event fires for it.
	if codes, _ := diagCodesAt(doc, 4); len(codes) != 0 {
		t.Errorf("broken-layer page without OCR should stay native silently: %v", codes)
	}
}

func TestParsePDFDiagnosticsWithOCR(t *testing.T) {
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{10, 10}, {100, 10}, {100, 20}, {10, 20}},
		Text: "ocr replacement",
	}}}
	doc, err := Parse(t.Context(), NewSource("mixed.pdf", bytes.NewReader(buildDiagnosticsPDF(t, true))), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Page 2 (blank) and page 3 (scan) reach the OCR engine; page 4 is routed
	// because its broken layer has raster content to replace with.
	if stub.calls != 2 {
		t.Errorf("OCR engine calls = %d, want 2 (scan page + routed page)", stub.calls)
	}
	if !hasDiag(doc, "pdf.page.blank", 2) {
		t.Errorf("blank page not reported with OCR on: %+v", doc.Diagnostics)
	}
	if !hasDiag(doc, "pdf.page.ocr_scan", 3) {
		t.Errorf("scan page OCR use not reported: %+v", doc.Diagnostics)
	}
	if !hasDiag(doc, "pdf.page.ocr_routed", 4) {
		t.Errorf("routed page not reported: %+v", doc.Diagnostics)
	}
	if text := docText(t, doc); !strings.Contains(text, "ocr replacement") {
		t.Errorf("routed page replacement text missing: %q", text)
	}
}

func TestParsePDFOCRRevertDiagnostic(t *testing.T) {
	// Broken layer without raster content: routing decides, then reverts and
	// the native text stays.
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{10, 10}, {100, 10}, {100, 20}, {10, 20}},
		Text: "ocr replacement",
	}}}
	doc, err := Parse(t.Context(), NewSource("broken.pdf", bytes.NewReader(buildDiagnosticsPDF(t, false))), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// Only the scan page (3) reaches recognition; the routed page (4) reverts
	// before the engine is called because it has no raster content.
	if stub.calls != 1 {
		t.Errorf("OCR engine calls = %d, want 1 (scan page only)", stub.calls)
	}
	if !hasDiag(doc, "pdf.page.ocr_reverted", 4) {
		t.Errorf("routing revert not reported: %+v", doc.Diagnostics)
	}
	// The reverted page keeps its native (partially decoded) text: the single
	// deduplicated "A" from the five mapped segments.
	if text := docText(t, doc); !strings.Contains(text, "A") {
		t.Errorf("reverted page lost its native text: %q", text)
	}
}

func TestParsePDFDiagnosticsXrefRecovered(t *testing.T) {
	raw := buildDiagnosticsPDF(t, true)
	// Point startxref at garbage: the chain fails and open falls into the
	// byte-scan repair path.
	idx := bytes.LastIndex(raw, []byte("startxref"))
	corrupted := append([]byte{}, raw[:idx]...)
	corrupted = append(corrupted, []byte("startxref\n99999999\n%%EOF\n")...)
	doc, err := Parse(t.Context(), NewSource("damaged.pdf", bytes.NewReader(corrupted)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	found := false
	for _, d := range doc.Diagnostics {
		if d.Code == "pdf.xref.recovered" {
			found = true
			if d.Severity != SeverityWarning {
				t.Errorf("xref.recovered severity = %q, want warning", d.Severity)
			}
			if d.Page != 0 {
				t.Errorf("document-level event carries page %d, want 0", d.Page)
			}
		}
	}
	if !found {
		t.Errorf("xref recovery not reported: %+v", doc.Diagnostics)
	}
	// Content still extracts through the repaired table.
	if text := docText(t, doc); !strings.Contains(text, "Plain readable body") {
		t.Errorf("repaired document lost page text: %q", text)
	}
}

func TestParsePDFDiagnosticsSeparateFromContent(t *testing.T) {
	stub := &stubOCR{lines: []OCRLine{{
		Poly: [4][2]float64{{10, 10}, {100, 10}, {100, 20}, {10, 20}},
		Text: "ocr replacement",
	}}}
	doc, err := Parse(t.Context(), NewSource("mixed.pdf", bytes.NewReader(buildDiagnosticsPDF(t, true))), WithOCR(stub))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Diagnostics) == 0 {
		t.Fatalf("fixture produced no diagnostics to separate")
	}
	// The IR JSON carries them; content exports never do.
	irJSON, err := json.Marshal(doc)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(irJSON), `"diagnostics"`) {
		t.Errorf("IR JSON missing diagnostics field")
	}
	for name, out := range map[string]string{
		"text":         Text(doc),
		"markdown":     Markdown(doc),
		"html":         HTML(doc),
		"content_list": contentListJSON(t, doc),
	} {
		if strings.Contains(out, "pdf.page.") || strings.Contains(out, "diagnostic") {
			t.Errorf("%s export leaked diagnostics: %s", name, out)
		}
	}
}

// contentListJSON renders ContentList output (the CLI content_list shape).
func contentListJSON(t *testing.T, doc *Document) string {
	t.Helper()
	out, err := ContentList(doc)
	if err != nil {
		t.Fatalf("content list: %v", err)
	}
	return string(out)
}
