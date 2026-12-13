package owl

// 标题信号夹具：同字号粗体小节、显式编号分层、旋转水印戳排除。

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// buildHeadingSignalsPDF 构造单页：18 号大标题（字号路径）、粗体同
// 字号的 "1 Overview"（编号 1 级）与 "2.1 Details"（编号 2 级）、
// 10 号常规正文两行、页缘旋转水印戳一行（须排除在标题候选外）。
// /F2 带 Bold 字体名驱动粗体信号。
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

// TestPDFHeadingSignals 同字号粗体小节检出、编号分层、旋转戳排除。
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
		t.Error("旋转水印戳不应成为标题")
	}
	for text, want := range map[string]int{
		"Big Title":   1,
		"1 Overview":  1,
		"2.1 Details": 2,
	} {
		if got, ok := levels[text]; !ok {
			t.Errorf("缺少标题 %q,检出集: %v", text, levels)
		} else if got != want {
			t.Errorf("%q 层级 = %d, 期望 %d", text, got, want)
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
		t.Errorf("文档标题应为 Big Title, 实际: %+v", titleNode)
	}
}
