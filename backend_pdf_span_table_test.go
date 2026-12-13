package owl

// 线框表格的合并单元格（线段几何）：span-table.pdf 由 LibreOffice 从带
// gridSpan+vMerge 的手工 docx 转出（构造脚本见会话记录；SHA-256 见
// testdata/README.md）。LO 渲染为 4 物理列：A1+B1 横跨 c0+c1（首行内
// 分隔竖线缺失）、B2/B3/B4 横跨 c1+c2（分隔竖线仅首行存在）、A2 纵跨
// r1-r2（内部横线左段缺失）。

import (
	"os"
	"testing"
)

func TestPDFSpanTable(t *testing.T) {
	raw, err := os.ReadFile("testdata/pdf/span-table.pdf")
	if err != nil {
		t.Fatalf("读样本: %v", err)
	}
	doc := parseSourceBytes(t, "span-table.pdf", raw)
	var tables []*TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tables = append(tables, n.Table)
		}
		return true
	})
	if len(tables) != 1 {
		t.Fatalf("表格数 = %d, 期望 1", len(tables))
	}
	td := tables[0]
	if td.Rows != 4 || td.Cols != 4 {
		t.Fatalf("网格 = %dx%d, 期望 4x4", td.Rows, td.Cols)
	}
	want := []struct {
		r, c   int
		text   string
		rs, cs int
	}{
		// LO 对 gridSpan/tcW 矛盾的渲染:4 物理列,首行 A1+B1 横跨 c0+c1、
		// C1 横跨 c2+c3(竖线 170.7/270.7 均在首行缺失);r1-r3 的 B 格
		// 横跨 c1+c2(竖线 220.7 仅首行存在);A2 纵跨 r1-r2。
		{0, 0, "A1+B1", 1, 2},
		{0, 2, "C1", 1, 2},
		{1, 0, "A2", 2, 1},
		{1, 1, "B2", 1, 2},
		{2, 1, "B3", 1, 2},
		{3, 0, "A4", 1, 1},
		{3, 1, "B4", 1, 2},
		{3, 3, "C4", 1, 1},
	}
	for _, w := range want {
		c := td.Cells[w.r][w.c]
		if c.Text != w.text || c.RowSpan != w.rs || c.ColSpan != w.cs {
			t.Errorf("cell(%d,%d) = %q span %dx%d, 期望 %q span %dx%d",
				w.r, w.c, c.Text, c.RowSpan, c.ColSpan, w.text, w.rs, w.cs)
		}
	}
	// 占位格抽查：A2 的 rowspan 覆盖 r2c0；A1+B1 的 colspan 覆盖 r0c1
	if td.Cells[2][0].RowSpan != 0 || td.Cells[2][0].Text != "" {
		t.Errorf("r2c0 应为 A2 跨度的占位格: %+v", td.Cells[2][0])
	}
	if td.Cells[0][1].ColSpan != 0 || td.Cells[0][1].Text != "" {
		t.Errorf("r0c1 应为 A1+B1 跨度的占位格: %+v", td.Cells[0][1])
	}
	// C2/C3 在 c3 列（LO 的 4 物理列渲染，c2 为 B 列跨度的后半）
	if td.Cells[1][3].Text != "C2" || td.Cells[2][3].Text != "C3" {
		t.Errorf("C 列落位不符: %+v %+v", td.Cells[1][3], td.Cells[2][3])
	}
}
