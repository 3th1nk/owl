package owl

import (
	"context"
	"fmt"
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

// parseODF parses OpenDocument (ODT/ODS/ODP) input: reads content.xml (optionally
// styles.xml for extra styles) and projects it to IR by format (including image
// media, rich-text styles, footnotes, and hidden table filtering).
func parseODF(ctx context.Context, doc *Document, data []byte, format Format, opts parseOptions) error {
	z, err := archive.OpenPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return err
	}
	contentData, err := z.Read("content.xml")
	if err != nil {
		return fmt.Errorf("odf: read content.xml: %w", err)
	}
	contentTree, err := ooxml.ParseTreeCtx(ctx, decodeXMLCharset(contentData))
	if err != nil {
		if contentTree == nil {
			return fmt.Errorf("odf: parse content.xml: %w", err)
		}
		doc.Diagnostics = append(doc.Diagnostics, Diagnostic{
			Code:     "odf.truncated",
			Severity: SeverityWarning,
			Message:  "content.xml truncated; projection may be incomplete",
		})
	}
	// A cancel that lands during the parse may have produced a partial tree:
	// report it instead of projecting truncated content.
	if cerr := ctxErr(ctx); cerr != nil {
		return cerr
	}
	// First parse formula subdocuments referenced by draw:object and inline them
	// as math nodes so paragraph/cell text extraction uniformly sees MathML.
	inlineODFEmbeddedMath(z, contentTree)
	listStyles := map[string]bool{}     // list style name -> ordered
	styleParents := map[string]string{} // paragraph style name -> parent style name
	styles := newODFStyles()
	collectODFListStyles(contentTree, listStyles)
	collectODFStyleParents(contentTree, styleParents)
	collectODFStyles(contentTree, styles)
	var stylesTree *ooxml.TreeNode
	if stylesData, err := z.Read("styles.xml"); err == nil {
		if st, err := ooxml.ParseTreeCtx(ctx, decodeXMLCharset(stylesData)); st != nil {
			stylesTree = st
			collectODFListStyles(st, listStyles)
			collectODFStyleParents(st, styleParents)
			collectODFStyles(st, styles)
			_ = err
		}
	}
	pageLayouts := map[string]Page{}
	collectODFPageLayouts(stylesTree, pageLayouts)
	collectODFPageLayouts(contentTree, pageLayouts)
	var masters []odfMasterPage
	if stylesTree != nil {
		collectODFMasterPages(stylesTree, pageLayouts, &masters)
	}

	op := &odfParse{
		ctx:         ctx,
		doc:         doc,
		z:           z,
		store:       opts.store,
		styles:      styles,
		listStyles:  listStyles,
		styleLevels: resolveODFStyleLevels(styleParents),
		media:       map[string]int{},
		masters:     masters,
	}
	body := findODFElement(contentTree, "body")
	if body == nil {
		return fmt.Errorf("odf: content.xml has no office:body")
	}
	switch format {
	case FormatODT:
		text := findODFChild(body, "text")
		if text == nil {
			return fmt.Errorf("odt: no office:text body")
		}
		op.odtBlocks(text, doc.Root)
		// The block walk exits early on cancellation; report it instead of
		// returning the truncated projection.
		if cerr := ctxErr(ctx); cerr != nil {
			return cerr
		}
	case FormatODS:
		sheet := findODFChild(body, "spreadsheet")
		if sheet == nil {
			return fmt.Errorf("ods: no office:spreadsheet body")
		}
		if err := op.odsSheets(sheet); err != nil {
			return err
		}
	case FormatODP:
		pres := findODFChild(body, "presentation")
		if pres == nil {
			return fmt.Errorf("odp: no office:presentation body")
		}
		if err := op.odpSlides(pres); err != nil {
			return err
		}
	default:
		return fmt.Errorf("odf: unknown format %s", format)
	}
	// Master-page geometry: flow formats expose the print page size as a
	// single entry; ODP appends one entry per slide in odpSlides.
	if format != FormatODP && len(masters) > 0 && masters[0].page.Width > 0 {
		doc.Pages = append(doc.Pages, masters[0].page)
	}
	if format == FormatODT {
		collectODFMasterAux(doc, stylesTree)
	}
	appendODFNotes(doc, contentTree)
	if opts.recursion != nil {
		if err := projectODFAttachments(ctx, doc, z, opts); err != nil {
			return err
		}
	}
	return nil
}

// findODFElement finds the first element with the given Local name depth-first.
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

// findODFChild returns the first direct child element with the given name.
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

// collectODFListStyles collects the orderedness of text:list-style definitions
// (level 1 list-level-style-number is ordered; bullet/image is unordered).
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

// collectODFStyleParents collects paragraph style inheritance (style:style family=paragraph).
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

// resolveODFStyleLevels resolves paragraph styles to heading levels along the parent-style-name chain.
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

// odfStyleHeadingLevel infers the heading level from an ODF style name
// (Heading_20_N / "Heading N" / Title).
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

// odfInlineText extracts text from inline elements inside paragraphs/cells
// (text:s repeats spaces, tab, line-break; note/annotation/frame skipped).
// Concatenates in TreeNode.Content mixed-content order so text:s/text:tab land in
// the right position.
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
				// skip footnotes/comments/drawings and marker elements
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return b.String()
}

// odtBlocks projects block-level elements under parent (including paragraph styles, inline images, and hidden-table filtering).
func (op *odfParse) odtBlocks(n *ooxml.TreeNode, parent NodeID) {
	for _, c := range n.Children {
		if op.ctx != nil {
			if op.ticks++; op.ticks&1023 == 0 {
				if err := ctxErr(op.ctx); err != nil {
					return
				}
			}
		}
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
			op.markPageBreak(id, c)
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
			op.markPageBreak(id, c)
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
				op.block++
				node.Prov = op.odfProv()
				op.doc.AddChild(parent, id)
				// Images anchored in table cells are not attached to Cell; they are preserved after the table node.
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

// odfStyleLevel resolves a style name or its inheritance chain to a heading level.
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
	op.block++
	n.Prov = op.odfProv()
	op.doc.AddChild(parent, id)
	return id
}

// markPageBreak flags a paragraph that starts a new page: either its automatic
// paragraph style declares fo:break-before="page", or it names a master page
// explicitly.
func (op *odfParse) markPageBreak(id NodeID, c *ooxml.TreeNode) {
	if !op.pageBreakBefore(c) {
		return
	}
	n := op.doc.Node(id)
	if n.Attrs == nil {
		n.Attrs = Attrs{}
	}
	n.Attrs["odf.page_break"] = true
}

func (op *odfParse) pageBreakBefore(c *ooxml.TreeNode) bool {
	if c.Attr("master-page-name") != "" {
		return true
	}
	if sn := c.Attr("style-name"); sn != "" {
		if d := op.styles.defs[[2]string{"paragraph", sn}]; d != nil && d.breakBefore {
			return true
		}
	}
	return false
}

// odtList projects an ODF list: list container + list items (nested sublists allowed).
func (op *odfParse) odtList(n *ooxml.TreeNode, parent NodeID) {
	ordered := false
	if st := n.Attr("style-name"); st != "" {
		if v, ok := op.listStyles[st]; ok {
			ordered = v
		}
	} else {
		ordered = true // default is a numbered list
	}
	id := op.doc.NewNode()
	g := op.doc.Node(id)
	g.Layer = LayerBody
	g.Type = LabelGroup
	g.Group = &Group{Kind: GroupList}
	g.Attrs = Attrs{"odf.ordered": ordered, "md.ordered": ordered}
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
		// Keep the container relationship even when a list item has no direct paragraph (only nested sublists).
		itemID := op.doc.NewNode()
		it := op.doc.Node(itemID)
		it.Layer = LayerBody
		it.Type = LabelListItem
		it.Text = strings.Join(paras, "\n")
		it.Style = style
		op.block++
		it.Prov = op.odfProv()
		op.doc.AddChild(id, itemID)
		if len(links) > 0 {
			it.Links = dedupeStrings(links)
		}
		for _, child := range item.Children {
			if child.Name == "list" {
				op.odtList(child, itemID)
			}
		}
	}
}

// odfCellInfo is cell data plus type clues when building table rows.
type odfCellInfo struct {
	cell    Cell
	isValue bool // non-text values like numbers/dates (used for the ODS header heuristic)
}

// odfTable parses an ODF table: rows/cells/repeats and spans; covered cells
// become zero-value placeholders (grid alignment); headers come from
// table-header-rows or cell heading styles; cell font styles come from the first
// paragraph's text style.
func (op *odfParse) odfTable(tbl *ooxml.TreeNode, ods bool) *TableData {
	var rows [][]odfCellInfo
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
				if row := op.odfParseTableRow(c, header); len(row) > 0 {
					rows = append(rows, row)
				}
				if len(rows) > before && rep > 1 {
					// Repeated rows: keep content rows (capped to prevent pathological expansion).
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
	if ods && len(rows) > 1 {
		// Header heuristic (matching XLSX): a first row without value-type cells
		// is a header.
		odsMarkFirstRowHeader(rows[0])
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
	return td
}

// odfParseTableRow projects one table-row's cell children into a cell row
// (repeated cells expanded, trailing empty cells dropped; shared by Parse and
// StreamODS).
func (op *odfParse) odfParseTableRow(rowNode *ooxml.TreeNode, headerRow bool) []odfCellInfo {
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
			// Covered cell: explicit zero-value placeholder (grid alignment); repeated covered cells are filled too.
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
		var cellLinks []string
		if links := odfLinks(cellNode); len(links) > 0 {
			cellLinks = dedupeStrings(links)
		}
		flushEmpty()
		for k := 0; k < rep && len(row) < 4096; k++ {
			c := Cell{Text: text, ColSpan: colSpan, RowSpan: rowSpan, Header: header, Style: style, Links: cellLinks}
			row = append(row, odfCellInfo{cell: c, isValue: isValue})
		}
	}
	return row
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

// odfCellText extracts cell text (multiple paragraphs joined with newline); when
// there is no text:p, falls back to office:value / *-value attributes by value-type.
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

// odsSheets projects ODS worksheets: one sheet container + table node per
// table:table; hidden tables (table:display="false" or table style display=false)
// are not emitted.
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
		if td.Rows > 0 && td.Cols > 0 {
			t.Prov = []Provenance{{Locators: []Locator{
				{Kind: LocatorSheet, Value: name},
				{Kind: LocatorRange, Value: "A1:" + colName(td.Cols) + strconv.Itoa(td.Rows)},
			}}}
		}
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

// odpSlides projects ODP slides: one slide container per page; title placeholders
// produce title, outline placeholders are projected as list items, and notes go
// to the notes layer.
func (op *odfParse) odpSlides(pres *ooxml.TreeNode) error {
	idx := 0
	for _, page := range pres.Children {
		if page.Name != "page" {
			continue
		}
		if !op.pageVisible(page) {
			continue // hidden pages are not emitted (matching DocVortex)
		}
		if err := ctxErr(op.ctx); err != nil {
			return err
		}
		idx++
		op.slide = idx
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
		// Page geometry: the slide's own svg width/height, else its master
		// page's page layout.
		pw, okW := odfLenToPt(page.Attr("width"))
		ph, okH := odfLenToPt(page.Attr("height"))
		if !okW || !okH {
			for _, m := range op.masters {
				if m.name == page.Attr("master-page-name") {
					pw, ph = m.page.Width, m.page.Height
					break
				}
			}
		}
		if okW && okH || pw > 0 && ph > 0 {
			op.doc.Pages = append(op.doc.Pages, Page{Width: pw, Height: ph})
		}
		for _, child := range page.Children {
			op.odpNode(child, groupID, "")
		}
		op.addPageImages(page, groupID)
	}
	return nil
}

// addPageImages collects images on a slide page (skipping notes and thumbnails) and attaches them to the slide container.
func (op *odfParse) addPageImages(page *ooxml.TreeNode, group NodeID) {
	var walk func(*ooxml.TreeNode)
	walk = func(n *ooxml.TreeNode) {
		if n.Name == "notes" || n.Name == "page-thumbnail" {
			return // notes and thumbnails do not emit images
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

// odpNode recursively processes elements inside a slide page. class is the
// inherited placeholder semantics (title/outline/notes etc.).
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
		// other shape containers: recurse into children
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
		// text box not wrapped in a frame: project paragraphs directly
		op.odpTextContainer(n, parent, class)
		return
	case "p":
		// directly appearing paragraph (rare)
		op.odpTextContainer(n, parent, class)
		return
	}
}

// odpPara is one paragraph on a slide: text, node-level style, and link targets.
type odpPara struct {
	text  string
	style *Style
	links []string
}

// odpFrame processes draw:frame: projects title/list/body/notes by placeholder
// class; may contain tables and lists internally.
func (op *odfParse) odpFrame(frame *ooxml.TreeNode, parent NodeID, class string) {
	// First collect paragraphs/lists/tables inside the frame (including text-box); chart objects are projected as data tables.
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
		op.block++
		node.Prov = op.odfProv()
		op.doc.AddChild(parent, id)
		addODFLinks(op.doc, id, t.links)
	}
}

// odpPara converts a single text:p/h to a paragraph item.
func (op *odfParse) odpPara(n *ooxml.TreeNode) odpPara {
	return odpPara{
		text:  strings.TrimSpace(odfInlineText(n)),
		style: op.styles.paraStyle(n),
		links: odfLinks(n),
	}
}

// odpTextContainer handles text-box or direct text:p: paragraph output (notes
// layer or normal body).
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
		op.block++
		node.Prov = op.odfProv()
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
		op.block++
		node.Prov = op.odfProv()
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
				op.block++
				tn.Prov = op.odfProv()
				op.doc.AddChild(parent, id)
			}
		}
	}
}

// odpParagraphs collects all text:p/h in the subtree (excluding inside
// tables/lists), resolving paragraph styles and links along the way.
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
				// handled separately by the caller
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// odpOutline handles outline placeholders: each paragraph/list item is projected as an unordered list item.
func (op *odfParse) odpOutline(n *ooxml.TreeNode, parent NodeID) {
	// Prefer an explicit text:list; otherwise treat paragraphs as list items.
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
	g.Attrs = Attrs{"odf.ordered": false, "md.ordered": false}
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
