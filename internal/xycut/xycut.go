// Package xycut implements XYCut++ reading-order sorting based on geometric
// bounding boxes, ported from DocVortex analyzers/native/_shared/xycut.py:
// recursively split page regions by projected whitespace, detect elements
// spanning the column width, and reinsert them at their vertical position.
package xycut

import (
	"math"
	"sort"
)

const (
	defaultBeta          = 1.3
	defaultDensityThresh = 0.9
	overlapThreshold     = 0.1
	minOverlapCount      = 2
	minGapThreshold      = 5.0
	narrowElementRatio   = 0.1
)

// Entry is the minimal geometry of an item to sort (absolute coordinates;
// valid when x1>x0 and y1>y0).
type Entry struct {
	BBox [4]float64 // x0, y0, x1, y1
}

type sortable struct {
	idx  int
	bbox [4]float64
}

func (e sortable) left() float64    { return e.bbox[0] }
func (e sortable) top() float64     { return e.bbox[1] }
func (e sortable) right() float64   { return e.bbox[2] }
func (e sortable) bottom() float64  { return e.bbox[3] }
func (e sortable) width() float64   { return e.bbox[2] - e.bbox[0] }
func (e sortable) height() float64  { return e.bbox[3] - e.bbox[1] }
func (e sortable) area() float64    { return e.width() * e.height() }
func (e sortable) centerX() float64 { return (e.bbox[0] + e.bbox[2]) / 2 }
func (e sortable) centerY() float64 { return (e.bbox[1] + e.bbox[3]) / 2 }

type cutInfo struct {
	position float64
	gap      float64
}

func validBBox(b [4]float64) bool {
	for _, v := range b {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return b[2] > b[0] && b[3] > b[1]
}

// Sort orders entries by XYCut++ and returns their original slice indices.
// Entries with invalid bbox do not participate in geometric sorting and are
// stably placed at the end in relative input order.
func Sort(entries []Entry) []int {
	var sortableEntries []sortable
	var invalid []int
	for i, e := range entries {
		if !validBBox(e.BBox) {
			invalid = append(invalid, i)
			continue
		}
		sortableEntries = append(sortableEntries, sortable{idx: i, bbox: e.BBox})
	}
	ordered := recursiveSegment(sortableEntries, defaultBeta, defaultDensityThresh, nil, minGapThreshold)
	out := make([]int, 0, len(entries))
	for _, e := range ordered {
		out = append(out, e.idx)
	}
	out = append(out, invalid...)
	return out
}

func recursiveSegment(entries []sortable, beta, densityThreshold float64, rootMedianWidth *float64, minVerticalGap float64) []sortable {
	if len(entries) <= 1 {
		return append([]sortable(nil), entries...)
	}
	cross := identifyCrossLayout(entries, beta, rootMedianWidth)
	crossIDs := make(map[int]bool, len(cross))
	for _, e := range cross {
		crossIDs[e.idx] = true
	}
	var main []sortable
	for _, e := range entries {
		if !crossIDs[e.idx] {
			main = append(main, e)
		}
	}
	if len(main) == 0 {
		return sortByYThenX(cross)
	}
	sortedMain := segmentMain(main, beta, densityThreshold, minVerticalGap)
	return mergeCrossLayout(sortedMain, cross)
}

func segmentMain(entries []sortable, beta, densityThreshold float64, minVerticalGap float64) []sortable {
	if len(entries) <= 1 {
		return append([]sortable(nil), entries...)
	}
	density := densityRatio(entries)
	preferHorizontal := density > densityThreshold
	hCut := findBestHorizontalCut(entries)
	vCut := findBestVerticalCut(entries, minVerticalGap)

	preferredCut, fallbackCut := hCut, vCut
	preferredThreshold, fallbackThreshold := minGapThreshold, minVerticalGap
	useHorizontal := preferHorizontal
	if !preferHorizontal {
		preferredCut, fallbackCut = vCut, hCut
		preferredThreshold, fallbackThreshold = minVerticalGap, minGapThreshold
	}
	if preferredCut.gap < preferredThreshold {
		if fallbackCut.gap < fallbackThreshold {
			return sortByYThenX(entries)
		}
		preferredCut = fallbackCut
		useHorizontal = !useHorizontal
	}
	var groups [][]sortable
	if useHorizontal {
		groups = splitByHorizontalCut(entries, preferredCut.position)
	} else {
		groups = splitByVerticalCut(entries, preferredCut.position)
	}
	if len(groups) <= 1 {
		return sortByYThenX(entries)
	}
	var out []sortable
	for _, g := range groups {
		out = append(out, recursiveSegment(g, beta, densityThreshold, nil, minVerticalGap)...)
	}
	return out
}

func identifyCrossLayout(entries []sortable, beta float64, medianWidthOverride *float64) []sortable {
	if len(entries) < 3 {
		return nil
	}
	var medianWidth float64
	if medianWidthOverride != nil && *medianWidthOverride > 0 {
		medianWidth = *medianWidthOverride
	} else {
		widths := make([]float64, len(entries))
		for i, e := range entries {
			widths[i] = e.width()
		}
		sort.Float64s(widths)
		n := len(widths)
		if n%2 == 1 {
			medianWidth = widths[n/2]
		} else {
			medianWidth = (widths[n/2-1] + widths[n/2]) / 2
		}
	}
	threshold := beta * medianWidth
	var out []sortable
	for _, e := range entries {
		if e.width() >= threshold && hasMinimumOverlaps(e, entries, minOverlapCount) {
			out = append(out, e)
		}
	}
	return out
}

func hasMinimumOverlaps(entry sortable, entries []sortable, minCount int) bool {
	count := 0
	for _, other := range entries {
		if other.idx == entry.idx {
			continue
		}
		if horizontalOverlapRatio(entry, other) < overlapThreshold {
			continue
		}
		count++
		if count >= minCount {
			return true
		}
	}
	return false
}

func horizontalOverlapRatio(a, b sortable) float64 {
	overlapWidth := math.Max(0, math.Min(a.right(), b.right())-math.Max(a.left(), b.left()))
	smallerWidth := math.Min(a.width(), b.width())
	if overlapWidth <= 0 || smallerWidth <= 0 {
		return 0
	}
	return overlapWidth / smallerWidth
}

func densityRatio(entries []sortable) float64 {
	region, ok := boundingRegion(entries)
	if !ok {
		return 1
	}
	regionArea := (region[2] - region[0]) * (region[3] - region[1])
	if regionArea <= 0 {
		return 1
	}
	contentArea := 0.0
	for _, e := range entries {
		contentArea += e.area()
	}
	return math.Min(1, contentArea/regionArea)
}

func boundingRegion(entries []sortable) ([4]float64, bool) {
	if len(entries) == 0 {
		return [4]float64{}, false
	}
	left, top := entries[0].left(), entries[0].top()
	right, bottom := entries[0].right(), entries[0].bottom()
	for _, e := range entries[1:] {
		left = math.Min(left, e.left())
		top = math.Min(top, e.top())
		right = math.Max(right, e.right())
		bottom = math.Max(bottom, e.bottom())
	}
	if right <= left || bottom <= top {
		return [4]float64{}, false
	}
	return [4]float64{left, top, right, bottom}, true
}

func findBestVerticalCut(entries []sortable, minVerticalGap float64) cutInfo {
	if len(entries) < 2 {
		return cutInfo{}
	}
	edgeCut := findVerticalCutByEdges(entries)
	if edgeCut.gap >= minVerticalGap || len(entries) < 3 {
		return edgeCut
	}
	region, ok := boundingRegion(entries)
	if !ok {
		return edgeCut
	}
	narrowThreshold := (region[2] - region[0]) * narrowElementRatio
	var filtered []sortable
	for _, e := range entries {
		if e.width() >= narrowThreshold {
			filtered = append(filtered, e)
		}
	}
	if len(filtered) < 2 || len(filtered) == len(entries) {
		return edgeCut
	}
	filteredCut := findVerticalCutByEdges(filtered)
	if filteredCut.gap > edgeCut.gap && filteredCut.gap >= minVerticalGap {
		return filteredCut
	}
	return edgeCut
}

func findVerticalCutByEdges(entries []sortable) cutInfo {
	sorted := append([]sortable(nil), entries...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].left() != sorted[j].left() {
			return sorted[i].left() < sorted[j].left()
		}
		if sorted[i].right() != sorted[j].right() {
			return sorted[i].right() < sorted[j].right()
		}
		return sorted[i].idx < sorted[j].idx
	})
	largestGap := 0.0
	cutPos := 0.0
	hasPrev := false
	prevRight := 0.0
	for _, e := range sorted {
		if hasPrev && e.left() > prevRight {
			gap := e.left() - prevRight
			if gap > largestGap {
				largestGap = gap
				cutPos = (prevRight + e.left()) / 2
			}
		}
		if !hasPrev || e.right() > prevRight {
			prevRight = e.right()
		}
		hasPrev = true
	}
	return cutInfo{position: cutPos, gap: largestGap}
}

func findBestHorizontalCut(entries []sortable) cutInfo {
	if len(entries) < 2 {
		return cutInfo{}
	}
	sorted := append([]sortable(nil), entries...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].top() != sorted[j].top() {
			return sorted[i].top() < sorted[j].top()
		}
		if sorted[i].bottom() != sorted[j].bottom() {
			return sorted[i].bottom() < sorted[j].bottom()
		}
		return sorted[i].idx < sorted[j].idx
	})
	largestGap := 0.0
	cutPos := 0.0
	hasPrev := false
	prevBottom := 0.0
	for _, e := range sorted {
		if hasPrev && e.top() > prevBottom {
			gap := e.top() - prevBottom
			if gap > largestGap {
				largestGap = gap
				cutPos = (prevBottom + e.top()) / 2
			}
		}
		if !hasPrev || e.bottom() > prevBottom {
			prevBottom = e.bottom()
		}
		hasPrev = true
	}
	return cutInfo{position: cutPos, gap: largestGap}
}

func splitByHorizontalCut(entries []sortable, cutY float64) [][]sortable {
	var above, below []sortable
	for _, e := range entries {
		if e.centerY() < cutY {
			above = append(above, e)
		} else {
			below = append(below, e)
		}
	}
	var out [][]sortable
	if len(above) > 0 {
		out = append(out, above)
	}
	if len(below) > 0 {
		out = append(out, below)
	}
	return out
}

func splitByVerticalCut(entries []sortable, cutX float64) [][]sortable {
	var left, right []sortable
	for _, e := range entries {
		if e.centerX() < cutX {
			left = append(left, e)
		} else {
			right = append(right, e)
		}
	}
	var out [][]sortable
	if len(left) > 0 {
		out = append(out, left)
	}
	if len(right) > 0 {
		out = append(out, right)
	}
	return out
}

func mergeCrossLayout(sortedMain, cross []sortable) []sortable {
	if len(cross) == 0 {
		return append([]sortable(nil), sortedMain...)
	}
	if len(sortedMain) == 0 {
		return sortByYThenX(cross)
	}
	var result []sortable
	remaining := append([]sortable(nil), sortedMain...)
	for _, crossEntry := range sortByYThenX(cross) {
		aboveIDs := map[int]bool{}
		for _, e := range remaining {
			if e.bottom() <= crossEntry.top() {
				result = append(result, e)
				aboveIDs[e.idx] = true
			}
		}
		if len(aboveIDs) > 0 {
			kept := remaining[:0]
			for _, e := range remaining {
				if !aboveIDs[e.idx] {
					kept = append(kept, e)
				}
			}
			remaining = kept
		}
		result = append(result, crossEntry)
	}
	result = append(result, remaining...)
	return result
}

func sortByYThenX(entries []sortable) []sortable {
	out := append([]sortable(nil), entries...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].top() != out[j].top() {
			return out[i].top() < out[j].top()
		}
		if out[i].left() != out[j].left() {
			return out[i].left() < out[j].left()
		}
		return out[i].idx < out[j].idx
	})
	return out
}
