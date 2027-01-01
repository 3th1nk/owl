package owl

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/xlsx"
)

// maxSheetTextChars is the document-level total output character guard:
// single-value amplification of shared strings (poc-shared-strings.xlsx: a
// single 1MB string referenced by 12k cells, producing 12.6GB output) legally
// but absurdly exhausts memory and downstream. Once exceeded, remaining tables
// degrade to placeholder nodes (the document still parses earlier content).
const maxSheetTextChars = 64 << 20 // 64M characters (~128MB UTF-16)

// parseXLSX projects a workbook into IR: one container node per worksheet, with
// a table node under it. Merged cells become top-left spans; the first row is
// marked as header when all text.
func parseXLSX(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	pkg, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		return err
	}
	var wb *xlsx.Workbook
	var shared []xlsx.SharedString
	var styles *xlsx.Styles
	remaining := xlsx.BinaryCellLimit
	if doc.Format == FormatXLSB {
		wb, shared, styles, err = xlsx.ReadBinary(ctx, pkg)
	} else {
		wb, err = xlsx.Read(pkg)
		if err == nil {
			shared = xlsx.SharedStrings(pkg)
			styles = xlsx.ParseStyles(mustPart(pkg, "xl/styles.xml"), wb.Date1904)
		}
	}
	if err != nil {
		return err
	}

	chars := 0
	for _, entry := range wb.Sheets {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		var sh *xlsx.Sheet
		if doc.Format == FormatXLSB {
			sh, err = xlsx.ReadBinarySheet(ctx, pkg, entry, shared, styles, &remaining)
			if err != nil {
				// Same partial-workbook behavior as the XML reader: a single
				// sheet failure skips the sheet — but cancellation is not a
				// sheet failure and must abort the parse.
				if cerr := ctxErr(ctx); cerr != nil {
					return cerr
				}
				continue
			}
		} else {
			sh, err = xlsx.ReadSheet(ctx, pkg, entry, shared, styles)
			if err != nil {
				// Keep the existing XML reader's partial-workbook behavior;
				// cancellation is not a sheet failure and must abort.
				if cerr := ctxErr(ctx); cerr != nil {
					return cerr
				}
				continue
			}
		}
		// Output total guard: tables whose cumulative characters exceed the limit
		// are truncated (preserving first-row header appearance).
		if cut := truncateSheet(sh, maxSheetTextChars-chars); cut {
			chars = maxSheetTextChars
		} else {
			for _, row := range sh.Rows {
				for _, c := range row.Cells {
					chars += len(c.Text)
				}
			}
		}
		groupID := doc.NewNode()
		group := doc.Node(groupID)
		group.Layer = LayerBody
		group.Type = LabelGroup
		group.Group = &Group{Kind: GroupSheet, Label: entry.Name}
		if entry.State != "" && !strings.EqualFold(entry.State, "visible") {
			group.Attrs = Attrs{"xlsx.state": entry.State}
		}
		group.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorSheet, Value: entry.Name}}}}
		doc.AddChild(doc.Root, groupID)

		// Cell hyperlink (Cell.Links) presence marker.
		hasLink := false
		for _, row := range sh.Rows {
			for _, c := range row.Cells {
				if c.Hyperlink != "" {
					hasLink = true
					break
				}
			}
		}
		if hasLink {
			if group.Attrs == nil {
				group.Attrs = Attrs{}
			}
			group.Attrs["xlsx.hasLinks"] = true
		}

		tableID := doc.NewNode()
		table := doc.Node(tableID)
		table.Layer = LayerBody
		table.Type = LabelTable
		td, err := buildSheetTable(ctx, sh, styles)
		if err != nil {
			return err
		}
		table.Table = td
		// Provenance: sheet name plus the covered cell range (the whole grid;
		// per-cell coordinates stay in Cell.Row/Column). An empty grid still
		// locates to its sheet.
		if td.Rows > 0 && td.Cols > 0 {
			table.Prov = []Provenance{{Locators: []Locator{
				{Kind: LocatorSheet, Value: entry.Name},
				{Kind: LocatorRange, Value: "A1:" + colName(td.Cols) + strconv.Itoa(td.Rows)},
			}}}
		} else {
			table.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorSheet, Value: entry.Name}}}}
		}
		if len(sh.Tables) > 0 {
			table.Attrs = Attrs{"xlsx.tables": xlsxTablesMeta(sh.Tables)}
		}
		doc.AddChild(groupID, tableID)

		// Comments -> notes layer (located to sheet + cell).
		if name := commentsPartName(pkg, entry.Path); name != "" {
			comments, err := readXLSXComments(ctx, pkg, doc.Format, name)
			if err != nil {
				return err
			}
			addXLSXComments(doc, groupID, entry.Name, comments)
		}
	}
	if opts.recursion != nil {
		if err := projectOOXMLAttachments(ctx, doc, pkg, "xlsx", opts); err != nil {
			return err
		}
	}
	return nil
}

// xlsxTablesMeta builds the xlsx.tables attribute value for table parts.
func xlsxTablesMeta(tables []xlsx.TablePart) []map[string]any {
	out := make([]map[string]any, 0, len(tables))
	for _, tp := range tables {
		m := map[string]any{
			"name":        tp.Name,
			"ref":         tp.Ref,
			"header_rows": tp.HeaderRows,
			"totals_rows": tp.TotalsRows,
		}
		if tp.DisplayName != "" {
			m["display_name"] = tp.DisplayName
		}
		if len(tp.Columns) > 0 {
			m["columns"] = append([]string(nil), tp.Columns...)
		}
		out = append(out, m)
	}
	return out
}

// readXLSXComments reads a sheet's comments part (XML or binary).
func readXLSXComments(ctx context.Context, pkg *ooxml.Package, format Format, part string) ([]xlsx.Comment, error) {
	if format == FormatXLSB {
		comments := xlsx.BinaryComments(ctx, pkg, part)
		if err := ctxErr(ctx); err != nil {
			return nil, err
		}
		return comments, nil
	}
	return xlsx.ReadComments(pkg, part), nil
}

// addXLSXComments appends sheet comments as notes-layer nodes under parent.
func addXLSXComments(doc *Document, parent NodeID, sheet string, comments []xlsx.Comment) {
	for _, c := range comments {
		noteID := doc.NewNode()
		n := doc.Node(noteID)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = c.Text
		n.Attrs = Attrs{"xlsx.part": "comment", "xlsx.ref": c.Ref}
		if c.Author != "" {
			n.Attrs["xlsx.author"] = c.Author
		}
		n.Prov = []Provenance{{Locators: []Locator{
			{Kind: LocatorSheet, Value: sheet},
			{Kind: LocatorRange, Value: c.Ref},
		}}}
		doc.AddChild(parent, noteID)
	}
}

// truncateSheet truncates a table to at most maxChars characters (cropping by
// row, keeping as many complete rows as possible); returns true if truncated.
func truncateSheet(sh *xlsx.Sheet, maxChars int) bool {
	if maxChars < 0 {
		maxChars = 0
	}
	used := 0
	for _, row := range sh.Rows {
		for _, c := range row.Cells {
			used += len(c.Text)
		}
	}
	if used <= maxChars {
		return false
	}
	kept := 0
	cut := 0
	for i, row := range sh.Rows {
		rowUsed := 0
		for _, c := range row.Cells {
			rowUsed += len(c.Text)
		}
		if kept+rowUsed > maxChars {
			sh.Rows = sh.Rows[:i]
			cut = 1
			break
		}
		kept += rowUsed
	}
	return cut == 1
}

// commentsPartName locates the comments part associated with a sheet (the
// target of the comments relationship in the sheet's rels).
func commentsPartName(pkg *ooxml.Package, sheetPath string) string {
	if rel, ok := pkg.RelsOf(sheetPath).First("comments"); ok && !rel.External {
		return rel.Target
	}
	return ""
}

// mustPart reads a part, returning nil if missing or over limit (no date detection when styles are missing).
func mustPart(pkg *ooxml.Package, name string) []byte {
	data, err := pkg.Part(name)
	if err != nil {
		return nil
	}
	return data
}

// buildSheetTable converts a worksheet to table data: pads sparse columns, fills
// cell font styles, applies merge spans, and marks headers (including explicit
// header rows from independent table parts).
func buildSheetTable(ctx context.Context, sh *xlsx.Sheet, styles *xlsx.Styles) (*TableData, error) {
	td := &TableData{}
	styleCache := map[*xlsx.FontStyle]*Style{}

	// Rows placed in record order, cells placed by their worksheet column so
	// sparse leading cells (merged anchors omitted by writers) keep column
	// alignment; remaining gaps padded to the global max column count.
	// Record order drops empty worksheet rows, so sheet row numbers and table
	// row indices diverge; merges are translated through the same mapping.
	rowIndexByNum := make(map[int]int, len(sh.Rows))
	for j, row := range sh.Rows {
		if ctx != nil {
			if j&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
		}
		rowIndexByNum[row.Index] = j
		width := len(row.Cells)
		for _, c := range row.Cells {
			if c.Col > width {
				width = c.Col
			}
		}
		cells := make([]Cell, width)
		for _, c := range row.Cells {
			oc := projectXLSXCell(c, styles, styleCache, j+1)
			if slot := c.Col - 1; slot >= 0 && slot < len(cells) {
				cells[slot] = oc
			}
		}
		td.Cells = append(td.Cells, cells)
	}
	td.Rows = len(td.Cells)
	for _, row := range td.Cells {
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
	}
	for i := range td.Cells {
		for j := len(td.Cells[i]); j < td.Cols; j++ {
			td.Cells[i] = append(td.Cells[i], Cell{})
		}
	}

	// Run header heuristic first (based on raw data), then apply explicit header
	// rows from independent table parts and merge padding.
	var valueCols map[int]bool
	if len(sh.Rows) > 0 {
		valueCols = make(map[int]bool, len(sh.Rows[0].Cells))
		for _, c := range sh.Rows[0].Cells {
			valueCols[c.Col] = c.IsValue()
		}
	}
	// Values and dates are determined by cell type, not text form: display text
	// may be number-format-rendered results like "6.2%" or "$1,234.50".
	markHeaderRowUnless(td, func(j int) bool { return valueCols[j+1] })
	applyTablePartHeaders(td, sh)
	applyMerges(td, sh.Merges, rowIndexByNum)
	return td, nil
}

// projectXLSXCell converts one parsed worksheet cell into the IR Cell shape
// shared by full parsing and row streaming. denseRow1 is the 1-based dense
// projection row index used to decide whether explicit source coordinates
// must be retained.
func projectXLSXCell(c xlsx.Cell, styles *xlsx.Styles, styleCache map[*xlsx.FontStyle]*Style, denseRow1 int) Cell {
	oc := Cell{Text: c.Text, NumberFormat: styles.FormatCode(c.Style)}
	if c.Row != denseRow1 {
		// The source row deviates from the dense-projection slot
		// (empty rows dropped, sparse sheets): keep it explicit.
		// Aligned cells leave the JSON unchanged.
		oc.Row, oc.Column = c.Row, c.Col
	}
	if fs := styles.Font(c.Style); fs != nil {
		st, ok := styleCache[fs]
		if !ok {
			st = &Style{
				FontName: fs.Name,
				FontSize: fs.Size,
				Bold:     fs.Bold,
				Italic:   fs.Italic,
			}
			styleCache[fs] = st
		}
		oc.Style = st
	}
	if a := alignStyle(styles.Align(c.Style)); a != "" {
		if oc.Style != nil {
			cp := *oc.Style // the cached style pointer is shared; per-cell alignment needs its own copy
			cp.Align = a
			oc.Style = &cp
		} else {
			oc.Style = &Style{Align: a}
		}
	}
	oc.Formula = c.Formula
	oc.Value = c.Raw // display text is scaled/rounded by number format; keep raw value for record
	if c.Hyperlink != "" {
		oc.Links = []string{c.Hyperlink}
	}
	if len(c.Runs) > 0 {
		runs := make([]map[string]any, 0, len(c.Runs))
		for _, r := range c.Runs {
			if f := r.Font; f != nil {
				runs = append(runs, richRunEntry(r.Start, f.Name, f.Size, f.Bold, f.Italic))
			} else {
				runs = append(runs, richRunEntry(r.Start, "", 0, false, false))
			}
		}
		oc.Attrs = Attrs{"xlsx.rich_runs": runs}
	}
	return oc
}

// applyTablePartHeaders marks explicit header cells from independent table part
// (ListObject) ref and headerRowCount (aligned by real row/column numbers,
// supporting sparse-row worksheets).
func applyTablePartHeaders(td *TableData, sh *xlsx.Sheet) {
	if len(sh.Tables) == 0 {
		return
	}
	rowIndexByNum := make(map[int]int, len(sh.Rows))
	for i, row := range sh.Rows {
		rowIndexByNum[row.Index] = i
	}
	for _, tp := range sh.Tables {
		if tp.HeaderRows <= 0 {
			continue
		}
		c0, r0, c1, r1, ok := parseRange(tp.Ref)
		if !ok {
			continue
		}
		hdrEnd := r0 + tp.HeaderRows - 1
		if hdrEnd > r1 {
			hdrEnd = r1
		}
		for r := r0; r <= hdrEnd; r++ {
			ri, ok := rowIndexByNum[r]
			if !ok || ri >= len(td.Cells) {
				continue
			}
			for _, xc := range sh.Rows[ri].Cells {
				if xc.Col >= c0 && xc.Col <= c1 && xc.Col-1 < len(td.Cells[ri]) {
					td.Cells[ri][xc.Col-1].Header = true
				}
			}
		}
	}
}

// applyMerges converts merged regions to top-left cell spans, clearing covered
// cells to placeholders. Region coordinates are worksheet row/column numbers,
// translated into table indices through rowIndexByNum (empty rows dropped by
// the reader shift the dense projection). Overlapping or out-of-range regions
// ignore later ones.
func applyMerges(td *TableData, merges []string, rowIndexByNum map[int]int) {
	covered := map[[2]int]bool{}
	for _, ref := range merges {
		c0, r0, c1, r1, ok := parseRange(ref)
		if !ok {
			continue
		}
		// Translate sheet rows to dense table rows; a region touching a dropped
		// empty row cannot be placed and is skipped.
		top, okTop := rowIndexByNum[r0]
		bottom, okBottom := rowIndexByNum[r1]
		if !okTop || !okBottom {
			continue
		}
		left, right := c0-1, c1-1
		if left < 0 || top > bottom || left > right ||
			bottom >= td.Rows || right >= td.Cols || (top == bottom && left == right) {
			continue
		}
		conflict := false
		for r := top; r <= bottom && !conflict; r++ {
			for c := left; c <= right; c++ {
				if covered[[2]int{r, c}] {
					conflict = true
					break
				}
			}
		}
		if conflict {
			continue
		}
		td.Cells[top][left].RowSpan = bottom - top + 1
		td.Cells[top][left].ColSpan = right - left + 1
		for r := top; r <= bottom; r++ {
			for c := left; c <= right; c++ {
				if r != top || c != left {
					td.Cells[r][c] = Cell{}
				}
				covered[[2]int{r, c}] = true
			}
		}
	}
}

// markHeaderRow runs the header heuristic: when all non-empty cells of the first
// row are text (not numbers, dates, booleans), mark those cells as header. Padded
// empty cells and narrower header rows are unaffected.
func markHeaderRow(td *TableData) {
	markHeaderRowUnless(td, nil)
}

// markHeaderRowUnless is the same as markHeaderRow; when isValue is non-nil it is
// asked first whether the first row's j-th cell is a data value (XLSX passes
// cell-type detection).
func markHeaderRowUnless(td *TableData, isValue func(j int) bool) {
	if td.Rows < 2 || td.Cols == 0 {
		return
	}
	markHeaderRowCells(td.Cells[0], isValue)
}

// markHeaderRowCells applies the first-row-text rule to one row (shared by
// Parse and Stream): when all non-empty cells are text, the non-empty cells
// are flagged as header. isValue optionally reports data-value columns.
func markHeaderRowCells(row []Cell, isValue func(j int) bool) {
	any := false
	for j, c := range row {
		if c.Text == "" {
			continue
		}
		any = true
		if isValue != nil && isValue(j) {
			return
		}
		if isNumericStr(c.Text) {
			return
		}
	}
	if !any {
		return
	}
	for j, c := range row {
		if c.Text != "" {
			row[j].Header = true
		}
	}
}

// isNumericStr reports whether text looks like a data value (numbers, dates, booleans are not headers).
func isNumericStr(s string) bool {
	s = strings.TrimSpace(s)
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return true
	}
	// Date text (parse layer produces "2006-01-02[ 15:04:05]") and booleans count as data.
	for _, layout := range []string{"2006-01-02", "2006-01-02 15:04:05"} {
		if _, err := time.Parse(layout, s); err == nil {
			return true
		}
	}
	return s == "true" || s == "false"
}

// parseRange parses "A1:D4" -> (c0, r0, c1, r1), 1-based.
func parseRange(ref string) (c0, r0, c1, r1 int, ok bool) {
	i := strings.IndexByte(ref, ':')
	if i < 0 {
		return 0, 0, 0, 0, false
	}
	// Reuse xlsx package ref parsing semantics: letter part is column, digit part is row.
	if c0, r0, ok = parseA1(ref[:i]); !ok {
		return 0, 0, 0, 0, false
	}
	if c1, r1, ok = parseA1(ref[i+1:]); !ok {
		return 0, 0, 0, 0, false
	}
	return c0, r0, c1, r1, true
}

// parseA1 parses a single A1 reference.
func parseA1(ref string) (col, row int, ok bool) {
	i := 0
	for ; i < len(ref); i++ {
		c := ref[i]
		switch {
		case c >= 'A' && c <= 'Z':
			col = col*26 + int(c-'A') + 1
		case c >= 'a' && c <= 'z':
			col = col*26 + int(c-'a') + 1
		default:
			goto digits
		}
		if col > 1<<20 {
			return 0, 0, false
		}
	}
digits:
	if col == 0 || i >= len(ref) {
		return 0, 0, false
	}
	row, err := strconv.Atoi(ref[i:])
	if err != nil || row <= 0 {
		return 0, 0, false
	}
	return col, row, true
}
