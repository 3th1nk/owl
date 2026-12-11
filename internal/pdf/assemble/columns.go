package assemble

import (
	"math"
	"sort"
)

// 多栏阅读顺序：检测页内垂直空白带并按栏重排行序（xy-cut 简化版，
// 最多一层检测）。参数为保守值：空白带 ≥ 页宽 8%、栏数 2–3、
// 每栏 ≥3 行才生效，否则维持单栏原序。

const (
	columnGapRatio = 0.08 // 空白带最小宽度（页宽比例）
	maxColumns     = 3
	minLinesPerCol = 3
)

// OrderColumns 检测垂直空白带并按栏（左→右）重排行序。
// 未满足分栏条件时原样返回（单栏假设）。
func OrderColumns(lines []Line, pageWidth float64) []Line {
	if len(lines) < minLinesPerCol*2 || pageWidth <= 0 {
		return lines
	}
	// 行区间按 x0 排序，扫描空白带。
	sorted := make([]Line, len(lines))
	copy(sorted, lines)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].X0 < sorted[j].X0 })

	minGap := pageWidth * columnGapRatio
	type band struct{ from, to float64 }
	var bands []band

	coverEnd := math.Inf(-1)
	for _, ln := range sorted {
		if coverEnd > -math.MaxFloat64/2 && ln.X0-coverEnd >= minGap {
			bands = append(bands, band{coverEnd, ln.X0})
			if len(bands) >= maxColumns-1 {
				break
			}
		}
		coverEnd = math.Max(coverEnd, ln.X1)
	}
	if len(bands) == 0 {
		return lines
	}

	// 按带切栏：每行归入其中心所在栏。
	cuts := make([]float64, 0, len(bands)*2+2)
	cuts = append(cuts, math.Inf(-1))
	for _, b := range bands {
		cuts = append(cuts, b.from, b.to)
	}
	cuts = append(cuts, math.Inf(1))

	cols := make([][]Line, len(bands)+1)
	for _, ln := range lines {
		center := (ln.X0 + ln.X1) / 2
		for c := 0; c+1 < len(cuts); c += 2 {
			if center >= cuts[c] && center <= cuts[c+1] {
				cols[c/2] = append(cols[c/2], ln)
				break
			}
		}
	}
	// 应用条件：全部栏非空且每栏行数达标。
	for _, col := range cols {
		if len(col) < minLinesPerCol {
			return lines
		}
	}

	var out []Line
	for _, col := range cols {
		out = append(out, col...)
	}
	return out
}
