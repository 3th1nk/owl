package owl

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/mathml"
	"github.com/3th1nk/owl/internal/ooxml"
)

// parseODF 解析 OpenDocument（ODT/ODS/ODP）输入：读取 content.xml（可选
// styles.xml 补充样式），按格式投影为 IR（含图片媒体、富文本样式、
// 脚注与隐藏表过滤）。
func parseODF(ctx context.Context, doc *Document, data []byte, format Format, store ResourceStore) error {
	z, err := openZipPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return err
	}
	contentData, err := z.Read("content.xml")
	if err != nil {
		return fmt.Errorf("odf: 读取 content.xml 失败: %w", err)
	}
	contentTree, err := ooxml.ParseTree(decodeXMLCharset(contentData))
	if err != nil && contentTree == nil {
		return fmt.Errorf("odf: content.xml 解析失败: %w", err)
	}
	// 先解析 draw:object 指向的公式子文档并内联为 math 节点，使段落/单元格
	// 文本抽取统一看到 MathML。
	inlineODFEmbeddedMath(z, contentTree)
	listStyles := map[string]bool{}     // 列表样式名 → 是否有序
	styleParents := map[string]string{} // 段落样式名 → 父样式名
	styles := newODFStyles()
	collectODFListStyles(contentTree, listStyles)
	collectODFStyleParents(contentTree, styleParents)
	collectODFStyles(contentTree, styles)
	var stylesTree *ooxml.TreeNode
	if stylesData, err := z.Read("styles.xml"); err == nil {
		if st, err := ooxml.ParseTree(decodeXMLCharset(stylesData)); st != nil {
			stylesTree = st
			collectODFListStyles(st, listStyles)
			collectODFStyleParents(st, styleParents)
			collectODFStyles(st, styles)
			_ = err
		}
	}
	op := &odfParse{
		ctx:         ctx,
		doc:         doc,
		z:           z,
		store:       store,
		styles:      styles,
		listStyles:  listStyles,
		styleLevels: resolveODFStyleLevels(styleParents),
		media:       map[string]int{},
	}
	body := findODFElement(contentTree, "body")
	if body == nil {
		return fmt.Errorf("odf: content.xml 无 office:body")
	}
	switch format {
	case FormatODT:
		text := findODFChild(body, "text")
		if text == nil {
			return fmt.Errorf("odt: 无 office:text 正文")
		}
		op.odtBlocks(text, doc.Root)
	case FormatODS:
		sheet := findODFChild(body, "spreadsheet")
		if sheet == nil {
			return fmt.Errorf("ods: 无 office:spreadsheet 正文")
		}
		if err := op.odsSheets(sheet); err != nil {
			return err
		}
	case FormatODP:
		pres := findODFChild(body, "presentation")
		if pres == nil {
			return fmt.Errorf("odp: 无 office:presentation 正文")
		}
		if err := op.odpSlides(pres); err != nil {
			return err
		}
	default:
		return fmt.Errorf("odf: 未知格式 %s", format)
	}
	if format == FormatODT {
		collectODFMasterAux(doc, stylesTree)
	}
	appendODFNotes(doc, contentTree)
	return nil
}

// findODFElement 深度优先查找首个指定 Local 名的元素。
func findODFElement(n *ooxml.TreeNode, name string) *ooxml.TreeNode {
	if n == nil {
		return nil
	}
	if n.Name == name {
		return n
	}
	for _, c := range n.Children {
		if r := findODFElement(c, name); r != nil {
			return r
		}
	}
	return nil
}

// findODFChild 返回直接子元素中首个指定名者。
func findODFChild(n *ooxml.TreeNode, name string) *ooxml.TreeNode {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// collectODFListStyles 收集 text:list-style 定义的有序性（level 1 的
// list-level-style-number 为有序，bullet/image 为无序）。
func collectODFListStyles(root *ooxml.TreeNode, out map[string]bool) {
	if root == nil {
		return
	}
	for _, ls := range root.Descendants("list-style") {
		name := ls.Attr("name")
		if name == "" {
			continue
		}
		for _, c := range ls.Children {
			switch c.Name {
			case "list-level-style-number":
				if lv := c.Attr("level"); lv == "" || lv == "1" {
					out[name] = true
					goto next
				}
			case "list-level-style-bullet", "list-level-style-image":
				if lv := c.Attr("level"); lv == "" || lv == "1" {
					out[name] = false
					goto next
				}
			}
		}
	next:
	}
}

// collectODFStyleParents 收集段落样式继承关系（style:style family=paragraph）。
func collectODFStyleParents(root *ooxml.TreeNode, out map[string]string) {
	if root == nil {
		return
	}
	for _, st := range root.Descendants("style") {
		if st.Attr("family") != "paragraph" {
			continue
		}
		name := st.Attr("name")
		parent := st.Attr("parent-style-name")
		if name != "" && parent != "" {
			out[name] = parent
		}
	}
}

// resolveODFStyleLevels 沿 parent-style-name 链把段落样式解析为标题层级。
func resolveODFStyleLevels(parents map[string]string) map[string]int {
	out := map[string]int{}
	for name := range parents {
		cur := name
		seen := map[string]bool{}
		for cur != "" && !seen[cur] {
			seen[cur] = true
			if lv := odfStyleHeadingLevel(cur); lv > 0 {
				out[name] = lv
				break
			}
			cur = parents[cur]
		}
	}
	return out
}

// odfStyleHeadingLevel 从 ODF 样式名推断标题层级（Heading_20_N /
// "Heading N" / Title）。
func odfStyleHeadingLevel(style string) int {
	if style == "" {
		return 0
	}
	s := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(style, "_20_", " ")))
	if s == "title" {
		return 1
	}
	if !strings.HasPrefix(s, "heading") {
		return 0
	}
	rest := strings.TrimSpace(strings.TrimPrefix(s, "heading"))
	rest = strings.TrimLeft(rest, "_ -")
	if rest == "" {
		return 1
	}
	if n, err := strconv.Atoi(rest); err == nil && n >= 1 && n <= 9 {
		return n
	}
	return 0
}

// odfInlineText 提取段落/单元格内行内元素文本（text:s 重复空格、tab、
// line-break；note/annotation/frame 跳过）。按 TreeNode.Content 的混合
// 内容顺序拼接，保证 text:s/text:tab 落在正确位置。
func odfInlineText(n *ooxml.TreeNode) string {
	var b strings.Builder
	var walk func(*ooxml.TreeNode)
	walk = func(p *ooxml.TreeNode) {
		for _, seg := range p.Content {
			c := seg.Node
			if c == nil {
				b.WriteString(seg.Text)
				continue
			}
			switch c.Name {
			case "s":
				count := 1
				if v, err := strconv.Atoi(c.Attr("c")); err == nil && v > 0 {
					count = v
				}
				if count > 4096 {
					count = 4096
				}
				b.WriteString(strings.Repeat(" ", count))
			case "tab":
				b.WriteByte('\t')
			case "line-break":
				b.WriteByte('\n')
			case "math":
				if latex := mathml.ToLaTeX(c); latex != "" {
					b.WriteByte('$')
					b.WriteString(latex)
					b.WriteByte('$')
				}
			case "soft-page-break", "note", "annotation", "frame", "image", "drawing", "bookmark", "bookmark-start", "bookmark-end", "reference-mark", "reference-mark-start", "reference-mark-end":
				// 跳过脚注/批注/图形与标记元素
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return b.String()
}

// odtBlocks 把块级元素投影到 parent（含段落样式、行内图片与隐藏表过滤）。
func (op *odfParse) odtBlocks(n *ooxml.TreeNode, parent NodeID) {
	for _, c := range n.Children {
		switch c.Name {
		case "p":
			if latex := odfOnlyMath(c); latex != "" {
				op.odtAddFormulaNode(parent, latex)
				continue
			}
			text := strings.TrimSpace(odfInlineText(c))
			imgs := op.collectODFImages(c)
			if text == "" && len(imgs) == 0 {
				continue
			}
			level := odfStyleLevel(c.Attr("style-name"), op.styleLevels)
			id := op.odtAddTextNode(parent, text, level, op.styles.paraStyle(c))
			addODFLinks(op.doc, id, odfLinks(c))
			for _, href := range imgs {
				op.addPicture(id, href)
			}
		case "h":
			if latex := odfOnlyMath(c); latex != "" {
				op.odtAddFormulaNode(parent, latex)
				continue
			}
			text := strings.TrimSpace(odfInlineText(c))
			imgs := op.collectODFImages(c)
			if text == "" && len(imgs) == 0 {
				continue
			}
			level := 1
			if v, err := strconv.Atoi(c.Attr("outline-level")); err == nil && v >= 1 && v <= 9 {
				level = v
			} else if l := odfStyleLevel(c.Attr("style-name"), op.styleLevels); l > 0 {
				level = l
			}
			id := op.odtAddTextNode(parent, text, level, op.styles.paraStyle(c))
			addODFLinks(op.doc, id, odfLinks(c))
			for _, href := range imgs {
				op.addPicture(id, href)
			}
		case "list":
			op.odtList(c, parent)
		case "table":
			if !op.tableVisible(c) {
				continue
			}
			if td := op.odfTable(c, false); td != nil {
				id := op.doc.NewNode()
				node := op.doc.Node(id)
				node.Layer = LayerBody
				node.Type = LabelTable
				node.Table = td
				op.doc.AddChild(parent, id)
				// 表格单元格内锚定的图片不挂在 Cell 上，附在表格节点后保留。
				for _, href := range op.collectODFImages(c) {
					op.addPicture(parent, href)
				}
			}
		case "frame":
			if td := op.odfChartTable(c); td != nil {
				op.odfAddChartTable(parent, td)
			}
			for _, href := range op.collectODFImages(c) {
				op.addPicture(parent, href)
			}
		case "section", "index-body", "table-of-content", "alphabetical-index", "bibliography", "illustration-index", "user-index", "object-index":
			op.odtBlocks(c, parent)
		}
	}
}

// odfStyleLevel 解析样式名或其继承链对应的标题层级。
func odfStyleLevel(style string, levels map[string]int) int {
	if style == "" {
		return 0
	}
	if lv := odfStyleHeadingLevel(style); lv > 0 {
		return lv
	}
	return levels[style]
}

func (op *odfParse) odtAddTextNode(parent NodeID, text string, level int, style *Style) NodeID {
	id := op.doc.NewNode()
	n := op.doc.Node(id)
	n.Layer = LayerBody
	if level > 0 {
		if level == 1 {
			n.Type = LabelTitle
		} else {
			n.Type = LabelSectionHeader
		}
		n.Level = level
	} else {
		n.Type = LabelText
	}
	n.Text = text
	n.Style = style
	op.doc.AddChild(parent, id)
	return id
}

// odtList 投影 ODF 列表：列表容器 + 列表项（可嵌套子列表）。
func (op *odfParse) odtList(n *ooxml.TreeNode, parent NodeID) {
	ordered := false
	if st := n.Attr("style-name"); st != "" {
		if v, ok := op.listStyles[st]; ok {
			ordered = v
		}
	} else {
		ordered = true // 缺省编号列表
	}
	id := op.doc.NewNode()
	g := op.doc.Node(id)
	g.Layer = LayerBody
	g.Type = LabelGroup
	g.Group = &Group{Kind: GroupList}
	g.Attrs = Attrs{"odf.ordered": ordered}
	op.doc.AddChild(parent, id)

	for _, item := range n.Children {
		if item.Name != "list-item" && item.Name != "list-header" {
			continue
		}
		var paras []string
		var style *Style
		var links []string
		for _, child := range item.Children {
			if child.Name == "p" {
				if style == nil {
					style = op.styles.paraStyle(child)
				}
				if t := strings.TrimSpace(odfInlineText(child)); t != "" {
					paras = append(paras, t)
				}
				links = append(links, odfLinks(child)...)
			}
		}
		// 列表项即使无直接段落（仅嵌套子列表）也保留容器关系。
		itemID := op.doc.NewNode()
		it := op.doc.Node(itemID)
		it.Layer = LayerBody
		it.Type = LabelListItem
		it.Text = strings.Join(paras, "\n")
		it.Style = style
		op.doc.AddChild(id, itemID)
		if len(links) > 0 {
			it.Attrs = Attrs{"odf.links": dedupeStrings(links)}
		}
		for _, child := range item.Children {
			if child.Name == "list" {
				op.odtList(child, itemID)
			}
		}
	}
}

// odfCellInfo 为构建表格行时的单元格数据与类型线索。
type odfCellInfo struct {
	cell    Cell
	isValue bool // 数值/日期等非文本值（ODS 表头启发式用）
}

// odfTable 解析 ODF 表格：行/单元格/重复与跨度，覆盖格子作零值占位
// （网格对齐）；表头来自 table-header-rows 或单元格标题样式；单元格
// 字体样式来自首个段落的文本样式。
func (op *odfParse) odfTable(tbl *ooxml.TreeNode, ods bool) *TableData {
	var rows [][]odfCellInfo
	addRow := func(rowNode *ooxml.TreeNode, headerRow bool) {
		var row []odfCellInfo
		pendingEmpty := 0
		flushEmpty := func() {
			if pendingEmpty > 0 && len(row) < 4096 {
				if len(row)+pendingEmpty > 4096 {
					pendingEmpty = 4096 - len(row)
				}
				for i := 0; i < pendingEmpty; i++ {
					row = append(row, odfCellInfo{})
				}
			}
			pendingEmpty = 0
		}
		for _, cellNode := range rowNode.Children {
			if cellNode.Name != "table-cell" && cellNode.Name != "covered-table-cell" {
				continue
			}
			rep := 1
			if v, err := strconv.Atoi(cellNode.Attr("number-columns-repeated")); err == nil && v > 0 {
				rep = v
			}
			if cellNode.Name == "covered-table-cell" {
				// 覆盖格：显式零值占位（网格对齐）；重复覆盖格同样补齐。
				flushEmpty()
				for k := 0; k < rep && len(row) < 4096; k++ {
					row = append(row, odfCellInfo{})
				}
				continue
			}
			text := odfCellText(cellNode)
			colSpan := 1
			if v, err := strconv.Atoi(cellNode.Attr("number-columns-spanned")); err == nil && v > 1 {
				colSpan = v
			}
			rowSpan := 0
			if v, err := strconv.Atoi(cellNode.Attr("number-rows-spanned")); err == nil && v > 1 {
				rowSpan = v
			}
			vt := strings.ToLower(cellNode.Attr("value-type"))
			isValue := odtIsValueType(vt)
			header := headerRow || odtCellHeadingStyle(cellNode)
			if text == "" && colSpan == 1 && rowSpan == 0 && !header {
				pendingEmpty += rep
				continue
			}
			style := op.styles.cellStyle(cellNode)
			var cellAttrs Attrs
			if links := odfLinks(cellNode); len(links) > 0 {
				cellAttrs = Attrs{"odf.links": dedupeStrings(links)}
			}
			flushEmpty()
			for k := 0; k < rep && len(row) < 4096; k++ {
				c := Cell{Text: text, ColSpan: colSpan, RowSpan: rowSpan, Header: header, Style: style, Attrs: cellAttrs}
				row = append(row, odfCellInfo{cell: c, isValue: isValue})
			}
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	}
	var walkRows func(*ooxml.TreeNode, bool)
	walkRows = func(n *ooxml.TreeNode, header bool) {
		for _, c := range n.Children {
			switch c.Name {
			case "table-row":
				rep := 1
				if v, err := strconv.Atoi(c.Attr("number-rows-repeated")); err == nil && v > 1 {
					rep = v
				}
				before := len(rows)
				addRow(c, header)
				if len(rows) > before && rep > 1 {
					// 重复行：保留内容行（封顶防病态膨胀）。
					if rep > 1024 {
						rep = 1024
					}
					base := rows[before]
					for i := 1; i < rep; i++ {
						cp := make([]odfCellInfo, len(base))
						copy(cp, base)
						rows = append(rows, cp)
					}
				}
			case "table-header-rows":
				walkRows(c, true)
			case "table-row-group", "table-rows", "table-header-columns":
				walkRows(c, header)
			}
		}
	}
	walkRows(tbl, false)
	if len(rows) == 0 {
		return nil
	}
	td := &TableData{Cells: make([][]Cell, len(rows)), Rows: len(rows)}
	for i, r := range rows {
		td.Cells[i] = make([]Cell, len(r))
		for j, ci := range r {
			td.Cells[i][j] = ci.cell
		}
		if len(r) > td.Cols {
			td.Cols = len(r)
		}
	}
	if ods {
		// 表头启发式（对齐 XLSX）：首行无值类型单元格且非空时标记表头。
		first := rows[0]
		hasText, hasValue := false, false
		for _, ci := range first {
			if ci.cell.Text != "" {
				hasText = true
			}
			if ci.isValue {
				hasValue = true
			}
		}
		if hasText && !hasValue && len(rows) > 1 {
			for j := range td.Cells[0] {
				if td.Cells[0][j].Text != "" {
					td.Cells[0][j].Header = true
				}
			}
		}
	}
	return td
}

func odtIsValueType(vt string) bool {
	switch vt {
	case "float", "percentage", "currency", "date", "time", "boolean":
		return true
	}
	return false
}

func odtCellHeadingStyle(cellNode *ooxml.TreeNode) bool {
	for _, p := range cellNode.Children {
		if p.Name == "p" || p.Name == "h" {
			if odfStyleHeadingLevel(p.Attr("style-name")) > 0 || p.Name == "h" {
				return true
			}
			if strings.Contains(strings.ToLower(strings.ReplaceAll(p.Attr("style-name"), "_20_", " ")), "heading") {
				return true
			}
		}
	}
	return false
}

// odfCellText 提取单元格文本（多段落以换行连接）；无 text:p 时按
// value-type 回退到 office:value / *-value 属性。
func odfCellText(cellNode *ooxml.TreeNode) string {
	var paras []string
	for _, c := range cellNode.Children {
		if c.Name == "p" || c.Name == "h" {
			if t := strings.TrimSpace(odfInlineText(c)); t != "" {
				paras = append(paras, t)
			}
		}
	}
	if len(paras) > 0 {
		return strings.Join(paras, "\n")
	}
	if v := cellNode.Attr("value"); v != "" {
		return v
	}
	for _, k := range []string{"string-value", "date-value", "time-value", "boolean-value", "formula"} {
		if v := cellNode.Attr(k); v != "" {
			if k == "formula" {
				continue
			}
			return v
		}
	}
	return ""
}

// odsSheets 投影 ODS 工作表：每个 table:table 一个 sheet 容器 + 表格节点；
// 隐藏表（table:display="false" 或表格样式 display=false）不产出。
func (op *odfParse) odsSheets(sheet *ooxml.TreeNode) error {
	for _, tbl := range sheet.Children {
		if err := ctxErr(op.ctx); err != nil {
			return err
		}
		if tbl.Name != "table" {
			continue
		}
		if !op.tableVisible(tbl) {
			continue
		}
		td := op.odfTable(tbl, true)
		if td == nil {
			continue
		}
		name := tbl.Attr("name")
		groupID := op.doc.NewNode()
		g := op.doc.Node(groupID)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupSheet, Label: name}
		g.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorSheet, Value: name}}}}
		op.doc.AddChild(op.doc.Root, groupID)

		tableID := op.doc.NewNode()
		t := op.doc.Node(tableID)
		t.Layer = LayerBody
		t.Type = LabelTable
		t.Table = td
		op.doc.AddChild(groupID, tableID)
		op.odsCellCharts(tbl, groupID)
		for _, shapes := range tbl.ChildrenOf("shapes") {
			for _, href := range op.collectODFImages(shapes) {
				op.addPicture(groupID, href)
			}
		}
	}
	return nil
}

// odpSlides 投影 ODP 幻灯片：每页一个 slide 容器，标题占位符产 title，
// outline 占位符按列表项投影，备注进 notes 层。
func (op *odfParse) odpSlides(pres *ooxml.TreeNode) error {
	idx := 0
	for _, page := range pres.Children {
		if page.Name != "page" {
			continue
		}
		if !op.pageVisible(page) {
			continue // 隐藏页不产出（对齐 DocVortex）
		}
		if err := ctxErr(op.ctx); err != nil {
			return err
		}
		idx++
		label := page.Attr("name")
		if label == "" {
			label = "slide-" + strconv.Itoa(idx)
		}
		groupID := op.doc.NewNode()
		g := op.doc.Node(groupID)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupSlide, Label: label}
		g.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "slide:" + strconv.Itoa(idx)}}}}
		op.doc.AddChild(op.doc.Root, groupID)
		for _, child := range page.Children {
			op.odpNode(child, groupID, "")
		}
		op.addPageImages(page, groupID)
	}
	return nil
}

// addPageImages 收集幻灯片页内的图片（跳过备注与缩略图），附加到 slide 容器。
func (op *odfParse) addPageImages(page *ooxml.TreeNode, group NodeID) {
	var walk func(*ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		if n.Name == "notes" || n.Name == "page-thumbnail" {
			return // 备注与缩略图不产出图片
		}
		for _, c := range n.Children {
			if c.Name == "image" {
				if href := c.Attr("href"); href != "" {
					op.addPicture(group, href)
				}
				continue
			}
			walk(c)
		}
	}
	for _, c := range page.Children {
		walk(c)
	}
}

// odpNode 递归处理幻灯片页内元素。class 为继承的占位符语义
// （title/outline/notes 等）。
func (op *odfParse) odpNode(n *ooxml.TreeNode, parent NodeID, class string) {
	if n == nil {
		return
	}
	switch n.Name {
	case "notes":
		for _, c := range n.Children {
			op.odpNode(c, parent, "notes")
		}
		return
	case "frame", "custom-shape", "rect", "ellipse", "line", "polygon", "polyline", "connector", "caption", "measure", "page-thumbnail", "path":
		cls := n.Attr("class")
		if class == "notes" && cls == "" {
			cls = "notes"
		}
		if cls == "page-number" || cls == "footer" || cls == "date" || cls == "header" || n.Name == "page-thumbnail" {
			return
		}
		if n.Name == "frame" || n.Name == "custom-shape" || n.Name == "caption" {
			op.odpFrame(n, parent, cls)
			return
		}
		// 其他形状容器：递归子节点
		for _, c := range n.Children {
			op.odpNode(c, parent, cls)
		}
		return
	case "g", "group", "page":
		for _, c := range n.Children {
			op.odpNode(c, parent, class)
		}
		return
	case "text-box":
		// 无 frame 包裹的文本框：直接按段落投影
		op.odpTextContainer(n, parent, class)
		return
	case "p":
		// 直接出现的段落（少见）
		op.odpTextContainer(n, parent, class)
		return
	}
}

// odpPara 为幻灯片内一个段落：文本、节点级样式与链接目标。
type odpPara struct {
	text  string
	style *Style
	links []string
}

// odpFrame 处理 draw:frame：按占位符 class 投影标题/列表/正文/备注，
// 内部还可能包含表格与列表。
func (op *odfParse) odpFrame(frame *ooxml.TreeNode, parent NodeID, class string) {
	// 先收集 frame 内（含 text-box）段落/列表/表格；图表对象投影为数据表。
	if td := op.odfChartTable(frame); td != nil {
		op.odfAddChartTable(parent, td)
	}
	title := class == "title"
	notes := class == "notes"
	var paras []odpPara
	for _, c := range frame.Children {
		switch c.Name {
		case "text-box":
			if notes {
				op.odpTextContainer(c, parent, "notes")
				continue
			}
			if class == "outline" {
				op.odpOutline(c, parent)
				continue
			}
			paras = append(paras, op.odpParagraphs(c)...)
		case "table":
			if td := op.odfTable(c, false); td != nil {
				id := op.doc.NewNode()
				tn := op.doc.Node(id)
				tn.Layer = LayerBody
				tn.Type = LabelTable
				tn.Table = td
				op.doc.AddChild(parent, id)
			}
		case "image", "page-thumbnail":
		default:
			if c.Name == "p" || c.Name == "h" {
				paras = append(paras, op.odpPara(c))
			} else {
				op.odpNode(c, parent, class)
			}
		}
	}
	for _, t := range paras {
		if t.text == "" {
			continue
		}
		id := op.doc.NewNode()
		node := op.doc.Node(id)
		node.Layer = LayerBody
		if title {
			node.Type = LabelTitle
			node.Level = 1
		} else {
			node.Type = LabelText
		}
		if notes {
			node.Layer = LayerNotes
			node.Attrs = Attrs{"odp.notes": true}
		}
		node.Text = t.text
		node.Style = t.style
		op.doc.AddChild(parent, id)
		addODFLinks(op.doc, id, t.links)
	}
}

// odpPara 把单个 text:p/h 转为段落项。
func (op *odfParse) odpPara(n *ooxml.TreeNode) odpPara {
	return odpPara{
		text:  strings.TrimSpace(odfInlineText(n)),
		style: op.styles.paraStyle(n),
		links: odfLinks(n),
	}
}

// odpTextContainer 处理 text-box 或直接 text:p：段落输出（notes 层
// 或普通正文）。
func (op *odfParse) odpTextContainer(n *ooxml.TreeNode, parent NodeID, class string) {
	if n.Name == "p" || n.Name == "h" {
		item := op.odpPara(n)
		if item.text == "" {
			return
		}
		id := op.doc.NewNode()
		node := op.doc.Node(id)
		node.Layer = LayerBody
		if class == "notes" {
			node.Layer = LayerNotes
			node.Attrs = Attrs{"odp.notes": true}
		}
		node.Type = LabelText
		node.Text = item.text
		node.Style = item.style
		op.doc.AddChild(parent, id)
		addODFLinks(op.doc, id, item.links)
		return
	}
	for _, t := range op.odpParagraphs(n) {
		if t.text == "" {
			continue
		}
		id := op.doc.NewNode()
		node := op.doc.Node(id)
		node.Layer = LayerBody
		if class == "notes" {
			node.Layer = LayerNotes
			node.Attrs = Attrs{"odp.notes": true}
		}
		node.Type = LabelText
		node.Text = t.text
		node.Style = t.style
		op.doc.AddChild(parent, id)
		addODFLinks(op.doc, id, t.links)
	}
	for _, c := range n.Children {
		switch c.Name {
		case "list":
			op.odtList(c, parent)
		case "table":
			if td := op.odfTable(c, false); td != nil {
				id := op.doc.NewNode()
				tn := op.doc.Node(id)
				tn.Layer = LayerBody
				tn.Type = LabelTable
				tn.Table = td
				op.doc.AddChild(parent, id)
			}
		}
	}
}

// odpParagraphs 收集子树内全部 text:p/h（不含表格/列表内部），
// 同时解析段落样式与链接。
func (op *odfParse) odpParagraphs(n *ooxml.TreeNode) []odpPara {
	var out []odpPara
	var walk func(*ooxml.TreeNode)
	walk = func(p *ooxml.TreeNode) {
		for _, c := range p.Children {
			switch c.Name {
			case "p", "h":
				if item := op.odpPara(c); item.text != "" {
					out = append(out, item)
				}
			case "table", "list":
				// 由调用方单独处理
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// odpOutline 处理 outline 占位符：每个段落/列表项投影为无序列表项。
func (op *odfParse) odpOutline(n *ooxml.TreeNode, parent NodeID) {
	// 先看显式 text:list，没有则把段落当列表项。
	for _, c := range n.Children {
		if c.Name == "list" {
			op.odtList(c, parent)
			return
		}
	}
	items := op.odpParagraphs(n)
	if len(items) == 0 {
		return
	}
	id := op.doc.NewNode()
	g := op.doc.Node(id)
	g.Layer = LayerBody
	g.Type = LabelGroup
	g.Group = &Group{Kind: GroupList}
	g.Attrs = Attrs{"odf.ordered": false}
	op.doc.AddChild(parent, id)
	for _, t := range items {
		itemID := op.doc.NewNode()
		it := op.doc.Node(itemID)
		it.Layer = LayerBody
		it.Type = LabelListItem
		it.Text = t.text
		it.Style = t.style
		op.doc.AddChild(id, itemID)
		addODFLinks(op.doc, itemID, t.links)
	}
}
