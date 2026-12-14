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

// buildTaggedAltGeomPDF /Alt 几何夹具：图像 XObject（Im0，数据不解码）
// 经 cm 定位 Do 绘制；Figure /Alt 经 OBJR /Obj 指向 Im0——期望 Alt 节点
// 携带放置包围盒并按阅读序投影（先于下方正文行）。
func buildTaggedAltGeomPDF(t *testing.T) []byte {
	t.Helper()

	content := "q 100 0 0 80 200 500 cm /Im0 Do Q\n" +
		"/P<</MCID 0>>BDC BT /F1 10 Tf 72 450 Td (Below the chart) Tj ET EMC\n"

	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dict string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n<< %s /Length %d >>\nstream\n", num, dict, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}

	writeObj(1, `<< /Type /Catalog /Pages 2 0 R /StructTreeRoot 6 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /StructParents 0 /Resources << /Font << /F1 4 0 R >> /XObject << /Im0 7 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, ``, []byte(content))
	writeObj(6, `<< /Type /StructTreeRoot /K [8 0 R] >>`)
	// 图像数据不需有效（owl 不解码图像），仅占位。
	writeStream(7, `/Type /XObject /Subtype /Image /Width 2 /Height 2 /BitsPerComponent 8 /ColorSpace /DeviceRGB`, []byte("000000000000"))
	writeObj(8, `<< /Type /StructElem /S /Figure /P 6 0 R /Pg 3 0 R /Alt (Results chart) /K [9 0 R] >>`)
	writeObj(9, `<< /Type /StructElem /Type /OBJR /P 8 0 R /Pg 3 0 R /Obj 7 0 R >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 10\n0000000000 65535 f\r\n")
	for n := 1; n <= 9; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 10 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFStructAltGeometry /Alt 几何：OBJR→图像 Do 放置包围盒回填 Alt
// 节点（翻转后 200/212/300/292±1），且按阅读序先于下方正文行投影。
func TestPDFStructAltGeometry(t *testing.T) {
	doc := parseSourceBytes(t, "tagged-altgeom.pdf", buildTaggedAltGeomPDF(t))
	var order []string
	var altBBox *Rect
	Walk(doc, func(n *Node) bool {
		if n.Attrs["pdf.part"] == "alt" {
			order = append(order, "alt:"+n.Text)
			if n.Prov != nil && n.Prov[0].BBox != nil {
				altBBox = n.Prov[0].BBox
			}
			return true
		}
		if n.Text == "Below the chart" {
			order = append(order, "body")
		}
		return true
	})
	if altBBox == nil {
		t.Fatalf("/Alt 节点无包围盒")
	}
	want := Rect{X0: 200, Y0: 792 - 580, X1: 300, Y1: 792 - 500}
	if diff := (Rect{X0: altBBox.X0 - want.X0, Y0: altBBox.Y0 - want.Y0,
		X1: altBBox.X1 - want.X1, Y1: altBBox.Y1 - want.Y1}); diff.X0 > 1 || diff.Y0 > 1 ||
		diff.X1 < -1 || diff.X1 > 1 || diff.Y1 < -1 || diff.Y1 > 1 {
		t.Errorf("/Alt 包围盒 = %v, 期望 ≈ %v", *altBBox, want)
	}
	altIdx, bodyIdx := -1, -1
	for i, s := range order {
		if s == "alt:Results chart" {
			altIdx = i
		}
		if s == "body" {
			bodyIdx = i
		}
	}
	if altIdx < 0 || bodyIdx < 0 || altIdx > bodyIdx {
		t.Errorf("/Alt 应按阅读序先于下方正文行, 顺序: %v", order)
	}
}

// TestPDFStructLayoutTableAndSpacerCols 布局表深判别与纯空 spacer 列裁剪：
// ① 两列"空列 + 正文列"的布局表降回文本流（不成表、文字不丢）；
// ② 真实 3 列表（含全空 spacer 中间列与全宽合并头）裁为 2 列且 ColSpan 同步收缩。
func TestPDFStructLayoutTableAndSpacerCols(t *testing.T) {
	// 1. 构造含两列单内容列布局表的 Tagged PDF，验证不产出 LabelTable 而回流正文。
	content := "/TD<</MCID 0>>BDC BT /F1 10 Tf 180 700 Td (Layout para one) Tj ET EMC\n" +
		"/TD<</MCID 1>>BDC BT /F1 10 Tf 180 680 Td (Layout para two) Tj ET EMC\n"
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
	writeObj(6, `<< /Type /StructTreeRoot /K [7 0 R] >>`)
	writeObj(7, `<< /Type /StructElem /S /Table /P 6 0 R /K [8 0 R 9 0 R] >>`)
	// 每行两格：左格空（无 MCID），右格持正文。
	writeObj(8, `<< /Type /StructElem /S /TR /P 7 0 R /K [10 0 R 11 0 R] >>`)
	writeObj(9, `<< /Type /StructElem /S /TR /P 7 0 R /K [12 0 R 13 0 R] >>`)
	writeObj(10, `<< /Type /StructElem /S /TD /P 8 0 R >>`)
	writeObj(11, `<< /Type /StructElem /S /TD /P 8 0 R /Pg 3 0 R /K 0 >>`)
	writeObj(12, `<< /Type /StructElem /S /TD /P 9 0 R >>`)
	writeObj(13, `<< /Type /StructElem /S /TD /P 9 0 R /Pg 3 0 R /K 1 >>`)
	xref := buf.Len()
	buf.WriteString("xref\n0 14\n0000000000 65535 f\r\n")
	for n := 1; n <= 13; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 14 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)

	doc := parseSourceBytes(t, "layout-table.pdf", buf.Bytes())
	var tables int
	var texts []string
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tables++
		}
		if n.Type == LabelText {
			texts = append(texts, n.Text)
		}
		return true
	})
	if tables != 0 {
		t.Errorf("单内容列布局表应降回文本流, 实际产出 %d 张表", tables)
	}
	if len(texts) < 2 || texts[0] != "Layout para one" || texts[1] != "Layout para two" {
		t.Errorf("布局表降级后正文缺失: %v", texts)
	}

	// 2. stripSpacerCols：3 列中第 1 列为纯空 spacer 列，第 0 行跨全表 3 列 → 裁为 2 列且 ColSpan=2。
	td := &TableData{
		Rows: 3,
		Cols: 3,
		Cells: [][]Cell{
			{{Text: "Title", ColSpan: 3, Header: true}, {}, {}},
			{{Text: "K1"}, {}, {Text: "V1"}},
			{{Text: "K2"}, {}, {Text: "V2"}},
		},
	}
	stripSpacerCols(td)
	if td.Cols != 2 || len(td.Cells[0]) != 2 || td.Cells[0][0].ColSpan != 2 {
		t.Fatalf("spacer 列裁剪结果不符: Cols=%d Row0=%+v", td.Cols, td.Cells[0])
	}
	if td.Cells[1][0].Text != "K1" || td.Cells[1][1].Text != "V1" || td.Cells[2][1].Text != "V2" {
		t.Errorf("裁剪后数据错位: %+v", td.Cells)
	}
}
