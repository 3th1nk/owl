package owl

import "strings"

// Text 把文档投影为纯文本：标题、正文、代码、注释各占一段，表格行内
// 以制表符分隔。页面家具与隐藏文本不输出（注释是文档的真实内容，
// 计入纯文本投影；Markdown 演示投影仍排除）。
func Text(doc *Document) string {
	var b strings.Builder
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible:
			return false
		}
		switch n.Type {
		case LabelTitle, LabelSectionHeader, LabelText, LabelCode, LabelFormula, LabelUnknown, LabelListItem:
			if n.Text != "" {
				// 列表项的真实编号标签并入文本（纯文本投影是文档内容
				// 的线性化，"1.1. 小节" 里的编号属于内容）。
				if n.Type == LabelListItem {
					if marker, _ := n.Attrs["docx.marker"].(string); marker != "" {
						b.WriteString(marker + " " + n.Text + "\n\n")
						return true
					}
				}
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
	var nest func(td *TableData)
	nest = func(td *TableData) {
		for _, row := range td.Cells {
			cells := make([]string, len(row))
			for j, c := range row {
				cells[j] = strings.ReplaceAll(c.Text, "\n", " ")
				for _, nt := range c.NestedTables { // 嵌套平铺保持文本形态（旧行为）
					nest(nt)
				}
			}
			b.WriteString(strings.Join(cells, "\t") + "\n")
		}
	}
	nest(td)
	return strings.TrimRight(b.String(), "\n")
}
