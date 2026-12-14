package assemble

import (
	"math"
	"sort"
)

// 多栏阅读顺序：检测页内垂直空白带并按栏重排行序（xy-cut 简化版）。
// 参数为保守值：空白带 ≥ 页宽 8%、单层栏数 2–4、每栏 ≥3 行才生效，
// 否则维持单栏原序；栏内满足宽/行数守卫时继续递归子切。

const (
	columnGapRatio = 0.08 // 空白带最小宽度（页宽比例）
	maxColumns     = 4
	minLinesPerCol = 3
)

// OrderColumns 检测垂直空白带并按栏（左→右）重排行序。
// 栏内递归子切（深度封顶 4）——多栏与深层嵌套栏布局均受益。
// 未满足分栏条件时原样返回（单栏假设）。
func OrderColumns(lines []Line, pageWidth float64) []Line {
	return orderColumnsRec(lines, pageWidth, 0)
}

// maxRecursionDepth 最大递归分栏深度（窄栏与行数守卫自然中止浅层布局）。
const maxRecursionDepth = 4

func orderColumnsRec(lines []Line, width float64, depth int) []Line {
	if depth >= maxRecursionDepth || len(lines) < minLinesPerCol*2 || width <= 0 {
		return lines
	}
	// 行区间按 x0 排序，扫描空白带。
	sorted := make([]Line, len(lines))
	copy(sorted, lines)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].X0 < sorted[j].X0 })

	minGap := width * columnGapRatio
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
		// 栏宽足够时递归子切（窄侧栏/页眉碎片不再下钻）。
		colW := colXExtent(col)
		if len(col) >= minLinesPerCol*2 && colW > width*columnGapRatio*3 {
			out = append(out, orderColumnsRec(col, colW, depth+1)...)
		} else {
			out = append(out, col...)
		}
	}
	return out
}

// colXExtent 返回一组行的横向跨度。
func colXExtent(col []Line) float64 {
	x0, x1 := col[0].X0, col[0].X1
	for _, ln := range col[1:] {
		if ln.X0 < x0 {
			x0 = ln.X0
		}
		if ln.X1 > x1 {
			x1 = ln.X1
		}
	}
	return x1 - x0
}
