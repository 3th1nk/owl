// Glyph-level xy-cut: split a page's character facts into blocks at whitespace
// bands before line grouping, so a line never crosses a block boundary. The
// line-level GroupLines clusters by y center alone -- on strict
// baseline-aligned two-column pages it fuses a left-column line and the
// right-column line sharing one baseline into a single line (owlcmp dig3
// measured: reading order 0.41, visually interleaved output), and no
// line-level pass can undo that fusion. Cutting at glyph level first keeps
// columns separate. Guards are conservative: a band must be completely
// glyph-free, clear a minimum width (relative to the page and to the type
// size), and both sides must carry enough glyphs; otherwise the block stays
// whole. The scan path is unaffected (OCR lines arrive pre-assembled).
package assemble

import (
	"math"
	"sort"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

const (
	xyMaxDepth      = 6    // recursion cap (header band -> columns -> sub-blocks)
	xyMinSideGlyphs = 6    // a cut side must carry at least this many glyphs
	xyBandPageRatio = 0.02 // min band width as a fraction of the page dimension
	xyBandSizeMult  = 0.8  // min gutter width as a multiple of the median glyph size
	xyMaxCuts       = 3    // one horizontal fallback level splits into at most 4 parts
)

// GroupLinesOrdered xy-cuts the glyphs into blocks and line-groups each block
// independently, emitting lines in block reading order. Single-column pages
// find no bands and behave exactly like GroupLines.
func GroupLinesOrdered(glyphs []interpret.Glyph, pageNum int, pageWidth, pageHeight float64) []Line {
	if len(glyphs) < 2*xyMinSideGlyphs {
		return GroupLines(glyphs, pageNum, pageWidth, pageHeight)
	}
	var out []Line
	for _, block := range xyCut(glyphs, pageWidth, pageHeight, 0) {
		out = append(out, GroupLines(block, pageNum, pageWidth, pageHeight)...)
	}
	return out
}

// xyCut splits glyphs into reading-order blocks. Priority: vertical gutters
// first (columns); failing that, the horizontal header band whose removal
// unblocks a gutter (a full-width title or abstract sits across the column
// gutter -- cutting below it lets the body split into columns, keeping column
// continuity, which a plain y-split into slivers would destroy); failing that,
// horizontal band splits.
func xyCut(gs []interpret.Glyph, pageWidth, pageHeight float64, depth int) [][]interpret.Glyph {
	if depth >= xyMaxDepth || len(gs) < 2*xyMinSideGlyphs {
		return [][]interpret.Glyph{gs}
	}
	if parts := splitGlyphs(gs, false, pageWidth, pageHeight, xyMaxCuts); parts != nil {
		return cutParts(parts, pageWidth, pageHeight, depth)
	}
	// Header-band unblock: try the glyph-free horizontal bands from the top
	// down -- the first band whose removal leaves a vertical gutter is the
	// minimal full-width band (title, abstract) blocking the columns; split it
	// off and column-split the rest. Larger bands also unblock, so scanning
	// top-down lands on the smallest one that carries exactly the blockers.
	for _, cutY := range yBandCenters(gs, pageHeight) {
		var band, rest []interpret.Glyph
		for _, g := range gs {
			if g.Y >= cutY {
				band = append(band, g)
			} else {
				rest = append(rest, g)
			}
		}
		// The band itself may be small: a one-string title is a legitimate
		// header band, so only the remainder is guarded.
		if len(rest) < xyMinSideGlyphs {
			continue
		}
		if cols := splitGlyphs(rest, false, pageWidth, pageHeight, xyMaxCuts); cols != nil {
			return append([][]interpret.Glyph{band}, cutParts(cols, pageWidth, pageHeight, depth)...)
		}
	}
	if parts := splitGlyphs(gs, true, pageWidth, pageHeight, xyMaxCuts); parts != nil {
		return cutParts(parts, pageWidth, pageHeight, depth)
	}
	return [][]interpret.Glyph{gs}
}

func cutParts(parts [][]interpret.Glyph, pageWidth, pageHeight float64, depth int) [][]interpret.Glyph {
	var out [][]interpret.Glyph
	for _, p := range parts {
		out = append(out, xyCut(p, pageWidth, pageHeight, depth+1)...)
	}
	return out
}

// splitGlyphs cuts gs at fully glyph-free bands perpendicular to axis: axis
// false cuts vertical gutters (parts left to right), axis true cuts horizontal
// bands (parts top to bottom); maxCuts bounds the number of cuts. Returns nil
// when no band meets the guards.
func splitGlyphs(gs []interpret.Glyph, axis bool, pageWidth, pageHeight float64, maxCuts int) [][]interpret.Glyph {
	sizes := make([]float64, len(gs))
	pageDim := pageWidth
	for i, g := range gs {
		sizes[i] = g.Size
	}
	if axis {
		pageDim = pageHeight
	}
	sort.Float64s(sizes)
	med := sizes[len(sizes)/2]
	bandMin := math.Max(pageDim*xyBandPageRatio, med*xyBandSizeMult)
	if axis {
		// A gap between consecutive baselines is always glyph-free, so it is
		// not evidence of a block boundary; the threshold must clear the
		// block's own line pitch (measured premise: interline spacing runs
		// about 1.5x the type size, block gaps about 2.5x). Use the median
		// baseline-to-baseline distance of the block, with a page-relative
		// floor.
		bandMin = math.Max(medianBaselinePitch(gs), math.Max(pageDim*xyBandPageRatio, med))
	}

	// Sweep intervals along the cut axis; a band is a gap between consecutive
	// coverage runs spanning at least bandMin.
	sorted := make([]int, len(gs))
	for i := range sorted {
		sorted[i] = i
	}
	sort.Slice(sorted, func(a, b int) bool {
		la, ha := glyphSpan(gs[sorted[a]], axis)
		lb, hb := glyphSpan(gs[sorted[b]], axis)
		if la != lb {
			return la < lb
		}
		return ha < hb
	})

	var cuts []float64 // band centers
	_, runHi := glyphSpan(gs[sorted[0]], axis)
	for _, i := range sorted[1:] {
		lo, hi := glyphSpan(gs[i], axis)
		if lo-runHi >= bandMin && len(cuts) < maxCuts {
			cuts = append(cuts, (runHi+lo)/2)
		}
		if hi > runHi {
			runHi = hi
		}
	}
	if len(cuts) == 0 {
		return nil
	}

	// Assign glyphs to parts by cut position (bands are glyph-free, so every
	// glyph lies entirely on one side of its cut center).
	cuts = append(cuts, math.MaxFloat64)
	parts := make([][]interpret.Glyph, len(cuts))
	for _, g := range gs {
		_, hi := glyphSpan(g, axis)
		for c := range cuts {
			if hi <= cuts[c] {
				parts[c] = append(parts[c], g)
				break
			}
		}
	}
	// A side below the glyph minimum is a fragment (page number, stray mark),
	// not a block: fold it into the previous part (the first into its
	// neighbor) instead of abandoning the whole cut.
	var kept [][]interpret.Glyph
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		if len(kept) > 0 && len(p) < xyMinSideGlyphs {
			kept[len(kept)-1] = append(kept[len(kept)-1], p...)
			continue
		}
		kept = append(kept, p)
	}
	if len(kept) > 1 && len(kept[0]) < xyMinSideGlyphs {
		kept[1] = append(kept[0], kept[1]...)
		kept = kept[1:]
	}
	if len(kept) < 2 {
		return nil
	}
	if !axis {
		return kept // vertical cuts: left to right
	}
	// Horizontal cuts: glyph space y points up, so reading order is top first.
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept
}

// yBandCenters returns the centers of glyph-free horizontal bands, descending
// (topmost band first). Unlike splitGlyphs it lists every band uncapped: the
// header-unblock trial needs the top bands.
func yBandCenters(gs []interpret.Glyph, pageHeight float64) []float64 {
	sizes := make([]float64, len(gs))
	for i, g := range gs {
		sizes[i] = g.Size
	}
	sort.Float64s(sizes)
	med := sizes[len(sizes)/2]
	bandMin := math.Max(medianBaselinePitch(gs), math.Max(pageHeight*xyBandPageRatio, med))

	ys := make([]float64, len(gs))
	for i, g := range gs {
		ys[i] = g.Y
	}
	sort.Float64s(ys)
	var centers []float64
	prev := ys[0]
	for _, y := range ys[1:] {
		if y-prev >= bandMin {
			centers = append(centers, (prev+y)/2)
		}
		if y > prev {
			prev = y
		}
	}
	// ys ascending -> centers ascending; return descending (topmost first).
	for i, j := 0, len(centers)-1; i < j; i, j = i+1, j-1 {
		centers[i], centers[j] = centers[j], centers[i]
	}
	return centers
}

// medianBaselinePitch is the median distance between consecutive distinct
// baselines in gs (y-ascending): the block's line pitch.
func medianBaselinePitch(gs []interpret.Glyph) float64 {
	ys := make([]float64, len(gs))
	for i, g := range gs {
		ys[i] = g.Y
	}
	sort.Float64s(ys)
	// Distinct baselines more than 2pt apart count as separate lines.
	var us []float64
	for _, y := range ys {
		if len(us) == 0 || y-us[len(us)-1] > 2 {
			us = append(us, y)
		}
	}
	if len(us) < 2 {
		return math.MaxFloat64
	}
	diffs := make([]float64, 0, len(us)-1)
	for i := 1; i < len(us); i++ {
		diffs = append(diffs, us[i]-us[i-1])
	}
	sort.Float64s(diffs)
	return diffs[len(diffs)/2]
}

// glyphSpan returns the glyph's interval on the cut axis: x for vertical gutters
// (axis false), y for horizontal bands (axis true).
func glyphSpan(g interpret.Glyph, axis bool) (lo, hi float64) {
	if axis {
		return g.Y, g.Y
	}
	return g.X, g.X1
}
