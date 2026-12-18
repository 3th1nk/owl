package assemble

import (
	"math"
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// Table is a table detected from ruling lines (user-space coordinates, origin
// bottom-left). Cells is the logical grid: holder cells sit at the top-left
// (RowSpan/ColSpan >= 1), and placeholder cells covered by a merged span are
// zero values, matching the TableData convention of structure-tree table
// projection.
type Table struct {
	X0, Y0, X1, Y1 float64       // bounding box
	RowY           []float64     // row boundaries (descending)
	ColX           []float64     // column boundaries (ascending)
	Cells          [][]TableCell // holder and placeholder cells
}

// TableCell is one logical cell (including merged spans).
type TableCell struct {
	Text    string
	RowSpan int // >= 1 for a holder cell; zero value for a placeholder
	ColSpan int
}

// Detection parameters (conservative values).
const (
	axisTolerance = 1.0  // horizontal/vertical tolerance (pt)
	mergeGap      = 5.0  // max gap for merging collinear segments (pt)
	sameLineTol   = 3.0  // same-line tolerance (thin rectangles draw double lines separated by line width)
	minCell       = 5.0  // minimum cell edge length (pt)
	maxRowsCols   = 200  // row/column count limit
	minSegLen     = 10.0 // vertical-line collection noise threshold (pt); merged-cell detection
	// depends on segment presence rather than total length, so small-table
	// vertical lines (often < page short edge x 8%) are no longer filtered out
	// wholesale; overly short segments are dropped as noise.
	lineCover = 0.6 // segment coverage of a row/column span (>= 60% counts as present)
)

// DetectTables detects ruled tables from vector segments, identifying merged
// cells (spans where a ruling line is missing), and returns cell text plus
// the set of consumed line indices.
//
// Cell text is assigned per **glyph** (multiple cells on one table row are
// grouped by GroupLines into a single Line, and the line-level center can only
// map to one cell -- per-cell text in merged-cell cases must be glyph-level).
// Line-level consumption keeps the line-center rule: a line whose center falls
// inside a holder-cell rectangle counts as consumed by the table.
func DetectTables(segs []interpret.Seg, glyphs []interpret.Glyph, lines []Line, pageWidth, pageHeight float64) ([]*Table, map[int]bool) {
	consumed := map[int]bool{}
	hLines, vLines := rulingLines(segs, pageWidth, pageHeight)
	// Drop vertical lines crossing text: table rules do not intersect glyphs
	// (text is inset within cells), whereas chart grid/axis lines routinely
	// pass through text -- a line whose position lies inside a glyph's x-range
	// is a graphic line and is dropped to avoid splitting text.
	vLines = filterCrossingVLines(vLines, glyphs)
	if len(hLines) < 2 || len(vLines) < 2 {
		return nil, consumed
	}

	ys := centers(hLines)
	// Row boundaries in descending y (PDF user space y points up, top row first); columns ascending x.
	sort.Sort(sort.Reverse(sort.Float64Slice(ys)))
	xs := centers(vLines)
	if len(ys)-1 < 1 || len(xs)-1 < 1 || len(ys) > maxRowsCols+1 || len(xs) > maxRowsCols+1 {
		return nil, consumed
	}

	rows, cols := len(ys)-1, len(xs)-1
	// vCover[r][k]: whether the vertical line separating columns k-1 and k
	// (xs[k], k in 1..cols-1) exists in row r; hCover[rk][c]: whether the
	// horizontal line separating rows rk-1 and rk (ys[rk]) exists in column c.
	// Boundary lines always exist and are not stored.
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

	// Advance placement over the occupancy grid: colspan extends right across
	// missing internal vertical lines, rowspan extends down across missing
	// internal horizontal lines (any horizontal line across the merged cell's
	// columns blocks the extension).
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

	// Assign glyphs to holder-cell rectangles; within a cell, group rows by y
	// (line pitch > 0.6x font size starts a new row), sort by x, and insert a
	// space when the gap > 0.5x font size -- matching GroupLines' in-line
	// convention. Complexity O(len(glyphs) x len(holders)); both sets are small.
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

	// Line-level consumption: line center falls inside a holder-cell rectangle
	// (columns use the holder range, so a merged cell covers its full width --
	// only a coarser cell granularity compared with the old per-cell findSpan).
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
	// Too few cells contain glyphs: treat as decorative lines and undo
	// consumption. A single-row or single-column grid has no table semantics
	// -- text-box borders, graphic frames, and vertical dividers for figures
	// commonly appear in this form and fall back to the text flow (matching
	// structure-tree table fallback for 1x1 and single-content-column cases).
	if hitCells < 2 || rows == 1 || cols == 1 {
		return nil, map[int]bool{}
	}
	return []*Table{t}, consumed
}

// glyphsToText aggregates glyphs in a cell into text: group rows by y
// (adjacent glyphs differing by > 0.6x font size start a new row, top to
// bottom), sort by x within a row, insert a space when the gap > 0.5x font
// size, and join rows with \n.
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

// filterCrossingVLines drops vertical lines that penetrate glyphs within
// their segment height range (the glyph's y-band overlaps [from,to] and the
// line crosses the glyph's x-range by 0.25x font size on both sides -- table
// rules have cell padding from text, so near-edge contact does not count;
// chart grid/axis lines pass through word centers). Limiting to the segment
// height range keeps long body lines outside the table (whose x spans the
// table) from falsely removing table rules.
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

// coveredSpan reports whether some collinear span sits at pos (within
// sameLineTol) and covers >= lineCover of [lo,hi]. lo > hi is allowed
// (descending y).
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

// rulingLines splits segments into horizontal and vertical spans (filtering
// short ones and merging collinear runs). The horizontal threshold is based on
// the short edge (table rules already span the layout); vertical lines are
// collected with only a noise threshold, and table structure is decided by
// coverage -- small-table vertical lines are often < page short edge x 8%,
// so filtering by total length would miss the whole table (measured on
// LO-exported merged-cell tables).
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

// span is a collinear span after merging.
type span struct {
	pos      float64 // collinear coordinate (y of a horizontal line / x of a vertical line)
	from, to float64 // span extent
}

// centers extracts and sorts the span positions.
func centers(spans []span) []float64 {
	var out []float64
	for _, s := range spans {
		out = append(out, s.pos)
	}
	sort.Float64s(out)
	return out
}

// mergeSpans merges collinear spans: positions within 1pt are the same line, gaps <= mergeGap merge.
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
	// Deduplicate: keep one span per merged position.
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
