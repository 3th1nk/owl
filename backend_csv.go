package owl

import (
	"encoding/csv"
	"strings"
)

// parseCSV 把 CSV 解析为 IR：整个文件投影为一个表格节点，首行作表头。
func parseCSV(doc *Document, data []byte) error {
	return parseDelimited(doc, data, ',')
}

// parseTSV 把 TSV 解析为 IR，与 CSV 同构，分隔符为制表符。
func parseTSV(doc *Document, data []byte) error {
	return parseDelimited(doc, data, '\t')
}

// parseDelimited 按分隔符解析表格文本：首行作表头，行宽取各记录最大列数，
// 短行补空单元格。
func parseDelimited(doc *Document, data []byte, comma rune) error {
	r := csv.NewReader(strings.NewReader(string(data)))
	r.Comma = comma
	r.FieldsPerRecord = -1 // 允许各行列数不同，短列由下方补空单元格。
	records, err := r.ReadAll()
	if err != nil {
		return err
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
