package owl

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// parseMarkdown 把 Markdown 解析为 IR：goldmark 语法树转换为节点树，
// 标题与列表层级精确保留，行内样式（加粗、斜体等）不进 IR。
func parseMarkdown(ctx context.Context, doc *Document, data []byte) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	md := goldmark.New(goldmark.WithExtensions(extension.Table))
	root := md.Parser().Parse(text.NewReader(data))
	if err := ctxErr(ctx); err != nil {
		return err
	}

	m := &mdParser{doc: doc, src: data, lineStarts: lineStarts(data), ctx: ctx}
	m.block(root, doc.Root)
	return m.err
}

// mdParser 持有单次解析的上下文。
type mdParser struct {
	doc        *Document
	src        []byte
	lineStarts []int // 每行起始偏移，用于把字符偏移换算为行号
	ctx        context.Context
	err        error // 取消错误（首个）
}

// block 遍历块级子节点，逐一挂到 parent 下。
func (m *mdParser) block(n ast.Node, parent NodeID) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if m.err == nil {
			m.err = ctxErr(m.ctx)
		}
		if m.err != nil {
			return
		}
		m.blockNode(c, parent)
	}
}

// blockNode 把单个块级 AST 节点转换为 IR 节点并挂到 parent 下。
func (m *mdParser) blockNode(n ast.Node, parent NodeID) {
	switch n := n.(type) {
	case *ast.Heading:
		node := m.newBlockNode(parent, n, n.Level)
		node.Text = m.inlineText(n)
		if n.Level == 1 {
			node.Type = LabelTitle
		} else {
			node.Type = LabelSectionHeader
		}

	case *ast.Paragraph:
		node := m.newBlockNode(parent, n, 0)
		node.Type = LabelText
		node.Text = m.inlineWithMedia(n, node.ID)

	case *ast.List:
		node := m.newBlockNode(parent, n, 0)
		node.Type = LabelGroup
		node.Group = &Group{Kind: GroupList}
		node.Attrs = Attrs{"md.ordered": n.IsOrdered()}
		m.block(n, node.ID)

	case *ast.ListItem:
		node := m.newBlockNode(parent, n, 0)
		node.Type = LabelListItem
		// 首个文本块作为列表项正文；其余子块（嵌套列表等）挂为其子节点。
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			switch c.(type) {
			case *ast.TextBlock, *ast.Paragraph:
				if node.Text == "" {
					node.Text = strings.TrimSpace(m.inlineWithMedia(c, node.ID))
					continue
				}
			}
			m.blockNode(c, node.ID)
		}

	case *ast.FencedCodeBlock:
		node := m.newBlockNode(parent, n, 0)
		node.Type = LabelCode
		node.Text = m.linesText(n)
		if n.Info != nil {
			node.Attrs = Attrs{"md.lang": string(n.Info.Segment.Value(m.src))}
		}

	case *ast.CodeBlock:
		node := m.newBlockNode(parent, n, 0)
		node.Type = LabelCode
		node.Text = m.linesText(n)

	case *ast.HTMLBlock:
		// 对未知透明：HTML 块原样携带文本。
		node := m.newBlockNode(parent, n, 0)
		node.Type = LabelUnknown
		node.Text = m.linesText(n)

	case *ast.Blockquote:
		// 引用块无独立语义，内部块提升到上一层。
		m.block(n, parent)

	case *ast.ThematicBreak:
		// 分隔线无内容语义。

	case *extast.Table:
		m.table(n, parent)

	default:
		// 未知块类型以 unknown 原样携带。
		node := m.newBlockNode(parent, n, 0)
		node.Type = LabelUnknown
		if n.Lines() != nil {
			node.Text = m.linesText(n)
		}
	}
}

// table 把表格 AST 转换为 IR 表格节点，表头行做标记。
func (m *mdParser) table(n *extast.Table, parent NodeID) {
	node := m.newBlockNode(parent, n, 0)
	node.Type = LabelTable

	td := &TableData{}
	for row := n.FirstChild(); row != nil; row = row.NextSibling() {
		switch r := row.(type) {
		case *extast.TableHeader:
			// 表头单元格直接挂在 TableHeader 下，没有行中间层。
			td.Cells = append(td.Cells, m.tableCells(r, true))
		case *extast.TableRow:
			td.Cells = append(td.Cells, m.tableCells(r, false))
		}
	}
	td.Rows = len(td.Cells)
	for _, row := range td.Cells {
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
	}
	node.Table = td
}

// tableCells 把一行（或表头）的子单元格转换为 Cell 切片。
func (m *mdParser) tableCells(row ast.Node, header bool) []Cell {
	var cells []Cell
	for c := row.FirstChild(); c != nil; c = c.NextSibling() {
		cells = append(cells, Cell{Text: m.inlineText(c), Header: header})
	}
	return cells
}

// newBlockNode 创建块级 IR 节点，填内容层与首行溯源。
func (m *mdParser) newBlockNode(parent NodeID, n ast.Node, level int) *Node {
	id := m.doc.NewNode()
	node := m.doc.Node(id)
	node.Layer = LayerBody
	node.Level = level
	if lines := n.Lines(); lines != nil && lines.Len() > 0 {
		first := lines.At(0)
		node.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorLine, Value: strconv.Itoa(m.lineAt(first.Start))}}}}
	}
	m.doc.AddChild(parent, id)
	return node
}

// linesText 拼接块节点的全部文本行。
func (m *mdParser) linesText(n ast.Node) string {
	var b strings.Builder
	if lines := n.Lines(); lines != nil {
		for i := 0; i < lines.Len(); i++ {
			seg := lines.At(i)
			b.Write(seg.Value(m.src))
		}
	}
	return b.String()
}

// inlineText 提取行内内容的纯文本。
func (m *mdParser) inlineText(n ast.Node) string {
	return m.inlineTextFor(n, -1)
}

// inlineTextFor 提取行内文本并把链接/图片挂到指定节点。
func (m *mdParser) inlineTextFor(n ast.Node, owner NodeID) string {
	var b strings.Builder
	m.writeInline(&b, n, owner)
	return b.String()
}

// inlineWithMedia 提取行内文本，图片节点另建 picture 子节点挂到 owner 下。
func (m *mdParser) inlineWithMedia(n ast.Node, owner NodeID) string {
	var b strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if img, ok := c.(*ast.Image); ok {
			m.addPicture(img, owner)
			continue
		}
		m.writeInline(&b, c, owner)
	}
	return b.String()
}

// writeInline 递归拼接行内节点的文本（owner 为所在块节点，链接
// 地址记入其属性）。
func (m *mdParser) writeInline(b *strings.Builder, n ast.Node, owner NodeID) {
	switch n := n.(type) {
	case *ast.Text:
		b.Write(n.Segment.Value(m.src))
	case *ast.String:
		b.Write(n.Value)
	case *ast.CodeSpan:
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			m.writeInline(b, c, owner)
		}
	case *ast.AutoLink:
		b.Write(n.Label(m.src))
		if owner >= 0 {
			m.recordLink(string(n.Label(m.src)), owner)
		}
	case *ast.Link:
		if owner >= 0 {
			m.recordLink(string(n.Destination), owner)
		}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			m.writeInline(b, c, owner)
		}
	default:
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			m.writeInline(b, c, owner)
		}
	}
}

// recordLink 把链接地址记入所在块的 md.links 属性（对齐 HTML 的
// html.links 口径）。
func (m *mdParser) recordLink(href string, owner NodeID) {
	if href == "" || owner < 0 {
		return
	}
	node := m.doc.Node(owner)
	if node == nil {
		return
	}
	if node.Attrs == nil {
		node.Attrs = Attrs{}
	}
	existing, _ := node.Attrs["md.links"].([]string)
	node.Attrs["md.links"] = append(existing, href)
}

// addPicture 把图片 AST 节点登记为媒体引用并建 picture 子节点。
func (m *mdParser) addPicture(img *ast.Image, parent NodeID) {
	idx := len(m.doc.Media)
	m.doc.Media = append(m.doc.Media, Media{Ref: string(img.Destination)})

	id := m.doc.NewNode()
	node := m.doc.Node(id)
	node.Layer = LayerBody
	node.Type = LabelPicture
	node.Media = &MediaRef{Index: idx, Desc: m.inlineText(img)}
	m.doc.AddChild(parent, id)
}

// lineAt 把字符偏移换算为行号（1 起）。
func (m *mdParser) lineAt(offset int) int {
	i := sort.Search(len(m.lineStarts), func(i int) bool { return m.lineStarts[i] > offset })
	return i
}

// lineStarts 计算每行的起始偏移。
func lineStarts(data []byte) []int {
	starts := []int{0}
	for i, b := range data {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}
