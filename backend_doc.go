package owl

import (
	"context"
	"encoding/binary"
	"fmt"

	"github.com/3th1nk/owl/internal/cfb"
	docbin "github.com/3th1nk/owl/internal/doc"
)

// parseDOC 解析 Word 97-2003 二进制文档：FIB 选表流，片段表还原正文，
// 段落投影为文本/标题/列表/表格节点，内联/浮动图片经 Data 流解出并
// 投影为 picture 节点，页眉页脚进家具层、脚注进备注层。
func parseDOC(ctx context.Context, doc *Document, data []byte, store ResourceStore) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	f, err := cfb.Open(data)
	if err != nil {
		return err
	}
	wd, err := f.Stream("WordDocument")
	if err != nil {
		return fmt.Errorf("doc: %w", err)
	}
	tableName := "0Table"
	if len(wd) >= 0x0C {
		flags := binary.LittleEndian.Uint16(wd[0x0A:])
		if flags&0x0200 != 0 {
			tableName = "1Table"
		}
	}
	table, err := f.Stream(tableName)
	var res *docbin.Result
	if err != nil {
		other := "1Table"
		if tableName == "1Table" {
			other = "0Table"
		}
		if tb, err2 := f.Stream(other); err2 == nil {
			table = tb
		} else if len(wd) >= 2 && binary.LittleEndian.Uint16(wd) == 0xA5DC {
			// Word 6/95 无表流：正文直接存于 WordDocument 的 fcMin..fcMac。
			res, err = docbin.ParseSimple(wd)
			if err != nil {
				return err
			}
			table = nil
		} else {
			return fmt.Errorf("doc: %w", err)
		}
	}
	if table != nil {
		dataStream, _ := f.Stream("Data")
		res, err = docbin.Parse(wd, table, dataStream)
		if err != nil {
			return err
		}
	}
	if res == nil {
		return nil
	}
	return projectDOCResult(ctx, doc, res, store)
}

// projectDOCResult 把内部解析结果投影为 IR 节点。
func projectDOCResult(ctx context.Context, doc *Document, res *docbin.Result, store ResourceStore) error {
	var curList NodeID
	resetList := func() { curList = 0 }
	for _, b := range res.Blocks {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if b.Table == nil && b.List == nil && b.Text == "" && len(b.Images) > 0 {
			resetList()
			if err := docProjectImages(ctx, doc, store, doc.Root, b.Images); err != nil {
				return err
			}
			continue
		}
		if b.Table != nil {
			resetList()
			td := docTableToData(b.Table)
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTable
			n.Table = td
			doc.AddChild(doc.Root, id)
			if err := docProjectImages(ctx, doc, store, doc.Root, b.Images); err != nil {
				return err
			}
			continue
		}
		if b.List != nil {
			if curList != 0 {
				was, _ := doc.Node(curList).Attrs["md.ordered"].(bool)
				if was != b.List.Ordered {
					curList = 0
				}
			}
			if curList == 0 {
				id := doc.NewNode()
				g := doc.Node(id)
				g.Layer = LayerBody
				g.Type = LabelGroup
				g.Group = &Group{Kind: GroupList}
				g.Attrs = Attrs{"md.ordered": b.List.Ordered, "doc.ordered": b.List.Ordered}
				doc.AddChild(doc.Root, id)
				curList = id
			}
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelListItem
			n.Text = b.Text
			if n.Attrs == nil {
				n.Attrs = Attrs{}
			}
			n.Attrs["doc.level"] = b.List.Level
			if b.List.Marker != "" {
				n.Attrs["doc.marker"] = b.List.Marker
				n.Attrs["docx.marker"] = b.List.Marker
			}
			if len(b.Links) > 0 {
				n.Links = append([]string(nil), b.Links...)
			}
			if b.Bold || b.Italic {
				n.Style = &Style{Bold: b.Bold, Italic: b.Italic}
			}
			doc.AddChild(curList, id)
			if err := docProjectImages(ctx, doc, store, id, b.Images); err != nil {
				return err
			}
			continue
		}
		resetList()
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		switch {
		case b.Level == 1:
			n.Type = LabelTitle
			n.Level = 1
		case b.Level > 1:
			n.Type = LabelSectionHeader
			n.Level = b.Level
		default:
			n.Type = LabelText
		}
		n.Text = b.Text
		if len(b.Links) > 0 {
			n.Links = append([]string(nil), b.Links...)
		}
		if b.Bold || b.Italic {
			n.Style = &Style{Bold: b.Bold, Italic: b.Italic}
		}
		doc.AddChild(doc.Root, id)
		if err := docProjectImages(ctx, doc, store, id, b.Images); err != nil {
			return err
		}
	}
	for _, text := range res.Headers {
		docFurniture(doc, text, "header")
	}
	for _, text := range res.Footers {
		docFurniture(doc, text, "footer")
	}
	for _, text := range res.Footnotes {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = text
		n.Attrs = Attrs{"doc.part": "footnote"}
		doc.AddChild(doc.Root, id)
	}
	return nil
}

// docTableToData 把 DOC 内部表格（含格内嵌套表）转为 IR 表格网格。
func docTableToData(t *docbin.Table) *TableData {
	td := &TableData{Cells: make([][]Cell, len(t.Rows)), Rows: len(t.Rows)}
	for i, row := range t.Rows {
		cells := make([]Cell, len(row))
		for j, c := range row {
			oc := Cell{Text: c.Text, RowSpan: c.RowSpan, ColSpan: c.ColSpan, Header: c.Header}
			for k := range c.Nested {
				oc.NestedTables = append(oc.NestedTables, docTableToData(&c.Nested[k]))
			}
			cells[j] = oc
		}
		td.Cells[i] = cells
		if len(cells) > td.Cols {
			td.Cols = len(cells)
		}
	}
	return td
}

// docProjectImages 把 DOC 内联/浮动图片投影为 Media + picture 节点
// （挂到 parent 下；媒体经 ResourceStore 落盘）。
func docProjectImages(ctx context.Context, doc *Document, store ResourceStore, parent NodeID, imgs []docbin.Image) error {
	for _, img := range imgs {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		idx := len(doc.Media)
		ext := img.Ext
		if ext == "" {
			ext = "bin"
		}
		ref := "doc-img-" + fmt.Sprintf("%d", idx) + "." + ext
		m := Media{Ref: ref, MIMEType: img.MIME}
		storeMedia(ctx, store, &m, ref, img.Data)
		doc.Media = append(doc.Media, m)
		pid := doc.NewNode()
		pn := doc.Node(pid)
		pn.Layer = LayerBody
		pn.Type = LabelPicture
		pn.Media = &MediaRef{Index: idx}
		if img.Box != nil {
			pn.Prov = []Provenance{{BBox: &Rect{
				X0: img.Box.X0, Y0: img.Box.Y0,
				X1: img.Box.X1, Y1: img.Box.Y1,
			}}}
		}
		doc.AddChild(parent, pid)
	}
	return nil
}

// docFurniture 投影页眉/页脚文本到页面家具层。
func docFurniture(doc *Document, text, kind string) {
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer = LayerFurniture
	n.Type = LabelText
	n.Text = text
	n.Attrs = Attrs{"doc.part": kind}
	doc.AddChild(doc.Root, id)
}
