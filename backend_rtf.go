package owl

import (
	"context"
	"strconv"
	"strings"
	"unicode"

	"github.com/3th1nk/owl/internal/rtf"
)

// parseRTF 把 RTF 解析为 IR：段落（标题/列表/正文）、表格与 \pict 图片。
func parseRTF(ctx context.Context, doc *Document, data []byte, store ResourceStore) error {
	blocks, meta, err := rtf.Parse(data)
	if err != nil {
		return err
	}
	if len(meta) > 0 {
		root := doc.Node(doc.Root)
		if root.Attrs == nil {
			root.Attrs = Attrs{}
		}
		for k, v := range meta {
			root.Attrs[k] = v
		}
	}
	var list NodeID
	for _, b := range blocks {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		switch b.Kind {
		case rtf.Table:
			list = 0
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTable
			n.Table = rtfRowsTableData(b.Rows)
			doc.AddChild(doc.Root, id)

		case rtf.Formula:
			list = 0
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelFormula
			n.Text = strings.TrimSpace(b.Text)
			doc.AddChild(doc.Root, id)

		case rtf.Paragraph:
			text := strings.TrimSpace(b.Text)
			if text == "" && len(b.Images) == 0 {
				continue
			}
			style := &Style{FontName: b.FontName, FontSize: b.FontSize, Bold: b.Bold, Italic: b.Italic}
			if b.Layer != "" {
				list = 0
				id := doc.NewNode()
				n := doc.Node(id)
				switch b.Layer {
				case "notes":
					n.Layer = LayerNotes
				case "furniture":
					n.Layer = LayerFurniture
				default:
					n.Layer = LayerBody
				}
				n.Type = LabelText
				n.Text = text
				doc.AddChild(doc.Root, id)
				continue
			}
			if b.Level > 0 {
				list = 0
				id := doc.NewNode()
				n := doc.Node(id)
				n.Layer = LayerBody
				if b.Level == 1 {
					n.Type = LabelTitle
				} else {
					n.Type = LabelSectionHeader
				}
				n.Level = b.Level
				n.Text = text
				n.Style = style
				doc.AddChild(doc.Root, id)
				attachRTFExtras(doc, ctx, store, id, b)
				continue
			}
			if b.List {
				ordered := !isBulletMarker(b.Marker)
				if list == 0 {
					id := doc.NewNode()
					g := doc.Node(id)
					g.Layer = LayerBody
					g.Type = LabelGroup
					g.Group = &Group{Kind: GroupList}
					g.Attrs = Attrs{"rtf.ordered": ordered}
					doc.AddChild(doc.Root, id)
					list = id
				}
				id := doc.NewNode()
				n := doc.Node(id)
				n.Layer = LayerBody
				n.Type = LabelListItem
				n.Text = text
				n.Style = style
				if b.Marker != "" {
					n.Attrs = Attrs{"rtf.marker": b.Marker}
				}
				doc.AddChild(list, id)
				attachRTFExtras(doc, ctx, store, id, b)
				continue
			}
			list = 0
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelText
			n.Text = text
			n.Style = style
			doc.AddChild(doc.Root, id)
			attachRTFExtras(doc, ctx, store, id, b)
		}
	}
	return nil
}

// rtfRowsTableData 把 RTF 表格行（含格内嵌套表）转为 IR 表格网格。
func rtfRowsTableData(rows [][]rtf.Cell) *TableData {
	td := &TableData{}
	for _, row := range rows {
		cells := make([]Cell, len(row))
		for i, c := range row {
			oc := Cell{Text: c.Text, RowSpan: c.RowSpan, ColSpan: c.ColSpan, Header: c.Header}
			for _, nt := range c.Nested {
				oc.NestedTables = append(oc.NestedTables, rtfRowsTableData(nt.Rows))
			}
			cells[i] = oc
		}
		td.Cells = append(td.Cells, cells)
	}
	td.Rows = len(td.Cells)
	for _, row := range td.Cells {
		// 行已按网格补齐跨度占位格，列宽即行内格数。
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
	}
	return td
}

// attachRTFExtras 给段落节点挂接链接属性与 \pict 图片子节点。
func attachRTFExtras(doc *Document, ctx context.Context, store ResourceStore, id NodeID, b rtf.Block) {
	if len(b.Links) > 0 {
		n := doc.Node(id)
		if n != nil {
			if n.Attrs == nil {
				n.Attrs = Attrs{}
			}
			n.Attrs["rtf.links"] = append([]string(nil), b.Links...)
		}
	}
	for _, img := range b.Images {
		idx := len(doc.Media)
		ext := img.Ext
		if ext == "" {
			ext = "bin"
		}
		ref := "pict-" + strconv.Itoa(idx) + "." + ext
		m := Media{Ref: ref, MIMEType: img.MIME}
		storeMedia(ctx, store, &m, ref, img.Data)
		doc.Media = append(doc.Media, m)
		pid := doc.NewNode()
		pn := doc.Node(pid)
		pn.Layer = LayerBody
		pn.Type = LabelPicture
		pn.Media = &MediaRef{Index: idx}
		doc.AddChild(id, pid)
	}
}

// isBulletMarker 判断列表标记是否为项目符号（非编号）。
func isBulletMarker(marker string) bool {
	marker = strings.TrimSpace(marker)
	if marker == "" {
		return true
	}
	r, _ := utf8FirstRune(marker)
	switch r {
	case '•', '·', '◦', '▪', '▫', '■', '□', '●', '○', '◆', '◇', '►', '▶', '➢', '➤', '-', '*', '–', '—':
		return true
	}
	return !unicode.IsDigit(r) && !unicode.IsLetter(r)
}

func utf8FirstRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}
