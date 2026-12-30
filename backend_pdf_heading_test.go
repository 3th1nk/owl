package owl

// Heading-signal fixture: same-size bold subsections, explicit numbering levels,
// and exclusion of a rotated watermark stamp.

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/assemble"
)

// buildHeadingSignalsPDF builds a single page with an 18pt big title (font-size
// path), bold same-size "1 Overview" (numbering level 1) and "2.1 Details"
// (numbering level 2), two 10pt regular body lines, and a rotated watermark
// stamp line at the page edge (must be excluded from heading candidates).
// The /F2 font name containing Bold drives the bold signal.
func buildHeadingSignalsPDF(t *testing.T) []byte {
	t.Helper()

	content := "BT /F1 18 Tf 72 700 Td (Big Title) Tj ET\n" +
		"BT /F2 10 Tf 72 660 Td (1 Overview) Tj ET\n" +
		"BT /F2 10 Tf 72 640 Td (2.1 Details) Tj ET\n" +
		"BT /F1 10 Tf 72 600 Td (Body text line for the base size) Tj ET\n" +
		"BT /F1 10 Tf 72 580 Td (Another body line for base size) Tj ET\n" +
		"BT /F1 0 1 -1 0 560 400 Tm (arXiv:2612.16727v1  [cs.DS]) Tj ET\n"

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

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 4 0 R /F2 5 0 R >> >> /Contents 6 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding /BaseFont /Helvetica >>`)
	writeObj(5, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding /BaseFont /ArtifaktElement-Bold >>`)
	writeStream(6, `<< /Length %d >>`, []byte(content))

	xref := buf.Len()
	buf.WriteString("xref\n0 7\n0000000000 65535 f\r\n")
	for n := 1; n <= 6; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 7 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFHeadingSignals verifies detection of same-size bold subsections,
// numbering levels nested under the document title band, and exclusion of the
// rotated stamp.
func TestPDFHeadingSignals(t *testing.T) {
	doc := parseSourceBytes(t, "signals.pdf", buildHeadingSignalsPDF(t))
	levels := map[string]int{}
	var stampAsHeading bool
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle || n.Type == LabelSectionHeader {
			levels[n.Text] = n.Level
			if strings.Contains(n.Text, "arXiv:") {
				stampAsHeading = true
			}
		}
		return true
	})
	if stampAsHeading {
		t.Error("rotated watermark stamp should not be a heading")
	}
	for text, want := range map[string]int{
		"Big Title":   1,
		"1 Overview":  2,
		"2.1 Details": 3,
	} {
		if got, ok := levels[text]; !ok {
			t.Errorf("missing heading %q; detected set: %v", text, levels)
		} else if got != want {
			t.Errorf("%q level = %d, want %d", text, got, want)
		}
	}
	var titleNode *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle {
			titleNode = n
		}
		return true
	})
	if titleNode == nil || titleNode.Text != "Big Title" {
		t.Errorf("document title should be Big Title; got: %+v", titleNode)
	}
}

// lineHasHeadingMark gates struct-tree heading lines out of table input
// (heading marks survive table consumption; tagged-corpus batch).
func TestLineHasHeadingMark(t *testing.T) {
	marks := map[int64]bool{1<<32 | 7: true, 2<<32 | 3: true}
	if !lineHasHeadingMark(assemble.Line{Marks: map[int64]int{1<<32 | 7: 5, 1<<32 | 9: 2}}, marks) {
		t.Errorf("heading mark not detected")
	}
	if lineHasHeadingMark(assemble.Line{Marks: map[int64]int{1<<32 | 9: 7}}, marks) {
		t.Errorf("non-heading mark misdetected")
	}
	if lineHasHeadingMark(assemble.Line{}, marks) {
		t.Errorf("empty marks misdetected")
	}
}
