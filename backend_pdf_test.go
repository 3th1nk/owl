package owl

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"math"
	"os"
	"strings"
	"testing"
)

// buildTestPDF builds a one-page test PDF with a Type0 CJK font and WinAnsi
// English. Layout: title line (large font), CJK body line and English body line
// (same base font size).
func buildTestPDF(t *testing.T) []byte {
	t.Helper()

	// Content stream: title (18pt) and body (12pt); font size difference drives title inference.
	content := "BT /F2 18 Tf 72 720 Td (Annual Report) Tj ET\n" +
		"BT /F1 12 Tf 72 660 Td <41424243414242434142424341424243> Tj ET\n" +
		"BT /F2 12 Tf 72 620 Td (The quick brown fox jumps over the lazy dog) Tj ET\n"

	// ToUnicode CMap: <4142>->U+4E2D, <4243>->U+6587, <4342>->U+8868
	cmap := `/CIDInit /ProcSet findresource begin
1 begin
beginbfchar
<4142> <4E2D>
<4243> <6587>
<4342> <8868>
endbfchar
end
end`

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dictFmt string, data []byte) {
		offsets[num] = buf.Len()
		dict := fmt.Sprintf(dictFmt, len(data))
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R /F2 6 0 R >> >> /Contents 7 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type0 /Encoding /Identity-H /ToUnicode 5 0 R >>`)
	writeStream(5, `<< /Length %d >>`, []byte(cmap))
	writeObj(6, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte(content))
	zw.Close()
	writeStream(7, `<< /Length %d /Filter /FlateDecode >>`, comp.Bytes())

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFTextPath(t *testing.T) {
	doc := parseSourceBytes(t, "doc.pdf", buildTestPDF(t))
	if doc.Format != FormatPDF {
		t.Fatalf("format = %q, want pdf", doc.Format)
	}
	if len(doc.Pages) != 1 {
		t.Fatalf("page count = %d, want 1", len(doc.Pages))
	}
	if doc.Pages[0].Width != 612 || doc.Pages[0].Height != 792 {
		t.Errorf("page size mismatch: %+v", doc.Pages[0])
	}

	// Line assembly: title, CJK body and English body each become independent nodes.
	out := Text(doc)
	for _, want := range []string{"中文", "The quick brown fox", "Annual Report"} {
		if !strings.Contains(out, want) {
			t.Errorf("text export missing %q:\n%s", want, out)
		}
	}
	var title, cjkBody *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle:
			title = n
		case n.Type == LabelText && n.Layer == LayerBody && strings.Contains(n.Text, "中文"):
			if cjkBody == nil {
				cjkBody = n
			}
		}
		return true
	})
	if title == nil || title.Text != "Annual Report" || title.Level != 1 {
		t.Errorf("title inference mismatch: %+v", title)
	}
	if cjkBody == nil {
		t.Error("Chinese body text missing (should not be misclassified as a heading)")
	}
	// Provenance: page number and rectangle (origin already flipped to top-left).
	if cjkBody.Prov == nil || cjkBody.Prov[0].Page != 1 || cjkBody.Prov[0].BBox == nil {
		t.Errorf("provenance mismatch: %+v", cjkBody.Prov)
	} else if cjkBody.Prov[0].BBox.Y1 > 792 {
		t.Errorf("flipped rectangle out of bounds: %+v", cjkBody.Prov[0].BBox)
	}

	// JSON round-trip.
	data, err := MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	if _, err := UnmarshalJSON(data); err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
}

func TestParsePDFEncrypted(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	xref := buf.Len()
	buf.WriteString("xref\n0 1\n0000000000 65535 f\r\n")
	buf.WriteString("trailer\n<< /Size 1 /Encrypt 9 0 R /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	if _, err := Parse(t.Context(), NewSource("encrypted.pdf", bytes.NewReader(buf.Bytes()))); err == nil {
		t.Error("encrypted PDF should error")
	}
}

// buildAssemblePDF builds a 3-page test PDF: repeated header, page numbers,
// two-level titles, list and body, to verify end-to-end structural assembly.
func buildAssemblePDF(t *testing.T) []byte {
	t.Helper()

	const headerLine = "BT /F2 8 Tf 72 760 Td (Company Report 2026) Tj ET\n"
	page := func(num int, body string) string {
		return headerLine + body + fmt.Sprintf("BT /F2 10 Tf 300 40 Td (%d) Tj ET\n", num)
	}
	contents := []string{
		page(1, "BT /F2 24 Tf 72 700 Td (Annual Report) Tj ET\n"+
			"BT /F1 12 Tf 72 650 Td <41424243414242434142424341424243> Tj ET\n"+
			"BT /F2 12 Tf 72 620 Td (The quick brown fox jumps over the lazy dog) Tj ET\n"),
		page(2, "BT /F2 16 Tf 72 700 Td (Chapter Two) Tj ET\n"+
			"BT /F2 12 Tf 72 650 Td (- First item) Tj ET\n"+
			"BT /F2 12 Tf 72 630 Td (- Second item) Tj ET\n"),
		page(3, "BT /F2 12 Tf 72 700 Td (Another body paragraph here for testing) Tj ET\n"),
	}
	fontRes := `<< /Font << /F1 4 0 R /F2 6 0 R >> >>`
	contentNums := []int{8, 10, 12}
	pageNums := []int{7, 9, 11}

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [7 0 R 9 0 R 11 0 R] /Count 3 >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type0 /Encoding /Identity-H /ToUnicode 5 0 R >>`)
	writeObj(6, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeStream(5, []byte("/CIDInit /ProcSet findresource begin 1 begin beginbfchar <4142> <4E2D> <4243> <6587> endbfchar end end"))
	for i, content := range contents {
		var comp bytes.Buffer
		zw := zlib.NewWriter(&comp)
		zw.Write([]byte(content))
		zw.Close()
		cn, pg := contentNums[i], pageNums[i]
		offsets[cn] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", cn, comp.Len())
		buf.Write(comp.Bytes())
		buf.WriteString("\nendstream\nendobj\n")
		offsets[pg] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources %s /Contents %d 0 R >>\nendobj\n", pg, fontRes, cn)
	}

	xref := buf.Len()
	buf.WriteString("xref\n0 13\n0000000000 65535 f\r\n")
	for n := 1; n <= 12; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			buf.WriteString("0000000000 65535 f\r\n")
		}
	}
	buf.WriteString("trailer\n<< /Size 13 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFAssembly(t *testing.T) {
	doc := parseSourceBytes(t, "report.pdf", buildAssemblePDF(t))
	if len(doc.Pages) != 3 {
		t.Fatalf("page count = %d, want 3", len(doc.Pages))
	}

	var headers, footers, titles, listItems, bodies int
	var docTitle, section2 *Node
	var listParent *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Layer == LayerFurniture:
			if n.Attrs["pdf.part"] == "header" {
				headers++
			} else {
				footers++
			}
		case n.Type == LabelTitle:
			titles++
			docTitle = n
		case n.Type == LabelSectionHeader:
			titles++
			if section2 == nil && n.Level == 2 {
				section2 = n
			}
		case n.Type == LabelListItem:
			listItems++
			listParent = doc.Node(n.Parent)
		case n.Type == LabelText && n.Layer == LayerBody:
			bodies++
		}
		return true
	})
	if headers != 3 || footers != 3 {
		t.Errorf("furniture count mismatch: header=%d footer=%d, want 3 each", headers, footers)
	}
	if titles != 2 || docTitle == nil || docTitle.Text != "Annual Report" || docTitle.Level != 1 {
		t.Errorf("title mismatch: titles=%d docTitle=%+v", titles, docTitle)
	}
	if section2 == nil || section2.Text != "Chapter Two" || section2.Level != 2 {
		t.Errorf("level-2 heading mismatch: %+v", section2)
	}
	if listItems != 2 || listParent == nil || listParent.Group.Kind != GroupList {
		t.Errorf("list mismatch: items=%d", listItems)
	}
	// Headers and footers do not enter Markdown projection.
	md := Markdown(doc)
	if strings.Contains(md, "Company Report") {
		t.Error("header should not enter Markdown projection")
	}
	// Lists export with - prefix.
	if !strings.Contains(md, "- First item") || !strings.Contains(md, "- Second item") {
		t.Errorf("list export mismatch:\n%s", md)
	}
}

// buildTablePDF builds a one-page test PDF with a 2x2 ruled table: rules drawn
// as thin filled rectangles (a common table-line drawing style), with text
// inside and outside the table.
func buildTablePDF(t *testing.T) []byte {
	t.Helper()

	// Table: x 72-400, y 600-680 (2 rows, 2 columns).
	// Horizontal lines: y=600 and y=680 (starting at 72, thickness 2);
	// vertical lines: x=72 and x=400.
	var paths strings.Builder
	paths.WriteString("72 600 328 2 re f\n") // bottom edge
	paths.WriteString("72 678 328 2 re f\n") // top edge
	paths.WriteString("72 600 2 80 re f\n")  // left edge
	paths.WriteString("398 600 2 80 re f\n") // right edge
	paths.WriteString("72 638 328 2 re f\n") // middle horizontal line
	paths.WriteString("234 600 2 80 re f\n") // middle vertical line
	// Table text.
	paths.WriteString("BT /F2 12 Tf 100 650 Td (Name Value) Tj ET\n")
	paths.WriteString("BT /F2 12 Tf 100 610 Td (alpha beta) Tj ET\n")
	// Body text outside the table.
	paths.WriteString("BT /F2 12 Tf 72 500 Td (Body paragraph outside the table area) Tj ET\n")
	content := paths.String()

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte(content))
	zw.Close()

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F2 6 0 R >> >> /Contents 7 0 R >>`)
	writeObj(6, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	offsets[7] = buf.Len()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			buf.WriteString("0000000000 65535 f\r\n")
		}
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFTableDetection(t *testing.T) {
	doc := parseSourceBytes(t, "table.pdf", buildTablePDF(t))

	var table *TableData
	bodyOutside := false
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			table = n.Table
		}
		if n.Type == LabelText && n.Layer == LayerBody && strings.Contains(n.Text, "Body paragraph") {
			bodyOutside = true
		}
		return true
	})
	if table == nil {
		t.Fatal("table not detected")
	}
	if table.Rows != 2 || table.Cols != 2 {
		t.Fatalf("grid size = %dx%d, want 2x2", table.Rows, table.Cols)
	}
	// Row order: top row first. Text (100,650) falls in top-left cell, (100,610) in bottom-left cell.
	if table.Cells[0][0].Text != "Name Value" || table.Cells[1][0].Text != "alpha beta" {
		t.Errorf("cell text mismatch: %+v", table.Cells)
	}
	if !bodyOutside {
		t.Error("body text outside table should be projected normally")
	}
	// Markdown export contains an inline HTML table (HTML-in-md projection).
	// First-row-text tables are recognized as headers (the project-wide
	// markHeaderRow convention now applied to PDF digital tables), so the
	// header row exports as thead/th.
	md := Markdown(doc)
	if !strings.Contains(md, "<th>Name Value</th>") {
		t.Errorf("Markdown missing table header:\n%s", md)
	}
}

// TestParsePDFIdentityFallback: a hand-built R6 dictionary whose /U validation
// hash does not follow Algorithm 2.B but whose default crypt filters are both
// Identity (streams and strings plaintext) is readable -- the encryption
// dictionary is decorative; poppler opens it the same way (pdf.js corpus
// fixture encrypted-attachment.pdf).
func TestParsePDFIdentityFallback(t *testing.T) {
	raw, err := os.ReadFile("testdata/pdf/encrypted-attachment.pdf")
	if err != nil {
		t.Skipf("sample unavailable: %v", err)
	}
	doc, err := Parse(t.Context(), NewSource("encrypted-attachment.pdf", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	out := Text(doc)
	if !strings.Contains(out, "Example") {
		t.Errorf("extracted text missing \"Example\" (poppler reference):\n%s", out)
	}
}

// TestParsePDFEncryptedSamples verifies standard encrypted samples end to end
// (in testdata, generated by pypdf: empty user password + RC4-128 / AES-128
// variants).
func TestParsePDFEncryptedSamples(t *testing.T) {
	for _, name := range []string{"testdata/pdf/pdf-rc4.pdf", "testdata/pdf/pdf-aes.pdf"} {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Skipf("sample unavailable: %v", err)
		}
		// No password: standard samples with an empty user password should succeed directly.
		doc, err := Parse(t.Context(), NewSource(name, bytes.NewReader(data)))
		if err != nil {
			t.Errorf("%s: parse with empty password failed: %v", name, err)
			continue
		}
		if len(doc.Pages) != 1 {
			t.Errorf("%s: page count = %d, want 1", name, len(doc.Pages))
		}
		out := Text(doc)
		if !strings.Contains(out, "FreeText") {
			t.Errorf("%s: decrypted text missing: %q", name, out)
		}
		// JSON round-trip preserved.
		data2, err := MarshalJSON(doc)
		if err != nil {
			t.Errorf("%s: MarshalJSON: %v", name, err)
		} else if _, err := UnmarshalJSON(data2); err != nil {
			t.Errorf("%s: JSON round-trip failed: %v", name, err)
		}
	}
}

// TestParsePDFCryptFilters verifies streams with the /Crypt filter select a
// crypt filter by /DecodeParms /Name (sample pdf.js
// test/pdfs/crypt_filters.pdf: document default StmF is AESV2; each Form XObject
// uses RC4CF, Identity followed by FlateDecode, and default Identity without
// params respectively). Previously all three decrypted by StmF with the filter
// chain stopping at Crypt, so Form text on the page was missing entirely.
func TestParsePDFCryptFilters(t *testing.T) {
	data, err := os.ReadFile("testdata/pdf/pdf-crypt-filters.pdf")
	if err != nil {
		t.Skipf("sample unavailable: %v", err)
	}
	doc, err := Parse(t.Context(), NewSource("pdf-crypt-filters.pdf", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}
	out := Text(doc)
	for _, want := range []string{
		"Content stream: /StmF /StdCF, AESV2",
		"Form XObject: /Crypt /RC4CF, V2",
		"Form XObject: /Crypt then /FlateDecode, /Identity",
		"Form XObject: /Crypt, default /Identity",
		"Images: /StmF /StdCF and /Crypt /RC4CF",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}

// TestParsePDFShortKeyRC4 verifies R=4/V=4 short-key RC4 end to end (in
// testdata, pdf.js corpus issue19484_1/2: /Length 40 and 48, Acrobat pads the
// key with zeros to 16 bytes -- pdf.js #19555). Previously owl derived a fixed
// 128-bit key for R3+ and reported a password error; poppler/qpdf/docling-parse
// still fail to open them. The file also contains an Fm0 chain of three
// same-named nested Forms, checking cycle detection by object identity.
func TestParsePDFShortKeyRC4(t *testing.T) {
	for _, tc := range []struct{ name, want string }{
		{"testdata/pdf/pdf-shortkey-rc4-1.pdf", "unusual & under-documented encryption scheme"},
		{"testdata/pdf/pdf-shortkey-rc4-2.pdf", "Metadata encrypted: false"},
	} {
		data, err := os.ReadFile(tc.name)
		if err != nil {
			t.Skipf("sample unavailable: %v", err)
		}
		doc, err := Parse(t.Context(), NewSource(tc.name, bytes.NewReader(data)))
		if err != nil {
			t.Errorf("%s: parse with empty password failed: %v", tc.name, err)
			continue
		}
		if out := Text(doc); !strings.Contains(out, tc.want) {
			t.Errorf("%s: output missing %q:\n%s", tc.name, tc.want, out)
		}
	}
}

// buildFormPDF builds a one-page test PDF with a Form XObject: the page content
// stream references /Fx1 (Form draws "in form" with its own font in
// /Resources), the page directly draws "on page".
func buildFormPDF(t *testing.T) []byte {
	t.Helper()

	formContent := "BT /Ff 12 Tf 50 80 Td (in form) Tj ET\n"
	pageContent := "BT /Fp 12 Tf 72 700 Td (on page) Tj ET\n/Fx1 Do\n"

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dictFmt string, data string) {
		offsets[num] = buf.Len()
		dict := fmt.Sprintf(dictFmt, len(data))
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.WriteString(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /Fp 6 0 R >> /XObject << /Fx1 5 0 R >> >> /Contents 7 0 R >>`)
	writeObj(4, `<< /Type /Encoding /Differences [65 /A66 /B67 /C68 /D69 /E70 /F71 /G72 /H73 /I74 /J75 /K76 /L77 /M78 /N79 /O80 /P81 /Q] >>`)
	writeStream(5, `<< /Type /XObject /Subtype /Form /BBox [0 0 200 100] /Matrix [1 0 0 1 10 5] /Resources << /Font << /Ff 8 0 R >> >> /Length %d >>`, formContent)
	writeObj(6, `<< /Type /Font /Subtype /Type1 /Encoding 4 0 R >>`)
	writeStream(7, `<< /Length %d >>`, pageContent)
	writeObj(8, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 9\n0000000000 65535 f\r\n")
	for n := 1; n <= 8; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			buf.WriteString("0000000000 65535 f\r\n")
		}
	}
	buf.WriteString("trailer\n<< /Size 9 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFFormXObject(t *testing.T) {
	doc := parseSourceBytes(t, "form.pdf", buildFormPDF(t))
	out := Text(doc)
	// Text inside the Form (translated by /Matrix) and text drawn directly on the page should both appear.
	for _, want := range []string{"in form", "on page"} {
		if !strings.Contains(out, want) {
			t.Errorf("text export missing %q:\n%s", want, out)
		}
	}
	// Differences encoding: "in form" at (50,80) inside the Form uses /Differences
	// mapping (A-Q); width-driven coordinates should not crash.
}

// buildTwoColumnPDF builds a two-column test PDF: three lines in each of left
// and right columns (interleaved y).
func buildTwoColumnPDF(t *testing.T) []byte {
	t.Helper()
	content := "BT /F2 12 Tf 72 700 Td (Left row one) Tj ET\n" +
		"BT /F2 12 Tf 340 690 Td (Right row one) Tj ET\n" +
		"BT /F2 12 Tf 72 660 Td (Left row two) Tj ET\n" +
		"BT /F2 12 Tf 340 650 Td (Right row two) Tj ET\n" +
		"BT /F2 12 Tf 72 620 Td (Left row three) Tj ET\n" +
		"BT /F2 12 Tf 340 610 Td (Right row three) Tj ET\n"

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte(content))
	zw.Close()

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F2 6 0 R >> >> /Contents 7 0 R >>`)
	writeObj(6, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	offsets[7] = buf.Len()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			buf.WriteString("0000000000 65535 f\r\n")
		}
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestParsePDFTwoColumns(t *testing.T) {
	doc := parseSourceBytes(t, "two-column.pdf", buildTwoColumnPDF(t))
	out := Text(doc)
	// Reading order: left column's three lines contiguous first, right column after.
	leftOne := strings.Index(out, "Left row one")
	leftTwo := strings.Index(out, "Left row two")
	leftThree := strings.Index(out, "Left row three")
	rightOne := strings.Index(out, "Right row one")
	rightThree := strings.Index(out, "Right row three")
	for _, idx := range []int{leftOne, leftTwo, leftThree, rightOne, rightThree} {
		if idx < 0 {
			t.Fatalf("text missing:\n%s", out)
		}
	}
	if !(leftOne < leftTwo && leftTwo < leftThree && leftThree < rightOne && rightOne < rightThree) {
		t.Errorf("multi-column reading order mismatch:\n%s", out)
	}
}

func TestParsePDFCFFBuiltinEncoding(t *testing.T) {
	// issue10175 (pdf.js corpus, checked into testdata): title uses non-embedded
	// Helvetica-Bold (no /Widths), body uses embedded Type1C (charset declares
	// ISOAdobe identity while the real glyph order is compressed subset order;
	// text-layer misalignment is unrecoverable, poppler also garbles it). Assert
	// two things: after base14 width fallback the title has no phantom spaces at
	// word boundaries (previously owl advanced with an estimated 500, while real
	// width of uppercase letters is 722, making gap falsely large enough to split
	// words); body CFF built-in encoding decode sequence stays consistent with
	// poppler (compare with spaces removed).
	data, err := os.ReadFile("testdata/pdf/pdfjs-issue10175-base14.pdf")
	if err != nil {
		t.Fatal(err)
	}
	doc := parseSourceBytes(t, "issue10175.pdf", data)
	out := Text(doc)
	for _, want := range []string{
		"Demonstration Powered by Exstream Dialogue 01/22/2010, Version 6.1.001",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("title phantom word-boundary spaces not eliminated; missing %q:\n%s", want, out)
		}
	}
	stripped := strings.ReplaceAll(out, " ", "")
	for _, want := range []string{"5cb]C]ZWQg", "1.*0./."} {
		if !strings.Contains(stripped, want) {
			t.Errorf("body CFF decode sequence changed; missing %q:\n%s", want, out)
		}
	}
}

func TestParsePDFContextCancelled(t *testing.T) {
	// G4 semantics: a cancelled context returns an error (light formats are also checked at Parse entry).
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Parse(ctx, NewSource("x.pdf", bytes.NewReader(buildTestPDF(t))))
	if err == nil {
		t.Fatal("PDF parse should error with a cancelled context")
	}
}

// buildOutlinePDF builds a 3-page PDF with an outline tree: nested levels (1/2),
// direct destination, named destination (/Names/Dests name tree), and UTF-16BE
// title one each; headings 14pt, body 10pt, font size difference drives
// heuristic detection.
func buildOutlinePDF(t *testing.T) []byte {
	t.Helper()

	content1 := "BT /F1 14 Tf 72 640 Td (Introduction) Tj ET\n" +
		"BT /F1 10 Tf 72 600 Td (Body text of the first page here) Tj ET\n"
	content2 := "BT /F1 14 Tf 72 640 Td (Details) Tj ET\n" +
		"BT /F1 10 Tf 72 600 Td (Body text of the second page here) Tj ET\n"
	content3 := "BT /F1 10 Tf 72 640 Td (Body text of the last page here) Tj ET\n"

	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dictFmt string, data []byte) {
		offsets[num] = buf.Len()
		dict := fmt.Sprintf(dictFmt, len(data))
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	page := func(contentRef int) string {
		return fmt.Sprintf(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 9 0 R >> >> /Contents %d 0 R >>`, contentRef)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /Outlines 10 0 R /Names 14 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 4 0 R 5 0 R] /Count 3 >>`)
	writeObj(3, page(6))
	writeObj(4, page(7))
	writeObj(5, page(8))
	writeStream(6, `<< /Length %d >>`, []byte(content1))
	writeStream(7, `<< /Length %d >>`, []byte(content2))
	writeStream(8, `<< /Length %d >>`, []byte(content3))
	writeObj(9, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeObj(10, `<< /Type /Outlines /First 11 0 R /Count 3 >>`)
	writeObj(11, `<< /Title (Introduction) /Parent 10 0 R /First 12 0 R /Next 13 0 R /Dest [3 0 R /Fit] >>`)
	writeObj(12, `<< /Title (Details) /Parent 11 0 R /Dest [4 0 R /Fit] >>`)
	// UTF-16BE "Appendix" + named destination app.1
	writeObj(13, `<< /Title <FEFF0041007000700065006E006400690078> /Parent 10 0 R /Dest (app.1) >>`)
	writeObj(14, `<< /Dests 15 0 R >>`)
	writeObj(15, `<< /Names [(app.1) [5 0 R /Fit]] >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 16\n0000000000 65535 f\r\n")
	for n := 1; n <= 15; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 16 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFOutlineHeadingLevels checks outline tree anchors heading levels:
// matched lines use outline depth (Details is reclassified from heuristic
// level 1 to level 2); outlines do not create headings in reverse (page 3 has
// no detected heading, Appendix outline produces no node).
func TestPDFOutlineHeadingLevels(t *testing.T) {
	doc := parseSourceBytes(t, "outline.pdf", buildOutlinePDF(t))
	var title, details *Node
	Walk(doc, func(n *Node) bool {
		switch {
		case n.Type == LabelTitle:
			title = n
		case n.Type == LabelSectionHeader && strings.Contains(n.Text, "Details"):
			details = n
		case (n.Type == LabelTitle || n.Type == LabelSectionHeader) && strings.Contains(n.Text, "Appendix"):
			t.Errorf("outline should not create heading nodes in reverse: %+v", n)
		}
		return true
	})
	if title == nil || title.Text != "Introduction" || title.Level != 1 {
		t.Errorf("document title mismatch: %+v", title)
	}
	if details == nil || details.Level != 2 {
		t.Errorf("Details should be level 2 anchored by the outline: %+v", details)
	}
}

func TestParsePDFBase14SymbolDingbats(t *testing.T) {
	// Non-embedded ZapfDingbats (no /Encoding, no /Widths): decoding uses the
	// base14 symbol encoding table (0x21->U+2701, 0x6E->U+25A0), width lookup by
	// code point (same order as poppler builtinFonts defaultBaseEnc).
	content := "BT /F1 12 Tf 72 700 Td <2121> Tj ET\n" +
		"BT /F1 12 Tf 72 660 Td <6E21> Tj ET\n"
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dictFmt string, data []byte) {
		offsets[num] = buf.Len()
		dict := fmt.Sprintf(dictFmt, len(data))
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /BaseFont /ZapfDingbats >>`)
	writeStream(5, `<< /Length %d >>`, []byte(content))
	buf.WriteString("xref\n0 6\n")
	buf.WriteString("0000000000 65535 f \n")
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[i])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", offsets[5])

	doc := parseSourceBytes(t, "base14-symbol.pdf", buf.Bytes())
	out := Text(doc)
	if !strings.Contains(out, "✁") || !strings.Contains(out, "■") {
		t.Errorf("ZapfDingbats symbol decoding failed:\n%s", out)
	}
}

// TestPDFOrderedListContainers: numbered runs and bullet runs project into
// distinct list containers carrying pdf.ordered + canonical md.ordered, and
// the ordered flag reaches the content_list sub_type.
func TestPDFOrderedListContainers(t *testing.T) {
	content := "BT /F1 10 Tf 72 700 Td (1. First numbered item) Tj ET\n" +
		"BT /F1 10 Tf 72 680 Td (2. Second numbered item) Tj ET\n" +
		"BT /F1 10 Tf 72 660 Td (- Dash bullet item) Tj ET\n" +
		"BT /F1 10 Tf 72 640 Td (3. Third numbered item) Tj ET\n"
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding /BaseFont /Helvetica >>`)
	offsets[5] = buf.Len()
	fmt.Fprintf(&buf, "5 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(content), content)
	xref := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f\r\n")
	for n := 1; n <= 5; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)

	doc := parseSourceBytes(t, "ordered.pdf", buf.Bytes())
	var lists []*Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupList {
			lists = append(lists, n)
		}
		return true
	})
	if len(lists) != 3 {
		t.Fatalf("list containers = %d, want 3 (numbered, bullet, numbered)", len(lists))
	}
	wantOrdered := []bool{true, false, true}
	wantItems := [][]string{{"First numbered item", "Second numbered item"}, {"Dash bullet item"}, {"Third numbered item"}}
	for i, g := range lists {
		if v, _ := g.Attrs["md.ordered"].(bool); v != wantOrdered[i] {
			t.Errorf("container %d md.ordered = %v, want %v (attrs %v)", i, v, wantOrdered[i], g.Attrs)
		}
		if v, _ := g.Attrs["pdf.ordered"].(bool); v != wantOrdered[i] {
			t.Errorf("container %d pdf.ordered = %v, want %v", i, v, wantOrdered[i])
		}
		var texts []string
		for _, c := range g.Children {
			if cn := doc.Node(c); cn != nil && cn.Text != "" {
				texts = append(texts, cn.Text)
			}
		}
		if len(texts) != len(wantItems[i]) {
			t.Errorf("container %d items = %q, want %q", i, texts, wantItems[i])
			continue
		}
		for j, w := range wantItems[i] {
			if texts[j] != w {
				t.Errorf("container %d item %d = %q, want %q", i, j, texts[j], w)
			}
		}
	}
	cl, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	if !strings.Contains(string(cl), `"sub_type": "decimal"`) {
		t.Errorf("content_list missing ordered sub_type: %s", cl)
	}
}

// TestPDFLineProvenanceBBox locks the digital line bbox orientation: a line
// baseline at Y with font size s spans [Y-0.3s, Y+0.8s] in PDF user space,
// which flips to top-down Y0 = pageH-Y-0.8s, Y1 = pageH-Y+0.3s.
func TestPDFLineProvenanceBBox(t *testing.T) {
	doc := parseSourceBytes(t, "doc.pdf", buildTestPDF(t))
	var title *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle && n.Text == "Annual Report" {
			title = n
		}
		return true
	})
	if title == nil || len(title.Prov) == 0 || title.Prov[0].BBox == nil {
		t.Fatalf("title or BBox missing")
	}
	bb := title.Prov[0].BBox
	wantY0 := 792.0 - 720.0 - 0.8*18
	wantY1 := 792.0 - 720.0 + 0.3*18
	if math.Abs(bb.Y0-wantY0) > 0.6 || math.Abs(bb.Y1-wantY1) > 0.6 {
		t.Errorf("title bbox Y = [%.2f, %.2f], want [%.2f, %.2f]", bb.Y0, bb.Y1, wantY0, wantY1)
	}
}

// TestPDFListNestingStyles: a nested PDF list projects as a nested GroupList
// under the parent item, Markdown indents nested items, and the PDF geometry
// export synthesizes target-format markers for marker-free list item text.
func TestPDFListNestingStyles(t *testing.T) {
	content := "BT /F1 10 Tf 72 700 Td (1. Outer) Tj ET\n" +
		"BT /F1 10 Tf 90 680 Td (1. Nested) Tj ET\n" +
		"BT /F1 10 Tf 72 660 Td (2. Outer two) Tj ET\n"
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding /BaseFont /Helvetica >>`)
	offsets[5] = buf.Len()
	fmt.Fprintf(&buf, "5 0 obj\n<< /Length %d >>\nstream\n%sendstream\nendobj\n", len(content), content)
	xref := buf.Len()
	buf.WriteString("xref\n0 6\n0000000000 65535 f\r\n")
	for n := 1; n <= 5; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)

	doc := parseSourceBytes(t, "nested-list.pdf", buf.Bytes())
	var rootList *Node
	Walk(doc, func(n *Node) bool {
		if rootList == nil && n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupList {
			rootList = n
		}
		return true
	})
	if rootList == nil || len(rootList.Children) != 2 {
		t.Fatalf("root list = %+v, want 2 items", rootList)
	}
	outer := doc.Node(rootList.Children[0])
	if outer == nil || outer.Text != "Outer" || len(outer.Children) != 1 {
		t.Fatalf("outer item = %+v, want nested list child", outer)
	}
	nested := doc.Node(outer.Children[0])
	if nested == nil || nested.Type != LabelGroup || nested.Group == nil || nested.Group.Kind != GroupList || len(nested.Children) != 1 {
		t.Fatalf("nested list = %+v, want 1 item", nested)
	}
	if inner := doc.Node(nested.Children[0]); inner == nil || inner.Text != "Nested" {
		t.Fatalf("nested item = %+v", inner)
	}
	md := Markdown(doc)
	for _, want := range []string{"\n1. Outer\n", "\n    1. Nested\n", "\n2. Outer two\n"} {
		if !strings.Contains(md, want) {
			t.Errorf("Markdown missing %q:\n%s", want, md)
		}
	}
	var pdf bytes.Buffer
	if err := PDF(doc, &pdf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	streams := pdfTestStreams(t, pdf.Bytes())
	for _, want := range []string{"312E204F75746572", "312E204E6573746564", "322E204F757465722074776F"} {
		if !strings.Contains(streams, want) {
			t.Errorf("re-exported PDF content stream missing marker text %q", want)
		}
	}
}
