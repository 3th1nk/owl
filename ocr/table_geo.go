package ocr

// Table geometry fallback (wire-less tables): SLANet is a **ruled-line**
// structure model; for tables without grid lines that split columns by dotted
// lines or whitespace (typical of newspaper quote tables and exchange-rate
// tables) it yields only columns and cannot split rows -- the whole table
// degrades to 1 row. Row information for such tables is actually in the
// geometry: the detector splits a row into multiple left/right boxes (wide
// whitespace inside a wire-less row prevents merging), so clustering by y
// restores rows; column boundaries use the midpoint of gaps between adjacent
// boxes in each row, voted across rows.
//
// Trigger is conservative: only when SLANet degrades (rows <= 2) while
// geometric rows >= 4 and geometric columns >= 2 -- ruled tables keep the
// original path and are unaffected.
//
// Reference: the dual implementation on the digital PDF path is
// internal/pdf/assemble/tables_stream.go (rows=rows, columns=whitespace
// corridors); this file is its counterpart for scans/images.

import (
	"math"
	"sort"
	"strings"
)

// geoBox is the axis-aligned bounding box and text of one OCR text box.
type geoBox struct {
	x0, y0, x1, y1 float64
	text           string
}

// geoCell is one cell of the geometric grid: text pieces and bounding box.
type geoCell struct {
	texts          []string
	x0, y0, x1, y1 float64
}

// geoBoxesOf computes the axis-aligned bounding box of line boxes (OCR boxes
// are four-point polygons).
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

// geoRowClusters clusters boxes into rows by y (returns box indices per row).
// Criterion: a box's y interval overlapping the current row's y interval by
// >= 40% of the smaller height joins the row; boxes within a row are sorted by
// x ascending.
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

// geoColumnBounds derives column boundaries from gaps between adjacent boxes
// in each row: gap midpoints are candidates, clustered by position (tolerance
// = 15% of median box width), keeping boundaries supported by >= half of the
// multi-box rows.
func geoColumnBounds(rows [][]int, boxes []geoBox) []float64 {
	// Count multi-box rows and median box width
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

// geoHasNumericColumn criterion: at least one grid column is numeric-dominant
// (digit character ratio >= 0.3, with enough text in that column). The
// per-column text minimum avoids false signals from "one digit per cell".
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

// geoFallback rebuilds the table grid from OCR box geometry. Enabled when
// SLANet degrades (rows <= 2) and geometric rows >= 4, geometric columns >= 2;
// otherwise returns nil to keep the original path.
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
	// Column intervals: left edge, boundaries, right edge
	left := math.Inf(1)
	right := math.Inf(-1)
	for _, b := range boxes {
		left = math.Min(left, b.x0)
		right = math.Max(right, b.x1)
	}
	edges := append([]float64{left}, bounds...)
	edges = append(edges, right)
	cols := len(edges) - 1

	// Cell text and bounding boxes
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
	// Most rows must span >= 2 columns (otherwise it is a single-column text block, not a table)
	if multiRows*2 < len(rows) {
		return nil
	}
	// Cell text length guard: on layout misclassification (justified body text
	// split into multiple boxes) cells contain whole paragraphs, while real
	// table cells are usually short. Matches the analogous guard in the digital
	// stream path (internal/pdf/assemble/tables_stream.go maxCellLen=300).
	const maxCellRunes = 300
	for _, b := range boxes {
		if len([]rune(b.text)) > maxCellRunes {
			return nil
		}
	}
	// Column count cap: normal tables have single-digit to tens of columns; over 100 is treated as misclassification
	if cols > 100 {
		return nil
	}
	// Numeric column signal: wire-less **data tables** (newspaper quote tables,
	// exchange-rate tables, statistics tables) contain numeric columns, row
	// correspondences hold, and the geometric grid is the true grid; whereas
	// juxtaposed text lists (textbook vocabulary lists, two-column body blocks)
	// have GT annotated as "1 row + in-cell line breaks", and the geometric grid
	// would wrongly split in-cell line breaks into rows and break the original
	// result -- such tables contain no numeric columns.
	// Criterion: at least one grid column is numeric-dominant (digit character
	// ratio >= threshold).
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
