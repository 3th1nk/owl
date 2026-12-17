package owl

import (
	"strings"
	"unicode"

	"github.com/3th1nk/owl/internal/rtf"
)

// parseRTF 把 RTF 解析为 IR：段落（标题/列表/正文）与表格。
func parseRTF(doc *Document, data []byte) error {
	blocks, err := rtf.Parse(data)
	if err != nil {
		return err
	}
	var list NodeID
	for _, b := range blocks {
		switch b.Kind {
		case rtf.Table:
			list = 0
			td := &TableData{}
			for _, row := range b.Rows {
				cells := make([]Cell, len(row))
				for i, c := range row {
					cells[i] = Cell{Text: c.Text, RowSpan: c.RowSpan, ColSpan: c.ColSpan, Header: c.Header}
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
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTable
			n.Table = td
			doc.AddChild(doc.Root, id)

		case rtf.Paragraph:
			text := strings.TrimSpace(b.Text)
			if text == "" {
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
		}
	}
	return nil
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
