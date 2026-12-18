package owl

import "strings"

// Text projects a document to plain text: titles, body, code, and notes each
// occupy their own paragraph, with table rows separated by tabs. Page furniture
// and hidden text are omitted (notes are real document content and included in
// the plain-text projection; the Markdown presentation projection still excludes
// them).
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
				// Real numbering labels of list items are included in the text
				// (plain-text projection linearizes document content; the number
				// in "1.1. Section" is content).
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

// tableText renders table data as tab-separated text.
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
				for _, nt := range c.NestedTables { // flatten nested tables to preserve text shape (legacy behavior)
					nest(nt)
				}
			}
			b.WriteString(strings.Join(cells, "\t") + "\n")
		}
	}
	nest(td)
	return strings.TrimRight(b.String(), "\n")
}
