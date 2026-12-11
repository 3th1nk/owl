package assemble

import (
	"math"
	"sort"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// Table 为线框检测出的表格（用户空间坐标，原点左下）。
type Table struct {
	X0, Y0, X1, Y1 float64 // 包围盒
	RowY           []float64
	ColX           []float64
	Cells          [][]string // 文本网格，按行列
}

// 检测参数（保守值）。
const (
	axisTolerance = 1.0  // 水平/垂直判定容差（pt）
	mergeGap      = 5.0  // 共线段合并的最大间隙（pt）
	sameLineTol   = 3.0  // 同线判定容差（薄矩形画线产生相距线厚的双线）
	minCell       = 5.0   // 单元格最小边长（pt）
	maxRowsCols   = 200   // 行列数上限
)

// DetectTables 从矢量线段中检测线框表格，并把落入单元格的文本行
// 标记为已消耗。返回表格与消耗的行下标集合。
func DetectTables(segs []interpret.Seg, lines []Line, pageWidth, pageHeight float64) ([]*Table, map[int]bool) {
	consumed := map[int]bool{}
	hLines, vLines := rulingLines(segs, pageWidth, pageHeight)
	if len(hLines) < 2 || len(vLines) < 2 {
		return nil, consumed
	}

	ys := centers(hLines)
	xs := centers(vLines)
	if len(ys)-1 < 1 || len(xs)-1 < 1 || len(ys) > maxRowsCols+1 || len(xs) > maxRowsCols+1 {
		return nil, consumed
	}

	// 表格顶行在前：行边界按 y 降序（PDF 用户空间 y 向上），列按 x 升序。
	sort.Sort(sort.Reverse(sort.Float64Slice(ys)))
	t := &Table{RowY: ys, ColX: xs, X0: xs[0], Y0: ys[len(ys)-1], X1: xs[len(xs)-1], Y1: ys[0]}
	t.Cells = make([][]string, len(ys)-1)
	for r := range t.Cells {
		t.Cells[r] = make([]string, len(xs)-1)
	}

	// 文本行按其中心点落入单元格归格。
	hitCells := 0
	for i, ln := range lines {
		cx := (ln.X0 + ln.X1) / 2
		cy := ln.Y
		col := findSpan(xs, cx)
		row := findSpan(ys, cy)
		if col < 0 || row < 0 {
			continue
		}
		if t.Cells[row][col] != "" {
			t.Cells[row][col] += "\n" + ln.Text
		} else {
			t.Cells[row][col] = ln.Text
		}
		consumed[i] = true
		hitCells++
	}
	// 有文本的格子太少：判定为装饰线，撤销消耗。
	if hitCells < 2 {
		return nil, map[int]bool{}
	}
	return []*Table{t}, consumed
}

// rulingLines 把线段分为水平与垂直跨距线（过滤短段并合并共线段）。
// 最小长度以短边为基准，表格竖线的长度跟随表格而非页高。
func rulingLines(segs []interpret.Seg, pageWidth, pageHeight float64) (hLines, vLines []span) {
	minEdge := math.Min(pageWidth, pageHeight)
	minH := minEdge * 0.12
	minV := minEdge * 0.08
	var rawH, rawV []span
	for _, s := range segs {
		switch {
		case math.Abs(s.Y0-s.Y1) <= axisTolerance && math.Abs(s.X1-s.X0) >= minH:
			y := (s.Y0 + s.Y1) / 2
			rawH = append(rawH, span{pos: y, from: math.Min(s.X0, s.X1), to: math.Max(s.X0, s.X1)})
		case math.Abs(s.X0-s.X1) <= axisTolerance && math.Abs(s.Y1-s.Y0) >= minV:
			x := (s.X0 + s.X1) / 2
			rawV = append(rawV, span{pos: x, from: math.Min(s.Y0, s.Y1), to: math.Max(s.Y0, s.Y1)})
		}
	}
	return mergeSpans(rawH), mergeSpans(rawV)
}

// span 为共线合并后的跨距。
type span struct {
	pos       float64 // 共线坐标（水平线的 y / 垂直线的 x）
	from, to  float64 // 跨距范围
}

// centers 提取跨距的中心坐标并排序。
func centers(spans []span) []float64 {
	var out []float64
	for _, s := range spans {
		out = append(out, s.pos)
	}
	sort.Float64s(out)
	return out
}

// mergeSpans 合并共线跨距：位置相差 ≤1pt 视为同线，间隙 ≤mergeGap 合并。
func mergeSpans(raw []span) []span {
	if len(raw) == 0 {
		return nil
	}
	sort.Slice(raw, func(i, j int) bool {
		if raw[i].pos != raw[j].pos {
			return raw[i].pos < raw[j].pos
		}
		return raw[i].from < raw[j].from
	})
	var out []span
	cur := raw[0]
	for _, s := range raw[1:] {
		if math.Abs(s.pos-cur.pos) <= sameLineTol && s.from <= cur.to+mergeGap {
			cur.to = math.Max(cur.to, s.to)
			cur.pos = (cur.pos + s.pos) / 2
			continue
		}
		out = append(out, cur)
		cur = s
	}
	out = append(out, cur)
	// 去重：同一位置合并后只留一条。
	var dedup []span
	for i, s := range out {
		if i > 0 && math.Abs(s.pos-dedup[len(dedup)-1].pos) <= sameLineTol {
			last := &dedup[len(dedup)-1]
			last.from = math.Min(last.from, s.from)
			last.to = math.Max(last.to, s.to)
			continue
		}
		dedup = append(dedup, s)
	}
	return dedup
}

// findSpan 返回坐标所在格子的下标（边界集合分隔的区间，升序降序
// 均可），不在任何区间内返回 -1。
func findSpan(boundaries []float64, v float64) int {
	for i := 0; i+1 < len(boundaries); i++ {
		lo, hi := boundaries[i], boundaries[i+1]
		if lo > hi {
			lo, hi = hi, lo
		}
		if v >= lo && v <= hi {
			return i
		}
	}
	return -1
}
