// Glyph-level mirror of poppler TextPage::coalesce block assembly and its
// reading-order traversal (TextBlock::visitDepthFirst; topological sort by the
// rules of "High Performance Document Layout Analysis", Breuel 2003). Blocks
// grow by glyph proximity -- baseline distance and x overlap -- instead of
// xy-cut's empty bands: a global gutter floor cannot both separate
// narrow-gutter two-column pages (PMC ~11pt on A4) and keep wide table rows
// whole (canvas), measured unresolvable. Poppler's numeric column assignment
// feeds only the -layout output mode and is not replicated; its table
// correspondence pass is covered upstream by owl's vector-rule table
// recovery (tables.go).
package assemble

import (
	"math"
	"sort"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// Block growth constants mirror poppler TextOutputDev.cc.
const (
	maxLineSpacingDelta    = 1.5  // block growth: vertical scan distance, x seed size
	minColSpacing1         = 0.7  // same-range x-overlap slack, x seed size
	minColSpacing2         = 1.0  // outlier x distance, x seed size
	maxBlockFontSizeDelta1 = 0.05 // above/below line absorption font tolerance
	maxBlockFontSizeDelta2 = 0.6  // same-range absorption font tolerance
	maxBlockFontSizeDelta3 = 0.2  // outlier absorption font tolerance
	blockOutlierMax        = 3    // max outlier baselines absorbed per side
)

// glyphBlock is one proximity-grown block of character facts (poppler
// TextBlock at show granularity): the baseline range the growth walked, the
// x extent of member glyph ends, and the seed font size the tolerances scale
// with.
type glyphBlock struct {
	glyphs         []interpret.Glyph
	baseLo, baseHi float64 // baseline range (poppler minBase/maxBase)
	xMin, xMax     float64 // member glyph end-span extent
	size           float64 // seed font size
}

func (b *glyphBlock) add(g interpret.Glyph) {
	b.glyphs = append(b.glyphs, g)
	if g.X < b.xMin {
		b.xMin = g.X
	}
	if e := glyphEnd(&g); e > b.xMax {
		b.xMax = e
	}
	if g.Y < b.baseLo {
		b.baseLo = g.Y
	}
	if g.Y > b.baseHi {
		b.baseHi = g.Y
	}
}

// GroupLinesOrdered grows reading-order blocks of character facts and
// line-groups each block, emitting lines in block reading order.
func GroupLinesOrdered(glyphs []interpret.Glyph, pageNum int, pageWidth, pageHeight float64) []Line {
	blocks := orderBlocks(growBlocks(glyphs), pageWidth)
	var out []Line
	for _, b := range blocks {
		out = append(out, GroupLines(b, pageNum, pageWidth, pageHeight)...)
	}
	return out
}

// growBlocks mirrors poppler TextPage::coalesce block assembly. Each block
// seeds at the topmost-leftmost unused glyph, then repeatedly absorbs glyphs:
// baselines within one line pitch above/below the block whose extent overlaps
// the block (delta1 font tolerance), glyphs on in-range baselines overlapping
// the extent with minColSpacing1 slack (delta2), and -- only when nothing
// else matched -- short outlier runs beside the block within minColSpacing2
// (delta3, at most blockOutlierMax baselines per side). Every absorption
// widens the extents or baseline range, so the sweeps rerun until a full
// iteration absorbs nothing.
func growBlocks(glyphs []interpret.Glyph) [][]interpret.Glyph {
	if len(glyphs) == 0 {
		return nil
	}
	sorted := make([]interpret.Glyph, len(glyphs))
	copy(sorted, glyphs)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Y != sorted[j].Y {
			return sorted[i].Y > sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})
	used := make([]bool, len(sorted))

	var blocks [][]interpret.Glyph
	for {
		seed := seedIndex(sorted, used)
		if seed < 0 {
			break
		}
		used[seed] = true
		sz := sorted[seed].Size
		if sz <= 0 {
			sz = 2
		}
		b := &glyphBlock{
			glyphs: []interpret.Glyph{sorted[seed]},
			baseLo: sorted[seed].Y, baseHi: sorted[seed].Y,
			xMin: sorted[seed].X, xMax: glyphEnd(&sorted[seed]),
			size: sz,
		}
		spanY := maxLineSpacingDelta * sz
		intra := maxIntraLineDelta * sz
		col1 := minColSpacing1 * sz
		col2 := minColSpacing2 * sz

		for {
			found := false
			// Lines just below the block's bottom baseline (owl y points up,
			// so visually lower baselines are smaller y): x-extent overlap
			// with the block, font size near the seed's (poppler below sweep).
			newLo := b.baseLo
			for i := range sorted {
				g := &sorted[i]
				if used[i] || g.Y >= b.baseLo || g.Y < b.baseLo-spanY ||
					g.X >= b.xMax || glyphEnd(g) <= b.xMin ||
					math.Abs(g.Size-sz) >= maxBlockFontSizeDelta1*sz {
					continue
				}
				used[i] = true
				b.add(*g)
				if g.Y < newLo {
					newLo = g.Y
				}
				found = true
			}
			b.baseLo = newLo
			// Lines just above the top baseline: mirror sweep.
			newHi := b.baseHi
			for i := range sorted {
				g := &sorted[i]
				if used[i] || g.Y <= b.baseHi || g.Y > b.baseHi+spanY ||
					g.X >= b.xMax || glyphEnd(g) <= b.xMin ||
					math.Abs(g.Size-sz) >= maxBlockFontSizeDelta1*sz {
					continue
				}
				used[i] = true
				b.add(*g)
				if g.Y > newHi {
					newHi = g.Y
				}
				found = true
			}
			b.baseHi = newHi
			// Glyphs on baselines already inside the block range overlapping
			// the extent with colSpace1 slack (poppler same-range sweep,
			// delta2 font tolerance).
			for i := range sorted {
				g := &sorted[i]
				if used[i] || g.Y < b.baseLo-intra || g.Y > b.baseHi+intra ||
					g.X >= b.xMax+col1 || glyphEnd(g) <= b.xMin-col1 ||
					math.Abs(g.Size-sz) >= maxBlockFontSizeDelta2*sz {
					continue
				}
				used[i] = true
				b.add(*g)
				found = true
			}
			if found {
				continue
			}
			// Outliers: glyphs just left of the block within colSpace2 on
			// baselines already in range -- a short marginal run (bullets,
			// slide side notes) joins the block, at most blockOutlierMax
			// baselines of them, one glyph per baseline (poppler left-side
			// outlier sweep, delta3 font tolerance).
			left := outlierMatches(sorted, used, b, intra, col2, -1)
			if len(left) > 0 && len(left) <= blockOutlierMax {
				for _, i := range left {
					used[i] = true
					b.add(sorted[i])
				}
				found = true
			}
			right := outlierMatches(sorted, used, b, intra, col2, 1)
			if len(right) > 0 && len(right) <= blockOutlierMax {
				for _, i := range right {
					used[i] = true
					b.add(sorted[i])
				}
				found = true
			}
			if !found {
				break
			}
		}
		blocks = append(blocks, b.glyphs)
	}
	return blocks
}

// outlierMatches collects, per in-range baseline, the glyph nearest the block
// on one side (-1 left, +1 right) within colSpace2 of the extent.
func outlierMatches(sorted []interpret.Glyph, used []bool, b *glyphBlock, intra, col2 float64, side int) []int {
	type cand struct{ idx, y int }
	byBaseline := map[float64]int{}
	var order []float64
	for i := range sorted {
		g := &sorted[i]
		if used[i] || g.Y < b.baseLo-intra || g.Y > b.baseHi+intra ||
			math.Abs(g.Size-b.size) >= maxBlockFontSizeDelta3*b.size {
			continue
		}
		if side < 0 {
			e := glyphEnd(g)
			if e > b.xMin || e <= b.xMin-col2 {
				continue
			}
		} else {
			if g.X < b.xMax || g.X >= b.xMax+col2 {
				continue
			}
		}
		if prev, ok := byBaseline[g.Y]; ok {
			if side > 0 && g.X < sorted[prev].X || side < 0 && g.X > sorted[prev].X {
				byBaseline[g.Y] = i
			}
			continue
		}
		byBaseline[g.Y] = i
		order = append(order, g.Y)
	}
	sort.Float64s(order)
	var out []int
	for _, y := range order {
		out = append(out, byBaseline[y])
	}
	return out
}

// orderBlocks emits blocks in poppler reading order. Phases mirror
// TextPage::coalesce's reading-order section: extended extents claim the
// whitespace against vertically overlapping neighbors (updatePriMinMax); a
// table-correspondence pass detects 2x2-aligned block groups (fblk2/3/4 with
// six alignment checks) and stamps tableId, after which table members' extents
// become the whole-table envelope and other blocks extend toward blocks that
// start below them without crossing neighbors; a depth-first traversal
// (TextBlock::visitDepthFirst; topological sort per "High Performance Document
// Layout Analysis", Breuel 2003) orders table mates by x/y adjacency and
// everything else by rule 1 (same column band, j above i) or rule 2 (j
// entirely left of i).
func orderBlocks(blocks [][]interpret.Glyph, pageWidth float64) [][]interpret.Glyph {
	n := len(blocks)
	if n == 0 {
		return nil
	}
	if n == 1 {
		return blocks
	}
	yLo := make([]float64, n)
	yHi := make([]float64, n)
	xMin := make([]float64, n)
	xMax := make([]float64, n)
	size := make([]float64, n)
	for i, b := range blocks {
		lo, hi := math.Inf(1), math.Inf(-1)
		lo2, hi2 := math.Inf(1), math.Inf(-1)
		for _, g := range b {
			if g.Y < lo {
				lo = g.Y
			}
			if g.Y > hi {
				hi = g.Y
			}
			if g.X < lo2 {
				lo2 = g.X
			}
			if e := glyphEnd(&g); e > hi2 {
				hi2 = e
			}
		}
		yLo[i], yHi[i], xMin[i], xMax[i] = lo, hi, lo2, hi2
		size[i] = b[0].Size
		// The block box carries font-box height around the baseline range
		// (poppler boxes span ascent..descent): same-baseline neighbors then
		// overlap vertically and bound each other's whitespace extension.
		sz := b[0].Size
		if sz <= 0 {
			sz = 2
		}
		yLo[i] -= 0.25 * sz
		yHi[i] += 0.75 * sz
	}
	// Extended extents (TextBlock::ExMin/ExMax) start at the raw boxes; the
	// table envelopes and the below-starting extension below refine them.
	// (Poppler's priMin/priMax whitespace bands serve other output modes and
	// are not part of the reading-order rules.)
	exMin := append([]float64(nil), xMin...)
	exMax := append([]float64(nil), xMax...)
	yOverlap := func(a, b int) bool { return yLo[b] < yHi[a] && yHi[b] > yLo[a] }
	xOverlap := func(a, b int) bool { return xMin[b] < xMax[a] && xMax[b] > xMin[a] }
	// Table correspondence: for each block find fblk2 (right, y-overlap,
	// nearest), fblk3 (below, x-overlap, nearest), fblk4 (right of and below,
	// jointly nearest); require the four not to pairwise overlap except the
	// fblk4-corner relations, then six alignment checks -- any x correspondence
	// plus any y correspondence stamps a shared tableId (union via max).
	tableID := make([]int, n)
	for i := range tableID {
		tableID[i] = -1
	}
	numTables := 0
	for i := 0; i < n; i++ {
		f2, f3, f4 := -1, -1, -1
		// byMin0/byMin1 track the closest block below in owl y-up space: the largest
		// lower edge among candidates, so they start at negative infinity.
		bxMin0, bxMin1 := math.Inf(1), math.Inf(1)
		byMin0, byMin1 := math.Inf(-1), math.Inf(-1)
		for j := 0; j < n; j++ {
			if j == i {
				continue
			}
			if yOverlap(i, j) && xMin[j] > xMax[i] && xMin[j] < bxMin0 {
				bxMin0 = xMin[j]
				f2 = j
			} else if xOverlap(i, j) && yLo[j] < yLo[i] && yLo[j] > byMin0 {
				byMin0 = yLo[j]
				f3 = j
			} else if xMin[j] > xMax[i] && xMin[j] < bxMin1 && yLo[j] < yLo[i] && yLo[j] > byMin1 {
				bxMin1, byMin1 = xMin[j], yLo[j]
				f4 = j
			}
		}
		if f2 < 0 || f3 < 0 || f4 < 0 {
			continue
		}
		// The corner must not overlap fblk3 in x or fblk2 in y; fblk2/fblk3
		// must not overlap each other; fblk4 must sit within fblk2's x range
		// and fblk3's y range.
		if xOverlap(f3, f4) || yOverlap(f2, f4) || xOverlap(f2, f3) || yOverlap(f2, f3) ||
			xMin[f4] > xMax[f2] || xMax[f4] < xMin[f2] || yLo[f4] > yHi[f3] || yHi[f4] < yLo[f3] {
			continue
		}
		minSize := size[i]
		for _, k := range []int{f2, f3, f4} {
			if size[k] < minSize {
				minSize = size[k]
			}
		}
		deltaX := minColSpacing1 * minSize
		deltaY := maxIntraLineDelta * minSize
		cx := func(k int) float64 { return (xMin[k] + xMax[k]) / 2 }
		corrX, corrY := 0, 0
		if math.Abs(cx(i)-cx(f3)) <= deltaX && math.Abs(cx(f2)-cx(f4)) <= deltaX {
			corrX++
		}
		if math.Abs((yLo[i]+yHi[i])/2-(yLo[f2]+yHi[f2])/2) <= deltaY && math.Abs((yLo[f3]+yHi[f3])/2-(yLo[f4]+yHi[f4])/2) <= deltaY {
			corrY++
		}
		if math.Abs(xMin[i]-xMin[f3]) <= deltaX && math.Abs(xMin[f2]-xMin[f4]) <= deltaX {
			corrX++
		}
		if math.Abs(xMax[i]-xMax[f3]) <= deltaX && math.Abs(xMax[f2]-xMax[f4]) <= deltaX {
			corrX++
		}
		if math.Abs(yHi[i]-yHi[f2]) <= deltaY && math.Abs(yHi[f3]-yHi[f4]) <= deltaY {
			corrY++
		}
		if math.Abs(yLo[i]-yLo[f2]) <= deltaY && math.Abs(yLo[f3]-yLo[f4]) <= deltaY {
			corrY++
		}
		if corrX <= 0 || corrY <= 0 {
			continue
		}
		table := tableID[i]
		for _, k := range []int{f2, f3, f4} {
			if tableID[k] > table {
				table = tableID[k]
			}
		}
		if table < 0 {
			table = numTables
			numTables++
		}
		tableID[i], tableID[f2], tableID[f3], tableID[f4] = table, table, table, table
	}
	// Table members: extended extents become the whole-table envelope.
	envelopeXMin := make([]float64, numTables)
	envelopeXMax := make([]float64, numTables)
	envelopeYLo := make([]float64, numTables)
	envelopeYHi := make([]float64, numTables)
	for t := 0; t < numTables; t++ {
		envelopeXMin[t], envelopeXMax[t] = math.Inf(1), math.Inf(-1)
		envelopeYLo[t], envelopeYHi[t] = math.Inf(1), math.Inf(-1)
	}
	for i := range blocks {
		if tableID[i] >= 0 {
			if exMin[i] < envelopeXMin[tableID[i]] {
				envelopeXMin[tableID[i]] = exMin[i]
			}
			if exMax[i] > envelopeXMax[tableID[i]] {
				envelopeXMax[tableID[i]] = exMax[i]
			}
			if yLo[i] < envelopeYLo[tableID[i]] {
				envelopeYLo[tableID[i]] = yLo[i]
			}
			if yHi[i] > envelopeYHi[tableID[i]] {
				envelopeYHi[tableID[i]] = yHi[i]
			}
		}
	}
	// The mate rules below compare RAW font boxes (poppler xMin/xMax/yMin/
	// yMax), so keep copies before the envelope overwrites the working boxes.
	yLoRaw := append([]float64(nil), yLo...)
	yHiRaw := append([]float64(nil), yHi...)
	for i := range blocks {
		if tableID[i] >= 0 {
			exMin[i], exMax[i] = envelopeXMin[tableID[i]], envelopeXMax[tableID[i]]
			yLo[i], yHi[i] = envelopeYLo[tableID[i]], envelopeYHi[tableID[i]]
		}
	}
	// Other blocks: extend in x toward blocks that start below them, without
	// crossing y-overlapping neighbors (poppler's "extend without hitting
	// neighbours").
	for i := range blocks {
		if tableID[i] >= 0 {
			continue
		}
		gapMin, gapMax := math.Inf(-1), math.Inf(1)
		for j := range blocks {
			if j == i || !yOverlap(i, j) {
				continue
			}
			if xMin[j] < gapMax && xMin[j] > xMax[i] {
				gapMax = xMin[j]
			}
			if xMax[j] > gapMin && xMax[j] < xMin[i] {
				gapMin = xMax[j]
			}
		}
		for j := range blocks {
			if j == i || yHi[j] > yLo[i] {
				continue
			}
			if xMax[j] > exMax[i] && xMax[j] <= gapMax {
				exMax[i] = xMax[j]
			}
			if xMin[j] < exMin[i] && xMin[j] >= gapMin {
				exMin[i] = xMin[j]
			}
		}
	}
	// Depth-first traversal (visitDepthFirst): visiting a block first visits
	// every unvisited block that comes before it, then emits it; the outer
	// loop seeds at block-creation order (topmost, leftmost seeds first).
	visited := make([]bool, n)
	var out [][]interpret.Glyph
	var dfs func(i int)
	dfs = func(i int) {
		if visited[i] {
			return
		}
		visited[i] = true
		for j := 0; j < n; j++ {
			if visited[j] {
				continue
			}
			before := false
			if tableID[i] >= 0 && tableID[j] == tableID[i] {
				// Table mates: row-mate to the left, or any block above in the
				// table (owl y points up, so "above" is yLo[j] >= yHi[i]); raw
				// font boxes decide, not the envelope.
				if xMax[j] <= xMin[i] && yLoRaw[j] < yHiRaw[i] && yHiRaw[j] > yLoRaw[i] || yLoRaw[j] >= yHiRaw[i] {
					before = true
				}
			} else {
				xOver := exMin[j] <= exMin[i] && exMin[i] <= exMax[j] || exMin[i] <= exMin[j] && exMin[j] <= exMax[i]
				if xOver && yHi[j] > yHi[i] {
					before = true // rule 1: same column band, j's top edge above i's
				} else if exMax[j] <= exMin[i] {
					before = true // rule 2: j entirely left of i
				}
			}
			if before {
				dfs(j)
			}
		}
		out = append(out, blocks[i])
	}
	for i := 0; i < n; i++ {
		dfs(i)
	}
	return out
}
