package owl

import (
	"context"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/mathml"
	"github.com/3th1nk/owl/internal/ooxml"
)

// odfParse 持有单次 ODF 解析的上下文：容器、样式与媒体登记。
type odfParse struct {
	ctx         context.Context
	doc         *Document
	z           *zipPackage
	store       ResourceStore
	styles      *odfStyles
	listStyles  map[string]bool
	styleLevels map[string]int
	media       map[string]int // 包内路径 → Media 下标（同图多处引用共享条目）
}

// odfTextProps 为可继承的段落/文本样式属性（三态：Set 标记显式声明）。
type odfTextProps struct {
	bold, italic       bool
	boldSet, italicSet bool
	fontName           string
	fontSize           float64 // 单位 pt
}

// mergeFrom 用后应用者 q 的显式属性覆盖当前值。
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
	return p
}

// toStyle 转成 IR 的 Style；无任何属性时返回 nil。
func (p odfTextProps) toStyle() *Style {
	if !p.boldSet && !p.italicSet && p.fontName == "" && p.fontSize == 0 {
		return nil
	}
	st := &Style{FontName: p.fontName, FontSize: p.fontSize}
	if p.boldSet {
		st.Bold = p.bold
	}
	if p.italicSet {
		st.Italic = p.italic
	}
	return st
}

// odfStyleDef 为单个 ODF 样式定义（按 family 区分）。
type odfStyleDef struct {
	parent       string
	text         odfTextProps
	tableDisplay *bool // table 样式 display 开关，nil 未声明
	pageVisible  *bool // drawing-page 样式 visibility 开关，nil 未声明
}

// odfStyles 汇总 content.xml/styles.xml 的样式定义并解析继承链。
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

// collectODFStyles 收集 style:style（含文本属性与表格 display）与
// style:default-style。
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

// parseODFTextProps 解析 style:text-properties。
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

// parseODFSizePt 把 ODF 长度转为 pt（支持 pt/px/cm/mm/in/pc）。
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
		return v // 无单位按 pt 处理
	}
	return 0
}

// textProps 沿 parent-style-name 链解析指定 family/name 的文本属性。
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

// paraStyle 计算 ODT 段落的节点级样式：段落样式属性叠加首个带样式
// 且含文本的行内 span 样式（IR 的 Style 是节点级，无法表达 run 级）。
func (s *odfStyles) paraStyle(p *ooxml.TreeNode) *Style {
	if s == nil || p == nil {
		return nil
	}
	props := s.textProps("paragraph", p.Attr("style-name"))
	if span := firstODFTextSpanStyle(p); span != "" {
		props = props.mergeFrom(s.textProps("text", span))
	}
	return props.toStyle()
}

// firstODFTextSpanStyle 按文档序返回首个带样式且有文本的 text:span 样式名。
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

// cellStyle 计算 ODF 表格单元格的字体样式（取首个段落）。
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

// tableVisible 判断表格是否可见：表格元素自身 table:display="false"
// 或 table family 样式链声明 display=false 视为隐藏。
func (op *odfParse) tableVisible(tbl *ooxml.TreeNode) bool {
	if tbl == nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(tbl.Attr("display")), "false") {
		return false
	}
	return op.styles.tableVisible(tbl.Attr("style-name"))
}

// tableVisible 沿 table 样式继承链解析 display 开关（缺省可见）。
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

// pageVisible 判断 ODP 页是否可见：页元素自身 presentation:visibility
// 或 drawing-page 样式链声明 hidden 视为隐藏页（对齐 DocVortex）。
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

// odfLinks 收集元素内 text:a 的 xlink:href（按文档序，去重）。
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

// addODFLinks 给节点挂载 odf.links 属性。
func addODFLinks(doc *Document, id NodeID, links []string) {
	links = dedupeStrings(links)
	if len(links) == 0 {
		return
	}
	n := doc.Node(id)
	if n == nil {
		return
	}
	if n.Attrs == nil {
		n.Attrs = Attrs{}
	}
	n.Attrs["odf.links"] = links
}

// dedupeStrings 按首次出现顺序去重并剔除空串。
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

// collectODFMasterAux 从 styles.xml 的 master-page 提取页眉/页脚段落，
// 投影为家具层节点（对齐 DocVortex master-page 辅助块）。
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

// collectODFImages 递归收集元素内 draw:image 的 xlink:href（跳过脚注/
// 批注与缩略图）。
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
				// 跳过脚注/批注与缩略图中的图片
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// addPicture 把 draw:image 的引用登记为媒体资源并建图片节点：包内路径
// 读取字节写 ResourceStore（未注入存储时 Media.Ref 保持包内路径）。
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
	ref := normalizeZipName(href)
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

// appendODFNotes 按文档序提取 ODT 的 text:note 脚注/尾注与
// office:annotation 批注到备注层（正文行内文本已跳过 note/annotation；
// 对齐 DOCX 的脚注/批注投影口径）。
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

// appendODFAnnotation 把一个 office:annotation 的段落文本追加为备注层节点
// （dc:creator/dc:date 等元数据元素不产出）。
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

// inlineODFEmbeddedMath 递归预处理：把 draw:frame/draw:object 指向的公式
// 子文档（Object N/content.xml，含 math:math）内联替换为 math 节点，使
// odfInlineText/odfOnlyMath 统一产出 LaTeX。
func inlineODFEmbeddedMath(z *zipPackage, n *ooxml.TreeNode) {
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

// resolveODFObjectMath 解析 frame/object 内的 draw:object xlink:href，读取
// 目标对象部件（"<对象目录>/content.xml"）并返回其中的 math:math 子树。
func resolveODFObjectMath(z *zipPackage, node *ooxml.TreeNode) *ooxml.TreeNode {
	var obj *ooxml.TreeNode
	if node.Name == "object" {
		obj = node
	} else {
		obj = findODFElement(node, "object")
	}
	if obj == nil {
		return nil
	}
	href := strings.TrimSpace(obj.Attr("href"))
	if href == "" {
		return nil
	}
	if i := strings.IndexAny(href, "#?"); i >= 0 {
		href = href[:i]
	}
	if u, err := url.PathUnescape(href); err == nil {
		href = u
	}
	clean := normalizeZipName(href)
	if clean == "" {
		return nil
	}
	candidates := []string{
		normalizeZipName(path.Join(clean, "content.xml")),
		clean,
	}
	for _, p := range candidates {
		raw, err := z.Read(p)
		if err != nil {
			continue
		}
		tree, _ := ooxml.ParseTree(decodeXMLCharset(raw))
		if tree == nil {
			continue
		}
		if tree.Name == "math" {
			return tree
		}
		if m := findDescendantByName(tree, "math"); m != nil {
			return m
		}
	}
	return nil
}

// findDescendantByName 深度优先查找指定 Local 名后代（不含自身）。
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

// odfOnlyMath 报告段落是否仅含一个 math 子元素（无其它文本/元素），
// 是则返回其 LaTeX（对齐 DocVortex 纯公式段落 → 公式块）。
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

// appendODFNote 把一个 text:note 的 note-body 段落文本追加为 notes 层节点。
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
