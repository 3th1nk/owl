package owl

import (
	"context"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/pptx"
)

// parsePPTX 把演示文稿投影为 IR：每页一个容器节点，占位符标题、
// 正文、列表、表格与图片挂其下；演讲者备注归入备注层。
func parsePPTX(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	pkg, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		return err
	}
	paths, err := pptx.Read(pkg)
	if err != nil {
		return err
	}

	seenNotes := map[string]bool{} // 共享 notesSlide 只挂首见页
	for i, path := range paths {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		groupID := doc.NewNode()
		group := doc.Node(groupID)
		group.Layer = LayerBody
		group.Type = LabelGroup
		group.Group = &Group{Kind: GroupSlide, Label: "slide-" + strconv.Itoa(i+1)}
		group.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "slide:" + strconv.Itoa(i+1)}}}}
		doc.AddChild(doc.Root, groupID)

		slide := pptx.ReadSlide(pkg, path)
		proj := pptxProjector{doc: doc, parent: groupID, ctx: ctx, store: opts.store, pkg: pkg, media: map[string]int{}}
		titleDone := false
		for _, sh := range slide.Shapes {
			switch {
			case sh.Image != "":
				proj.picture(sh.Image)
			case sh.Table != nil:
				proj.table(sh.Table)
			case sh.Chart != nil:
				proj.chart(sh.Chart)
			default:
				proj.textShape(sh, &titleDone)
			}
		}
		// 备注：同一 notesSlide 部件被多页引用时只挂首见页。
		if slide.Notes != "" && !seenNotes[normalizeNotePath(pkg, path)] {
			seenNotes[normalizeNotePath(pkg, path)] = true
			notesID := doc.NewNode()
			n := doc.Node(notesID)
			n.Layer = LayerNotes
			n.Type = LabelText
			n.Text = slide.Notes
			n.Attrs = Attrs{"pptx.notes": true}
			doc.AddChild(groupID, notesID)
		}
	}
	return nil
}

// normalizeNotePath 返回 slide 部件对应的 notesSlide 归一化路径。
// 读取失败时回退 slide 路径，保证去重键稳定。
func normalizeNotePath(pkg *ooxml.Package, slidePath string) string {
	rel, ok := pkg.RelsOf(slidePath).First("notesSlide")
	if !ok || rel.External {
		return slidePath
	}
	return ooxml.NormalizeName(rel.Target)
}

// pptxProjector 持有单页投影的上下文。
type pptxProjector struct {
	doc    *Document
	parent NodeID
	ctx    context.Context
	store  ResourceStore
	pkg    *ooxml.Package
	media  map[string]int // 包内路径 → Media 下标（同图多处引用共享条目）
}

// textShape 投影文本框：标题占位符或普通正文，含项目符号段落。
func (pj *pptxProjector) textShape(sh pptx.Shape, titleDone *bool) {
	if len(sh.Paras) == 0 {
		return
	}
	// 首个标题占位符 → 标题节点。
	if sh.IsTitle() && !*titleDone {
		var lines []string
		for _, para := range sh.Paras {
			lines = append(lines, para.Text)
		}
		text := strings.Join(lines, "\n")
		if strings.TrimSpace(text) == "" {
			return
		}
		*titleDone = true
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelTitle
		n.Level = 1
		n.Text = text
		pj.doc.AddChild(pj.parent, id)
		return
	}

	// 段落逐条投影：bullet 段落为列表项（连续归同一容器），
	// 其余合并为一个正文节点。
	var list NodeID
	var plain []string
	for _, para := range sh.Paras {
		if strings.TrimSpace(para.Text) == "" {
			continue
		}
		if para.Bullet {
			if list == 0 {
				list = pj.newList()
			}
			pj.listItem(list, para)
		} else {
			plain = append(plain, para.Text)
		}
	}
	if len(plain) > 0 {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelText
		n.Text = strings.Join(plain, "\n")
		pj.doc.AddChild(pj.parent, id)
	}
}

// newList 在当前页下建列表容器。
func (pj *pptxProjector) newList() NodeID {
	id := pj.doc.NewNode()
	g := pj.doc.Node(id)
	g.Layer = LayerBody
	g.Type = LabelGroup
	g.Group = &Group{Kind: GroupList}
	pj.doc.AddChild(pj.parent, id)
	return id
}

// listItem 投影列表项，层级记入属性。
func (pj *pptxProjector) listItem(list NodeID, para pptx.Para) {
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelListItem
	n.Text = para.Text
	if para.Level > 0 {
		n.Attrs = Attrs{"pptx.level": para.Level}
	}
	pj.doc.AddChild(list, id)
}

// table 投影表格：gridSpan 直接映射，hMerge/vMerge 格置空占位，返回新建节点 ID。
func (pj *pptxProjector) table(t *pptx.Table) NodeID {
	td := &TableData{}
	for _, row := range t.Rows {
		cells := make([]Cell, len(row.Cells))
		for i, c := range row.Cells {
			oc := Cell{Text: c.Text}
			if c.Span > 1 {
				oc.ColSpan = c.Span
			}
			cells[i] = oc
		}
		td.Cells = append(td.Cells, cells)
	}
	td.Rows = len(td.Cells)
	for _, row := range td.Cells {
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
	}
	// hMerge：被左格合并 → 并入左格跨度、本格置空。
	// vMerge：被上格合并 → 并入上格跨度、本格置空。
	for ri, row := range t.Rows {
		ci := 0 // 展开后的列位置
		for _, c := range row.Cells {
			tdIdx := ci
			if tdIdx < len(td.Cells[ri]) {
				if c.HMerge && tdIdx > 0 {
					td.Cells[ri][tdIdx-1].ColSpan += c.Span
					td.Cells[ri][tdIdx] = Cell{}
				}
				if c.VMerge && ri > 0 && tdIdx < len(td.Cells[ri-1]) {
					td.Cells[ri-1][tdIdx].RowSpan++
					td.Cells[ri][tdIdx] = Cell{}
				}
			}
			ci += c.Span
		}
	}

	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelTable
	n.Table = td
	pj.doc.AddChild(pj.parent, id)
	return id
}

// chart 投影图表：标题作为正文节点（带 pptx.part=chart.title），数据序列
// 投影为表格节点（带 pptx.part=chart）并标记首行为表头。
func (pj *pptxProjector) chart(ch *pptx.Chart) {
	if ch.Title != "" {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelText
		n.Text = ch.Title
		n.Attrs = Attrs{"pptx.part": "chart.title"}
		pj.doc.AddChild(pj.parent, id)
	}
	if ch.Table != nil {
		id := pj.table(ch.Table)
		n := pj.doc.Node(id)
		markHeaderRow(n.Table)
		n.Attrs = Attrs{"pptx.part": "chart"}
	}
}

// picture 登记媒体并建图片节点。
func (pj *pptxProjector) picture(ref string) {
	if idx, ok := pj.media[ref]; ok {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelPicture
		n.Media = &MediaRef{Index: idx}
		pj.doc.AddChild(pj.parent, id)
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
	pj.doc.AddChild(pj.parent, id)
}
