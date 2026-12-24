package main

// owlbench evaluator part two: baseline / format / footnote / table judgments
// and the RepeatDetector port (matching tests.py + repeatdetect.py).

import (
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

func normNFCImpl(s string) string { return norm.NFC.String(s) }

// runBaseline matches BaselineTest: blank-page length check, non-empty, trailing
// repeated ngrams, disallowed character set (CJK/Emoji -- the benchmark is an
// English corpus, so owl outputting CJK fails; this targets the hallucinations
// and mojibake these tests aim to catch).
func runBaseline(tc *testcase, md string) (bool, string) {
	alnum := func(s string) int {
		n := 0
		for _, r := range s {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				n++
			}
		}
		return n
	}
	content := md
	if tc.MaxLength != nil {
		cnt := content
		if tc.MaxLengthSkip {
			cnt = stripImageTags(content)
		}
		if alnum(cnt) > *tc.MaxLength {
			return false, fmt.Sprintf("blank page produced %d alphanumeric characters", alnum(cnt))
		}
		return true, ""
	}
	if alnum(content) == 0 {
		return false, "text has no alphanumeric characters"
	}
	rd := newRepeatDetector(5)
	rd.add(content)
	for i, cnt := range rd.repeats() {
		if cnt > tc.MaxRepeats {
			return false, fmt.Sprintf("text tail %d-gram repeated %d times", i+1, cnt)
		}
	}
	checkDisallowed := tc.CheckDisallowed == nil || *tc.CheckDisallowed
	if checkDisallowed {
		if bad := disallowedChars(content); bad != "" {
			return false, "text contains forbidden characters " + bad
		}
	}
	return true, ""
}

func stripImageTags(s string) string {
	var b strings.Builder
	i := 0
	for i < len(s) {
		if strings.HasPrefix(s[i:], "![") {
			if j := strings.Index(s[i:], "]("); j >= 0 {
				if k := strings.Index(s[i+j:], ")"); k >= 0 {
					i = i + j + k + 1
					continue
				}
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// repeatDetector ports repeatdetect.py (maxNgramSize=5: count consecutive
// repeats of the trailing size-gram, stepping by size).
type repeatDetector struct {
	maxN int
	data string
}

func newRepeatDetector(maxN int) *repeatDetector { return &repeatDetector{maxN: maxN} }

func (r *repeatDetector) add(s string) { r.data += s }

func (r *repeatDetector) repeats() []int {
	out := make([]int, r.maxN)
	if r.data == "" {
		return out
	}
	text := collapseSpace(r.data)
	for size := 1; size <= r.maxN; size++ {
		if len(text) < size {
			continue
		}
		target := text[len(text)-size:]
		count := 0
		pos := len(text) - size
		for pos >= 0 && text[pos:pos+size] == target {
			count++
			pos -= size
		}
		out[size-1] = count
	}
	return out
}

// disallowedChars returns the first disallowed character (CJK/Emoji -- hallucination probe for the English benchmark).
func disallowedChars(s string) string {
	for _, r := range s {
		switch {
		case r >= 0x4E00 && r <= 0x9FFF,
			r >= 0x3040 && r <= 0x309F,
			r >= 0x30A0 && r <= 0x30FF,
			r >= 0x1F600 && r <= 0x1F64F,
			r >= 0x1F300 && r <= 0x1F5FF,
			r >= 0x1F680 && r <= 0x1F6FF,
			r >= 0x1F1E0 && r <= 0x1F1FF:
			return string(r)
		}
	}
	return ""
}

// runFormat matches FormatTest: extract fragments of the specified format from
// raw text, normalize, then fuzzy-contain the target text.
func runFormat(tc *testcase, md string) (bool, string) {
	query := normalizeText(tc.Text)
	threshold := presenceThreshold(query, tc.MaxDiffs)
	var extracted []string
	switch tc.Format {
	case "heading":
		extracted = extractHeadings(md)
	case "bold":
		extracted = extractMarked(md, "**", "__", "<b>", "</b>", "<strong>", "</strong>")
	case "italic":
		extracted = extractMarked(md, "*", "_", "<i>", "</i>", "<em>", "</em>")
	default:
		return false, "unknown format " + tc.Format
	}
	best := 0.0
	for _, ex := range extracted {
		if r := partialRatio(query, normalizeText(ex)); r > best {
			best = r
		}
	}
	if best/100 >= threshold {
		return true, ""
	}
	return false, fmt.Sprintf("format %s did not match %q (threshold %.3f, best %.1f, candidates %d)", tc.Format, trunc(query, 40), threshold, best, len(extracted))
}

// extractHeadings extracts markdown # headings and <h1-6> headings.
func extractHeadings(md string) []string {
	var out []string
	for _, line := range strings.Split(md, "\n") {
		t := strings.TrimLeft(line, " ")
		n := 0
		for n < len(t) && t[n] == '#' && n < 6 {
			n++
		}
		if n > 0 && n < len(t) && t[n] == ' ' {
			out = append(out, t[n+1:])
		}
	}
	low := strings.ToLower(md)
	for i := 1; i <= 6; i++ {
		open, close := fmt.Sprintf("<h%d>", i), fmt.Sprintf("</h%d>", i)
		for j := 0; j+len(open) <= len(low); {
			s := strings.Index(low[j:], open)
			if s < 0 {
				break
			}
			s += j
			e := strings.Index(low[s:], close)
			if e < 0 {
				break
			}
			out = append(out, md[s+len(open):s+e])
			j = s + e + len(close)
		}
	}
	return out
}

// extractMarked extracts content between paired markers (markdown **/* etc. + HTML tag pairs).
func extractMarked(md string, marks ...string) []string {
	var out []string
	for i := 0; i < len(md); i++ {
		for _, m := range marks {
			if strings.HasPrefix(md[i:], m) {
				if k := strings.Index(md[i+len(m):], m); k >= 0 && k > 0 {
					out = append(out, md[i+len(m):i+len(m)+k])
					i += len(m) + k + len(m) - 1
				}
				break
			}
		}
	}
	return out
}

// runFootnote matches FootnoteTest: marker appears as [^m] (not a definition),
// <sup>m</sup> or superscript digits; optional before/after context (200-char
// window, fuzzy containment after stripping symbols).
func runFootnote(tc *testcase, md string) (bool, string) {
	type pos struct{ start int }
	var positions []pos
	ref := "[^" + tc.Marker + "]"
	for i := 0; i+1 < len(md); {
		s := strings.Index(md[i:], ref)
		if s < 0 {
			break
		}
		s += i
		if s+len(ref) >= len(md) || md[s+len(ref)] != ':' {
			positions = append(positions, pos{s})
		}
		i = s + len(ref)
	}
	supTag := "<sup>" + tc.Marker + "</sup>"
	for i := 0; i+1 < len(md); {
		s := strings.Index(strings.ToLower(md[i:]), strings.ToLower(supTag))
		if s < 0 {
			break
		}
		positions = append(positions, pos{s + i})
		i += s + len(supTag)
	}
	supDigits := map[rune]string{'0': "⁰", '1': "¹", '2': "²", '3': "³", '4': "⁴", '5': "⁵", '6': "⁶", '7': "⁷", '8': "⁸", '9': "⁹"}
	allDigits := true
	for _, r := range tc.Marker {
		if _, ok := supDigits[r]; !ok {
			allDigits = false
		}
	}
	if allDigits {
		sup := ""
		for _, r := range tc.Marker {
			sup += supDigits[r]
		}
		for i := 0; i < len(md); {
			s := strings.Index(md[i:], sup)
			if s < 0 {
				break
			}
			positions = append(positions, pos{s + i})
			i += s + len(sup)
		}
	}
	if len(positions) == 0 {
		return false, fmt.Sprintf("footnote marker %q does not appear as [^m]/<sup>/superscript", tc.Marker)
	}
	if tc.BeforeMark == "" && tc.AfterMark == "" {
		return true, ""
	}
	clean := func(s string) string {
		var b strings.Builder
		for _, r := range normalizeText(s) {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				b.WriteRune(unicode.ToLower(r))
			}
		}
		return b.String()
	}
	beforeOK := tc.BeforeMark == ""
	afterOK := tc.AfterMark == ""
	if tc.BeforeMark != "" {
		target := clean(tc.BeforeMark)
		threshold := presenceThreshold(tc.BeforeMark, tc.MaxDiffs)
		for _, p := range positions {
			start := p.start - 200
			if start < 0 {
				start = 0
			}
			if partialRatio(target, clean(md[start:p.start]))/100 >= threshold {
				beforeOK = true
				break
			}
		}
	}
	if tc.AfterMark != "" {
		target := clean(tc.AfterMark)
		threshold := presenceThreshold(tc.AfterMark, tc.MaxDiffs)
		for _, p := range positions {
			end := p.start + len(tc.Marker) + 200
			if end > len(md) {
				end = len(md)
			}
			if partialRatio(target, clean(md[minInt(p.start+len(tc.Marker), len(md)):end]))/100 >= threshold {
				afterOK = true
				break
			}
		}
	}
	if beforeOK && afterOK {
		return true, ""
	}
	return false, fmt.Sprintf("footnote %q before/after anchor not satisfied (before=%v after=%v)", tc.Marker, beforeOK, afterOK)
}

// runTable matches TableTest: extract grids from markdown pipe tables + HTML
// tables; after a fuzzy target-cell hit, fuzzy-check directional relations
// (up/down/left/right/headers).
func runTable(tc *testcase, md string) (bool, string) {
	threshold := presenceThreshold(tc.Cell, tc.MaxDiffs)
	if threshold < 0.5 {
		threshold = 0.5
	}
	var grids [][][]string
	grids = append(grids, parseMarkdownTables(md)...)
	grids = append(grids, parseHTMLTables(md)...)

	fuzzy := func(a, b string) bool {
		if b == "" {
			return true
		}
		if a == "" {
			return false
		}
		return partialRatio(normalizeText(b), normalizeText(a))/100 >= threshold
	}
	for _, g := range grids {
		for r := range g {
			for c := range g[r] {
				if !fuzzy(g[r][c], tc.Cell) {
					continue
				}
				ok := true
				if tc.Up != "" && !(r > 0 && c < len(g[r-1]) && fuzzy(g[r-1][c], tc.Up)) {
					ok = false
				}
				if ok && tc.Down != "" && !(r+1 < len(g) && c < len(g[r+1]) && fuzzy(g[r+1][c], tc.Down)) {
					ok = false
				}
				if ok && tc.Left != "" && !(c > 0 && fuzzy(g[r][c-1], tc.Left)) {
					ok = false
				}
				if ok && tc.Right != "" && !(c+1 < len(g[r]) && fuzzy(g[r][c+1], tc.Right)) {
					ok = false
				}
				if ok && tc.TopHeading != "" && !(len(g) > 0 && c < len(g[0]) && fuzzy(g[0][c], tc.TopHeading)) {
					ok = false
				}
				if ok && tc.LeftHeading != "" && !(len(g[r]) > 0 && fuzzy(g[r][0], tc.LeftHeading)) {
					ok = false
				}
				if ok {
					return true, ""
				}
			}
		}
	}
	return false, fmt.Sprintf("target cell %q satisfying the grid relation not found in the table", trunc(tc.Cell, 40))
}

// parseMarkdownTables extracts all pipe tables as grids.
func parseMarkdownTables(md string) [][][]string {
	var grids [][][]string
	var cur [][]string
	flush := func() {
		if len(cur) > 1 { // at least 1 data row (divider rows not counted)
			grids = append(grids, cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(md, "\n") {
		t := strings.TrimSpace(line)
		if !strings.Contains(t, "|") {
			flush()
			continue
		}
		cells := splitPipeRow(t)
		if isDividerRow(cells) {
			continue
		}
		cur = append(cur, cells)
	}
	flush()
	return grids
}

// splitPipeRow splits one pipe row into cells (tolerates leading/trailing pipes and escaped \|).
func splitPipeRow(line string) []string {
	t := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(line), "|"), "|")
	var cells []string
	var b strings.Builder
	esc := false
	for _, r := range t {
		switch {
		case esc:
			b.WriteRune(r)
			esc = false
		case r == '\\':
			b.WriteRune(r)
			esc = true
		case r == '|':
			cells = append(cells, strings.TrimSpace(b.String()))
			b.Reset()
		default:
			b.WriteRune(r)
		}
	}
	cells = append(cells, strings.TrimSpace(b.String()))
	return cells
}

// isDividerRow reports whether cells form an md table divider row (---|---).
func isDividerRow(cells []string) bool {
	div := true
	for _, c := range cells {
		t := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(c), "-", ""), ":", "")
		if t != "" {
			div = false
		}
	}
	return div && len(cells) > 0
}

// parseHTMLTables extracts all <table> grids (excluding nested sub-tables -- they are extracted separately).
func parseHTMLTables(md string) [][][]string {
	var grids [][][]string
	low := strings.ToLower(md)
	for i := 0; i+8 <= len(low); {
		s := strings.Index(low[i:], "<table")
		if s < 0 {
			break
		}
		s += i
		e := strings.Index(low[s:], "</table>")
		if e < 0 {
			break
		}
		e += s
		grids = append(grids, htmlTableGrid(md[s:e]))
		i = e + len("</table>")
	}
	return grids
}

// htmlTableGrid extracts a grid from a single <table> block (direct tr/td/th levels).
func htmlTableGrid(block string) [][]string {
	low := strings.ToLower(block)
	var grid [][]string
	for i := 0; i+5 <= len(low); {
		s := strings.Index(low[i:], "<tr")
		if s < 0 {
			break
		}
		s += i
		e := strings.Index(low[s:], "</tr>")
		if e < 0 {
			break
		}
		e += s
		row := strings.ToLower(block[s:e])
		var cells []string
		for j := 0; j+5 <= len(row); {
			cs := -1
			for _, tag := range []string{"<td", "<th"} {
				if k := strings.Index(row[j:], tag); k >= 0 && (cs < 0 || j+k < cs) {
					cs = j + k
				}
			}
			if cs < 0 {
				break
			}
			body := row[cs:]
			ce := -1
			for _, tag := range []string{"</td>", "</th>"} {
				if k := strings.Index(body, tag); k >= 0 && (ce < 0 || k < ce) {
					ce = k
				}
			}
			if ce < 0 {
				break
			}
			cells = append(cells, strings.TrimSpace(stripHTMLTags(body[len("<td>"):ce])))
			j = cs + ce + 5
		}
		if len(cells) > 0 {
			grid = append(grid, cells)
		}
		i = e + 5
	}
	return grid
}

// stripHTMLTags strips inline tags.
func stripHTMLTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		if r == '<' {
			inTag = true
		} else if r == '>' {
			inTag = false
		} else if !inTag {
			b.WriteRune(r)
		}
	}
	return b.String()
}
