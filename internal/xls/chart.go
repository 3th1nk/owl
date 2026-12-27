package xls

// XLS chart-related parsing (cross-checked against DocVortex xls/chart.py and
// embedded_chart.py): BRAI source range parsing for embedded worksheet charts
// and standalone chart sheets (chartSourceSelection), plus data table
// extraction for embedded chart workbooks (Excel.Chart BIFF and MSGraph
// datasheet).

import (
	"encoding/binary"
	"math"
	"sort"
	"strconv"

	"github.com/3th1nk/owl/internal/ooxml/xlsx"
)

const (
	recSupBook      = 0x01AE
	recExternSheet  = 0x0017
	recWindow1      = 0x003D
	recNote         = 0x001C
	recChartBRAI    = 0x1051
	recChartBOF     = 0x0809
	recChartEOF     = 0x000A
	worksheetSubstr = 0x0010
	chartSubstr     = 0x0020
)

// ChartTable is a chart data table (anchor cell + compact selected row/column
// grid).
type ChartTable struct {
	Row     int
	Col     int
	NumRows int
	NumCols int
	Cells   [][]Cell
}

type biffRecord struct {
	typ  uint16
	data []byte
}

type chartSelection struct {
	sheetIndex int
	rows       []int
	cols       []int
}

// buildExternSheets maps EXTERNSHEET XTI entries to internal worksheet indices
// (-1 means an external sheet).
func buildExternSheets(supbooks []bool, payloads [][]byte) []int {
	var out []int
	for _, payload := range payloads {
		if len(payload) < 2 {
			continue
		}
		count := int(binary.LittleEndian.Uint16(payload))
		maxCount := (len(payload) - 2) / 6
		if count > maxCount {
			count = maxCount
		}
		for i := 0; i < count; i++ {
			off := 2 + i*6
			sup := int(binary.LittleEndian.Uint16(payload[off:]))
			first := int(binary.LittleEndian.Uint16(payload[off+2:]))
			last := int(binary.LittleEndian.Uint16(payload[off+4:]))
			if sup < len(supbooks) && supbooks[sup] && first == last && first < 0xFFFE {
				out = append(out, first)
			} else {
				out = append(out, -1)
			}
		}
	}
	return out
}

func chartExternSheetIndex(extern []int, idx int) (int, bool) {
	if idx >= 0 && idx < len(extern) && extern[idx] >= 0 {
		return extern[idx], true
	}
	return 0, false
}

func chartRange(first, last int) []int {
	if first > last {
		first, last = last, first
	}
	if last-first > 10000 || first < 0 {
		return nil
	}
	out := make([]int, 0, last-first+1)
	for v := first; v <= last; v++ {
		out = append(out, v)
	}
	return out
}

// chartReferenceFromTokens parses the source sheet, rows and columns of a
// single PtgRef/PtgArea or its 3D variant.
func chartReferenceFromTokens(tokens []byte, currentSheet int, extern []int) (int, []int, []int, bool) {
	if len(tokens) == 0 {
		return 0, nil, nil, false
	}
	token := int(tokens[0] & 0x1F)
	switch token {
	case 0x04: // PtgRef
		if len(tokens) < 5 {
			return 0, nil, nil, false
		}
		row := int(binary.LittleEndian.Uint16(tokens[1:]))
		col := int(binary.LittleEndian.Uint16(tokens[3:]) & 0x00FF)
		return currentSheet, []int{row}, []int{col}, true
	case 0x05: // PtgArea
		if len(tokens) < 9 {
			return 0, nil, nil, false
		}
		rowFirst := int(binary.LittleEndian.Uint16(tokens[1:]))
		rowLast := int(binary.LittleEndian.Uint16(tokens[3:]))
		colFirst := int(binary.LittleEndian.Uint16(tokens[5:]) & 0x00FF)
		colLast := int(binary.LittleEndian.Uint16(tokens[7:]) & 0x00FF)
		rows := chartRange(rowFirst, rowLast)
		cols := chartRange(colFirst, colLast)
		if rows == nil || cols == nil {
			return 0, nil, nil, false
		}
		return currentSheet, rows, cols, true
	case 0x1A: // PtgRef3d
		if len(tokens) < 7 {
			return 0, nil, nil, false
		}
		externIdx := int(binary.LittleEndian.Uint16(tokens[1:]))
		row := int(binary.LittleEndian.Uint16(tokens[3:]))
		col := int(binary.LittleEndian.Uint16(tokens[5:]) & 0x00FF)
		sheetIndex, ok := chartExternSheetIndex(extern, externIdx)
		if !ok {
			return 0, nil, nil, false
		}
		return sheetIndex, []int{row}, []int{col}, true
	case 0x1B: // PtgArea3d
		if len(tokens) < 11 {
			return 0, nil, nil, false
		}
		externIdx := int(binary.LittleEndian.Uint16(tokens[1:]))
		rowFirst := int(binary.LittleEndian.Uint16(tokens[3:]))
		rowLast := int(binary.LittleEndian.Uint16(tokens[5:]))
		colFirst := int(binary.LittleEndian.Uint16(tokens[7:]) & 0x00FF)
		colLast := int(binary.LittleEndian.Uint16(tokens[9:]) & 0x00FF)
		sheetIndex, ok := chartExternSheetIndex(extern, externIdx)
		if !ok {
			return 0, nil, nil, false
		}
		rows := chartRange(rowFirst, rowLast)
		cols := chartRange(colFirst, colLast)
		if rows == nil || cols == nil {
			return 0, nil, nil, false
		}
		return sheetIndex, rows, cols, true
	}
	return 0, nil, nil, false
}

func sortedKeys(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

// chartSourceSelection merges BRAI references for chart name/category/values
// etc. and requires a single unique source worksheet.
func chartSourceSelection(records []biffRecord, currentSheet int, extern []int) (chartSelection, bool) {
	rows := map[int]bool{}
	cols := map[int]bool{}
	sheetIndices := map[int]bool{}
	formulasFound := false
	for _, rec := range records {
		if rec.typ != recChartBRAI || len(rec.data) < 8 {
			continue
		}
		formulaLen := int(binary.LittleEndian.Uint16(rec.data[6:]))
		if formulaLen <= 0 {
			continue
		}
		formulasFound = true
		if 8+formulaLen > len(rec.data) {
			return chartSelection{}, false
		}
		tokens := rec.data[8 : 8+formulaLen]
		sheetIndex, refRows, refCols, ok := chartReferenceFromTokens(tokens, currentSheet, extern)
		if !ok {
			return chartSelection{}, false
		}
		sheetIndices[sheetIndex] = true
		for _, r := range refRows {
			rows[r] = true
		}
		for _, c := range refCols {
			cols[c] = true
		}
	}
	if !formulasFound || len(rows) == 0 || len(cols) == 0 || len(sheetIndices) != 1 {
		return chartSelection{}, false
	}
	sheetIndex := 0
	for s := range sheetIndices {
		sheetIndex = s
	}
	return chartSelection{
		sheetIndex: sheetIndex,
		rows:       sortedKeys(rows),
		cols:       sortedKeys(cols),
	}, true
}

// chartSourceAxes supports charts embedded in a worksheet and only accepts data
// referencing the current worksheet.
func chartSourceAxes(records []biffRecord, currentSheet int, extern []int) ([]int, []int, bool) {
	sel, ok := chartSourceSelection(records, currentSheet, extern)
	if !ok || sel.sheetIndex != currentSheet {
		return nil, nil, false
	}
	return sel.rows, sel.cols, true
}

// readChartStreamFrom reads one BIFF substream starting at start (from BOF to
// the matching EOF).
func readChartStreamFrom(workbook []byte, start int) []biffRecord {
	if start < 0 || start+4 > len(workbook) {
		return nil
	}
	var out []biffRecord
	off := start
	depth := 0
	for off+4 <= len(workbook) {
		typ := binary.LittleEndian.Uint16(workbook[off:])
		ln := int(binary.LittleEndian.Uint16(workbook[off+2:]))
		if off+4+ln > len(workbook) {
			break
		}
		data := workbook[off+4 : off+4+ln]
		off += 4 + ln
		out = append(out, biffRecord{typ: typ, data: data})
		if typ == recBOF {
			depth++
		} else if typ == recEOF {
			if depth <= 1 {
				break
			}
			depth--
		}
	}
	return out
}

// chartTableFromSheet builds a chart data table from the selected source sheet
// row/column sets.
func chartTableFromSheet(src *Sheet, rows, cols []int, row, col int) ChartTable {
	ct := ChartTable{Row: row, Col: col, NumRows: len(rows), NumCols: len(cols)}
	ct.Cells = make([][]Cell, len(rows))
	for i, r := range rows {
		cells := make([]Cell, len(cols))
		for j, c := range cols {
			if src != nil && r >= 0 && r < len(src.Cells) && c >= 0 && c < len(src.Cells[r]) {
				cells[j] = src.Cells[r][c]
			}
		}
		ct.Cells[i] = cells
	}
	return ct
}

// Embedded chart workbook (PPT chart OLE object) data table extraction.

// ExtractEmbeddedChartTable recovers a projectable data table from an embedded
// chart workbook stream (Excel.Chart BIFF or MSGraph chart stream).
func ExtractEmbeddedChartTable(stream []byte) (*ChartTable, bool) {
	if len(stream) < 8 {
		return nil, false
	}
	typ := binary.LittleEndian.Uint16(stream)
	ln := int(binary.LittleEndian.Uint16(stream[2:]))
	if typ != recChartBOF || ln < 4 || 4+ln > len(stream) {
		return nil, false
	}
	version := binary.LittleEndian.Uint16(stream[4:])
	switch version {
	case 0x0500, 0x0600:
		return extractExcelChartTable(stream)
	case 0x0680:
		return extractGraphChartTable(stream)
	}
	return nil, false
}

// extractExcelChartTable parses an Excel.Chart workbook: prefers the
// source-range data table of a visible chart sheet, and falls back to the full
// non-empty range when there is a single non-empty visible worksheet.
func extractExcelChartTable(stream []byte) (*ChartTable, bool) {
	sheets, err := Parse(stream, "")
	if err != nil {
		return nil, false
	}
	for i := range sheets {
		if sheets[i].Hidden {
			continue
		}
		if len(sheets[i].Charts) > 0 {
			ct := sheets[i].Charts[0]
			ct.Row, ct.Col = 0, 0
			return &ct, true
		}
	}
	var visible []int
	for i := range sheets {
		if !sheets[i].Hidden && len(sheets[i].Cells) > 0 {
			visible = append(visible, i)
		}
	}
	if len(visible) != 1 {
		return nil, false
	}
	ct := chartTableFromNonEmptySheet(&sheets[visible[0]])
	if ct == nil {
		return nil, false
	}
	return ct, true
}

func chartTableFromNonEmptySheet(src *Sheet) *ChartTable {
	rowsSet, colsSet := map[int]bool{}, map[int]bool{}
	for r, row := range src.Cells {
		for c, cell := range row {
			if cell.Text != "" {
				rowsSet[r] = true
				colsSet[c] = true
			}
		}
	}
	if len(rowsSet) == 0 || len(colsSet) == 0 {
		return nil
	}
	ct := chartTableFromSheet(src, sortedKeys(rowsSet), sortedKeys(colsSet), 0, 0)
	return &ct
}

// MSGraph datasheet parsing.

const (
	graphVersion        = 0x0680
	graphWorkbookSubstr = 0x0005
	graphChartSubstr    = 0x8000
	graphBlank          = 0x0001
	graphNumber         = 0x0003
	graphLabel          = 0x0204
	graphDate1904       = 0x0022
	graphFormat         = 0x041E
	graphBOFDatasheet   = 0x1052
	graphExcludeRows    = 0x1053
	graphExcludeColumns = 0x1054
	graphMaxRows        = 4000
	graphMaxCols        = 256
)

func decodeGraphShortUnicode(payload []byte, off int) (string, bool) {
	if off < 0 || off+2 > len(payload) {
		return "", false
	}
	count := int(payload[off])
	flags := payload[off+1]
	if flags&0xFE != 0 {
		return "", false
	}
	width := 1
	if flags&0x01 != 0 {
		width = 2
	}
	start := off + 2
	end := start + count*width
	if end > len(payload) {
		return "", false
	}
	if width == 2 {
		return cleanXLSText(decodeUTF16LE(payload[start:end])), true
	}
	return cleanXLSText(decodeXLSBytes(payload[start:end], 1252)), true
}

func decodeGraphUnicodeMin2(payload []byte, off int) (string, bool) {
	if off < 0 || off+3 > len(payload) {
		return "", false
	}
	count := int(binary.LittleEndian.Uint16(payload[off:]))
	flags := payload[off+2]
	if flags&0xFE != 0 {
		return "", false
	}
	width := 1
	if flags&0x01 != 0 {
		width = 2
	}
	start := off + 3
	end := start + count*width
	if end > len(payload) {
		return "", false
	}
	if width == 2 {
		return cleanXLSText(decodeUTF16LE(payload[start:end])), true
	}
	return cleanXLSText(decodeXLSBytes(payload[start:end], 1252)), true
}

func formatGraphNumber(v float64, formatID int, custom map[int]string, date1904 bool) string {
	if text, ok := xlsx.RenderNumber(formatID, custom[formatID], v, date1904); ok {
		return text
	}
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

func graphIncludedIndices(candidates []int, payload []byte) []int {
	if len(payload) == 0 || len(payload)%2 != 0 {
		return candidates
	}
	var boundaries []int
	for off := 0; off+2 <= len(payload); off += 2 {
		boundaries = append(boundaries, int(binary.LittleEndian.Uint16(payload[off:])))
	}
	if len(boundaries)%2 != 0 {
		return candidates
	}
	var included []int
	for _, v := range candidates {
		for i := 0; i+1 < len(boundaries); i += 2 {
			if boundaries[i] <= v && v < boundaries[i+1] {
				included = append(included, v)
				break
			}
		}
	}
	if len(included) == 0 {
		return candidates
	}
	return included
}

func extractGraphChartTable(stream []byte) (*ChartTable, bool) {
	var records []biffRecord
	off := 0
	for off+4 <= len(stream) {
		typ := binary.LittleEndian.Uint16(stream[off:])
		ln := int(binary.LittleEndian.Uint16(stream[off+2:]))
		if off+4+ln > len(stream) {
			break
		}
		records = append(records, biffRecord{typ: typ, data: stream[off+4 : off+4+ln]})
		off += 4 + ln
	}
	var bofs []int
	for i, r := range records {
		if r.typ == recChartBOF {
			bofs = append(bofs, i)
		}
	}
	if len(bofs) != 2 {
		return nil, false
	}
	first, second := records[bofs[0]], records[bofs[1]]
	if len(first.data) < 4 || len(second.data) < 4 {
		return nil, false
	}
	if binary.LittleEndian.Uint16(first.data) != graphVersion ||
		binary.LittleEndian.Uint16(first.data[2:]) != graphWorkbookSubstr ||
		binary.LittleEndian.Uint16(second.data) != graphVersion ||
		binary.LittleEndian.Uint16(second.data[2:]) != graphChartSubstr {
		return nil, false
	}
	date1904 := false
	customFormats := map[int]string{}
	secondIdx := bofs[1]
	type coord struct{ r, c int }
	cells := map[coord]string{}
	var excludedRows, excludedCols []byte
	inChart := false
	inDatasheet := false
	for i, rec := range records {
		if i == secondIdx {
			inChart = true
			continue
		}
		if !inChart {
			switch rec.typ {
			case graphDate1904:
				if len(rec.data) >= 2 {
					date1904 = binary.LittleEndian.Uint16(rec.data) == 1
				}
			case graphFormat:
				if len(rec.data) >= 2 {
					formatID := int(binary.LittleEndian.Uint16(rec.data))
					if code, ok := decodeGraphUnicodeMin2(rec.data, 2); ok && code != "" {
						customFormats[formatID] = code
					}
				}
			}
			continue
		}
		if rec.typ == recChartEOF {
			break
		}
		if rec.typ == graphBOFDatasheet {
			inDatasheet = true
			continue
		}
		if rec.typ == graphExcludeRows {
			excludedRows = rec.data
			continue
		}
		if rec.typ == graphExcludeColumns {
			excludedCols = rec.data
			continue
		}
		if !inDatasheet || len(rec.data) < 7 {
			continue
		}
		row := int(binary.LittleEndian.Uint16(rec.data))
		col := int(binary.LittleEndian.Uint16(rec.data[2:]))
		formatID := int(binary.LittleEndian.Uint16(rec.data[5:]))
		if row >= graphMaxRows || col >= graphMaxCols {
			continue
		}
		switch rec.typ {
		case graphLabel:
			if text, ok := decodeGraphShortUnicode(rec.data, 7); ok {
				cells[coord{row, col}] = text
			}
		case graphNumber:
			if len(rec.data) >= 15 {
				v := math.Float64frombits(binary.LittleEndian.Uint64(rec.data[7:]))
				cells[coord{row, col}] = formatGraphNumber(v, formatID, customFormats, date1904)
			}
		case graphBlank:
			cells[coord{row, col}] = ""
		}
	}
	if len(cells) == 0 {
		return nil, false
	}
	rowsSet, colsSet := map[int]bool{}, map[int]bool{}
	for k := range cells {
		rowsSet[k.r] = true
		colsSet[k.c] = true
	}
	rows := graphIncludedIndices(sortedKeys(rowsSet), excludedRows)
	cols := graphIncludedIndices(sortedKeys(colsSet), excludedCols)
	if len(rows) == 0 || len(cols) == 0 || len(rows)*len(cols) > 1_000_000 {
		return nil, false
	}
	ct := ChartTable{NumRows: len(rows), NumCols: len(cols)}
	ct.Cells = make([][]Cell, len(rows))
	for i, r := range rows {
		rowCells := make([]Cell, len(cols))
		for j, c := range cols {
			rowCells[j] = Cell{Text: cells[coord{r, c}]}
		}
		ct.Cells[i] = rowCells
	}
	return &ct, true
}
