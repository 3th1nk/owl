package assemble

import (
	"testing"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// segAt 快捷构造水平/垂直线段。
func segAt(x0, y0, x1, y1 float64) interpret.Seg {
	return interpret.Seg{X0: x0, Y0: y0, X1: x1, Y1: y1}
}

func TestDetectTableGrid(t *testing.T) {
	// 2×3 网格：4 条水平线（y=600,550,500）3 条 + 垂直线（x=72,255,438,620）4 条。
	// 水平线取 3 条即可构成 2 行。
	var segs []interpret.Seg
	for _, y := range []float64{600, 550, 500} {
		segs = append(segs, segAt(72, y, 620, y))
	}
	for _, x := range []float64{72, 255, 438, 620} {
		segs = append(segs, segAt(x, 500, x, 600))
	}
	lines := []Line{
		{Text: "名称", X0: 100, X1: 140, Y: 570, Size: 12, PageHeight: 792},
		{Text: "值", X0: 300, X1: 330, Y: 570, Size: 12, PageHeight: 792},
		{Text: "甲", X0: 100, X1: 120, Y: 520, Size: 12, PageHeight: 792},
		{Text: "落在表格外的正文内容足够长", X0: 72, X1: 400, Y: 300, Size: 12, PageHeight: 792},
	}

	tables, consumed := DetectTables(segs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("表格数 = %d, 期望 1", len(tables))
	}
	tb := tables[0]
	if len(tb.Cells) != 2 || len(tb.Cells[0]) != 3 {
		t.Fatalf("网格规模 = %dx%d, 期望 2x3", len(tb.Cells), len(tb.Cells[0]))
	}
	if tb.Cells[0][0] != "名称" || tb.Cells[1][0] != "甲" {
		t.Errorf("单元格关联不符: %+v", tb.Cells) // 期望 [1][0]=甲
	}
	if !consumed[0] || !consumed[2] {
		t.Error("表格内文本行应被消耗")
	}
	if consumed[3] {
		t.Error("表格外文本行不应被消耗")
	}
}

func TestDetectTableRejectsDecorativeLines(t *testing.T) {
	// 单条装饰横线 + 随机文本：不成表。
	segs := []interpret.Seg{segAt(72, 300, 620, 300)}
	lines := []Line{
		{Text: "普通正文内容足够长不误判", X0: 72, X1: 400, Y: 299, Size: 12, PageHeight: 792},
		{Text: "另一行正文内容同样足够长", X0: 72, X1: 400, Y: 280, Size: 12, PageHeight: 792},
	}
	tables, consumed := DetectTables(segs, lines, 612, 792)
	if len(tables) != 0 {
		t.Errorf("装饰线不应成表: %d", len(tables))
	}
	if len(consumed) != 0 {
		t.Error("不应消耗任何文本行")
	}
}

func TestShortSegmentsFiltered(t *testing.T) {
	// 短线段（低于最小长度）应被过滤，不成表。
	var segs []interpret.Seg
	for _, y := range []float64{600, 550, 500} {
		segs = append(segs, segAt(72, y, 120, y)) // 48pt < 612×0.12
	}
	for _, x := range []float64{72, 255, 438, 620} {
		segs = append(segs, segAt(x, 500, x, 600))
	}
	tables, _ := DetectTables(segs, nil, 612, 792)
	if len(tables) != 0 {
		t.Errorf("短线段不应成表: %d", len(tables))
	}
}
