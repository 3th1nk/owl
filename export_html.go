package owl

import (
	"fmt"
	"strings"
)

// HTML 把文档投影为语义 HTML：标题 h1–h6、段落 p、列表 ul/ol、代码
// pre/code、表格 table（thead 收表头行、跨行跨列）、图片 img、公式
// $$…$$ 原文保留。页面家具、背景、隐藏文本与备注层不输出。
func HTML(doc *Document) string {
	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html>\n<head>\n<meta charset=\"utf-8\">\n")
	if title := firstTitle(doc); title != "" {
		b.WriteString("<title>" + escapeHTML(title) + "</title>\n")
	}
	b.WriteString("</head>\n<body>\n")
	htmlNode(doc, doc.Root, &b)
	b.WriteString("</body>\n</html>\n")
	return b.String()
}

// firstTitle 取文档首个标题节点的文本（<title> 用），无则回退源文件名。
func firstTitle(doc *Document) string {
	var title string
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		if n.Type == LabelTitle && n.Text != "" {
			title = n.Text
			return false
		}
		return title == ""
	})
	if title == "" {
		return doc.Source.Name
	}
	return title
}

// htmlNode 递归输出节点。列表容器整体输出 <ul>/<ol>（列表项的子树随
// li 内递归，承接嵌套列表）。
func htmlNode(doc *Document, id NodeID, b *strings.Builder) {
	n := doc.Node(id)
	if n == nil {
		return
	}
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return
	}

	switch n.Type {
	case LabelTitle, LabelSectionHeader:
		lvl := n.Level
		if lvl < 1 {
			lvl = 1
		}
		if lvl > 6 {
			lvl = 6
		}
		t := fmt.Sprint(lvl)
		b.WriteString("<h" + t + ">" + escapeHTML(n.Text) + "</h" + t + ">\n")
	case LabelText, LabelUnknown:
		if n.Text != "" {
			b.WriteString("<p>" + escapeHTML(n.Text) + "</p>\n")
		}
	case LabelListItem:
		// 列表容器内的项由容器统一输出；游离项按段落兜底。
		if parent := doc.Node(n.Parent); parent == nil || parent.Group == nil || parent.Group.Kind != GroupList {
			if n.Text != "" {
				b.WriteString("<p>" + escapeHTML(n.Text) + "</p>\n")
			}
		}
	case LabelCode:
		lang, _ := n.Attrs["md.lang"].(string)
		cls := ""
		if lang != "" {
			cls = ` class="language-` + escapeHTML(lang) + `"`
		}
		b.WriteString("<pre><code" + cls + ">" + escapeHTML(strings.TrimRight(n.Text, "\n")) + "</code></pre>\n")
	case LabelTable:
		b.WriteString(tableHTML(n.Table))
	case LabelPicture:
		alt := ""
		if n.Media != nil {
			alt = n.Media.Desc
		}
		b.WriteString(`<p><img src="` + escapeHTML(mediaRefURL(doc, n.Media)) + `" alt="` + escapeHTML(alt) + `"/></p>` + "\n")
	case LabelFormula:
		// 公式：MathML 显示（解析失败降级 latex 原文——转义会破坏对
		// 齐符等语义）。
		if mml := LatexToMathML(n.Text); mml != "" {
			b.WriteString(`<p class="formula">` + mml + `</p>` + "\n")
		} else {
			b.WriteString(`<p class="formula">$$` + n.Text + `$$</p>` + "\n")
		}
	case LabelGroup:
		if n.Group != nil && n.Group.Kind == GroupList {
			tag := "ul"
			if ordered, _ := n.Attrs["md.ordered"].(bool); ordered {
				tag = "ol"
			}
			b.WriteString("<" + tag + ">\n")
			for _, c := range n.Children {
				cn := doc.Node(c)
				if cn == nil || (cn.Text == "" && len(cn.Children) == 0) {
					continue
				}
				text := cn.Text
				// 有真实编号标签的项（DOCX 编号还原）并入内容。
				if marker, _ := cn.Attrs["docx.marker"].(string); marker != "" {
					text = marker + " " + text
				}
				b.WriteString("<li>" + escapeHTML(text))
				for _, gc := range cn.Children {
					htmlNode(doc, gc, b) // 嵌套列表等子结构随 li 内递归
				}
				b.WriteString("</li>\n")
			}
			b.WriteString("</" + tag + ">\n")
			return // 列表项已消费
		}
	}

	for _, c := range n.Children {
		htmlNode(doc, c, b)
	}
}

// tableHTML 把表格数据渲染为语义 HTML：带 Header 标记的行为 thead/th，
// 其余 tbody/td；跨度属性按持有格展开（网格中被跨度覆盖的零值格跳过，
// 与合并单元格口径一致）；格内换行以 <br/> 表达。content_list 的
// table_body 复用同一实现。
func tableHTML(td *TableData) string {
	if td == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("<table>\n")
	head := 0
	for head < len(td.Cells) && rowHasHeader(td.Cells[head]) {
		head++
	}
	occupied := map[[2]int]bool{}
	writeRows := func(rows [][]Cell, firstRow int, header bool) {
		for r, row := range rows {
			rowIdx := firstRow + r // 全局行号，供跨度占用记录
			b.WriteString("<tr>")
			for c, cell := range row {
				if occupied[[2]int{rowIdx, c}] {
					continue // 被上方/左侧跨度覆盖
				}
				rs, cs := cell.RowSpan, cell.ColSpan
				if rs < 1 {
					rs = 1
				}
				if cs < 1 {
					cs = 1
				}
				for i := 0; i < rs; i++ {
					for j := 0; j < cs; j++ {
						if i+j > 0 {
							occupied[[2]int{rowIdx + i, c + j}] = true
						}
					}
				}
				tag := "td"
				if header || cell.Header {
					tag = "th"
				}
				attrs := ""
				if rs > 1 {
					attrs += fmt.Sprintf(` rowspan="%d"`, rs)
				}
				if cs > 1 {
					attrs += fmt.Sprintf(` colspan="%d"`, cs)
				}
				b.WriteString("<" + tag + attrs + ">" + cellHTMLText(cell.Text))
				for _, nt := range cell.NestedTables { // 真嵌套：格内子表（docling 同款形态）
					b.WriteString("\n" + tableHTML(nt))
				}
				b.WriteString("</" + tag + ">")
			}
			b.WriteString("</tr>\n")
		}
	}
	if head > 0 {
		b.WriteString("<thead>\n")
		writeRows(td.Cells[:head], 0, true)
		b.WriteString("</thead>\n")
	}
	if head < len(td.Cells) {
		b.WriteString("<tbody>\n")
		writeRows(td.Cells[head:], head, false)
		b.WriteString("</tbody>\n")
	}
	b.WriteString("</table>\n")
	return b.String()
}

// rowHasHeader 判断一行是否含表头单元格。
func rowHasHeader(row []Cell) bool {
	for _, c := range row {
		if c.Header {
			return true
		}
	}
	return false
}

// cellHTMLText 转义单元格文本并以 <br/> 表达格内换行。
func cellHTMLText(s string) string {
	return strings.ReplaceAll(escapeHTML(s), "\n", "<br/>")
}

var htmlEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&#39;",
)

// escapeHTML 转义文本中的 HTML 敏感字符。
func escapeHTML(s string) string {
	return htmlEscaper.Replace(s)
}
