package ocr

// 表格几何兜底（wire-less 表）：SLANet 是**有线框**结构模型，遇到没有
// 格线、靠点线/空白分列的表（报纸行情表、汇率表典型）只给得出列、切不
// 出行——整表退化成 1 行。这类表的行信息其实散在几何里：检测器把一行
// 拆成左右多个框（wire-less 表行内空白宽，检测器不合并），按 y 聚类即
// 可还原行；列边界取各行相邻框间隙的中点并按行投票。
//
// 触发条件保守：仅当 SLANet 结果退化（行数 ≤2）而几何行数 ≥4 且几何
// 列数 ≥2 时启用——有线框表走原路径，不受影响。
//
// 参照：数字版 PDF 路径的对偶实现是 internal/pdf/assemble/tables_stream.go
// （行=行、列=空白走廊）；本文件是其在扫描件/图像侧的对应物。

import (
	"math"
	"sort"
	"strings"
)

// geoBox 为一个 OCR 文本框的轴对齐包围盒与文本。
type geoBox struct {
	x0, y0, x1, y1 float64
	text           string
}

// geoCell 为几何网格的一格：文本片段与包围盒。
type geoCell struct {
	texts          []string
	x0, y0, x1, y1 float64
}

// geoBoxesOf 取行框的轴对齐包围盒（OCR 框是四点多边形）。
func geoBoxesOf(lines []Line) []geoBox {
	out := make([]geoBox, 0, len(lines))
	for _, l := range lines {
		if l.Text == "" {
			continue
		}
		b := geoBox{x0: math.Inf(1), y0: math.Inf(1), x1: math.Inf(-1), y1: math.Inf(-1), text: l.Text}
		for _, p := range l.Poly {
			b.x0 = math.Min(b.x0, p[0])
			b.y0 = math.Min(b.y0, p[1])
			b.x1 = math.Max(b.x1, p[0])
			b.y1 = math.Max(b.y1, p[1])
		}
		out = append(out, b)
	}
	return out
}

// geoRowClusters 把框按 y 聚类成行（返回每行的框下标）。判据：框的 y
// 区间与当前行的 y 区间重叠 ≥40% 较小高度即同行；行内框按 x 升序。
func geoRowClusters(boxes []geoBox) [][]int {
	ord := make([]int, len(boxes))
	for i := range ord {
		ord[i] = i
	}
	sort.Slice(ord, func(a, b int) bool {
		ca := (boxes[ord[a]].y0 + boxes[ord[a]].y1) / 2
		cb := (boxes[ord[b]].y0 + boxes[ord[b]].y1) / 2
		return ca < cb
	})
	var rows [][]int
	var cur []int
	curY0, curY1 := math.Inf(1), math.Inf(-1)
	for _, i := range ord {
		b := boxes[i]
		if len(cur) > 0 {
			ov := math.Min(curY1, b.y1) - math.Max(curY0, b.y0)
			small := math.Min(curY1-curY0, b.y1-b.y0)
			if small > 0 && ov/small >= 0.4 {
				cur = append(cur, i)
				curY0 = math.Min(curY0, b.y0)
				curY1 = math.Max(curY1, b.y1)
				continue
			}
			rows = append(rows, cur)
		}
		cur = []int{i}
		curY0, curY1 = b.y0, b.y1
	}
	if len(cur) > 0 {
		rows = append(rows, cur)
	}
	for _, r := range rows {
		sort.Slice(r, func(a, b int) bool { return boxes[r[a]].x0 < boxes[r[b]].x0 })
	}
	return rows
}

// geoColumnBounds 由各行相邻框的间隙求列边界：间隙中点为候选，按位置
// 聚类（容差 = 中位框宽的 15%），保留被 ≥半数多框行支持的边界。
func geoColumnBounds(rows [][]int, boxes []geoBox) []float64 {
	// 多框行数与中位框宽
	multi := 0
	var widths []float64
	for _, r := range rows {
		if len(r) >= 2 {
			multi++
		}
		for _, i := range r {
			widths = append(widths, boxes[i].x1-boxes[i].x0)
		}
	}
	if multi == 0 {
		return nil
	}
	sort.Float64s(widths)
	medW := widths[len(widths)/2]
	tol := 0.15 * medW
	if tol < 2 {
		tol = 2
	}
	type cand struct {
		x     float64
		votes int
	}
	var cands []cand
	for _, r := range rows {
		if len(r) < 2 {
			continue
		}
		for k := 0; k+1 < len(r); k++ {
			a, b := boxes[r[k]], boxes[r[k+1]]
			gap := b.x0 - a.x1
			if gap <= 0 {
				continue
			}
			cands = append(cands, cand{x: (a.x1 + b.x0) / 2, votes: 1})
		}
	}
	if len(cands) == 0 {
		return nil
	}
	sort.Slice(cands, func(a, b int) bool { return cands[a].x < cands[b].x })
	var groups []cand
	for _, c := range cands {
		if len(groups) > 0 && c.x-groups[len(groups)-1].x <= tol {
			g := &groups[len(groups)-1]
			g.x = (g.x*float64(g.votes) + c.x) / float64(g.votes+1)
			g.votes++
			continue
		}
		groups = append(groups, c)
	}
	need := multi / 2
	var bounds []float64
	for _, g := range groups {
		if g.votes >= need && g.votes >= 1 {
			bounds = append(bounds, g.x)
		}
	}
	return bounds
}

// geoHasNumericColumn 判据：网格内至少一列以数值为主（数字字符占比
// ≥ 0.3，且该列文字量足够）。列内文字量下限避免"一格一个数字"凑出
// 假信号。
func geoHasNumericColumn(grid [][]*geoCell, cols int) bool {
	const minRatio = 0.15
	const minRunes = 4
	for c := 0; c < cols; c++ {
		digits, total := 0, 0
		for r := range grid {
			acc := grid[r][c]
			if acc == nil {
				continue
			}
			for _, t := range acc.texts {
				for _, ru := range t {
					total++
					if ru >= '0' && ru <= '9' {
						digits++
					}
				}
			}
		}
		if total >= minRunes && float64(digits)/float64(total) >= minRatio {
			return true
		}
	}
	return false
}

// geoFallback 由 OCR 框几何重建表格网格。SLANet 结果退化（行数 ≤2）
// 且几何行数 ≥4、几何列数 ≥2 时启用；否则返回 nil 走原路径。
func geoFallback(lines []Line) *TableResult {
	boxes := geoBoxesOf(lines)
	if len(boxes) < 4 {
		return nil
	}
	rows := geoRowClusters(boxes)
	if len(rows) < 4 {
		return nil
	}
	bounds := geoColumnBounds(rows, boxes)
	if len(bounds) == 0 {
		return nil
	}
	// 列区间：左沿、各边界、右沿
	left := math.Inf(1)
	right := math.Inf(-1)
	for _, b := range boxes {
		left = math.Min(left, b.x0)
		right = math.Max(right, b.x1)
	}
	edges := append([]float64{left}, bounds...)
	edges = append(edges, right)
	cols := len(edges) - 1

	// 格文本与包围盒
	grid := make([][]*geoCell, len(rows))
	for i := range grid {
		grid[i] = make([]*geoCell, cols)
	}
	multiRows := 0
	for ri, r := range rows {
		pieces := 0
		for _, bi := range r {
			b := boxes[bi]
			cx := (b.x0 + b.x1) / 2
			col := -1
			for c := 0; c < cols; c++ {
				if cx >= edges[c] && cx <= edges[c+1] {
					col = c
					break
				}
			}
			if col < 0 {
				continue
			}
			pieces++
			acc := grid[ri][col]
			if acc == nil {
				acc = &geoCell{x0: b.x0, y0: b.y0, x1: b.x1, y1: b.y1}
				grid[ri][col] = acc
			}
			acc.texts = append(acc.texts, b.text)
			acc.x0 = math.Min(acc.x0, b.x0)
			acc.y0 = math.Min(acc.y0, b.y0)
			acc.x1 = math.Max(acc.x1, b.x1)
			acc.y1 = math.Max(acc.y1, b.y1)
		}
		if pieces >= 2 {
			multiRows++
		}
	}
	// 多数行应分布到 ≥2 列（否则是单栏文本块而非表格）
	if multiRows*2 < len(rows) {
		return nil
	}
	// 格文本长度守卫：布局误判（两端对齐的正文被拆成多框）时格内是整段
	// 正文，真表格格通常很短。对齐数字版 stream 路径的同类守卫
	// （internal/pdf/assemble/tables_stream.go 的 maxCellLen=300）。
	const maxCellRunes = 300
	for _, b := range boxes {
		if len([]rune(b.text)) > maxCellRunes {
			return nil
		}
	}
	// 列数上限：正常表格列数在个位到几十，逾百视为误判
	if cols > 100 {
		return nil
	}
	// 数值列信号：wire-less **数据表**（报纸行情表、汇率表、统计表）含
	// 数值列，行的对应关系成立，几何网格即真网格；而并列文本列表（教材
	// 词汇表、双栏正文块）GT 标注为"1 行 + 格内换行"，此时几何网格会把
	// 格内换行误拆成行、破坏原有结果——这类表不含数值列。
	// 判据：网格内至少一列以数值为主（数字字符占比 ≥ 阈值）。
	if !geoHasNumericColumn(grid, cols) {
		return nil
	}
	res := &TableResult{Rows: len(rows), Cols: cols}
	for ri := range grid {
		for ci := range grid[ri] {
			acc := grid[ri][ci]
			if acc == nil {
				continue
			}
			res.Cells = append(res.Cells, TableCell{
				Row: ri, Col: ci, RowSpan: 1, ColSpan: 1,
				Text: strings.Join(acc.texts, "\n"),
				Box:  [8]float64{acc.x0, acc.y0, acc.x1, acc.y0, acc.x1, acc.y1, acc.x0, acc.y1},
			})
		}
	}
	return res
}
