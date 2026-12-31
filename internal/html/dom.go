// Package html provides HTML main-content extraction (a Go port of Readability,
// ported from mozilla/readability, Apache-2.0, see NOTICE) and DOM helpers.
package html

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
)

// isElement reports whether n is an element node.
func isElement(n *xhtml.Node) bool { return n.Type == xhtml.ElementNode }

// isTextNode reports whether n is a text node.
func isTextNode(n *xhtml.Node) bool { return n.Type == xhtml.TextNode }

// tag returns the uppercase tag name of an element, matching Readability.js's
// tagName; non-element nodes return "".
func tag(n *xhtml.Node) string {
	if !isElement(n) {
		return ""
	}
	return strings.ToUpper(n.Data)
}

// nodeName returns the uppercase tag name for elements; non-elements return
// n.Data as-is, matching JS nodeName semantics.
func nodeName(n *xhtml.Node) string {
	if isElement(n) {
		return strings.ToUpper(n.Data)
	}
	return n.Data
}

// ElementChildren returns the element children of n (JS element.children).
func ElementChildren(n *xhtml.Node) []*xhtml.Node {
	var out []*xhtml.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if isElement(c) {
			out = append(out, c)
		}
	}
	return out
}

// childNodes returns all child nodes of n.
func childNodes(n *xhtml.Node) []*xhtml.Node {
	var out []*xhtml.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}
	return out
}

// descendants collects all element nodes in n's subtree in pre-order
// (including n itself if it is an element).
func descendants(n *xhtml.Node) []*xhtml.Node {
	var out []*xhtml.Node
	if isElement(n) {
		out = append(out, n)
	}
	var walk func(*xhtml.Node)
	walk = func(p *xhtml.Node) {
		for c := p.FirstChild; c != nil; c = c.NextSibling {
			if isElement(c) {
				out = append(out, c)
			}
			walk(c)
		}
	}
	walk(n)
	return out
}

// CollectByTag collects elements with the given tags (case-insensitive) in
// n's subtree in pre-order.
func CollectByTag(n *xhtml.Node, names ...string) []*xhtml.Node {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[strings.ToLower(name)] = true
	}
	var out []*xhtml.Node
	for _, el := range descendants(n) {
		if set[strings.ToLower(el.Data)] {
			out = append(out, el)
		}
	}
	return out
}

// Attr returns the value of attribute name, or "" if missing (getAttribute).
func Attr(n *xhtml.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

// hasAttr reports whether n has attribute name.
func hasAttr(n *xhtml.Node, name string) bool {
	for _, a := range n.Attr {
		if a.Key == name {
			return true
		}
	}
	return false
}

// setAttr sets attribute name on n, overwriting an existing value.
func setAttr(n *xhtml.Node, name, value string) {
	for i := range n.Attr {
		if n.Attr[i].Key == name {
			n.Attr[i].Val = value
			return
		}
	}
	n.Attr = append(n.Attr, xhtml.Attribute{Key: name, Val: value})
}

// removeAttr deletes attribute name from n.
func removeAttr(n *xhtml.Node, name string) {
	for i, a := range n.Attr {
		if a.Key == name {
			n.Attr = append(n.Attr[:i], n.Attr[i+1:]...)
			return
		}
	}
}

// classAttr returns the class attribute value.
func classAttr(n *xhtml.Node) string { return Attr(n, "class") }

// idAttr returns the id attribute value.
func idAttr(n *xhtml.Node) string { return Attr(n, "id") }

// TextContent concatenates all text in the subtree (DOM textContent).
func TextContent(n *xhtml.Node) string {
	var b strings.Builder
	var walk func(*xhtml.Node)
	walk = func(p *xhtml.Node) {
		if isTextNode(p) {
			b.WriteString(p.Data)
			return
		}
		for c := p.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

// isRegexpSpace reports whether r is in the \s class of a Go regexp
// ([\t\n\f\r ]) — the class the old normalizeSpaceRe collapsed runs of.
func isRegexpSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\f' || r == '\r'
}

// collapseSpaces replaces runs of two or more \s whitespace characters with a
// single space (equivalent to \s{2,} → " "); input without such a run is
// returned as-is without allocating (the regexp ReplaceAllString path copied
// the whole string even without a match).
func collapseSpaces(s string) string {
	needs := false
	for i := 0; i+1 < len(s); i++ {
		if isRegexpSpace(rune(s[i])) && isRegexpSpace(rune(s[i+1])) {
			needs = true
			break
		}
	}
	if !needs {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if !isRegexpSpace(rune(s[i])) {
			b.WriteByte(s[i])
			i++
			continue
		}
		j := i
		for j < len(s) && isRegexpSpace(rune(s[j])) {
			j++
		}
		if j-i >= 2 {
			b.WriteByte(' ')
		} else {
			b.WriteByte(s[i])
		}
		i = j
	}
	return b.String()
}

// innerText returns the trimmed subtree text; when normalizeSpaces is set,
// runs of whitespace are collapsed to a single space (Readability's _getInnerText).
func innerText(n *xhtml.Node, normalizeSpaces bool) string {
	text := strings.TrimSpace(TextContent(n))
	if normalizeSpaces {
		return collapseSpaces(text)
	}
	return text
}

// innerTextLen returns the byte and rune length of innerText(n, normalize)
// without building the string: TrimSpace semantics at both ends (Unicode
// whitespace), and for normalize a maximal run of \s whitespace counts once
// (\s{2,} → " ") while other Unicode whitespace stays as-is. Readability calls
// innerText repeatedly for density ratios and length thresholds on large
// subtrees, where building the string dominated allocations.
func innerTextLen(n *xhtml.Node, normalize bool) (bytesLen, runeLen int) {
	pendingBytes, pendingRunes := 0, 0
	asciiRun := false
	seenNonSpace := false
	commit := func() {
		if seenNonSpace {
			bytesLen += pendingBytes
			runeLen += pendingRunes
		}
		pendingBytes, pendingRunes, asciiRun = 0, 0, false
	}
	var walk func(*xhtml.Node)
	walk = func(p *xhtml.Node) {
		if isTextNode(p) {
			for _, r := range p.Data {
				if unicode.IsSpace(r) {
					if normalize && isRegexpSpace(r) {
						if !asciiRun {
							pendingBytes++
							pendingRunes++
							asciiRun = true
						}
					} else {
						pendingBytes += utf8.RuneLen(r)
						pendingRunes++
						asciiRun = false
					}
					continue
				}
				commit()
				seenNonSpace = true
				bytesLen += utf8.RuneLen(r)
				runeLen++
			}
			return
		}
		for c := p.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return bytesLen, runeLen
}

// createElement creates a new element node.
func createElement(tagName string) *xhtml.Node {
	return &xhtml.Node{
		Type: xhtml.ElementNode,
		Data: strings.ToLower(tagName),
	}
}

// cloneNode deep-copies a node (x/net/html does not export clone).
func cloneNode(n *xhtml.Node) *xhtml.Node {
	return cloneNodeTrack(n, nil, nil)
}

// cloneNodeTrack deep-copies a node while propagating the original DOM path
// map: src holds precomputed paths of the original tree (buildPaths), dst
// receives them for the copies. Both maps may be nil when no tracking is
// needed.
func cloneNodeTrack(n *xhtml.Node, src, dst map[*xhtml.Node]string) *xhtml.Node {
	cp := *n
	cp.Parent, cp.FirstChild, cp.LastChild, cp.PrevSibling, cp.NextSibling = nil, nil, nil, nil, nil
	cp.Attr = append([]xhtml.Attribute(nil), n.Attr...)
	if dst != nil && src != nil && n.Type == xhtml.ElementNode {
		dst[&cp] = src[n]
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		cc := cloneNodeTrack(c, src, dst)
		cc.Parent = &cp
		cc.PrevSibling = cp.LastChild
		if cp.LastChild != nil {
			cp.LastChild.NextSibling = cc
		} else {
			cp.FirstChild = cc
		}
		cp.LastChild = cc
	}
	return &cp
}

// buildPaths precomputes the DOMPath of every element in one pass: per parent,
// same-tag totals are counted once and ordinals assigned in document order, so
// a flat document with hundreds of thousands of siblings costs O(n) instead of
// the quadratic per-node ancestor scans DOMPath performs.
func buildPaths(root *xhtml.Node) map[*xhtml.Node]string {
	paths := map[*xhtml.Node]string{}
	var walk func(n *xhtml.Node, prefix string)
	walk = func(n *xhtml.Node, prefix string) {
		totals := map[string]int{}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xhtml.ElementNode {
				totals[c.Data]++
			}
		}
		seen := map[string]int{}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != xhtml.ElementNode {
				continue
			}
			seen[c.Data]++
			part := c.Data
			if totals[c.Data] > 1 {
				part += "[" + strconv.Itoa(seen[c.Data]) + "]"
			}
			p := part
			if prefix != "" {
				p = prefix + ">" + part
			}
			paths[c] = p
			walk(c, p)
		}
	}
	walk(root, "")
	return paths
}

// DOMPath builds the tag path from html to the node, with an ordinal among
// same-tag siblings (e.g. html>body>div[2]>p[1]).
func DOMPath(n *xhtml.Node) string {
	var parts []string
	for cur := n; cur != nil && cur.Type == xhtml.ElementNode; cur = cur.Parent {
		part := cur.Data
		if cur.Parent != nil && cur.Parent.Type == xhtml.ElementNode {
			ordinal := 1
			for s := cur.PrevSibling; s != nil; s = s.PrevSibling {
				if s.Type == xhtml.ElementNode && s.Data == cur.Data {
					ordinal++
				}
			}
			if ordinal > 1 || countSucceeding(cur) > 0 {
				part += "[" + strconv.Itoa(ordinal) + "]"
			}
		}
		parts = append(parts, part)
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, ">")
}

// countSucceeding counts following siblings with the same tag.
func countSucceeding(n *xhtml.Node) int {
	count := 0
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if s.Type == xhtml.ElementNode && s.Data == n.Data {
			count++
		}
	}
	return count
}

// BuildDOMPaths pre-records the original DOM path of every element node so
// later in-place pruning keeps stable locators.
func BuildDOMPaths(root *xhtml.Node) map[*xhtml.Node]string {
	return buildPaths(root)
}

// setTag changes an element's tag name in place. x/net/html tree operations
// rely only on list pointers, so updating Data suffices; no node rebuild is
// needed as in jsdom.
func setTag(n *xhtml.Node, tagName string) {
	n.Data = strings.ToLower(tagName)
}

// removeNode detaches the node from its tree.
func removeNode(n *xhtml.Node) {
	if n.Parent != nil {
		n.Parent.RemoveChild(n)
	}
}

// ancestors returns n's ancestor chain (parent to root, excluding n itself).
func ancestors(n *xhtml.Node, maxDepth int) []*xhtml.Node {
	var out []*xhtml.Node
	for p := n.Parent; p != nil && (maxDepth <= 0 || len(out) < maxDepth); p = p.Parent {
		out = append(out, p)
	}
	return out
}

// nextElement returns the next sibling element.
func nextElement(n *xhtml.Node) *xhtml.Node {
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if isElement(s) {
			return s
		}
	}
	return nil
}

// firstElement returns the first child element.
func firstElement(n *xhtml.Node) *xhtml.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if isElement(c) {
			return c
		}
	}
	return nil
}

// someChild calls fn on each child of n and reports whether any returns true.
func someChild(n *xhtml.Node, fn func(*xhtml.Node) bool) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if fn(c) {
			return true
		}
	}
	return false
}

// everyChild calls fn on each child of n and reports whether all return true.
func everyChild(n *xhtml.Node, fn func(*xhtml.Node) bool) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if !fn(c) {
			return false
		}
	}
	return true
}

// moveTo appends n as the last child of parent. x/net/html's AppendChild
// rejects attached nodes, so n must be detached before moving.
func moveTo(parent, n *xhtml.Node) {
	if n.Parent != nil {
		n.Parent.RemoveChild(n)
	}
	parent.AppendChild(n)
}

// replaceWith replaces n in place with replacement.
func replaceWith(n, replacement *xhtml.Node) {
	if replacement.Parent != nil {
		replacement.Parent.RemoveChild(replacement)
	}
	if n.Parent == nil {
		return
	}
	n.Parent.InsertBefore(replacement, n)
	n.Parent.RemoveChild(n)
}
