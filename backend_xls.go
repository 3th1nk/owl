package owl

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/3th1nk/owl/internal/cfb"
	"github.com/3th1nk/owl/internal/xls"
)

// parseXLS parses Excel 97-2003 binary workbooks: one sheet container per
// worksheet plus table and embedded picture nodes.
func parseXLS(ctx context.Context, doc *Document, data []byte, password string, store ResourceStore) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	stream, err := openXLSStream(data)
	if err != nil {
		return err
	}
	sheets, err := xls.ParseCtx(ctx, stream, password)
	if err != nil {
		if errors.Is(err, xls.ErrPasswordRequired) {
			return fmt.Errorf("%w: %v", ErrPasswordRequired, err)
		}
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
				cells[j] = xlsCellToIR(c)
			}
			td.Cells[i] = cells
		}
		if td.Rows > 0 || td.Cols > 0 {
			tableID := doc.NewNode()
			t := doc.Node(tableID)
			t.Layer = LayerBody
			t.Type = LabelTable
			t.Table = td
			t.Prov = xlsSheetProv(sh.Name, 1, 1, td.Cols, td.Rows)
			doc.AddChild(groupID, tableID)
		}
		for _, chart := range sh.Charts {
			if chart.NumRows == 0 || chart.NumCols == 0 {
				continue
			}
			ct := &TableData{Rows: chart.NumRows, Cols: chart.NumCols, Cells: make([][]Cell, len(chart.Cells))}
			for i, row := range chart.Cells {
				cells := make([]Cell, len(row))
				for j, c := range row {
					cells[j] = xlsCellToIR(c)
				}
				ct.Cells[i] = cells
			}
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTable
			n.Table = ct
			n.Attrs = Attrs{"xls.part": "chart", "xls.row": chart.Row, "xls.col": chart.Col}
			n.Prov = xlsSheetProv(sh.Name, chart.Col+1, chart.Row+1, chart.Col+chart.NumCols, chart.Row+chart.NumRows)
			doc.AddChild(groupID, id)
		}
		for _, img := range sh.Images {
			if err := ctxErr(ctx); err != nil {
				return err
			}
			idx := len(doc.Media)
			ext := img.Ext
			if ext == "" {
				ext = "bin"
			}
			ref := "xls-img-" + strconv.Itoa(idx) + "." + ext
			m := Media{Ref: ref, MIMEType: img.MIME}
			storeMedia(ctx, store, &m, ref, img.Data)
			doc.Media = append(doc.Media, m)
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelPicture
			n.Media = &MediaRef{Index: idx}
			n.Attrs = Attrs{"xls.row": img.Row, "xls.col": img.Col}
			n.Prov = xlsSheetProv(sh.Name, img.Col+1, img.Row+1, img.Col+1, img.Row+1)
			doc.AddChild(groupID, id)
		}
	}
	return nil
}

// openXLSStream opens the CFB Workbook stream (or BIFF5 Book stream).
func openXLSStream(data []byte) ([]byte, error) {
	f, err := cfb.Open(data)
	if err != nil {
		return nil, err
	}
	stream, err := f.Stream("Workbook")
	if err != nil {
		if b, err2 := f.Stream("Book"); err2 == nil {
			return b, nil
		}
		return nil, fmt.Errorf("xls: %w", err)
	}
	return stream, nil
}

// xlsCellToIR maps one internal XLS cell to the IR cell shape.
func xlsCellToIR(c xls.Cell) Cell {
	oc := Cell{Text: c.Text, RowSpan: c.RowSpan, ColSpan: c.ColSpan, Header: c.Header}
	if c.Style != nil {
		oc.Style = &Style{FontName: c.Style.Name, FontSize: c.Style.Size, Bold: c.Style.Bold, Italic: c.Style.Italic}
	}
	if a := alignStyle(c.Align); a != "" {
		if oc.Style != nil {
			oc.Style.Align = a
		} else {
			oc.Style = &Style{Align: a}
		}
	}
	if c.Link != "" {
		oc.Links = []string{c.Link}
	}
	oc.Comment = c.Comment
	oc.CommentAuthor = c.CommentAuthor
	if len(c.Runs) > 0 {
		runs := make([]map[string]any, 0, len(c.Runs))
		for _, r := range c.Runs {
			if f := r.Font; f != nil {
				runs = append(runs, richRunEntry(r.Start, f.Name, f.Size, f.Bold, f.Italic))
			} else {
				runs = append(runs, richRunEntry(r.Start, "", 0, false, false))
			}
		}
		oc.Attrs = Attrs{"xls.rich_runs": runs}
	}
	return oc
}

// xlsSheetProv locates an object to its sheet and covered cell range
// (1-based inclusive bounds).
func xlsSheetProv(sheet string, colLo, rowLo, colHi, rowHi int) []Provenance {
	if sheet == "" || colHi < colLo || rowHi < rowLo {
		return nil
	}
	return []Provenance{{Locators: []Locator{
		{Kind: LocatorSheet, Value: sheet},
		{Kind: LocatorRange, Value: colName(colLo) + strconv.Itoa(rowLo) + ":" + colName(colHi) + strconv.Itoa(rowHi)},
	}}}
}
