package owl

import (
	"context"
	"encoding/csv"
	"io"
	"strings"
)

// parseCSV 把 CSV 解析为 IR：整个文件投影为一个表格节点，首行作表头。
func parseCSV(ctx context.Context, doc *Document, data []byte) error {
	return parseDelimited(ctx, doc, data, ',')
}

// parseTSV 把 TSV 解析为 IR，与 CSV 同构，分隔符为制表符。
func parseTSV(ctx context.Context, doc *Document, data []byte) error {
	return parseDelimited(ctx, doc, data, '\t')
}

// parseDelimited 按分隔符解析表格文本：首行作表头，行宽取各记录最大列数，
// 短行补空单元格。
func parseDelimited(ctx context.Context, doc *Document, data []byte, comma rune) error {
	r := csv.NewReader(strings.NewReader(string(data)))
	r.Comma = comma
	r.FieldsPerRecord = -1 // 允许各行列数不同，短列由下方补空单元格。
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
