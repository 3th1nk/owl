package html

import (
	"context"
	"math"

	xhtml "golang.org/x/net/html"
)

// score holds a node's candidate score (JS node.readability.contentScore).
type score struct {
	contentScore float64
}

// attempt records one fallback attempt's output (JS _attempts).
type attempt struct {
	content    *xhtml.Node
	textLength int
}

// Extractor runs main-content extraction on a copy of the document.
type Extractor struct {
	doc       *xhtml.Node
	body      *xhtml.Node
	scores    map[*xhtml.Node]*score
	dataTable map[*xhtml.Node]bool
	origPaths map[*xhtml.Node]string
	flags     int
	attempts  []attempt
	ctx       context.Context // nil = no cancellation polling
	ticks     int
}

// poll reports the context error every 8192 visited nodes across the
// extraction walks (nil ctx is valid).
func (e *Extractor) poll() error {
	if e.ctx == nil {
		return nil
	}
	if e.ticks++; e.ticks&8191 == 0 {
		return e.ctx.Err()
	}
	return nil
}

// abort reports whether the context is already canceled — checked between
// whole-tree passes (CollectByTag scans have no inner poll points, so the
// per-pass latency bound is one scan).
func (e *Extractor) abort() bool {
	return e.ctx != nil && e.ctx.Err() != nil
}

// Extract extracts main content from a parsed HTML document and returns the
// root node of the content subtree (a standalone DIV). It returns nil on
// failure so the caller falls back to full-document conversion.
// root should be the result of html.Parse; extraction runs on a document copy
// and does not affect root.
func Extract(root *xhtml.Node) *xhtml.Node {
	content, _ := ExtractWithPaths(nil, root)
	return content
}

// ExtractWithPaths is like Extract but also returns a map from copied element
// nodes to their original DOM paths, so downstream in readability mode can
// produce provenance paths matching the full original tree. ctx may be nil;
// when canceled, extraction stops at the next walk poll and returns nil (the
// caller must check ctx before falling back to full-document conversion).
func ExtractWithPaths(ctx context.Context, root *xhtml.Node) (*xhtml.Node, map[*xhtml.Node]string) {
	orig := buildPaths(root)
	paths := map[*xhtml.Node]string{}
	e := &Extractor{
		doc:       cloneNodeTrack(root, orig, paths),
		scores:    map[*xhtml.Node]*score{},
		dataTable: map[*xhtml.Node]bool{},
		origPaths: paths,
		flags:     flagStripUnlikelys | flagWeightClasses | flagCleanConditionally,
		ctx:       ctx,
	}
	if b := e.findByTag(e.doc, "body"); b != nil {
		e.body = b
	}
	e.removeScripts()
	e.prepDocument()
	content := e.grabArticle()
	if content == nil {
		return nil, nil
	}
	e.postProcessContent(content)
	// Post-processing walks exit early on cancellation; report it instead of
	// returning partially cleaned content.
	if e.ctx != nil && e.ctx.Err() != nil {
		return nil, nil
	}
	return content, e.origPaths
}

// findByTag finds the first element with the given tag in the subtree.
func (e *Extractor) findByTag(n *xhtml.Node, name string) *xhtml.Node {
	found := CollectByTag(n, name)
	if len(found) == 0 {
		return nil
	}
	return found[0]
}

// nodeScore returns a node's score, or nil if uninitialized.
func (e *Extractor) nodeScore(n *xhtml.Node) *score {
	return e.scores[n]
}

// initializeNode initializes a node's score (JS _initializeNode).
func (e *Extractor) initializeNode(n *xhtml.Node) {
	s := &score{contentScore: 0}
	switch tag(n) {
	case "DIV":
		s.contentScore += 5
	case "PRE", "TD", "BLOCKQUOTE":
		s.contentScore += 3
	case "ADDRESS", "OL", "UL", "DL", "DD", "DT", "LI", "FORM":
		s.contentScore -= 3
	case "H1", "H2", "H3", "H4", "H5", "H6", "TH":
		s.contentScore -= 5
	}
	s.contentScore += float64(e.classWeight(n))
	e.scores[n] = s
}

// flagIsActive reports whether a flag bit is set.
func (e *Extractor) flagIsActive(flag int) bool { return e.flags&flag > 0 }

// removeFlag clears a flag bit.
func (e *Extractor) removeFlag(flag int) { e.flags &^= flag }

// getNextNode returns the next node in depth-first traversal (JS _getNextNode).
// ignoreSelfAndKids means the current node is about to be removed; continue
// from its next sibling.
func (e *Extractor) getNextNode(node *xhtml.Node, ignoreSelfAndKids bool) *xhtml.Node {
	if !ignoreSelfAndKids {
		if c := firstElement(node); c != nil {
			return c
		}
	}
	if s := nextElement(node); s != nil {
		return s
	}
	for p := node.Parent; p != nil; p = p.Parent {
		if s := nextElement(p); s != nil {
			return s
		}
	}
	return nil
}

// removeAndGetNext removes the node and returns the next node in traversal.
func (e *Extractor) removeAndGetNext(node *xhtml.Node) *xhtml.Node {
	next := e.getNextNode(node, true)
	removeNode(node)
	return next
}

// nextNodeSkipBlank skips whitespace text nodes and returns the next
// non-whitespace node (JS _nextNode, only used by replaceBrs).
func nextNodeSkipBlank(node *xhtml.Node) *xhtml.Node {
	for node != nil && !isElement(node) &&
		readabilityRegexps.whitespace.MatchString(TextContent(node)) {
		node = node.NextSibling
	}
	return node
}

// grabArticle is the main loop: pre-clean, score, pick a block, merge
// siblings, clean up, and retry with fallback rounds when the text is too
// short (JS _grabArticle).
func (e *Extractor) grabArticle() *xhtml.Node {
	page := e.body
	if page == nil {
		return nil
	}

	// Cache page content for fallback retries; recover via deep copy to avoid conflicts with moved nodes.
	pageCache := e.cloneChildren(page)
	var articleContent *xhtml.Node

	for {
		// Restore the page to its initial state and reset per-round state.
		e.restoreChildren(page, pageCache)
		e.scores = map[*xhtml.Node]*score{}
		stripUnlikelyCandidates := e.flagIsActive(flagStripUnlikelys)

		var elementsToScore []*xhtml.Node
		node := e.findByTag(e.doc, "html")
		if node == nil {
			node = e.doc
		}

		// Pre-clean traversal.
		for node != nil {
			if err := e.poll(); err != nil {
				return nil
			}
			matchString := classAttr(node) + " " + idAttr(node)

			if !isProbablyVisible(node) {
				node = e.removeAndGetNext(node)
				continue
			}

			if Attr(node, "aria-modal") == "true" && Attr(node, "role") == "dialog" {
				node = e.removeAndGetNext(node)
				continue
			}

			if stripUnlikelyCandidates {
				if readabilityRegexps.unlikelyCandidates.MatchString(matchString) &&
					!readabilityRegexps.okMaybeItsACandidate.MatchString(matchString) &&
					!hasAncestorTag(node, "table", 3, nil) &&
					!hasAncestorTag(node, "code", 3, nil) &&
					tag(node) != "BODY" && tag(node) != "A" {
					node = e.removeAndGetNext(node)
					continue
				}
				if unlikelyRoles[Attr(node, "role")] {
					node = e.removeAndGetNext(node)
					continue
				}
			}

			switch tag(node) {
			case "DIV", "SECTION", "HEADER", "H1", "H2", "H3", "H4", "H5", "H6":
				if isElementWithoutContent(node) {
					node = e.removeAndGetNext(node)
					continue
				}
			}

			if tagsToScore[tag(node)] {
				elementsToScore = append(elementsToScore, node)
			}

			// Normalize DIVs without block-level children to P.
			if tag(node) == "DIV" {
				node, elementsToScore = e.normalizeDiv(node, elementsToScore)
			}
			node = e.getNextNode(node, false)
		}

		// Paragraph scoring: distribute scores to ancestor levels.
		var candidates []*xhtml.Node
		for _, el := range elementsToScore {
			if err := e.poll(); err != nil {
				return nil
			}
			if el.Parent == nil || !isElement(el.Parent) {
				continue
			}
			text := innerText(el, true)
			if len(text) < 25 {
				continue
			}
			pa := ancestors(el, 5)
			if len(pa) == 0 {
				continue
			}

			contentScore := 1.0
			contentScore += float64(len(readabilityRegexps.commas.Split(text, -1)) - 1)
			extra := len(text) / 100
			if extra > 3 {
				extra = 3
			}
			contentScore += float64(extra)

			for level, anc := range pa {
				if !isElement(anc) || anc.Parent == nil || !isElement(anc.Parent) {
					continue
				}
				if e.scores[anc] == nil {
					e.initializeNode(anc)
					candidates = append(candidates, anc)
				}
				var scoreDivider float64
				switch level {
				case 0:
					scoreDivider = 1
				case 1:
					scoreDivider = 2
				default:
					scoreDivider = float64(level * 3)
				}
				e.scores[anc].contentScore += contentScore / scoreDivider
			}
		}

		// Select top candidates after adjusting by link density.
		var topCandidates []*xhtml.Node
		for _, candidate := range candidates {
			candidateScore := e.scores[candidate].contentScore * (1 - e.linkDensity(candidate))
			e.scores[candidate].contentScore = candidateScore

			pos := len(topCandidates)
			for t := 0; t < len(topCandidates); t++ {
				if e.scores[topCandidates[t]].contentScore < candidateScore {
					pos = t
					break
				}
			}
			if pos < nTopCandidates {
				topCandidates = append(topCandidates, nil)
				copy(topCandidates[pos+1:], topCandidates[pos:])
				topCandidates[pos] = candidate
				if len(topCandidates) > nTopCandidates {
					topCandidates = topCandidates[:nTopCandidates]
				}
			}
		}

		topCandidate := firstOr(topCandidates, nil)
		var parentOfTopCandidate *xhtml.Node

		if topCandidate == nil || tag(topCandidate) == "BODY" {
			// No candidate: fall back to all body content wrapped in a new DIV.
			topCandidate = createElement("div")
			for c := page.FirstChild; c != nil; {
				next := c.NextSibling
				moveTo(topCandidate, c)
				c = next
			}
			moveTo(page, topCandidate)
			e.initializeNode(topCandidate)
		} else {
			// When several candidates have close scores, look for a common ancestor as a better topCandidate.
			var alternativeCandidateAncestors [][]*xhtml.Node
			for i := 1; i < len(topCandidates); i++ {
				if e.scores[topCandidates[i]].contentScore/e.scores[topCandidate].contentScore >= 0.75 {
					alternativeCandidateAncestors = append(alternativeCandidateAncestors, ancestors(topCandidates[i], 0))
				}
			}
			const minimumTopCandidates = 3
			if len(alternativeCandidateAncestors) >= minimumTopCandidates {
				parentOfTopCandidate = topCandidate.Parent
				for parentOfTopCandidate != nil && tag(parentOfTopCandidate) != "BODY" {
					listsContaining := 0
					for _, list := range alternativeCandidateAncestors {
						if listsContaining >= minimumTopCandidates {
							break
						}
						for _, n := range list {
							if n == parentOfTopCandidate {
								listsContaining++
								break
							}
						}
					}
					if listsContaining >= minimumTopCandidates {
						topCandidate = parentOfTopCandidate
						break
					}
					parentOfTopCandidate = parentOfTopCandidate.Parent
				}
			}
			if e.scores[topCandidate] == nil {
				e.initializeNode(topCandidate)
			}

			// Move up if an ancestor on the parent chain has a higher score.
			parentOfTopCandidate = topCandidate.Parent
			lastScore := e.scores[topCandidate].contentScore
			scoreThreshold := lastScore / 3
			for parentOfTopCandidate != nil && tag(parentOfTopCandidate) != "BODY" {
				if e.scores[parentOfTopCandidate] == nil {
					parentOfTopCandidate = parentOfTopCandidate.Parent
					continue
				}
				parentScore := e.scores[parentOfTopCandidate].contentScore
				if parentScore < scoreThreshold {
					break
				}
				if parentScore > lastScore {
					topCandidate = parentOfTopCandidate
					break
				}
				lastScore = e.scores[parentOfTopCandidate].contentScore
				parentOfTopCandidate = parentOfTopCandidate.Parent
			}

			// Keep moving up through single-child ancestors to aid sibling merging.
			parentOfTopCandidate = topCandidate.Parent
			for parentOfTopCandidate != nil && tag(parentOfTopCandidate) != "BODY" &&
				len(ElementChildren(parentOfTopCandidate)) == 1 {
				topCandidate = parentOfTopCandidate
				parentOfTopCandidate = topCandidate.Parent
			}
			if e.scores[topCandidate] == nil {
				e.initializeNode(topCandidate)
			}
		}

		// Sibling merge: move sibling nodes with related content into the article container.
		articleContent = createElement("div")
		siblingScoreThreshold := math.Max(10, e.scores[topCandidate].contentScore*0.2)
		parentOfTopCandidate = topCandidate.Parent
		if parentOfTopCandidate == nil {
			parentOfTopCandidate = page
		}
		siblings := ElementChildren(parentOfTopCandidate)

		for s := 0; s < len(siblings); s++ {
			if err := e.poll(); err != nil {
				return nil
			}
			sibling := siblings[s]
			appendIt := false

			if sibling == topCandidate {
				appendIt = true
			} else {
				contentBonus := 0.0
				if classAttr(sibling) == classAttr(topCandidate) && classAttr(topCandidate) != "" {
					contentBonus += e.scores[topCandidate].contentScore * 0.2
				}
				if e.scores[sibling] != nil &&
					e.scores[sibling].contentScore+contentBonus >= siblingScoreThreshold {
					appendIt = true
				} else if nodeName(sibling) == "P" {
					linkDensity := e.linkDensity(sibling)
					nodeContent := innerText(sibling, true)
					nodeLength := len(nodeContent)
					if nodeLength > 80 && linkDensity < 0.25 {
						appendIt = true
					} else if nodeLength < 80 && nodeLength > 0 && linkDensity == 0 &&
						dotFollowedBySpace.MatchString(nodeContent) {
						appendIt = true
					}
				}
			}

			if appendIt {
				if !alterToDivExceptions[nodeName(sibling)] {
					setTag(sibling, "div")
				}
				moveTo(articleContent, sibling)
				// Re-fetch the sibling list after moving a node and revisit at the same index.
				siblings = ElementChildren(parentOfTopCandidate)
				s--
			}
		}

		e.prepArticle(articleContent)

		parseSuccessful := true
		textLength := len([]rune(innerText(articleContent, true)))
		if textLength < charThreshold {
			parseSuccessful = false
			e.attempts = append(e.attempts, attempt{content: articleContent, textLength: textLength})

			switch {
			case e.flagIsActive(flagStripUnlikelys):
				e.removeFlag(flagStripUnlikelys)
			case e.flagIsActive(flagWeightClasses):
				e.removeFlag(flagWeightClasses)
			case e.flagIsActive(flagCleanConditionally):
				e.removeFlag(flagCleanConditionally)
			default:
				// All fallback rounds failed: take the round with the longest text.
				sortAttemptsDesc(e.attempts)
				if e.attempts[0].textLength == 0 {
					return nil
				}
				articleContent = e.attempts[0].content
				parseSuccessful = true
			}
		}

		if parseSuccessful {
			return articleContent
		}
	}
}

// normalizeDiv normalizes DIVs without block-level children to P (the DIV
// handling in grabArticle), returning the node to continue traversal from and
// the updated list to score.
func (e *Extractor) normalizeDiv(node *xhtml.Node, elementsToScore []*xhtml.Node) (*xhtml.Node, []*xhtml.Node) {
	// Wrap consecutive phrasing content in paragraphs.
	child := node.FirstChild
	for child != nil {
		nextSibling := child.NextSibling
		if isPhrasingContent(child) {
			var frag []*xhtml.Node
			for child != nil && isPhrasingContent(child) {
				frag = append(frag, child)
				child = child.NextSibling
			}
			if len(frag) == 0 {
				continue
			}
			nextSibling = child
			// Trim leading and trailing whitespace.
			for len(frag) > 0 && isWhitespace(frag[0]) {
				frag = frag[1:]
			}
			for len(frag) > 0 && isWhitespace(frag[len(frag)-1]) {
				frag = frag[:len(frag)-1]
			}
			if len(frag) > 0 {
				p := createElement("p")
				if op, ok := e.origPaths[node]; ok {
					e.origPaths[p] = op
				}
				for _, f := range frag {
					moveTo(p, f)
				}
				node.InsertBefore(p, nextSibling)
			}
			continue
		}
		child = nextSibling
	}

	// A DIV containing only a single P with low link density is replaced by that P.
	if hasSingleTagInsideElement(node, "p") && e.linkDensity(node) < 0.25 {
		newNode := firstElement(node)
		replaceWith(node, newNode)
		return newNode, append(elementsToScore, newNode)
	}
	// A DIV with no block-level children is retagged as P.
	if !hasChildBlockElement(node) {
		setTag(node, "p")
		return node, append(elementsToScore, node)
	}
	return node, elementsToScore
}

// restoreChildren restores all children of page from cached copies and syncs
// the original-tree path map.
func (e *Extractor) restoreChildren(page *xhtml.Node, cache *xhtml.Node) {
	for c := page.FirstChild; c != nil; {
		next := c.NextSibling
		page.RemoveChild(c)
		c = next
	}
	for c := cache.FirstChild; c != nil; c = c.NextSibling {
		page.AppendChild(cloneNodeTrack(c, e.origPaths, e.origPaths))
	}
}

// cloneChildren deep-copies all children of n into a temporary container and
// syncs the original-tree path map.
func (e *Extractor) cloneChildren(n *xhtml.Node) *xhtml.Node {
	container := createElement("div")
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		container.AppendChild(cloneNodeTrack(c, e.origPaths, e.origPaths))
	}
	return container
}

func firstOr[T any](s []T, def T) T {
	if len(s) > 0 {
		return s[0]
	}
	return def
}

func sortAttemptsDesc(a []attempt) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && a[j].textLength > a[j-1].textLength; j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}
