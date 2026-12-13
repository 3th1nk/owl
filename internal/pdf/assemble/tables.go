package assemble

import (
	"math"
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// Table 为线框检测出的表格（用户空间坐标，原点左下）。Cells 为逻辑网格：
// 持有格放左上角（RowSpan/ColSpan ≥1），被合并跨度覆盖的占位格为零值，
// 与结构树表格投影的 TableData 口径一致。
type Table struct {
	X0, Y0, X1, Y1 float64       // 包围盒
	RowY           []float64     // 行边界（降序）
	ColX           []float64     // 列边界（升序）
	Cells          [][]TableCell // 持有格与占位格
}

// TableCell 为一个逻辑单元格（含合并跨度）。
type TableCell struct {
	Text    string
	RowSpan int // ≥1 时为持有格；零值为占位格
	ColSpan int
}

// 检测参数（保守值）。
const (
	axisTolerance = 1.0  // 水平/垂直判定容差（pt）
	mergeGap      = 5.0  // 共线段合并的最大间隙（pt）
	sameLineTol   = 3.0  // 同线判定容差（薄矩形画线产生相距线厚的双线）
	minCell       = 5.0  // 单元格最小边长（pt）
	maxRowsCols   = 200  // 行列数上限
	minSegLen     = 10.0 // 竖线收集的去噪门槛（pt）：合并单元格的判定
	// 依赖线段的分段存在性而非总长，小表格竖线（常不足页短边×8%）
	// 不再被整批过滤；过短段按噪声丢弃。
	lineCover = 0.6 // 线段对行/列段的覆盖率判定（覆盖 ≥60% 视为存在）
)

// DetectTables 从矢量线段中检测线框表格，识别合并单元格（格线缺失的
// 跨度），并产出单元格文本与消耗的行下标集合。
//
// 单元格文本按**字形**归格（表格同一行内多格文本会被 GroupLines 聚成
// 一条 Line，行级中心点只能归一格——合并单元格场景逐格文本必须字形级）。
// 行级消耗维持行中心口径：行中心落入某持有格矩形即视为被表格消耗。
func DetectTables(segs []interpret.Seg, glyphs []interpret.Glyph, lines []Line, pageWidth, pageHeight float64) ([]*Table, map[int]bool) {
	consumed := map[int]bool{}
	hLines, vLines := rulingLines(segs, pageWidth, pageHeight)
	// 竖线穿字剔除：表格线与字形不相交（文字缩进格内），图表网格线/轴
	// 线常态穿过文字——字形 x 区间横跨线位置的线是图形线，剔除以免切字。
	vLines = filterCrossingVLines(vLines, glyphs)
	if len(hLines) < 2 || len(vLines) < 2 {
		return nil, consumed
	}

	ys := centers(hLines)
	// 行边界按 y 降序（PDF 用户空间 y 向上，表格顶行在前）；列按 x 升序。
	sort.Sort(sort.Reverse(sort.Float64Slice(ys)))
	xs := centers(vLines)
	if len(ys)-1 < 1 || len(xs)-1 < 1 || len(ys) > maxRowsCols+1 || len(xs) > maxRowsCols+1 {
		return nil, consumed
	}

	rows, cols := len(ys)-1, len(xs)-1
	// vCover[r][k]：分隔列 k-1 与 k 的竖线（xs[k]，k in 1..cols-1）在行 r
	// 是否存在；hCover[rk][c]：分隔行 rk-1 与 rk 的横线（ys[rk]）在列 c
	// 是否存在。边界线恒存在，不进矩阵。
	vCover := make([][]bool, rows)
	for r := range vCover {
		vCover[r] = make([]bool, cols)
		for k := 1; k < cols; k++ {
			vCover[r][k] = coveredSpan(vLines, xs[k], ys[r+1], ys[r])
		}
	}
	hCover := make([][]bool, rows)
	for rk := 1; rk < rows; rk++ {
		hCover[rk] = make([]bool, cols)
		for c := 0; c < cols; c++ {
			hCover[rk][c] = coveredSpan(hLines, ys[rk], xs[c], xs[c+1])
		}
	}

	// 占用网格推进放置：colspan 沿内部竖线缺失向右扩展，rowspan 沿内部
	// 横线缺失向下扩展（合并格列范围内任一横线存在即阻断）。
	occupied := make([][]bool, rows)
	for r := range occupied {
		occupied[r] = make([]bool, cols)
	}
	cells := make([][]TableCell, rows)
	for r := range cells {
		cells[r] = make([]TableCell, cols)
	}
	type holder struct{ r, c, rs, cs int }
	var holders []holder
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; {
			if occupied[r][c] {
				c++
				continue
			}
			cs := 1
			for c+cs < cols && !vCover[r][c+cs] {
				cs++
			}
			rs := 1
			for r+rs < rows {
				block := false
				for dc := 0; dc < cs; dc++ {
					if hCover[r+rs][c+dc] {
						block = true
						break
					}
				}
				if block {
					break
				}
				rs++
			}
			cells[r][c] = TableCell{RowSpan: rs, ColSpan: cs}
			for dr := 0; dr < rs; dr++ {
				for dc := 0; dc < cs; dc++ {
					occupied[r+dr][c+dc] = true
				}
			}
			holders = append(holders, holder{r, c, rs, cs})
			c += cs
		}
	}

	t := &Table{
		RowY:  ys,
		ColX:  xs,
		Cells: cells,
		X0:    xs[0], Y0: ys[rows], X1: xs[cols], Y1: ys[0],
	}

	// 字形归持有格矩形，格内按 y 聚行（行距 >0.6×字号分行）、行内按 x
	// 排序、间距 >0.5×字号补空格——与 GroupLines 的行内口径一致。
	// 复杂度 O(len(glyphs)×len(holders))，均为小集合。
	cellGlyphs := make([][]interpret.Glyph, len(holders))
	for _, g := range glyphs {
		gx := (g.X + g.X1) / 2
		gy := g.Y
		for hi, hd := range holders {
			if gy < ys[hd.r+hd.rs] || gy > ys[hd.r] || gx < xs[hd.c] || gx > xs[hd.c+hd.cs] {
				continue
			}
			cellGlyphs[hi] = append(cellGlyphs[hi], g)
			break
		}
	}
	for hi, hd := range holders {
		t.Cells[hd.r][hd.c].Text = glyphsToText(cellGlyphs[hi])
	}

	// 行级消耗：行中心落入某持有格矩形（列按持有格范围，合并格覆盖其
	// 全宽——与旧 findSpan 的逐格口径相比只是格粒度变粗）。
	hitCells := 0
	for i := range lines {
		cx := (lines[i].X0 + lines[i].X1) / 2
		cy := lines[i].Y
		for _, hd := range holders {
			if cy < ys[hd.r+hd.rs] || cy > ys[hd.r] || cx < xs[hd.c] || cx > xs[hd.c+hd.cs] {
				continue
			}
			consumed[i] = true
			hitCells++
			break
		}
	}
	// 有字形落入的格子太少：判定为装饰线，撤销消耗。
	// 单行或单列网格无表格语义——文本框边框、图形外框、图表的竖直
	// 分隔框在此形态大量出现，降回文本流（对齐结构树表格的 1×1 与
	// 单内容列降级口径）。
	if hitCells < 2 || rows == 1 || cols == 1 {
		return nil, map[int]bool{}
	}
	return []*Table{t}, consumed
}

// glyphsToText 把格内字形聚合为文本：按 y 聚行（相邻字形 y 差
// >0.6×字号即新行，行序自上而下），行内按 x 排序、间距 >0.5×字号补
// 空格；行间以 \n 连接。
func glyphsToText(gs []interpret.Glyph) string {
	if len(gs) == 0 {
		return ""
	}
	gs2 := append([]interpret.Glyph(nil), gs...)
	sort.SliceStable(gs2, func(i, j int) bool {
		return gs2[i].Y > gs2[j].Y || (gs2[i].Y == gs2[j].Y && gs2[i].X < gs2[j].X)
	})
	var rows [][]interpret.Glyph
	cur := []interpret.Glyph{gs2[0]}
	for _, g := range gs2[1:] {
		prev := cur[len(cur)-1]
		tol := math.Max(prev.Size, g.Size) * 0.6
		if math.Abs(g.Y-prev.Y) > tol {
			rows = append(rows, cur)
			cur = []interpret.Glyph{g}
			continue
		}
		cur = append(cur, g)
	}
	rows = append(rows, cur)
	var parts []string
	for _, row := range rows {
		sort.SliceStable(row, func(i, j int) bool { return row[i].X < row[j].X })
		var b strings.Builder
		for i, g := range row {
			if i > 0 && g.X-row[i-1].X1 > 0.5*g.Size {
				b.WriteByte(' ')
			}
			b.WriteString(g.Text)
		}
		parts = append(parts, b.String())
	}
	return strings.Join(parts, "\n")
}

// filterCrossingVLines 剔除在其线段高度范围内深入字形的竖线（字形 y
// 带与线段 [from,to] 重叠、且线越过字形 x 区间 0.25×字号阈值两侧——
// 表格线与文字间有格内边距，贴边不算；图表网格线/轴线穿词中心）。
// 线段高度范围限定保证表格外正文的横长行（x 跨过表格）不误伤表线。
func filterCrossingVLines(vLines []span, glyphs []interpret.Glyph) []span {
	if len(vLines) == 0 || len(glyphs) == 0 {
		return vLines
	}
	var out []span
	for _, s := range vLines {
		crossed := false
		for i := range glyphs {
			g := &glyphs[i]
			if g.Y < s.from || g.Y > s.to {
				continue
			}
			depth := g.Size * 0.25
			if g.X+depth < s.pos && g.X1-depth > s.pos {
				crossed = true
				break
			}
		}
		if !crossed {
			out = append(out, s)
		}
	}
	return out
}

// coveredSpan 判定共线段集合中是否存在一条线：位置在 pos（±sameLineTol）
// 且其跨距对 [lo,hi] 的覆盖 ≥ lineCover。lo > hi 亦可（y 降序）。
func coveredSpan(spans []span, pos, lo, hi float64) bool {
	if lo > hi {
		lo, hi = hi, lo
	}
	want := (hi - lo) * lineCover
	for _, s := range spans {
		if math.Abs(s.pos-pos) > sameLineTol {
			continue
		}
		from, to := s.from, s.to
		if from < lo {
			from = lo
		}
		if to > hi {
			to = hi
		}
		if to-from >= want {
			return true
		}
	}
	return false
}

// rulingLines 把线段分为水平与垂直跨距线（过滤短段并合并共线段）。
// 横线门槛以短边为基准（表格横线本就横贯版面）；竖线仅按噪声门槛收集，
// 是否成表结构由覆盖判定决定——小表格竖线常不足页短边×8%，
// 按总长过滤会整表漏检（LO 导出的合并单元格表实测）。
func rulingLines(segs []interpret.Seg, pageWidth, pageHeight float64) (hLines, vLines []span) {
	minEdge := math.Min(pageWidth, pageHeight)
	minH := minEdge * 0.12
	var rawH, rawV []span
	for _, s := range segs {
		switch {
		case math.Abs(s.Y0-s.Y1) <= axisTolerance && math.Abs(s.X1-s.X0) >= minH:
			y := (s.Y0 + s.Y1) / 2
			rawH = append(rawH, span{pos: y, from: math.Min(s.X0, s.X1), to: math.Max(s.X0, s.X1)})
		case math.Abs(s.X0-s.X1) <= axisTolerance && math.Abs(s.Y1-s.Y0) >= minSegLen:
			x := (s.X0 + s.X1) / 2
			rawV = append(rawV, span{pos: x, from: math.Min(s.Y0, s.Y1), to: math.Max(s.Y0, s.Y1)})
		}
	}
	return mergeSpans(rawH), mergeSpans(rawV)
}

// span 为共线合并后的跨距。
type span struct {
	pos      float64 // 共线坐标（水平线的 y / 垂直线的 x）
	from, to float64 // 跨距范围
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
