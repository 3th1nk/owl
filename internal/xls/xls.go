// Package xls parses Workbook streams of Excel 97-2003 binary workbooks
// ([MS-XLS], BIFF8) and Excel 5.0/95 workbooks (BIFF5): BOUNDSHEET/SST/XF/FORMAT
// and worksheet cell records, producing logical grid tables (including merged
// spans and date/number formatting).
package xls

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"

	xlsx "github.com/3th1nk/owl/internal/ooxml/xlsx"
)

// Font is the typography of a font referenced by a cell XF (aligned with IR
// Style fields).
type Font struct {
	Name   string
	Size   float64 // unit pt
	Bold   bool
	Italic bool
}

// RichRun is one FormatRun of a rich-text string as stored in the file: Start
// is the zero-based index of the run's first UTF-16 code unit, Font the index
// into the workbook font table.
type RichRun struct {
	Start int
	Font  int
}

// CellRun is a rich-text run resolved against the cell text and the workbook
// font table: Start is the zero-based rune offset into Cell.Text where the run
// begins (it applies up to the next run's start), Font the run's font (nil when
// the font index is out of range).
type CellRun struct {
	Start int
	Font  *Font
}

// Cell is a table cell.
type Cell struct {
	Text          string
	RowSpan       int
	ColSpan       int
	Header        bool
	Style         *Font
	Align         string // horizontal alignment from the XF's alc field ("" when general)
	Link          string // hyperlink URL (HLINK record)
	Comment       string // cell comment (NOTE + OBJ/TXO)
	CommentAuthor string
	Runs          []CellRun // rich-text formatting runs (SST rich strings, RSTRING); nil for plain text
}

// Sheet is a worksheet (including chart sheets).
type Sheet struct {
	Name   string
	Hidden bool
	Rows   int
	Cols   int
	Cells  [][]Cell
	Images []Image
	Charts []ChartTable
}

const (
	recBOF         = 0x0809
	recEOF         = 0x000A
	recBoundSheet  = 0x0085
	recSST         = 0x00FC
	recContinue    = 0x003C
	recFormat      = 0x041E
	recFont        = 0x0031
	recXF          = 0x00E0
	recHLink       = 0x01B8
	recDateMode    = 0x0022
	recLabelSST    = 0x00FD
	recLabel       = 0x0204
	recRString     = 0x00D6
	recNumber      = 0x0203
	recRK          = 0x027E
	recMulRK       = 0x00BD
	recFormula     = 0x0006
	recString      = 0x0207
	recBoolErr     = 0x0205
	recMergedCells = 0x00E5
	recFilePass    = 0x002F
	recCodePage    = 0x0042
)

// xlsHorizAlign maps the 3-bit horizontal alignment of a BIFF8 XF alignment
// byte to its OOXML-style token ("" for general and values without an IR
// equivalent: fill, center-across-selection, distributed).
func xlsHorizAlign(v int) string {
	switch v {
	case 1:
		return "left"
	case 2:
		return "center"
	case 3:
		return "right"
	case 5:
		return "justify"
	}
	return ""
}

type boundSheet struct {
	name      string
	offset    int
	hidden    bool
	sheetType byte
}

type rawCell struct {
	text    string
	isValue bool
	xf      int
	runs    []RichRun
}

type xlsChartSpec struct {
	row, col    int
	sourceSheet int
	rows, cols  []int
}

type xlsNote struct {
	row, col int
	idObj    int
	author   string
}

type xlsCellNote struct {
	row, col int
	text     string
	author   string
}

type sheetBuilder struct {
	cells  map[int]map[int]rawCell
	merges [][4]int // r1, r2, c1, c2
	links  map[[2]int]string
	images []Image
	charts []xlsChartSpec
	notes  []xlsCellNote
}

// Probe reports Workbook-stream facts without a full parse: whether the
// stream is encrypted, and how many BOUNDSHEET records the globals substream
// declares (0 when encrypted or unreadable).
func Probe(workbook []byte) (encrypted bool, sheets int) {
	if findFilePass(workbook) != nil {
		return true, 0
	}
	for off := 0; off+4 <= len(workbook); {
		typ := binary.LittleEndian.Uint16(workbook[off:])
		ln := int(binary.LittleEndian.Uint16(workbook[off+2:]))
		if off+4+ln > len(workbook) {
			break
		}
		if typ == recBoundSheet {
			sheets++
		}
		if typ == recEOF { // end of the globals substream
			break
		}
		off += 4 + ln
	}
	return false, sheets
}

// Parse parses a Workbook stream (BIFF8 or BIFF5) without cancellation polling.
func Parse(workbook []byte, password string) ([]Sheet, error) {
	return ParseCtx(nil, workbook, password)
}

// pollXlsCtx reports the context error every 1024 records (nil ctx is valid).
func pollXlsCtx(ctx context.Context, ticks *int) error {
	if ctx == nil {
		return nil
	}
	if *ticks++; *ticks&1023 == 0 {
		return ctx.Err()
	}
	return nil
}

// ParseCtx parses a Workbook stream (BIFF8 or BIFF5), polling ctx per slice
// of records in the globals and per-sheet walks so cancellation stays
// responsive on large workbooks. ctx may be nil.
func ParseCtx(ctx context.Context, workbook []byte, password string) ([]Sheet, error) {
	g, err := parseGlobals(ctx, workbook, password)
	if err != nil {
		return nil, err
	}
	workbook = g.workbook
	sheets := g.sheets
	sst := g.sst
	xfFmts := g.xfFmts
	formats := g.formats
	date1904 := g.date1904
	biff8 := g.biff8
	codepage := g.codepage
	bstore := g.bstore
	externSheets := g.externSheets
	xfFonts := g.xfFonts
	xfAligns := g.xfAligns
	fonts := g.fonts
	out := make([]Sheet, 0, len(sheets))
	sheetOutByIndex := map[int]int{}
	pendingCharts := map[int][]xlsChartSpec{}
	type pendingChartSheet struct {
		outIdx int
		sel    chartSelection
		ok     bool
	}
	var pendingChartSheets []pendingChartSheet
	for idx, bs := range sheets {
		if bs.sheetType == 0x02 {
			// Standalone chart sheet: parse the BRAI source range of its chart
			// substream; the data table is filled in after all sheets are built.
			outIdx := len(out)
			out = append(out, Sheet{Name: bs.name, Hidden: bs.hidden})
			records := readChartStreamFrom(workbook, bs.offset)
			sel, ok := chartSourceSelection(records, idx, externSheets)
			pendingChartSheets = append(pendingChartSheets, pendingChartSheet{outIdx: outIdx, sel: sel, ok: ok})
			continue
		}
		if bs.sheetType != 0x00 {
			continue
		}
		if bs.offset < 0 || bs.offset+4 > len(workbook) {
			continue
		}
		sb := &sheetBuilder{cells: map[int]map[int]rawCell{}, links: map[[2]int]string{}}
		if err := parseSheet(ctx, workbook, bs.offset, sb, sst, xfFmts, formats, date1904, biff8, codepage, bstore, idx, externSheets); err != nil {
			// One failed sheet must not fail the whole workbook — but a
			// cancellation is not a sheet failure and must abort.
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		sh := sb.build(bs.name, bs.hidden, xfFonts, xfAligns, fonts, biff8)
		outIdx := len(out)
		sheetOutByIndex[idx] = outIdx
		out = append(out, sh)
		if len(sb.charts) > 0 {
			pendingCharts[outIdx] = sb.charts
		}
	}
	for outIdx, specs := range pendingCharts {
		for _, spec := range specs {
			srcOut, ok := sheetOutByIndex[spec.sourceSheet]
			if !ok {
				continue
			}
			ct := chartTableFromSheet(&out[srcOut], spec.rows, spec.cols, spec.row, spec.col)
			out[outIdx].Charts = append(out[outIdx].Charts, ct)
		}
	}
	for _, ps := range pendingChartSheets {
		if !ps.ok {
			continue
		}
		srcOut, ok := sheetOutByIndex[ps.sel.sheetIndex]
		if !ok {
			continue
		}
		ct := chartTableFromSheet(&out[srcOut], ps.sel.rows, ps.sel.cols, 0, 0)
		out[ps.outIdx].Charts = append(out[ps.outIdx].Charts, ct)
	}
	if len(out) == 0 {
		return nil, errors.New("xls: no sheets parsed")
	}
	return out, nil
}

// xlsGlobals is the parsed workbook-level state shared by ParseCtx and
// StreamCtx.
type xlsGlobals struct {
	workbook     []byte
	sheets       []boundSheet
	sst          []sharedString
	xfFmts       []int
	formats      map[int]string
	date1904     bool
	biff8        bool
	codepage     int
	bstore       map[int]Image
	externSheets []int
	xfFonts      []int
	xfAligns     []string
	fonts        []Font
}

// parseGlobals decrypts the workbook when needed and parses the globals
// substream (SST, formats, fonts, XFs, BOUNDSHEET entries, drawing BStore).
func parseGlobals(ctx context.Context, workbook []byte, password string) (*xlsGlobals, error) {
	if len(workbook) < 8 {
		return nil, errors.New("xls: stream too short")
	}
	// Password-protected workbook: decrypt in place before walking records
	// (the walk needs plain payloads; headers are plain either way).
	if findFilePass(workbook) != nil {
		if password == "" {
			return nil, ErrPasswordRequired
		}
		plain, err := decryptWorkbook(workbook, password)
		if err != nil {
			return nil, err
		}
		workbook = plain
	}
	// Globals substream.
	off := 0
	ticks := 0
	var (
		sheets          []boundSheet
		sstSegs         [][]byte
		inSST           bool
		drawingGroup    [][]byte
		inDrawingGrp    bool
		formats         = map[int]string{}
		xfFmts          []int
		xfFonts         []int
		xfAligns        []string
		fonts           []Font
		date1904        bool
		reachedEOF      bool
		biff8           = true // BOF version 0x0600; 0x0500 is BIFF5 (Excel 5.0/95)
		codepage        = 1252
		seenBOF         bool
		internalSupbook []bool
		externPayloads  [][]byte
	)
	for off+4 <= len(workbook) {
		if err := pollXlsCtx(ctx, &ticks); err != nil {
			return nil, err
		}
		typ := binary.LittleEndian.Uint16(workbook[off:])
		ln := int(binary.LittleEndian.Uint16(workbook[off+2:]))
		if off+4+ln > len(workbook) {
			break
		}
		data := workbook[off+4 : off+4+ln]
		off += 4 + ln
		if typ == recEOF {
			reachedEOF = true
			break
		}
		if typ == recBOF && !seenBOF {
			seenBOF = true
			if len(data) >= 2 && binary.LittleEndian.Uint16(data) == 0x0500 {
				biff8 = false
			}
		}
		switch typ {
		case recFilePass:
			// Payload zeroed by the decryption above; nothing to extract.
		case recCodePage:
			if len(data) >= 2 {
				if cp := int(binary.LittleEndian.Uint16(data)); cp > 0 {
					codepage = cp
				}
			}
		case recBoundSheet:
			if bs, ok := parseBoundSheet(data, biff8, codepage); ok && bs.sheetType != 0x06 {
				sheets = append(sheets, bs)
			}
		case recSST:
			inSST = true
			sstSegs = [][]byte{data}
		case recMSODrawingGroup:
			inDrawingGrp = true
			drawingGroup = append(drawingGroup, data)
		case recContinue:
			if inSST {
				sstSegs = append(sstSegs, data)
			}
			if inDrawingGrp {
				drawingGroup = append(drawingGroup, data)
			}
		default:
			inSST = false
			inDrawingGrp = false
		}
		if off == 0 {
			break
		}
		// Other non-SST records.
		switch typ {
		case recFormat:
			if len(data) >= 4 {
				ifmt := int(binary.LittleEndian.Uint16(data))
				var s string
				var ok bool
				if biff8 {
					s, ok = readXLUnicodeString(data[2:])
				} else {
					s, ok = readXLSByteString(data[2:], true, codepage)
				}
				if ok {
					formats[ifmt] = s
				}
			}
		case recFont:
			fonts = append(fonts, parseFont(data, biff8, codepage))
		case recXF:
			// XF alignment: BIFF8 field_4 (bytes 6-7) low 3 bits hold alc --
			// verified against LibreOffice-written cells (center/right/justify
			// land on data[6]). BIFF5 XFs are shorter (alc at byte 7 low 3
			// bits per the BIFF5 field layout) and are not parsed here.
			if len(data) >= 4 {
				xfFonts = append(xfFonts, int(binary.LittleEndian.Uint16(data)))
				xfFmts = append(xfFmts, int(binary.LittleEndian.Uint16(data[2:])))
				alc := ""
				if biff8 && len(data) >= 7 {
					alc = xlsHorizAlign(int(data[6] & 0x07))
				}
				xfAligns = append(xfAligns, alc)
			}
		case recDateMode:
			if len(data) >= 2 {
				date1904 = binary.LittleEndian.Uint16(data) == 1
			}
		case recSupBook:
			internal := len(data) >= 4 && binary.LittleEndian.Uint16(data[2:]) == 0x0401
			internalSupbook = append(internalSupbook, internal)
		case recExternSheet:
			externPayloads = append(externPayloads, append([]byte(nil), data...))
		}
	}
	if !reachedEOF || len(sheets) == 0 {
		return nil, fmt.Errorf("xls: incomplete globals substream")
	}
	sst := parseSST(sstSegs)
	var groupData []byte
	for _, seg := range drawingGroup {
		groupData = append(groupData, seg...)
	}
	return &xlsGlobals{
		workbook:     workbook,
		sheets:       sheets,
		sst:          sst,
		xfFmts:       xfFmts,
		formats:      formats,
		date1904:     date1904,
		biff8:        biff8,
		codepage:     codepage,
		bstore:       decodeExcelBStore(groupData),
		externSheets: buildExternSheets(internalSupbook, externPayloads),
		xfFonts:      xfFonts,
		xfAligns:     xfAligns,
		fonts:        fonts,
	}, nil
}

func parseBoundSheet(data []byte, biff8 bool, codepage int) (boundSheet, bool) {
	if len(data) < 8 {
		return boundSheet{}, false
	}
	pos := int(binary.LittleEndian.Uint32(data))
	state := data[4]
	sheetType := data[5]
	cch := int(data[6])
	var name string
	if !biff8 {
		raw := data[7:]
		n := cch
		if n > len(raw) {
			n = len(raw)
		}
		name = decodeXLSBytes(raw[:n], codepage)
		return boundSheet{name: name, offset: pos, hidden: state != 0, sheetType: sheetType}, true
	}
	flags := data[7]
	high := flags&1 != 0
	raw := data[8:]
	if high {
		n := cch * 2
		if n > len(raw) {
			n = len(raw)
		}
		name = decodeUTF16LE(raw[:n])
	} else {
		n := cch
		if n > len(raw) {
			n = len(raw)
		}
		var b strings.Builder
		for _, c := range raw[:n] {
			b.WriteRune(rune(c))
		}
		name = b.String()
	}
	return boundSheet{name: name, offset: pos, hidden: state != 0, sheetType: sheetType}, true
}

func parseSheet(ctx context.Context, workbook []byte, start int, sb *sheetBuilder, sst []sharedString, xfFmts []int, formats map[int]string, date1904, biff8 bool, codepage int, bstore map[int]Image, sheetIndex int, externSheets []int) error {
	if start+4 > len(workbook) {
		return errors.New("xls: sheet offset out of range")
	}
	typ := binary.LittleEndian.Uint16(workbook[start:])
	if typ != recBOF {
		return errors.New("xls: sheet does not start with BOF")
	}
	var pending *[3]int // (row,col,xf) of a pending formula string result
	var drawingChunks [][]byte
	var objects []xlsObject
	var notes []xlsNote
	var chartStreams [][]biffRecord
	var chartRecords []biffRecord
	depth := 0
	off := start
	ticks := 0
	for off+4 <= len(workbook) {
		if err := pollXlsCtx(ctx, &ticks); err != nil {
			return err
		}
		typ := binary.LittleEndian.Uint16(workbook[off:])
		ln := int(binary.LittleEndian.Uint16(workbook[off+2:]))
		if off+4+ln > len(workbook) {
			break
		}
		data := workbook[off+4 : off+4+ln]
		off += 4 + ln
		if typ == recBOF {
			depth++
			if depth == 2 && len(data) >= 4 && binary.LittleEndian.Uint16(data[2:]) == chartSubstr {
				chartRecords = []biffRecord{{typ: typ, data: data}}
			}
			continue
		}
		if depth > 1 {
			if chartRecords != nil {
				chartRecords = append(chartRecords, biffRecord{typ: typ, data: data})
			}
			if typ == recEOF {
				depth--
				if depth == 1 && chartRecords != nil {
					chartStreams = append(chartStreams, chartRecords)
					chartRecords = nil
				}
			}
			continue
		}
		if typ == recEOF {
			depth--
			if depth <= 0 {
				break
			}
			continue
		}
		switch typ {
		case recLabelSST:
			if len(data) >= 10 {
				row := int(binary.LittleEndian.Uint16(data))
				col := int(binary.LittleEndian.Uint16(data[2:]))
				xf := int(binary.LittleEndian.Uint16(data[4:]))
				isst := int(binary.LittleEndian.Uint32(data[6:]))
				text := ""
				var runs []RichRun
				if isst >= 0 && isst < len(sst) {
					text, runs = sst[isst].text, sst[isst].runs
				}
				sb.set(row, col, rawCell{text: text, runs: runs, xf: xf})
			}
		case recLabel, recRString:
			if len(data) >= 8 {
				row := int(binary.LittleEndian.Uint16(data))
				col := int(binary.LittleEndian.Uint16(data[2:]))
				xf := int(binary.LittleEndian.Uint16(data[4:]))
				var s string
				var ok bool
				if biff8 {
					s, ok = readXLUnicodeString(data[6:])
				} else {
					s, ok = readXLSByteString(data[6:], false, codepage)
				}
				if ok {
					cell := rawCell{text: s, xf: xf}
					if typ == recRString {
						cell.runs = rstringRuns(data[6:], biff8)
					}
					sb.set(row, col, cell)
				}
			}
		case recNumber:
			if len(data) >= 14 {
				row := int(binary.LittleEndian.Uint16(data))
				col := int(binary.LittleEndian.Uint16(data[2:]))
				xf := int(binary.LittleEndian.Uint16(data[4:]))
				v := math.Float64frombits(binary.LittleEndian.Uint64(data[6:]))
				sb.set(row, col, rawCell{text: formatNumber(v, xf, xfFmts, formats, date1904), isValue: true, xf: xf})
			}
		case recRK:
			if len(data) >= 10 {
				row := int(binary.LittleEndian.Uint16(data))
				col := int(binary.LittleEndian.Uint16(data[2:]))
				xf := int(binary.LittleEndian.Uint16(data[4:]))
				rk := binary.LittleEndian.Uint32(data[6:])
				v := rkValue(rk)
				sb.set(row, col, rawCell{text: formatNumber(v, xf, xfFmts, formats, date1904), isValue: true, xf: xf})
			}
		case recMulRK:
			if len(data) >= 6 {
				row := int(binary.LittleEndian.Uint16(data))
				colFirst := int(binary.LittleEndian.Uint16(data[2:]))
				n := (len(data) - 6) / 6
				for i := 0; i < n; i++ {
					p := 4 + i*6
					xf := int(binary.LittleEndian.Uint16(data[p:]))
					rk := binary.LittleEndian.Uint32(data[p+2:])
					v := rkValue(rk)
					sb.set(row, colFirst+i, rawCell{text: formatNumber(v, xf, xfFmts, formats, date1904), isValue: true, xf: xf})
				}
			}
		case recBoolErr:
			if len(data) >= 8 {
				row := int(binary.LittleEndian.Uint16(data))
				col := int(binary.LittleEndian.Uint16(data[2:]))
				xf := int(binary.LittleEndian.Uint16(data[4:]))
				val := data[6]
				isErr := data[7] != 0
				var text string
				if isErr {
					text = errText(val)
				} else if val != 0 {
					text = "TRUE"
				} else {
					text = "FALSE"
				}
				sb.set(row, col, rawCell{text: text, isValue: true, xf: xf})
			}
		case recFormula:
			if len(data) >= 14 {
				row := int(binary.LittleEndian.Uint16(data))
				col := int(binary.LittleEndian.Uint16(data[2:]))
				xf := int(binary.LittleEndian.Uint16(data[4:]))
				res := data[6:14]
				if res[6] == 0xFF && res[7] == 0xFF {
					switch res[0] {
					case 0: // string result is in a following STRING record
						pending = &[3]int{row, col, xf}
					case 1:
						t := "FALSE"
						if res[2] != 0 {
							t = "TRUE"
						}
						sb.set(row, col, rawCell{text: t, isValue: true, xf: xf})
					case 2:
						sb.set(row, col, rawCell{text: errText(res[2]), isValue: true, xf: xf})
					case 3:
						sb.set(row, col, rawCell{text: "", xf: xf})
					}
				} else {
					v := math.Float64frombits(binary.LittleEndian.Uint64(res))
					sb.set(row, col, rawCell{text: formatNumber(v, xf, xfFmts, formats, date1904), isValue: true, xf: xf})
				}
			}
		case recString:
			if pending != nil {
				var s string
				var ok bool
				if biff8 {
					s, ok = readXLUnicodeString(data)
				} else {
					s, ok = readXLSByteString(data, false, codepage)
				}
				if ok {
					sb.set(pending[0], pending[1], rawCell{text: s, xf: pending[2]})
				}
				pending = nil
			}
		case recMergedCells:
			if len(data) >= 2 {
				cnt := int(binary.LittleEndian.Uint16(data))
				for i := 0; i < cnt && 2+i*8+8 <= len(data); i++ {
					p := 2 + i*8
					r1 := int(binary.LittleEndian.Uint16(data[p:]))
					r2 := int(binary.LittleEndian.Uint16(data[p+2:]))
					c1 := int(binary.LittleEndian.Uint16(data[p+4:]))
					c2 := int(binary.LittleEndian.Uint16(data[p+6:]))
					if r2 >= r1 && c2 >= c1 {
						sb.merges = append(sb.merges, [4]int{r1, r2, c1, c2})
					}
				}
			}
		case recHLink:
			applyHLink(sb, data)
		case recNote:
			if len(data) >= 8 {
				n := xlsNote{
					row:   int(binary.LittleEndian.Uint16(data)),
					col:   int(binary.LittleEndian.Uint16(data[2:])),
					idObj: int(binary.LittleEndian.Uint16(data[6:])),
				}
				if len(data) >= 10 {
					cch := int(binary.LittleEndian.Uint16(data[8:]))
					if cch > 0 && len(data) >= 11 {
						flags := data[10]
						start := 11
						width := 1
						if flags&1 != 0 {
							width = 2
						}
						if end := start + cch*width; end <= len(data) {
							if width == 2 {
								n.author = decodeUTF16LE(data[start:end])
							} else {
								n.author = decodeXLSBytes(data[start:end], codepage)
							}
						}
					}
				}
				notes = append(notes, n)
			}
		case recMSODrawing:
			// MSODRAWING may be followed by CONTINUE segments: collect them all
			// and extract shapes afterward.
			segs := [][]byte{data}
			for off+4 <= len(workbook) {
				t2 := binary.LittleEndian.Uint16(workbook[off:])
				l2 := int(binary.LittleEndian.Uint16(workbook[off+2:]))
				if t2 != recContinue || off+4+l2 > len(workbook) {
					break
				}
				segs = append(segs, workbook[off+4:off+4+l2])
				off += 4 + l2
			}
			drawingChunks = append(drawingChunks, segs...)
		case recObj:
			if obj, ok := parseXLSObject(data); ok {
				objects = append(objects, obj)
			}
		case recTXO:
			segs := [][]byte{data}
			for off+4 <= len(workbook) {
				t2 := binary.LittleEndian.Uint16(workbook[off:])
				l2 := int(binary.LittleEndian.Uint16(workbook[off+2:]))
				if t2 != recContinue || off+4+l2 > len(workbook) {
					break
				}
				segs = append(segs, workbook[off+4:off+4+l2])
				off += 4 + l2
			}
			if len(objects) > 0 {
				if text, ok := readXLSTxoText(data, segs[1:]); ok {
					objects[len(objects)-1].text = text
				}
			}
		}
	}
	var drawingData []byte
	for _, chunk := range drawingChunks {
		drawingData = append(drawingData, chunk...)
	}
	bindXLSObjects(sb, objects, drawingData, bstore, chartStreams, sheetIndex, externSheets)
	bindXLSNotes(sb, notes, objects)
	return nil
}

func (sb *sheetBuilder) set(row, col int, c rawCell) {
	if row < 0 || col < 0 || row > 65535 || col > 255 {
		return
	}
	m := sb.cells[row]
	if m == nil {
		m = map[int]rawCell{}
		sb.cells[row] = m
	}
	m[col] = c
}

// build produces a Sheet equivalent to a logical grid TableData: pads empty
// rows/columns, applies merged spans (covered cells hold zero values), XF font
// styles and horizontal alignment, hyperlinks and the header heuristic.
func (sb *sheetBuilder) build(name string, hidden bool, xfFonts []int, xfAligns []string, fonts []Font, biff8 bool) Sheet {
	maxRow, maxCol := -1, -1
	for r, m := range sb.cells {
		if r > maxRow {
			maxRow = r
		}
		for c, cell := range m {
			if c > maxCol {
				maxCol = c
			}
			_ = cell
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
	sh := Sheet{Name: name, Hidden: hidden, Images: sb.images}
	if maxRow < 0 || maxCol < 0 {
		return sh
	}
	if maxRow > 65535 {
		maxRow = 65535
	}
	if maxCol > 255 {
		maxCol = 255
	}
	// Grid memory guard: extremely sparse coordinates (e.g. a single cell at the
	// end) must not allocate the full rectangle.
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
		if xf < 0 || xf >= len(xfFonts) {
			return nil
		}
		f, ok := fontAt(fonts, xfFonts[xf], biff8)
		if !ok {
			return nil
		}
		if f.Name == "" && f.Size == 0 && !f.Bold && !f.Italic {
			return nil
		}
		return &f
	}
	alignFor := func(xf int) string {
		if xf < 0 || xf >= len(xfAligns) {
			return ""
		}
		return xfAligns[xf]
	}
	rows := make([][]Cell, maxRow+1)
	for r := range rows {
		row := make([]Cell, maxCol+1)
		if m := sb.cells[r]; m != nil {
			for c, raw := range m {
				if c <= maxCol {
					row[c] = Cell{Text: raw.text, Style: fontFor(raw.xf), Align: alignFor(raw.xf), Runs: resolveRuns(raw.text, raw.runs, fonts, biff8)}
				}
			}
		}
		rows[r] = row
	}
	// Hyperlinks (HLINK records often appear at the end of the sheet, so fill
	// them in after cells are built).
	for key, link := range sb.links {
		r, c := key[0], key[1]
		if r < 0 || c < 0 || r > maxRow || c > maxCol {
			continue
		}
		rows[r][c].Link = link
	}
	// Cell comments (NOTE bound to TXO text).
	for _, note := range sb.notes {
		if note.row < 0 || note.col < 0 || note.row > maxRow || note.col > maxCol {
			continue
		}
		rows[note.row][note.col].Comment = note.text
		rows[note.row][note.col].CommentAuthor = note.author
	}
	// Merged cells: the top-left cell records spans; other cells hold zero
	// values.
	for _, mg := range sb.merges {
		r1, r2, c1, c2 := mg[0], mg[1], mg[2], mg[3]
		if r1 < 0 || c1 < 0 || r2 > maxRow || c2 > maxCol || r2 < r1 || c2 < c1 {
			continue
		}
		rows[r1][c1].RowSpan = r2 - r1 + 1
		rows[r1][c1].ColSpan = c2 - c1 + 1
		for r := r1; r <= r2; r++ {
			for c := c1; c <= c2; c++ {
				if r == r1 && c == c1 {
					continue
				}
				rows[r][c] = Cell{}
			}
		}
	}
	// Header heuristic: if the first row has text and no numeric cells, mark it
	// as a header.
	if len(rows) > 1 && firstRowIsHeader(sb, maxCol) {
		markHeaderRow(rows[0])
	}
	sh.Rows, sh.Cols, sh.Cells = len(rows), maxCol+1, rows
	return sh
}

// firstRowIsHeader reports the leading-header heuristic shared by Parse and
// Stream: the first row is a header when it has text and no value cells.
func firstRowIsHeader(sb *sheetBuilder, maxCol int) bool {
	hasText, hasValue := false, false
	for c, raw := range sb.cells[0] {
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
	return hasText && !hasValue
}

// markHeaderRow flags the non-empty cells of a header row.
func markHeaderRow(row []Cell) {
	for c := range row {
		if row[c].Text != "" {
			row[c].Header = true
		}
	}
}

// parseFont parses a FONT record: height (twips/20 -> pt), grbit italic bit,
// bls weight (>=700 bold) and font name; BIFF8 uses XLUnicodeStringNoCch
// (cch u8 + flags + data), BIFF5 uses a single-byte codepage string (cch u8 +
// codepage bytes).
func parseFont(data []byte, biff8 bool, codepage int) Font {
	var f Font
	if len(data) < 14 {
		return f
	}
	height := int(binary.LittleEndian.Uint16(data))
	flags := binary.LittleEndian.Uint16(data[2:])
	weight := int(binary.LittleEndian.Uint16(data[6:]))
	f.Size = float64(height) / 20
	f.Bold = weight >= 700
	f.Italic = flags&0x0002 != 0
	if !biff8 {
		if len(data) >= 15 {
			cch := int(data[14])
			raw := data[15:]
			n := cch
			if n > len(raw) {
				n = len(raw)
			}
			f.Name = decodeXLSBytes(raw[:n], codepage)
		}
		return f
	}
	if len(data) >= 16 {
		cch := int(data[14])
		high := data[15]&1 != 0
		raw := data[16:]
		if high {
			n := cch * 2
			if n > len(raw) {
				n = len(raw)
			}
			f.Name = decodeUTF16LE(raw[:n])
		} else {
			n := cch
			if n > len(raw) {
				n = len(raw)
			}
			var b strings.Builder
			for _, c := range raw[:n] {
				b.WriteRune(rune(c))
			}
			f.Name = b.String()
		}
	}
	return f
}

// xlsCodepageLabel maps a BIFF CODEPAGE value to an x/text encoding label.
func xlsCodepageLabel(cp int) string {
	switch cp {
	case 874:
		return "windows-874"
	case 932:
		return "shift_jis"
	case 936:
		return "gbk"
	case 949:
		return "euc-kr"
	case 950:
		return "big5"
	case 1250:
		return "windows-1250"
	case 1251:
		return "windows-1251"
	case 1252:
		return "windows-1252"
	case 1253:
		return "windows-1253"
	case 1254:
		return "windows-1254"
	case 1255:
		return "windows-1255"
	case 1256:
		return "windows-1256"
	case 1257:
		return "windows-1257"
	case 1258:
		return "windows-1258"
	}
	return "windows-1252"
}

// decodeXLSBytes decodes a single-byte string using a BIFF5 codepage (trims
// trailing NULs).
func decodeXLSBytes(b []byte, cp int) string {
	if enc, err := htmlindex.Get(xlsCodepageLabel(cp)); err == nil {
		if out, _, err := transform.Bytes(enc.NewDecoder(), b); err == nil {
			return strings.TrimRight(string(out), "\x00")
		}
	}
	var sb strings.Builder
	for _, c := range b {
		sb.WriteRune(rune(c))
	}
	return strings.TrimRight(sb.String(), "\x00")
}

// readXLSByteString reads a BIFF5 single-byte string: short means a u8
// character count, otherwise a u16 count, followed by decoding with the current
// codepage.
func readXLSByteString(data []byte, short bool, cp int) (string, bool) {
	var cch, start int
	if short {
		if len(data) < 1 {
			return "", false
		}
		cch, start = int(data[0]), 1
	} else {
		if len(data) < 2 {
			return "", false
		}
		cch, start = int(binary.LittleEndian.Uint16(data)), 2
	}
	if cch < 0 || start+cch > len(data) {
		return "", false
	}
	return decodeXLSBytes(data[start:start+cch], cp), true
}

// applyHLink parses an HLINK record: Ref8 row/column range + Hyperlink object
// target (aligned with DocVortex _apply_hlink / _read_hyperlink_target).
func applyHLink(sb *sheetBuilder, payload []byte) {
	if len(payload) < 8 {
		return
	}
	rowFirst := int(binary.LittleEndian.Uint16(payload))
	rowLast := int(binary.LittleEndian.Uint16(payload[2:]))
	colFirst := int(binary.LittleEndian.Uint16(payload[4:]))
	colLast := int(binary.LittleEndian.Uint16(payload[6:]))
	if rowFirst > rowLast {
		rowFirst, rowLast = rowLast, rowFirst
	}
	if colFirst > colLast {
		colFirst, colLast = colLast, colFirst
	}
	target := readHyperlinkTarget(payload)
	if target == "" {
		return
	}
	if sb.links == nil {
		sb.links = map[[2]int]string{}
	}
	for r := rowFirst; r <= rowLast && r <= 65535; r++ {
		for c := colFirst; c <= colLast && c <= 255; c++ {
			sb.links[[2]int{r, c}] = target
		}
	}
}

// readHyperlinkUnicode reads a UTF-16 string prefixed with a u32 character
// count in a Hyperlink Object (trims trailing NULs).
func readHyperlinkUnicode(payload []byte, cursor int) (string, int) {
	if cursor+4 > len(payload) {
		return "", len(payload)
	}
	count := int(binary.LittleEndian.Uint32(payload[cursor:]))
	cursor += 4
	if count < 0 || count > (len(payload)-cursor)/2 {
		return "", len(payload)
	}
	raw := payload[cursor : cursor+count*2]
	cursor += count * 2
	return strings.TrimRight(decodeUTF16LE(raw), "\x00"), cursor
}

// readURLMoniker reads a UTF-16 URL prefixed with a u32 byte count in a URL
// Moniker.
func readURLMoniker(payload []byte, cursor int) (string, int) {
	if cursor+4 > len(payload) {
		return "", len(payload)
	}
	byteCount := int(binary.LittleEndian.Uint32(payload[cursor:]))
	cursor += 4
	if byteCount < 0 || byteCount > len(payload)-cursor {
		return "", len(payload)
	}
	raw := payload[cursor : cursor+byteCount]
	cursor += byteCount
	if len(raw)%2 != 0 {
		raw = raw[:len(raw)-1]
	}
	text := decodeUTF16LE(raw)
	if i := strings.IndexByte(text, 0); i >= 0 {
		text = text[:i]
	}
	return text, cursor
}

// readHyperlinkTarget parses the Hyperlink object of an HLINK record (cursor
// starts at 24).
func readHyperlinkTarget(payload []byte) string {
	if len(payload) < 32 {
		return ""
	}
	cursor := 24
	version := binary.LittleEndian.Uint32(payload[cursor:])
	flags := binary.LittleEndian.Uint32(payload[cursor+4:])
	cursor += 8
	if version != 2 {
		return ""
	}
	if flags&0x10 != 0 {
		_, cursor = readHyperlinkUnicode(payload, cursor)
	}
	if flags&0x80 != 0 {
		_, cursor = readHyperlinkUnicode(payload, cursor)
	}
	target := ""
	blockedLocalFile := false
	if flags&0x01 != 0 {
		if flags&0x0100 != 0 {
			target, cursor = readHyperlinkUnicode(payload, cursor)
		} else if cursor+16 <= len(payload) {
			moniker := payload[cursor : cursor+16]
			cursor += 16
			switch {
			case bytesEqual(moniker, urlMonikerGUID):
				target, cursor = readURLMoniker(payload, cursor)
			case bytesEqual(moniker, fileMonikerGUID):
				blockedLocalFile = true
			}
		}
	}
	location := ""
	if flags&0x08 != 0 {
		location, cursor = readHyperlinkUnicode(payload, cursor)
	}
	if location != "" {
		if target != "" {
			target = target + "#" + location
		} else {
			target = "#" + location
		}
	}
	if blockedLocalFile {
		return ""
	}
	return strings.TrimSpace(target)
}

// URL/File Moniker GUIDs (little-endian byte order).
var (
	urlMonikerGUID  = []byte{0xE0, 0xC9, 0xEA, 0x79, 0xF9, 0xBA, 0xCE, 0x11, 0x8C, 0x82, 0x00, 0xAA, 0x00, 0x4B, 0xA9, 0x0B}
	fileMonikerGUID = []byte{0x03, 0x03, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}
)

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// readXLUnicodeString reads an in-record XLUnicodeString (cch u16 + flags u8 +
// chars).
func readXLUnicodeString(data []byte) (string, bool) {
	if len(data) < 3 {
		return "", false
	}
	cch := int(binary.LittleEndian.Uint16(data))
	flags := data[2]
	high := flags&1 != 0
	raw := data[3:]
	if high {
		n := cch * 2
		if n > len(raw) {
			n = len(raw)
		}
		return decodeUTF16LE(raw[:n]), true
	}
	n := cch
	if n > len(raw) {
		n = len(raw)
	}
	var b strings.Builder
	for _, c := range raw[:n] {
		b.WriteRune(rune(c))
	}
	return b.String(), true
}

func decodeUTF16LE(b []byte) string {
	if len(b)%2 != 0 {
		b = b[:len(b)-1]
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u))
}

// sstCursor reads the SST across CONTINUE records.
type sstCursor struct {
	segs [][]byte
	si   int
	pos  int
}

func (c *sstCursor) ensure() bool {
	for c.si < len(c.segs) && c.pos >= len(c.segs[c.si]) {
		c.si++
		c.pos = 0
	}
	return c.si < len(c.segs)
}

func (c *sstCursor) readN(n int) []byte {
	out := make([]byte, 0, n)
	for len(out) < n {
		if !c.ensure() {
			break
		}
		avail := len(c.segs[c.si]) - c.pos
		take := n - len(out)
		if take > avail {
			take = avail
		}
		out = append(out, c.segs[c.si][c.pos:c.pos+take]...)
		c.pos += take
	}
	return out
}

func (c *sstCursor) readU16() (int, bool) {
	b := c.readN(2)
	if len(b) < 2 {
		return 0, false
	}
	return int(binary.LittleEndian.Uint16(b)), true
}

func (c *sstCursor) readU32() (int, bool) {
	b := c.readN(4)
	if len(b) < 4 {
		return 0, false
	}
	return int(binary.LittleEndian.Uint32(b)), true
}

// readString parses an XLUnicodeRichExtendedString, handling the encoding flags
// on record continuations, and returns its formatting runs.
func (c *sstCursor) readString() (string, []RichRun, bool) {
	cch, ok := c.readU16()
	if !ok {
		return "", nil, false
	}
	gb := c.readN(1)
	if len(gb) < 1 {
		return "", nil, false
	}
	flags := gb[0]
	high := flags&1 != 0
	richCount, extLen := 0, 0
	if flags&8 != 0 {
		if richCount, ok = c.readU16(); !ok {
			return "", nil, false
		}
	}
	if flags&4 != 0 {
		if extLen, ok = c.readU32(); !ok {
			return "", nil, false
		}
	}
	var b strings.Builder
	remaining := cch
	for remaining > 0 {
		if c.si >= len(c.segs) {
			break
		}
		if c.pos >= len(c.segs[c.si]) {
			c.si++
			c.pos = 0
			if c.si >= len(c.segs) {
				break
			}
			// A new encoding flag byte precedes continued character data.
			fb := c.readN(1)
			if len(fb) < 1 {
				break
			}
			high = fb[0]&1 != 0
		}
		seg := c.segs[c.si]
		if high {
			if c.pos+2 > len(seg) {
				// One code unit split across records: stitch the bytes across
				// records (without a flag byte).
				raw := c.readN(2)
				if len(raw) < 2 {
					break
				}
				b.WriteString(string(utf16.Decode([]uint16{binary.LittleEndian.Uint16(raw)})))
				remaining--
				continue
			}
			u := binary.LittleEndian.Uint16(seg[c.pos:])
			c.pos += 2
			b.WriteString(string(utf16.Decode([]uint16{u})))
			remaining--
		} else {
			b.WriteRune(rune(seg[c.pos]))
			c.pos++
			remaining--
		}
	}
	var runs []RichRun
	if richCount > 0 {
		runs = parseFormatRuns(c.readN(richCount * 4))
	}
	if extLen > 0 {
		c.readN(extLen)
	}
	return b.String(), runs, true
}

// sharedString is one SST entry: the string text and its formatting runs (nil
// for a plain string).
type sharedString struct {
	text string
	runs []RichRun
}

// parseFormatRuns decodes FormatRun entries (ich u16 + ifnt u16 each); a
// truncated tail is dropped.
func parseFormatRuns(b []byte) []RichRun {
	n := len(b) / 4
	if n == 0 {
		return nil
	}
	out := make([]RichRun, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, RichRun{
			Start: int(binary.LittleEndian.Uint16(b[i*4:])),
			Font:  int(binary.LittleEndian.Uint16(b[i*4+2:])),
		})
	}
	return out
}

// rstringRuns decodes the formatting runs of a BIFF8 RSTRING record body
// starting at cch: the character data is followed by cRun and cRun FormatRun
// entries. Returns nil when the record carries no runs.
func rstringRuns(data []byte, biff8 bool) []RichRun {
	if !biff8 || len(data) < 3 {
		return nil
	}
	cch := int(binary.LittleEndian.Uint16(data))
	pos := 3 + cch
	if data[2]&1 != 0 {
		pos += cch
	}
	if pos+2 > len(data) {
		return nil
	}
	n := int(binary.LittleEndian.Uint16(data[pos:]))
	pos += 2
	if n <= 0 || pos >= len(data) {
		return nil
	}
	if avail := (len(data) - pos) / 4; n > avail {
		n = avail
	}
	return parseFormatRuns(data[pos : pos+n*4])
}

// fontAt resolves a workbook font table index. BIFF8 font indices skip index 4
// ("there is no 4": the fifth FONT record is font index 5), so indices >= 4 map
// one position earlier in the file-order font list; BIFF5 indices are used as
// is. Verified against a LibreOffice-written workbook (7 FONT records addressed
// by indices 0-3 and 5-7) and Apache POI's getFontRecordAt.
func fontAt(fonts []Font, idx int, biff8 bool) (Font, bool) {
	if idx < 0 {
		return Font{}, false
	}
	pos := idx
	if biff8 && idx >= 4 {
		pos = idx - 1
	}
	if pos >= len(fonts) {
		return Font{}, false
	}
	return fonts[pos], true
}

// resolveRuns maps FormatRun entries onto the cell text: Start becomes a rune
// offset into text and Font the workbook font (nil when the index is out of
// range).
func resolveRuns(text string, runs []RichRun, fonts []Font, biff8 bool) []CellRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]CellRun, 0, len(runs))
	for _, r := range runs {
		cr := CellRun{Start: utf16OffsetToRune(text, r.Start)}
		if f, ok := fontAt(fonts, r.Font, biff8); ok {
			cr.Font = &f
		}
		out = append(out, cr)
	}
	return out
}

// utf16OffsetToRune converts a UTF-16 code unit offset into a rune offset in s
// (offsets past the end clamp to the rune count).
func utf16OffsetToRune(s string, ich int) int {
	if ich <= 0 {
		return 0
	}
	units, runes := 0, 0
	for _, r := range s {
		if units >= ich {
			return runes
		}
		units++
		if r > 0xFFFF {
			units++
		}
		runes++
	}
	return runes
}

func parseSST(segs [][]byte) []sharedString {
	if len(segs) == 0 {
		return nil
	}
	c := &sstCursor{segs: segs}
	total, ok := c.readU32()
	if !ok {
		return nil
	}
	unique, ok := c.readU32()
	if !ok {
		return nil
	}
	_ = total
	if unique < 0 || unique > 1<<20 {
		unique = 1 << 20
	}
	out := make([]sharedString, 0, unique)
	for i := 0; i < unique; i++ {
		s, runs, ok := c.readString()
		if !ok {
			break
		}
		out = append(out, sharedString{text: s, runs: runs})
	}
	return out
}

func rkValue(rk uint32) float64 {
	if rk&2 != 0 {
		v := int32(rk) >> 2
		f := float64(v)
		if rk&1 != 0 {
			f /= 100
		}
		return f
	}
	bits := uint64(rk&0xFFFFFFFC) << 32
	f := math.Float64frombits(bits)
	if rk&1 != 0 {
		f /= 100
	}
	return f
}

func errText(code byte) string {
	switch code {
	case 0x00:
		return "#NULL!"
	case 0x07:
		return "#DIV/0!"
	case 0x0F:
		return "#VALUE!"
	case 0x17:
		return "#REF!"
	case 0x1D:
		return "#NAME?"
	case 0x24:
		return "#NUM!"
	case 0x2A:
		return "#N/A"
	}
	return "#ERR"
}

// formatNumber renders a number using the cell's format index: it reuses the
// XLSX number format engine (so ISO dates/times and percent/currency display
// transforms apply); plain numbers use the shortest float representation.
func formatNumber(v float64, xf int, xfFmts []int, formats map[int]string, date1904 bool) string {
	fmtIdx := 0
	if xf >= 0 && xf < len(xfFmts) {
		fmtIdx = xfFmts[xf]
	}
	if text, ok := xlsx.RenderNumber(fmtIdx, formats[fmtIdx], v, date1904); ok {
		return text
	}
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}
