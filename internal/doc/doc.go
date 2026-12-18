// Package doc 解析 Word 97-2003 二进制文档（[MS-DOC]）的 WordDocument
// 流：FIB + 片段表（CLX/PlcPcd）还原主文档文本，处理字段代码与特殊字符。
package doc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"
)

// Block 为解析后的段落或表格：Text 为正文，Level 为标题层级（0 正文，
// 1–9 标题），Bold/Italic 为段落统一字符样式，List 非 nil 表示列表项，
// Links 为 HYPERLINK 域目标列表，Table 非 nil 表示表格块。
type Block struct {
	Text   string
	Level  int
	Bold   bool
	Italic bool
	List   *ListInfo
	Links  []string
	Images []Image
	Table  *Table
}

// ListInfo 为列表项的编号信息。Marker 为可见编号文本（如 "1."），
// 项目符号列表为空。
type ListInfo struct {
	Ordered bool
	Level   int
	Marker  string
}

// Cell 为表格单元格（网格口径：行内下标即列下标，跨度覆盖位以零值
// 占位）；Nested 为格内嵌套表格（tableDepth 更深的表格段落）。
type Cell struct {
	Text    string
	RowSpan int
	ColSpan int
	Header  bool
	Nested  []Table
}

// Table 为表格块的逻辑网格。
type Table struct {
	Rows [][]Cell
}

// Result 为 DOC 文档解析结果：主文档块与页眉/页脚/脚注文本。
type Result struct {
	Blocks    []Block
	Headers   []string
	Footers   []string
	Footnotes []string
}

// Parse 解析 WordDocument、表流（0Table/1Table）与 Data 流（图片），
// 返回带标题层级、列表、表格、图片、页眉页脚/脚注的解析结果。
func Parse(wordDoc, table, data []byte) (*Result, error) {
	if len(wordDoc) < 0x1AA {
		return nil, errors.New("doc: WordDocument stream too short")
	}
	if wIdent := binary.LittleEndian.Uint16(wordDoc); wIdent != 0xA5EC && wIdent != 0xA5DC {
		return nil, fmt.Errorf("doc: invalid FIB identifier 0x%04X", wIdent)
	}
	if flags := binary.LittleEndian.Uint16(wordDoc[0x0A:]); flags&0x0100 != 0 {
		return nil, errors.New("doc: encrypted documents not supported yet")
	}
	ccpText := int(binary.LittleEndian.Uint32(wordDoc[0x4C:]))
	ccpFtn := int(binary.LittleEndian.Uint32(wordDoc[0x50:]))
	ccpHdd := int(binary.LittleEndian.Uint32(wordDoc[0x54:]))
	ccpMcr := int(binary.LittleEndian.Uint32(wordDoc[0x58:]))
	ccpAtn := int(binary.LittleEndian.Uint32(wordDoc[0x5C:]))
	ccpEdn := int(binary.LittleEndian.Uint32(wordDoc[0x60:]))
	totalCP := 0
	for off := 0x4C; off <= 0x68; off += 4 {
		totalCP += int(binary.LittleEndian.Uint32(wordDoc[off:]))
	}
	fcClx := int(binary.LittleEndian.Uint32(wordDoc[0x1A2:]))
	lcbClx := int(binary.LittleEndian.Uint32(wordDoc[0x1A6:]))
	if lcbClx <= 0 || fcClx < 0 || fcClx+lcbClx > len(table) {
		return nil, fmt.Errorf("doc: piece table out of range (fc=%d lcb=%d table=%d)", fcClx, lcbClx, len(table))
	}
	raw, pieces, err := pieceTableText(wordDoc, table[fcClx:fcClx+lcbClx], totalCP)
	if err != nil {
		return nil, err
	}
	defs := parseStyleDefs(wordDoc, table)
	styleLevels := resolveStyleLevels(defs)
	styleProps := resolveStyleRuns(defs)
	runs := parsePapxRuns(wordDoc, table)
	charRuns := parseChpxRuns(wordDoc, table)
	lists := parseListTables(wordDoc, table)
	res := &Result{}
	mainParas := scanParas(raw, pieces, runs, charRuns, styleLevels, styleProps, 0, ccpText, lists, true, data)
	res.Blocks = buildMainBlocks(mainParas, floatingPictures(wordDoc, table))
	if ccpFtn > 0 {
		res.Footnotes = noteTexts(raw, pieces, wordDoc, table, 3, ccpText, ccpFtn)
	}
	if ccpEdn > 0 {
		endnoteBase := ccpText + ccpFtn + ccpHdd + ccpMcr + ccpAtn
		if notes := noteTexts(raw, pieces, wordDoc, table, 47, endnoteBase, ccpEdn); len(notes) > 0 {
			res.Footnotes = append(res.Footnotes, notes...)
		}
	}
	if ccpHdd > 0 {
		base := ccpText + ccpFtn
		res.Headers, res.Footers = headerFooterTexts(raw, pieces, wordDoc, table, base, ccpHdd)
	}
	return res, nil
}

// ParseSimple 解析 Word 6/95 文档（无 0Table/1Table 流）：正文直接位于
// WordDocument 流的 fcMin..fcMac（单字节字符），按 lid 选代码页解码。
func ParseSimple(wordDoc []byte) (*Result, error) {
	if len(wordDoc) < 0x20 {
		return nil, errors.New("doc: WordDocument stream too short")
	}
	fcMin := int(binary.LittleEndian.Uint32(wordDoc[0x18:]))
	fcMac := int(binary.LittleEndian.Uint32(wordDoc[0x1C:]))
	if fcMin < 0 || fcMac < fcMin || fcMac > len(wordDoc) {
		return nil, fmt.Errorf("doc: invalid Word 6 text range (fcMin=%d fcMac=%d)", fcMin, fcMac)
	}
	lid := int(binary.LittleEndian.Uint16(wordDoc[6:]))
	raw := decodeLegacyBytes(wordDoc[fcMin:fcMac], lid)
	var blocks []Block
	for _, p := range scanParas(raw, nil, nil, nil, nil, nil, 0, len(raw)+1, nil, false, nil) {
		blocks = append(blocks, Block{Text: p.text})
	}
	return &Result{Blocks: blocks}, nil
}

// piece 为主文档片段：CP 区间与 WordDocument 中的 FC 起点。
type piece struct {
	cpStart, cpEnd int
	fc             int
	compressed     bool
}

// pieceTableText 解析 CLX 并拼接主文档 CP 范围内文本，同时返回片段映射。
func pieceTableText(wordDoc, clx []byte, totalCP int) (string, []piece, error) {
	pos := 0
	for pos < len(clx) {
		switch clx[pos] {
		case 0x01: // Prc：跳过
			if pos+3 > len(clx) {
				return "", nil, errors.New("doc: truncated CLX")
			}
			cb := int(binary.LittleEndian.Uint16(clx[pos+1:]))
			pos += 3 + cb
		case 0x02: // Pcdt
			if pos+5 > len(clx) {
				return "", nil, errors.New("doc: truncated Pcdt")
			}
			lcb := int(binary.LittleEndian.Uint32(clx[pos+1:]))
			if lcb < 4 || pos+5+lcb > len(clx) {
				return "", nil, errors.New("doc: PlcPcd out of range")
			}
			plc := clx[pos+5 : pos+5+lcb]
			n := (lcb - 4) / 12
			var b strings.Builder
			var pieces []piece
			used := 0
			for i := 0; i < n; i++ {
				cpStart := int(binary.LittleEndian.Uint32(plc[i*4:]))
				cpEnd := int(binary.LittleEndian.Uint32(plc[(i+1)*4:]))
				count := cpEnd - cpStart
				if count <= 0 {
					continue
				}
				pcdOff := 4*(n+1) + i*8
				if pcdOff+8 > len(plc) {
					break
				}
				fcField := binary.LittleEndian.Uint32(plc[pcdOff+2:])
				compressed := fcField&0x40000000 != 0
				fc := int(fcField & 0x3FFFFFFF)
				if compressed {
					fc /= 2
				}
				if cpStart >= totalCP {
					break
				}
				if count > totalCP-cpStart {
					count = totalCP - cpStart
				}
				if compressed {
					if fc < 0 || fc+count > len(wordDoc) {
						return "", nil, errors.New("doc: text piece out of range")
					}
					for _, c := range wordDoc[fc : fc+count] {
						b.WriteRune(win1252Rune(c))
					}
				} else {
					if fc < 0 || fc+count*2 > len(wordDoc) {
						return "", nil, errors.New("doc: text piece out of range")
					}
					u := make([]uint16, count)
					for j := 0; j < count; j++ {
						u[j] = binary.LittleEndian.Uint16(wordDoc[fc+j*2:])
					}
					b.WriteString(string(utf16.Decode(u)))
				}
				pieces = append(pieces, piece{cpStart: cpStart, cpEnd: cpStart + count, fc: fc, compressed: compressed})
				used += count
				if used >= totalCP {
					break
				}
			}
			return b.String(), pieces, nil
		default:
			return "", nil, fmt.Errorf("doc: unknown CLX item 0x%02X", clx[pos])
		}
	}
	return "", nil, errors.New("doc: CLX has no piece table")
}

// cpToFC 把主文档 CP 映射到 WordDocument 中的 FC。
func cpToFC(pieces []piece, cp int) (int, bool) {
	for _, p := range pieces {
		if cp >= p.cpStart && cp < p.cpEnd {
			off := cp - p.cpStart
			if p.compressed {
				return p.fc + off, true
			}
			return p.fc + off*2, true
		}
	}
	return 0, false
}

// styleDef 为 STSH 样式定义中的关键字段。
type styleDef struct {
	name   string
	sti    int    // 内置样式索引（1–9 为 Heading 1–9，15 为 Title）
	base   int    // 基准样式 istd（0xFFF 表示无）
	grpprl []byte // 段落样式的 UPX[0] 属性（istd 之后）
}

// parseStyleDefs 解析样式表（STSH）的 istd → 样式定义。
func parseStyleDefs(wordDoc, table []byte) map[int]styleDef {
	if len(wordDoc) < 0xAA {
		return nil
	}
	fc := int(binary.LittleEndian.Uint32(wordDoc[0xA2:]))
	lcb := int(binary.LittleEndian.Uint32(wordDoc[0xA6:]))
	if lcb < 4 || fc < 0 || fc+lcb > len(table) {
		return nil
	}
	st := table[fc : fc+lcb]
	cbStshi := int(binary.LittleEndian.Uint16(st))
	if cbStshi < 4 || 2+cbStshi > len(st) {
		return nil
	}
	cstd := int(binary.LittleEndian.Uint16(st[2:]))
	cbBase := int(binary.LittleEndian.Uint16(st[4:]))
	if cbBase < 10 || cbBase > 18 {
		return nil
	}
	defs := map[int]styleDef{}
	off := 2 + cbStshi
	for i := 0; i < cstd && off+2 <= len(st); i++ {
		cb := int(binary.LittleEndian.Uint16(st[off:]))
		off += 2
		if cb == 0 {
			continue
		}
		if cb < 10 || off+cb > len(st) {
			break
		}
		std := st[off : off+cb]
		off += cb
		if len(std) < 10 || cbBase > len(std) {
			continue
		}
		info1 := int(binary.LittleEndian.Uint16(std))
		info2 := int(binary.LittleEndian.Uint16(std[2:]))
		upxCount := int(binary.LittleEndian.Uint16(std[4:]) & 0x000F)
		kind := info2 & 0x000F // 1 段落样式
		d := styleDef{
			sti:  info1 & 0x0FFF,
			base: (info2 >> 4) & 0x0FFF,
		}
		nameOff := cbBase
		if nameOff < 10 {
			nameOff = 10
		}
		cursor := nameOff
		if nameOff+2 <= len(std) {
			cch := int(binary.LittleEndian.Uint16(std[nameOff:]))
			if cch > 0 && nameOff+2+cch*2 <= len(std) {
				u := make([]uint16, cch)
				for j := range u {
					u[j] = binary.LittleEndian.Uint16(std[nameOff+2+j*2:])
				}
				d.name = string(utf16.Decode(u))
			}
			cursor = nameOff + 2 + cch*2 + 2
		}
		// UPX 数组：首项（段落样式）为 PAPX（前 2 字节 istd + sprms）。
		for k := 0; k < upxCount; k++ {
			if cursor%2 != 0 {
				cursor++
			}
			if cursor+2 > len(std) {
				break
			}
			ln := int(binary.LittleEndian.Uint16(std[cursor:]))
			cursor += 2
			if ln <= 0 || cursor+ln > len(std) {
				break
			}
			payload := std[cursor : cursor+ln]
			cursor += ln
			if k == 0 && kind == 1 && len(payload) >= 2 {
				d.grpprl = payload[2:]
			}
		}
		defs[i] = d
	}
	return defs
}

// resolveStyleLevels 把样式定义解析为 istd → 标题层级（1–9；0 非标题），
// 自身 sti/名称优先，其次沿基准样式链继承。
func resolveStyleLevels(defs map[int]styleDef) map[int]int {
	out := map[int]int{}
	if len(defs) == 0 {
		return out
	}
	var resolve func(istd int, seen map[int]bool) int
	resolve = func(istd int, seen map[int]bool) int {
		if lv, ok := out[istd]; ok {
			return lv
		}
		d, ok := defs[istd]
		if !ok {
			return 0
		}
		lv := 0
		if d.sti >= 1 && d.sti <= 9 {
			lv = d.sti
		} else if d.sti == 15 { // 内建 Title 样式
			lv = 1
		} else if l := headingLevelFromName(d.name); l > 0 {
			lv = l
		}
		if lv == 0 && d.base != 4095 && d.base != istd && !seen[d.base] {
			seen[istd] = true
			lv = resolve(d.base, seen)
		}
		out[istd] = lv
		return lv
	}
	for i := range defs {
		resolve(i, map[int]bool{})
	}
	return out
}

// resolveStyleRuns 沿 based-on 链解析段落样式的 UPX 属性（大纲级别/
// 列表索引与层级），作为段落 PAPX 的基底（对齐 DocVortex Stylesheet）。
func resolveStyleRuns(defs map[int]styleDef) map[int]papxRun {
	out := map[int]papxRun{}
	if len(defs) == 0 {
		return out
	}
	var resolve func(istd int, seen map[int]bool) papxRun
	resolve = func(istd int, seen map[int]bool) papxRun {
		if r, ok := out[istd]; ok {
			return r
		}
		d, ok := defs[istd]
		if !ok {
			return papxRun{outline: -1}
		}
		r := papxRun{outline: -1}
		if d.base != 4095 && d.base != istd && !seen[d.base] {
			seen[istd] = true
			r = resolve(d.base, seen)
		}
		if len(d.grpprl) > 0 {
			applyPapxSprms(d.grpprl, &r)
		}
		out[istd] = r
		return r
	}
	for i := range defs {
		resolve(i, map[int]bool{})
	}
	return out
}

func headingLevelFromName(name string) int {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "title" || s == "标题" || s == "文档标题" {
		return 1
	}
	for _, prefix := range []string{"heading", "标题"} {
		if strings.HasPrefix(s, prefix) {
			rest := strings.TrimLeft(strings.TrimSpace(strings.TrimPrefix(s, prefix)), "_ -")
			if rest == "" {
				return 1
			}
			if n, err := strconv.Atoi(rest); err == nil && n >= 1 && n <= 9 {
				return n
			}
		}
	}
	return 0
}

// papxRun 为 PAPX FKP 中的一段字符区间与段落属性：样式索引与从
// grpprl 解析出的表格/列表/大纲属性。Set 字段区分"显式设置"与缺省，
// 供样式继承与段落覆盖合并。
type papxRun struct {
	fcStart, fcEnd int
	istd           int
	outline        int // sprmPOutLvl：0 基大纲级别，-1 未设置
	outlineSet     bool
	ilfo           int // sprmPIlfo：列表索引（0 无）
	ilfoSet        bool
	ilvl           int // sprmPIlvl：列表层级（0 基）
	ilvlSet        bool
	inTable        bool
	rowMark        bool // fTtp（行结束标记段落）
	innerCell      bool
	innerRow       bool
	tableDepth     int
	tableHeader    bool
	tfmt           *rowTableFormat
}

// parsePapxRuns 解析 PlcfBtePapx 指向的 PAPX FKP 页面，得到 FC 区间 → istd。
func parsePapxRuns(wordDoc, table []byte) []papxRun {
	if len(wordDoc) < 0x10A {
		return nil
	}
	// FIB FibRgFcLcb97 第 13 对：fcPlcfBtePapx / lcbPlcfBtePapx。
	fc := int(binary.LittleEndian.Uint32(wordDoc[0x102:]))
	lcb := int(binary.LittleEndian.Uint32(wordDoc[0x106:]))
	if lcb < 12 || fc < 0 || fc+lcb > len(table) {
		return nil
	}
	n := (lcb - 4) / 8
	if n <= 0 || 4*(n+1)+4*n > lcb {
		return nil
	}
	var runs []papxRun
	for i := 0; i < n; i++ {
		pn := int(binary.LittleEndian.Uint32(table[fc+4*(n+1)+i*4:]))
		pageOff := pn * 512
		if pageOff < 0 || pageOff+512 > len(wordDoc) {
			continue
		}
		crun := int(wordDoc[pageOff+511])
		if crun <= 0 || crun > 101 {
			continue
		}
		for x := 0; x < crun; x++ {
			fcStart := int(binary.LittleEndian.Uint32(wordDoc[pageOff+x*4:]))
			fcEnd := int(binary.LittleEndian.Uint32(wordDoc[pageOff+(x+1)*4:]))
			if fcStart >= fcEnd {
				continue
			}
			bxOff := pageOff + (crun+1)*4 + x*13
			if bxOff >= pageOff+511 {
				break
			}
			boff := 2 * int(wordDoc[bxOff])
			p := pageOff + boff
			if boff == 0 || p >= pageOff+512 {
				continue
			}
			var size, start int
			if wordDoc[p] != 0 {
				size = 2*int(wordDoc[p]) - 1
				start = p + 1
			} else {
				if p+1 >= pageOff+512 {
					continue
				}
				size = 2 * int(wordDoc[p+1])
				start = p + 2
			}
			istd := 0
			run := papxRun{fcStart: fcStart, fcEnd: fcEnd, outline: -1}
			if size >= 2 && start+2 <= pageOff+512 {
				istd = int(binary.LittleEndian.Uint16(wordDoc[start:]))
				run.istd = istd
				applyPapxSprms(wordDoc[start+2:start+size], &run)
			} else if size == 1 && start < pageOff+512 {
				run.istd = int(wordDoc[start])
			}
			runs = append(runs, run)
		}
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].fcStart < runs[j].fcStart })
	return runs
}

func lookupPapx(runs []papxRun, fc int) (papxRun, bool) {
	i := sort.Search(len(runs), func(i int) bool { return runs[i].fcEnd > fc })
	if i < len(runs) && runs[i].fcStart <= fc && fc < runs[i].fcEnd {
		return runs[i], true
	}
	return papxRun{}, false
}

// decodeLegacyBytes 按 Word 6/95 语言标识 lid 选择 ANSI 代码页解码正文。
func decodeLegacyBytes(data []byte, lid int) string {
	label := legacyCodepageLabel(lid)
	if enc, err := htmlindex.Get(label); err == nil {
		if out, _, err := transform.Bytes(enc.NewDecoder(), data); err == nil {
			return string(out)
		}
	}
	var b strings.Builder
	for _, c := range data {
		b.WriteRune(win1252Rune(c))
	}
	return b.String()
}

func legacyCodepageLabel(lid int) string {
	switch lid {
	case 0x0419, 0x0422, 0x0402, 0x0423:
		return "windows-1251"
	case 0x0408:
		return "windows-1253"
	case 0x041F:
		return "windows-1254"
	case 0x040D:
		return "windows-1255"
	case 0x0401:
		return "windows-1256"
	case 0x041E:
		return "windows-874"
	case 0x0405, 0x040E, 0x0415, 0x0418, 0x041A, 0x041B, 0x0414, 0x0424, 0x041C:
		return "windows-1250"
	case 0x0804, 0x1004:
		return "gbk"
	case 0x0404, 0x0C04, 0x1404:
		return "big5"
	case 0x0411:
		return "shift_jis"
	case 0x0412:
		return "euc-kr"
	}
	return "windows-1252"
}

// win1252Rune 把 8 位压缩片段字节映射为 Unicode（Windows-1252）。
func win1252Rune(b byte) rune {
	if b < 0x80 {
		return rune(b)
	}
	if b >= 0xA0 {
		return rune(b)
	}
	table := [32]rune{
		0x20AC, 0x0081, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
		0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x008D, 0x017D, 0x008F,
		0x0090, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
		0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x009D, 0x017E, 0x0178,
	}
	return table[b-0x80]
}
