package owl

import (
	"fmt"
	"strings"
)

// HTML projects the document into semantic HTML: headings h1-h6, paragraphs
// p, lists ul/ol, code pre/code, tables table (thead for header rows,
// rowspan/colspan), images img, formulas kept as raw $$...$$. Page
// furniture, background, hidden text, and notes layer are not emitted.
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

// firstTitle returns the text of the document's first title node (for
// <title>), falling back to the source file name if absent.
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

// htmlNode recursively emits nodes. List containers are emitted as a whole
// as <ul>/<ol> (list item subtrees recurse inside li to preserve nested lists).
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
		b.WriteString("<h" + t + nodeAlignAttr(n) + ">" + escapeHTML(n.Text) + "</h" + t + ">\n")
	case LabelText, LabelUnknown:
		if n.Text != "" {
			b.WriteString("<p" + nodeAlignAttr(n) + ">" + escapeHTML(n.Text) + "</p>\n")
		}
	case LabelListItem:
		// Items inside a list container are emitted by the container; stray items fall back to paragraphs.
		if parent := doc.Node(n.Parent); parent == nil || parent.Group == nil || parent.Group.Kind != GroupList {
			if n.Text != "" {
				b.WriteString("<p" + nodeAlignAttr(n) + ">" + escapeHTML(n.Text) + "</p>\n")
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
		// Formula: MathML display (on parse failure fall back to raw latex --
		// escaping would break semantics such as alignment characters).
		if mml := latexToMathML(n.Text); mml != "" {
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
				// Items with a real numbering marker (DOCX numbering restored) merge it into the content.
				if marker, _ := cn.Attrs["docx.marker"].(string); marker != "" {
					text = marker + " " + text
				}
				b.WriteString("<li>" + escapeHTML(text))
				for _, gc := range cn.Children {
					htmlNode(doc, gc, b) // nested lists and other child structures recurse inside li
				}
				b.WriteString("</li>\n")
			}
			b.WriteString("</" + tag + ">\n")
			return // list items already consumed
		}
	}

	for _, c := range n.Children {
		htmlNode(doc, c, b)
	}
}

// cssAlignVal maps an IR Align constant to a CSS text-align value ("" when
// unset; left is the default and needs no declaration).
func cssAlignVal(align string) string {
	switch align {
	case AlignCenter:
		return "center"
	case AlignRight:
		return "right"
	case AlignJustify:
		return "justify"
	}
	return ""
}

// nodeAlignAttr returns a style attribute fragment carrying the node's
// alignment (empty for default alignment).
func nodeAlignAttr(n *Node) string {
	if n == nil || n.Style == nil {
		return ""
	}
	if v := cssAlignVal(n.Style.Align); v != "" {
		return ` style="text-align: ` + v + `"`
	}
	return ""
}

// tableHTML renders table data as semantic HTML: rows marked Header become
// thead/th, others tbody/td; span attributes expand at the owning cell
// (zero-value cells covered by spans in the grid are skipped, consistent
// with the merged-cell convention); in-cell newlines render as <br/>.
// content_list's table_body reuses this implementation.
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
			rowIdx := firstRow + r // global row index for span occupancy tracking
			b.WriteString("<tr>")
			for c, cell := range row {
				if occupied[[2]int{rowIdx, c}] {
					continue // covered by a span from above/left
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
				if cell.Style != nil {
					if v := cssAlignVal(cell.Style.Align); v != "" {
						attrs += ` style="text-align: ` + v + `"`
					}
				}
				b.WriteString("<" + tag + attrs + ">" + cellHTMLText(cell.Text))
				for _, nt := range cell.NestedTables { // true nesting: child table inside a cell (same shape as docling)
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

// rowHasHeader reports whether a row contains a header cell.
func rowHasHeader(row []Cell) bool {
	for _, c := range row {
		if c.Header {
			return true
		}
	}
	return false
}

// cellHTMLText escapes cell text and renders in-cell newlines as <br/>.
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

// escapeHTML escapes HTML-sensitive characters in text.
func escapeHTML(s string) string {
	return htmlEscaper.Replace(s)
}
