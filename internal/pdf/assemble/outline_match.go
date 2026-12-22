package assemble

import (
	"strings"
	"unicode/utf8"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// ApplyOutlineLevels anchors titles to the bookmark tree in two stages.
//
// Stage 1: detected title lines pair with bookmark text on the same page
// (normalized mutual containment, preserving existing behavior); matched lines
// take the bookmark depth over the heuristic level -- each bookmark is consumed
// at most once.
//
// Stage 2 (inference): unused bookmarks look for body lines on the same page;
// on normalized **equality** or strong containment (shorter side >= 60% of the
// longer and >= 6 chars) the line is promoted to a title with the bookmark
// depth -- section styles with no static signal such as LaTeX small caps
// (LMRomanCaps10) and smaller sizes (9pt "Setting") account for most of the
// 1078 arXiv L2 misses, and only bookmarks give the authoritative answer, as
// with MinerU's layout model. Promotion guards: body lines only, not lists, not
// edge-zone, weak containment does not promote.
func ApplyOutlineLevels(classified [][]ClassifiedLine, items []syntax.OutlineItem) {
	used := make([]bool, len(items))
	byPage := make(map[int][]int, len(items))
	for i, it := range items {
		if it.Page > 0 && it.Title != "" {
			byPage[it.Page] = append(byPage[it.Page], i)
		}
	}
	// Stage 1: pair title lines and override the level.
	for _, lines := range classified {
		for li := range lines {
			cl := &lines[li]
			if cl.Kind != KindTitle || cl.Page <= 0 {
				continue
			}
			if i, ok := bestBookmark(byPage, items, used, cl.Page, cl.Text, false); ok {
				cl.Level = items[i].Level
				used[i] = true
			}
		}
	}
	// Stage 2: infer and promote.
	for _, lines := range classified {
		for li := range lines {
			cl := &lines[li]
			if cl.Kind != KindBody || cl.List || cl.Page <= 0 || inEdgeZone(cl.Line) {
				continue
			}
			if i, ok := bestBookmark(byPage, items, used, cl.Page, cl.Text, true); ok {
				cl.Kind = KindTitle
				cl.Level = items[i].Level
				used[i] = true
			}
		}
	}
}

// bestBookmark finds the best unused bookmark on the same page whose normalized
// text mutually contains the line text; with strict, requires equality or
// strong containment (prevents body sentences that happen to contain bookmark
// words from being promoted). Matching is case-insensitive: uppercase display
// styling (all-caps section headings) must not block the pairing with the
// author-cased bookmark title.
func bestBookmark(byPage map[int][]int, items []syntax.OutlineItem, used []bool, page int, text string, strict bool) (int, bool) {
	t := NormalizeText(text)
	if t == "" {
		return 0, false
	}
	t = strings.ToLower(t)
	best, bestSim := -1, -1
	for _, i := range byPage[page] {
		if used[i] {
			continue
		}
		b := strings.ToLower(NormalizeText(items[i].Title))
		if b == "" {
			continue
		}
		if t != b && !strings.Contains(t, b) && !strings.Contains(b, t) {
			continue
		}
		// Degenerate-containment guard: a tiny line fragment (stray math glyph
		// misread as a title) is contained in nearly any same-page bookmark and
		// steals it, leaving the real heading unanchored (measured: a lone "n"
		// line consumed a full section bookmark, arXiv 2612.16736v1). Require
		// the shorter side to carry a minimum number of runes; equality always
		// passes.
		short, long := t, b
		if len(short) > len(long) {
			short, long = long, short
		}
		if short != long && runeLen(short) < minMatchRunes {
			continue
		}
		if strict && !strongPair(t, b) {
			continue
		}
		if s := commonPrefixLen(t, b); s > bestSim {
			best, bestSim = i, s
		}
	}
	if best < 0 {
		return 0, false
	}
	return best, true
}

// strongPair is the strong-containment check: equality passes; otherwise the
// shorter side is >= 60% of the longer and >= 6 chars.
func strongPair(a, b string) bool {
	if a == b {
		return true
	}
	m, n := len(a), len(b)
	if m > n {
		m, n = n, m
	}
	return m >= 6 && m*5 >= n*3
}

// minMatchRunes is the minimum rune count of the shorter side for a non-equal
// containment match (see the degenerate-containment guard in bestBookmark).
const minMatchRunes = 4

// runeLen counts runes without allocating (strings are short here).
func runeLen(s string) int { return utf8.RuneCountInString(s) }

// commonPrefixLen is the longest common prefix of normalized text (byte-level;
// UTF-8 self-synchronization ensures prefix bytes are prefix characters).
func commonPrefixLen(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}
