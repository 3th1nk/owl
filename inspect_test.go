package owl

// Inspect tests: lightweight per-format reporting without content parsing.
// PDF fixtures synthesize /Info metadata and an EmbeddedFiles entry; OOXML,
// EML and legacy formats use the committed testdata.

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
)

// buildInspectPDF builds a one-page PDF with /Info metadata and one embedded
// file (11-byte payload, size stated by both /DL and /Length).
func buildInspectPDF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /Names << /EmbeddedFiles 5 0 R >> >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Contents 4 0 R >>`)
	content := "BT /F1 12 Tf 20 70 Td (Inspect page) Tj ET"
	writeObj(4, fmt.Sprintf(`<< /Length %d >>\nstream\n%s\nendstream`, len(content), content))
	writeObj(5, `<< /Names [(report.txt) 6 0 R] >>`)
	writeObj(6, `<< /Type /Filespec /F (report.txt) /EF << /F 7 0 R >> >>`)
	offsets[7] = buf.Len()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Length 11 /DL 11 >>\nstream\npayload abc\nendstream\nendobj\n")
	writeObj(8, `<< /Title (Quarterly Report) /Author (Example Inc.) /Producer (owl-test) /CreationDate (D:20251201093000) >>`)
	buf.WriteString("xref\n0 9\n0000000000 65535 f\r\n")
	for _, n := range []int{1, 2, 3, 4, 5, 6, 7, 8} {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 9 /Root 1 0 R /Info 8 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", buf.Len())
	return buf.Bytes()
}

func TestInspectPDF(t *testing.T) {
	info, err := Inspect(t.Context(), NewSource("report.pdf", bytes.NewReader(buildInspectPDF(t))))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.Format != FormatPDF {
		t.Errorf("format = %v, want pdf", info.Format)
	}
	if info.Title != "Quarterly Report" || info.Author != "Example Inc." || info.Producer != "owl-test" {
		t.Errorf("metadata mismatch: %+v", info)
	}
	if info.Created != "2025-12-01 09:30:00" {
		t.Errorf("created = %q, want normalized ISO form", info.Created)
	}
	if info.PageCount != 1 {
		t.Errorf("page_count = %d, want 1", info.PageCount)
	}
	if len(info.Attachments) != 1 || info.Attachments[0].Name != "report.txt" || info.Attachments[0].Size != 11 {
		t.Errorf("attachments mismatch: %+v", info.Attachments)
	}
	// Fallback: a date too short to carry time keeps only the date part.
	if got := pdfInfoDate("D:20251201"); got != "2025-12-01" {
		t.Errorf("date-only normalization = %q", got)
	}
}

func TestInspectOOXML(t *testing.T) {
	data, err := os.ReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	if err != nil {
		t.Skip("fixture missing")
	}
	info, err := Inspect(t.Context(), NewSource("book.xlsx", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.Format != FormatXLSX || info.SheetCount < 2 {
		t.Errorf("xlsx inspect mismatch: %+v", info)
	}
	// Content parsing must not have run: Inspect is strictly lighter than Parse
	// (asserted structurally by the absence of nodes here is meaningless; the
	// API shape enforces it).
}

func TestInspectEncryptedXLSX(t *testing.T) {
	enc, err := os.ReadFile("internal/ooxml/encrypt/testdata/example_password.xlsx")
	if err != nil {
		t.Skip("fixture missing")
	}
	sealed, err := Inspect(t.Context(), NewSource("encrypted.xlsx", bytes.NewReader(enc)))
	if err != nil {
		t.Fatalf("Inspect sealed: %v", err)
	}
	if !sealed.Encrypted || sealed.SheetCount != 0 {
		t.Errorf("sealed container mismatch: %+v", sealed)
	}
	info, err := Inspect(t.Context(), NewSource("encrypted.xlsx", bytes.NewReader(enc)), WithPassword(encPassword))
	if err != nil {
		t.Fatalf("Inspect with password: %v", err)
	}
	if info.Format != FormatXLSX || info.Encrypted {
		t.Errorf("decrypted inspect mismatch: %+v", info)
	}
	if info.SheetCount == 0 {
		t.Errorf("sheet count missing after decryption: %+v", info)
	}
}

func TestInspectEML(t *testing.T) {
	eml := "From: Alice <alice@example.com>\r\n" +
		"Subject: Weekly Report\r\n" +
		"Date: Mon, 29 Dec 2025 10:00:00 +0800\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"body\r\n"
	info, err := Inspect(t.Context(), NewSource("mail.eml", strings.NewReader(eml)))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.Format != FormatEML {
		t.Errorf("format = %v", info.Format)
	}
	if info.Title != "Weekly Report" || !strings.Contains(info.Author, "Alice") || !strings.Contains(info.Created, "2025") {
		t.Errorf("eml metadata mismatch: %+v", info)
	}
}

func TestInspectPDFFixtureCounts(t *testing.T) {
	// The synthetic mixed PDF reports the true page count without parsing content.
	info, err := Inspect(t.Context(), NewSource("mixed.pdf", bytes.NewReader(buildDiagnosticsPDF(t, true))))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.PageCount != 4 {
		t.Errorf("page_count = %d, want 4", info.PageCount)
	}
}

func TestInspectLegacyXLS(t *testing.T) {
	data, err := os.ReadFile("testdata/xls/sample-xls-align.xls")
	if err != nil {
		t.Skip("fixture missing")
	}
	info, err := Inspect(t.Context(), NewSource("old.xls", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.Format != FormatXLS || info.SheetCount < 1 {
		t.Errorf("xls inspect mismatch: %+v", info)
	}
}
