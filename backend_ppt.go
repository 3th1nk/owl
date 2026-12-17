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
	addBlock := func(groupID NodeID, b ppt.Block) {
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
		groupID := doc.NewNode()
		g := doc.Node(groupID)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupSlide, Label: "slide-" + strconv.Itoa(i+1)}
		g.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "slide:" + strconv.Itoa(i+1)}}}}
		doc.AddChild(doc.Root, groupID)
		if len(sl.Elements) > 0 {
			for _, el := range sl.Elements {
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
