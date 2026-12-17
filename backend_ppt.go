package owl

import (
	"context"
	"fmt"
	"strconv"

	"github.com/3th1nk/owl/internal/cfb"
	"github.com/3th1nk/owl/internal/ppt"
)

// parsePPT 解析 PowerPoint 97-2003 二进制演示文稿：每页一个幻灯片容器，
// 形状级元素（表格/文本/图片）优先，无形状文本时回退文本原子路径。
func parsePPT(ctx context.Context, doc *Document, data []byte, store ResourceStore) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	f, err := cfb.Open(data)
	if err != nil {
		return err
	}
	stream, err := f.Stream("PowerPoint Document")
	if err != nil {
		return fmt.Errorf("ppt: %w", err)
	}
	pictures, _ := f.Stream("Pictures")
	slides, err := ppt.Parse(stream, pictures)
	if err != nil {
		return err
	}
	applyBlockStyle := func(n *Node, b ppt.Block) {
		if b.Bold || b.Italic {
			n.Style = &Style{Bold: b.Bold, Italic: b.Italic}
		}
		var attrs Attrs
		add := func(k string, v any) {
			if attrs == nil {
				attrs = Attrs{}
			}
			attrs[k] = v
		}
		if len(b.Links) > 0 {
			add("ppt.links", append([]string(nil), b.Links...))
		}
		if b.Underline {
			add("ppt.underline", true)
		}
		if b.Strike {
			add("ppt.strike", true)
		}
		if b.Baseline != 0 {
			add("ppt.baseline", b.Baseline)
		}
		if attrs != nil {
			n.Attrs = attrs
		}
	}
	// slideWriter 维护一页内的列表层级栈（与 DocVortex 列表投影对齐，
	// 嵌套列表挂在上一层列表项下，符合 IR/导出器约定）。
	type listFrame struct {
		id       NodeID
		ordered  bool
		lastItem NodeID
	}
	var listStack []listFrame
	var addBlock func(groupID NodeID, b ppt.Block)
	addBlock = func(groupID NodeID, b ppt.Block) {
		if b.List {
			depth := b.Depth
			if depth < 0 {
				depth = 0
			}
			for len(listStack) > depth+1 {
				listStack = listStack[:len(listStack)-1]
			}
			for len(listStack) < depth+1 {
				parent := groupID
				if len(listStack) > 0 {
					top := listStack[len(listStack)-1]
					if top.lastItem != 0 {
						parent = top.lastItem
					} else {
						parent = top.id
					}
				}
				gid := doc.NewNode()
				gn := doc.Node(gid)
				gn.Layer = LayerBody
				gn.Type = LabelGroup
				gn.Group = &Group{Kind: GroupList}
				gn.Attrs = Attrs{"ppt.ordered": b.Ordered, "md.ordered": b.Ordered}
				doc.AddChild(parent, gid)
				listStack = append(listStack, listFrame{id: gid, ordered: b.Ordered})
			}
			if listStack[depth].ordered != b.Ordered {
				listStack = listStack[:depth]
				addBlock(groupID, b)
				return
			}
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelListItem
			n.Text = b.Text
			applyBlockStyle(n, b)
			doc.AddChild(listStack[depth].id, id)
			listStack[depth].lastItem = id
			return
		}
		listStack = listStack[:0]
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		if b.Title {
			n.Type = LabelTitle
			n.Level = 1
		} else {
			n.Type = LabelText
		}
		n.Text = b.Text
		applyBlockStyle(n, b)
		doc.AddChild(groupID, id)
	}
	addPicture := func(groupID NodeID, img *ppt.Image) error {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		idx := len(doc.Media)
		ext := img.Ext
		if ext == "" {
			ext = "bin"
		}
		ref := "ppt-img-" + strconv.Itoa(idx) + "." + ext
		m := Media{Ref: ref, MIMEType: img.MIME}
		storeMedia(ctx, store, &m, ref, img.Data)
		doc.Media = append(doc.Media, m)
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelPicture
		n.Media = &MediaRef{Index: idx}
		doc.AddChild(groupID, id)
		return nil
	}
	for i, sl := range slides {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		listStack = listStack[:0]
		groupID := doc.NewNode()
		g := doc.Node(groupID)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupSlide, Label: "slide-" + strconv.Itoa(i+1)}
		g.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "slide:" + strconv.Itoa(i+1)}}}}
		doc.AddChild(doc.Root, groupID)
		if len(sl.Elements) > 0 {
			for _, el := range sl.Elements {
				if el.Kind != ppt.ElementText {
					listStack = listStack[:0]
				}
				switch el.Kind {
				case ppt.ElementText:
					addBlock(groupID, el.Block)
				case ppt.ElementTable:
					if el.Table != nil {
						td := &TableData{Rows: el.Table.Rows, Cols: el.Table.Cols}
						td.Cells = make([][]Cell, el.Table.Rows)
						for r := range td.Cells {
							td.Cells[r] = make([]Cell, el.Table.Cols)
						}
						for _, c := range el.Table.Cells {
							if c.Row < 0 || c.Row >= td.Rows || c.Col < 0 || c.Col >= td.Cols {
								continue
							}
							cell := Cell{Text: c.Text}
							if c.RowSpan > 1 {
								cell.RowSpan = c.RowSpan
							}
							if c.ColSpan > 1 {
								cell.ColSpan = c.ColSpan
							}
							td.Cells[c.Row][c.Col] = cell
						}
						id := doc.NewNode()
						n := doc.Node(id)
						n.Layer = LayerBody
						n.Type = LabelTable
						n.Table = td
						doc.AddChild(groupID, id)
					}
				case ppt.ElementChart:
					if el.Chart != nil && el.Chart.NumRows > 0 && el.Chart.NumCols > 0 {
						td := &TableData{Rows: el.Chart.NumRows, Cols: el.Chart.NumCols, Cells: make([][]Cell, len(el.Chart.Cells))}
						for i, row := range el.Chart.Cells {
							cells := make([]Cell, len(row))
							for j, c := range row {
								cells[j] = Cell{Text: c.Text}
							}
							td.Cells[i] = cells
						}
						id := doc.NewNode()
						n := doc.Node(id)
						n.Layer = LayerBody
						n.Type = LabelTable
						n.Table = td
						n.Attrs = Attrs{"ppt.part": "chart"}
						doc.AddChild(groupID, id)
					}
				case ppt.ElementPicture:
					if el.Picture != nil {
						if err := addPicture(groupID, el.Picture); err != nil {
							return err
						}
					}
				}
			}
		} else {
			for _, b := range sl.Blocks {
				addBlock(groupID, b)
			}
		}
		for _, note := range sl.Notes {
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerNotes
			n.Type = LabelText
			n.Text = note
			n.Attrs = Attrs{"ppt.notes": true}
			doc.AddChild(groupID, id)
		}
	}
	return nil
}
