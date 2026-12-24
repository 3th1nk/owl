// Package assemble performs rule-based assembly from PDF page facts to
// structure: line grouping, header/footer detection, size-based title inference
// and list detection. Rule ideas reference PdfCraft (text/order, reading, MIT
// OR Apache-2.0) and docling; all are conservative heuristics.
package assemble

import (
	"math"
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/interpret"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// Line is one aggregated line of text facts.
type Line struct {
	Text                  string
	X0, X1                float64 // horizontal extent of the line (user space, origin bottom-left)
	Y                     float64 // line baseline center
	Size                  float64 // max font size within the line
	Page                  int     // page number, 1-based
	PageWidth, PageHeight float64
	FontName              string // base font name with the largest share in the line, used for bold signals; may be empty
	Rotated               bool   // more than half the character facts carry a rotation component (vertical watermark stamps etc.)
	// Marks is a histogram of in-line marked content (StructParents, MCID) ->
	// character count, non-nil only for Tagged PDF documents (keys encoded by
	// syntax.MarkKey), used to anchor titles in the structure tree.
	Marks map[int64]int
	// Chars is the number of decoded characters in the line (inserted word
	// spaces excluded); UntrustedChars counts those decoded without positive
	// mapping evidence. Together they drive the selective OCR fallback: only
	// lines dominated by untrusted decodes are re-recognition candidates.
	Chars          int
	UntrustedChars int
}

// GroupLines groups character facts into lines: cluster by y center (tolerance
// is half the median of all font sizes), sort within a line by x, insert a
// space for gaps over 0.5x the font size. Coordinates stay in user space
// (origin bottom-left); flipping is the projection layer's responsibility.
func GroupLines(glyphs []interpret.Glyph, pageNum int, pageWidth, pageHeight float64) []Line {
	if len(glyphs) == 0 {
		return nil
	}
	sizes := make([]float64, len(glyphs))
	for i, g := range glyphs {
		sizes[i] = g.Size
	}
	sort.Float64s(sizes)
	tolerance := sizes[len(sizes)/2] * 0.5
	if tolerance <= 0 {
		tolerance = 2
	}

	sorted := make([]interpret.Glyph, len(glyphs))
	copy(sorted, glyphs)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Y != sorted[j].Y {
			return sorted[i].Y > sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})

	var lines []Line
	var cur []interpret.Glyph
	curY := math.NaN()
	var prevGlyph *interpret.Glyph

	flush := func() {
		if len(cur) == 0 {
			return
		}
		lines = append(lines, buildLine(cur, pageNum, pageWidth, pageHeight))
		cur = cur[:0]
	}
	for _, g := range sorted {
		if !math.IsNaN(curY) && math.Abs(g.Y-curY) > tolerance {
			flush()
			curY = math.NaN()
			prevGlyph = nil
		}
		if math.IsNaN(curY) {
			curY = g.Y
		}
		// Overlap dedup: identical characters at nearly identical positions
		// (fake-bold/shadow double-font glyph-by-glyph redraw) drop the second
		// one, matching poppler TextBlock::coalesce keepSecond semantics
		// (dupMaxPriDelta 0.1 / dupMaxSecDelta 0.2 x font size). Normal repeated
		// characters (e.g. LL) have advance far above the threshold and are
		// unaffected.
		if prevGlyph != nil && g.Text == prevGlyph.Text &&
			math.Abs(g.X-prevGlyph.X) < 0.1*g.Size &&
			math.Abs(g.Y-prevGlyph.Y) < 0.2*g.Size {
			continue
		}
		cur = append(cur, g)
		prevGlyph = &cur[len(cur)-1]
	}
	flush()
	return lines
}

// buildLine constructs line facts from the character facts in one line.
func buildLine(cur []interpret.Glyph, pageNum int, pageWidth, pageHeight float64) Line {
	sort.SliceStable(cur, func(i, j int) bool { return cur[i].X < cur[j].X })

	// RTL lines rebuild logical order at glyph level: reverse the block order,
	// keep glyph text as-is -- the ToUnicode dst (a ligature glyph mapping to two
	// code points) is the spec-mandated logical order, and character-level
	// reversal inverts dst (measured on lam-alef ligatures: poppler's
	// character-level reversal outputs 0623 0644, spec order is 0644 0623).
	rtl := lineIsRTL(cur)
	if rtl {
		cur = reverseRuns(cur)
	}

	var text strings.Builder
	if rtl {
		text.WriteRune('\u202B')
	}
	x0, x1 := math.MaxFloat64, -math.MaxFloat64
	size := 0.0
	ltrOpen := false
	openLTR := func(on bool) {
		if on && !ltrOpen {
			text.WriteRune('\u202A')
			ltrOpen = true
		} else if !on && ltrOpen {
			text.WriteRune('\u202C')
			ltrOpen = false
		}
	}
	prevLTR := false

	// Two-stage word boundaries (matching poppler TextOutputDev addChar +
	// TextLine::coalesce): stage 1 splits raw words at 0.1x font size
	// (measured: RelatedWork boundary gap/size=0.250 must split), negative-gap
	// overlap (-0.2x font size) and size changes also split; stage 2 re-merges
	// adaptively per line -- when all sub-words are single characters (uniform
	// spacing split apart by stage 1, e.g. french_diacritics full line at 0.331
	// uniform gap), the threshold is 1.3x the smallest positive gap in the line
	// (capped at 0.4x font size), so only boundaries clearly larger than the
	// line's characteristic spacing become word breaks; lines with
	// multi-character sub-words use a threshold of 0.03x font size. No single
	// static threshold satisfies both forms (the 0.36 threshold experiment was
	// net negative overall and rolled back).
	breaks := make([]bool, len(cur))
	deltas := make([]float64, len(cur))
	for i := 1; i < len(cur); i++ {
		g, p := cur[i], cur[i-1]
		gap := g.X - p.X1
		if p.X1 <= 0 {
			gap = g.X - p.X
		}
		deltas[i] = gap
		// CJK-CJK boundary split threshold widens to 0.4x font size: CJK
		// typesetting has no inter-word spaces, and <=0.4em letter-spacing is
		// typographic rather than word separation (vertical-text-selection's
		// 0.2em tracking was split character by character in measurements;
		// issue8424 Korean jamo table-column gap of 3.75x size still splits to
		// preserve the space). 0.4 matches poppler's maxWideCharSpacing upper
		// bound.
		splitThr := 0.1 * g.Size
		if cjkRune(p.Text) && cjkRune(g.Text) {
			splitThr = 0.4 * g.Size
		}
		breaks[i] = gap > splitThr || gap < -0.2*p.Size
	}
	szFirst := cur[0].Size
	threshold := 0.03 * szFirst
	allSingle := true
	{
		count := len([]rune(cur[0].Text))
		for i := 1; i < len(cur); i++ {
			if breaks[i] {
				if count > 1 {
					allSingle = false
					break
				}
				count = len([]rune(cur[i].Text))
			} else {
				count += len([]rune(cur[i].Text))
			}
		}
		if count > 1 {
			allSingle = false
		}
	}
	if allSingle && len(cur) > 1 {
		minSpace := math.Inf(1)
		for i := 1; i < len(cur); i++ {
			if breaks[i] && deltas[i] > 0 && deltas[i] < minSpace {
				minSpace = deltas[i]
			}
		}
		if minSpace > 0 && !math.IsInf(minSpace, 1) {
			threshold = 1.3 * minSpace
			if capSp := 0.4 * szFirst; threshold > capSp {
				threshold = capSp
			}
		}
	}

	for i, g := range cur {
		if i > 0 {
			// Insert a space only at sub-word boundaries using the
			// line-adaptive threshold; inside sub-words (uniform spacing)
			// none is inserted -- poppler's two-stage semantics of 0.1x font
			// size word split plus line-level re-merge.
			if breaks[i] && deltas[i] >= threshold {
				text.WriteString(" ")
			}
		}
		if rtl {
			ltr := glyphIsLTR(g, prevLTR)
			openLTR(ltr)
			prevLTR = ltr
		}
		text.WriteString(g.Text)
		x0 = math.Min(x0, g.X)
		end := g.X1
		if end <= 0 {
			end = g.X + estimateWidth(g)
		}
		x1 = math.Max(x1, end)
		if g.Size > size {
			size = g.Size
		}
	}
	if rtl {
		openLTR(false)
		text.WriteRune('\u202C')
	}
	// Base font name is the largest by character share; rotated when more than
	// half of character facts are rotated. Marked-content histogram is
	// accumulated in the same pass (only Tagged PDF glyphs carry non-negative
	// SP/MCID); character counts feed the selective OCR fallback.
	fontCounts := map[string]int{}
	var marks map[int64]int
	rotated := 0
	chars, untrusted := 0, 0
	for _, g := range cur {
		n := len([]rune(g.Text))
		chars += n
		if g.Untrusted {
			untrusted += n
		}
		if g.FontName != "" {
			fontCounts[g.FontName] += n
		}
		if g.Rotated {
			rotated++
		}
		if g.SP >= 0 && g.MCID >= 0 {
			if marks == nil {
				marks = map[int64]int{}
			}
			marks[syntax.MarkKey(g.SP, g.MCID)] += n
		}
	}
	fontName := ""
	best := 0
	for name, n := range fontCounts {
		if n > best {
			fontName, best = name, n
		}
	}
	return Line{
		Text:           text.String(),
		X0:             x0,
		X1:             x1,
		Y:              cur[0].Y,
		Size:           size,
		Page:           pageNum,
		PageWidth:      pageWidth,
		PageHeight:     pageHeight,
		FontName:       fontName,
		Rotated:        rotated*2 > len(cur),
		Marks:          marks,
		Chars:          chars,
		UntrustedChars: untrusted,
	}
}

// glyphIsLTR determines a glyph's direction: the first strong-direction
// character in Text decides; all-neutral (punctuation/spaces) follow the
// previous run's direction.
func glyphIsLTR(g interpret.Glyph, prevLTR bool) bool {
	for _, r := range g.Text {
		if isLTRChar(r) {
			return true
		}
		if isRTLStrong(r) {
			return false
		}
	}
	return prevLTR
}

// lineIsRTL reports whether the glyph sequence is RTL-dominant: strong-direction
// characters are more than half.
func lineIsRTL(cur []interpret.Glyph) bool {
	total, rtl := 0, 0
	for _, g := range cur {
		for _, r := range g.Text {
			if isRTLStrong(r) {
				rtl++
				total++
			} else if isLTRChar(r) {
				total++
			}
		}
	}
	return total > 0 && rtl*2 > total
}

// isRTLStrong reports strong-direction characters (Hebrew/Arabic base and
// presentation-form blocks).
func isRTLStrong(r rune) bool {
	return (r >= 0x0590 && r <= 0x08FF) || (r >= 0xFB50 && r <= 0xFDFF) || (r >= 0xFE70 && r <= 0xFEFF)
}

// splitGlyphsByDir pre-splits multi-character glyphs into single-direction
// sub-glyphs by character direction (the whole-line single-TJ-string case:
// character-level run boundaries fall inside a glyph); Logical segments (dst
// logical order) are kept whole. Sub-segments share the original glyph geometry
// (no word boundary inside).
func splitGlyphsByDir(cur []interpret.Glyph) []interpret.Glyph {
	out := make([]interpret.Glyph, 0, len(cur))
	for _, g := range cur {
		if g.Logical || len([]rune(g.Text)) <= 1 {
			out = append(out, g)
			continue
		}
		// Split only when directions mix (LTR and strong RTL both present):
		// pure RTL+neutral segments (presentation-form ligatures etc.) stay
		// whole -- reversing the whole segment is correct for Basmala-like
		// samples, while splitting detaches vowel marks from their host letters.
		hasLTR, hasRTL := false, false
		for _, r := range g.Text {
			if isLTRChar(r) {
				hasLTR = true
			} else if isRTLStrong(r) {
				hasRTL = true
			}
		}
		if !hasLTR || !hasRTL {
			out = append(out, g)
			continue
		}
		type seg struct {
			ltr bool
			buf []rune
		}
		var segs []seg
		for _, r := range g.Text {
			ltr := isLTRChar(r)
			strongRTL := isRTLStrong(r)
			if len(segs) > 0 && (segs[len(segs)-1].ltr == ltr || (!ltr && !strongRTL)) {
				segs[len(segs)-1].buf = append(segs[len(segs)-1].buf, r)
				continue
			}
			segs = append(segs, seg{ltr: ltr, buf: []rune{r}})
		}
		for _, s := range segs {
			ng := g
			ng.Text = string(s.buf)
			ng.Logical = false
			out = append(out, ng)
		}
	}
	return out
}

// reverseRuns splits an X-ascending glyph sequence into runs by direction and
// rebuilds logical order: runs are reversed (RTL-dominant lines read right to
// left); within an RTL run the glyph order is reversed and non-Logical
// multi-character glyphs have their characters reversed (visual-order byte
// strings straight from decoding); Logical (single code point, dst logical
// order) and LTR run text stay as-is. Neutral glyphs follow the previous run.
func reverseRuns(cur []interpret.Glyph) []interpret.Glyph {
	cur = splitGlyphsByDir(cur)
	type run struct {
		ltr   bool
		items []interpret.Glyph
	}
	var runs []run
	prevLTR := false
	for _, g := range cur {
		ltr := glyphIsLTR(g, prevLTR)
		if len(runs) > 0 && runs[len(runs)-1].ltr == ltr {
			runs[len(runs)-1].items = append(runs[len(runs)-1].items, g)
		} else {
			runs = append(runs, run{ltr: ltr, items: []interpret.Glyph{g}})
		}
		prevLTR = ltr
	}
	out := make([]interpret.Glyph, 0, len(cur))
	for i := len(runs) - 1; i >= 0; i-- {
		items := runs[i].items
		if !runs[i].ltr {
			for a, b := 0, len(items)-1; a < b; a, b = a+1, b-1 {
				items[a], items[b] = items[b], items[a]
			}
			for k := range items {
				if !items[k].Logical && len([]rune(items[k].Text)) > 1 {
					items[k].Text = reverseString(items[k].Text)
				}
			}
		}
		out = append(out, items...)
	}
	return out
}

// reverseString reverses a string by rune.
func reverseString(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// isLTRChar reports LTR sub-run membership: digits and Latin letters (weak/LTR
// direction).
func isLTRChar(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
}

// estimateWidth estimates the horizontal width of a character fact when no
// glyph advance is available: size x per-character estimate (mixed
// approximation of full-width CJK and half-width Latin).
func estimateWidth(g interpret.Glyph) float64 {
	w := 0.0
	for _, r := range g.Text {
		if r > 0x2E80 { // CJK and full-width blocks
			w += g.Size
		} else {
			w += g.Size * 0.5
		}
	}
	if w == 0 {
		w = g.Size * 0.5
	}
	return w
}

// NormalizeText normalizes line text for repetition comparison: collapses
// whitespace.
func NormalizeText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// cjkRune reports whether the first character of a text segment is
// CJK/ideographic: CJK radicals/ideographs/kana from 0x2E80, full-width forms
// from 0xFF00; Hangul jamo and compatibility jamo and CJK symbols below 0x2E80
// need separate entries (issue8424 Korean jamo table).
func cjkRune(text string) bool {
	for _, r := range text {
		return r >= 0x2E80 || (r >= 0x1100 && r <= 0x11FF) || (r >= 0x3000 && r <= 0x318F)
	}
	return false
}
