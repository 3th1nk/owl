package owl

// 结构树尾部特性夹具：孤儿元素（仅 ParentTree 可达）、/Alt 替代文本、
// /ActualText 替换、跨页表格（行按字形所在页拆段）。

import (
	"bytes"
	"fmt"
	"testing"
)

// buildTaggedTailPDF 单页：正文 P（/K 可达）、孤儿 H1（仅 ParentTree
// 可达）、ActualText 替换行、Figure /Alt（无文本内容）。
func buildTaggedTailPDF(t *testing.T) []byte {
	t.Helper()

	content := "/P<</MCID 0>>BDC BT /F1 10 Tf 72 700 Td (Plain body paragraph) Tj ET EMC\n" +
		"/H1<</MCID 1>>BDC BT /F1 10 Tf 72 650 Td (Orphan Heading Text) Tj ET EMC\n" +
		"/P<</MCID 2>>BDC BT /F1 10 Tf 72 600 Td (Raw Glyphs) Tj ET EMC\n"

	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /StructTreeRoot 6 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 0 /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, []byte(content))
	// /K 只挂 docEl；orphanEl 仅经 ParentTree 可达；figureEl 挂 /K（/Alt）；
	// actualEl 挂 /K（/ActualText）。
	writeObj(6, `<< /Type /StructTreeRoot /K [7 0 R 10 0 R 11 0 R 13 0 R 14 0 R] /ParentTree 12 0 R >>`)
	writeObj(7, `<< /Type /StructElem /S /Document /P 6 0 R /K [8 0 R] >>`)
	writeObj(8, `<< /Type /StructElem /S /P /P 7 0 R /Pg 3 0 R /K 0 >>`)
	// 孤儿 H1：/K 树不可达，ParentTree key 0 的数组第二项。
	writeObj(9, `<< /Type /StructElem /S /H1 /P 6 0 R /Pg 3 0 R /K 1 >>`)
	writeObj(10, `<< /Type /StructElem /S /Figure /P 6 0 R /Pg 3 0 R /Alt (Quarterly results chart) /K 2 >>`)
	writeObj(13, `<< /Type /StructElem /S /Figure /P 6 0 R /Pg 3 0 R /Alt (bullet) /K 2 >>`)
	writeObj(14, `<< /Type /StructElem /S /Figure /P 6 0 R /Pg 3 0 R /Alt (bullet) /K 2 >>`)
	writeObj(11, `<< /Type /StructElem /S /P /P 6 0 R /Pg 3 0 R /ActualText (Replaced Text) /K 2 >>`)
	// ParentTree：key 0（页 /StructParents）→ 元素引用数组（docEl 的 P
	// 与孤儿 H1；孤儿经此处可达）。
	writeObj(12, `<< /Type /NumberTree /Nums [0 [9 0 R 8 0 R]] >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 15\n0000000000 65535 f\r\n")
	for n := 1; n <= 14; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 15 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestPDFStructTail(t *testing.T) {
	doc := parseSourceBytes(t, "tagged-tail.pdf", buildTaggedTailPDF(t))
	texts := map[string]bool{}
	alts := map[string]bool{}
	Walk(doc, func(n *Node) bool {
		if n.Text != "" {
			texts[n.Text] = true
			if n.Attrs["pdf.part"] == "alt" {
				alts[n.Text] = true
			}
		}
		return true
	})
	// 孤儿元素：/K 不可达的 H1 仍升为标题。
	found := false
	Walk(doc, func(n *Node) bool {
		if n.Text == "Orphan Heading Text" && (n.Type == LabelTitle || n.Type == LabelSectionHeader) {
			found = true
		}
		return true
	})
	if !found {
		t.Errorf("孤儿 H1 未升为标题, 检出集: %v", texts)
	}
	// /ActualText：替换文本在、原始字形文本不在。
	if !texts["Replaced Text"] {
		t.Errorf("/ActualText 替换文本未出现: %v", texts)
	}
	if texts["Raw Glyphs"] {
		t.Errorf("/ActualText 原始字形文本应被替换: %v", texts)
	}
	// /Alt：替代文本正文层输出且带 pdf.part=alt。
	if !alts["Quarterly results chart"] {
		t.Errorf("/Alt 替代文本未投影(pdf.part=alt): %v", alts)
	}
	// 装饰性过滤：同文 ≥2 的替代文本整组不投影。
	if alts["bullet"] {
		t.Errorf("装饰性 Alt（同文 2 次）应被过滤: %v", alts)
	}
	_ = fmt.Sprintf
}

// buildTaggedCrossPagePDF 双页跨页表格：Table 三行——首行字形在页 1，
// 后两行字形在页 2；期望按页拆段输出两张表。
func buildTaggedCrossPagePDF(t *testing.T) []byte {
	t.Helper()

	content1 := "/TD<</MCID 0>>BDC BT /F1 10 Tf 72 700 Td (P1 cell) Tj ET EMC\n"
	content2 := "/TD<</MCID 1>>BDC BT /F1 10 Tf 72 700 Td (P2 first) Tj ET EMC\n" +
		"/TD<</MCID 2>>BDC BT /F1 10 Tf 72 660 Td (P2 second) Tj ET EMC\n"

	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< /Length %d >>\nstream\n", num, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /StructTreeRoot 6 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 7 0 R] /Count 2 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 0 /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, []byte(content1))
	writeObj(6, `<< /Type /StructTreeRoot /K [9 0 R] >>`)
	writeObj(7, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 1 /Resources << /Font << /F1 4 0 R >> >> /Contents 8 0 R >>`)
	writeStream(8, []byte(content2))
	writeObj(9, `<< /Type /StructElem /S /Table /P 6 0 R /K [10 0 R 11 0 R 12 0 R] >>`)
	writeObj(10, `<< /Type /StructElem /S /TR /P 9 0 R /K [13 0 R] >>`)
	writeObj(11, `<< /Type /StructElem /S /TR /P 9 0 R /K [14 0 R] >>`)
	writeObj(12, `<< /Type /StructElem /S /TR /P 9 0 R /K [15 0 R] >>`)
	writeObj(13, `<< /Type /StructElem /S /TD /P 10 0 R /Pg 3 0 R /K 0 >>`)
	writeObj(14, `<< /Type /StructElem /S /TD /P 11 0 R /Pg 7 0 R /K 1 >>`)
	writeObj(15, `<< /Type /StructElem /S /TD /P 12 0 R /Pg 7 0 R /K 2 >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 16\n0000000000 65535 f\r\n")
	for n := 1; n <= 15; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 16 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFStructCrossPageTable 跨页续表：行按字形所在页拆段，页 1 一段
// （1 行），页 2 一段（2 行），段内行序保持。
func TestPDFStructCrossPageTable(t *testing.T) {
	doc := parseSourceBytes(t, "tagged-crosspage.pdf", buildTaggedCrossPagePDF(t))
	var tables []*TableData
	var pages []int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tables = append(tables, n.Table)
			pages = append(pages, n.Prov[0].Page)
		}
		return true
	})
	if len(tables) != 2 {
		t.Fatalf("表格数 = %d, 期望 2（按页拆段）", len(tables))
	}
	if pages[0] != 1 || pages[1] != 2 {
		t.Errorf("段页码 = %v, 期望 [1 2]", pages)
	}
	if tables[0].Rows != 1 || tables[0].Cells[0][0].Text != "P1 cell" {
		t.Errorf("页 1 段 = %v, 期望 1x1 [P1 cell]", tables[0])
	}
	if tables[1].Rows != 2 || tables[1].Cells[0][0].Text != "P2 first" || tables[1].Cells[1][0].Text != "P2 second" {
		t.Errorf("页 2 段 = %v, 期望 2x1 [P2 first P2 second]", tables[1])
	}
}
