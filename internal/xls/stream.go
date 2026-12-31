package xls

import (
	"context"
	"errors"
)

// StreamCtx parses a Workbook stream and calls yield for each non-empty row
// of each worksheet in sheet order. row is the 1-based worksheet row number
// and cells follow Parse's grid projection (values, styles, alignment,
// hyperlinks, comments, rich runs, merged spans, header heuristic) without
// trailing empty-cell padding to the sheet-wide column count; empty rows and
// chart/image sheets emit no rows. yield returning a non-nil error stops the
// stream and is returned unchanged.
func StreamCtx(ctx context.Context, workbook []byte, password string, yield func(sheet string, row int, cells []Cell) error) error {
	return StreamSheetsCtx(ctx, workbook, password, nil, yield)
}

// StreamSheetsCtx is StreamCtx with an optional per-sheet start hook called
// once for every accepted worksheet (including empty workbooks and chart
// sheets) before its rows; hidden carries the sheet visibility state. A hook
// or yield error stops the stream and is returned unchanged.
func StreamSheetsCtx(ctx context.Context, workbook []byte, password string, onSheet func(name string, hidden bool) error, yield func(sheet string, row int, cells []Cell) error) error {
	g, err := parseGlobals(ctx, workbook, password)
	if err != nil {
		return err
	}
	workbook = g.workbook
	accepted := false
	for idx, bs := range g.sheets {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if bs.sheetType == 0x02 {
			accepted = true
			if onSheet != nil {
				if err := onSheet(bs.name, bs.hidden); err != nil {
					return err
				}
			}
			continue
		}
		if bs.sheetType != 0x00 {
			continue
		}
		if bs.offset < 0 || bs.offset+4 > len(workbook) {
			continue
		}
		sb := &sheetBuilder{cells: map[int]map[int]rawCell{}, links: map[[2]int]string{}}
		if err := parseSheet(ctx, workbook, bs.offset, sb, g.sst, g.xfFmts, g.formats, g.date1904, g.biff8, g.codepage, g.bstore, idx, g.externSheets); err != nil {
			// One failed sheet must not fail the whole workbook — but a
			// cancellation is not a sheet failure and must abort.
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}
		accepted = true
		if onSheet != nil {
			if err := onSheet(bs.name, bs.hidden); err != nil {
				return err
			}
		}
		if err := sb.streamRows(ctx, bs.name, g, yield); err != nil {
			return err
		}
	}
	if !accepted {
		return errors.New("xls: no sheets parsed")
	}
	return nil
}

// streamRows emits the sheet's rows without materializing the full grid,
// mirroring build's grid bounds, styles, links, comments, merges and header
// heuristic (trailing empty cells trimmed, empty rows skipped).
func (sb *sheetBuilder) streamRows(ctx context.Context, name string, g *xlsGlobals, yield func(string, int, []Cell) error) error {
	maxRow, maxCol := -1, -1
	for r, m := range sb.cells {
		if r > maxRow {
			maxRow = r
		}
		for c := range m {
			if c > maxCol {
				maxCol = c
			}
		}
	}
	for _, mg := range sb.merges {
		if mg[1] > maxRow {
			maxRow = mg[1]
		}
		if mg[3] > maxCol {
			maxCol = mg[3]
		}
	}
	for _, note := range sb.notes {
		if note.row > maxRow {
			maxRow = note.row
		}
		if note.col > maxCol {
			maxCol = note.col
		}
	}
	if maxRow < 0 || maxCol < 0 {
		return nil
	}
	if maxRow > 65535 {
		maxRow = 65535
	}
	if maxCol > 255 {
		maxCol = 255
	}
	const maxCells = 4_000_000
	if int64(maxRow+1)*int64(maxCol+1) > maxCells {
		cols := maxCells / int64(maxRow+1)
		if cols < 1 {
			cols = 1
		}
		if int64(maxCol+1) > cols {
			maxCol = int(cols) - 1
		}
	}
	fontFor := func(xf int) *Font {
		if xf < 0 || xf >= len(g.xfFonts) {
			return nil
		}
		f, ok := fontAt(g.fonts, g.xfFonts[xf], g.biff8)
		if !ok {
			return nil
		}
		if f.Name == "" && f.Size == 0 && !f.Bold && !f.Italic {
			return nil
		}
		return &f
	}
	alignFor := func(xf int) string {
		if xf < 0 || xf >= len(g.xfAligns) {
			return ""
		}
		return g.xfAligns[xf]
	}
	headerFirst := false
	if maxRow > 0 {
		hasText, hasValue := false, false
		if m := sb.cells[0]; m != nil {
			for c, raw := range m {
				if c > maxCol {
					continue
				}
				if raw.text != "" {
					hasText = true
				}
				if raw.isValue {
					hasValue = true
				}
			}
		}
		headerFirst = hasText && !hasValue
	}
	ticks := 0
	for r := 0; r <= maxRow; r++ {
		if err := pollXlsCtx(ctx, &ticks); err != nil {
			return err
		}
		width := 0
		if m := sb.cells[r]; m != nil {
			for c := range m {
				if c >= 0 && c <= maxCol && c+1 > width {
					width = c + 1
				}
			}
		}
		for key := range sb.links {
			if key[0] == r && key[1] >= 0 && key[1] <= maxCol && key[1]+1 > width {
				width = key[1] + 1
			}
		}
		for _, note := range sb.notes {
			if note.row == r && note.col >= 0 && note.col <= maxCol && note.col+1 > width {
				width = note.col + 1
			}
		}
		for _, mg := range sb.merges {
			r1, r2, c1, c2 := mg[0], mg[1], mg[2], mg[3]
			if r1 < 0 || c1 < 0 || r2 > maxRow || c2 > maxCol || r2 < r1 || c2 < c1 {
				continue
			}
			if r < r1 || r > r2 {
				continue
			}
			if c1 >= 0 && c1+1 > width {
				width = c1 + 1
			}
			if r == r1 && c2+1 > width {
				width = c2 + 1
			}
		}
		if width > maxCol+1 {
			width = maxCol + 1
		}
		if width <= 0 {
			continue
		}
		row := make([]Cell, width)
		if m := sb.cells[r]; m != nil {
			for c, raw := range m {
				if c >= 0 && c <= maxCol && c < width {
					row[c] = Cell{Text: raw.text, Style: fontFor(raw.xf), Align: alignFor(raw.xf), Runs: resolveRuns(raw.text, raw.runs, g.fonts, g.biff8)}
				}
			}
		}
		for key, link := range sb.links {
			if key[0] != r {
				continue
			}
			c := key[1]
			if c < 0 || c > maxCol || c >= width {
				continue
			}
			row[c].Link = link
		}
		for _, note := range sb.notes {
			if note.row != r || note.col < 0 || note.col > maxCol || note.col >= width {
				continue
			}
			row[note.col].Comment = note.text
			row[note.col].CommentAuthor = note.author
		}
		for _, mg := range sb.merges {
			r1, r2, c1, c2 := mg[0], mg[1], mg[2], mg[3]
			if r1 < 0 || c1 < 0 || r2 > maxRow || c2 > maxCol || r2 < r1 || c2 < c1 {
				continue
			}
			if r < r1 || r > r2 {
				continue
			}
			if r == r1 && c1 < width {
				row[c1].RowSpan = r2 - r1 + 1
				row[c1].ColSpan = c2 - c1 + 1
			}
			for cc := c1; cc <= c2; cc++ {
				if r == r1 && cc == c1 {
					continue
				}
				if cc >= 0 && cc < width {
					row[cc] = Cell{}
				}
			}
		}
		if r == 0 && headerFirst {
			for c := range row {
				if row[c].Text != "" {
					row[c].Header = true
				}
			}
		}
		w := len(row)
		for w > 0 && xlsCellEmpty(row[w-1]) {
			w--
		}
		if w == 0 {
			continue
		}
		if err := yield(name, r+1, row[:w]); err != nil {
			return err
		}
	}
	return nil
}

// xlsCellEmpty reports whether a cell equals the zero value (used for
// trailing-empty trimming and row skipping).
func xlsCellEmpty(c Cell) bool {
	return c.Text == "" && c.RowSpan == 0 && c.ColSpan == 0 && !c.Header &&
		c.Style == nil && c.Align == "" && c.Link == "" && c.Comment == "" &&
		c.CommentAuthor == "" && len(c.Runs) == 0
}
