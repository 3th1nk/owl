package owl

import (
	"fmt"
	"strings"
)

// Markdown 把文档投影为 Markdown。IR 是中心数据，Markdown 是有损投影：
// 页面家具、隐藏文本与备注层不输出，行内样式不保留。
func Markdown(doc *Document) string {
	var b strings.Builder
	exportNode(doc, doc.Root, &b, map[NodeID]int{})
	return b.String()
}

// exportNode 递归输出节点。listCounter 记录每个有序列表容器已输出的项数。
func exportNode(doc *Document, id NodeID, b *strings.Builder, listCounter map[NodeID]int) {
	n := doc.Node(id)
	if n == nil {
		return
	}
	// 页面家具、背景、隐藏文本与备注层不进入 Markdown 投影。
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return
	}

	switch n.Type {
	case LabelTitle, LabelSectionHeader:
		b.WriteString("\n" + strings.Repeat("#", maxInt(n.Level, 1)) + " " + n.Text + "\n")
	case LabelText:
		if n.Text != "" {
			b.WriteString("\n" + n.Text + "\n")
		}
	case LabelListItem:
		// 有真实编号标签的项（DOCX 编号还原）优先用它， synthetic 计数
		// 只用于无标签的有序容器（PDF 路径）。
		if marker, _ := n.Attrs["docx.marker"].(string); marker != "" {
			b.WriteString("\n" + marker + " " + n.Text + "\n")
			break
		}
		parent := doc.Node(n.Parent)
		if parent != nil && parent.Group != nil && parent.Group.Kind == GroupList {
			if ordered, _ := parent.Attrs["md.ordered"].(bool); ordered {
				listCounter[parent.ID]++
				b.WriteString("\n" + fmt.Sprintf("%d.", listCounter[parent.ID]) + " " + n.Text + "\n")
			} else {
				b.WriteString("\n- " + n.Text + "\n")
			}
		} else {
			b.WriteString("\n- " + n.Text + "\n")
		}
	case LabelCode:
		lang, _ := n.Attrs["md.lang"].(string)
		b.WriteString("\n```" + lang + "\n" + strings.TrimRight(n.Text, "\n") + "\n```\n")
	case LabelTable:
		b.WriteString("\n" + tableMarkdown(n.Table) + "\n")
	case LabelPicture:
		b.WriteString("![alt](" + mediaRefURL(doc, n.Media) + ")\n")
	case LabelFormula:
		b.WriteString("\n$$" + n.Text + "$$\n")
	case LabelUnknown:
		if n.Text != "" {
			b.WriteString("\n" + n.Text + "\n")
		}
	case LabelGroup:
		// 容器本身不输出内容，只递归子节点。
	}

	for _, c := range n.Children {
		exportNode(doc, c, b, listCounter)
	}
}

// tableMarkdown 把表格数据渲染为管道表格。
func tableMarkdown(td *TableData) string {
	if td == nil {
		return ""
	}
	var b strings.Builder
	for i, row := range td.Cells {
		cells := make([]string, len(row))
		for j, c := range row {
			// 管道转义防破坏表格结构；格内换行以行内 <br/> 表达（管道表
			// 无法容纳真实换行，评测器与常见渲染器均按 br 节点处理）。
			// 嵌套表（真嵌套语义）平铺为转义管道行以 <br/> 连接——文本
			// 不丢失且不破坏外层管道结构。
			cellText := c.Text
			if len(c.NestedTables) > 0 {
				var nb strings.Builder
				for _, nt := range c.NestedTables {
					for _, nrow := range tableMarkdownNestedRows(nt) {
						if nb.Len() > 0 {
							nb.WriteString("<br/>")
						}
						nb.WriteString(nrow)
					}
				}
				if cellText != "" {
					nb.WriteString("<br/>")
				}
				cellText += nb.String()
			}
			cells[j] = strings.NewReplacer("|", "\\|", "\n", "<br/>").Replace(cellText)
		}
		b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
		if i == 0 {
			b.WriteString("|" + strings.Repeat(" --- |", len(cells)) + "\n")
		}
	}
	return b.String()
}

// tableMarkdownNestedRows 把嵌套表平铺为转义管道行（md 格内 <br/> 连接用）。
func tableMarkdownNestedRows(td *TableData) []string {
	var rows []string
	for _, row := range td.Cells {
		cells := make([]string, len(row))
		for j, c := range row {
			cells[j] = strings.NewReplacer("|", "\\|", "\n", "<br/>").Replace(c.Text)
			for _, nt := range c.NestedTables { // 递归平铺更深嵌套
				cells[j] += "<br/>" + strings.Join(tableMarkdownNestedRows(nt), "<br/>")
			}
		}
		rows = append(rows, strings.Join(cells, " | "))
	}
	return rows
}

// mediaRefURL 返回图片节点的引用地址，无引用时返回空串。
func mediaRefURL(doc *Document, ref *MediaRef) string {
	if ref == nil || ref.Index < 0 || ref.Index >= len(doc.Media) {
		return ""
	}
	return doc.Media[ref.Index].Ref
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
