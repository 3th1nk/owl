// Package xls 解析 Excel 97-2003 二进制工作簿（[MS-XLS]，BIFF8）的
// Workbook 流：BOUNDSHEET/SST/XF/FORMAT 与工作表单元格记录，输出
// 逻辑网格表格（含合并跨度与日期/数值格式化）。
package xls

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// Cell 为表格单元格。
type Cell struct {
	Text    string
	RowSpan int
	ColSpan int
	Header  bool
}

// Sheet 为一个工作表。
type Sheet struct {
	Name   string
	Hidden bool
	Rows   int
	Cols   int
	Cells  [][]Cell
}

const (
	recBOF         = 0x0809
	recEOF         = 0x000A
	recBoundSheet  = 0x0085
	recSST         = 0x00FC
	recContinue    = 0x003C
	recFormat      = 0x041E
	recXF          = 0x00E0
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
)

type boundSheet struct {
	name   string
	offset int
	hidden bool
}

type rawCell struct {
	text    string
	isValue bool
	xf      int
}

type sheetBuilder struct {
	cells  map[int]map[int]rawCell
	merges [][4]int // r1, r2, c1, c2
}

// Parse 解析 Workbook 流（BIFF8）。
func Parse(workbook []byte) ([]Sheet, error) {
	if len(workbook) < 8 {
		return nil, errors.New("xls: 流过短")
	}
	// 全局子流。
	off := 0
	var (
		sheets     []boundSheet
		sstSegs    [][]byte
		inSST      bool
		formats    = map[int]string{}
		xfFmts     []int
		date1904   bool
		reachedEOF bool
	)
	for off+4 <= len(workbook) {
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
		switch typ {
		case recFilePass:
			return nil, errors.New("xls: 加密工作簿暂不支持")
		case recBoundSheet:
			if bs, ok := parseBoundSheet(data); ok {
				sheets = append(sheets, bs)
			}
		case recSST:
			inSST = true
			sstSegs = [][]byte{data}
		case recContinue:
			if inSST {
				sstSegs = append(sstSegs, data)
			}
		default:
			inSST = false
		}
		if off == 0 {
			break
		}
		// 非 SST 的其它记录。
		switch typ {
		case recFormat:
			if len(data) >= 4 {
				ifmt := int(binary.LittleEndian.Uint16(data))
				if s, ok := readXLUnicodeString(data[2:]); ok {
					formats[ifmt] = s
				}
			}
		case recXF:
			if len(data) >= 4 {
				xfFmts = append(xfFmts, int(binary.LittleEndian.Uint16(data[2:])))
			}
		case recDateMode:
			if len(data) >= 2 {
				date1904 = binary.LittleEndian.Uint16(data) == 1
			}
		}
	}
	if !reachedEOF || len(sheets) == 0 {
		return nil, fmt.Errorf("xls: 全局子流不完整")
	}
	sst := parseSST(sstSegs)
	out := make([]Sheet, 0, len(sheets))
	for _, bs := range sheets {
		if bs.offset < 0 || bs.offset+4 > len(workbook) {
			continue
		}
		sb := &sheetBuilder{cells: map[int]map[int]rawCell{}}
		if err := parseSheet(workbook, bs.offset, sb, sst, xfFmts, formats, date1904); err != nil {
			continue // 单表失败不拖垮整簿
		}
		out = append(out, sb.build(bs.name, bs.hidden))
	}
	if len(out) == 0 {
		return nil, errors.New("xls: 未解析出工作表")
	}
	return out, nil
}

func parseBoundSheet(data []byte) (boundSheet, bool) {
	if len(data) < 8 {
		return boundSheet{}, false
	}
	pos := int(binary.LittleEndian.Uint32(data))
	state := data[4]
	cch := int(data[6])
	flags := data[7]
	high := flags&1 != 0
	raw := data[8:]
	var name string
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
	return boundSheet{name: name, offset: pos, hidden: state != 0}, true
}

func parseSheet(workbook []byte, start int, sb *sheetBuilder, sst []string, xfFmts []int, formats map[int]string, date1904 bool) error {
	if start+4 > len(workbook) {
		return errors.New("xls: 工作表偏移越界")
	}
	typ := binary.LittleEndian.Uint16(workbook[start:])
	if typ != recBOF {
		return errors.New("xls: 工作表不以 BOF 开始")
	}
	var pending *[3]int // 公式字符串结果的 (row,col,xf)
	off := start
	for off+4 <= len(workbook) {
		typ := binary.LittleEndian.Uint16(workbook[off:])
		ln := int(binary.LittleEndian.Uint16(workbook[off+2:]))
		if off+4+ln > len(workbook) {
			break
		}
		data := workbook[off+4 : off+4+ln]
		off += 4 + ln
		if typ == recEOF {
			break
		}
		switch typ {
		case recLabelSST:
			if len(data) >= 10 {
				row := int(binary.LittleEndian.Uint16(data))
				col := int(binary.LittleEndian.Uint16(data[2:]))
				xf := int(binary.LittleEndian.Uint16(data[4:]))
				isst := int(binary.LittleEndian.Uint32(data[6:]))
				text := ""
				if isst >= 0 && isst < len(sst) {
					text = sst[isst]
				}
				sb.set(row, col, rawCell{text: text, xf: xf})
			}
		case recLabel, recRString:
			if len(data) >= 9 {
				row := int(binary.LittleEndian.Uint16(data))
				col := int(binary.LittleEndian.Uint16(data[2:]))
				xf := int(binary.LittleEndian.Uint16(data[4:]))
				if s, ok := readXLUnicodeString(data[6:]); ok {
					sb.set(row, col, rawCell{text: s, xf: xf})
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
					case 0: // 字符串结果在后续 STRING 记录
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
				if s, ok := readXLUnicodeString(data); ok {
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
		}
	}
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

// build 生成逻辑网格 TableData 等价的 Sheet：补齐空行/列、应用合并跨度
// （覆盖格零值占位）与表头启发式。
func (sb *sheetBuilder) build(name string, hidden bool) Sheet {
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
	sh := Sheet{Name: name, Hidden: hidden}
	if maxRow < 0 || maxCol < 0 {
		return sh
	}
	if maxRow > 65535 {
		maxRow = 65535
	}
	if maxCol > 255 {
		maxCol = 255
	}
	// 网格内存守卫：极端稀疏坐标（如末尾单格）不按满幅分配。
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
	rows := make([][]Cell, maxRow+1)
	for r := range rows {
		row := make([]Cell, maxCol+1)
		if m := sb.cells[r]; m != nil {
			for c, raw := range m {
				if c <= maxCol {
					row[c] = Cell{Text: raw.text}
				}
			}
		}
		rows[r] = row
	}
	// 合并单元格：左上格记跨度，其余格零值占位。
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
	// 表头启发式：首行有文本且不含数值单元格 → 标表头。
	if len(rows) > 1 {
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
		if hasText && !hasValue {
			for c := range rows[0] {
				if rows[0][c].Text != "" {
					rows[0][c].Header = true
				}
			}
		}
	}
	sh.Rows, sh.Cols, sh.Cells = len(rows), maxCol+1, rows
	return sh
}

// readXLUnicodeString 读取记录内 XLUnicodeString（cch u16 + flags u8 + chars）。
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

// sstCursor 支持跨 CONTINUE 记录读取 SST。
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

// readString 解析 XLUnicodeRichExtendedString，处理跨记录续接的编码标志。
func (c *sstCursor) readString() (string, bool) {
	cch, ok := c.readU16()
	if !ok {
		return "", false
	}
	gb := c.readN(1)
	if len(gb) < 1 {
		return "", false
	}
	flags := gb[0]
	high := flags&1 != 0
	richCount, extLen := 0, 0
	if flags&8 != 0 {
		if richCount, ok = c.readU16(); !ok {
			return "", false
		}
	}
	if flags&4 != 0 {
		if extLen, ok = c.readU32(); !ok {
			return "", false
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
			// 续接字符数据前有一个新的编码标志字节。
			fb := c.readN(1)
			if len(fb) < 1 {
				break
			}
			high = fb[0]&1 != 0
		}
		seg := c.segs[c.si]
		if high {
			if c.pos+2 > len(seg) {
				// 单码元跨记录：按字节跨记录拼接（不带标志）。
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
	if richCount > 0 {
		c.readN(richCount * 4)
	}
	if extLen > 0 {
		c.readN(extLen)
	}
	return b.String(), true
}

func parseSST(segs [][]byte) []string {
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
	out := make([]string, 0, unique)
	for i := 0; i < unique; i++ {
		s, ok := c.readString()
		if !ok {
			break
		}
		out = append(out, s)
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

// formatNumber 按单元格格式索引渲染数值；日期/时间格式转为 ISO 形态
// （与 XLSX 后端口径一致），其余按最短浮点表示。
func formatNumber(v float64, xf int, xfFmts []int, formats map[int]string, date1904 bool) string {
	fmtIdx := 0
	if xf >= 0 && xf < len(xfFmts) {
		fmtIdx = xfFmts[xf]
	}
	isDate, isTime := dateFormatFlags(fmtIdx, formats[fmtIdx])
	if isDate || isTime {
		base := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
		if date1904 {
			base = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		secs := math.Round(v * 86400)
		t := base.Add(time.Duration(secs) * time.Second)
		switch {
		case isDate && isTime:
			return t.Format("2006-01-02 15:04:05")
		case isDate:
			return t.Format("2006-01-02")
		default:
			return t.Format("15:04:05")
		}
	}
	if v == math.Trunc(v) && math.Abs(v) < 1e15 {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// dateFormatFlags 判断格式索引/自定义格式串是否日期、时间。
func dateFormatFlags(fmtIdx int, custom string) (isDate, isTime bool) {
	switch fmtIdx {
	case 14, 15, 16, 17, 27, 28, 29, 30, 31, 34, 35, 36, 50, 51, 52, 53, 54, 55, 56, 57, 58:
		return true, false
	case 18, 19, 20, 21, 45, 46, 47:
		return false, true
	case 22, 164:
		// 22 = m/d/yy h:mm；164 视格式串而定
		if fmtIdx == 22 {
			return true, true
		}
	}
	s := strings.ToLower(custom)
	if s == "" {
		return false, false
	}
	// 去掉引号字面量、转义与方括号节。
	var b strings.Builder
	inQuote, inBracket := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\':
			i++
		case c == '"':
			inQuote = !inQuote
		case c == '[':
			inBracket = !inBracket
		case !inQuote && !inBracket:
			b.WriteByte(c)
		}
	}
	core := b.String()
	for _, r := range core {
		switch r {
		case 'y':
			isDate = true
		case 'd':
			isDate = true
		case 'h', 's':
			isTime = true
		case 'm':
			// 有 y/d 时是月份，有 h/s 时是分钟；单独 m 无法区分，默认日期。
			if isTime && !isDate {
				isTime = true
			} else {
				isDate = true
			}
		}
	}
	if !isDate && !isTime && strings.ContainsAny(core, "0#") && strings.Contains(core, ".") {
		return false, false
	}
	return isDate, isTime
}
