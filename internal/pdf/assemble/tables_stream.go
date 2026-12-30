package assemble

// Borderless tables (stream alignment strategy): detects tables with no
// ruling lines that rely purely on text column alignment. Among lines not
// consumed by ruled-table detection, contiguous row groups are found in Y
// order where the glyph projection of all rows shares consistent internal
// whitespace corridors (with content on both sides in every row). Conservative
// guards (to avoid misclassifying multi-column layouts or indented paragraphs):
//   - >= 3 rows, >= 2 columns;
//   - every row has content on both sides of each corridor (half-side lines
//     in multi-column pages are rejected outright);
//   - line pitch between 0.5x and 3x font size (table rows are compact);
//   - corridor width >= max(6pt, 0.8x font size).
// Full-corpus regression gating is handled by the batch window (as scheduled).

import (
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// Stream detection parameters.
const (
	streamMinRows   = 3   // minimum row count
	streamMinCorrW  = 6.0 // minimum corridor width (pt)
	streamCorrFontK = 0.8 // corridor width >= 0.8x font size
	streamPitchMinK = 0.5 // line pitch >= 0.5x font size
	streamPitchMaxK = 3.0 // line pitch <= 3x font size
	streamSegBandK  = 0.75
)

// DetectStreamTables detects stream-aligned tables among borderless lines.
// lines are the lines not consumed by ruled-table detection (reordered by Y
// descending internally). Returns tables and the set of consumed line indices
// (indices refer to the original positions in lines).
func DetectStreamTables(lines []Line, glyphs []interpret.Glyph, pageWidth, pageHeight float64) ([]*Table, map[int]bool) {
	consumed := map[int]bool{}
	if len(lines) < streamMinRows {
		return nil, consumed
	}

	// Under block-growth assembly a table row arrives as one line per cell:
	// cells never x-overlap, so proximity block growth splits what the old
	// y-band collector fused, and the corridor analysis below (which needs
	// full-row glyph projections) loses its input. Merge lines sharing a
	// baseline with disjoint x-extents back into row lines first; the
	// corridor guards decide afterwards whether the rows are a table.
	type rowMembers struct {
		line    Line
		members []int // indices into the original lines slice
	}
	var rows []rowMembers
	{
		order := make([]int, len(lines))
		for i := range order {
			order[i] = i
		}
		sort.Slice(order, func(a, b int) bool {
			if lines[order[a]].Y != lines[order[b]].Y {
				return lines[order[a]].Y > lines[order[b]].Y
			}
			return lines[order[a]].X0 < lines[order[b]].X0
		})
		for _, i := range order {
			ln := lines[i]
			merged := false
			for ri := range rows {
				r := &rows[ri]
				band := streamPitchMinK * r.line.Size
				if band < 2 {
					band = 2
				}
				if ln.Y > r.line.Y+band || ln.Y < r.line.Y-band {
					continue
				}
				// Disjoint x-extents: row cells never overlap; overlapping
				// same-baseline runs stay separate lines.
				if ln.X0 < r.line.X1 && ln.X1 > r.line.X0 {
					continue
				}
				if ln.X0 < r.line.X0 {
					r.line.X0 = ln.X0
				}
				if ln.X1 > r.line.X1 {
					r.line.X1 = ln.X1
				}
				if ln.Size > r.line.Size {
					r.line.Size = ln.Size
				}
				r.members = append(r.members, i)
				merged = true
				break
			}
			if !merged {
				rows = append(rows, rowMembers{line: ln, members: []int{i}})
			}
		}
	}
	rowLines := make([]Line, len(rows))
	rowMembersIdx := make([][]int, len(rows))
	for ri := range rows {
		rowLines[ri] = rows[ri].line
		rowMembersIdx[ri] = rows[ri].members
	}
	lines = rowLines

	// Segment -> line buckets: segment y within line Y +/- 0.75x line font size and x within the line range.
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

	// Line indices in descending Y (table top row first).
	idx := make([]int, len(lines))
	for i := range idx {
		idx[i] = i
	}
	sort.Slice(idx, func(a, b int) bool { return lines[idx[a]].Y > lines[idx[b]].Y })

	var tables []*Table
	used := make([]bool, len(lines)) // in-table flags in idx order
	for ai := 0; ai < len(idx); ai++ {
		if used[ai] {
			continue
		}
		grp := []int{idx[ai]}
		size := lines[idx[ai]].Size
		for bi := ai + 1; bi < len(idx); bi++ {
			if used[bi] {
				// Continuity broken by a row already in a table: end the group (table rows must be adjacent).
				break
			}
			cand := idx[bi]
			pitch := lines[grp[len(grp)-1]].Y - lines[cand].Y
			if pitch <= 0 {
				continue // competing line at same Y (other half of a two-column layout): skip, do not end
			}
			if pitch < streamPitchMinK*size || pitch > streamPitchMaxK*size {
				break // pitch out of range: end group
			}
			candLines := append(grp, cand)
			if cs := corridorsFor(candLines, lines, segByLine, size); len(cs) >= 1 {
				grp = candLines
				if s := lines[cand].Size; s > size {
					size = s
				}
			} else {
				continue // corridor mismatch: skip candidate (noise tolerance; guards come from both-sides checks)
			}
		}
		if len(grp) < streamMinRows {
			continue
		}
		// Final corridor check (based on the complete group).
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
			// Consumed row -> member lines in the caller's index space.
			for _, mi := range rowMembersIdx[li] {
				consumed[mi] = true
			}
			for ai2, ix := range idx {
				if ix == li {
					used[ai2] = true
				}
			}
		}
		ai = -1 // restart scan (used has been updated)
	}
	return tables, consumed
}

// corridorsFor computes the internal whitespace corridors of a row group
// (x-intervals empty in the glyph projection of every row, with content on
// both sides in every row). Returns a list of corridors [left,right] sorted
// by ascending x.
func corridorsFor(grp []int, lines []Line, segByLine [][]interpret.Glyph, size float64) [][2]float64 {
	minW := streamCorrFontK * size
	if minW < streamMinCorrW {
		minW = streamMinCorrW
	}
	// Glyph x-intervals per row (sorted by X0 and merged).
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
	// Union across the whole group.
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
	// Gaps in the union are candidate corridors; filter by both-sides content and width.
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

// buildStreamTable builds a table from a row group and its corridors: each
// row is split into cells by corridors (segment midpoints assign cells), and
// text is concatenated in x order within each cell.
func buildStreamTable(grp []int, idx []int, corridors [][2]float64, lines []Line, segByLine [][]interpret.Glyph, pageWidth float64) (*Table, []int) {
	// Guard: cell text length -- in a two-column layout a "cell" is an entire
	// column of body text (hundreds of characters), while real table cells
	// are usually short; an overly long cell indicates layout misdetection.
	const maxCellLen = 300
	// Column boundaries: left edge, corridor midpoints, right edge.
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

	// Group rows in descending Y (grp is already in idx order = descending Y).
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
				return nil, nil // cell text too long: layout misdetection (full column text in two-column layout)
			}
			if txt != "" {
				multiCol++
			}
			cells[i][k] = TableCell{Text: txt, RowSpan: 1, ColSpan: 1}
		}
		if multiCol < 2 {
			return nil, nil // row content not spread across >= 2 cells: two-column layout, not a table
		}
		consumed = append(consumed, li)
	}

	// Header-row recognition (stream path, symmetric with the ruled path's
	// bold-majority rule): leading rows whose line font is bold are header
	// rows; a whole-bold group carries no signal; capped at 4 rows.
	headRows := 0
	// Row 0 follows the project-wide first-row-text header convention
	// (markHeaderRow); bold lines extend it into multi-level headers.
	if rows > 0 && (headerRowByText(cells[0]) || (len(grp) > 0 && isBoldFontName(lines[grp[0]].FontName))) {
		headRows = 1
		for i := 1; i < rows && i < len(grp) && headRows < 4; i++ {
			if isBoldFontName(lines[grp[i]].FontName) {
				headRows++
				continue
			}
			break
		}
	}
	if headRows*2 > rows {
		headRows = 0
	}

	// Width guard: a stream table spanning the full text area width (> 60% of
	// page width) is likely a two-column layout rather than a table -- the
	// column gutter forms a corridor and full-width headings pass the
	// both-sides check (observed: the two-column paper highlights.pdf was
	// misdetected as a 2-column table and its text was all scrambled after
	// re-splitting into cells). Real inline tables are usually <= 60% page width.
	tblW := colX[cols] - colX[0]
	if tblW > pageWidth*0.6 {
		return nil, nil
	}

	x0, x1 := colX[0], colX[cols]
	for i := 0; i < headRows && i < rows; i++ {
		for k := range cells[i] {
			cells[i][k].Header = true
		}
	}
	return &Table{
		RowY:  rowY,
		ColX:  colX,
		Cells: cells,
		X0:    x0, Y0: rowY[rows], X1: x1, Y1: rowY[0],
	}, consumed
}
