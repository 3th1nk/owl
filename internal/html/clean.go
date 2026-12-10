package html

import (
	"strings"

	xhtml "golang.org/x/net/html"
)

// ---------- 预处理（对应 _prepDocument / _removeScripts） ----------

// prepDocument 删除 style 标签、合并连续 BR、font 改为 span。
func (e *Extractor) prepDocument() {
	e.removeNodes(CollectByTag(e.doc, "style"))
	if e.body != nil {
		e.replaceBrs(e.body)
	}
	for _, font := range CollectByTag(e.doc, "font") {
		setTag(font, "span")
	}
}

// removeScripts 删除 script 与 noscript。
func (e *Extractor) removeScripts() {
	e.removeNodes(CollectByTag(e.doc, "script", "noscript"))
}

// replaceBrs 把两个以上连续 BR 替换为 P（对应 _replaceBrs）。
func (e *Extractor) replaceBrs(elem *xhtml.Node) {
	for _, br := range CollectByTag(elem, "br") {
		next := nextNodeSkipBlank(br.NextSibling)
		replaced := false

		// 遇到 BR 链：留下首个，删掉其余。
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

// removeNodes 删除满足过滤条件的节点集合（对应 _removeNodes）。
func (e *Extractor) removeNodes(nodes []*xhtml.Node, filterFn ...func(*xhtml.Node) bool) {
	for i := len(nodes) - 1; i >= 0; i-- {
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

// ---------- 洗后处理（对应 _prepArticle 及其辅助） ----------

// prepArticle 对正文容器做呈现清理（对应 _prepArticle）。
func (e *Extractor) prepArticle(articleContent *xhtml.Node) {
	e.cleanStyles(articleContent)
	e.markDataTables(articleContent)

	e.cleanConditionally(articleContent, "form")
	e.cleanConditionally(articleContent, "fieldset")
	e.clean(articleContent, "object")
	e.clean(articleContent, "embed")
	e.clean(articleContent, "footer")
	e.clean(articleContent, "link")
	e.clean(articleContent, "aside")

	// 清理正文顶层含 share 字样的低价值节点。
	for _, topCandidate := range ElementChildren(articleContent) {
		e.cleanMatchedNodes(topCandidate, func(n *xhtml.Node) bool {
			matchString := classAttr(n) + " " + idAttr(n)
			return readabilityRegexps.shareElements.MatchString(matchString) &&
				len(TextContent(n)) < charThreshold
		})
	}

	e.clean(articleContent, "iframe")
	e.clean(articleContent, "input")
	e.clean(articleContent, "textarea")
	e.clean(articleContent, "select")
	e.clean(articleContent, "button")
	e.cleanHeaders(articleContent)

	// 最后处理表格、列表与 DIV，前面的清理会影响判定。
	e.cleanConditionally(articleContent, "table")
	e.cleanConditionally(articleContent, "ul")
	e.cleanConditionally(articleContent, "div")

	// H1 只保留给单独显示的标题，正文内改标为 H2。
	for _, h1 := range CollectByTag(articleContent, "h1") {
		setTag(h1, "h2")
	}

	// 删除空段落。
	e.removeNodes(CollectByTag(articleContent, "p"), func(p *xhtml.Node) bool {
		count := len(CollectByTag(p, "img", "embed", "object", "iframe"))
		return count == 0 && innerText(p, false) == ""
	})

	// 删除紧邻段落的 BR。
	for _, br := range CollectByTag(articleContent, "br") {
		next := nextNodeSkipBlank(br.NextSibling)
		if next != nil && tag(next) == "P" {
			removeNode(br)
		}
	}

	// 单格表格降级为 DIV 或 P。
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

// clean 删除指定标签的全部元素，视频类 embed 例外（对应 _clean）。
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

// cleanMatchedNodes 删除匹配过滤条件的节点（对应 _cleanMatchedNodes）。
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

// cleanHeaders 删除 class/id 权重为负的 H1、H2。
func (e *Extractor) cleanHeaders(n *xhtml.Node) {
	e.removeNodes(CollectByTag(n, "h1", "h2"), func(node *xhtml.Node) bool {
		return e.classWeight(node) < 0
	})
}

// cleanConditionally 按内容特征删除可疑元素（对应 _cleanConditionally）。
func (e *Extractor) cleanConditionally(n *xhtml.Node, tagName string) {
	if !e.flagIsActive(flagCleanConditionally) {
		return
	}

	e.removeNodes(CollectByTag(n, tagName), func(node *xhtml.Node) bool {
		isList := tagName == "ul" || tagName == "ol"
		if !isList {
			listLength := 0
			for _, list := range CollectByTag(node, "ul", "ol") {
				listLength += len(innerText(list, false))
			}
			total := len(innerText(node, false))
			isList = total > 0 && float64(listLength)/float64(total) > 0.9
		}

		if tagName == "table" && e.dataTable[node] {
			return false
		}
		// 数据表内部与 code 内部不动。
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

		// 逗号少时逐项可疑判定。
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

		// 纯图片列表保留。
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

// cleanStyles 删除呈现属性（对应 _cleanStyles）。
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
		e.cleanStyles(cur)
	}
}

// cleanClasses 只保留白名单 class（对应 _cleanClasses；owl 无外部白名单）。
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
		e.cleanClasses(cur)
	}
}

// simplifyNestedElements 简化嵌套的 DIV/SECTION（对应 _simplifyNestedElements）。
func (e *Extractor) simplifyNestedElements(articleContent *xhtml.Node) {
	node := articleContent
	for node != nil {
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

// ---------- 判定与度量 ----------

// isProbablyVisible 判断节点是否可见（对应 _isProbablyVisible）。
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

// hasAncestorTag 判断是否存在指定标签的祖先（对应 _hasAncestorTag）。
// maxDepth 为 0 时用默认 3；-1 表示不限深度。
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

// hasChildBlockElement 判断是否含有块级子元素（对应 _hasChildBlockElement）。
func hasChildBlockElement(element *xhtml.Node) bool {
	return someChild(element, func(node *xhtml.Node) bool {
		return divToPElems[tag(node)] || hasChildBlockElement(node)
	})
}

// isPhrasingContent 判断短语内容（对应 _isPhrasingContent）。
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

// isWhitespace 判断空白文本节点或 BR（对应 _isWhitespace）。
func isWhitespace(node *xhtml.Node) bool {
	return (isTextNode(node) && strings.TrimSpace(node.Data) == "") ||
		(isElement(node) && tag(node) == "BR")
}

// hasSingleTagInsideElement 判断是否仅含指定标签的唯一元素子节点
// （对应 _hasSingleTagInsideElement）。
func hasSingleTagInsideElement(element *xhtml.Node, tagName string) bool {
	children := ElementChildren(element)
	if len(children) != 1 || tag(children[0]) != strings.ToUpper(tagName) {
		return false
	}
	return !someChild(element, func(node *xhtml.Node) bool {
		return isTextNode(node) && readabilityRegexps.hasContent.MatchString(node.Data)
	})
}

// isElementWithoutContent 判断无内容元素（对应 _isElementWithoutContent）。
func isElementWithoutContent(node *xhtml.Node) bool {
	if !isElement(node) {
		return false
	}
	if strings.TrimSpace(TextContent(node)) != "" {
		return false
	}
	children := len(ElementChildren(node))
	if children == 0 {
		return true
	}
	return children == len(CollectByTag(node, "br"))+len(CollectByTag(node, "hr"))
}

// classWeight 按 class/id 正则打权重分（对应 _getClassWeight）。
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

// linkDensity 返回链接文本占比（对应 _getLinkDensity）。
func (e *Extractor) linkDensity(element *xhtml.Node) float64 {
	textLength := len([]rune(innerText(element, true)))
	if textLength == 0 {
		return 0
	}
	linkLength := 0.0
	for _, linkNode := range CollectByTag(element, "a") {
		coefficient := 1.0
		if href := Attr(linkNode, "href"); href != "" && readabilityRegexps.hashUrl.MatchString(href) {
			coefficient = 0.3
		}
		linkLength += float64(len([]rune(innerText(linkNode, true)))) * coefficient
	}
	return linkLength / float64(textLength)
}

// textDensity 指定标签的文本占比（对应 _getTextDensity）。
func (e *Extractor) textDensity(n *xhtml.Node, tags ...string) float64 {
	textLength := len([]rune(innerText(n, true)))
	if textLength == 0 {
		return 0
	}
	childrenLength := 0
	for _, child := range CollectByTag(n, tags...) {
		childrenLength += len([]rune(innerText(child, true)))
	}
	return float64(childrenLength) / float64(textLength)
}

// commaCount 统计逗号数（对应 _getCharCount）。
func commaCount(n *xhtml.Node) int {
	return len(readabilityRegexps.commas.Split(innerText(n, true), -1)) - 1
}

// markDataTables 标记数据表（对应 _markDataTables）。
func (e *Extractor) markDataTables(root *xhtml.Node) {
	for _, table := range CollectByTag(root, "table") {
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
		// 含数据表特征后代视为数据表。
		if len(CollectByTag(table, "col", "colgroup", "tfoot", "thead", "th")) > 0 {
			e.dataTable[table] = true
			continue
		}
		// 嵌套表格视为布局表。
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

// rowAndColumnCount 统计表格行列（对应 _getRowAndColumnCount）。
func rowAndColumnCount(table *xhtml.Node) (rows, columns int) {
	for _, tr := range CollectByTag(table, "tr") {
		if v := parseIntAttr(tr, "rowspan"); v > 0 {
			rows += v
		} else {
			rows++
		}
		columnsInRow := 0
		// td 直属行内统计（JS 的 getElementsByTagName("td") 含嵌套表，保持一致）。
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

// parseIntAttr 解析整型属性，失败返回 0。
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

// postProcessContent 抽取后的收尾（对应 _postProcessContent，不含相对 URI 处理）。
func (e *Extractor) postProcessContent(articleContent *xhtml.Node) {
	e.simplifyNestedElements(articleContent)
	e.cleanClasses(articleContent)
}
