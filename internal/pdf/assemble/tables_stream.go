package assemble

// 无线框表格（stream 对齐策略）：无格线、纯文本列对齐的表格检测。
// 对线框检测未消耗的行，按 Y 序找连续行组——组内全部行的字形投影
// 存在一致的内部空白走廊（走廊两侧每行都有内容），即列对齐的表格
// 行组。保守护栏（防多栏/缩进段落误判）：
//   - ≥3 行、≥2 列；
//   - 每条走廊两侧每行均有内容（多栏页的半侧行直接淘汰）；
//   - 行距在 0.5×字号 与 3×字号 之间（表格行紧凑）；
//   - 走廊宽度 ≥ max(6pt, 0.8×字号)。
// 全量语料回归把关由攒批窗口承担（台账既定）。

import (
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// 流式检测参数。
const (
	streamMinRows   = 3   // 最少行数
	streamMinCorrW  = 6.0 // 走廊最小宽度（pt）
	streamCorrFontK = 0.8 // 走廊宽度 ≥ 0.8×字号
	streamPitchMinK = 0.5 // 行距 ≥ 0.5×字号
	streamPitchMaxK = 3.0 // 行距 ≤ 3×字号
	streamSegBandK  = 0.75
)

// DetectStreamTables 在无线框行中检测流式对齐表格。lines 为线框检测
// 未消耗的行（内部按 Y 降序重排）。返回表格与行下标消耗集合
// （下标对应传入 lines 的原始下标）。
func DetectStreamTables(lines []Line, glyphs []interpret.Glyph, pageWidth, pageHeight float64) ([]*Table, map[int]bool) {
	consumed := map[int]bool{}
	if len(lines) < streamMinRows {
		return nil, consumed
	}

	// 段落 → 行桶：段 y 落在行 Y ± 0.75×行字号 内且 x 在行范围内。
	segByLine := make([][]interpret.Glyph, len(lines))
	for _, g := range glyphs {
		for li, ln := range lines {
			if ln.Rotated {
				continue
			}
			band := streamSegBandK * ln.Size
			if band < 2 {
				band = 2
			}
			if g.Y < ln.Y-band || g.Y > ln.Y+band {
				continue
			}
			if g.X1 < ln.X0-2 || g.X > ln.X1+2 {
				continue
			}
			segByLine[li] = append(segByLine[li], g)
		}
	}

	// 按 Y 降序的行下标（表格顶行在前）。
	idx := make([]int, len(lines))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool { return lines[idx[a]].Y > lines[idx[b]].Y })

	var tables []*Table
	used := make([]bool, len(lines)) // idx 域内已入表
	for ai := 0; ai < len(idx); ai++ {
		if used[ai] {
			continue
		}
		grp := []int{idx[ai]}
		size := lines[idx[ai]].Size
		for bi := ai + 1; bi < len(idx); bi++ {
			if used[bi] {
				// 连续性被已入表行打断：组终止（表格行必须相邻）。
				break
			}
			cand := idx[bi]
			pitch := lines[grp[len(grp)-1]].Y - lines[cand].Y
			if pitch <= 0 {
				continue // 同 Y 竞争行（双栏另一半）：跳过不终止
			}
			if pitch < streamPitchMinK*size || pitch > streamPitchMaxK*size {
				break // 行距出界：组终止
			}
			candLines := append(grp, cand)
			if cs := corridorsFor(candLines, lines, segByLine, size); len(cs) >= 1 {
				grp = candLines
				if s := lines[cand].Size; s > size {
					size = s
				}
			} else {
				continue // 走廊失配：跳过该候选（噪声容忍；护栏由走廊两侧检查承担）
			}
		}
		if len(grp) < streamMinRows {
			continue
		}
		// 走廊最终判定（基于完整组）。
		cs := corridorsFor(grp, lines, segByLine, size)
		if len(cs) < 1 {
			continue
		}
		tbl, lineConsumed := buildStreamTable(grp, idx, cs, lines, segByLine, pageWidth)
		if tbl == nil {
			continue
		}
		tables = append(tables, tbl)
		for _, li := range lineConsumed {
			consumed[li] = true
			for ai2, ix := range idx {
				if ix == li {
					used[ai2] = true
				}
			}
		}
		ai = -1 // 重新扫描（used 已更新）
	}
	return tables, consumed
}

// corridorsFor 计算行组的内部空白走廊（组内所有行的字形投影均为空的
// x 区间，且走廊两侧每行都有内容）。返回走廊 [left,right] 列表（按 x 升序）。
func corridorsFor(grp []int, lines []Line, segByLine [][]interpret.Glyph, size float64) [][2]float64 {
	minW := streamCorrFontK * size
	if minW < streamMinCorrW {
		minW = streamMinCorrW
	}
	// 每行的字形 x 区间（按 X0 排序后合并）。
	type iv struct{ a, b float64 }
	perLine := make([][]iv, len(grp))
	for i, li := range grp {
		intervals := make([]iv, 0, len(segByLine[li]))
		for _, g := range segByLine[li] {
			if g.X1 <= g.X {
				continue
			}
			intervals = append(intervals, iv{g.X, g.X1})
		}
		sort.Slice(intervals, func(a, b int) bool { return intervals[a].a < intervals[b].a })
		merged := make([]iv, 0, len(intervals))
		for _, v := range intervals {
			if len(merged) > 0 && v.a <= merged[len(merged)-1].b {
				if v.b > merged[len(merged)-1].b {
					merged[len(merged)-1].b = v.b
				}
			} else {
				merged = append(merged, v)
			}
		}
		perLine[i] = merged
	}
	// 全组并集。
	union := append([]iv(nil), perLine[0]...)
	for _, line := range perLine[1:] {
		merged := make([]iv, 0, len(union)+len(line))
		a, b := 0, 0
		for a < len(union) || b < len(line) {
			if a >= len(union) {
				merged = append(merged, line[b])
				b++
			} else if b >= len(line) {
				merged = append(merged, union[a])
				a++
			} else if line[b].a < union[a].a {
				merged = append(merged, line[b])
				b++
			} else {
				merged = append(merged, union[a])
				a++
			}
			n := len(merged) - 1
			if n > 0 && merged[n].a <= merged[n-1].b {
				if merged[n].b > merged[n-1].b {
					merged[n-1].b = merged[n].b
				}
				merged = merged[:n]
			}
		}
		union = merged
	}
	// 并集中的空隙 = 候选走廊；两侧内容 + 宽度过滤。
	var corridors [][2]float64
	for k := 0; k+1 < len(union); k++ {
		left, right := union[k].b, union[k+1].a
		if right-left < minW {
			continue
		}
		bothSides := true
		for i := range perLine {
			line := perLine[i]
			hasL, hasR := false, false
			for _, v := range line {
				if v.b <= left {
					hasL = true
				}
				if v.a >= right {
					hasR = true
				}
			}
			if !hasL || !hasR {
				bothSides = false
				break
			}
		}
		if bothSides {
			corridors = append(corridors, [2]float64{left, right})
		}
	}
	return corridors
}

// buildStreamTable 由行组与走廊构建表格：每行按走廊拆格（段中点归格），
// 行内格按 x 序拼接段文本。
func buildStreamTable(grp []int, idx []int, corridors [][2]float64, lines []Line, segByLine [][]interpret.Glyph, pageWidth float64) (*Table, []int) {
	// 守卫：格文本长度——双栏布局的"格"是整栏正文（数百字符），
	// 真表格格内容通常很短；超长格说明是布局误判。
	const maxCellLen = 300
	// 列边界：左沿、走廊中点、右沿。
	var colX []float64
	left, right := 1e308, -1e308
	for _, li := range grp {
		if lines[li].X0 < left {
			left = lines[li].X0
		}
		if lines[li].X1 > right {
			right = lines[li].X1
		}
	}
	colX = append(colX, left)
	for _, c := range corridors {
		colX = append(colX, (c[0]+c[1])/2)
	}
	colX = append(colX, right+1e-6)
	cols := len(colX) - 1
	if cols < 2 {
		return nil, nil
	}

	// Y 降序的组行（grp 已按 idx 顺序=Y 降序）。
	rows := len(grp)
	rowY := make([]float64, rows+1)
	for i, li := range grp {
		rowY[i] = lines[li].Y + lines[li].Size*0.55
	}
	rowY[rows] = lines[grp[rows-1]].Y - lines[grp[rows-1]].Size*0.75

	cells := make([][]TableCell, rows)
	var consumed []int
	for i, li := range grp {
		segments := append([]interpret.Glyph(nil), segByLine[li]...)
		sort.Slice(segments, func(a, b int) bool { return segments[a].X < segments[b].X })
		cells[i] = make([]TableCell, cols)
		var cellTexts = make([]strings.Builder, cols)
		var lastX1 = make([]float64, cols)
		for _, g := range segments {
			mid := (g.X + g.X1) / 2
			col := -1
			for k := 0; k < cols; k++ {
				if mid >= colX[k] && mid <= colX[k+1] {
					col = k
					break
				}
			}
			if col < 0 {
				continue
			}
			if cellTexts[col].Len() > 0 && lastX1[col] > 0 && g.X-lastX1[col] > 0.3*lines[grp[i]].Size {
				cellTexts[col].WriteByte(' ')
			}
			cellTexts[col].WriteString(g.Text)
			lastX1[col] = g.X1
		}
		multiCol := 0
		for k := 0; k < cols; k++ {
			txt := strings.TrimSpace(cellTexts[k].String())
			if len([]rune(txt)) > maxCellLen {
				return nil, nil // 格文本过长：布局误判（双栏整栏正文）
			}
			if txt != "" {
				multiCol++
			}
			cells[i][k] = TableCell{Text: txt, RowSpan: 1, ColSpan: 1}
		}
		if multiCol < 2 {
			return nil, nil // 行内容未分布到 ≥2 格：双栏布局而非表格
		}
		consumed = append(consumed, li)
	}

	// 宽度守卫：流式表占满全文本区宽（>60% 页宽）时大概率是双栏布局
	// 而非表格——双栏栏间隙恰好构成走廊、全宽标题满足两侧检查（实踩：
	// highlights.pdf 双栏论文被误判为 2 列表格，文本被重切为格后全部
	// 乱串）。真内联表格通常 ≤60% 页宽。
	tblW := colX[cols] - colX[0]
	if tblW > pageWidth*0.6 {
		return nil, nil
	}

	x0, x1 := colX[0], colX[cols]
	return &Table{
		RowY:  rowY,
		ColX:  colX,
		Cells: cells,
		X0:    x0, Y0: rowY[rows], X1: x1, Y1: rowY[0],
	}, consumed
}
