package assemble

import (
	"testing"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// segAt 快捷构造水平/垂直线段。
func segAt(x0, y0, x1, y1 float64) interpret.Seg {
	return interpret.Seg{X0: x0, Y0: y0, X1: x1, Y1: y1}
}

// glyphAt 快捷构造字形（中心 (X+X1)/2 归格用）。
func glyphAt(text string, x0, y, size float64) interpret.Glyph {
	return interpret.Glyph{Text: text, X: x0, X1: x0 + float64(len([]rune(text)))*size*0.6, Y: y, Size: size}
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
	glyphs := []interpret.Glyph{
		glyphAt("名称", 100, 570, 12),
		glyphAt("值", 300, 570, 12),
		glyphAt("甲", 100, 520, 12),
		glyphAt("落在表格外的正文内容足够长", 72, 300, 12),
	}
	lines := []Line{
		{Text: "名称", X0: 100, X1: 140, Y: 570, Size: 12, PageHeight: 792},
		{Text: "值", X0: 300, X1: 330, Y: 570, Size: 12, PageHeight: 792},
		{Text: "甲", X0: 100, X1: 120, Y: 520, Size: 12, PageHeight: 792},
		{Text: "落在表格外的正文内容足够长", X0: 72, X1: 400, Y: 300, Size: 12, PageHeight: 792},
	}

	tables, consumed := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("表格数 = %d, 期望 1", len(tables))
	}
	tb := tables[0]
	if len(tb.Cells) != 2 || len(tb.Cells[0]) != 3 {
		t.Fatalf("网格规模 = %dx%d, 期望 2x3", len(tb.Cells), len(tb.Cells[0]))
	}
	if tb.Cells[0][0].Text != "名称" || tb.Cells[1][0].Text != "甲" {
		t.Errorf("单元格关联不符: %+v", tb.Cells) // 期望 [1][0]=甲
	}
	if tb.Cells[0][0].RowSpan != 1 || tb.Cells[0][0].ColSpan != 1 {
		t.Errorf("普通格跨度应为 1: %+v", tb.Cells[0][0])
	}
	if !consumed[0] || !consumed[2] {
		t.Error("表格内文本行应被消耗")
	}
	if consumed[3] {
		t.Error("表格外文本行不应被消耗")
	}
}

func TestDetectTableColSpan(t *testing.T) {
	// 2 行 3 列网格,首行内部分隔竖线缺失 → colspan 2。
	var segs []interpret.Seg
	for _, y := range []float64{600, 550, 500} {
		segs = append(segs, segAt(72, y, 620, y))
	}
	// 列线 72/255/438/620,但 x=255 在首行段(550..600)缺失
	segs = append(segs, segAt(72, 500, 72, 600), segAt(620, 500, 620, 600))
	segs = append(segs, segAt(255, 500, 255, 550), segAt(438, 500, 438, 600))
	glyphs := []interpret.Glyph{
		glyphAt("跨两列", 100, 570, 12),
		glyphAt("右侧", 460, 570, 12),
	}
	lines := []Line{
		{Text: "跨两列", X0: 100, X1: 240, Y: 570, Size: 12, PageHeight: 792},
		{Text: "右侧", X0: 460, X1: 500, Y: 570, Size: 12, PageHeight: 792},
	}
	tables, _ := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("表格数 = %d, 期望 1", len(tables))
	}
	tb := tables[0]
	if tb.Cells[0][0].ColSpan != 2 || tb.Cells[0][0].Text != "跨两列" {
		t.Errorf("首格应 colspan=2 且持文本: %+v", tb.Cells[0][0])
	}
	if tb.Cells[0][1].RowSpan != 0 || tb.Cells[0][1].ColSpan != 0 {
		t.Errorf("占位格应为零值: %+v", tb.Cells[0][1])
	}
	if tb.Cells[0][2].ColSpan != 1 || tb.Cells[0][2].Text != "右侧" {
		t.Errorf("第三列格: %+v", tb.Cells[0][2])
	}
}

func TestDetectTableRowSpan(t *testing.T) {
	// 3 行 2 列网格,左列首行横线段缺失 → rowspan 2。
	var segs []interpret.Seg
	// 横线:600/525/500 全线;550 仅右段(左列 r0 与 r1 之间无横线)
	for _, y := range []float64{600, 525, 500} {
		segs = append(segs, segAt(72, y, 620, y))
	}
	segs = append(segs, segAt(346, 550, 620, 550))
	for _, x := range []float64{72, 346, 620} {
		segs = append(segs, segAt(x, 500, x, 600))
	}
	glyphs := []interpret.Glyph{
		glyphAt("跨两行", 100, 565, 12),
		glyphAt("右上", 460, 565, 12),
	}
	lines := []Line{
		{Text: "跨两行", X0: 100, X1: 160, Y: 565, Size: 12, PageHeight: 792},
		{Text: "右上", X0: 460, X1: 500, Y: 565, Size: 12, PageHeight: 792},
	}
	tables, _ := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("表格数 = %d, 期望 1", len(tables))
	}
	tb := tables[0]
	if tb.Cells[0][0].RowSpan != 2 || tb.Cells[0][0].Text != "跨两行" {
		t.Errorf("首格应 rowspan=2 且持文本: %+v", tb.Cells[0][0])
	}
	if tb.Cells[1][0].RowSpan != 0 || tb.Cells[1][0].ColSpan != 0 {
		t.Errorf("r1c0 应为 rowspan 覆盖的占位格: %+v", tb.Cells[1][0])
	}
	if tb.Cells[2][0].RowSpan != 1 || tb.Cells[2][0].ColSpan != 1 {
		t.Errorf("r2c0 应为独立持有格: %+v", tb.Cells[2][0])
	}
}

func TestDetectSmallTable(t *testing.T) {
	// 小表格:竖线全长 40pt(远低于旧门槛 612×0.08=49pt),应被检测出。
	var segs []interpret.Seg
	for _, y := range []float64{600, 580, 560} {
		segs = append(segs, segAt(72, y, 250, y))
	}
	for _, x := range []float64{72, 160, 250} {
		segs = append(segs, segAt(x, 560, x, 600))
	}
	glyphs := []interpret.Glyph{
		glyphAt("甲", 80, 592, 8),
		glyphAt("乙", 170, 592, 8),
	}
	lines := []Line{
		{Text: "甲", X0: 80, X1: 100, Y: 592, Size: 8, PageHeight: 792},
		{Text: "乙", X0: 170, X1: 190, Y: 592, Size: 8, PageHeight: 792},
	}
	tables, _ := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("小表格应成表,得到 %d", len(tables))
	}
	if len(tables[0].Cells) != 2 || len(tables[0].Cells[0]) != 2 {
		t.Errorf("网格规模不符: %+v", tables[0].Cells)
	}
}

func TestDetectTableRejectsDecorativeLines(t *testing.T) {
	// 单条装饰横线 + 随机文本:不成表。
	segs := []interpret.Seg{segAt(72, 300, 620, 300)}
	lines := []Line{
		{Text: "普通正文内容足够长不误判", X0: 72, X1: 400, Y: 299, Size: 12, PageHeight: 792},
		{Text: "另一行正文内容同样足够长", X0: 72, X1: 400, Y: 280, Size: 12, PageHeight: 792},
	}
	tables, consumed := DetectTables(segs, nil, lines, 612, 792)
	if len(tables) != 0 {
		t.Errorf("装饰线不应成表: %d", len(tables))
	}
	if len(consumed) != 0 {
		t.Error("不应消耗任何文本行")
	}
}

func TestShortSegmentsFiltered(t *testing.T) {
	// 短横线段(低于最小长度)应被过滤,不成表。
	var segs []interpret.Seg
	for _, y := range []float64{600, 550, 500} {
		segs = append(segs, segAt(72, y, 120, y)) // 48pt < 612×0.12
	}
	for _, x := range []float64{72, 255, 438, 620} {
		segs = append(segs, segAt(x, 500, x, 600))
	}
	tables, _ := DetectTables(segs, nil, nil, 612, 792)
	if len(tables) != 0 {
		t.Errorf("短线段不应成表: %d", len(tables))
	}
}

// glyphSeg 构造一个文本段（流式检测的输入粒度）。
func glyphSeg(text string, x0, y, size float64) interpret.Glyph {
	w := float64(len([]rune(text))) * size * 0.55
	return interpret.Glyph{Text: text, X: x0, X1: x0 + w, Y: y, Size: size}
}

// TestDetectStreamTable 无线框表格：3 行 × 2 列的列对齐行组（无格线），
// 走廊在 90–130 之间；组外的两栏页半侧行与整行正文不得误判。
func TestDetectStreamTable(t *testing.T) {
	var lines []Line
	var glyphs []interpret.Glyph
	// 表格行（Y 降序）：3 行，走廊 [90,130]。
	rows := []struct {
		left, right string
		y           float64
	}{
		{"名称", "值", 600},
		{"甲", "1", 570},
		{"乙", "2", 540},
	}
	for _, r := range rows {
		l := glyphSeg(r.left, 40, r.y, 12)
		rr := glyphSeg(r.right, 140, r.y, 12)
		lines = append(lines, Line{Text: r.left + "  " + r.right, X0: 40, X1: 140 + float64(len([]rune(r.right)))*12*0.55, Y: r.y, Size: 12, PageHeight: 792})
		glyphs = append(glyphs, l, rr)
	}
	// 干扰 1：双栏页的半侧行（Y 在表格行之间穿插——左栏只有左侧内容）。
	lines = append(lines, Line{Text: "左栏正文没有右侧内容", X0: 40, X1: 200, Y: 585, Size: 12, PageHeight: 792})
	glyphs = append(glyphs, glyphSeg("左栏正文没有右侧内容", 40, 585, 12))
	// 干扰 2：整行正文（Y 更低，与表格行不连续）。
	lines = append(lines, Line{Text: "这是普通正文段落文字足够长一些", X0: 40, X1: 400, Y: 480, Size: 12, PageHeight: 792})
	glyphs = append(glyphs, glyphSeg("这是普通正文段落文字足够长一些", 40, 480, 12))

	tables, consumed := DetectStreamTables(lines, glyphs, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("流式表格数 = %d, 期望 1", len(tables))
	}
	tb := tables[0]
	cols := len(tb.Cells[0])
	if cols != 2 {
		t.Fatalf("列数 = %d, 期望 2", cols)
	}
	if len(tb.Cells) < 3 {
		t.Fatalf("行数 = %d, 期望 ≥3", len(tb.Cells))
	}
	if tb.Cells[0][0].Text != "名称" || tb.Cells[0][1].Text != "值" {
		t.Errorf("表头格不符: %q / %q", tb.Cells[0][0].Text, tb.Cells[0][1].Text)
	}
	if tb.Cells[2][1].Text != "2" {
		t.Errorf("数据格不符: %q", tb.Cells[2][1].Text)
	}
	// 消耗行：表格 3 行被消耗，干扰行不被消耗。
	consumedCount := 0
	for _, c := range consumed {
		if c {
			consumedCount++
		}
	}
	if consumedCount != 3 {
		t.Errorf("消耗行 %d, 期望 3", consumedCount)
	}
}

// TestDetectStreamRejectsParagraph 缩进段落与散列行不成表：无常驻走廊
// 时必须返回空（防多栏/缩进误判的核心护栏）。
func TestDetectStreamRejectsParagraph(t *testing.T) {
	var lines []Line
	var glyphs []interpret.Glyph
	// 整行正文：右侧参差，无一致内部走廊。
	for i, y := range []float64{600, 570, 540} {
		text := []string{"这是一段很长的正文内容第一行", "正文第二行内容不同长度", "第三行又不一样"}[i]
		l := glyphSeg(text, 40, y, 12)
		lines = append(lines, Line{Text: text, X0: 40, X1: 40 + float64(len([]rune(text)))*12*0.55, Y: y, Size: 12, PageHeight: 792})
		glyphs = append(glyphs, l)
	}
	tables, _ := DetectStreamTables(lines, glyphs, 612, 792)
	if len(tables) != 0 {
		t.Fatalf("段落误判为流式表 %d 个，期望 0", len(tables))
	}
}
