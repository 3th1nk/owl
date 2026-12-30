package assemble

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Kind is the assembly classification of a line.
type Kind int

const (
	KindBody   Kind = iota // body text
	KindHeader             // header (furniture)
	KindFooter             // footer (furniture)
	KindTitle              // title (level stored in Level)
)

// ClassifiedLine is a classified line.
type ClassifiedLine struct {
	Line
	Kind        Kind
	Level       int    // title level (1..maxLevels); 0 for non-titles
	DocTitle    bool   // first top-level title in the document (document title)
	List        bool   // list item
	ListText    string // text with the list marker stripped
	ListLevel   int    // list indent level, 0-based
	ListOrdered bool   // the list marker is a numbering form, not a bullet
}

// Position zones and repetition parameters (conservative values; see the
// approved plan's rule notes).
const (
	headerZone  = 0.12 // top 12% of page height
	footerZone  = 0.10 // bottom 10% of page height
	titleRatio  = 1.15 // title size >= base x 1.15
	titleMaxRun = 120  // max characters in a title
	bandRatio   = 0.05 // relative size difference for clustering
	maxLevels   = 3    // at most 3 title levels
	minBodyRune = 8    // min characters in a line counted for base size
)

// Page number patterns: pure digits with optional dashes at either end, or
// "Page N".
var (
	pageNumRe  = regexp.MustCompile(`^\s*[-–—]?\s*\d{1,4}\s*[-–—]?\s*$`)
	pageWordRe = regexp.MustCompile(`^\s*Page\s+\d{1,4}\s*$`)
)

// List marker patterns.
var (
	bulletRe        = regexp.MustCompile(`^[-–—•●◦‣▪·○*]\s+`)
	numItemRe       = regexp.MustCompile(`^\d{1,3}[.、)]\s+`)
	orphanOrdinalRe = regexp.MustCompile(`^\d{1,3}[.)]?$`)
	// Dot-form alpha markers count only in lowercase: an uppercase single
	// letter + dot is a person's initial or a heading abbreviation far more
	// often than a list marker (measured: "D. Tardon (RedHat)" credit lines
	// lost their initials; lowercased "a. item" lists keep their markers).
	alphaItemRe = regexp.MustCompile(`^[A-Za-z][)]\s+`)
	alphaDotRe  = regexp.MustCompile(`^[a-z][.、]\s+`)
	cjkItemRe   = regexp.MustCompile(`^[一二三四五六七八九十]+[、.]\s*`)
	listRules   = []*regexp.Regexp{bulletRe, numItemRe, alphaItemRe, alphaDotRe, cjkItemRe}
)

// Classify performs assembly classification on all document lines (input ordered
// by page).
func Classify(pages [][]Line) [][]ClassifiedLine {
	baseSize := BaseFontSize(pages)

	// Header/footer candidates: lines in edge zones, counting how many pages
	// with DIFFERENT body content carry each normalized text. The page
	// fingerprint covers non-edge-zone lines only: pages that repeat in their
	// body (form/fixture documents, measured: calgray spec rows and
	// hidden_whitespace label rows -- per-page-varying headers made full-page
	// fingerprints differ) carry no running-header evidence, so their content
	// rows stay out of the furniture layer.
	fp := make([]string, len(pages))
	keyFPs := map[string]map[string]bool{}
	for pi, lines := range pages {
		texts := make([]string, 0, len(lines))
		for _, ln := range lines {
			if inEdgeZone(ln) {
				continue
			}
			texts = append(texts, NormalizeText(ln.Text))
		}
		sort.Strings(texts)
		fp[pi] = strings.Join(texts, "\x00")
		for _, ln := range lines {
			if !inEdgeZone(ln) {
				continue
			}
			key := NormalizeText(ln.Text)
			if keyFPs[key] == nil {
				keyFPs[key] = map[string]bool{}
			}
			keyFPs[key][fp[pi]] = true
		}
	}
	repeat := make(map[string]int, len(keyFPs))
	for k, m := range keyFPs {
		repeat[k] = len(m)
	}

	// Title candidates: size meets threshold or bold/italic at the same size
	// (same-size bold LaTeX sections and same-size italic amsart sections are
	// the main misses, arXiv corpus measured 15% coverage), length-capped,
	// non-furniture. Vertical lines (watermark stamps: tm or CTM rotation,
	// horizontal advance far below expected width) are excluded on pages that
	// are mostly horizontal; fully rotated documents are not excluded. Style
	// neutralization: when the dominant base-size font itself is styled
	// (all-bold/all-italic), the style signal fails, avoiding titling the whole
	// document.
	rotCount := make([]int, len(pages))
	for pi, lines := range pages {
		for _, ln := range lines {
			if lnRotated(ln) {
				rotCount[pi]++
			}
		}
	}
	bodyFont := dominantBodyFont(pages, baseSize)
	type cand struct {
		pageIdx, lineIdx int
		size             float64
	}
	var cands []cand
	for pi, lines := range pages {
		for li, ln := range lines {
			if inEdgeZone(ln) && (repeat[NormalizeText(ln.Text)] >= 2 || isPageNumber(ln.Text)) {
				continue
			}
			if lnRotated(ln) && rotCount[pi]*2 <= len(lines) {
				continue
			}
			styled := (isBoldFontName(ln.FontName) || isItalicFontName(ln.FontName) ||
				isCapsFontName(ln.FontName)) && ln.FontName != bodyFont
			sizeOK := ln.Size >= baseSize*titleRatio
			styledOK := styled && ln.Size >= baseSize*0.95
			// Dotless numbered lines ("1 Introduction", "2.1 Related work")
			// are candidates regardless of size or style: their level comes
			// from the explicit number. The dotted form ("1. First step")
			// stays with the list markers -- the punctuation distinguishes
			// numbered list items from section numbers (arXiv fresh-sample
			// bucket: 144 GT misses, e.g. 2612.46554v1's whole numbered
			// outline at body size in regular font). Sentence-final
			// punctuation or a trailing digit rejects the ambiguous
			// neighbours -- numbered reference entries and legal clauses end
			// with a period, dates and TOC lines end with a page number --
			// while section titles do not (tagged-corpus A/B: 71/71 FP all
			// matched these two shapes).
			numberedOK := headingNumberLevel(ln.Text) > 0 && !numItemRe.MatchString(ln.Text) && !numberedNoiseTail(ln.Text)
			if (!sizeOK && !styledOK && !numberedOK) || len([]rune(ln.Text)) > titleMaxRun {
				continue
			}
			if isDisplayMathOrSymbolLine(ln.Text) {
				continue
			}
			cands = append(cands, cand{pi, li, ln.Size})
		}
	}

	// Cluster sizes in descending order into bands (same band = relative
	// difference < bandRatio), at most maxLevels bands. Numbered candidates are
	// not banded and do not take a slot: their level comes from the explicit
	// number (in documents with many title/watermark false positives, bands get
	// pushed past maxLevels and numbered titles are lost as a whole level --
	// arXiv corpus measured 12pt sections landing in band 4 and being dropped).
	levels := map[[2]int]int{}
	numbered := map[[2]int]int{}
	numberShift := 0
	for _, c := range cands {
		if nl := headingNumberLevel(pages[c.pageIdx][c.lineIdx].Text); nl > 0 {
			numbered[[2]int{c.pageIdx, c.lineIdx}] = nl
		}
	}
	if len(cands) > 0 {
		sort.SliceStable(cands, func(i, j int) bool { return cands[i].size > cands[j].size })
		var bands []float64
		for _, c := range cands {
			key := [2]int{c.pageIdx, c.lineIdx}
			if _, ok := numbered[key]; ok {
				continue
			}
			pos := -1
			for bi, b := range bands {
				if c.size >= b*(1-bandRatio) {
					pos = bi
					break
				}
			}
			if pos < 0 {
				if len(bands) >= maxLevels {
					continue
				}
				bands = append(bands, c.size)
				pos = len(bands) - 1
			}
			levels[key] = pos
		}
		// Title-inclusive nesting: when a document title band exists and every
		// numbered heading sits strictly below it, the numbered scheme nests
		// under the title (+1): documents title themselves above chapter
		// numbering, and the mainstream untagged-PDF convention nests the same
		// way (measured on MinerU / pymupdf4llm; dig1 sample: title H1,
		// sections H2). Numbered headings sharing the title band are peers and
		// keep the numbering depth. Bookmarked or tagged documents correct the
		// level afterwards (ApplyOutlineLevels / ApplyStructLevels override with
		// the authoritative depth), so anchored corpora are unaffected.
		if len(bands) > 0 && len(numbered) > 0 {
			below := true
			for _, c := range cands {
				if numbered[[2]int{c.pageIdx, c.lineIdx}] > 0 && c.size >= bands[0]*(1-bandRatio) {
					below = false
					break
				}
			}
			if below {
				numberShift = 1
			}
		}
	}

	// Emit classifications line by line.
	out := make([][]ClassifiedLine, len(pages))
	titleAssigned := false
	for pi, lines := range pages {
		out[pi] = make([]ClassifiedLine, len(lines))
		bodyPitch := medianLinePitch(lines)
		prevList := false
		firstListX := math.Inf(1)
		for li, ln := range lines {
			cl := ClassifiedLine{Line: ln, ListText: ln.Text}
			key := NormalizeText(ln.Text)
			if inEdgeZone(ln) && (repeat[key] >= 2 || isPageNumber(ln.Text)) {
				// A repeated line still participating in the body's line
				// rhythm is a content row (the first/last row of a grid or
				// table flowing from the page edge), not a running header:
				// its gap to the adjacent body line matches the body pitch,
				// while a running header sits across a rhythm break (measured:
				// hidden_whitespace "U+0020 SPACE" and calgray "WhitePoint"
				// spec rows sat one body pitch above their grid rows and
				// vanished as headers).
				if !inBodyFlow(lines, li, bodyPitch) {
					if ln.Y >= ln.PageHeight*(1-headerZone) {
						cl.Kind = KindHeader
					} else {
						cl.Kind = KindFooter
					}
					out[pi][li] = cl
					prevList = false
					continue
				}
			}
			// An ordinal-only line ("1.", "2.", "3.") is a clause/list ordinal
			// rather than a heading: legal-contract documents number every
			// paragraph and the font band alone cannot tell them from section
			// numbers (bug65649 measured: orphan ordinals are part of the FP
			// set on tagged/arxiv; removal is F1-positive on all corpora).
			// The guard sits at emission, not candidate collection: dropping
			// candidates here would reshuffle the font-size bands and cascade
			// level assignments for unrelated lines (pdfjs measured F1 61.8 ->
			// 43.4 from that cascade alone).
			orphan := orphanOrdinalRe.MatchString(strings.TrimSpace(ln.Text))
			if nl, ok := numbered[[2]int{pi, li}]; ok && !orphan {
				cl.Kind = KindTitle
				cl.Level = nl + numberShift
				out[pi][li] = cl
				prevList = false
				continue
			}
			if lvl, ok := levels[[2]int{pi, li}]; ok && !orphan {
				cl.Kind = KindTitle
				cl.Level = lvl + 1
				if lvl == 0 && !titleAssigned {
					cl.DocTitle = true
					titleAssigned = true
				}
				out[pi][li] = cl
				prevList = false
				continue
			}
			if item, ok := matchListItem(ln.Text); ok {
				cl.Kind = KindBody
				cl.List = true
				cl.ListText = item
				cl.ListOrdered = listMarkerOrdered(ln.Text)
				switch {
				case !prevList:
					firstListX, cl.ListLevel = ln.X0, 0
				case ln.X0 > firstListX+ln.Size:
					cl.ListLevel = 1
				}
				out[pi][li] = cl
				prevList = true
				continue
			}
			cl.Kind = KindBody
			out[pi][li] = cl
			prevList = false
		}
	}
	return out
}

// BaseFontSize returns the document's body base font size: the mode size among
// non-edge-zone lines meeting the character threshold; falls back to the
// largest size in the document when there are no samples.
func BaseFontSize(pages [][]Line) float64 {
	count := map[int]int{}
	sizeOf := map[int]float64{}
	total := 0
	for _, lines := range pages {
		for _, ln := range lines {
			if inEdgeZone(ln) || len([]rune(ln.Text)) < minBodyRune {
				continue
			}
			key := int(ln.Size * 2) // quantized in 0.5pt steps
			count[key]++
			sizeOf[key] = ln.Size
			total++
		}
	}
	if total == 0 {
		best := 0.0
		for _, lines := range pages {
			for _, ln := range lines {
				if ln.Size > best {
					best = ln.Size
				}
			}
		}
		return best
	}
	bestKey, bestN := 0, -1
	for k, n := range count {
		// Ties break to the smaller quantized size (the denser text tier):
		// map iteration order must not decide the base size -- a flipped
		// base moves the titleRatio gate and flickered headings run to run
		// (ZapfDingbats measured: a sample table row appeared as a heading in
		// one parse and vanished in the next).
		if n > bestN || (n == bestN && k < bestKey) {
			bestKey, bestN = k, n
		}
	}
	return sizeOf[bestKey]
}

// inEdgeZone reports whether a line lies in the header/footer zones.
func inEdgeZone(ln Line) bool {
	if ln.PageHeight <= 0 {
		return false
	}
	ratio := ln.Y / ln.PageHeight
	return ratio >= 1-headerZone || ratio < footerZone
}

// medianLinePitch is the median y distance between consecutive distinct
// non-edge-zone lines on a page: the body's line rhythm. 0 without samples.
func medianLinePitch(lines []Line) float64 {
	var ys []float64
	for _, ln := range lines {
		if inEdgeZone(ln) {
			continue
		}
		ys = append(ys, ln.Y)
	}
	if len(ys) < 2 {
		return 0
	}
	sort.Float64s(ys)
	var diffs []float64
	prev := ys[0]
	for _, y := range ys[1:] {
		if y-prev > 2 {
			diffs = append(diffs, y-prev)
		}
		if y > prev {
			prev = y
		}
	}
	if len(diffs) == 0 {
		return 0
	}
	sort.Float64s(diffs)
	return diffs[len(diffs)/2]
}

// inBodyFlow reports whether the edge-zone line at lines[li] participates in
// the body's line rhythm: its gap to the adjacent body line (below for a
// header candidate, above for a footer candidate) is within 1.5x the body
// pitch. bodyPitch <= 0 (no body rhythm) keeps the furniture classification.
func inBodyFlow(lines []Line, li int, bodyPitch float64) bool {
	if bodyPitch <= 0 {
		return false
	}
	ln := lines[li]
	top := ln.Y >= ln.PageHeight*(1-headerZone)
	lim := bodyPitch * 1.5
	for i, other := range lines {
		if i == li || other.PageHeight != ln.PageHeight {
			continue
		}
		if inEdgeZone(other) {
			continue
		}
		gap := ln.Y - other.Y
		if top && gap > 0 && gap <= lim {
			return true
		}
		if !top && gap < 0 && -gap <= lim {
			return true
		}
	}
	return false
}

// isPageNumber reports whether the text matches a pure page number pattern.
func isPageNumber(text string) bool {
	return pageNumRe.MatchString(text) || pageWordRe.MatchString(text)
}

// MatchListItem reports whether text starts with a list marker (bullet or
// numbering, the same rules the assembler uses); used by cross-page passes
// that must recognize list continuations.
func MatchListItem(text string) (string, bool) { return matchListItem(text) }

// matchListItem matches a list marker at line start and returns the text
// without the marker.
func matchListItem(text string) (string, bool) {
	text = strings.TrimLeft(text, " \t")
	if text == "" {
		return "", false
	}
	for _, re := range listRules {
		if loc := re.FindStringIndex(text); loc != nil && loc[0] == 0 {
			return strings.TrimLeft(text[loc[1]:], " \t"), true
		}
	}
	return "", false
}

// listMarkerOrdered reports whether the list marker at the start of text is a
// numbering form (number/letter/CJK ordinal) rather than a bullet -- the same
// rules matchListItem dispatches on.
func listMarkerOrdered(text string) bool {
	text = strings.TrimLeft(text, " \t")
	for _, re := range []*regexp.Regexp{numItemRe, alphaItemRe, alphaDotRe, cjkItemRe} {
		if loc := re.FindStringIndex(text); loc != nil && loc[0] == 0 {
			return true
		}
	}
	return false
}

// headingNumberLevel extracts the explicit heading-number depth:
// "1 Introduction" -> 1, "2.1 Starlike" -> 2, "3.4.1 X" -> 3; returns 0
// without a number. Numbers are a reliable source of section depth in technical
// documents (measured premise: arXiv hyperref tree depth matches it entry by
// entry).
var headingNumRe = regexp.MustCompile(`^(\d{1,3}(?:\.\d{1,3})*)\.?\s+\S`)

func headingNumberLevel(text string) int {
	m := headingNumRe.FindStringSubmatch(strings.TrimLeft(text, " \t"))
	if m == nil {
		return 0
	}
	return strings.Count(m[1], ".") + 1
}

// headerRowByText reports the project-wide first-row header convention
// (markHeaderRow in backend_xlsx.go / backend_docx.go): every non-empty cell
// of the row is textual -- not a number, date, or boolean -- and at least one
// cell is non-empty.
func headerRowByText(row []TableCell) bool {
	any := false
	for _, c := range row {
		if c.Text == "" {
			continue
		}
		any = true
		if isNumericLike(c.Text) {
			return false
		}
	}
	return any
}

// isNumericLike mirrors the spreadsheet value detection: floats, ISO dates,
// booleans.
var dateTimeLayouts = []string{"2006-01-02", "2006-01-02 15:04:05"}

func isNumericLike(s string) bool {
	s = strings.TrimSpace(s)
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return true
	}
	for _, layout := range dateTimeLayouts {
		if _, err := time.Parse(layout, s); err == nil {
			return true
		}
	}
	return s == "true" || s == "false"
}

// numberedNoiseTail rejects dotless-numbered lines whose tail marks them as
// numbered-list or clause noise rather than section titles: a sentence-final
// period (reference entries, legal clauses) or a trailing digit (dates, TOC
// lines with page numbers).
var numberedTailRe = regexp.MustCompile(`[.….。]\s*$|\d\s*$`)

func numberedNoiseTail(text string) bool {
	return numberedTailRe.MatchString(strings.TrimRight(text, " \t"))
}

// isBoldFontName is the bold signal from font names: common bold weight words
// (Medium is too light visually and not recognized; subset prefixes do not
// affect the substring check).
func isBoldFontName(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "bold") || strings.Contains(n, "black") ||
		strings.Contains(n, "semibold") || strings.Contains(n, "extrabold") ||
		strings.Contains(n, "heavy") || strings.Contains(n, "demi")
}

// isItalicFontName is the italic signal from font names (amsart-like sections
// are same-size italic, measured on arXiv corpus); oblique counts as italic.
func isItalicFontName(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "italic") || strings.Contains(n, "oblique")
}

// isCapsFontName is the small-caps font signal (LMRomanCaps10/CMCSC etc., the
// norm for AMS-style section titles; arXiv corpus measured no other signal for
// such titles).
func isCapsFontName(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "caps") || strings.Contains(n, "csc")
}

// lnRotated reports whether a line is vertical: the tm rotation flag on
// character facts, or horizontal advance far below expected width (expected
// about 0.55em/char; arXiv stamp rotation goes through CTM, invisible to the
// tm flag, so the width check is the fallback).
func lnRotated(ln Line) bool {
	if ln.Rotated {
		return true
	}
	n := len([]rune(ln.Text))
	if n == 0 {
		return false
	}
	return ln.X1-ln.X0 < 0.25*0.55*float64(n)*ln.Size
}

// dominantBodyFont is the mode font among base-size lines (basis for bold
// neutralization): non-edge-zone lines meeting the character threshold whose
// quantized size equals the base size; returns "" without samples.
func dominantBodyFont(pages [][]Line, baseSize float64) string {
	count := map[string]int{}
	key := int(baseSize * 2)
	for _, lines := range pages {
		for _, ln := range lines {
			if inEdgeZone(ln) || len([]rune(ln.Text)) < minBodyRune || ln.FontName == "" {
				continue
			}
			if int(ln.Size*2) == key {
				count[ln.FontName]++
			}
		}
	}
	best, bestN := "", 0
	for n, c := range count {
		// Ties break to the lexicographically smallest name: map iteration
		// order must not decide the dominant font -- a flipped bodyFont
		// neutralizes different fonts and flickers the styledOK heading
		// signal run to run (ZapfDingbats measured).
		if c > bestN || (c == bestN && (best == "" || n < best)) {
			best, bestN = n, c
		}
	}
	return best
}

// eqNumTailRe matches a standalone equation number at line end (e.g. "(1)",
// "(2.3)", "[4]").
var eqNumTailRe = regexp.MustCompile(`\s*(?:\(\d+(?:\.\d+)*\)|\[\d+(?:\.\d+)*\])$`)

// isDisplayMathOrSymbolLine conservatively filters out clearly non-title pure
// symbol decoration lines and display math lines, so they are not misclassified
// as titles by large size/italic style or steal DocTitle and size bands. Lines
// with an explicit section number are always exempt.
func isDisplayMathOrSymbolLine(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" {
		return true
	}
	if headingNumberLevel(s) > 0 {
		return false
	}

	var hasAlnum, hasStrongMathOp, hasCJKWord bool
	latinRun, maxLatinWord, cjkRun := 0, 0, 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlnum = true
		}
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			latinRun++
			if latinRun > maxLatinWord {
				maxLatinWord = latinRun
			}
		} else {
			latinRun = 0
		}
		if unicode.Is(unicode.Han, r) {
			cjkRun++
			if cjkRun >= 2 {
				hasCJKWord = true
			}
		} else {
			cjkRun = 0
		}
		if isStrongMathOp(r) {
			hasStrongMathOp = true
		}
	}
	if !hasAlnum {
		return true
	}
	if !hasStrongMathOp {
		return false
	}
	// Has strong math operators and either an equation number tail, or no
	// regular English word (>=4 letters) and no Chinese word (>=2 Han characters).
	if eqNumTailRe.MatchString(s) {
		return true
	}
	return !hasCJKWord && maxLatinWord < 4
}

func isStrongMathOp(r rune) bool {
	switch r {
	case '=', '≤', '≥', '≠', '≈', '≡',
		'∈', '∉', '⊂', '⊆', '⊃', '⊇', '∪', '∩',
		'∑', '∏', '∫', '∬', '∮', '∂', '∇',
		'∀', '∃', '→', '←', '⇒', '⇐', '⇔',
		'∞', '±', '∓', '√', '∝', '⊥', '∥', '⊗', '⊕':
		return true
	}
	return false
}
