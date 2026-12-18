package assemble

import (
	"math"
	"sort"
)

// Multi-column reading order: detect vertical whitespace bands within a page
// and reorder lines by column (simplified xy-cut). Parameters are conservative:
// requires bands >= 8% of page width, 2-4 columns per level, >=3 lines per
// column; otherwise the single-column order is kept. Columns recurse into
// sub-cuts when the width/line-count guards hold.

const (
	columnGapRatio = 0.08 // minimum band width (fraction of page width)
	maxColumns     = 4
	minLinesPerCol = 3
)

// OrderColumns detects vertical whitespace bands and reorders lines by column
// (left to right). Columns recurse into sub-cuts (depth capped at 4),
// benefiting both multi-column and deeply nested layouts. Returns lines
// unchanged when column conditions are not met (single-column assumption).
func OrderColumns(lines []Line, pageWidth float64) []Line {
	return orderColumnsRec(lines, pageWidth, 0)
}

// maxRecursionDepth is the max recursive column depth (narrow columns and
// line-count guards naturally stop shallow layouts).
const maxRecursionDepth = 4

func orderColumnsRec(lines []Line, width float64, depth int) []Line {
	if depth >= maxRecursionDepth || len(lines) < minLinesPerCol*2 || width <= 0 {
		return lines
	}
	// Sort line intervals by x0 and scan for whitespace bands.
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

	// Cut columns at the bands: assign each line to the column containing its center.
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
	// Apply when every column is non-empty and meets the line-count minimum.
	for _, col := range cols {
		if len(col) < minLinesPerCol {
			return lines
		}
	}

	var out []Line
	for _, col := range cols {
		// Recurse when the column is wide enough (narrow sidebars/header fragments do not drill down).
		colW := colXExtent(col)
		if len(col) >= minLinesPerCol*2 && colW > width*columnGapRatio*3 {
			out = append(out, orderColumnsRec(col, colW, depth+1)...)
		} else {
			out = append(out, col...)
		}
	}
	return out
}

// colXExtent returns the horizontal extent of a group of lines.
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
