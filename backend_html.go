package owl

import (
	"bytes"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"

	htmlextract "github.com/3th1nk/owl/internal/html"
)

// parseHTML 把 HTML 解析为 IR：优先用 Readability 算法抽取正文，
// 失败时回退到全文档转换（剥除明显非正文的元素）。
// 抽取是否生效记录在根节点的 "html.mode" 属性。
func parseHTML(doc *Document, data []byte) error {
	parsed, err := xhtml.Parse(bytes.NewReader(data))
	if err != nil {
		return err
	}

	h := &htmlParser{doc: doc}
	var content *xhtml.Node
	if extracted := htmlextract.Extract(parsed); extracted != nil {
		content = extracted
		h.mode = "readability"
	} else {
		content = fullDocumentContent(parsed)
		h.mode = "full"
	}
	doc.Node(doc.Root).Attrs = Attrs{"html.mode": h.mode}

	// <title> 输出为文档标题节点（readability 的 metadata.title 同源；
	// 此前不输出，readability 同源基准的 title 对照仅 17.1%）。
	if titles := htmlextract.CollectByTag(parsed, "title"); len(titles) > 0 {
		var txt strings.Builder
		var collect func(*xhtml.Node)
		collect = func(n *xhtml.Node) {
			if n.Type == xhtml.TextNode {
				txt.WriteString(n.Data)
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				collect(c)
			}
		}
		collect(titles[0])
		if s := strings.TrimSpace(txt.String()); s != "" {
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTitle
			n.Level = 1
			n.Text = s
			doc.AddChild(doc.Root, id)
		}
	}

	h.block(content, doc.Root)
	return nil
}

// htmlParser 持有单次 HTML 解析的上下文。
type htmlParser struct {
	doc  *Document
	mode string
}

// stripTags 为全文档模式需要整体剥除的元素：脚本样式与典型页面家具。
var stripTags = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true,
	"svg": true, "iframe": true, "canvas": true, "object": true, "embed": true,
	"form": true, "input": true, "button": true, "select": true, "option": true,
	"textarea": true, "nav": true, "footer": true, "aside": true,
	"meta": true, "link": true,
}

// fullDocumentContent 就地剥除垃圾元素后返回 body（缺失时返回根）。
func fullDocumentContent(root *xhtml.Node) *xhtml.Node {
	var strip func(*xhtml.Node)
	strip = func(n *xhtml.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if c.Type == xhtml.ElementNode {
				if stripTags[c.Data] {
					n.RemoveChild(c)
				} else {
					strip(c)
				}
			}
			c = next
		}
	}
	strip(root)
	if body := htmlextract.CollectByTag(root, "body"); len(body) > 0 {
		return body[0]
	}
	return root
}

// htmlHeadingLevel 返回 h1–h6 的层级，非标题返回 0。
func htmlHeadingLevel(name string) int {
	switch name {
	case "h1":
		return 1
	case "h2":
		return 2
	case "h3":
		return 3
	case "h4":
		return 4
	case "h5":
		return 5
	case "h6":
		return 6
	}
	return 0
}

// blockTags 为需要按块处理的标签。
var blockTags = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "main": true,
	"header": true, "blockquote": true, "figure": true, "figcaption": true,
	"ul": true, "ol": true, "dl": true, "table": true, "pre": true,
	"hr": true, "address": true, "details": true, "summary": true,
}

// block 把 HTML 元素子树转换为 IR 节点并挂到 parent 下。
func (h *htmlParser) block(n *xhtml.Node, parent NodeID) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != xhtml.ElementNode {
			continue
		}
		h.blockNode(c, parent)
	}
}

// blockNode 转换单个块级元素。
func (h *htmlParser) blockNode(n *xhtml.Node, parent NodeID) {
	name := n.Data
	if level := htmlHeadingLevel(name); level > 0 {
		node := h.newBlockNode(parent, n)
		node.Type = LabelTitle
		if level > 1 {
			node.Type = LabelSectionHeader
		}
		node.Level = level
		node.Text = strings.TrimSpace(h.inlineText(n, node.ID))
		return
	}

	switch name {
	case "p":
		node := h.newBlockNode(parent, n)
		node.Type = LabelText
		node.Text = strings.TrimSpace(h.inlineText(n, node.ID))

	case "ul", "ol":
		node := h.newBlockNode(parent, n)
		node.Type = LabelGroup
		node.Group = &Group{Kind: GroupList}
		node.Attrs = Attrs{"html.ordered": name == "ol"}
		h.block(n, node.ID)

	case "li":
		node := h.newBlockNode(parent, n)
		node.Type = LabelListItem
		// 首段短语内容作为列表项正文；仅递归块级子节点（嵌套列表等），
		// 行内内容已在正文中，不再重复转换。
		node.Text = strings.TrimSpace(h.listItemText(n, node.ID))
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xhtml.ElementNode && (blockTags[c.Data] || htmlHeadingLevel(c.Data) > 0) {
				h.blockNode(c, node.ID)
			}
		}

	case "pre":
		node := h.newBlockNode(parent, n)
		node.Type = LabelCode
		// pre 保留原始空白；若内部只有单个 code 元素则取其文本。
		if codes := htmlextract.CollectByTag(n, "code"); len(codes) == 1 &&
			len(htmlextract.ElementChildren(n)) == 1 {
			code := codes[0]
			node.Text = htmlextract.TextContent(code)
			if lang := htmlextract.Attr(code, "class"); lang != "" {
				node.Attrs = Attrs{"html.code_class": lang}
			}
		} else {
			node.Text = htmlextract.TextContent(n)
		}

	case "table":
		h.table(n, parent)

	case "blockquote", "figure":
		// 引用与图片容器无独立语义，内部块提升到上一层。
		h.block(n, parent)

	case "hr":
		// 分隔线无内容语义。

	default:
		// 容器或未识别元素：含块级子则递归子块；否则作为文本块。
		if hasHTMLBlockChild(n) {
			h.block(n, parent)
			return
		}
		if strings.TrimSpace(htmlextract.TextContent(n)) == "" &&
			htmlextract.CollectByTag(n, "img") == nil {
			return
		}
		node := h.newBlockNode(parent, n)
		node.Type = LabelText
		node.Text = strings.TrimSpace(h.inlineText(n, node.ID))
	}
}

// hasHTMLBlockChild 判断元素是否含有块级子元素。
func hasHTMLBlockChild(n *xhtml.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xhtml.ElementNode && (blockTags[c.Data] || htmlHeadingLevel(c.Data) > 0) {
			return true
		}
		if c.Type == xhtml.ElementNode && hasHTMLBlockChild(c) {
			return true
		}
	}
	return false
}

// table 把 HTML 表格转换为 IR 表格节点，th 与 rowspan/colspan 精确保留。
func (h *htmlParser) table(n *xhtml.Node, parent NodeID) {
	node := h.newBlockNode(parent, n)
	node.Type = LabelTable

	td := &TableData{}
	for _, tr := range htmlextract.CollectByTag(n, "tr") {
		var row []Cell
		for _, cell := range htmlextract.ElementChildren(tr) {
			if cell.Data != "td" && cell.Data != "th" {
				continue
			}
			c := Cell{Text: strings.TrimSpace(htmlextract.TextContent(cell))}
			if cell.Data == "th" {
				c.Header = true
			}
			if v := htmlextract.Attr(cell, "rowspan"); v != "" {
				if r, err := strconv.Atoi(v); err == nil && r > 1 {
					c.RowSpan = r
				}
			}
			if v := htmlextract.Attr(cell, "colspan"); v != "" {
				if r, err := strconv.Atoi(v); err == nil && r > 1 {
					c.ColSpan = r
				}
			}
			row = append(row, c)
		}
		if len(row) > 0 {
			td.Cells = append(td.Cells, row)
		}
	}
	td.Rows = len(td.Cells)
	for _, row := range td.Cells {
		width := 0
		for _, c := range row {
			width += maxInt(c.ColSpan, 1)
		}
		if width > td.Cols {
			td.Cols = width
		}
	}
	node.Table = td
}

// newBlockNode 创建块级 IR 节点，填内容层与 DOM 路径溯源。
func (h *htmlParser) newBlockNode(parent NodeID, n *xhtml.Node) *Node {
	id := h.doc.NewNode()
	node := h.doc.Node(id)
	node.Layer = LayerBody
	node.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorDOM, Value: domPath(n)}}}}
	h.doc.AddChild(parent, id)
	return node
}

// domPath 构造从 html 到节点的标签路径，带同类序号。
func domPath(n *xhtml.Node) string {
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
	// 反转。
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

// inlineText 提取行内内容的纯文本；图片节点另建 picture 挂到 owner 下。
func (h *htmlParser) inlineText(n *xhtml.Node, owner NodeID) string {
	var b strings.Builder
	h.writeInline(&b, n, owner)
	return b.String()
}

// writeInline 递归拼接行内节点的文本。
func (h *htmlParser) writeInline(b *strings.Builder, n *xhtml.Node, owner NodeID) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == xhtml.TextNode:
			b.WriteString(c.Data)
		case c.Type != xhtml.ElementNode:
			// 注释与 doctype 跳过。
		case c.Data == "br":
			b.WriteString("\n")
		case c.Data == "img":
			if owner >= 0 {
				h.addPicture(c, owner)
			}
		case c.Data == "a":
			h.recordLink(c, owner)
			h.writeInline(b, c, owner)
		case stripTags[c.Data]:
			// 跳过脚本样式等。
		default:
			h.writeInline(b, c, owner)
		}
	}
}

// listItemText 提取列表项的首段短语内容作为正文；块级子节点由调用方
// 单独递归，不在正文中重复。
func (h *htmlParser) listItemText(n *xhtml.Node, owner NodeID) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xhtml.TextNode {
			b.WriteString(c.Data)
		} else if c.Type == xhtml.ElementNode && !blockTags[c.Data] && htmlHeadingLevel(c.Data) == 0 {
			if c.Data == "img" {
				h.addPicture(c, owner)
				continue
			}
			if c.Data == "a" {
				h.recordLink(c, owner)
			}
			h.writeInline(&b, c, owner)
		}
	}
	return b.String()
}

// addPicture 把 img 登记为媒体引用并建 picture 子节点。
func (h *htmlParser) addPicture(img *xhtml.Node, parent NodeID) {
	idx := len(h.doc.Media)
	alt := htmlextract.Attr(img, "alt")
	h.doc.Media = append(h.doc.Media, Media{Ref: htmlextract.Attr(img, "src")})

	id := h.doc.NewNode()
	node := h.doc.Node(id)
	node.Layer = LayerBody
	node.Type = LabelPicture
	node.Media = &MediaRef{Index: idx, Desc: alt}
	h.doc.AddChild(parent, id)
}

// recordLink 把链接地址记入所在块的 html.links 属性。
func (h *htmlParser) recordLink(a *xhtml.Node, owner NodeID) {
	href := htmlextract.Attr(a, "href")
	if href == "" || owner < 0 {
		return
	}
	node := h.doc.Node(owner)
	if node == nil {
		return
	}
	if node.Attrs == nil {
		node.Attrs = Attrs{}
	}
	existing, _ := node.Attrs["html.links"].([]string)
	node.Attrs["html.links"] = append(existing, href)
}
