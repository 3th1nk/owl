package owl

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// CellFormat is one deduplicated entry of the document-level styles
// dictionary: an IR Style plus the cell's number format code. It exists on
// the wire only — MarshalJSON interns repeated styles into it and
// UnmarshalJSON resolves them back into nodes and cells.
type CellFormat struct {
	Style        *Style `json:"style,omitempty"`
	NumberFormat string `json:"number_format,omitempty"`
}

// styleKey builds the dictionary key of a style + number format pair.
func styleKey(s *Style, nf string) string {
	if s == nil {
		return "\x00nf:" + nf
	}
	return "st:" + s.FontName + "|" + fnum(s.FontSize) + "|" + bstr(s.Bold) + "|" + bstr(s.Italic) +
		"|" + s.Underline + "|" + bstr(s.Strike) + "|" + s.VertAlign + "|" + s.Color +
		"|" + s.Highlight + "|" + s.Align + "|\x00nf:" + nf
}

func fnum(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

func bstr(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// cloneStyle copies a style value into a fresh allocation.
func cloneStyle(s *Style) Style {
	if s == nil {
		return Style{}
	}
	return *s
}

// MarshalJSON serializes a document to JSON. The JSON form of the IR is a
// public contract and round-trips losslessly.
//
// Styles repeated across nodes and table cells are interned into the
// document-level styles dictionary: those sites carry a "style_ref" index
// instead of the inline object, and single-use styles stay inline. This
// keeps bulk cell grids (the dominant IR size driver) compact. The document
// is restored before returning.
func MarshalJSON(doc *Document) ([]byte, error) {
	if doc == nil {
		return nil, ErrEmptySource
	}
	table := internStyles(doc)
	defer restoreStyles(doc, table)
	return json.Marshal(doc)
}

// UnmarshalJSON restores a document from JSON, validates the schema version
// and resolves style dictionary references back into nodes and cells.
func UnmarshalJSON(data []byte) (*Document, error) {
	var doc Document
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Schema != SchemaVersion {
		return nil, fmt.Errorf("owl: schema version mismatch, want %d, got %d", SchemaVersion, doc.Schema)
	}
	resolveStyles(&doc)
	return &doc, nil
}

// internStyles interns repeated styles into doc.Styles and returns the
// dictionary (in first-use order).
func internStyles(doc *Document) []CellFormat {
	counts := map[string]int{}
	records := map[string]CellFormat{}
	order := []string{}
	styles := []CellFormat{}

	var scanStyle func(s *Style, nf string)
	scanStyle = func(s *Style, nf string) {
		key := styleKey(s, nf)
		if _, seen := counts[key]; !seen {
			counts[key] = 0
			order = append(order, key)
			st := cloneStyle(s)
			records[key] = CellFormat{Style: &st, NumberFormat: nf}
		}
		counts[key]++
	}

	var scanTable func(td *TableData)
	scanTable = func(td *TableData) {
		for _, row := range td.Cells {
			for j := range row {
				c := &row[j]
				if c.Style != nil {
					scanStyle(c.Style, c.NumberFormat)
				} else if c.NumberFormat != "" {
					scanStyle(nil, c.NumberFormat)
				}
				for _, nt := range c.NestedTables {
					scanTable(nt)
				}
			}
		}
	}

	var walkNode func(n *Node)
	walkNode = func(n *Node) {
		if n.Style != nil {
			scanStyle(n.Style, "")
		}
		if n.Table != nil {
			scanTable(n.Table)
		}
		for _, c := range n.Children {
			walkNode(doc.Node(c))
		}
	}
	walkNode(doc.Node(doc.Root))

	// dictionary: keys used more than once, in first-use order
	for _, key := range order {
		if counts[key] >= 2 {
			styles = append(styles, records[key])
		}
	}
	index := map[string]int{}
	for i, e := range styles {
		index[styleKey(e.Style, e.NumberFormat)] = i
	}
	doc.Styles = styles

	// rewrite pass: repeated styles become references into the dictionary;
	// single-use styles stay inline.
	rewriteTable := func(td *TableData, counts map[string]int, index map[string]int) {
		var walkRows func(cells [][]Cell)
		walkRows = func(cells [][]Cell) {
			for _, row := range cells {
				for j := range row {
					c := &row[j]
					key := styleKey(c.Style, c.NumberFormat)
					if counts[key] >= 2 {
						if idx, ok := index[key]; ok {
							i := idx
							c.StyleRef = &i
							c.Style = nil
							c.NumberFormat = ""
						}
					}
					for _, nt := range c.NestedTables {
						walkRows(nt.Cells)
					}
				}
			}
		}
		walkRows(td.Cells)
	}
	var rewriteNode func(n *Node)
	rewriteNode = func(n *Node) {
		if n.Style != nil {
			key := styleKey(n.Style, "")
			if counts[key] >= 2 {
				if idx, ok := index[key]; ok {
					i := idx
					n.StyleRef = &i
					n.Style = nil
				}
			}
		}
		if n.Table != nil {
			rewriteTable(n.Table, counts, index)
		}
		for _, c := range n.Children {
			rewriteNode(doc.Node(c))
		}
	}
	rewriteNode(doc.Node(doc.Root))
	return styles
}

// resolveStyles replaces style dictionary references with the referenced
// records and clears the dictionary (round-trip back to the inline form).
func resolveStyles(doc *Document) {
	if len(doc.Styles) == 0 {
		return
	}
	var walkNode func(n *Node)
	walkNode = func(n *Node) {
		if n.StyleRef != nil && *n.StyleRef < len(doc.Styles) {
			rec := doc.Styles[*n.StyleRef]
			if rec.Style != nil {
				st := *rec.Style
				n.Style = &st
			}
			n.StyleRef = nil
		}
		if n.Table != nil {
			resolveTable(n.Table, doc.Styles)
		}
		for _, c := range n.Children {
			walkNode(doc.Node(c))
		}
	}
	walkNode(doc.Node(doc.Root))
	doc.Styles = nil
}

// resolveTable resolves dictionary references inside table cells (including
// nested tables).
func resolveTable(td *TableData, styles []CellFormat) {
	for _, row := range td.Cells {
		for j := range row {
			c := &row[j]
			if c.StyleRef != nil && *c.StyleRef < len(styles) {
				rec := styles[*c.StyleRef]
				if rec.Style != nil {
					st := *rec.Style
					c.Style = &st
				}
				c.NumberFormat = rec.NumberFormat
			}
			c.StyleRef = nil
			for _, nt := range c.NestedTables {
				resolveTable(nt, styles)
			}
		}
	}
}

// restoreStyles undoes the interning mutation after marshaling.
func restoreStyles(doc *Document, table []CellFormat) {
	if doc.Styles == nil {
		return
	}
	var walkNode func(n *Node)
	walkNode = func(n *Node) {
		if n.StyleRef != nil && *n.StyleRef < len(table) {
			rec := table[*n.StyleRef]
			if rec.Style != nil {
				st := *rec.Style
				n.Style = &st
			}
			n.StyleRef = nil
		}
		if n.Table != nil {
			restoreTable(n.Table, table)
		}
		for _, c := range n.Children {
			walkNode(doc.Node(c))
		}
	}
	walkNode(doc.Node(doc.Root))
	doc.Styles = nil
}

// restoreTable undoes the interning mutation inside table cells.
func restoreTable(td *TableData, table []CellFormat) {
	for _, row := range td.Cells {
		for j := range row {
			c := &row[j]
			if c.StyleRef != nil && *c.StyleRef < len(table) {
				rec := table[*c.StyleRef]
				if rec.Style != nil {
					st := *rec.Style
					c.Style = &st
				}
				c.NumberFormat = rec.NumberFormat
			}
			c.StyleRef = nil
			for _, nt := range c.NestedTables {
				restoreTable(nt, table)
			}
		}
	}
}
