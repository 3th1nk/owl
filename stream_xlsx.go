package owl

// Incremental XLSX row streaming: reads a worksheet row by row without
// building the unified IR table. Input bytes are still read in full (Source
// contract); the saved memory is the full row/cell grid, node pool and export
// structures. Output cell semantics match parseXLSX's TableData projection
// (values, styles, number formats, formulas, links, rich runs, headers,
// table-part headers, merged spans); streaming rows are not padded to the
// sheet-wide column count.

import (
	"context"
	"fmt"

	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/encrypt"
	"github.com/3th1nk/owl/internal/ooxml/xlsx"
)

// streamMaxCells is the per-sheet cell guard for streaming: unlike the IR
// parse cap (which bounds retained memory), streaming keeps only one row so a
// larger cap is safe and covers million-row by five-column workbooks.
const streamMaxCells = 64 << 20

// XLSXRow is one row emitted by StreamXLSX. Row is the 1-based worksheet row
// number; Cells are in column order (sparse leading cells are zero-valued
// placeholders in their column slots, matching TableData.Cells rows).
type XLSXRow struct {
	Sheet string `json:"sheet"`
	Row   int    `json:"row"`
	Cells []Cell `json:"cells"`
}

// StreamXLSX reads an XLSX or XLSB workbook row by row without building the
// IR, calling yield for each worksheet row in sheet order. Returning a non-nil
// error from yield stops the stream and is returned unchanged. XLSX and XLSB
// (including password-encrypted OOXML) are supported; other formats return
// ErrUnsupported. Merged cells are returned with the same top-left
// RowSpan/ColSpan and cleared covered cells as Parse's TableData; rows are not
// padded with trailing empty cells to the sheet-wide column count. XML sheets
// yield non-empty rows; XLSB yields its dense row grid including empty gap
// rows to match Parse's binary projection. Comments and standalone table
// metadata are not emitted by streaming (they remain available through Parse).
func StreamXLSX(ctx context.Context, src *Source, yield func(XLSXRow) error, opts ...Option) error {
	return streamXLSXWithHooks(ctx, src, yield, opts, nil)
}

// xlsxStreamHooks lets the slice builder observe sheet lifecycle metadata
// (including empty sheets and comments) without changing StreamXLSX's row
// callback contract.
type xlsxStreamHooks struct {
	sheetStart func(entry *xlsx.SheetEntry) error
	sheetMeta  func(entry *xlsx.SheetEntry, meta *xlsx.StreamMeta) error
	sheetEnd   func(entry *xlsx.SheetEntry, comments []xlsx.Comment, ok bool) error
}

func streamXLSXWithHooks(ctx context.Context, src *Source, yield func(XLSXRow) error, opts []Option, hooks *xlsxStreamHooks) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamXLSX: nil yield callback")
	}
	data, err := src.ReadAll()
	if err != nil {
		return err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if detect.IsEncryptedOOXML(data) {
		if o.password == "" {
			return ErrPasswordRequired
		}
		var clear []byte
		if clear, err = encrypt.Decrypt(data, o.password); err != nil {
			return fmt.Errorf("%w: %v", ErrPasswordRequired, err)
		}
		data = clear
	}
	format := Format(detect.Sniff(src.Name, data))
	if format != FormatXLSX && format != FormatXLSB {
		return fmt.Errorf("%w: StreamXLSX supports XLSX/XLSB input only", ErrUnsupported)
	}
	pkg, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		return err
	}
	styleCache := map[*xlsx.FontStyle]*Style{}
	var wb *xlsx.Workbook
	var shared []xlsx.SharedString
	var styles *xlsx.Styles
	stream := sheetRowStream(xlsx.StreamSheet)
	if format == FormatXLSB {
		wb, shared, styles, err = xlsx.ReadBinary(ctx, pkg)
		stream = xlsx.StreamBinarySheet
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
	var cbErr error
	yieldWrapped := func(r XLSXRow) error {
		if err := yield(r); err != nil {
			cbErr = err
			return err
		}
		return nil
	}
	for _, entry := range wb.Sheets {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if hooks != nil && hooks.sheetStart != nil {
			if err := hooks.sheetStart(entry); err != nil {
				return err
			}
		}
		var hookErr error
		metaHook := func(m *xlsx.StreamMeta) error {
			if hooks == nil || hooks.sheetMeta == nil {
				return nil
			}
			if err := hooks.sheetMeta(entry, m); err != nil {
				hookErr = err
				return err
			}
			return nil
		}
		if err := streamXLSXSheet(stream, ctx, pkg, entry, shared, styles, styleCache, metaHook, yieldWrapped); err != nil {
			if cbErr != nil {
				return cbErr
			}
			if hookErr != nil {
				return hookErr
			}
			if cerr := ctxErr(ctx); cerr != nil {
				return cerr
			}
			if hooks != nil && hooks.sheetEnd != nil {
				if herr := hooks.sheetEnd(entry, nil, false); herr != nil {
					return herr
				}
			}
			continue // partial-workbook tolerance: skip a failed sheet like Parse
		}
		if hooks != nil && hooks.sheetEnd != nil {
			var comments []xlsx.Comment
			if name := commentsPartName(pkg, entry.Path); name != "" {
				comments, err = readXLSXComments(ctx, pkg, format, name)
				if err != nil {
					return err
				}
			}
			if err := hooks.sheetEnd(entry, comments, true); err != nil {
				return err
			}
		}
	}
	return nil
}

// sheetRowStream is the shared signature of xlsx.StreamSheet (XML) and
// xlsx.StreamBinarySheet (XLSB).
type sheetRowStream func(context.Context, *ooxml.Package, *xlsx.SheetEntry, []xlsx.SharedString, *xlsx.Styles, int, func(*xlsx.StreamMeta) error, func(xlsx.Row) error) error

type xlsxTableHeader struct {
	r0, r1 int // worksheet row range (1-based)
	c0, c1 int // worksheet column range (1-based)
}

type xlsxMergePlan struct {
	spans  map[[2]int][2]int // (dense row, 0-based left col) -> rowSpan, colSpan
	clears map[[2]int]bool   // covered dense cells (row, 0-based col) to clear
	extend map[int]int       // dense row -> minimum row width (top-left span cells)
}

func buildXLSXMergePlan(meta *xlsx.StreamMeta) *xlsxMergePlan {
	if meta == nil || len(meta.Merges) == 0 || meta.PresentRows == nil || meta.MaxCol == 0 {
		return nil
	}
	plan := &xlsxMergePlan{
		spans:  map[[2]int][2]int{},
		clears: map[[2]int]bool{},
		extend: map[int]int{},
	}
	covered := map[[2]int]bool{}
	for _, ref := range meta.Merges {
		c0, r0, c1, r1, ok := parseRange(ref)
		if !ok {
			continue
		}
		top, okTop := meta.PresentRows[r0]
		bottom, okBottom := meta.PresentRows[r1]
		if !okTop || !okBottom {
			continue
		}
		left, right := c0-1, c1-1
		if left < 0 || top > bottom || left > right || right >= meta.MaxCol || (top == bottom && left == right) {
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
		plan.spans[[2]int{top, left}] = [2]int{bottom - top + 1, right - left + 1}
		if cur, ok := plan.extend[top]; !ok || right+1 > cur {
			plan.extend[top] = right + 1
		}
		for r := top; r <= bottom; r++ {
			for c := left; c <= right; c++ {
				covered[[2]int{r, c}] = true
				if r != top || c != left {
					plan.clears[[2]int{r, c}] = true
				}
			}
		}
	}
	return plan
}

func streamXLSXSheet(stream sheetRowStream, ctx context.Context, pkg *ooxml.Package, entry *xlsx.SheetEntry, shared []xlsx.SharedString, styles *xlsx.Styles, styleCache map[*xlsx.FontStyle]*Style, onMeta func(*xlsx.StreamMeta) error, yield func(XLSXRow) error) error {
	var plan *xlsxMergePlan
	var tableHeaders []xlsxTableHeader
	var firstRow *XLSXRow
	var firstSrcRow xlsx.Row
	var firstValueCols map[int]bool
	var yieldErr error
	dense := 0 // number of projected non-empty rows so far

	applyMerges := func(row *XLSXRow, denseIdx int) {
		if plan == nil {
			return
		}
		if ext, ok := plan.extend[denseIdx]; ok && len(row.Cells) < ext {
			row.Cells = append(row.Cells, make([]Cell, ext-len(row.Cells))...)
		}
		for key, span := range plan.spans {
			if key[0] == denseIdx && key[1] < len(row.Cells) {
				row.Cells[key[1]].RowSpan, row.Cells[key[1]].ColSpan = span[0], span[1]
			}
		}
		for c := 0; c < len(row.Cells); c++ {
			if plan.clears[[2]int{denseIdx, c}] {
				row.Cells[c] = Cell{}
			}
		}
	}
	emit := func(row *XLSXRow) error {
		if err := yield(*row); err != nil {
			yieldErr = err
			return err
		}
		return nil
	}
	flushFirst := func(withHeader bool) error {
		if firstRow == nil {
			return nil
		}
		if withHeader {
			markStreamHeaderRow(firstRow.Cells, firstValueCols)
		}
		// Table-part headers and merges are applied after the first-row header
		// heuristic, matching buildSheetTable's order.
		firstRow.Cells = applyTableHeadersOnly(firstRow.Cells, &firstSrcRow, tableHeaders)
		applyMerges(firstRow, 0)
		row := firstRow
		firstRow = nil
		return emit(row)
	}

	err := stream(ctx, pkg, entry, shared, styles, streamMaxCells,
		func(m *xlsx.StreamMeta) error {
			plan = buildXLSXMergePlan(m)
			for _, tp := range m.Tables {
				if tp.HeaderRows <= 0 {
					continue
				}
				c0, r0, c1, r1, ok := parseRange(tp.Ref)
				if !ok {
					continue
				}
				end := r0 + tp.HeaderRows - 1
				if end > r1 {
					end = r1
				}
				tableHeaders = append(tableHeaders, xlsxTableHeader{r0: r0, r1: end, c0: c0, c1: c1})
			}
			if onMeta != nil {
				return onMeta(m)
			}
			return nil
		},
		func(srcRow xlsx.Row) error {
			if firstRow != nil {
				// A second non-empty row exists: the first row now qualifies
				// for the leading-header heuristic.
				if err := flushFirst(true); err != nil {
					return err
				}
			}
			width := len(srcRow.Cells)
			for _, c := range srcRow.Cells {
				if c.Col > width {
					width = c.Col
				}
			}
			cells := make([]Cell, width)
			for _, c := range srcRow.Cells {
				if c.Col-1 >= 0 && c.Col-1 < len(cells) {
					cells[c.Col-1] = projectXLSXCell(c, styles, styleCache, dense+1)
				}
			}
			if dense == 0 {
				firstValueCols = make(map[int]bool, len(srcRow.Cells))
				for _, c := range srcRow.Cells {
					firstValueCols[c.Col] = c.IsValue()
				}
			}
			row := &XLSXRow{Sheet: entry.Name, Row: srcRow.Index, Cells: cells}
			if dense == 0 {
				firstRow = row
				firstSrcRow = srcRow
				dense++
				return nil
			}
			row.Cells = applyTableHeadersOnly(row.Cells, &srcRow, tableHeaders)
			applyMerges(row, dense)
			dense++
			return emit(row)
		})
	if err != nil {
		if yieldErr != nil {
			return yieldErr
		}
		return err
	}
	if firstRow != nil {
		if err := flushFirst(false); err != nil {
			return yieldErr
		}
	}
	return nil
}

func applyTableHeadersOnly(cells []Cell, srcRow *xlsx.Row, headers []xlsxTableHeader) []Cell {
	for _, th := range headers {
		if srcRow.Index < th.r0 || srcRow.Index > th.r1 {
			continue
		}
		for _, c := range srcRow.Cells {
			if c.Col >= th.c0 && c.Col <= th.c1 && c.Col-1 < len(cells) {
				cells[c.Col-1].Header = true
			}
		}
	}
	return cells
}

// markStreamHeaderRow mirrors markHeaderRowUnless for one streamed row.
func markStreamHeaderRow(cells []Cell, valueCols map[int]bool) {
	any := false
	for j, c := range cells {
		if c.Text == "" {
			continue
		}
		any = true
		if valueCols[j+1] || isNumericStr(c.Text) {
			return
		}
	}
	if !any {
		return
	}
	for j, c := range cells {
		if c.Text != "" {
			cells[j].Header = true
		}
	}
}
