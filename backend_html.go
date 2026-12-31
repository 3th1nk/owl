package owl

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"strings"

	xhtml "golang.org/x/net/html"

	htmlextract "github.com/3th1nk/owl/internal/html"
)

// htmlMedia is the archive media resolution context for the HTML backend:
// resolve returns the in-archive ref name, bytes, and MIME for an img src
// (EPUB/MHTML archive images); bytes are written via store into ResourceStore
// and Media metadata is backfilled (without a store, Ref keeps the archive path).
type htmlMedia struct {
	ctx     context.Context
	store   ResourceStore
	resolve func(src string) (ref string, data []byte, mime string, ok bool)
}

// parseHTML parses HTML into IR: Readability extraction first, falling back to
// full-document conversion (stripping obvious non-body elements) on failure.
// Whether extraction took effect is recorded in root attr "html.mode".
func parseHTML(ctx context.Context, doc *Document, data []byte) error {
	return parseHTMLWith(ctx, doc, data, doc.Root, true)
}

// parseHTMLWith projects HTML bytes as IR nodes under parent. withTitle controls
// whether a title node is emitted from document metadata (EPUB chapters and EML
// bodies do not re-take <title>); when media is non-nil, img src bytes come from
// the archive resolver (EPUB/MHTML archive images).
func parseHTMLWith(ctx context.Context, doc *Document, data []byte, parent NodeID, withTitle bool, media ...*htmlMedia) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	parsed, err := xhtml.Parse(&cancelReader{r: bytes.NewReader(data), ctx: ctx})
	if err != nil {
		return err
	}
	// The extraction/clone pass and the following projection are O(n) walks
	// without inner polling: report a cancel that lands in them instead of
	// projecting a partial tree.
	if err := ctxErr(ctx); err != nil {
		return err
	}
	// Collect footnote/endnote elements and remove them from the body tree first
	// (DocVortex footnote semantics: not in the body flow, separate notes nodes);
	// body extraction then no longer sees these subtrees.
	notes := collectHTMLNotes(parsed)

	// Alignment is style info: readability's _cleanStyles strips style/align
	// (presentational attributes) from the extraction clone, so record it from
	// the pristine DOM before extraction and look it up by path at projection.
	aligns := collectHTMLAligns(parsed)

	h := &htmlParser{doc: doc, ctx: ctx, aligns: aligns}
	if len(media) > 0 && media[0] != nil {
		h.media = media[0]
	}
	var content *xhtml.Node
	if extracted, paths := htmlextract.ExtractWithPaths(ctx, parsed); extracted != nil {
		content = extracted
		h.mode = "readability"
		h.originPaths = paths
	} else {
		// Extraction failure degrades to full-document conversion — but a
		// cancellation is not an extraction failure and must not fall back.
		if err := ctxErr(ctx); err != nil {
			return err
		}
		// full mode records unpruned original-tree paths first, matching readability's original-tree provenance criterion.
		h.originPaths = htmlextract.BuildDOMPaths(parsed)
		content = fullDocumentContent(parsed)
		h.mode = "full"
	}
	root := doc.Node(doc.Root)
	if root.Attrs == nil {
		root.Attrs = Attrs{}
	}
	if _, ok := root.Attrs["html.mode"]; !ok {
		root.Attrs["html.mode"] = h.mode
	}

	// Document title: chosen via readability.js's metadata title priority chain
	// (jsonld -> dc:title -> dcterm:title -> og:title -> weibo family ->
	// meta title -> twitter:title -> parsely-title -> <title> element with
	// separator truncation). Previously only raw <title> was emitted; same-source
	// baseline comparison was only 17.1%.
	if withTitle {
		if s := htmlTitle(parsed); s != "" {
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTitle
			n.Level = 1
			n.Text = s
			n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorDOM, Value: "html/head/title"}}}}
			doc.AddChild(parent, id)
		}
	}

	h.block(content, parent)
	if h.err != nil {
		return h.err
	}
	appendHTMLNotes(doc, notes, parent)
	return nil
}

// htmlNote is a single footnote/endnote in HTML/EPUB.
type htmlNote struct {
	kind string // footnote | endnote
	text string
}

// htmlFootnoteTokens are the footnote class/id semantic tokens recognized by DocVortex.
var htmlFootnoteTokens = map[string]bool{
	"footnote": true, "figure-footnote": true, "image-footnote": true,
	"table-footnote": true, "chart-footnote": true, "code-footnote": true,
	"docvortex-footnote": true,
}

// htmlNoteBlockTags are block tags that can carry footnote semantics (blockTags + li/aside).
var htmlNoteBlockTags = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "main": true,
	"header": true, "blockquote": true, "figure": true, "figcaption": true,
	"ul": true, "ol": true, "dl": true, "table": true, "pre": true,
	"address": true, "details": true, "summary": true, "li": true, "aside": true,
}

// htmlAttrByPrefixed returns a prefixed attribute (e.g. epub:type); supports
// both x/net/html namespaced attrs and literal keys.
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

// htmlNoteKind reports whether an element is a single EPUB/HTML footnote or endnote.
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

// htmlNoteText extracts plain text from a footnote element (newlines at block
// boundaries, blank lines removed).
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
					// skip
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

// collectHTMLNotes removes footnote/endnote elements from the original DOM
// (returns text and removes from tree) so the Readability/full paths neither
// duplicate nor lose them.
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

// appendHTMLNotes appends footnote/endnote text as notes-layer nodes under
// parent.
func appendHTMLNotes(doc *Document, notes []htmlNote, parent NodeID) {
	for _, nt := range notes {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = nt.text
		n.Attrs = Attrs{"html.part": nt.kind}
		doc.AddChild(parent, id)
	}
}

// htmlTitle picks the title via readability.js's metadata title priority chain.
// meta name/property is normalized (lowercase, spaces removed, dots to colons)
// and split on spaces for multi-value matching; the <title> element fallback
// applies heading separator truncation (_getArticleTitle's main truncation).
func htmlTitle(root *xhtml.Node) string {
	// readability.js's two matching rules (semantics copied verbatim):
	// property form uses a global regex taking the first hit; name form is
	// full-string anchored.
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
				// property form: regex match takes the first hit token.
				if prop != "" {
					if m := propertyRe.FindString(prop); m != "" {
						key := strings.ReplaceAll(strings.ToLower(m), " ", "")
						values[key] = strings.TrimSpace(content)
						return
					}
				}
				// name form: full-string anchored match (skip on miss, e.g. 004's author="FAIL").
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
				// JSON-LD title field (lenient parse of the top-level object).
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

	// readability title priority chain (source order of metadata.title assignments).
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

// attrOf returns an element attribute value.
func attrOf(n *xhtml.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// truncateArticleTitle applies readability.js _getArticleTitle's heading
// separator truncation: when the title contains separators like " | " / " - ",
// cut before the last separator (the common shape where the site name follows the separator).
func truncateArticleTitle(s string) string {
	sepRe := regexp.MustCompile(`\s[|\-–—/>»]\s`)
	locs := sepRe.FindAllStringIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	return s[:locs[len(locs)-1][0]]
}

// htmlParser holds the state for one HTML parse. originPaths is only used in
// readability mode: it maps nodes in the extracted copy back to original
// document DOM paths so both modes share one provenance criterion (both point to
// the original document tree; unmapped copy-generated nodes fall back to copy paths).
type htmlParser struct {
	doc         *Document
	mode        string
	originPaths map[*xhtml.Node]string
	aligns      map[string]string // DOM path -> alignment, read from the pristine tree before extraction
	media       *htmlMedia
	ctx         context.Context
	err         error // cancellation error (first)
}

// stripTags are elements removed entirely in full-document mode: scripts, styles,
// and typical page furniture.
var stripTags = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true,
	"svg": true, "iframe": true, "canvas": true, "object": true, "embed": true,
	"form": true, "input": true, "button": true, "select": true, "option": true,
	"textarea": true, "nav": true, "footer": true, "aside": true,
	"meta": true, "link": true,
}

// fullDocumentContent strips junk elements in place and returns body (or root if missing).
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

// htmlHeadingLevel returns the h1-h6 level, or 0 for non-headings.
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

// blockTags are tags handled as blocks.
var blockTags = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "main": true,
	"header": true, "blockquote": true, "figure": true, "figcaption": true,
	"ul": true, "ol": true, "dl": true, "table": true, "pre": true,
	"hr": true, "address": true, "details": true, "summary": true,
}

// block converts an HTML element subtree into IR nodes under parent.
func (h *htmlParser) block(n *xhtml.Node, parent NodeID) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != xhtml.ElementNode {
			continue
		}
		h.blockNode(c, parent)
	}
}

// blockNode converts a single block element.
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
		if a := h.nodeAlign(n); a != "" {
			node.Style = &Style{Align: a}
		}
		return
	}

	switch name {
	case "p":
		node := h.newBlockNode(parent, n)
		node.Type = LabelText
		node.Text = strings.TrimSpace(h.inlineText(n, node.ID))
		if a := h.nodeAlign(n); a != "" {
			node.Style = &Style{Align: a}
		}

	case "ul", "ol":
		node := h.newBlockNode(parent, n)
		node.Type = LabelGroup
		node.Group = &Group{Kind: GroupList}
		node.Attrs = Attrs{"html.ordered": name == "ol", "md.ordered": name == "ol"}
		h.block(n, node.ID)

	case "li":
		node := h.newBlockNode(parent, n)
		node.Type = LabelListItem
		// Leading phrasing content becomes the list item text; recurse only block
		// children (nested lists etc.) -- inline content is already in the text
		// and is not converted again.
		node.Text = strings.TrimSpace(h.listItemText(n, node.ID))
		if a := h.nodeAlign(n); a != "" {
			node.Style = &Style{Align: a}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == xhtml.ElementNode && (blockTags[c.Data] || htmlHeadingLevel(c.Data) > 0) {
				h.blockNode(c, node.ID)
			}
		}

	case "pre":
		node := h.newBlockNode(parent, n)
		node.Type = LabelCode
		// pre preserves raw whitespace; if it holds a single code element, take its text.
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
		// blockquote and figure have no standalone semantics; lift inner blocks to the parent.
		h.block(n, parent)

	case "hr":
		// Horizontal rules carry no content semantics.

	case "img":
		// A bare img between block elements has no text block to attach to; it
		// is content in its own right.
		h.addPicture(n, parent)

	default:
		// Container or unrecognized element: recurse if it has block children; otherwise treat as a text block.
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

// htmlCSSProp extracts a property value from an element's inline style
// attribute (simple declaration split, no cascade); trimmed value, empty when
// absent.
func htmlCSSProp(n *xhtml.Node, prop string) string {
	style := htmlextract.Attr(n, "style")
	if style == "" {
		return ""
	}
	for _, decl := range strings.Split(style, ";") {
		k, v, ok := strings.Cut(decl, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), prop) {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// htmlTextAlign resolves a block element's alignment: inline style text-align
// first, then the legacy align attribute; empty when undeclared or unmapped.
func htmlTextAlign(n *xhtml.Node) string {
	if v := htmlCSSProp(n, "text-align"); v != "" {
		if a := alignStyle(v); a != "" {
			return a
		}
	}
	return alignStyle(htmlextract.Attr(n, "align"))
}

// collectHTMLAligns records block elements' resolved alignment by DOM path
// from the pristine tree (headings, paragraphs, containers, list items, and
// table cells).
func collectHTMLAligns(root *xhtml.Node) map[string]string {
	m := map[string]string{}
	paths := htmlextract.BuildDOMPaths(root)
	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if n.Type == xhtml.ElementNode &&
			(blockTags[n.Data] || n.Data == "li" || n.Data == "td" || n.Data == "th" || htmlHeadingLevel(n.Data) > 0) {
			if a := htmlTextAlign(n); a != "" {
				m[paths[n]] = a
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return m
}

// nodeAlign looks up a block element's alignment recorded from the pristine
// DOM (empty when unrecorded).
func (h *htmlParser) nodeAlign(n *xhtml.Node) string {
	if h.aligns == nil {
		return ""
	}
	return h.aligns[h.domPathOf(n)]
}

// hasHTMLBlockChild reports whether an element has block-level children.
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

// table converts an HTML table into an IR table node: th and rowspan/colspan are
// preserved exactly as Cell.Header/RowSpan/ColSpan, and cells covered by spans
// are padded with zero-value Cells to complete row width -- cell index equals
// column index (tableHTML span occupancy and DOCX vMerge output both follow the
// logical grid criterion; measured HTML rowspan short rows once dropped cells on export).
func (h *htmlParser) table(n *xhtml.Node, parent NodeID) {
	node := h.newBlockNode(parent, n)
	node.Type = LabelTable

	td := &TableData{}
	spanLeft := map[int]int{} // column -> remaining rows of an active rowspan from above
	for _, tr := range htmlextract.CollectByTag(n, "tr") {
		row := []Cell{}
		col := 0
		for _, cell := range htmlextract.ElementChildren(tr) {
			if cell.Data != "td" && cell.Data != "th" {
				continue
			}
			for spanLeft[col] > 0 { // emit placeholder cells covered by spans from above first
				row = append(row, Cell{})
				spanLeft[col]--
				col++
			}
			c := Cell{Text: strings.TrimSpace(htmlextract.TextContent(cell))}
			if cell.Data == "th" {
				c.Header = true
			}
			if a := h.nodeAlign(cell); a != "" {
				c.Style = &Style{Align: a}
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
		// Pad trailing columns covered by spans from above (short row + active spans).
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

// newBlockNode creates a block IR node with content layer and DOM-path provenance.
func (h *htmlParser) newBlockNode(parent NodeID, n *xhtml.Node) *Node {
	id := h.doc.NewNode()
	node := h.doc.Node(id)
	node.Layer = LayerBody
	node.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorDOM, Value: h.domPathOf(n)}}}}
	h.doc.AddChild(parent, id)
	return node
}

// domPathOf returns the node's original-tree DOM path: checks the original
// document map first (walking up to the nearest mapped ancestor on miss), then
// falls back to the copy path, so readability and full modes share one
// provenance criterion: the original HTML document tree.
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

// inlineText extracts plain text of inline content; image nodes create picture
// nodes under owner.
func (h *htmlParser) inlineText(n *xhtml.Node, owner NodeID) string {
	var b strings.Builder
	h.writeInline(&b, n, owner)
	return b.String()
}

// writeInline recursively concatenates text of inline nodes.
func (h *htmlParser) writeInline(b *strings.Builder, n *xhtml.Node, owner NodeID) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		switch {
		case c.Type == xhtml.TextNode:
			b.WriteString(c.Data)
		case c.Type != xhtml.ElementNode:
			// Skip comments and doctype.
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
			// Skip scripts, styles, etc.
		default:
			h.writeInline(b, c, owner)
		}
	}
}

// listItemText extracts the leading phrasing content of a list item as text;
// block children are recursed separately by the caller and not duplicated here.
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

// htmlImageCandidates returns candidate image URLs for img: src first, then its
// own srcset and the parent picture's source srcset (matches DocVortex archive fallback).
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

// addPicture registers img as a media reference and creates a picture child
// node; when archive context resolves image bytes, they are written to
// ResourceStore and metadata backfilled (EPUB/MHTML archive images); on src
// miss it falls back to srcset / picture source candidates.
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

// recordLink appends the link URL to the owning node's Links.
func (h *htmlParser) recordLink(a *xhtml.Node, owner NodeID) {
	href := htmlextract.Attr(a, "href")
	if href == "" || owner < 0 {
		return
	}
	node := h.doc.Node(owner)
	if node == nil {
		return
	}
	node.Links = append(node.Links, href)
}

// cancelReader aborts reads once ctx is done: streaming parsers (net/html)
// poll at read granularity, so cancellation latency stays within one buffer
// of input. ctx may be nil.
type cancelReader struct {
	r   io.Reader
	ctx context.Context
}

func (cr *cancelReader) Read(p []byte) (int, error) {
	if cr.ctx != nil {
		if err := cr.ctx.Err(); err != nil {
			return 0, err
		}
	}
	return cr.r.Read(p)
}
