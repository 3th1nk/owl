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
	exportNode(doc, doc.Root, &b, map[listCounterKey]int{}, o.gfmTables, nil)
	return b.String()
}

// MarkdownSpan maps one emitted Markdown block back to its source.
type MarkdownSpan struct {
	Start int          `json:"start"`          // byte offset in the Markdown string, inclusive (Go string indexing)
	End   int          `json:"end"`            // byte offset, exclusive; the span covers exactly the bytes the node wrote, including its surrounding blank-line separators
	Node  NodeID       `json:"node"`           // contributing IR node (pool identifier)
	Prov  []Provenance `json:"prov,omitempty"` // all source locations of the node (a paragraph merged across two PDF pages carries both page rectangles); empty for backends without provenance
}

// MarkdownMapped projects the document to Markdown and maps every emitted
// block back to its source, the same projection Markdown produces. Spans are
// byte-offset ranges in the returned string, in output order, one per content
// node (containers emit no spans; their children do). Consumers resolve
// md[span.Start:span.End] for display or citation, and span.Prov for the
// originating page rectangle, anchor, DOM path or line range. Which prov
// fields are filled depends on the backend; see the provenance coverage table
// in docs/ir-schema.md.
func MarkdownMapped(doc *Document, opts ...Option) (string, []MarkdownSpan) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	var b strings.Builder
	var spans []MarkdownSpan
	exportNode(doc, doc.Root, &b, map[listCounterKey]int{}, o.gfmTables, &spans)
	return b.String(), spans
}

// exportNode recursively emits nodes. listCounter records the number of
// items emitted per ordered-list container; gfmTables selects the plain pipe
// table form over HTML-in-Markdown; spans (when non-nil) records the output
// range of every node's own content.
func exportNode(doc *Document, id NodeID, b *strings.Builder, listCounter map[listCounterKey]int, gfmTables bool, spans *[]MarkdownSpan) {
	n := doc.Node(id)
	if n == nil {
		return
	}
	// Page furniture, background, hidden text, and notes layer do not enter the Markdown projection.
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return
	}

	start := b.Len()
	switch n.Type {
	case LabelTitle, LabelSectionHeader:
		b.WriteString("\n" + strings.Repeat("#", maxInt(n.Level, 1)) + " " + mdLink(n.Text, n.Links) + "\n")
	case LabelText:
		if n.Text != "" {
			b.WriteString("\n" + mdLink(n.Text, n.Links) + "\n")
		}
	case LabelListItem:
		// Items with a real numbering marker (DOCX numbering restored) prefer
		// it; synthetic counting is only used for ordered containers without
		// markers (PDF path). Nesting depth indents wrapped list markers.
		level := listItemLevel(doc, n)
		indent := strings.Repeat("    ", level)
		text := mdLink(n.Text, n.Links)
		if marker, _ := n.Attrs["docx.marker"].(string); marker != "" {
			b.WriteString("\n" + indent + marker + " " + text + "\n")
			break
		}
		parent := doc.Node(n.Parent)
		if parent != nil && parent.Group != nil && parent.Group.Kind == GroupList {
			if ordered, _ := parent.Attrs["md.ordered"].(bool); ordered {
				num := nextOrderedListNumber(listCounter, parent.ID, level)
				b.WriteString("\n" + indent + fmt.Sprintf("%d.", num) + " " + text + "\n")
			} else {
				b.WriteString("\n" + indent + "- " + text + "\n")
			}
		} else {
			b.WriteString("\n" + indent + "- " + text + "\n")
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
	if spans != nil && b.Len() > start {
		*spans = append(*spans, MarkdownSpan{Start: start, End: b.Len(), Node: id, Prov: n.Prov})
	}

	for _, c := range n.Children {
		exportNode(doc, c, b, listCounter, gfmTables, spans)
	}
}

// mdLink wraps text as a Markdown link when the node carries one target;
// brackets in the label and spaces/parens in the destination are escaped.
func mdLink(text string, links []string) string {
	if len(links) != 1 || links[0] == "" {
		return text
	}
	label := strings.NewReplacer(
		`\`, `\\`,
		`[`, `\[`,
		`]`, `\]`,
		`*`, `\*`,
		`_`, `\_`,
		"`", "\\`",
	).Replace(text)
	url := links[0]
	if strings.ContainsAny(url, " \t\r\n()<>") {
		url = "<" + strings.NewReplacer("<", "%3C", ">", "%3E", "\r", "%0D", "\n", "%0A").Replace(url) + ">"
	}
	return "[" + label + "](" + url + ")"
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
