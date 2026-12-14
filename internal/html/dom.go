// Package html 提供 HTML 文档的正文抽取（Readability 算法的 Go 移植，
// 移植自 mozilla/readability，Apache-2.0，见 NOTICE）与 DOM 辅助工具。
package html

import (
	"regexp"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"
)

// 元素类型快捷判断。
func isElement(n *xhtml.Node) bool { return n.Type == xhtml.ElementNode }

// isTextNode 判断文本节点。
func isTextNode(n *xhtml.Node) bool { return n.Type == xhtml.TextNode }

// tag 返回元素的大写标签名，与 Readability.js 的 tagName 一致；
// 非元素节点返回空串。
func tag(n *xhtml.Node) string {
	if !isElement(n) {
		return ""
	}
	return strings.ToUpper(n.Data)
}

// nodeName 返回元素的大写标签名（非元素按 JS 的 nodeName 语义返回小写原样）。
func nodeName(n *xhtml.Node) string {
	if isElement(n) {
		return strings.ToUpper(n.Data)
	}
	return n.Data
}

// elementChildren 返回 n 的元素子节点（对应 JS 的 element.children）。
func ElementChildren(n *xhtml.Node) []*xhtml.Node {
	var out []*xhtml.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if isElement(c) {
			out = append(out, c)
		}
	}
	return out
}

// childNodes 返回 n 的全部子节点。
func childNodes(n *xhtml.Node) []*xhtml.Node {
	var out []*xhtml.Node
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}
	return out
}

// descendants 先序收集 n 子树内的全部元素节点（含 n 自身若为元素）。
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

// collectByTag 先序收集 n 子树内指定标签（大小写不敏感）的元素。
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

// attr 取元素属性值，缺失返回空串（对应 getAttribute）。
func Attr(n *xhtml.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

// hasAttr 判断元素是否存在属性。
func hasAttr(n *xhtml.Node, name string) bool {
	for _, a := range n.Attr {
		if a.Key == name {
			return true
		}
	}
	return false
}

// setAttr 设置元素属性（存在则覆盖）。
func setAttr(n *xhtml.Node, name, value string) {
	for i := range n.Attr {
		if n.Attr[i].Key == name {
			n.Attr[i].Val = value
			return
		}
	}
	n.Attr = append(n.Attr, xhtml.Attribute{Key: name, Val: value})
}

// removeAttr 删除元素属性。
func removeAttr(n *xhtml.Node, name string) {
	for i, a := range n.Attr {
		if a.Key == name {
			n.Attr = append(n.Attr[:i], n.Attr[i+1:]...)
			return
		}
	}
}

// classAttr 返回 class 属性值。
func classAttr(n *xhtml.Node) string { return Attr(n, "class") }

// idAttr 返回 id 属性值。
func idAttr(n *xhtml.Node) string { return Attr(n, "id") }

// textContent 拼接子树内全部文本（对应 DOM 的 textContent）。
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

var normalizeSpaceRe = regexp.MustCompile(`\s{2,}`)

// innerText 返回子树文本并去除首尾空白；normalizeSpaces 时把连续空白
// 压缩为单空格（对应 Readability 的 _getInnerText）。
func innerText(n *xhtml.Node, normalizeSpaces bool) string {
	text := strings.TrimSpace(TextContent(n))
	if normalizeSpaces {
		return normalizeSpaceRe.ReplaceAllString(text, " ")
	}
	return text
}

// createElement 新建元素节点。
func createElement(tagName string) *xhtml.Node {
	return &xhtml.Node{
		Type: xhtml.ElementNode,
		Data: strings.ToLower(tagName),
	}
}

// cloneNode 深拷贝节点（x/net/html 的 clone 未导出）。
func cloneNode(n *xhtml.Node) *xhtml.Node {
	return cloneNodeTrack(n, nil, nil)
}

// cloneNodeTrack 深拷贝节点并同步传递原文档 DOM 路径映射：
// - dst != nil && src == nil：以 n 所在树为原树，对每个元素计算 DOMPath(n) 写入 dst[cp]；
// - dst != nil && src != nil：把 src[n] 拷贝到 dst[cp]（降级重试的二次拷贝）。
func cloneNodeTrack(n *xhtml.Node, src, dst map[*xhtml.Node]string) *xhtml.Node {
	cp := *n
	cp.Parent, cp.FirstChild, cp.LastChild, cp.PrevSibling, cp.NextSibling = nil, nil, nil, nil, nil
	cp.Attr = append([]xhtml.Attribute(nil), n.Attr...)
	if dst != nil && n.Type == xhtml.ElementNode {
		if src != nil {
			if p, ok := src[n]; ok {
				dst[&cp] = p
			}
		} else {
			dst[&cp] = DOMPath(n)
		}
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

// DOMPath 构造从 html 到节点的标签路径，带同类兄弟序号（如 html>body>div[2]>p[1]）。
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

// countSucceeding 统计节点之后同标签兄弟数。
func countSucceeding(n *xhtml.Node) int {
	count := 0
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if s.Type == xhtml.ElementNode && s.Data == n.Data {
			count++
		}
	}
	return count
}

// BuildDOMPaths 预先记录树中全部元素节点的原树 DOM 路径，供后续就地剪枝时保留稳定定位。
func BuildDOMPaths(root *xhtml.Node) map[*xhtml.Node]string {
	paths := map[*xhtml.Node]string{}
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			paths[n] = DOMPath(n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return paths
}

// setTag 原地改变元素标签名。x/net/html 的树操作只依赖链表指针，
// 直接改 Data 即可，无需像 jsdom 那样重建节点。
func setTag(n *xhtml.Node, tagName string) {
	n.Data = strings.ToLower(tagName)
}

// removeNode 把节点从树上摘除。
func removeNode(n *xhtml.Node) {
	if n.Parent != nil {
		n.Parent.RemoveChild(n)
	}
}

// ancestors 返回 n 的祖先链（从父到根，不含 n 自身）。
func ancestors(n *xhtml.Node, maxDepth int) []*xhtml.Node {
	var out []*xhtml.Node
	for p := n.Parent; p != nil && (maxDepth <= 0 || len(out) < maxDepth); p = p.Parent {
		out = append(out, p)
	}
	return out
}

// nextElement 返回后继元素兄弟。
func nextElement(n *xhtml.Node) *xhtml.Node {
	for s := n.NextSibling; s != nil; s = s.NextSibling {
		if isElement(s) {
			return s
		}
	}
	return nil
}

// firstElement 返回首个元素子节点。
func firstElement(n *xhtml.Node) *xhtml.Node {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if isElement(c) {
			return c
		}
	}
	return nil
}

// someChild 对 n 的子节点逐个调用 fn，任一为真返回真。
func someChild(n *xhtml.Node, fn func(*xhtml.Node) bool) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if fn(c) {
			return true
		}
	}
	return false
}

// everyChild 对 n 的子节点逐个调用 fn，全部为真返回真。
func everyChild(n *xhtml.Node, fn func(*xhtml.Node) bool) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if !fn(c) {
			return false
		}
	}
	return true
}

// moveTo 把节点移动为目标节点的最后一个子节点。x/net/html 的
// AppendChild 不接受已挂接的节点，移动前须先摘除。
func moveTo(parent, n *xhtml.Node) {
	if n.Parent != nil {
		n.Parent.RemoveChild(n)
	}
	parent.AppendChild(n)
}

// replaceWith 用 replacement 原位替换节点。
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
