package owl

// 书签反推升格夹具：正文行与书签文本同页相等 → 升为标题并锚层级；
// 弱包含（短书签词出现在长正文行内）不升。

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// buildOutlinePromotePDF 构造 2 页：全部 10 号常规字体（零启发式检出），
// 书签 "Summary"(L1)→p1、"2.1 Proofs"(L2)→p2、"Overview"(L1)→p2。
// p1/p2 各有一行与书签同文的正文行（应被反推升格）；p2 另有一行仅
// 弱包含 "Overview"（不得升格）。
func buildOutlinePromotePDF(t *testing.T) []byte {
	t.Helper()

	content1 := "BT /F1 10 Tf 72 660 Td (Summary) Tj ET\n" +
		"BT /F1 10 Tf 72 620 Td (Other body text on the first page) Tj ET\n"
	content2 := "BT /F1 10 Tf 72 660 Td (2.1 Proofs) Tj ET\n" +
		"BT /F1 10 Tf 72 620 Td (Overview of the proposed approach and related context) Tj ET\n" +
		"BT /F1 10 Tf 72 580 Td (Another ordinary body line for padding here) Tj ET\n"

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
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /Outlines 10 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>`)
	writeObj(3, page(6))
	writeObj(4, page(7))
	writeStream(6, `<< /Length %d >>`, []byte(content1))
	writeStream(7, `<< /Length %d >>`, []byte(content2))
	writeObj(9, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeObj(10, `<< /Type /Outlines /First 11 0 R /Count 3 >>`)
	writeObj(11, `<< /Title (Summary) /Parent 10 0 R /First 12 0 R /Next 13 0 R /Dest [3 0 R /Fit] >>`)
	writeObj(12, `<< /Title (2.1 Proofs) /Parent 11 0 R /Dest [4 0 R /Fit] >>`)
	writeObj(13, `<< /Title (Overview) /Parent 10 0 R /Prev 11 0 R /Dest [4 0 R /Fit] >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 14\n0000000000 65535 f\r\n")
	for n := 1; n <= 13; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 14 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFOutlinePromote 反推升格：相等匹配升为标题并取书签层级；
// 弱包含的长正文行不升；无匹配的正文行不受影响。
func TestPDFOutlinePromote(t *testing.T) {
	doc := parseSourceBytes(t, "promote.pdf", buildOutlinePromotePDF(t))
	levels := map[string]int{}
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle || n.Type == LabelSectionHeader {
			levels[n.Text] = n.Level
		}
		return true
	})
	for text, want := range map[string]int{
		"Summary":    1,
		"2.1 Proofs": 2,
	} {
		if got, ok := levels[text]; !ok {
			t.Errorf("正文行 %q 应被书签反推升格, 检出集: %v", text, levels)
		} else if got != want {
			t.Errorf("%q 层级 = %d, 期望 %d", text, got, want)
		}
	}
	for text := range levels {
		if strings.Contains(text, "Overview of") {
			t.Errorf("弱包含的长正文行不应升格: %q", text)
		}
	}
	if len(levels) != 2 {
		t.Errorf("应恰好升格 2 行, 实际 %v", levels)
	}
}
