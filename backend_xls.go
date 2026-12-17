package owl

import (
	"context"
	"fmt"

	"github.com/3th1nk/owl/internal/cfb"
	"github.com/3th1nk/owl/internal/xls"
)

// parseXLS 解析 Excel 97-2003 二进制工作簿：每表一个 sheet 容器加表格节点。
func parseXLS(ctx context.Context, doc *Document, data []byte) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	f, err := cfb.Open(data)
	if err != nil {
		return err
	}
	stream, err := f.Stream("Workbook")
	if err != nil {
		if b, err2 := f.Stream("Book"); err2 == nil {
			stream = b
		} else {
			return fmt.Errorf("xls: %w", err)
		}
	}
	sheets, err := xls.Parse(stream)
	if err != nil {
		return err
	}
	for _, sh := range sheets {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		groupID := doc.NewNode()
		g := doc.Node(groupID)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupSheet, Label: sh.Name}
		g.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorSheet, Value: sh.Name}}}}
		if sh.Hidden {
			g.Attrs = Attrs{"xls.state": "hidden"}
		}
		doc.AddChild(doc.Root, groupID)

		td := &TableData{Rows: sh.Rows, Cols: sh.Cols, Cells: make([][]Cell, len(sh.Cells))}
		for i, row := range sh.Cells {
			cells := make([]Cell, len(row))
			for j, c := range row {
				oc := Cell{Text: c.Text, RowSpan: c.RowSpan, ColSpan: c.ColSpan, Header: c.Header}
				if c.Style != nil {
					oc.Style = &Style{FontName: c.Style.Name, FontSize: c.Style.Size, Bold: c.Style.Bold, Italic: c.Style.Italic}
				}
				if c.Link != "" {
					oc.Attrs = Attrs{"xls.link": c.Link}
				}
				cells[j] = oc
			}
			td.Cells[i] = cells
		}
		tableID := doc.NewNode()
		t := doc.Node(tableID)
		t.Layer = LayerBody
		t.Type = LabelTable
		t.Table = td
		doc.AddChild(groupID, tableID)
	}
	return nil
}
