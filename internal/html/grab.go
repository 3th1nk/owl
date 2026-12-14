package html

import (
	"math"

	xhtml "golang.org/x/net/html"
)

// score 为节点的候选评分（对应 JS 的 node.readability.contentScore）。
type score struct {
	contentScore float64
}

// attempt 记录一轮降级尝试的产出（对应 JS 的 _attempts）。
type attempt struct {
	content    *xhtml.Node
	textLength int
}

// Extractor 在文档副本上执行正文抽取。
type Extractor struct {
	doc       *xhtml.Node
	body      *xhtml.Node
	scores    map[*xhtml.Node]*score
	dataTable map[*xhtml.Node]bool
	origPaths map[*xhtml.Node]string
	flags     int
	attempts  []attempt
}

// Extract 从解析好的 HTML 文档中抽取正文，返回正文子树的根节点
// （独立 DIV）。失败返回 nil，由调用方回退到全文档转换。
// root 应为 html.Parse 的返回值；抽取会在文档副本上进行，不影响 root。
func Extract(root *xhtml.Node) *xhtml.Node {
	content, _ := ExtractWithPaths(root)
	return content
}

// ExtractWithPaths 同 Extract，额外返回副本元素节点到原文档 DOM 路径的映射，
// 使下游在 readability 模式下也能产出与完整原树一致的溯源路径。
func ExtractWithPaths(root *xhtml.Node) (*xhtml.Node, map[*xhtml.Node]string) {
	paths := map[*xhtml.Node]string{}
	e := &Extractor{
		doc:       cloneNodeTrack(root, nil, paths),
		scores:    map[*xhtml.Node]*score{},
		dataTable: map[*xhtml.Node]bool{},
		origPaths: paths,
		flags:     flagStripUnlikelys | flagWeightClasses | flagCleanConditionally,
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
	return content, e.origPaths
}

// findByTag 在子树中找第一个指定标签的元素。
func (e *Extractor) findByTag(n *xhtml.Node, name string) *xhtml.Node {
	found := CollectByTag(n, name)
	if len(found) == 0 {
		return nil
	}
	return found[0]
}

// nodeScore 取节点评分，未初始化返回 nil。
func (e *Extractor) nodeScore(n *xhtml.Node) *score {
	return e.scores[n]
}

// initializeNode 初始化节点评分（对应 _initializeNode）。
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

// flagIsActive 判断开关位是否激活。
func (e *Extractor) flagIsActive(flag int) bool { return e.flags&flag > 0 }

// removeFlag 关闭开关位。
func (e *Extractor) removeFlag(flag int) { e.flags &^= flag }

// getNextNode 深度优先遍历的下一节点（对应 _getNextNode）。
// ignoreSelfAndKids 表示当前节点即将被移除，从其后兄弟继续。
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

// removeAndGetNext 摘除节点并返回遍历上的下一节点。
func (e *Extractor) removeAndGetNext(node *xhtml.Node) *xhtml.Node {
	next := e.getNextNode(node, true)
	removeNode(node)
	return next
}

// nextNodeSkipBlank 跳过空白文本节点，返回下一个非空白节点
// （对应 _nextNode，仅 replaceBrs 使用）。
func nextNodeSkipBlank(node *xhtml.Node) *xhtml.Node {
	for node != nil && !isElement(node) &&
		readabilityRegexps.whitespace.MatchString(TextContent(node)) {
		node = node.NextSibling
	}
	return node
}

// grabArticle 为 grabArticle 主循环：预清洗、评分、选块、兄弟合并、
// 清理，文本长度不足时按轮降级重试（对应 _grabArticle）。
func (e *Extractor) grabArticle() *xhtml.Node {
	page := e.body
	if page == nil {
		return nil
	}

	// 缓存页面内容供降级重试时恢复；恢复用深拷贝避免与被搬移节点冲突。
	pageCache := e.cloneChildren(page)
	var articleContent *xhtml.Node

	for {
		// 恢复页面到初始状态，重置每轮状态。
		e.restoreChildren(page, pageCache)
		e.scores = map[*xhtml.Node]*score{}
		stripUnlikelyCandidates := e.flagIsActive(flagStripUnlikelys)

		var elementsToScore []*xhtml.Node
		node := e.findByTag(e.doc, "html")
		if node == nil {
			node = e.doc
		}

		// 预清洗遍历。
		for node != nil {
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

			// 无块级子元素的 DIV 归一化为 P。
			if tag(node) == "DIV" {
				node, elementsToScore = e.normalizeDiv(node, elementsToScore)
			}
			node = e.getNextNode(node, false)
		}

		// 段落评分：分数分摊到各级祖先。
		var candidates []*xhtml.Node
		for _, el := range elementsToScore {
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

		// 按链接密度折算后选出头部候选。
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
			// 无候选时以 body 全部内容兜底，装入新建 DIV。
			topCandidate = createElement("div")
			for c := page.FirstChild; c != nil; {
				next := c.NextSibling
				moveTo(topCandidate, c)
				c = next
			}
			moveTo(page, topCandidate)
			e.initializeNode(topCandidate)
		} else {
			// 多个候选分数接近时，寻找共同祖先作为更好的 topCandidate。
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

			// 父链上分数更高则上移。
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

			// 独生子则继续上移，便于兄弟合并。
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

		// 兄弟合并：把相关内容的兄弟节点并入正文容器。
		articleContent = createElement("div")
		siblingScoreThreshold := math.Max(10, e.scores[topCandidate].contentScore*0.2)
		parentOfTopCandidate = topCandidate.Parent
		if parentOfTopCandidate == nil {
			parentOfTopCandidate = page
		}
		siblings := ElementChildren(parentOfTopCandidate)

		for s := 0; s < len(siblings); s++ {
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
				// 节点被移走后重新取兄弟列表，并回退下标重访。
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
				// 各轮降级都失败：取文本最长的一轮。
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

// normalizeDiv 把无块级子元素的 DIV 归一化为 P（对应 grabArticle 内的
// DIV 处理段），返回遍历应继续的节点与更新后的待评分列表。
func (e *Extractor) normalizeDiv(node *xhtml.Node, elementsToScore []*xhtml.Node) (*xhtml.Node, []*xhtml.Node) {
	// 把连续的短语内容包进段落。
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
			// 去除首尾空白。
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

	// 仅含单个 P 且链接密度低的 DIV 直接替换为该 P。
	if hasSingleTagInsideElement(node, "p") && e.linkDensity(node) < 0.25 {
		newNode := firstElement(node)
		replaceWith(node, newNode)
		return newNode, append(elementsToScore, newNode)
	}
	// 无任何块级子元素的 DIV 改标为 P。
	if !hasChildBlockElement(node) {
		setTag(node, "p")
		return node, append(elementsToScore, node)
	}
	return node, elementsToScore
}

// restoreChildren 用缓存副本恢复 page 的全部子节点，并同步原树路径映射。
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

// cloneChildren 深拷贝节点的全部子节点为一个临时容器，并同步原树路径映射。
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
