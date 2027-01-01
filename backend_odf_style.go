package owl

import (
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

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
