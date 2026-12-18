package owl

import (
	"context"
	"encoding/csv"
	"io"
	"strings"
)

// parseCSV parses CSV into IR: the whole file projects as one table node with
// the first row as header.
func parseCSV(ctx context.Context, doc *Document, data []byte) error {
	return parseDelimited(ctx, doc, data, ',')
}

// parseTSV parses TSV into IR; same structure as CSV, tab-delimited.
func parseTSV(ctx context.Context, doc *Document, data []byte) error {
	return parseDelimited(ctx, doc, data, '\t')
}

// parseDelimited parses delimited table text: first row as header, row width is
// the max column count across records, short rows padded with empty cells.
func parseDelimited(ctx context.Context, doc *Document, data []byte, comma rune) error {
	r := csv.NewReader(strings.NewReader(string(data)))
	r.Comma = comma
	r.FieldsPerRecord = -1 // allow variable field counts; short rows are padded with empty cells below.
	var records [][]string
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		records = append(records, rec)
	}
	if len(records) == 0 {
		return ErrEmptySource
	}

	cols := 0
	for _, rec := range records {
		if len(rec) > cols {
			cols = len(rec)
		}
	}

	cells := make([][]Cell, len(records))
	for i, rec := range records {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		row := make([]Cell, cols)
		for j := 0; j < cols; j++ {
			cell := Cell{}
			if j < len(rec) {
				cell.Text = rec[j]
			}
			if i == 0 {
				cell.Header = true
			}
			row[j] = cell
		}
		cells[i] = row
	}

	n := doc.NewNode()
	node := doc.Node(n)
	node.Layer = LayerBody
	node.Type = LabelTable
	node.Table = &TableData{Rows: len(records), Cols: cols, Cells: cells}
	node.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorLine, Value: lineRange(1, len(records))}}}}
	doc.AddChild(doc.Root, n)
	return nil
}
