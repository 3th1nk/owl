package assemble

// Heading anchoring from the Tagged PDF structure tree (ISO 32000 14.7).
// levels is the output of syntax.StructTree: (StructParents, MCID) -> heading
// level (1..6). The structure tree detects headings (catching heuristic
// misses) and supplies default levels; levels may then be corrected from the
// outline (ApplyOutlineLevels, called as usual) -- LibreOffice-like generators
// map tag levels by style-name number rather than outline level (bug59058
// measured: outline L2-L4, tags H5x9/H6x8); the outline tree derives from
// outline levels, i.e. the author's intended structure. When competitor output
// is a confirmed bug, implement correctly rather than copy (owner, 2026-12-13).

import (
	"strings"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

var _ = syntax.MarkKey // key encoding defined by syntax.MarkKey; explicit reference prevents drift

// ApplyStructLevels reclassifies lines using structure-tree marks and reports
// whether any anchoring took effect. Line characters are tallied per mark: a
// line is a heading when more than half its characters carry a heading level,
// taking the highest-vote level (ties prefer the smaller level) -- wrapped
// long headings are judged per line independently, and multiple MCIDs per run
// aggregate automatically. Headers and footers are unchanged (furniture is
// decided by position/repetition); list lines may be reclassified (Word
// numbered-heading style tags often make heuristics misclassify lists). When
// anchoring takes effect, DocTitle is recomputed (first title of the smallest
// level in document order; later outline correction changes only levels, not
// flags, matching the untagged Classify->Outline order).
func ApplyStructLevels(classified [][]ClassifiedLine, levels map[int64]int) bool {
	if len(levels) == 0 {
		return false
	}
	applied := 0
	minLvl := 1 << 30
	for _, lines := range classified {
		a, min := ApplyStructLevelsPage(lines, levels)
		applied += a
		if min > 0 && min < minLvl {
			minLvl = min
		}
	}
	if applied == 0 {
		return false
	}
	assigned := false
	for _, lines := range classified {
		for li := range lines {
			cl := &lines[li]
			cl.DocTitle = false
			if !assigned && cl.Kind == KindTitle && cl.Level == minLvl {
				cl.DocTitle = true
				assigned = true
			}
		}
	}
	return true
}

// ApplyStructLevelsPage applies structure-tree heading levels to one page's
// classified lines. It returns how many lines were reclassified and the
// smallest title level present on the page after applying (0 when the page has
// no title); it is the page-local half of ApplyStructLevels for streaming
// callers.
func ApplyStructLevelsPage(lines []ClassifiedLine, levels map[int64]int) (applied int, minLvl int) {
	if len(levels) > 0 {
		for li := range lines {
			cl := &lines[li]
			if cl.Kind == KindHeader || cl.Kind == KindFooter || len(cl.Marks) == 0 {
				continue
			}
			counts := map[int]int{}
			total := 0
			for key, n := range cl.Marks {
				total += n
				if lvl := levels[key]; lvl > 0 {
					counts[lvl] += n
				}
			}
			best, bestN := 0, 0
			for lvl, n := range counts {
				if n > bestN || (n == bestN && lvl < best) {
					best, bestN = lvl, n
				}
			}
			// Reclassify only with a majority of marked characters: a heading
			// line merged with body lines (same-y clustering) is not promoted
			// by a few marked characters.
			if best == 0 || bestN*2 < total {
				continue
			}
			if cl.Kind != KindTitle || cl.Level != best {
				cl.Kind = KindTitle
				cl.Level = best
				applied++
			}
		}
	}
	minLvl = 1 << 30
	for _, cl := range lines {
		if cl.Kind == KindTitle && cl.Level > 0 && cl.Level < minLvl {
			minLvl = cl.Level
		}
	}
	if minLvl == 1<<30 {
		minLvl = 0
	}
	return applied, minLvl
}

// ApplyStructLists reclassifies body lines using structure-tree list context
// (/L//LI//Lbl//LBody) and returns the number of reclassified lines. A line
// with a majority of list-marked characters is classified by its dominant
// /LI item: adjacent lines with the same item identity merge into one --
// continuation lines of a wrapped list item fold into the first line
// (continuation body cleared; body projection skips empty text). The level is
// the item's /LI nesting depth (0-based, matching the heuristic indent
// convention); text uses the heuristic bullet stripping (matchListItem; Lbl
// forms that do not match keep the full text). Only KindBody is touched --
// heading anchoring runs first, so headings inside list items are unaffected;
// heading/furniture lines and lines without list marks break the merge chain;
// lines consumed by ruled tables are not in the classification result.
func ApplyStructLists(classified [][]ClassifiedLine, lists map[int64]syntax.ListMark) int {
	if len(lists) == 0 {
		return 0
	}
	applied := 0
	prevItem := -1
	var prevLine *ClassifiedLine
	for _, lines := range classified {
		for li := range lines {
			cl := &lines[li]
			if cl.Kind != KindBody || len(cl.Marks) == 0 {
				prevItem, prevLine = -1, nil
				continue
			}
			itemChars := map[int]int{}
			itemOrdered := map[int]bool{}
			total, listChars := 0, 0
			for key, n := range cl.Marks {
				total += n
				if lm, ok := lists[key]; ok {
					listChars += n
					itemChars[lm.Item] += n
					itemOrdered[lm.Item] = lm.Ordered
				}
			}
			// Classify only with a majority of marked characters: a few list
			// marks merged into a body line do not promote it.
			if listChars == 0 || listChars*2 < total {
				prevItem, prevLine = -1, nil
				continue
			}
			bestItem, bestN := -1, 0
			for it, n := range itemChars {
				// Ties break to the smaller item identity: map iteration order
				// must not decide the dominant list item.
				if n > bestN || (n == bestN && (bestItem < 0 || it < bestItem)) {
					bestItem, bestN = it, n
				}
			}
			if bestItem == prevItem && prevLine != nil {
				// Continuation line of the same item: fold into the first line and clear body.
				prevLine.ListText += " " + strings.TrimSpace(cl.Text)
				cl.List = false
				cl.ListText = ""
				applied++
				continue
			}
			levelChars := map[int]int{}
			for key, n := range cl.Marks {
				if lm, ok := lists[key]; ok && lm.Item == bestItem {
					levelChars[lm.Level] += n
				}
			}
			bestLevel, bestLN := 0, 0
			for lvl, n := range levelChars {
				if n > bestLN || (n == bestLN && lvl < bestLevel) {
					bestLevel, bestLN = lvl, n
				}
			}
			cl.List = true
			cl.ListLevel = bestLevel
			cl.ListOrdered = itemOrdered[bestItem]
			if item, ok := matchListItem(cl.Text); ok {
				cl.ListText = item
			} else {
				cl.ListText = cl.Text
			}
			prevItem, prevLine = bestItem, cl
			applied++
		}
	}
	return applied
}
