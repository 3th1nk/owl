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

// parseMarkdown parses Markdown into the IR: converts the goldmark AST to the
// node tree, preserving heading and list hierarchy; inline styles (bold, italic, etc.) are dropped.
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

// mdParser holds the state of a single parse.
type mdParser struct {
	doc        *Document
	src        []byte
	lineStarts []int // per-line start offsets, used to map byte offsets to line numbers
	ctx        context.Context
	err        error // first cancellation error
}

// block walks block-level children and attaches each under parent.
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

// blockNode converts a single block-level AST node to an IR node under parent.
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
		// The first text block is the list item body; remaining child blocks (nested lists, etc.) become its children.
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
		// Transparent for unknown content: HTML blocks carry their text as-is.
		node := m.newBlockNode(parent, n, 0)
		node.Type = LabelUnknown
		node.Text = m.linesText(n)

	case *ast.Blockquote:
		// Blockquotes have no standalone semantics; inner blocks are promoted to the parent level.
		m.block(n, parent)

	case *ast.ThematicBreak:
		// Thematic breaks have no content semantics.

	case *extast.Table:
		m.table(n, parent)

	default:
		// Unknown block types are carried as-is as unknown.
		node := m.newBlockNode(parent, n, 0)
		node.Type = LabelUnknown
		if n.Lines() != nil {
			node.Text = m.linesText(n)
		}
	}
}

// table converts a table AST to an IR table node, marking header cells.
func (m *mdParser) table(n *extast.Table, parent NodeID) {
	node := m.newBlockNode(parent, n, 0)
	node.Type = LabelTable

	td := &TableData{}
	for row := n.FirstChild(); row != nil; row = row.NextSibling() {
		switch r := row.(type) {
		case *extast.TableHeader:
			// Header cells hang directly under TableHeader, with no intermediate row.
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

// tableCells converts the child cells of a row (or header) to a Cell slice.
func (m *mdParser) tableCells(row ast.Node, header bool) []Cell {
	var cells []Cell
	for c := row.FirstChild(); c != nil; c = c.NextSibling() {
		cells = append(cells, Cell{Text: m.inlineText(c), Header: header})
	}
	return cells
}

// newBlockNode creates a block-level IR node with body layer and first-line provenance.
func (m *mdParser) newBlockNode(parent NodeID, n ast.Node, level int) *Node {
	id := m.doc.NewNode()
	node := m.doc.Node(id)
	node.Layer = LayerBody
	node.Level = level
	// Blocks whose content lives in child nodes (list items, tables) have no
	// raw line segment of their own: fall back to the first source position
	// in their subtree.
	start := -1
	if lines := n.Lines(); lines != nil && lines.Len() > 0 {
		start = lines.At(0).Start
	} else {
		start = m.firstPos(n)
	}
	if start >= 0 {
		node.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorLine, Value: strconv.Itoa(m.lineAt(start))}}}}
	}
	m.doc.AddChild(parent, id)
	return node
}

// firstPos finds the first source byte offset in an AST subtree: block line
// segments directly, inline text segments at the leaves, first-child chains
// in between. -1 when the subtree carries no source position.
func (m *mdParser) firstPos(n ast.Node) int {
	if lines := n.Lines(); lines != nil && lines.Len() > 0 {
		return lines.At(0).Start
	}
	if t, ok := n.(*ast.Text); ok && t.Segment.Start >= 0 {
		return t.Segment.Start
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if p := m.firstPos(c); p >= 0 {
			return p
		}
	}
	return -1
}

// linesText concatenates all text lines of a block node.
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

// inlineText extracts the plain text of inline content.
func (m *mdParser) inlineText(n ast.Node) string {
	return m.inlineTextFor(n, -1)
}

// inlineTextFor extracts inline text and records links/images under owner.
func (m *mdParser) inlineTextFor(n ast.Node, owner NodeID) string {
	var b strings.Builder
	m.writeInline(&b, n, owner)
	return b.String()
}

// inlineWithMedia extracts inline text and creates picture children under owner for image nodes.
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

// writeInline recursively concatenates inline node text (owner is the enclosing
// block node; link destinations are recorded on it).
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

// recordLink appends a link destination to the owning node's Links.
func (m *mdParser) recordLink(href string, owner NodeID) {
	if href == "" || owner < 0 {
		return
	}
	node := m.doc.Node(owner)
	if node == nil {
		return
	}
	node.Links = append(node.Links, href)
}

// addPicture registers an image AST node as a media reference and creates a picture child.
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

// lineAt maps a byte offset to a 1-based line number.
func (m *mdParser) lineAt(offset int) int {
	i := sort.Search(len(m.lineStarts), func(i int) bool { return m.lineStarts[i] > offset })
	return i
}

// lineStarts computes the start offset of each line.
func lineStarts(data []byte) []int {
	starts := []int{0}
	for i, b := range data {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}
