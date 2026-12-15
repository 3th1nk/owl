package owl

import (
	"context"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/docx"
)

// parseDOCX 把 DOCX 投影为 IR：正文块（标题/文本/列表/表格/图片）、
// 页眉页脚归入页面家具层。
func parseDOCX(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	pkg, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		return err
	}
	dx, styles, err := docx.Read(pkg)
	if err != nil {
		return err
	}

	proj := &docxProjector{doc: doc, styles: styles, ctx: ctx, store: opts.store, pkg: pkg, media: map[string]int{}}
	for i, b := range dx.Blocks {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		switch {
		case b.Para != nil:
			proj.para(b.Para, i)
		case b.Table != nil:
			proj.table(b.Table, i)
		}
	}

	// 页眉页脚 → 页面家具层。
	proj.furniture(dx.Headers, "header")
	proj.furniture(dx.Footers, "footer")
	// 批注与脚注 → 备注层。
	proj.notes(dx.Comments, "comment")
	proj.notes(dx.Footnotes, "footnote")
	return nil
}

// notes 投影批注/脚注文本到备注层。
func (pj *docxProjector) notes(texts []string, kind string) {
	for _, text := range texts {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = text
		n.Attrs = Attrs{"docx.part": kind}
		pj.doc.AddChild(pj.doc.Root, id)
	}
}

// docxProjector 持有单次 DOCX 投影的上下文。
type docxProjector struct {
	doc         *Document
	styles      *docx.Styles
	currentList NodeID // 当前连续列表容器，0 表示无
	blockNum    int
	ctx         context.Context
	store       ResourceStore
	pkg         *ooxml.Package
	media       map[string]int // 包内路径 → Media 下标（同图多处引用共享条目）
}

// para 投影段落：标题、列表项或正文。
func (pj *docxProjector) para(p *docx.Para, index int) {
	text := strings.TrimSpace(p.Text)
	if text == "" && len(p.Images) == 0 {
		return
	}

	// 标题判定：样式大纲级别（0 基）→ IR Level 加一。带编号的标题把
	// 标签并入标题文本（docling 同语义：编号是标题本体的一部分）。
	if level := pj.styles.OutlineLevel(p.StyleID); level >= 0 {
		if p.Marker != "" {
			text = p.Marker + " " + text
		}
		pj.heading(text, level+1, index)
		return
	}
	if p.Formula && !p.IsListItem() {
		pj.formulaBlock(text, index)
		return
	}
	if p.IsListItem() {
		pj.listItem(text, p.Level, p.Marker, index)
		return
	}
	if p.Marker != "" {
		text = p.Marker + " " + text
	}
	pj.textBlock(text, p, index)
}

// heading 投影标题节点。
func (pj *docxProjector) heading(text string, level, index int) {
	pj.currentList = 0
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	if level == 1 {
		n.Type = LabelTitle
	} else {
		n.Type = LabelSectionHeader
	}
	n.Level = level
	n.Text = text
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: anchorAt(index)}}}}
	pj.doc.AddChild(pj.doc.Root, id)
}

// listItem 投影列表项：连续列表项归入同一容器，有序（真实编号）与
// 无序（项目符号）性质变化时另起容器——Word 语义下它们是不同列表。
func (pj *docxProjector) listItem(text string, level int, marker string, index int) {
	ordered := marker != ""
	if pj.currentList != 0 {
		if was, _ := pj.doc.Node(pj.currentList).Attrs["md.ordered"].(bool); was != ordered {
			pj.currentList = 0
		}
	}
	if pj.currentList == 0 {
		id := pj.doc.NewNode()
		g := pj.doc.Node(id)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupList}
		if ordered {
			g.Attrs = Attrs{"md.ordered": true}
		}
		pj.doc.AddChild(pj.doc.Root, id)
		pj.currentList = id
	}
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelListItem
	n.Text = text
	if level > 0 || marker != "" {
		n.Attrs = Attrs{}
	}
	if level > 0 {
		n.Attrs["docx.level"] = level
	}
	if marker != "" {
		n.Attrs["docx.marker"] = marker
	}
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: anchorAt(index)}}}}
	pj.doc.AddChild(pj.currentList, id)
}

// formulaBlock 投影独立 OMML 公式段落为 LabelFormula 节点。
func (pj *docxProjector) formulaBlock(latex string, index int) {
	pj.currentList = 0
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelFormula
	n.Text = latex
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: anchorAt(index)}}}}
	pj.doc.AddChild(pj.doc.Root, id)
}

// textBlock 投影正文段落（含图片）。
func (pj *docxProjector) textBlock(text string, p *docx.Para, index int) {
	pj.currentList = 0
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelText
	n.Text = text
	if len(p.Links) > 0 {
		if n.Attrs == nil {
			n.Attrs = Attrs{}
		}
		n.Attrs["docx.links"] = append([]string(nil), p.Links...)
	}
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: anchorAt(index)}}}}
	pj.doc.AddChild(pj.doc.Root, id)

	for _, ref := range p.Images {
		pj.picture(ref, id)
	}
}

// picture 登记媒体并建图片节点。
func (pj *docxProjector) picture(ref string, parent NodeID) {
	if idx, ok := pj.media[ref]; ok {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelPicture
		n.Media = &MediaRef{Index: idx}
		pj.doc.AddChild(parent, id)
		return
	}
	idx := len(pj.doc.Media)
	m := Media{Ref: ref}
	if data, err := pj.pkg.Part(ref); err == nil {
		storeMedia(pj.ctx, pj.store, &m, ref, data)
	}
	pj.media[ref] = idx
	pj.doc.Media = append(pj.doc.Media, m)

	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: idx}
	pj.doc.AddChild(parent, id)
}

// table 投影表格：跨度、gridBefore 前导空位、按逻辑列计算的 vMerge，
// 嵌套内容已在单元格文本中。
func (pj *docxProjector) table(t *docx.Table, index int) {
	pj.currentList = 0
	td := projectNested(t)
	applyVMerges(td, t)
	markHeaderRow(td)

	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelTable
	n.Table = td
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: anchorAt(index)}}}}
	pj.doc.AddChild(pj.doc.Root, id)
}

// projectNested 把 docx.Table 投影为 TableData（网格/跨度/嵌套递归）。
// applyVMerges 与 markHeaderRow 由调用方对返回值补齐。
func projectNested(t *docx.Table) *TableData {
	td := &TableData{}
	for _, row := range t.Rows {
		cells := make([]Cell, row.GridBefore+len(row.Cells))
		for i, c := range row.Cells {
			oc := Cell{Text: c.Text}
			if c.Span > 1 {
				oc.ColSpan = c.Span
			}
			for _, nt := range c.Nested {
				nc := projectNested(nt)
				applyVMerges(nc, nt)
				markHeaderRow(nc)
				oc.NestedTables = append(oc.NestedTables, nc)
			}
			cells[row.GridBefore+i] = oc
		}
		td.Cells = append(td.Cells, cells)
	}
	td.Rows = len(td.Cells)
	for _, row := range td.Cells {
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
	}
	return td
}

// applyVMerges 沿 restart/continue 标记现算垂直合并跨度，continue 格置空占位。
// 跨行匹配按逻辑网格列（gridBefore + 前置单元格 gridSpan 累加）对齐，
// 正确处理行首缩进（gridBefore）与前置水平合并（gridSpan）引起的切片下标偏移。
func applyVMerges(td *TableData, t *docx.Table) {
	type cellRef struct {
		cellIdx int // t.Rows[r].Cells 下标
		tdIdx   int // td.Cells[r] 下标
	}
	rowByCol := make([]map[int]cellRef, len(t.Rows))
	for r, row := range t.Rows {
		m := make(map[int]cellRef, len(row.Cells))
		col := row.GridBefore
		for i, c := range row.Cells {
			m[col] = cellRef{cellIdx: i, tdIdx: row.GridBefore + i}
			span := c.Span
			if span < 1 {
				span = 1
			}
			col += span
		}
		rowByCol[r] = m
	}

	for r0, row := range t.Rows {
		col := row.GridBefore
		for i0, c := range row.Cells {
			startCol := col
			spanW := c.Span
			if spanW < 1 {
				spanW = 1
			}
			col += spanW

			if c.VMerge != "restart" {
				continue
			}
			tdIdx0 := row.GridBefore + i0
			if r0 >= len(td.Cells) || tdIdx0 >= len(td.Cells[r0]) {
				continue
			}
			span := 1
			for r := r0 + 1; r < len(t.Rows); r++ {
				ref, ok := rowByCol[r][startCol]
				if !ok || t.Rows[r].Cells[ref.cellIdx].VMerge != "continue" {
					break
				}
				span++
				if r < len(td.Cells) && ref.tdIdx < len(td.Cells[r]) {
					td.Cells[r][ref.tdIdx] = Cell{}
				}
			}
			if span > 1 {
				td.Cells[r0][tdIdx0].RowSpan = span
			}
		}
	}
}

// furniture 投影页眉页脚文本到页面家具层。
func (pj *docxProjector) furniture(texts []string, kind string) {
	for _, text := range texts {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerFurniture
		n.Type = LabelText
		n.Text = text
		n.Attrs = Attrs{"docx.part": kind}
		pj.doc.AddChild(pj.doc.Root, id)
	}
}

// anchorAt 生成块序号锚点 "p:N"。
func anchorAt(index int) string { return "p:" + strconv.Itoa(index) }
