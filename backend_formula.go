package owl

// Inline formula (layout inline_formula region) projection and line text rewriting.
//
// Contract: inline formulas do not form a separate node; instead the OCR chars of
// the formula segment in line text are replaced with "$LaTeX$" -- matching the
// OmniDocBench ground-truth shape (ground-truth text_block text embeds "$...$";
// under the md criterion the evaluator parses "$...$" as an inline formula item),
// without breaking paragraph semantics (the line stays a normal body text node).

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/3th1nk/owl/internal/pdf/assemble"
)

// Layout and size thresholds for inline formulas: inline formulas can be small
// (a single symbol), but too-small boxes are mostly layout false positives; the
// score threshold follows the layout model default.
const (
	inlineFormulaMinScore = 0.45
	inlineFormulaMinW     = 8.0
	inlineFormulaMinH     = 8.0
)

// formulaRefMinChars is the reference reliability threshold for the consistency
// guard: when region OCR text has fewer alphanumeric chars than this, OCR
// basically recognized nothing and must not veto the formula recognition result.
const formulaRefMinChars = 4

// inlineFormulaCtx holds the inputs for one inline formula pass.
type inlineFormulaCtx struct {
	ols     []OCRLine // raw OCR lines (image pixel coordinates)
	olsIdx  []int     // index into ols for each assembly line
	lines   []assemble.Line
	regions []LayoutRegion
	w, h    int
	rgb     []uint8
	formula FormulaRecognizer
	text    TextRegionRecognizer
}

// ocrInlineFormula recognizes layout inline_formula regions as LaTeX and writes
// them back into line text. Returns the number of rewritten lines.
func ocrInlineFormula(c inlineFormulaCtx) int {
	if c.formula == nil || c.text == nil || len(c.lines) == 0 {
		return 0
	}
	// Group by line first: a line may contain multiple inline formulas, which
	// must be replaced in left-to-right order (a later one's char location must
	// not fall into already-written LaTeX).
	type hit struct {
		box   [4]float64
		latex string
		ftext string // second recognition text for the region (shared by char location and guard)
	}
	perLine := map[int][]hit{}
	for _, r := range c.regions {
		if r.Class != "inline_formula" || r.Score < inlineFormulaMinScore {
			continue
		}
		fw, fh := r.Box[2]-r.Box[0], r.Box[3]-r.Box[1]
		if fw < inlineFormulaMinW || fh < inlineFormulaMinH {
			continue
		}
		latex, err := c.formula.RecognizeFormulaRegion(c.w, c.h, c.rgb, r.Box)
		if err != nil || latex == "" {
			continue // recognition failed: keep line text as-is
		}
		// Region re-recognition (once per region): used both as the char-location
		// reference and for the consistency guard -- the formula model hallucinates
		// LaTeX unrelated to the image on tiny/truncated crops, where keeping the
		// original OCR text is more reliable.
		ftext, err := c.text.RecognizeTextRegion(c.w, c.h, c.rgb, r.Box)
		if err != nil || ftext == "" {
			continue
		}
		if !formulaConsistent(ftext, latex) {
			if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
				fmt.Println("[dbg] inline formula rejected visual:", ftext, "| recognized:", latex)
			}
			continue
		}
		li, ok := c.lineOf(r.Box)
		if !ok {
			continue
		}
		perLine[li] = append(perLine[li], hit{box: r.Box, latex: latex, ftext: ftext})
	}
	changed := 0
	for li, hits := range perLine {
		sort.SliceStable(hits, func(a, b int) bool { return hits[a].box[0] < hits[b].box[0] })
		cursor := 0 // start byte position of the next formula in the line text
		for _, h := range hits {
			if c.replaceWholeLine(li, h.box, h.latex) {
				changed++
				break // whole line is the formula: no other formula on this line
			}
			next, ok := c.replaceInline(li, h.box, h.latex, h.ftext, cursor)
			if ok {
				changed++
				cursor = next // later formulas are searched only after this position
			}
		}
	}
	return changed
}

// lineOf finds the OCR line carrying the formula box: overlapping the formula
// box in both x and y, taking the one with the largest overlap area.
func (c inlineFormulaCtx) lineOf(box [4]float64) (int, bool) {
	best, bestOv := -1, 0.0
	for li := range c.lines {
		if li >= len(c.olsIdx) {
			break
		}
		ol := c.ols[c.olsIdx[li]]
		x0, x1, y0, y1 := polyBBox(ol.Poly)
		ox := overlapLen(x0, x1, box[0], box[2])
		oy := overlapLen(y0, y1, box[1], box[3])
		if ox <= 0 || oy <= 0 {
			continue
		}
		if ov := ox * oy; ov > bestOv {
			best, bestOv = li, ov
		}
	}
	return best, best >= 0
}

// replaceWholeLine replaces the whole line text with the formula LaTeX when the
// line itself is the formula (detector split the formula into its own text box).
func (c inlineFormulaCtx) replaceWholeLine(li int, box [4]float64, latex string) bool {
	ol := c.ols[c.olsIdx[li]]
	x0, x1, _, _ := polyBBox(ol.Poly)
	// Line almost entirely inside the formula box (2px tolerance).
	if x0 >= box[0]-2 && x1 <= box[2]+2 {
		c.lines[li].Text = "$" + latex + "$"
		return true
	}
	return false
}

// replaceInline inline mixed layout: replaces the line text segment
// corresponding to the formula with "$LaTeX$". ftext is the region's second
// recognition text (char-location reference); from is the minimum allowed start
// byte offset (past the previous formula on the line), preventing a later
// formula's char location from falling into already-written LaTeX. Returns the
// byte position after the replaced formula.
func (c inlineFormulaCtx) replaceInline(li int, box [4]float64, latex, ftext string, from int) (int, bool) {
	ol := c.ols[c.olsIdx[li]]
	lx0, lx1, _, _ := polyBBox(ol.Poly)
	text := c.lines[li].Text
	if text == "" {
		return from, false
	}
	if from > len(text) {
		from = len(text)
	}
	span, ok := findTextSpanFrom(text, ftext, from)
	if !ok {
		// Geometry fallback: estimate the char span from the formula box's
		// horizontal share of the line. Only valid before any replacement on this
		// line -- the geometry maps to the original line text, and after an
		// insertion the coordinate system no longer matches; better to skip than
		// corrupt the text.
		if from > 0 {
			return from, false
		}
		span, ok = estimateSpan(text, lx0, lx1, box[0], box[2], ftext)
		if !ok {
			return from, false
		}
	}
	ins := "$" + latex + "$"
	c.lines[li].Text = text[:span[0]] + ins + text[span[1]:]
	return span[0] + len(ins), true
}

// formulaConsistent reports whether the recognized LaTeX is consistent with the
// OCR characters of the region.
//
// The formula model "hallucinates" LaTeX unrelated to the image on tiny/truncated
// crops (measured: "∠MBN=∠a" -> "= 1 1 \div \square"), where replacing otherwise
// usable OCR text is worse.
//
// Two layers:
//   - **Reference reliability**: when region OCR text has fewer than 4
//     alphanumeric chars, OCR basically recognized nothing and the reference is
//     unreliable -- do not veto on it (measured pages with ground truth
//     "J_{k+1}-J_k=h(X_{k+1})-..." and "\dot{\widetilde{\mathcal{E}}}_z^{m,q}"
//     where region OCR only saw "((Xx" and "εm,9": model recognition was correct,
//     and vetoing by char overlap would kill correct results).
//   - **Consistency**: when the reference is reliable, zero overlap between OCR
//     alphanumeric chars and LaTeX content chars (command names stripped) ->
//     judged hallucination and vetoed.
func formulaConsistent(ocrText, latex string) bool {
	want := map[rune]bool{}
	for _, r := range ocrText {
		if isAlnumRune(r) {
			want[r] = true
		}
	}
	if len(want) < formulaRefMinChars {
		return true // reference unreliable: do not veto
	}
	have := map[rune]bool{}
	for _, r := range latexContentRunes(latex) {
		have[r] = true
	}
	for r := range want {
		if have[r] {
			return true
		}
	}
	return false // zero overlap with image chars: judged hallucination
}

// latexContentRunes extracts LaTeX content chars: strips command names
// (backslash + letters), keeping following argument chars and digits/letters.
func latexContentRunes(latex string) []rune {
	out := make([]rune, 0, len(latex))
	rs := []rune(latex)
	for i := 0; i < len(rs); i++ {
		if rs[i] == '\\' {
			i++ // skip first char of the command name
			for i < len(rs) && isAlnumRune(rs[i]) {
				i++
			}
			i-- // loop increment would skip one extra
			continue
		}
		out = append(out, rs[i])
	}
	return out
}

// isAlnumRune reports whether r is an ASCII letter or digit.
func isAlnumRune(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// findTextSpan locates the char span of ftext in text: exact match first, then
// normalized match (whitespace removed, full-width to half-width). The span is
// byte offsets (directly usable for string slicing).
func findTextSpan(text, ftext string) ([2]int, bool) {
	return findTextSpanFrom(text, ftext, 0)
}

// findTextSpanFrom locates the char span of ftext after byte offset from in text.
func findTextSpanFrom(text, ftext string, from int) ([2]int, bool) {
	if ftext == "" {
		return [2]int{}, false
	}
	if from < 0 {
		from = 0
	}
	if from > len(text) {
		return [2]int{}, false
	}
	if i := strings.Index(text[from:], ftext); i >= 0 {
		i += from
		return [2]int{i, i + len(ftext)}, true
	}
	norm, starts, ends := normalizeForMatch(text)
	target, _, _ := normalizeForMatch(ftext)
	if target == "" {
		return [2]int{}, false
	}
	search := 0
	for search < len(norm) {
		j := strings.Index(norm[search:], target)
		if j < 0 {
			return [2]int{}, false
		}
		j += search
		ja := utf8.RuneCountInString(norm[:j])
		jb := ja + utf8.RuneCountInString(target)
		if ja >= len(starts) || jb > len(starts) {
			return [2]int{}, false
		}
		// Start position must be at/after from (normalized length differs from original; compare by bytes).
		if starts[ja] >= from {
			return [2]int{starts[ja], ends[jb-1]}, true
		}
		search = j + 1
	}
	return [2]int{}, false
}

// normalizeForMatch normalizes text for matching: removes whitespace and
// converts full-width ASCII to half-width. Returns the normalized string and
// each normalized char's byte start/end offsets in the original string.
func normalizeForMatch(s string) (string, []int, []int) {
	var b strings.Builder
	starts := make([]int, 0, len(s))
	ends := make([]int, 0, len(s))
	for i, r := range s {
		origLen := len(string(r))
		switch {
		case r == ' ' || r == '\t' || r == '　':
			continue
		case r >= '！' && r <= '～':
			r = r - '！' + '!'
		}
		b.WriteRune(r)
		starts = append(starts, i)
		ends = append(ends, i+origLen) // original char byte length (full-width -> half-width changes length)
	}
	return b.String(), starts, ends
}

// estimateSpan estimates the char span for the formula from its horizontal
// share of the line; gives up when the estimated segment's similarity to the
// formula's second recognition text is too low (skip rather than corrupt text).
func estimateSpan(text string, lx0, lx1, fx0, fx1 float64, ftext string) ([2]int, bool) {
	if lx1 <= lx0 {
		return [2]int{}, false
	}
	runes := []rune(text)
	n := len(runes)
	if n == 0 {
		return [2]int{}, false
	}
	// Char byte positions.
	offsets := make([]int, n+1)
	for i, r := range runes {
		offsets[i+1] = offsets[i] + len(string(r))
	}
	start := int(float64(n) * (fx0 - lx0) / (lx1 - lx0))
	end := int(float64(n) * (fx1 - lx0) / (lx1 - lx0))
	if start < 0 {
		start = 0
	}
	if end > n {
		end = n
	}
	if end <= start {
		return [2]int{}, false
	}
	seg := string(runes[start:end])
	if !similarEnough(seg, ftext) {
		return [2]int{}, false
	}
	return [2]int{offsets[start], offsets[end]}, true
}

// similarEnough compares char overlap of two texts (as whitespace-stripped char sets).
func similarEnough(a, b string) bool {
	na, _, _ := normalizeForMatch(a)
	nb, _, _ := normalizeForMatch(b)
	if na == "" || nb == "" {
		return false
	}
	set := map[rune]bool{}
	for _, r := range nb {
		set[r] = true
	}
	hit := 0
	for _, r := range na {
		if set[r] {
			hit++
		}
	}
	return float64(hit)/float64(len([]rune(na))) >= 0.5
}

// polyBBox returns the bounding box of a 4-point polygon.
func polyBBox(p [4][2]float64) (x0, x1, y0, y1 float64) {
	x0, y0 = p[0][0], p[0][1]
	x1, y1 = x0, y0
	for _, pt := range p[1:] {
		if pt[0] < x0 {
			x0 = pt[0]
		}
		if pt[0] > x1 {
			x1 = pt[0]
		}
		if pt[1] < y0 {
			y0 = pt[1]
		}
		if pt[1] > y1 {
			y1 = pt[1]
		}
	}
	return x0, x1, y0, y1
}

// overlapLen returns the overlap length of two intervals.
func overlapLen(a0, a1, b0, b1 float64) float64 {
	lo, hi := a0, b0
	if b0 > a0 {
		lo = b0
	}
	if a1 > lo {
		hi = a1
	} else {
		hi = lo
	}
	if b1 < hi {
		hi = b1
	}
	if hi <= lo {
		return 0
	}
	return hi - lo
}
