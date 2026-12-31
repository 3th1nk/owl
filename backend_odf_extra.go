package owl

import (
	"context"
	"net/url"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/mathml"
	"github.com/3th1nk/owl/internal/ooxml"
)

// odfParse holds the state of a single ODF parse: container, styles and media registry.
type odfParse struct {
	ctx         context.Context
	doc         *Document
	z           *archive.Package
	store       ResourceStore
	styles      *odfStyles
	listStyles  map[string]bool
	styleLevels map[string]int
	media       map[string]int  // package path -> Media index (shared entry when the same image is referenced multiple times)
	masters     []odfMasterPage // master pages in document order (page geometry)
	block       int             // running content-block ordinal (anchor provenance)
	slide       int             // current ODP slide number (0 = not a slide)
	sheet       string          // current ODS sheet name (table provenance)
	ticks       int             // cancellation-poll counter for the ODT block walk
}

// odfProv locates an ODF content node: slides anchor to the slide number plus
// block ordinal, other content to the block ordinal alone.
func (op *odfParse) odfProv() []Provenance {
	if op.slide > 0 {
		return []Provenance{{Locators: []Locator{{Kind: LocatorAnchor,
			Value: "slide:" + strconv.Itoa(op.slide) + ":block:" + strconv.Itoa(op.block)}}}}
	}
	return []Provenance{{Locators: []Locator{{Kind: LocatorAnchor,
		Value: "block:" + strconv.Itoa(op.block)}}}}
}

// odfTextProps are inheritable paragraph/text style properties (tri-state: Set flags explicit declaration).
type odfTextProps struct {
	bold, italic       bool
	boldSet, italicSet bool
	fontName           string
	fontSize           float64 // unit: pt
	color              string  // hex RRGGBB from fo:color ("" undeclared)
}

// mergeFrom overrides current values with the explicit properties of the later-applied q.
func (p odfTextProps) mergeFrom(q odfTextProps) odfTextProps {
	if q.boldSet {
		p.bold, p.boldSet = q.bold, true
	}
	if q.italicSet {
		p.italic, p.italicSet = q.italic, true
	}
	if q.fontName != "" {
		p.fontName = q.fontName
	}
	if q.fontSize > 0 {
		p.fontSize = q.fontSize
	}
	if q.color != "" {
		p.color = q.color
	}
	return p
}

// toStyle converts to the IR Style; returns nil when no properties are set.
func (p odfTextProps) toStyle() *Style {
	if !p.boldSet && !p.italicSet && p.fontName == "" && p.fontSize == 0 && p.color == "" {
		return nil
	}
	st := &Style{FontName: p.fontName, FontSize: p.fontSize, Color: p.color}
	if p.boldSet {
		st.Bold = p.bold
	}
	if p.italicSet {
		st.Italic = p.italic
	}
	return st
}

// odfStyleDef is a single ODF style definition (distinguished by family).
type odfStyleDef struct {
	parent       string
	text         odfTextProps
	align        string // raw fo:text-align from paragraph-properties ("" when undeclared)
	breakBefore  bool   // paragraph style declares fo:break-before="page"
	tableDisplay *bool  // table style display switch; nil when undeclared
	pageVisible  *bool  // drawing-page style visibility switch; nil when undeclared
}

// odfStyles collects style definitions from content.xml/styles.xml and resolves inheritance chains.
type odfStyles struct {
	defs     map[[2]string]*odfStyleDef
	defaults map[string]odfTextProps
	memoText map[[2]string]odfTextProps
}

func newODFStyles() *odfStyles {
	return &odfStyles{
		defs:     map[[2]string]*odfStyleDef{},
		defaults: map[string]odfTextProps{},
		memoText: map[[2]string]odfTextProps{},
	}
}

// collectODFStyles collects style:style (text properties and table display) and
// style:default-style.
func collectODFStyles(root *ooxml.TreeNode, s *odfStyles) {
	if root == nil || s == nil {
		return
	}
	for _, st := range root.Descendants("style") {
		family := st.Attr("family")
		name := st.Attr("name")
		if family == "" || name == "" {
			continue
		}
		d := &odfStyleDef{parent: st.Attr("parent-style-name")}
		if tp := st.Child("text-properties"); tp != nil {
			d.text = parseODFTextProps(tp)
		}
		if family == "paragraph" {
			if pp := st.Child("paragraph-properties"); pp != nil {
				if strings.EqualFold(strings.TrimSpace(pp.Attr("break-before")), "page") {
					d.breakBefore = true
				}
				if v := pp.Attr("text-align"); v != "" {
					d.align = v
				}
			}
		}
		if family == "table" {
			if tpr := st.Child("table-properties"); tpr != nil {
				if v := tpr.Attr("display"); v != "" {
					b := !strings.EqualFold(strings.TrimSpace(v), "false")
					d.tableDisplay = &b
				}
			}
		}
		if family == "drawing-page" {
			if dpr := st.Child("drawing-page-properties"); dpr != nil {
				if v := dpr.Attr("visibility"); v != "" {
					b := !strings.EqualFold(strings.TrimSpace(v), "hidden")
					d.pageVisible = &b
				}
			}
		}
		s.defs[[2]string{family, name}] = d
	}
	for _, ds := range root.Descendants("default-style") {
		family := ds.Attr("family")
		if family == "" {
			continue
		}
		if tp := ds.Child("text-properties"); tp != nil {
			s.defaults[family] = parseODFTextProps(tp)
		}
	}
}

// parseODFTextProps parses style:text-properties.
func parseODFTextProps(tp *ooxml.TreeNode) odfTextProps {
	var p odfTextProps
	if w := strings.TrimSpace(tp.Attr("font-weight")); w != "" {
		p.boldSet = true
		if n, err := strconv.Atoi(w); err == nil {
			p.bold = n >= 600
		} else {
			p.bold = strings.EqualFold(w, "bold")
		}
	}
	if fs := strings.TrimSpace(tp.Attr("font-style")); fs != "" {
		p.italicSet = true
		p.italic = strings.EqualFold(fs, "italic") || strings.EqualFold(fs, "oblique")
	}
	if fc := strings.TrimSpace(tp.Attr("color")); len(fc) == 7 && fc[0] == '#' {
		if _, err := strconv.ParseUint(fc[1:], 16, 32); err == nil {
			p.color = strings.ToUpper(fc[1:])
		}
	}
	if fn := strings.TrimSpace(tp.Attr("font-name")); fn != "" {
		p.fontName = fn
	} else if fn := strings.Trim(strings.TrimSpace(tp.Attr("font-family")), `'"`); fn != "" {
		p.fontName = fn
	}
	if sz := strings.TrimSpace(tp.Attr("font-size")); sz != "" {
		p.fontSize = parseODFSizePt(sz)
	}
	return p
}

// parseODFSizePt converts an ODF length to pt (supports pt/px/cm/mm/in/pc).
func parseODFSizePt(s string) float64 {
	s = strings.ToLower(strings.TrimSpace(s))
	factors := []struct {
		suffix string
		f      float64
	}{
		{"pt", 1}, {"px", 0.75}, {"cm", 72 / 2.54}, {"mm", 72 / 25.4}, {"in", 72}, {"pc", 12},
	}
	for _, f := range factors {
		if strings.HasSuffix(s, f.suffix) {
			v, err := strconv.ParseFloat(strings.TrimSuffix(s, f.suffix), 64)
			if err == nil && v > 0 {
				return v * f.f
			}
			return 0
		}
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil && v > 0 {
		return v // unitless values are treated as pt
	}
	return 0
}

// textProps resolves text properties for the given family/name along the parent-style-name chain.
func (s *odfStyles) textProps(family, name string) odfTextProps {
	if s == nil || name == "" {
		return odfTextProps{}
	}
	key := [2]string{family, name}
	if p, ok := s.memoText[key]; ok {
		return p
	}
	var chain []*odfStyleDef
	seen := map[string]bool{}
	cur := name
	for cur != "" && !seen[cur] {
		seen[cur] = true
		d := s.defs[[2]string{family, cur}]
		if d == nil {
			break
		}
		chain = append(chain, d)
		cur = d.parent
	}
	p := s.defaults[family]
	for i := len(chain) - 1; i >= 0; i-- {
		p = p.mergeFrom(chain[i].text)
	}
	s.memoText[key] = p
	return p
}

// paraAlign resolves a paragraph style's alignment: walks the parent chain,
// taking the nearest fo:text-align declaration; empty when undeclared.
// Stops on cycles or more than 16 levels.
func (s *odfStyles) paraAlign(name string) string {
	if s == nil || name == "" {
		return ""
	}
	seen := map[string]bool{}
	for cur, depth := name, 0; cur != "" && !seen[cur] && depth < 16; depth++ {
		seen[cur] = true
		d := s.defs[[2]string{"paragraph", cur}]
		if d == nil {
			break
		}
		if d.align != "" {
			return d.align
		}
		cur = d.parent
	}
	return ""
}

// paraStyle computes the node-level style of an ODT paragraph: paragraph style
// properties merged with the first styled inline span that has text (IR Style is
// node-level and cannot express run-level styles).
func (s *odfStyles) paraStyle(p *ooxml.TreeNode) *Style {
	if s == nil || p == nil {
		return nil
	}
	styleName := p.Attr("style-name")
	props := s.textProps("paragraph", styleName)
	if span := firstODFTextSpanStyle(p); span != "" {
		props = props.mergeFrom(s.textProps("text", span))
	}
	style := props.toStyle()
	if align := alignStyle(s.paraAlign(styleName)); align != "" {
		if style == nil {
			style = &Style{}
		}
		style.Align = align
	}
	return style
}

// firstODFTextSpanStyle returns, in document order, the style name of the first styled text:span that has text.
func firstODFTextSpanStyle(p *ooxml.TreeNode) string {
	found := ""
	var walk func(*ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		for _, seg := range n.Content {
			if found != "" {
				return
			}
			c := seg.Node
			if c == nil {
				continue
			}
			if c.Name == "span" {
				if name := c.Attr("style-name"); name != "" && strings.TrimSpace(odfInlineText(c)) != "" {
					found = name
					return
				}
			}
			walk(c)
		}
	}
	walk(p)
	return found
}

// cellStyle computes the font style of an ODF table cell (takes the first paragraph).
func (s *odfStyles) cellStyle(cellNode *ooxml.TreeNode) *Style {
	if s == nil || cellNode == nil {
		return nil
	}
	for _, c := range cellNode.Children {
		if c.Name == "p" || c.Name == "h" {
			if st := s.paraStyle(c); st != nil {
				return st
			}
		}
	}
	return nil
}

// tableVisible reports whether a table is visible: table:display="false" on the
// table element itself or display=false in the table family style chain is
// treated as hidden.
func (op *odfParse) tableVisible(tbl *ooxml.TreeNode) bool {
	if tbl == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(tbl.Attr("display")), "false") {
		return false
	}
	return op.styles.tableVisible(tbl.Attr("style-name"))
}

// tableVisible resolves the display switch along the table style inheritance chain (visible by default).
func (s *odfStyles) tableVisible(name string) bool {
	if s == nil || name == "" {
		return true
	}
	cur := name
	seen := map[string]bool{}
	for cur != "" && !seen[cur] {
		seen[cur] = true
		d := s.defs[[2]string{"table", cur}]
		if d == nil {
			break
		}
		if d.tableDisplay != nil {
			return *d.tableDisplay
		}
		cur = d.parent
	}
	return true
}

// pageVisible reports whether an ODP page is visible: presentation:visibility
// hidden on the page element or hidden in the drawing-page style chain is
// treated as hidden (matching DocVortex).
func (op *odfParse) pageVisible(page *ooxml.TreeNode) bool {
	if page == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(page.Attr("visibility")), "hidden") {
		return false
	}
	name := page.Attr("style-name")
	if name == "" {
		return true
	}
	cur := name
	seen := map[string]bool{}
	for cur != "" && !seen[cur] {
		seen[cur] = true
		d := op.styles.defs[[2]string{"drawing-page", cur}]
		if d == nil {
			break
		}
		if d.pageVisible != nil {
			return *d.pageVisible
		}
		cur = d.parent
	}
	return true
}

// odfLinks collects xlink:href of text:a inside the element in document order, deduplicated.
func odfLinks(n *ooxml.TreeNode) []string {
	var out []string
	seen := map[string]bool{}
	var walk func(*ooxml.TreeNode)
	walk = func(p *ooxml.TreeNode) {
		for _, c := range p.Children {
			switch c.Name {
			case "a":
				if href := strings.TrimSpace(c.Attr("href")); href != "" && !seen[href] {
					seen[href] = true
					out = append(out, href)
				}
				walk(c)
			case "note", "annotation":
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// addODFLinks appends text:a link targets to the node's Links (deduplicated in appearance order).
func addODFLinks(doc *Document, id NodeID, links []string) {
	links = dedupeStrings(links)
	if len(links) == 0 {
		return
	}
	n := doc.Node(id)
	if n == nil {
		return
	}
	n.Links = dedupeStrings(append(append([]string(nil), n.Links...), links...))
}

// dedupeStrings deduplicates by first appearance and drops empty strings.
func dedupeStrings(in []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// collectODFMasterAux extracts header/footer paragraphs from styles.xml's
// master-page and projects them as furniture-layer nodes (matching DocVortex
// master-page auxiliary blocks).
func collectODFMasterAux(doc *Document, stylesTree *ooxml.TreeNode) {
	if stylesTree == nil {
		return
	}
	seen := map[string]bool{}
	for _, mp := range stylesTree.Descendants("master-page") {
		for _, c := range mp.Children {
			var part string
			switch c.Name {
			case "header", "header-left":
				part = "header"
			case "footer", "footer-left":
				part = "footer"
			default:
				continue
			}
			var paras []string
			var walk func(*ooxml.TreeNode)
			walk = func(n *ooxml.TreeNode) {
				for _, ch := range n.Children {
					switch ch.Name {
					case "p", "h":
						if t := strings.TrimSpace(odfInlineText(ch)); t != "" {
							paras = append(paras, t)
						}
					case "table", "list":
						walk(ch)
					default:
						walk(ch)
					}
				}
			}
			walk(c)
			for _, text := range paras {
				key := part + "\x00" + text
				if seen[key] {
					continue
				}
				seen[key] = true
				id := doc.NewNode()
				n := doc.Node(id)
				n.Layer = LayerFurniture
				n.Type = LabelText
				n.Text = text
				n.Attrs = Attrs{"odf.part": part}
				doc.AddChild(doc.Root, id)
			}
		}
	}
}

// collectODFImages recursively collects xlink:href of draw:image inside the
// element (skipping footnotes/comments and thumbnails).
func (op *odfParse) collectODFImages(n *ooxml.TreeNode) []string {
	var out []string
	var walk func(*ooxml.TreeNode)
	walk = func(p *ooxml.TreeNode) {
		for _, c := range p.Children {
			switch c.Name {
			case "image":
				if href := strings.TrimSpace(c.Attr("href")); href != "" {
					out = append(out, href)
				}
			case "note", "annotation", "page-thumbnail":
				// skip images inside footnotes/comments and thumbnails
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// addPicture registers a draw:image reference as a media resource and creates a
// picture node: reads bytes from the package path into ResourceStore (when no
// store is injected, Media.Ref keeps the package path).
func (op *odfParse) addPicture(parent NodeID, rawHref string) {
	href := strings.TrimSpace(rawHref)
	if href == "" {
		return
	}
	if i := strings.IndexAny(href, "#?"); i >= 0 {
		href = href[:i]
	}
	if u, err := url.PathUnescape(href); err == nil {
		href = u
	}
	ref := archive.NormalizeName(href)
	if ref == "" {
		ref = href
	}
	idx, ok := op.media[ref]
	if !ok {
		idx = len(op.doc.Media)
		m := Media{Ref: ref}
		if data, err := op.z.Read(ref); err == nil {
			storeMedia(op.ctx, op.store, &m, ref, data)
		}
		op.media[ref] = idx
		op.doc.Media = append(op.doc.Media, m)
	}
	id := op.doc.NewNode()
	n := op.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: idx}
	op.doc.AddChild(parent, id)
}

// appendODFNotes extracts ODT text:note footnotes/endnotes and office:annotation
// comments in document order into the notes layer (inline body text already
// skips note/annotation; matching the DOCX footnote/comment projection convention).
func appendODFNotes(doc *Document, root *ooxml.TreeNode) {
	if root == nil {
		return
	}
	var walk func(*ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		for _, c := range n.Children {
			if c.Name == "note" {
				appendODFNote(doc, c)
				continue
			}
			if c.Name == "annotation" {
				appendODFAnnotation(doc, c)
				continue
			}
			walk(c)
		}
	}
	walk(root)
}

// appendODFAnnotation appends the paragraph text of an office:annotation as a
// notes-layer node (metadata elements like dc:creator/dc:date produce nothing).
func appendODFAnnotation(doc *Document, ann *ooxml.TreeNode) {
	var parts []string
	var walk func(*ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		for _, c := range n.Children {
			switch c.Name {
			case "p", "h":
				if t := strings.TrimSpace(odfInlineText(c)); t != "" {
					parts = append(parts, t)
				}
			case "note":
			default:
				walk(c)
			}
		}
	}
	walk(ann)
	if len(parts) == 0 {
		return
	}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer = LayerNotes
	n.Type = LabelText
	n.Text = strings.Join(parts, "\n")
	n.Attrs = Attrs{"odf.part": "annotation"}
	doc.AddChild(doc.Root, id)
}

// inlineODFEmbeddedMath recursively preprocesses the tree: replaces a formula
// subdocument (Object N/content.xml, containing math:math) referenced by
// draw:frame/draw:object inline with a math node so odfInlineText/odfOnlyMath
// uniformly produce LaTeX.
func inlineODFEmbeddedMath(z *archive.Package, n *ooxml.TreeNode) {
	if n == nil {
		return
	}
	for i := 0; i < len(n.Children); i++ {
		c := n.Children[i]
		if c.Name == "frame" || c.Name == "object" {
			if m := resolveODFObjectMath(z, c); m != nil {
				n.Children[i] = m
				for j := range n.Content {
					if n.Content[j].Node == c {
						n.Content[j].Node = m
					}
				}
				continue
			}
		}
		inlineODFEmbeddedMath(z, c)
	}
}

// resolveODFObjectMath resolves draw:object xlink:href inside frame/object, reads
// the target object part ("<object dir>/content.xml"), and returns its math:math subtree.
func resolveODFObjectMath(z *archive.Package, node *ooxml.TreeNode) *ooxml.TreeNode {
	tree := resolveODFObjectContent(z, node)
	if tree == nil {
		return nil
	}
	if tree.Name == "math" {
		return tree
	}
	return findDescendantByName(tree, "math")
}

// findDescendantByName finds a descendant with the given Local name depth-first (excluding self).
func findDescendantByName(n *ooxml.TreeNode, name string) *ooxml.TreeNode {
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
		if r := findDescendantByName(c, name); r != nil {
			return r
		}
	}
	return nil
}

// odfOnlyMath reports whether the paragraph contains only a single math child
// element (no other text/elements), returning its LaTeX if so (matching
// DocVortex pure-formula paragraph -> formula block).
func odfOnlyMath(n *ooxml.TreeNode) string {
	var mathNode *ooxml.TreeNode
	for _, seg := range n.Content {
		if seg.Node == nil {
			if strings.TrimSpace(seg.Text) != "" {
				return ""
			}
			continue
		}
		if mathNode != nil || seg.Node.Name != "math" {
			return ""
		}
		mathNode = seg.Node
	}
	if mathNode == nil {
		return ""
	}
	return mathml.ToLaTeX(mathNode)
}

func (op *odfParse) odtAddFormulaNode(parent NodeID, latex string) {
	id := op.doc.NewNode()
	n := op.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelFormula
	n.Text = latex
	op.doc.AddChild(parent, id)
}

// appendODFNote appends the note-body paragraph text of a text:note as a notes-layer node.
func appendODFNote(doc *Document, note *ooxml.TreeNode) {
	kind := strings.ToLower(strings.TrimSpace(note.Attr("note-class")))
	if kind == "" {
		kind = "footnote"
	}
	body := findODFChild(note, "note-body")
	if body == nil {
		return
	}
	var parts []string
	var walk func(*ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		for _, c := range n.Children {
			switch c.Name {
			case "p", "h":
				if t := strings.TrimSpace(odfInlineText(c)); t != "" {
					parts = append(parts, t)
				}
			case "note":
			default:
				walk(c)
			}
		}
	}
	walk(body)
	if len(parts) == 0 {
		return
	}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer = LayerNotes
	n.Type = LabelText
	n.Text = strings.Join(parts, "\n")
	n.Attrs = Attrs{"odf.part": kind}
	doc.AddChild(doc.Root, id)
}

// odfLenToPt converts an ODF length value ("21.001cm", "8.5in", "215.9mm",
// "700pt", "12pc", "100px") to points.
func odfLenToPt(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	i := 0
	for i < len(v) && (v[i] == '.' || v[i] == '-' || v[i] == '+' || (v[i] >= '0' && v[i] <= '9')) {
		i++
	}
	f, err := strconv.ParseFloat(v[:i], 64)
	if err != nil {
		return 0, false
	}
	switch strings.ToLower(strings.TrimSpace(v[i:])) {
	case "cm":
		return f * 72 / 2.54, true
	case "mm":
		return f * 72 / 25.4, true
	case "in":
		return f * 72, true
	case "pt":
		return f, true
	case "pc":
		return f * 12, true
	case "px":
		return f * 0.75, true
	}
	return 0, false
}

// collectODFPageLayouts collects style:page-layout geometry by name (page
// width/height in pt; landscape orientations keep the declared dimensions).
func collectODFPageLayouts(root *ooxml.TreeNode, out map[string]Page) {
	if root == nil {
		return
	}
	for _, pl := range root.Descendants("page-layout") {
		name := pl.Attr("name")
		if name == "" || out[name].Width > 0 {
			continue
		}
		pr := pl.Child("page-layout-properties")
		if pr == nil {
			continue
		}
		w, okW := odfLenToPt(pr.Attr("page-width"))
		h, okH := odfLenToPt(pr.Attr("page-height"))
		if !okW || !okH {
			continue
		}
		out[name] = Page{Width: w, Height: h}
	}
}

// odfMasterPage is one style:master-page entry with its resolved geometry.
type odfMasterPage struct {
	name string
	page Page
}

// collectODFMasterPages collects style:master-page entries in document order,
// resolving each to its page layout (zero-size page when the layout is
// missing, matching generators that reference undeclared layouts).
func collectODFMasterPages(root *ooxml.TreeNode, layouts map[string]Page, out *[]odfMasterPage) {
	if root == nil || out == nil {
		return
	}
	for _, mp := range root.Descendants("master-page") {
		name := mp.Attr("name")
		if name == "" {
			continue
		}
		*out = append(*out, odfMasterPage{name: name, page: layouts[mp.Attr("page-layout-name")]})
	}
}
