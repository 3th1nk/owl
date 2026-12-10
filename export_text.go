package owl

import "strings"

// Text 把文档投影为纯文本：标题、正文、代码各占一段，表格行内以制表符分隔。
// 页面家具、隐藏文本与备注层不输出。
func Text(doc *Document) string {
	var b strings.Builder
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		switch n.Type {
		case LabelTitle, LabelSectionHeader, LabelText, LabelCode, LabelFormula, LabelUnknown, LabelListItem:
			if n.Text != "" {
				b.WriteString(n.Text + "\n\n")
			}
		case LabelTable:
			b.WriteString(tableText(n.Table) + "\n\n")
		case LabelPicture:
			if n.Media != nil && n.Media.Desc != "" {
				b.WriteString(n.Media.Desc + "\n\n")
			}
		}
		return true
	})
	return strings.TrimRight(b.String(), "\n") + "\n"
}

// tableText 把表格数据渲染为制表符分隔的文本。
func tableText(td *TableData) string {
	if td == nil {
		return ""
	}
	var b strings.Builder
	for _, row := range td.Cells {
		cells := make([]string, len(row))
		for j, c := range row {
			cells[j] = strings.ReplaceAll(c.Text, "\n", " ")
		}
		b.WriteString(strings.Join(cells, "\t") + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
