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
	b.WriteString(`<style>
table { border-collapse: collapse; margin: 1em 0; }
th, td { border: 1px solid #999; padding: 4px 8px; text-align: left; vertical-align: top; }
th { background: #f2f2f2; }
pre { background: #f6f8fa; border: 1px solid #dddddd; padding: 8px 10px; overflow: auto; }
code { font-family: monospace; }
p.formula { text-align: center; margin: 1em 0; }
img { max-width: 100%; height: auto; }
</style>
`)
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
		b.WriteString("<h" + t + nodeAlignAttr(n) + ">" + htmlLink(n.Text, n.Links) + "</h" + t + ">\n")
	case LabelText, LabelUnknown:
		if n.Text != "" {
			b.WriteString("<p" + nodeAlignAttr(n) + ">" + htmlLink(n.Text, n.Links) + "</p>\n")
		}
	case LabelListItem:
		// Items inside a list container are emitted by the container; stray items fall back to paragraphs.
		if parent := doc.Node(n.Parent); parent == nil || parent.Group == nil || parent.Group.Kind != GroupList {
			if n.Text != "" {
				b.WriteString("<p" + nodeAlignAttr(n) + ">" + htmlLink(n.Text, n.Links) + "</p>\n")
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
			ordered, _ := n.Attrs["md.ordered"].(bool)
			writeListHTML(doc, b, n.Children, ordered,
				func(cn *Node, b *strings.Builder) {
					b.WriteString(listItemHTMLText(cn))
				},
				func(cn *Node, b *strings.Builder) {
					for _, gc := range cn.Children {
						htmlNode(doc, gc, b) // nested lists and other child structures recurse inside li
					}
				})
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
				b.WriteString("<" + tag + attrs + ">" + cellHTMLTextLinks(cell.Text, cell.Links))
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

// listItemLevel returns a list item's nesting depth: structural GroupList
// nesting minus the container level, elevated by flat-backend level attrs
// (pdf.level, docx.level, doc.level, pptx.level). This is the single depth
// source for every exporter.
func listItemLevel(doc *Document, n *Node) int {
	depth := 0
	for pid := n.Parent; pid != 0 && pid != doc.Root; {
		p := doc.Node(pid)
		if p == nil || p.Parent == pid {
			break
		}
		if p.Type == LabelGroup && p.Group != nil && p.Group.Kind == GroupList {
			depth++
		}
		pid = p.Parent
	}
	if depth > 0 {
		depth--
	}
	for _, key := range []string{"pdf.level", "docx.level", "doc.level", "pptx.level"} {
		if lv, ok := n.Attrs[key].(int); ok && lv > depth {
			depth = lv
		}
	}
	if depth < 0 {
		return 0
	}
	return depth
}

// listCounterKey identifies one ordered list slot: a container plus a nesting
// level, so flat-level lists number each level independently.
type listCounterKey struct {
	container NodeID
	level     int
}

// nextOrderedListNumber advances the ordered counter for (container, level)
// and resets deeper levels so a new parent item restarts nested sublists.
func nextOrderedListNumber(counters map[listCounterKey]int, container NodeID, level int) int {
	for k := range counters {
		if k.container == container && k.level > level {
			delete(counters, k)
		}
	}
	key := listCounterKey{container: container, level: level}
	counters[key]++
	return counters[key]
}

// listItemHTMLText renders one list item's text (link + restored numbering
// marker) as HTML.
func listItemHTMLText(cn *Node) string {
	text := htmlLink(cn.Text, cn.Links)
	// Items with a real numbering marker (DOCX numbering restored) merge it into the content.
	if marker, _ := cn.Attrs["docx.marker"].(string); marker != "" {
		text = marker + " " + text
	}
	return text
}

// writeListHTML renders a list container's direct children, nesting items by
// listItemLevel so both structural nested lists and flat level attributes
// (DOCX/PPTX/DOC/PDF) produce nested <ul>/<ol> markup.
func writeListHTML(doc *Document, b *strings.Builder, children []NodeID, ordered bool,
	writeItem func(cn *Node, b *strings.Builder),
	writeChildren func(cn *Node, b *strings.Builder)) {
	type listEntry struct {
		cn    *Node
		level int
	}
	var entries []listEntry
	base, prev := -1, -1
	for _, c := range children {
		cn := doc.Node(c)
		if cn == nil || (cn.Text == "" && len(cn.Children) == 0) {
			continue
		}
		lv := listItemLevel(doc, cn)
		if base < 0 {
			base = lv
		}
		rel := lv - base
		if rel < 0 {
			rel = 0
		}
		if prev >= 0 && rel > prev+1 {
			rel = prev + 1
		}
		entries = append(entries, listEntry{cn: cn, level: rel})
		prev = rel
	}
	tag := "ul"
	if ordered {
		tag = "ol"
	}
	var writeLevel func(idx, level int) int
	writeLevel = func(idx, level int) int {
		b.WriteString("<" + tag + ">\n")
		for idx < len(entries) {
			e := entries[idx]
			if e.level < level {
				break
			}
			b.WriteString("<li>")
			writeItem(e.cn, b)
			writeChildren(e.cn, b)
			idx++
			if idx < len(entries) && entries[idx].level > level {
				idx = writeLevel(idx, level+1)
			}
			b.WriteString("</li>\n")
		}
		b.WriteString("</" + tag + ">\n")
		return idx
	}
	writeLevel(0, 0)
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

// htmlLink returns escaped text wrapped in an anchor when the node carries a
// single link target (multi-target nodes stay plain text, matching PDF).
func htmlLink(text string, links []string) string {
	if len(links) == 1 && links[0] != "" {
		return `<a href="` + escapeHTML(links[0]) + `">` + escapeHTML(text) + `</a>`
	}
	return escapeHTML(text)
}

// cellHTMLTextLinks renders cell text with an optional single link target.
func cellHTMLTextLinks(text string, links []string) string {
	if len(links) == 1 && links[0] != "" {
		return `<a href="` + escapeHTML(links[0]) + `">` + cellHTMLText(text) + `</a>`
	}
	return cellHTMLText(text)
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
