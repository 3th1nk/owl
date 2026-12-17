package owl

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"

	htmlextract "github.com/3th1nk/owl/internal/html"
)

// htmlMedia 为 HTML 后端的归档媒体解析上下文：resolve 按 img src 返回
// 归档内引用名、字节与 MIME（EPUB/MHTML 归档图片）；字节经 store 写入
// ResourceStore 并回填 Media 元数据（未注入存储时 Ref 保持归档内路径）。
type htmlMedia struct {
	ctx     context.Context
	store   ResourceStore
	resolve func(src string) (ref string, data []byte, mime string, ok bool)
}

// parseHTML 把 HTML 解析为 IR：优先用 Readability 算法抽取正文，
// 失败时回退到全文档转换（剥除明显非正文的元素）。
// 抽取是否生效记录在根节点的 "html.mode" 属性。
func parseHTML(ctx context.Context, doc *Document, data []byte) error {
	return parseHTMLWith(ctx, doc, data, doc.Root, true)
}

// parseHTMLWith 把 HTML 字节投影为 IR 节点挂到 parent。withTitle 控制
// 是否从文档元数据产出标题节点（EPUB 多章与 EML 正文不重复取 <title>）；
// media 非空时 img 的 src 由归档解析器取字节（EPUB/MHTML 归档图片）。
func parseHTMLWith(ctx context.Context, doc *Document, data []byte, parent NodeID, withTitle bool, media ...*htmlMedia) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	parsed, err := xhtml.Parse(bytes.NewReader(data))
	if err != nil {
		return err
	}
	// 先收集脚注/尾注元素并从正文树移除（DocVortex 脚注语义：不进正文
	// 流，单独成备注节点）；随后正文抽取不再看到这些子树。
	notes := collectHTMLNotes(parsed)

	h := &htmlParser{doc: doc, ctx: ctx}
	if len(media) > 0 && media[0] != nil {
		h.media = media[0]
	}
	var content *xhtml.Node
	if extracted, paths := htmlextract.ExtractWithPaths(parsed); extracted != nil {
		content = extracted
		h.mode = "readability"
		h.originPaths = paths
	} else {
		// full 模式先记录未剪枝原树路径，与 readability 保持同一原树溯源口径。
		h.originPaths = htmlextract.BuildDOMPaths(parsed)
		content = fullDocumentContent(parsed)
		h.mode = "full"
	}
	if parent == doc.Root {
		root := doc.Node(doc.Root)
		if root.Attrs == nil {
			root.Attrs = Attrs{}
		}
		if _, ok := root.Attrs["html.mode"]; !ok {
			root.Attrs["html.mode"] = h.mode
		}
	}

	// 文档标题：按 readability.js 的 metadata title 优先级链选择
	//（jsonld → dc:title → dcterm:title → og:title → weibo 系 →
	// meta title → twitter:title → parsely-title → <title> 元素带
	// 分隔符截断）。此前只输出 <title> 原文，同源基准对照仅 17.1%。
	if withTitle {
		if s := htmlTitle(parsed); s != "" {
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTitle
			n.Level = 1
			n.Text = s
			doc.AddChild(parent, id)
		}
	}

	h.block(content, parent)
	if h.err != nil {
		return h.err
	}
	appendHTMLNotes(doc, notes)
	return nil
}

// htmlNote 为 HTML/EPUB 中的单条脚注/尾注。
type htmlNote struct {
	kind string // footnote | endnote
	text string
}

// htmlFootnoteTokens 为 DocVortex 识别的脚注 class/id 语义 token。
var htmlFootnoteTokens = map[string]bool{
	"footnote": true, "figure-footnote": true, "image-footnote": true,
	"table-footnote": true, "chart-footnote": true, "code-footnote": true,
	"docvortex-footnote": true,
}

// htmlNoteBlockTags 为可承载脚注语义的块级标签（blockTags + li/aside）。
var htmlNoteBlockTags = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "main": true,
	"header": true, "blockquote": true, "figure": true, "figcaption": true,
	"ul": true, "ol": true, "dl": true, "table": true, "pre": true,
	"address": true, "details": true, "summary": true, "li": true, "aside": true,
}

// htmlAttrByPrefixed 取带前缀属性（如 epub:type）；兼容 x/net/html 的
// 命名空间属性与字面量键两种形态。
func htmlAttrByPrefixed(n *xhtml.Node, prefix, local string) string {
	for _, a := range n.Attr {
		if a.Namespace == prefix && strings.EqualFold(a.Key, local) {
			return a.Val
		}
		if strings.EqualFold(a.Key, prefix+":"+local) {
			return a.Val
		}
	}
	return ""
}

func htmlHasToken(s, token string) bool {
	for _, f := range strings.Fields(strings.ToLower(s)) {
		if f == token {
			return true
		}
	}
	return false
}

// htmlNoteKind 判断元素是否为单条 EPUB/HTML 脚注或尾注。
func htmlNoteKind(n *xhtml.Node) string {
	if n == nil || n.Type != xhtml.ElementNode || !htmlNoteBlockTags[n.Data] {
		return ""
	}
	et := strings.ToLower(htmlAttrByPrefixed(n, "epub", "type"))
	role := strings.ToLower(attrOf(n, "role"))
	if htmlHasToken(et, "endnote") || htmlHasToken(et, "rearnote") ||
		htmlHasToken(et, "doc-endnote") || htmlHasToken(role, "doc-endnote") {
		return "endnote"
	}
	if htmlHasToken(et, "footnote") || htmlHasToken(et, "doc-footnote") ||
		htmlHasToken(role, "doc-footnote") || htmlHasToken(role, "note") {
		return "footnote"
	}
	for _, attrName := range []string{"class", "id"} {
		for _, tok := range strings.Fields(strings.ToLower(attrOf(n, attrName))) {
			if htmlFootnoteTokens[tok] {
				return "footnote"
			}
		}
	}
	return ""
}

// htmlNoteText 提取脚注元素的纯文本（块边界换行，去空行）。
func htmlNoteText(n *xhtml.Node) string {
	var b strings.Builder
	var walk func(*xhtml.Node)
	walk = func(p *xhtml.Node) {
		for c := p.FirstChild; c != nil; c = c.NextSibling {
			switch c.Type {
			case xhtml.TextNode:
				b.WriteString(c.Data)
			case xhtml.ElementNode:
				switch c.Data {
				case "br":
					b.WriteByte('\n')
				case "script", "style":
					// 跳过
				default:
					if blockTags[c.Data] {
						b.WriteByte('\n')
					}
					walk(c)
					if blockTags[c.Data] {
						b.WriteByte('\n')
					}
				}
			}
		}
	}
	walk(n)
	var lines []string
	for _, ln := range strings.Split(b.String(), "\n") {
		if t := strings.TrimSpace(ln); t != "" {
			lines = append(lines, t)
		}
	}
	return strings.Join(lines, "\n")
}

// collectHTMLNotes 从原 DOM 中摘出脚注/尾注元素（返回文本并从树上移除），
// 避免 Readability/full 两条路径重复产出或丢失。
func collectHTMLNotes(root *xhtml.Node) []htmlNote {
	var notes []htmlNote
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		for c := n.FirstChild; c != nil; {
			next := c.NextSibling
			if c.Type == xhtml.ElementNode {
				if kind := htmlNoteKind(c); kind != "" {
					if text := htmlNoteText(c); text != "" {
						notes = append(notes, htmlNote{kind: kind, text: text})
					}
					n.RemoveChild(c)
					c = next
					continue
				}
				walk(c)
			}
			c = next
		}
	}
	walk(root)
	return notes
}

// appendHTMLNotes 把脚注/尾注文本追加为备注层节点。
func appendHTMLNotes(doc *Document, notes []htmlNote) {
	for _, nt := range notes {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = nt.text
		n.Attrs = Attrs{"html.part": nt.kind}
		doc.AddChild(doc.Root, id)
	}
}

// htmlTitle 按 readability.js 的 metadata title 优先级链选标题。
// meta 的 name/property 归一化（lowercase、去空格、点转冒号）并按
// 空格拆多值匹配；<title> 元素 fallback 时应用层级分隔符截断
// （_getArticleTitle 的主截断段）。
func htmlTitle(root *xhtml.Node) string {
	// readability.js 的两条匹配规则（原文照搬语义）：
	// property 形态正则全局匹配取首命中；name 形态全串锚定。
	var propertyRe = regexp.MustCompile(
		`(?i)\s*(article|dc|dcterm|og|twitter)\s*:\s*(author|creator|description|published_time|title|site_name)\s*`)
	var nameRe = regexp.MustCompile(
		`(?i)^\s*(?:(dc|dcterm|og|twitter|parsely|weibo:(article|webpage))\s*[-\.:]\s*)?(author|creator|pub-date|description|title|site_name)\s*$`)

	values := map[string]string{}
	titleElem := ""
	var walkHead func(*xhtml.Node)
	walkHead = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode {
			switch n.Data {
			case "meta":
				content := attrOf(n, "content")
				prop := attrOf(n, "property")
				nm := attrOf(n, "name")
				if content == "" {
					return
				}
				// property 形态：正则匹配取首个命中 token。
				if prop != "" {
					if m := propertyRe.FindString(prop); m != "" {
						key := strings.ReplaceAll(strings.ToLower(m), " ", "")
						values[key] = strings.TrimSpace(content)
						return
					}
				}
				// name 形态：全串锚定匹配（不命中跳过，如 004 的 author="FAIL"）。
				if nm != "" && nameRe.MatchString(nm) {
					key := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(nm, " ", ""), ".", ":"))
					values[key] = strings.TrimSpace(content)
				}
			case "title":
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
				collect(n)
				titleElem = strings.TrimSpace(txt.String())
			case "script":
				// JSON-LD 的 title 字段（宽松解析顶层对象）。
				if attrOf(n, "type") == "application/ld+json" {
					var data strings.Builder
					var collectJS func(*xhtml.Node)
					collectJS = func(n *xhtml.Node) {
						if n.Type == xhtml.TextNode {
							data.WriteString(n.Data)
						}
						for c := n.FirstChild; c != nil; c = c.NextSibling {
							collectJS(c)
						}
					}
					collectJS(n)
					var ld struct {
						Title string `json:"title"`
					}
					if jerr := json.Unmarshal([]byte(data.String()), &ld); jerr == nil && ld.Title != "" {
						values["jsonld:title"] = strings.TrimSpace(ld.Title)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walkHead(c)
		}
	}
	walkHead(root)

	// readability 的 title 优先级链（源码 metadata.title 赋值序）。
	pick := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := values[k]; ok && v != "" {
				return v
			}
		}
		return ""
	}
	if s := pick("jsonld:title", "dc:title", "dcterm:title", "og:title",
		"weibo:article:title", "weibo:webpage:title", "title",
		"twitter:title", "parsely:title"); s != "" {
		return s
	}
	return truncateArticleTitle(titleElem)
}

// attrOf 取元素属性值。
func attrOf(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// truncateArticleTitle 应用 readability.js _getArticleTitle 的层级
// 分隔符截断：标题含 " | " / " - " 等分隔时截到最后一个分隔符前的
// 部分（站点名在分隔符之后的常见形态）。
func truncateArticleTitle(s string) string {
	sepRe := regexp.MustCompile(`\s[|\-–—/>»]\s`)
	locs := sepRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	return s[:locs[len(locs)-1][0]]
}

// htmlParser 持有单次 HTML 解析的上下文。originPaths 仅 readability
// 模式使用：把抽取副本中的节点映射回原文档 DOM 路径，使两种模式的
// 溯源口径一致（均指向原文档树；映射不到的副本生成节点回落副本内路径）。
type htmlParser struct {
	doc         *Document
	mode        string
	originPaths map[*xhtml.Node]string
	media       *htmlMedia
	ctx         context.Context
	err         error // 取消错误（首个）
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
	if h.err == nil {
		h.err = ctxErr(h.ctx)
	}
	if h.err != nil {
		return
	}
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

// table 把 HTML 表格转换为 IR 表格节点：th 与 rowspan/colspan 精确保留
// 为 Cell.Header/RowSpan/ColSpan，被跨度覆盖的格以零值 Cell 占位补齐
// 行宽——格下标即列下标（tableHTML 的跨度占用与 DOCX vMerge 写出均按
// 逻辑网格口径；HTML 实测 rowspan 短行曾致导出丢格）。
func (h *htmlParser) table(n *xhtml.Node, parent NodeID) {
	node := h.newBlockNode(parent, n)
	node.Type = LabelTable

	td := &TableData{}
	spanLeft := map[int]int{} // 列 → 上方 rowspan 尚未走完的剩余行数
	for _, tr := range htmlextract.CollectByTag(n, "tr") {
		row := []Cell{}
		col := 0
		for _, cell := range htmlextract.ElementChildren(tr) {
			if cell.Data != "td" && cell.Data != "th" {
				continue
			}
			for spanLeft[col] > 0 { // 先落被上方跨度覆盖的占位格
				row = append(row, Cell{})
				spanLeft[col]--
				col++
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
			if rs := maxInt(c.RowSpan, 1); rs > 1 {
				spanLeft[col] = rs - 1
			}
			col += maxInt(c.ColSpan, 1)
		}
		// 行尾被上方跨度覆盖的剩余列补占位格（短行 + 活跃跨行的场景）。
		for c := col; spanLeft[c] > 0; c++ {
			row = append(row, Cell{})
			spanLeft[c]--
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
	node.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorDOM, Value: h.domPathOf(n)}}}}
	h.doc.AddChild(parent, id)
	return node
}

// domPathOf 返回节点的原树 DOM 路径：优先查原文档映射（缺失时向上找
// 最近带映射的祖先），兜底副本内路径，保证 readability 与 full 两种模式
// 的溯源口径统一为原 HTML 文档树。
func (h *htmlParser) domPathOf(n *xhtml.Node) string {
	if h.originPaths != nil {
		for cur := n; cur != nil; cur = cur.Parent {
			if p, ok := h.originPaths[cur]; ok {
				return p
			}
		}
	}
	return htmlextract.DOMPath(n)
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

// htmlImageCandidates 返回 img 的候选图片地址：src 优先，其次自身
// srcset 与父 picture 的 source srcset（对齐 DocVortex 归档回退）。
func htmlImageCandidates(img *xhtml.Node) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] || strings.HasPrefix(strings.ToLower(s), "data:") {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	addSrcset := func(v string) {
		for _, cand := range strings.Split(v, ",") {
			fields := strings.Fields(cand)
			if len(fields) > 0 {
				add(fields[0])
			}
		}
	}
	add(htmlextract.Attr(img, "src"))
	addSrcset(htmlextract.Attr(img, "srcset"))
	if p := img.Parent; p != nil && p.Type == xhtml.ElementNode && p.Data == "picture" {
		for c := p.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xhtml.ElementNode && c.Data == "source" {
				addSrcset(htmlextract.Attr(c, "srcset"))
			}
		}
	}
	return out
}

// addPicture 把 img 登记为媒体引用并建 picture 子节点；归档上下文可解析
// 到图片字节时写入 ResourceStore 并回填元数据（EPUB/MHTML 归档图片），
// src 未命中时按 srcset / picture source 候选回退。
func (h *htmlParser) addPicture(img *xhtml.Node, parent NodeID) {
	idx := len(h.doc.Media)
	alt := htmlextract.Attr(img, "alt")
	src := htmlextract.Attr(img, "src")
	m := Media{Ref: src}
	if h.media != nil && h.media.resolve != nil {
		for _, cand := range htmlImageCandidates(img) {
			if ref, data, mime, ok := h.media.resolve(cand); ok {
				if ref != "" {
					m.Ref = ref
				}
				if mime != "" {
					m.MIMEType = mime
				}
				storeMedia(h.media.ctx, h.media.store, &m, m.Ref, data)
				break
			}
		}
	}
	h.doc.Media = append(h.doc.Media, m)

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
