package main

// olmOCR-Bench test judgments (matching allenai/olmocr
// olmocr/bench/tests.py, checked 2026-12-15; math requires KaTeX rendering
// comparison and is not ported to Go -- callers skip it).
//
// Deliberate deviations from the Python original: partial_ratio and
// find_near_matches natively use the rapidfuzz/fuzzysearch libraries; here
// they are implemented equivalently with free-start Levenshtein alignment DP
// (the partial_ratio library implementation uses Indel distance, counting a
// substitution as 2 instead of 1 -- its impact on thresholds is covered by the
// owl baseline run convention in equivalence checks; regression gates use owl's
// own baseline).

import (
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// normalizeText matches tests.py normalize_text: markdown stripping ->
// whitespace collapsing -> NFC -> ASCII punctuation.
func normalizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	// <br> and <br/> -> space
	s = replaceRegex(s, "<br>", "<br/>", " ")
	// Bold (**...** and __...__, within a line)
	s = stripPaired(s, "**")
	s = stripPaired(s, "__")
	s = strings.ReplaceAll(s, "<b>", "")
	s = strings.ReplaceAll(s, "</b>", "")
	s = strings.ReplaceAll(s, "<i>", "")
	s = strings.ReplaceAll(s, "</i>", "")
	// Italic (*...* and _..._ paired, within a line)
	s = stripPaired(s, "*")
	s = stripPaired(s, "_")
	s = collapseSpace(s)
	s = normNFC(s)
	r := strings.NewReplacer(
		"‘", "'", "’", "'", "‚", "'",
		"“", `"`, "”", `"`, "„", `"`,
		"＿", "_", "–", "-", "—", "-", "‑", "-", "‒", "-", "−", "-",
		"\u00b5", "\u03bc",
	)
	return r.Replace(s)
}

// replaceRegex replaces literal <br>/<br/> variants (avoiding a regexp
// dependency path -- handles both forms in place).
func replaceRegex(s, a, b, repl string) string {
	for _, pat := range []string{a, b} {
		s = strings.ReplaceAll(s, pat, repl)
	}
	return s
}

// stripPaired removes paired markers (within a line: closing must not cross
// lines; unclosed markers are kept literally). Linear single pass: each marker
// occurrence triggers at most one Index, O(n * marker count) overall -- the old
// implementation rescanned the full text byte by byte on unclosed markers,
// O(n^2), which caused evaluations to "hang" for tens of minutes (isolated * /
// _ are very common in md: 3*3, snake_case).
func stripPaired(s, mark string) string {
	if !strings.Contains(s, mark) {
		return s
	}
	var b strings.Builder
	i := 0
	for i < len(s) {
		lineEnd := strings.IndexByte(s[i:], '\n')
		segEnd := len(s)
		if lineEnd >= 0 {
			segEnd = i + lineEnd
		}
		// Consume markers in pairs within the line.
		j := i
		for j < segEnd {
			k := strings.Index(s[j:segEnd], mark)
			if k < 0 {
				b.WriteString(s[j:segEnd])
				j = segEnd
				break
			}
			k += j
			closeK := strings.Index(s[k+len(mark):segEnd], mark)
			if closeK < 0 {
				// Unclosed: keep the marker literally and skip past it.
				b.WriteString(s[j : k+len(mark)])
				j = k + len(mark)
				continue
			}
			closeK += k + len(mark)
			b.WriteString(s[j:k])
			b.WriteString(s[k+len(mark) : closeK])
			j = closeK + len(mark)
		}
		if lineEnd < 0 {
			break
		}
		b.WriteString("\n")
		i = segEnd + 1
	}
	return b.String()
}

// collapseSpace collapses all whitespace to a single space.
func collapseSpace(s string) string {
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
			}
			prevSpace = true
			continue
		}
		prevSpace = false
		b.WriteRune(r)
	}
	return strings.Trim(b.String(), " ")
}

// normNFC uses x/text/unicode/norm.
func normNFC(s string) string { return norm.NFC.String(s) }

// partialRatio computes the best fuzzy containment similarity of needle in
// haystack (0-100). Free-start Levenshtein alignment: best = min_j dp[m][j],
// similarity = (1 - best/len(needle)) * 100.
func partialRatio(needle, hay string) float64 {
	if len(needle) == 0 || len(hay) == 0 {
		if len(needle) == len(hay) {
			return 100
		}
		return 0
	}
	n, h := []rune(needle), []rune(hay)
	m := len(n)
	prev := make([]int, len(h)+1)
	cur := make([]int, len(h)+1)
	for j := 0; j <= len(h); j++ {
		prev[j] = 0 // free start
	}
	best := m
	for i := 1; i <= m; i++ {
		cur[0] = i
		for j := 1; j <= len(h); j++ {
			cost := 1
			if n[i-1] == h[j-1] {
				cost = 0
			}
			v := prev[j-1] + cost // substitution/match
			if prev[j]+1 < v {
				v = prev[j] + 1 // delete needle char
			}
			if cur[j-1]+1 < v {
				v = cur[j-1] + 1 // insert needle char
			}
			cur[j] = v
		}
		if cur[len(h)] < best {
			best = cur[len(h)]
		}
		for j := 0; j <= len(h); j++ {
			if cur[j] < best {
				best = cur[j] // any intermediate position can be the best window end
			}
		}
		prev, cur = cur, prev
	}
	return (1 - float64(best)/float64(m)) * 100
}

// nearMatchStarts returns all match start positions where needle in haystack
// has edit distance <= maxDist (free-start DP; the start column traces back
// along the optimal path).
func nearMatchStarts(needle, hay string, maxDist int) []int {
	n, h := []rune(needle), []rune(hay)
	m := len(n)
	if m == 0 || len(h) == 0 {
		return nil
	}
	prevD := make([]int, len(h)+1)
	curD := make([]int, len(h)+1)
	prevS := make([]int, len(h)+1)
	curS := make([]int, len(h)+1)
	for j := 0; j <= len(h); j++ {
		prevD[j] = 0
		prevS[j] = j
	}
	ends := []int{}
	for i := 1; i <= m; i++ {
		curD[0] = i
		curS[0] = 0
		for j := 1; j <= len(h); j++ {
			cost := 1
			if n[i-1] == h[j-1] {
				cost = 0
			}
			best, st := prevD[j-1]+cost, prevS[j-1]
			if prevD[j]+1 < best {
				best, st = prevD[j]+1, prevS[j]
			}
			if curD[j-1]+1 < best {
				best, st = curD[j-1]+1, curS[j-1]
			}
			curD[j], curS[j] = best, st
		}
		for j := 0; j <= len(h); j++ {
			if curD[j] <= maxDist && (i == m) {
				ends = append(ends, curS[j])
			}
		}
		prevD, curD = curD, prevD
		prevS, curS = curS, prevS
	}
	// Deduplicate, preserving order.
	seen := map[int]bool{}
	var out []int
	for _, s := range ends {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// runTest dispatches a single test judgment. math returns (false, "not-implemented").
func runTest(tc *testcase, md string) (bool, string) {
	switch tc.Type {
	case "present", "absent":
		return runPresence(tc, md, tc.Type == "absent")
	case "order":
		return runOrder(tc, md)
	case "baseline":
		return runBaseline(tc, md)
	case "format":
		return runFormat(tc, md)
	case "footnote":
		return runFootnote(tc, md)
	case "table":
		return runTable(tc, md)
	case "math":
		return false, "math type requires KaTeX rendering comparison, not implemented"
	}
	return false, "unknown type " + tc.Type
}

// presenceThreshold returns 1 - max_diffs/len(query).
func presenceThreshold(query string, maxDiffs int) float64 {
	l := len([]rune(query))
	if l == 0 {
		l = 1
	}
	return 1.0 - float64(maxDiffs)/float64(l)
}

// runPresence judges present/absent.
func runPresence(tc *testcase, md string, absent bool) (bool, string) {
	query := normalizeText(tc.Text)
	doc := normalizeText(md)
	if tc.CaseSensitiveOff {
		query, doc = strings.ToLower(query), strings.ToLower(doc)
	}
	// first_n / last_n truncation (unused by the current benchmark corpus, retained for support).
	rn := []rune(doc)
	if tc.FirstN != nil && tc.LastN != nil {
		doc = string(rn[:minInt(*tc.FirstN, len(rn))]) + string(rn[maxInt(0, len(rn)-*tc.LastN):])
	} else if tc.FirstN != nil {
		doc = string(rn[:minInt(*tc.FirstN, len(rn))])
	} else if tc.LastN != nil {
		doc = string(rn[maxInt(0, len(rn)-*tc.LastN):])
	}
	threshold := presenceThreshold(query, tc.MaxDiffs)
	best := partialRatio(query, doc) / 100
	if absent {
		if best < threshold {
			return true, ""
		}
		return false, fmt.Sprintf("expected absent %q (threshold %.3f, best %.3f)", trunc(query, 40), threshold, best)
	}
	if best >= threshold {
		return true, ""
	}
	return false, fmt.Sprintf("expected present %q (threshold %.3f, best %.3f)", trunc(query, 40), threshold, best)
}

// runOrder judges order: both before and after near-match and before comes first.
func runOrder(tc *testcase, md string) (bool, string) {
	doc := normalizeText(md)
	before := normalizeText(tc.Before)
	after := normalizeText(tc.After)
	bm := nearMatchStarts(before, doc, tc.MaxDiffs)
	am := nearMatchStarts(after, doc, tc.MaxDiffs)
	if len(bm) == 0 {
		return false, fmt.Sprintf("before %q not matched (max_l_dist %d)", trunc(before, 40), tc.MaxDiffs)
	}
	if len(am) == 0 {
		return false, fmt.Sprintf("after %q not matched (max_l_dist %d)", trunc(after, 40), tc.MaxDiffs)
	}
	for _, bs := range bm {
		for _, as := range am {
			if bs < as {
				return true, ""
			}
		}
	}
	return false, "no before/after position pair found in order"
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
