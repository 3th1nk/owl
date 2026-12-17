package ocr

// 表格几何兜底（wire-less 表）的单元测试：合成 OCR 框序列，验证
// 行聚类（按 y 重叠）、列边界（行内间隙中点投票）与网格重建。

import "testing"

// mkLine 造一个轴对齐的 OCR 文本框（四点多边形）。
func mkLine(x0, y0, x1, y1 float64, text string) Line {
	return Line{
		Poly: [4][2]float64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}},
		Text: text,
	}
}

func TestGeoFallbackWirelessTable(t *testing.T) {
	// 5 行 × 2 列的无线框表：每行被检测器拆成左（名称）与右（数值）两个框
	var lines []Line
	for i := 0; i < 5; i++ {
		y := float64(i * 20)
		lines = append(lines,
			mkLine(0, y, 100, y+12, "name"+string(rune('A'+i))),
			mkLine(150, y, 200, y+12, "42"),
		)
	}
	res := geoFallback(lines)
	if res == nil {
		t.Fatal("geoFallback 返回 nil，应给出网格")
	}
	if res.Rows != 5 || res.Cols != 2 {
		t.Fatalf("网格 = %d×%d, 期望 5×2", res.Rows, res.Cols)
	}
	// 第 0 行两格文本
	var r0 []string
	for _, c := range res.Cells {
		if c.Row == 0 {
			r0 = append(r0, c.Text)
		}
	}
	if len(r0) != 2 || r0[0] != "nameA" || r0[1] != "42" {
		t.Fatalf("第 0 行格文本 = %v, 期望 [nameA 42]", r0)
	}
	// 第 4 行
	var r4 []string
	for _, c := range res.Cells {
		if c.Row == 4 {
			r4 = append(r4, c.Text)
		}
	}
	if len(r4) != 2 || r4[0] != "nameE" || r4[1] != "42" {
		t.Fatalf("第 4 行格文本 = %v, 期望 [nameE 42]", r4)
	}
}

func TestGeoFallbackGuards(t *testing.T) {
	// 单框单行（普通文本块）：无行内间隙 → 无列 → 不出网格
	var single []Line
	for i := 0; i < 6; i++ {
		y := float64(i * 20)
		single = append(single, mkLine(0, y, 200, y+12, "一行正文"))
	}
	if res := geoFallback(single); res != nil {
		t.Fatalf("单列文本块不应出网格，却得到 %d×%d", res.Rows, res.Cols)
	}

	// 行数不足 4：不出网格
	var few []Line
	for i := 0; i < 3; i++ {
		y := float64(i * 20)
		few = append(few, mkLine(0, y, 100, y+12, "a"), mkLine(150, y, 200, y+12, "b"))
	}
	if res := geoFallback(few); res != nil {
		t.Fatalf("行数不足不应出网格，却得到 %d×%d", res.Rows, res.Cols)
	}

	// 每行只有一个框（表被逐行合并成整行文本）：有行无列 → 不出网格
	var merged []Line
	for i := 0; i < 6; i++ {
		y := float64(i * 20)
		merged = append(merged, mkLine(0, y, 200, y+12, "整行文本"))
	}
	if res := geoFallback(merged); res != nil {
		t.Fatalf("整行文本不应出网格，却得到 %d×%d", res.Rows, res.Cols)
	}

	// 并列文本列表（无格线、两列都是文字）：GT 标注为"1 行 + 格内换行"，
	// 几何网格会把格内换行误拆成行 → 无数值列时不出网格
	var prose []Line
	for i := 0; i < 6; i++ {
		y := float64(i * 20)
		prose = append(prose, mkLine(0, y, 100, y+12, "Old English"), mkLine(150, y, 220, y+12, "Modern French"))
	}
	if res := geoFallback(prose); res != nil {
		t.Fatalf("并列文本列表不应出网格，却得到 %d×%d", res.Rows, res.Cols)
	}
}

func TestGeoRowClusters(t *testing.T) {
	// 同一行的两个框（y 重叠）应聚为一行；不同行分开
	lines := []Line{
		mkLine(0, 0, 50, 12, "a"),
		mkLine(150, 1, 200, 13, "b"),
		mkLine(0, 30, 50, 42, "c"),
		mkLine(150, 31, 200, 43, "d"),
	}
	boxes := geoBoxesOf(lines)
	rows := geoRowClusters(boxes)
	if len(rows) != 2 {
		t.Fatalf("行聚类数 = %d, 期望 2", len(rows))
	}
	if len(rows[0]) != 2 || len(rows[1]) != 2 {
		t.Fatalf("每行框数 = %d/%d, 期望 2/2", len(rows[0]), len(rows[1]))
	}
}
