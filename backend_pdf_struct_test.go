package owl

// 结构树标题锚定夹具：全部 10 号常规字体（零启发式检出），标题只能
// 来自结构树。覆盖四个机制：RoleMap 自定义角色（/MyHead→/H2）、裸整
// 数 MCID 的祖先 /Pg 回退（内层元素无 /Pg）、Form XObject 内容（MCR
// /Stm，独立 MCID 命名空间）、结构树优先于书签锚定（书签给 L1，结构
// 树给 L2，取结构树）。

import (
	"bytes"
	"fmt"
	"testing"
)

func buildTaggedPDF(t *testing.T) []byte {
	t.Helper()

	content := "/H1<</MCID 0>>BDC BT /F1 10 Tf 72 700 Td (Tagged Section H2) Tj ET EMC\n" +
		"/P<</MCID 1>>BDC BT /F1 10 Tf 72 650 Td (Plain body paragraph line) Tj ET EMC\n" +
		"/Fm0 Do\n" +
		"BT /F1 10 Tf 72 550 Td (Untagged plain text line) Tj ET\n"
	formContent := "/H1<</MCID 0>>BDC BT /F1 10 Tf 72 600 Td (Form Heading Line) Tj ET EMC\n"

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

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /Outlines 20 0 R /StructTreeRoot 11 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 0 /Resources << /Font << /F1 4 0 R >> /XObject << /Fm0 6 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, `<< /Length %d >>`, []byte(content))
	writeStream(6, `<< /Type /XObject /Subtype /Form /BBox [0 0 612 792] /StructParents 1 /Resources << /Font << /F1 4 0 R >> >> /Length %d >>`, []byte(formContent))
	// 结构树：H1 包装（有 /Pg）→ MyHead（RoleMap→H2，无 /Pg，裸整数
	// MCID 0，/Pg 从祖先回退）；正文 P 兄弟；H3 经 MCR 指向 Form 内容。
	writeObj(11, `<< /Type /StructTreeRoot /K [12 0 R 14 0 R 16 0 R] /RoleMap 13 0 R >>`)
	writeObj(12, `<< /Type /StructElem /S /H1 /P 11 0 R /Pg 3 0 R /K [15 0 R] >>`)
	writeObj(13, `<< /MyHead /H2 >>`)
	writeObj(15, `<< /Type /StructElem /S /MyHead /P 12 0 R /K 0 >>`)
	writeObj(14, `<< /Type /StructElem /S /P /P 11 0 R /Pg 3 0 R /K 1 >>`)
	writeObj(16, `<< /Type /StructElem /S /H3 /P 11 0 R /Pg 3 0 R /K << /Type /MCR /Pg 3 0 R /MCID 0 /Stm 6 0 R >> >>`)
	// 书签给同一标题 L1：结构树优先时应保留结构树的 L2。
	writeObj(20, `<< /Type /Outlines /First 21 0 R /Count 1 >>`)
	writeObj(21, `<< /Title (Tagged Section H2) /Parent 20 0 R /Dest [3 0 R /Fit] >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 22\n0000000000 65535 f\r\n")
	for n := 1; n <= 21; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 22 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFStructTreeAnchoring 结构树锚定：RoleMap、/Pg 继承、Form MCR
// 与结构树优先于书签四个机制各验一行。
func TestPDFStructTreeAnchoring(t *testing.T) {
	doc := parseSourceBytes(t, "tagged.pdf", buildTaggedPDF(t))
	levels := map[string]int{}
	kinds := map[string]Label{}
	Walk(doc, func(n *Node) bool {
		if n.Text != "" {
			levels[n.Text] = n.Level
			kinds[n.Text] = n.Type
		}
		return true
	})
	want := map[string]struct {
		level int
		kind  Label
	}{
		"Tagged Section H2":         {2, LabelTitle}, // 最小层级标题 → DocTitle
		"Form Heading Line":         {3, LabelSectionHeader},
		"Plain body paragraph line": {0, LabelText},
		"Untagged plain text line":  {0, LabelText},
	}
	for text, w := range want {
		if _, ok := levels[text]; !ok {
			t.Errorf("缺失节点 %q, 检出集: %v", text, levels)
			continue
		}
		if levels[text] != w.level || kinds[text] != w.kind {
			t.Errorf("%q level=%d kind=%v, 期望 level=%d kind=%v", text, levels[text], kinds[text], w.level, w.kind)
		}
	}
	if len(levels) != len(want) {
		t.Errorf("节点数 = %d, 期望 %d, 检出集: %v", len(levels), len(want), levels)
	}
}
