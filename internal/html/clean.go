package html

import (
	"strings"

	xhtml "golang.org/x/net/html"
)

// Preprocessing (cf. _prepDocument / _removeScripts)

// prepDocument removes style tags, merges consecutive BRs, and turns font into span.
func (e *Extractor) prepDocument() {
	e.removeNodes(CollectByTag(e.doc, "style"))
	if e.body != nil {
		e.replaceBrs(e.body)
	}
	for _, font := range CollectByTag(e.doc, "font") {
		setTag(font, "span")
	}
}

// removeScripts removes script and noscript.
func (e *Extractor) removeScripts() {
	e.removeNodes(CollectByTag(e.doc, "script", "noscript"))
}

// replaceBrs replaces two or more consecutive BRs with P (cf. _replaceBrs).
func (e *Extractor) replaceBrs(elem *xhtml.Node) {
	for _, br := range CollectByTag(elem, "br") {
		next := nextNodeSkipBlank(br.NextSibling)
		replaced := false

		// On a BR chain: keep the first, delete the rest.
		for next != nil && tag(next) == "BR" {
			replaced = true
			brSibling := next.NextSibling
			removeNode(next)
			next = nextNodeSkipBlank(brSibling)
		}

		if !replaced {
			continue
		}
		p := createElement("p")
		br.Parent.InsertBefore(p, br)
		br.Parent.RemoveChild(br)

		next = p.NextSibling
		for next != nil {
			if tag(next) == "BR" {
				nextElem := nextNodeSkipBlank(next.NextSibling)
				if nextElem != nil && tag(nextElem) == "BR" {
					break
				}
			}
			if !isPhrasingContent(next) {
				break
			}
			sibling := next.NextSibling
			moveTo(p, next)
			next = sibling
		}
		for p.LastChild != nil && isWhitespace(p.LastChild) {
			p.RemoveChild(p.LastChild)
		}
		if p.Parent != nil && tag(p.Parent) == "P" {
			setTag(p.Parent, "div")
		}
	}
}

// removeNodes removes nodes matching the filter (cf. _removeNodes).
func (e *Extractor) removeNodes(nodes []*xhtml.Node, filterFn ...func(*xhtml.Node) bool) {
	for i := len(nodes) - 1; i >= 0; i-- {
		if err := e.poll(); err != nil {
			return
		}
		node := nodes[i]
		if node.Parent == nil {
			continue
		}
		shouldRemove := true
		if len(filterFn) > 0 && filterFn[0] != nil {
			shouldRemove = filterFn[0](node)
		}
		if shouldRemove {
			node.Parent.RemoveChild(node)
		}
	}
}

// Post-cleanup processing (cf. _prepArticle and helpers)

// prepArticle cleans presentation from the article container (cf. _prepArticle).
func (e *Extractor) prepArticle(articleContent *xhtml.Node) {
	e.cleanStyles(articleContent)
	e.markDataTables(articleContent)
	if e.abort() {
		return
	}

	e.cleanConditionally(articleContent, "form")
	e.cleanConditionally(articleContent, "fieldset")
	e.clean(articleContent, "object")
	e.clean(articleContent, "embed")
	e.clean(articleContent, "footer")
	e.clean(articleContent, "link")
	e.clean(articleContent, "aside")

	if e.abort() {
		return
	}

	// Clean low-value top-level article nodes whose class/id contains "share".
	for _, topCandidate := range ElementChildren(articleContent) {
		if err := e.poll(); err != nil {
			return
		}
		e.cleanMatchedNodes(topCandidate, func(n *xhtml.Node) bool {
			matchString := classAttr(n) + " " + idAttr(n)
			return readabilityRegexps.shareElements.MatchString(matchString) &&
				len(TextContent(n)) < charThreshold
		})
	}

	if e.abort() {
		return
	}
	e.clean(articleContent, "iframe")
	e.clean(articleContent, "input")
	e.clean(articleContent, "textarea")
	e.clean(articleContent, "select")
	e.clean(articleContent, "button")
	e.cleanHeaders(articleContent)

	if e.abort() {
		return
	}

	// Handle tables, lists, and DIVs last; earlier cleanup affects the decisions.
	e.cleanConditionally(articleContent, "table")
	e.cleanConditionally(articleContent, "ul")
	e.cleanConditionally(articleContent, "div")

	// H1 is reserved for standalone titles; rename in-body H1 to H2.
	for _, h1 := range CollectByTag(articleContent, "h1") {
		setTag(h1, "h2")
	}

	// Remove empty paragraphs.
	e.removeNodes(CollectByTag(articleContent, "p"), func(p *xhtml.Node) bool {
		count := len(CollectByTag(p, "img", "embed", "object", "iframe"))
		if count != 0 {
			return false
		}
		b, _ := innerTextLen(p, false)
		return b == 0
	})

	// Remove BRs adjacent to paragraphs.
	for _, br := range CollectByTag(articleContent, "br") {
		next := nextNodeSkipBlank(br.NextSibling)
		if next != nil && tag(next) == "P" {
			removeNode(br)
		}
	}

	// Single-cell tables degrade to DIV or P.
	for _, table := range CollectByTag(articleContent, "table") {
		tbody := table
		if hasSingleTagInsideElement(table, "tbody") {
			tbody = firstElement(table)
		}
		if !hasSingleTagInsideElement(tbody, "tr") {
			continue
		}
		row := firstElement(tbody)
		if !hasSingleTagInsideElement(row, "td") {
			continue
		}
		cell := firstElement(row)
		if everyChild(cell, isPhrasingContent) {
			setTag(cell, "p")
		} else {
			setTag(cell, "div")
		}
		moveTo(table.Parent, cell)
		table.Parent.RemoveChild(table)
	}
}

// clean removes all elements with the given tag, except video embeds (cf. _clean).
func (e *Extractor) clean(n *xhtml.Node, tagName string) {
	isEmbed := tagName == "object" || tagName == "embed" || tagName == "iframe"
	e.removeNodes(CollectByTag(n, tagName), func(element *xhtml.Node) bool {
		if isEmbed {
			for _, a := range element.Attr {
				if readabilityRegexps.videos.MatchString(a.Val) {
					return false
				}
			}
			if tag(element) == "OBJECT" && readabilityRegexps.videos.MatchString(TextContent(element)) {
				return false
			}
		}
		return true
	})
}

// cleanMatchedNodes removes nodes matching the filter (cf. _cleanMatchedNodes).
func (e *Extractor) cleanMatchedNodes(n *xhtml.Node, filter func(*xhtml.Node) bool) {
	endMarker := e.getNextNode(n, true)
	next := e.getNextNode(n, false)
	for next != nil && next != endMarker {
		if filter(next) {
			next = e.removeAndGetNext(next)
		} else {
			next = e.getNextNode(next, false)
		}
	}
}

// cleanHeaders removes H1/H2 elements with negative class/id weight.
func (e *Extractor) cleanHeaders(n *xhtml.Node) {
	e.removeNodes(CollectByTag(n, "h1", "h2"), func(node *xhtml.Node) bool {
		return e.classWeight(node) < 0
	})
}

// cleanConditionally removes suspicious elements by content features (cf. _cleanConditionally).
func (e *Extractor) cleanConditionally(n *xhtml.Node, tagName string) {
	if !e.flagIsActive(flagCleanConditionally) {
		return
	}

	e.removeNodes(CollectByTag(n, tagName), func(node *xhtml.Node) bool {
		isList := tagName == "ul" || tagName == "ol"
		if !isList {
			listLength := 0
			for _, list := range CollectByTag(node, "ul", "ol") {
				b, _ := innerTextLen(list, false)
				listLength += b
			}
			total, _ := innerTextLen(node, false)
			isList = total > 0 && float64(listLength)/float64(total) > 0.9
		}

		if tagName == "table" && e.dataTable[node] {
			return false
		}
		// Leave data tables and code content untouched.
		if hasAncestorTag(node, "table", -1, func(t *xhtml.Node) bool { return e.dataTable[t] }) {
			return false
		}
		if hasAncestorTag(node, "code", 0, nil) {
			return false
		}
		for _, tbl := range CollectByTag(node, "table") {
			if e.dataTable[tbl] {
				return false
			}
		}

		weight := e.classWeight(node)
		if weight+0 < 0 {
			return true
		}

		if commaCount(node) >= 10 {
			return false
		}

		// With few commas, judge suspicion item by item.
		pCount := len(CollectByTag(node, "p"))
		imgCount := len(CollectByTag(node, "img"))
		liCount := len(CollectByTag(node, "li")) - 100
		inputCount := len(CollectByTag(node, "input"))
		headingDensity := e.textDensity(node, "h1", "h2", "h3", "h4", "h5", "h6")

		embedCount := 0
		for _, embed := range CollectByTag(node, "object", "embed", "iframe") {
			for _, a := range embed.Attr {
				if readabilityRegexps.videos.MatchString(a.Val) {
					return false
				}
			}
			if tag(embed) == "OBJECT" && readabilityRegexps.videos.MatchString(TextContent(embed)) {
				return false
			}
			embedCount++
		}

		innerTextAll := innerText(node, false)
		if readabilityRegexps.adWords.MatchString(innerTextAll) ||
			readabilityRegexps.loadingWords.MatchString(innerTextAll) {
			return true
		}

		contentLength := len(innerTextAll)
		linkDensity := e.linkDensity(node)
		textishTags := append([]string{"span", "li", "td"},
			"blockquote", "dl", "div", "img", "ol", "p", "pre", "table", "ul")
		textDensity := e.textDensity(node, textishTags...)
		isFigureChild := hasAncestorTag(node, "figure", 0, nil)

		shouldRemove := func() bool {
			if !isFigureChild && imgCount > 1 && float64(pCount)/float64(imgCount) < 0.5 {
				return true
			}
			if !isList && liCount > pCount {
				return true
			}
			if inputCount > pCount/3 {
				return true
			}
			if !isList && !isFigureChild && headingDensity < 0.9 && contentLength < 25 &&
				(imgCount == 0 || imgCount > 2) && linkDensity > 0 {
				return true
			}
			if !isList && weight < 25 && linkDensity > 0.2 {
				return true
			}
			if weight >= 25 && linkDensity > 0.5 {
				return true
			}
			if (embedCount == 1 && contentLength < 75) || embedCount > 1 {
				return true
			}
			if imgCount == 0 && textDensity == 0 {
				return true
			}
			return false
		}

		haveToRemove := shouldRemove()

		// Keep image-only lists.
		if isList && haveToRemove {
			for _, child := range ElementChildren(node) {
				if len(ElementChildren(child)) > 1 {
					return haveToRemove
				}
			}
			if imgCount == len(CollectByTag(node, "li")) {
				return false
			}
		}
		return haveToRemove
	})
}

// cleanStyles removes presentational attributes (cf. _cleanStyles).
func (e *Extractor) cleanStyles(n *xhtml.Node) {
	if n == nil || strings.EqualFold(tag(n), "svg") {
		return
	}
	for _, name := range presentationalAttributes {
		removeAttr(n, name)
	}
	if deprecatedSizeAttributeElems[tag(n)] {
		removeAttr(n, "width")
		removeAttr(n, "height")
	}
	for cur := firstElement(n); cur != nil; cur = nextElement(cur) {
		if err := e.poll(); err != nil {
			return
		}
		e.cleanStyles(cur)
	}
}

// cleanClasses keeps only allowlisted classes (cf. _cleanClasses; owl has no external allowlist).
func (e *Extractor) cleanClasses(n *xhtml.Node) {
	var kept []string
	for _, cls := range strings.Fields(classAttr(n)) {
		if cls == "page" {
			kept = append(kept, cls)
		}
	}
	if len(kept) > 0 {
		setAttr(n, "class", strings.Join(kept, " "))
	} else {
		removeAttr(n, "class")
	}
	for cur := firstElement(n); cur != nil; cur = nextElement(cur) {
		if err := e.poll(); err != nil {
			return
		}
		e.cleanClasses(cur)
	}
}

// simplifyNestedElements simplifies nested DIV/SECTION elements (cf. _simplifyNestedElements).
func (e *Extractor) simplifyNestedElements(articleContent *xhtml.Node) {
	node := articleContent
	for node != nil {
		if err := e.poll(); err != nil {
			return
		}
		if node.Parent != nil && (tag(node) == "DIV" || tag(node) == "SECTION") {
			if isElementWithoutContent(node) {
				node = e.removeAndGetNext(node)
				continue
			} else if hasSingleTagInsideElement(node, "div") || hasSingleTagInsideElement(node, "section") {
				child := firstElement(node)
				child.Attr = append(child.Attr, node.Attr...)
				replaceWith(node, child)
				node = child
				continue
			}
		}
		node = e.getNextNode(node, false)
	}
}

// Checks and metrics

// isProbablyVisible reports whether a node is visible (cf. _isProbablyVisible).
func isProbablyVisible(n *xhtml.Node) bool {
	style := strings.ToLower(Attr(n, "style"))
	if displayNoneRe.MatchString(style) || visibilityHiddenRe.MatchString(style) {
		return false
	}
	if hasAttr(n, "hidden") {
		return false
	}
	if Attr(n, "aria-hidden") == "true" && !strings.Contains(classAttr(n), "fallback-image") {
		return false
	}
	return true
}

// hasAncestorTag reports whether an ancestor with the given tag exists (cf.
// _hasAncestorTag). maxDepth 0 uses default 3; -1 means unlimited depth.
func hasAncestorTag(node *xhtml.Node, tagName string, maxDepth int, filter func(*xhtml.Node) bool) bool {
	if maxDepth == 0 {
		maxDepth = 3
	}
	tagName = strings.ToUpper(tagName)
	depth := 0
	for node.Parent != nil {
		if maxDepth > 0 && depth > maxDepth {
			return false
		}
		if tag(node.Parent) == tagName && (filter == nil || filter(node.Parent)) {
			return true
		}
		node = node.Parent
		depth++
	}
	return false
}

// hasChildBlockElement reports whether there is a block-level child element (cf. _hasChildBlockElement).
func hasChildBlockElement(element *xhtml.Node) bool {
	return someChild(element, func(node *xhtml.Node) bool {
		return divToPElems[tag(node)] || hasChildBlockElement(node)
	})
}

// isPhrasingContent reports phrasing content (cf. _isPhrasingContent).
func isPhrasingContent(node *xhtml.Node) bool {
	switch {
	case isTextNode(node):
		return true
	case phrasingElems[tag(node)]:
		return true
	case tag(node) == "A" || tag(node) == "DEL" || tag(node) == "INS":
		return everyChild(node, isPhrasingContent)
	}
	return false
}

// isWhitespace reports a whitespace text node or BR (cf. _isWhitespace).
func isWhitespace(node *xhtml.Node) bool {
	return (isTextNode(node) && strings.TrimSpace(node.Data) == "") ||
		(isElement(node) && tag(node) == "BR")
}

// hasSingleTagInsideElement reports whether the only element child has the
// given tag (cf. _hasSingleTagInsideElement).
func hasSingleTagInsideElement(element *xhtml.Node, tagName string) bool {
	children := ElementChildren(element)
	if len(children) != 1 || tag(children[0]) != strings.ToUpper(tagName) {
		return false
	}
	return !someChild(element, func(node *xhtml.Node) bool {
		return isTextNode(node) && readabilityRegexps.hasContent.MatchString(node.Data)
	})
}

// isElementWithoutContent reports an element without content (cf. _isElementWithoutContent).
func isElementWithoutContent(node *xhtml.Node) bool {
	if !isElement(node) {
		return false
	}
	if b, _ := innerTextLen(node, false); b != 0 {
		return false
	}
	children := len(ElementChildren(node))
	if children == 0 {
		return true
	}
	return children == len(CollectByTag(node, "br"))+len(CollectByTag(node, "hr"))
}

// classWeight scores class/id against weight regexps (cf. _getClassWeight).
func (e *Extractor) classWeight(n *xhtml.Node) int {
	if !e.flagIsActive(flagWeightClasses) {
		return 0
	}
	weight := 0
	if className := classAttr(n); className != "" {
		if readabilityRegexps.negative.MatchString(className) {
			weight -= 25
		}
		if readabilityRegexps.positive.MatchString(className) {
			weight += 25
		}
	}
	if id := idAttr(n); id != "" {
		if readabilityRegexps.negative.MatchString(id) {
			weight -= 25
		}
		if readabilityRegexps.positive.MatchString(id) {
			weight += 25
		}
	}
	return weight
}

// linkDensity returns the link-text ratio (cf. _getLinkDensity).
func (e *Extractor) linkDensity(element *xhtml.Node) float64 {
	_, textLength := innerTextLen(element, true)
	if textLength == 0 {
		return 0
	}
	linkLength := 0.0
	for _, linkNode := range CollectByTag(element, "a") {
		coefficient := 1.0
		if href := Attr(linkNode, "href"); href != "" && readabilityRegexps.hashUrl.MatchString(href) {
			coefficient = 0.3
		}
		_, linkRunes := innerTextLen(linkNode, true)
		linkLength += float64(linkRunes) * coefficient
	}
	return linkLength / float64(textLength)
}

// textDensity returns the text ratio of the specified tags (cf. _getTextDensity).
func (e *Extractor) textDensity(n *xhtml.Node, tags ...string) float64 {
	_, textLength := innerTextLen(n, true)
	if textLength == 0 {
		return 0
	}
	childrenLength := 0
	for _, child := range CollectByTag(n, tags...) {
		_, childRunes := innerTextLen(child, true)
		childrenLength += childRunes
	}
	return float64(childrenLength) / float64(textLength)
}

// commaCount counts commas (cf. _getCharCount). The commas regexp is a set
// of single-rune alternatives, so counting the runes in the subtree text
// equals len(commas.Split(normalized, -1)) - 1 without allocating (whitespace
// trimming/normalization leaves commas untouched).
func commaCount(n *xhtml.Node) int {
	count := 0
	var walk func(*xhtml.Node)
	walk = func(p *xhtml.Node) {
		if isTextNode(p) {
			for _, r := range p.Data {
				switch r {
				case '\u002C', '\u060C', '\uFE50', '\uFE10', '\uFE11', '\u2E41', '\u2E34', '\u2E32', '\uFF0C':
					count++
				}
			}
			return
		}
		for c := p.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return count
}

// markDataTables marks data tables (cf. _markDataTables).
func (e *Extractor) markDataTables(root *xhtml.Node) {
	for _, table := range CollectByTag(root, "table") {
		if err := e.poll(); err != nil {
			return
		}
		switch {
		case Attr(table, "role") == "presentation":
			e.dataTable[table] = false
			continue
		case Attr(table, "datatable") == "0":
			e.dataTable[table] = false
			continue
		case Attr(table, "summary") != "":
			e.dataTable[table] = true
			continue
		}
		if caption := e.findByTag(table, "caption"); caption != nil && caption.FirstChild != nil {
			e.dataTable[table] = true
			continue
		}
		// Descendants with data-table markers indicate a data table.
		if len(CollectByTag(table, "col", "colgroup", "tfoot", "thead", "th")) > 0 {
			e.dataTable[table] = true
			continue
		}
		// Nested tables are treated as layout tables.
		if len(CollectByTag(table, "table")) > 0 {
			e.dataTable[table] = false
			continue
		}

		rows, columns := rowAndColumnCount(table)
		if columns == 1 || rows == 1 {
			e.dataTable[table] = false
			continue
		}
		if rows >= 10 || columns > 4 {
			e.dataTable[table] = true
			continue
		}
		e.dataTable[table] = rows*columns > 10
	}
}

// rowAndColumnCount counts table rows and columns (cf. _getRowAndColumnCount).
func rowAndColumnCount(table *xhtml.Node) (rows, columns int) {
	for _, tr := range CollectByTag(table, "tr") {
		if v := parseIntAttr(tr, "rowspan"); v > 0 {
			rows += v
		} else {
			rows++
		}
		columnsInRow := 0
		// Count td elements per row (JS getElementsByTagName("td") includes nested tables; kept consistent).
		for _, td := range CollectByTag(tr, "td") {
			if v := parseIntAttr(td, "colspan"); v > 0 {
				columnsInRow += v
			} else {
				columnsInRow++
			}
		}
		if columnsInRow > columns {
			columns = columnsInRow
		}
	}
	return rows, columns
}

// parseIntAttr parses an integer attribute; returns 0 on failure.
func parseIntAttr(n *xhtml.Node, name string) int {
	v := Attr(n, name)
	if v == "" {
		return 0
	}
	out := 0
	for _, r := range v {
		if r < '0' || r > '9' {
			return 0
		}
		out = out*10 + int(r-'0')
	}
	return out
}

// postProcessContent finishes extraction (cf. _postProcessContent; omits relative URI handling).
func (e *Extractor) postProcessContent(articleContent *xhtml.Node) {
	e.simplifyNestedElements(articleContent)
	e.cleanClasses(articleContent)
}
