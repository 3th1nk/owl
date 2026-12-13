package owl

// 结构树标题锚定夹具：全部 10 号常规字体（零启发式检出），标题只能
// 来自结构树。覆盖四个机制：RoleMap 自定义角色（/MyHead→/H2）、裸整
// 数 MCID 的祖先 /Pg 回退（内层元素无 /Pg）、Form XObject 内容（MCR
// /Stm，独立 MCID 命名空间）、结构树优先于书签锚定（书签给 L1，结构
// 树给 L2，取结构树）。

import (
	"bytes"
	"fmt"
	"os"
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
	// 书签给同一标题 L1：书签来自 outline 层级，强匹配时校正标签层级
	//（LO 类"标签按样式名数字映射"缺陷的按对改写）→ 取书签的 L1。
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
// 与书签校正标签层级四个机制各验一行。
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
		// 结构树 H2 + 书签 L1 → 书签校正为 L1（DocTitle 在锚定重算时
		// 落在首个最小层级标题上，此后书签只改层级不改标志）。
		"Tagged Section H2":         {1, LabelTitle},
		"Form Heading Line":         {3, LabelSectionHeader}, // 无书签 → 结构树层级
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

// TestPDFStructTreeSamples 入库 tagged 样本的回归断言：LibreOffice
// docx 导出（Heading 1–3）、Edge 打印 PDF（H1–H6）、typst 编译
// （H1–H6）、pdf.js Form XObject MCR（两个 H1）。
func TestPDFStructTreeSamples(t *testing.T) {
	cases := []struct {
		file string
		want map[string]int // 行文本 → 层级
	}{
		{"testdata/pdf/tagged-lo-heading123.pdf", map[string]int{
			"First paragraph":  1,
			"Second paragraph": 2,
			"Third paragraph":  3,
		}},
		{"testdata/pdf/tagged-edge-h1toh6.pdf", map[string]int{
			"Getting Started":    1,
			"Installation":       2,
			"Prerequisites":      3,
			"Configuration":      2,
			"Advanced Options":   4,
			"Experimental Flags": 5,
			"Internal Knobs":     6,
			"Troubleshooting":    2,
		}},
		{"testdata/pdf/tagged-typst-h1toh6.pdf", map[string]int{
			"Level One Heading":   1,
			"Level Two Heading":   2,
			"Level Three Heading": 3,
			"Level Four Heading":  4,
			"Level Five Heading":  5,
			"Level Six Heading":   6,
		}},
		{"testdata/pdf/tagged-form-mcr.pdf", map[string]int{
			"World":    1,
			"Page two": 1,
		}},
	}
	for _, tc := range cases {
		data, err := os.ReadFile(tc.file)
		if err != nil {
			t.Fatalf("%s: %v", tc.file, err)
		}
		doc := parseSourceBytes(t, tc.file, data)
		got := map[string]int{}
		Walk(doc, func(n *Node) bool {
			if n.Type == LabelTitle || n.Type == LabelSectionHeader {
				got[n.Text] = n.Level
			}
			return true
		})
		for text, want := range tc.want {
			if lvl, ok := got[text]; !ok {
				t.Errorf("%s: 标题 %q 未检出, 检出集 %v", tc.file, text, got)
			} else if lvl != want {
				t.Errorf("%s: %q 层级 = %d, 期望 %d", tc.file, text, lvl, want)
			}
		}
	}
}

// buildTaggedListTablePDF 构造列表 + 表格夹具（单页，StructParents 0）：
// 外层无序列表两项（第二项折行两行，验条目合并）、内层嵌套有序列表
// 一项（层级 1）、结构树表格三行（表头行 / 无边框跨列行 / 普通行，
// 验 ColSpan 网格放置）。全部 10 号常规字体，零启发式检出。
func buildTaggedListTablePDF(t *testing.T) []byte {
	t.Helper()

	content := "/Lbl<</MCID 0>>BDC BT /F1 10 Tf 72 700 Td (- ) Tj ET EMC\n" +
		"/LBody<</MCID 1>>BDC BT /F1 10 Tf 84 700 Td (Outer first) Tj ET EMC\n" +
		"/LBody<</MCID 2>>BDC BT /F1 10 Tf 72 680 Td (wrapped line one) Tj ET EMC\n" +
		"/LBody<</MCID 3>>BDC BT /F1 10 Tf 72 660 Td (wrapped line two) Tj ET EMC\n" +
		"/Lbl<</MCID 4>>BDC BT /F1 10 Tf 108 640 Td (1.) Tj ET EMC\n" +
		"/LBody<</MCID 5>>BDC BT /F1 10 Tf 124 640 Td (Inner first) Tj ET EMC\n" +
		"/TH<</MCID 6>>BDC BT /F1 10 Tf 72 600 Td (HeadA) Tj ET EMC\n" +
		"/TH<</MCID 7>>BDC BT /F1 10 Tf 200 600 Td (HeadB) Tj ET EMC\n" +
		"/TD<</MCID 8>>BDC BT /F1 10 Tf 72 580 Td (Wide) Tj ET EMC\n" +
		"/TD<</MCID 9>>BDC BT /F1 10 Tf 72 560 Td (B1) Tj ET EMC\n" +
		"/TD<</MCID 10>>BDC BT /F1 10 Tf 200 560 Td (B2) Tj ET EMC\n" +
		"/TD<</MCID 11>>BDC BT /F1 10 Tf 72 540 Td (Cell note) Tj ET EMC\n" +
		"/H3<</MCID 12>>BDC BT /F1 10 Tf 72 520 Td (Heading In Cell) Tj ET EMC\n"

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
	writeObj(6, `<< /Type /StructTreeRoot /K [7 0 R 17 0 R] >>`)
	// 列表：L > LI1[Lbl0, LBody1, LI2[LBody2,3], LIn > LI3[Lbl4, LBody5]。
	writeObj(7, `<< /Type /StructElem /S /L /P 6 0 R /K [8 0 R] >>`)
	writeObj(8, `<< /Type /StructElem /S /LI /P 7 0 R /K [9 0 R 10 0 R 11 0 R 13 0 R] >>`)
	writeObj(9, `<< /Type /StructElem /S /Lbl /P 8 0 R /Pg 3 0 R /K 0 >>`)
	writeObj(10, `<< /Type /StructElem /S /LBody /P 8 0 R /Pg 3 0 R /K 1 >>`)
	writeObj(11, `<< /Type /StructElem /S /LI /P 8 0 R /K [12 0 R] >>`)
	writeObj(12, `<< /Type /StructElem /S /LBody /P 11 0 R /Pg 3 0 R /K [2 3] >>`)
	writeObj(13, `<< /Type /StructElem /S /L /P 8 0 R /K [14 0 R] >>`)
	writeObj(14, `<< /Type /StructElem /S /LI /P 13 0 R /K [15 0 R 16 0 R] >>`)
	writeObj(15, `<< /Type /StructElem /S /Lbl /P 14 0 R /Pg 3 0 R /K 4 >>`)
	writeObj(16, `<< /Type /StructElem /S /LBody /P 14 0 R /Pg 3 0 R /K 5 >>`)
	// 表格：TR1[TH,TH] / TR2[TD ColSpan2] / TR3[TD,TD]。
	writeObj(17, `<< /Type /StructElem /S /Table /P 6 0 R /K [18 0 R 21 0 R 23 0 R 26 0 R] >>`)
	writeObj(18, `<< /Type /StructElem /S /TR /P 17 0 R /K [19 0 R 20 0 R] >>`)
	writeObj(19, `<< /Type /StructElem /S /TH /P 18 0 R /Pg 3 0 R /K 6 >>`)
	writeObj(20, `<< /Type /StructElem /S /TH /P 18 0 R /Pg 3 0 R /K 7 >>`)
	writeObj(21, `<< /Type /StructElem /S /TR /P 17 0 R /K [22 0 R] >>`)
	writeObj(22, `<< /Type /StructElem /S /TD /P 21 0 R /Pg 3 0 R /A << /O /Table /ColSpan 2 >> /K 8 >>`)
	writeObj(23, `<< /Type /StructElem /S /TR /P 17 0 R /K [24 0 R 25 0 R] >>`)
	writeObj(24, `<< /Type /StructElem /S /TD /P 23 0 R /Pg 3 0 R /K 9 >>`)
	writeObj(25, `<< /Type /StructElem /S /TD /P 23 0 R /Pg 3 0 R /K 10 >>`)
	// TD 内嵌 H3（Word 语义：单元格里的标题段落）：H 标记只升标题
	// 不进格，同行 P 仍进格；标题行不被表格认领。
	writeObj(26, `<< /Type /StructElem /S /TR /P 17 0 R /K [27 0 R] >>`)
	writeObj(27, `<< /Type /StructElem /S /TD /P 26 0 R /Pg 3 0 R /K [28 0 R 29 0 R] >>`)
	writeObj(28, `<< /Type /StructElem /S /P /P 27 0 R /Pg 3 0 R /K 11 >>`)
	writeObj(29, `<< /Type /StructElem /S /H3 /P 27 0 R /Pg 3 0 R /K 12 >>`)

	xref := buf.Len()
	buf.WriteString("xref\n0 30\n0000000000 65535 f\r\n")
	for n := 1; n <= 29; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 30 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestPDFStructListTable 结构树列表与表格语义：条目合并（折行两行
// 归一条）、嵌套层级（内层 1）、Lbl 符号剥离、表格网格与 ColSpan
// 放置、表头标记、表格行从文本流排除。
func TestPDFStructListTable(t *testing.T) {
	doc := parseSourceBytes(t, "tagged-list-table.pdf", buildTaggedListTablePDF(t))
	var items []string
	levels := map[string]int{}
	var tables []*TableData
	Walk(doc, func(n *Node) bool {
		switch n.Type {
		case LabelListItem:
			items = append(items, n.Text)
			lvl, _ := n.Attrs["pdf.level"].(int)
			levels[n.Text] = lvl
		case LabelTable:
			tables = append(tables, n.Table)
		case LabelText:
			if n.Text != "Cell note" {
				t.Errorf("表格/列表内容泄漏为正文: %q", n.Text)
			}
		}
		return true
	})
	wantItems := []struct {
		text  string
		level int
	}{
		{"Outer first", 0},
		{"wrapped line one wrapped line two", 0},
		{"Inner first", 1},
	}
	// TD 内嵌 H3:标题节点在 IR 中升为标题（本夹具唯一最小层级 →
	// DocTitle → LabelTitle；同类多标题时为 LabelSectionHeader）。
	found := false
	Walk(doc, func(n *Node) bool {
		if (n.Type == LabelSectionHeader || n.Type == LabelTitle) && n.Text == "Heading In Cell" {
			found = true
			if n.Level != 3 {
				t.Errorf("格内标题 %q 层级 = %d, 期望 3", n.Text, n.Level)
			}
		}
		return true
	})
	if !found {
		t.Errorf("TD 内嵌 H3 应升为标题节点 %q", "Heading In Cell")
	}
	if len(items) != len(wantItems) {
		t.Fatalf("列表项 = %v, 期望 %d 条", items, len(wantItems))
	}
	for i, w := range wantItems {
		if items[i] != w.text {
			t.Errorf("列表项[%d] = %q, 期望 %q", i, items[i], w.text)
		} else if levels[items[i]] != w.level {
			t.Errorf("%q 层级 = %d, 期望 %d", items[i], levels[items[i]], w.level)
		}
	}
	if len(tables) != 1 {
		t.Fatalf("表格数 = %d, 期望 1", len(tables))
	}
	td := tables[0]
	if td.Rows != 4 || td.Cols != 2 {
		t.Fatalf("网格 = %dx%d, 期望 4x2", td.Rows, td.Cols)
	}
	checks := []struct {
		r, c   int
		text   string
		header bool
		rs, cs int
	}{
		{0, 0, "HeadA", true, 0, 0},
		{0, 1, "HeadB", true, 0, 0},
		{1, 0, "Wide", false, 0, 2},
		{1, 1, "", false, 0, 0},
		{2, 0, "B1", false, 0, 0},
		{2, 1, "B2", false, 0, 0},
		{3, 0, "Cell note", false, 0, 0},
		{3, 1, "", false, 0, 0},
	}
	for _, ck := range checks {
		c := td.Cells[ck.r][ck.c]
		if c.Text != ck.text || c.Header != ck.header || c.RowSpan != ck.rs || c.ColSpan != ck.cs {
			t.Errorf("Cell[%d][%d] = {%q header=%v rs=%d cs=%d}, 期望 {%q header=%v rs=%d cs=%d}",
				ck.r, ck.c, c.Text, c.Header, c.RowSpan, c.ColSpan, ck.text, ck.header, ck.rs, ck.cs)
		}
	}
}
