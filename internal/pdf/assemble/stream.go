package assemble

// Streaming page classification for StreamPDF: mirrors Classify's rules using
// statistics accumulated from the pages observed so far (base font size,
// repeated edge-zone text, dominant body font and title-size bands) instead of
// the whole document. Document-global evidence that only appears later (a
// running header whose second occurrence is more than one page away, a title
// band introduced by a later page, or a document title on a later page when
// an earlier page only has lower-level titles) can differ from Classify's
// whole-document result; StreamPDF documents this boundary.

import (
	"math"
	"sort"
	"strings"
)

// StreamClassifier classifies pages one at a time. AddPage records the
// document-level statistics of one page; ClassifyPage classifies that page
// against all statistics recorded so far.
type StreamClassifier struct {
	sizeCount  map[int]int
	sizeOf     map[int]float64
	sizeTotal  int
	maxSize    float64
	fontBySize map[int]map[string]int
	edgeKeyFPs map[string]map[string]bool
	candidates []streamCand
	titleDone  bool
}

type streamCand struct {
	size     float64
	numbered bool
	curLine  int // index into the page being classified; -1 for earlier pages
}

// NewStreamClassifier returns an empty page-by-page classifier.
func NewStreamClassifier() *StreamClassifier {
	return &StreamClassifier{
		sizeCount:  map[int]int{},
		sizeOf:     map[int]float64{},
		fontBySize: map[int]map[string]int{},
		edgeKeyFPs: map[string]map[string]bool{},
	}
}

// AddPage accumulates statistics from one page's Lines (the same slice Classify
// receives). Call once per page before ClassifyPage.
func (c *StreamClassifier) AddPage(lines []Line) {
	texts := make([]string, 0, len(lines))
	for _, ln := range lines {
		if ln.Size > c.maxSize {
			c.maxSize = ln.Size
		}
		if !inEdgeZone(ln) {
			texts = append(texts, NormalizeText(ln.Text))
			if len([]rune(ln.Text)) >= minBodyRune {
				key := int(ln.Size * 2)
				c.sizeCount[key]++
				c.sizeOf[key] = ln.Size
				c.sizeTotal++
				if ln.FontName != "" {
					m := c.fontBySize[key]
					if m == nil {
						m = map[string]int{}
						c.fontBySize[key] = m
					}
					m[ln.FontName]++
				}
			}
		}
	}
	sort.Strings(texts)
	fp := strings.Join(texts, "\x00")
	for _, ln := range lines {
		if !inEdgeZone(ln) {
			continue
		}
		key := NormalizeText(ln.Text)
		m := c.edgeKeyFPs[key]
		if m == nil {
			m = map[string]bool{}
			c.edgeKeyFPs[key] = m
		}
		m[fp] = true
	}
}

// DocTitleAssigned reports whether a document title flag was already emitted.
func (c *StreamClassifier) DocTitleAssigned() bool { return c.titleDone }

// MarkDocTitleAssigned records that a later anchoring pass assigned the
// document title on a page, so Page classification does not assign it again.
func (c *StreamClassifier) MarkDocTitleAssigned() { c.titleDone = true }

// ResetDocTitleAssigned clears the title-assigned latch so a later page's
// classification may assign DocTitle after an anchoring pass cleared an
// earlier title without placing one.
func (c *StreamClassifier) ResetDocTitleAssigned() { c.titleDone = false }

func (c *StreamClassifier) baseSize() float64 {
	if c.sizeTotal == 0 {
		return c.maxSize
	}
	bestKey, bestN := 0, -1
	for k, n := range c.sizeCount {
		if n > bestN || (n == bestN && k < bestKey) {
			bestKey, bestN = k, n
		}
	}
	return c.sizeOf[bestKey]
}

func (c *StreamClassifier) bodyFont(baseSize float64) string {
	best, bestN := "", 0
	for n, cnt := range c.fontBySize[int(baseSize*2)] {
		if cnt > bestN || (cnt == bestN && (best == "" || n < best)) {
			best, bestN = n, cnt
		}
	}
	return best
}

// ClassifyPage classifies one page's lines. Statistics must include that page
// via AddPage; lookahead pages may have been added as well.
func (c *StreamClassifier) ClassifyPage(lines []Line) []ClassifiedLine {
	baseSize := c.baseSize()
	bodyFont := c.bodyFont(baseSize)
	rotCount := 0
	for _, ln := range lines {
		if lnRotated(ln) {
			rotCount++
		}
	}

	type pageCand struct {
		line     int
		size     float64
		numbered int
	}
	start := len(c.candidates)
	var cands []pageCand
	for li, ln := range lines {
		key := NormalizeText(ln.Text)
		if inEdgeZone(ln) && (len(c.edgeKeyFPs[key]) >= 2 || isPageNumber(ln.Text)) {
			continue
		}
		if lnRotated(ln) && rotCount*2 <= len(lines) {
			continue
		}
		styled := (isBoldFontName(ln.FontName) || isItalicFontName(ln.FontName) ||
			isCapsFontName(ln.FontName)) && ln.FontName != bodyFont
		sizeOK := ln.Size >= baseSize*titleRatio
		styledOK := styled && ln.Size >= baseSize*0.95
		nl := headingNumberLevel(ln.Text)
		numberedOK := nl > 0 && !numItemRe.MatchString(ln.Text) && !numberedNoiseTail(ln.Text)
		if (!sizeOK && !styledOK && !numberedOK) || len([]rune(ln.Text)) > titleMaxRun {
			continue
		}
		if isDisplayMathOrSymbolLine(ln.Text) {
			continue
		}
		cands = append(cands, pageCand{line: li, size: ln.Size, numbered: nl})
		c.candidates = append(c.candidates, streamCand{size: ln.Size, numbered: nl > 0, curLine: li})
	}

	// Size bands across every candidate seen so far (descending, at most
	// maxLevels); levels for this page's banded candidates.
	sorted := append([]streamCand(nil), c.candidates...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].size > sorted[j].size })
	var bands []float64
	levels := map[int]int{}
	for _, cand := range sorted {
		if cand.numbered {
			continue
		}
		pos := -1
		for bi, b := range bands {
			if cand.size >= b*(1-bandRatio) {
				pos = bi
				break
			}
		}
		if pos < 0 {
			if len(bands) >= maxLevels {
				continue
			}
			bands = append(bands, cand.size)
			pos = len(bands) - 1
		}
		if cand.curLine >= 0 {
			levels[cand.curLine] = pos
		}
	}
	for i := start; i < len(c.candidates); i++ {
		c.candidates[i].curLine = -1
	}
	numberShift := 0
	if len(bands) > 0 {
		hasNumbered, below := false, true
		for _, cand := range c.candidates {
			if !cand.numbered {
				continue
			}
			hasNumbered = true
			if cand.size >= bands[0]*(1-bandRatio) {
				below = false
				break
			}
		}
		if hasNumbered && below {
			numberShift = 1
		}
	}

	out := make([]ClassifiedLine, len(lines))
	bodyPitch := medianLinePitch(lines)
	numbered := map[int]int{}
	for _, pc := range cands {
		if pc.numbered > 0 {
			numbered[pc.line] = pc.numbered
		}
	}
	prevList := false
	firstListX := math.Inf(1)
	for li, ln := range lines {
		cl := ClassifiedLine{Line: ln, ListText: ln.Text}
		key := NormalizeText(ln.Text)
		if inEdgeZone(ln) && (len(c.edgeKeyFPs[key]) >= 2 || isPageNumber(ln.Text)) {
			if !inBodyFlow(lines, li, bodyPitch) {
				if ln.Y >= ln.PageHeight*(1-headerZone) {
					cl.Kind = KindHeader
				} else {
					cl.Kind = KindFooter
				}
				out[li] = cl
				prevList = false
				continue
			}
		}
		orphan := orphanOrdinalRe.MatchString(strings.TrimSpace(ln.Text))
		if nl, ok := numbered[li]; ok && !orphan {
			cl.Kind = KindTitle
			cl.Level = nl + numberShift
			out[li] = cl
			prevList = false
			continue
		}
		if lvl, ok := levels[li]; ok && !orphan {
			cl.Kind = KindTitle
			cl.Level = lvl + 1
			if lvl == 0 && !c.titleDone {
				cl.DocTitle = true
				c.titleDone = true
			}
			out[li] = cl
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
			out[li] = cl
			prevList = true
			continue
		}
		cl.Kind = KindBody
		out[li] = cl
		prevList = false
	}
	return out
}
