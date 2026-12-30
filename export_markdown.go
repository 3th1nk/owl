package owl

import (
	"fmt"
	"strings"
)

// Markdown projects the document into Markdown. IR is the central data;
// Markdown is a lossy projection: page furniture, hidden text, and notes
// layer are not emitted; inline styles are not preserved. Options apply to
// the export direction only (WithGFMTables).
func Markdown(doc *Document, opts ...Option) string {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	var b strings.Builder
	exportNode(doc, doc.Root, &b, map[NodeID]int{}, o.gfmTables)
	return b.String()
}

// exportNode recursively emits nodes. listCounter records the number of
// items emitted per ordered-list container; gfmTables selects the plain pipe
// table form over HTML-in-Markdown.
func exportNode(doc *Document, id NodeID, b *strings.Builder, listCounter map[NodeID]int, gfmTables bool) {
	n := doc.Node(id)
	if n == nil {
		return
	}
	// Page furniture, background, hidden text, and notes layer do not enter the Markdown projection.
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
		// Items with a real numbering marker (DOCX numbering restored) prefer
		// it; synthetic counting is only used for ordered containers without
		// markers (PDF path).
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
		// Tables are embedded as semantic HTML (HTML-in-md): both official
		// evaluation conventions (same md as MinerU's submissions) and RAG
		// downstream consume structure; pipe tables force a synthetic header
		// on headerless tables and distort cells containing | or newlines
		// (full OmniDocBench measurement: table TEDS 0.695 -> 0.733). True
		// nested tables are expressed natively in HTML rather than flattened.
		// WithGFMTables opts plain tables into the pipe form for readability.
		if gfmTables && gfmPlainTable(n.Table) {
			b.WriteString("\n" + tableGFM(n.Table) + "\n")
		} else {
			b.WriteString("\n" + tableHTML(n.Table) + "\n")
		}
	case LabelPicture:
		b.WriteString("![alt](" + mediaRefURL(doc, n.Media) + ")\n")
	case LabelFormula:
		b.WriteString("\n$$" + n.Text + "$$\n")
	case LabelUnknown:
		if n.Text != "" {
			b.WriteString("\n" + n.Text + "\n")
		}
	case LabelGroup:
		// Container emits no content itself; only recurse into children.
	}

	for _, c := range n.Children {
		exportNode(doc, c, b, listCounter, gfmTables)
	}
}

// gfmPlainTable reports whether a table can round-trip through the GFM pipe
// form without structural loss: no spans and no nested tables.
func gfmPlainTable(td *TableData) bool {
	if td == nil || len(td.Cells) == 0 {
		return false
	}
	for _, row := range td.Cells {
		for _, c := range row {
			if c.RowSpan > 1 || c.ColSpan > 1 || len(c.NestedTables) > 0 {
				return false
			}
		}
	}
	return true
}

// tableGFM renders a plain table as a GFM pipe table. The first row becomes
// the header (synthesized empty when the table is headerless, per GFM's
// mandatory header row); pipes are escaped and cell newlines become <br/>.
func tableGFM(td *TableData) string {
	var b strings.Builder
	writeRow := func(row []Cell) {
		b.WriteString("|")
		for _, c := range row {
			b.WriteString(" " + gfmCellText(c.Text) + " |")
		}
		b.WriteString("\n")
	}
	firstRow := td.Cells[0]
	headerless := true
	for _, c := range firstRow {
		if c.Header {
			headerless = false
			break
		}
	}
	cols := len(firstRow)
	start := 0
	if headerless {
		// GFM requires a header row: synthesize empty cells above the separator.
		b.WriteString("|")
		for i := 0; i < cols; i++ {
			b.WriteString("   |")
		}
		b.WriteString("\n|")
		for i := 0; i < cols; i++ {
			b.WriteString(" --- |")
		}
		b.WriteString("\n")
		start = 0
	} else {
		writeRow(td.Cells[0]) // the header
		b.WriteString("|")
		for i := 0; i < cols; i++ {
			b.WriteString(" --- |")
		}
		b.WriteString("\n")
		start = 1
	}
	for _, row := range td.Cells[start:] {
		writeRow(row)
	}
	return strings.TrimRight(b.String(), "\n")
}

// gfmCellText escapes pipe-table-sensitive characters.
func gfmCellText(s string) string {
	s = strings.ReplaceAll(s, "|", `\|`)
	s = strings.ReplaceAll(s, "\r\n", "<br/>")
	s = strings.ReplaceAll(s, "\n", "<br/>")
	return s
}

// mediaRefURL returns the image node's reference URL, or empty if none.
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
