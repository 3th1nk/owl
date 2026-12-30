package owl

import (
	"bytes"
	"strings"
)

// Tables returns the document's tables in document order. Nested tables are
// reachable through TableData.NestedTables and are not returned separately.
func Tables(doc *Document) []*TableData {
	var out []*TableData
	var walk func(id NodeID)
	walk = func(id NodeID) {
		n := doc.Node(id)
		if n == nil {
			return
		}
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return
		}
		if n.Type == LabelTable && n.Table != nil {
			out = append(out, n.Table)
		}
		for _, c := range n.Children {
			walk(c)
		}
	}
	walk(doc.Root)
	return out
}

// CSVTable renders one table as CSV: RFC 4180 quoting (cells containing
// comma, quote, CR or LF are double-quoted with embedded quotes doubled), LF
// line endings, UTF-8. The rectangular grid is emitted as-is: span-covered
// placeholder slots become empty cells. Cell text is kept verbatim (no
// numeric coercion); nested tables are not serialized.
func CSVTable(td *TableData) []byte {
	var b bytes.Buffer
	for _, row := range td.Cells {
		for i, c := range row {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(csvQuote(c.Text))
		}
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// TSVTable renders one table as tab-separated values. TSV has no quoting
// convention, so tabs and newlines inside cells fold to spaces; other text is
// kept verbatim.
func TSVTable(td *TableData) []byte {
	var b bytes.Buffer
	for _, row := range td.Cells {
		for i, c := range row {
			if i > 0 {
				b.WriteByte('\t')
			}
			r := strings.NewReplacer("\t", " ", "\r", " ", "\n", " ").Replace(c.Text)
			b.WriteString(r)
		}
		b.WriteByte('\n')
	}
	return b.Bytes()
}

// csvQuote quotes a cell when the value contains CSV-sensitive characters.
func csvQuote(s string) string {
	if !strings.ContainsAny(s, ",\"\r\n") {
		return s
	}
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
