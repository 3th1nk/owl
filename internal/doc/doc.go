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

// Block 为解析后的段落：Text 为正文，Level 为标题层级（0 正文，1–9 标题）。
type Block struct {
	Text  string
	Level int
}

// Parse 解析 WordDocument 与表流（0Table/1Table），返回带标题层级的段落。
func Parse(wordDoc, table []byte) ([]Block, error) {
	if len(wordDoc) < 0x1AA {
		return nil, errors.New("doc: WordDocument 流过短")
	}
	if wIdent := binary.LittleEndian.Uint16(wordDoc); wIdent != 0xA5EC && wIdent != 0xA5DC {
		return nil, fmt.Errorf("doc: 非法 FIB 标识 0x%04X", wIdent)
	}
	if flags := binary.LittleEndian.Uint16(wordDoc[0x0A:]); flags&0x0100 != 0 {
		return nil, errors.New("doc: 加密文档暂不支持")
	}
	ccpText := int(binary.LittleEndian.Uint32(wordDoc[0x4C:]))
	fcClx := int(binary.LittleEndian.Uint32(wordDoc[0x1A2:]))
	lcbClx := int(binary.LittleEndian.Uint32(wordDoc[0x1A6:]))
	if lcbClx <= 0 || fcClx < 0 || fcClx+lcbClx > len(table) {
		return nil, fmt.Errorf("doc: 片段表越界 (fc=%d lcb=%d table=%d)", fcClx, lcbClx, len(table))
	}
	raw, pieces, err := pieceTableText(wordDoc, table[fcClx:fcClx+lcbClx], ccpText)
	if err != nil {
		return nil, err
	}
	styleLevels := resolveStyleLevels(parseStyleDefs(wordDoc, table))
	runs := parsePapxRuns(wordDoc, table)
	return paragraphs(raw, pieces, runs, styleLevels), nil
}

// ParseSimple 解析 Word 6/95 文档（无 0Table/1Table 流）：正文直接位于
// WordDocument 流的 fcMin..fcMac（单字节字符），按 lid 选代码页解码。
func ParseSimple(wordDoc []byte) ([]Block, error) {
	if len(wordDoc) < 0x20 {
		return nil, errors.New("doc: WordDocument 流过短")
	}
	fcMin := int(binary.LittleEndian.Uint32(wordDoc[0x18:]))
	fcMac := int(binary.LittleEndian.Uint32(wordDoc[0x1C:]))
	if fcMin < 0 || fcMac < fcMin || fcMac > len(wordDoc) {
		return nil, fmt.Errorf("doc: Word 6 正文区间非法 (fcMin=%d fcMac=%d)", fcMin, fcMac)
	}
	lid := int(binary.LittleEndian.Uint16(wordDoc[6:]))
	return paragraphs(decodeLegacyBytes(wordDoc[fcMin:fcMac], lid), nil, nil, nil), nil
}

// piece 为主文档片段：CP 区间与 WordDocument 中的 FC 起点。
type piece struct {
	cpStart, cpEnd int
	fc             int
	compressed     bool
}

// pieceTableText 解析 CLX 并拼接主文档 CP 范围内文本，同时返回片段映射。
func pieceTableText(wordDoc, clx []byte, ccpText int) (string, []piece, error) {
	pos := 0
	for pos < len(clx) {
		switch clx[pos] {
		case 0x01: // Prc：跳过
			if pos+3 > len(clx) {
				return "", nil, errors.New("doc: CLX 截断")
			}
			cb := int(binary.LittleEndian.Uint16(clx[pos+1:]))
			pos += 3 + cb
		case 0x02: // Pcdt
			if pos+5 > len(clx) {
				return "", nil, errors.New("doc: Pcdt 截断")
			}
			lcb := int(binary.LittleEndian.Uint32(clx[pos+1:]))
			if lcb < 4 || pos+5+lcb > len(clx) {
				return "", nil, errors.New("doc: PlcPcd 越界")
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
				if cpStart >= ccpText {
					break
				}
				if count > ccpText-cpStart {
					count = ccpText - cpStart
				}
				if compressed {
					if fc < 0 || fc+count > len(wordDoc) {
						return "", nil, errors.New("doc: 文本片段越界")
					}
					for _, c := range wordDoc[fc : fc+count] {
						b.WriteRune(win1252Rune(c))
					}
				} else {
					if fc < 0 || fc+count*2 > len(wordDoc) {
						return "", nil, errors.New("doc: 文本片段越界")
					}
					u := make([]uint16, count)
					for j := 0; j < count; j++ {
						u[j] = binary.LittleEndian.Uint16(wordDoc[fc+j*2:])
					}
					b.WriteString(string(utf16.Decode(u)))
				}
				pieces = append(pieces, piece{cpStart: cpStart, cpEnd: cpStart + count, fc: fc, compressed: compressed})
				used += count
				if used >= ccpText {
					break
				}
			}
			return b.String(), pieces, nil
		default:
			return "", nil, fmt.Errorf("doc: 未知 CLX 项 0x%02X", clx[pos])
		}
	}
	return "", nil, errors.New("doc: CLX 无片段表")
}

// paragraphs 把 Word 正文文本流转换为段落：处理域代码（跳过指令仅保留
// 结果）、段落/行/分页/单元格标记与特殊连字符，并按段落起始 CP 的
// PAPX 样式查标题层级。
func paragraphs(raw string, pieces []piece, runs []papxRun, styleLevels map[int]int) []Block {
	var (
		out       []Block
		cur       strings.Builder
		fieldSt   []bool // true 表示处于域指令区（不产出文本）
		cp        int    // 当前 CP（UTF-16 码元计数）
		paraStart = 0    // 当前段落起始 CP
	)
	skip := func() bool {
		return len(fieldSt) > 0 && fieldSt[len(fieldSt)-1]
	}
	levelAt := func(cpStart int) int {
		if len(pieces) == 0 || len(runs) == 0 || len(styleLevels) == 0 {
			return 0
		}
		fc, ok := cpToFC(pieces, cpStart)
		if !ok {
			return 0
		}
		istd, ok := lookupPapx(runs, fc)
		if !ok {
			return 0
		}
		lv := styleLevels[istd]
		if lv < 1 || lv > 9 {
			return 0
		}
		return lv
	}
	flush := func() {
		s := strings.TrimSpace(cur.String())
		cur.Reset()
		if s != "" {
			out = append(out, Block{Text: s, Level: levelAt(paraStart)})
		}
	}
	for _, r := range raw {
		step := 1
		if r > 0xFFFF {
			step = 2 // 增补平面字在 Word CP 空间占两个 UTF-16 码元
		}
		switch r {
		case 0x13: // 域开始
			fieldSt = append(fieldSt, true)
		case 0x14: // 域分隔符 → 进入域结果
			if len(fieldSt) > 0 {
				fieldSt[len(fieldSt)-1] = false
			}
		case 0x15: // 域结束
			if len(fieldSt) > 0 {
				fieldSt = fieldSt[:len(fieldSt)-1]
			}
		case 0x0D, 0x0C: // 段落 / 分页
			flush()
			cp += step
			paraStart = cp
			continue
		case 0x0B: // 软换行
			if !skip() {
				cur.WriteByte('\n')
			}
		case 0x09: // 制表
			if !skip() {
				cur.WriteByte('\t')
			}
		case 0x07: // 单元格 / 行结束：投影为制表分隔
			if !skip() {
				cur.WriteByte('\t')
			}
		case 0x1E: // 不间断连字符
			if !skip() {
				cur.WriteByte('-')
			}
		case 0x1F, 0x02, 0x05, 0x08, 0x01: // 可选连字符/脚注引用/批注/图形
			// 丢弃
		default:
			if !skip() && (r >= 0x20 || r == '\t' || r == '\n') {
				cur.WriteRune(r)
			}
		}
		cp += step
	}
	flush()
	return out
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
	name string
	sti  int // 内置样式索引（1–9 为 Heading 1–9）
	base int // 基准样式 istd（0xFFF 表示无）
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
		d := styleDef{
			sti:  info1 & 0x0FFF,
			base: (info2 >> 4) & 0x0FFF,
		}
		if cbBase+2 <= len(std) {
			cch := int(binary.LittleEndian.Uint16(std[cbBase:]))
			if cch > 0 && cbBase+2+cch*2 <= len(std) {
				u := make([]uint16, cch)
				for j := range u {
					u[j] = binary.LittleEndian.Uint16(std[cbBase+2+j*2:])
				}
				d.name = string(utf16.Decode(u))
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

func headingLevelFromName(name string) int {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "title" {
		return 1
	}
	if strings.HasPrefix(s, "heading") {
		rest := strings.TrimLeft(strings.TrimSpace(strings.TrimPrefix(s, "heading")), "_ -")
		if rest == "" {
			return 1
		}
		if n, err := strconv.Atoi(rest); err == nil && n >= 1 && n <= 9 {
			return n
		}
	}
	return 0
}

// papxRun 为 PAPX FKP 中的一段字符区间与样式索引。
type papxRun struct {
	fcStart, fcEnd int
	istd           int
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
			if size >= 2 && start+2 <= pageOff+512 {
				istd = int(binary.LittleEndian.Uint16(wordDoc[start:]))
			} else if size == 1 && start < pageOff+512 {
				istd = int(wordDoc[start])
			}
			runs = append(runs, papxRun{fcStart: fcStart, fcEnd: fcEnd, istd: istd})
		}
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].fcStart < runs[j].fcStart })
	return runs
}

func lookupPapx(runs []papxRun, fc int) (int, bool) {
	i := sort.Search(len(runs), func(i int) bool { return runs[i].fcEnd > fc })
	if i < len(runs) && runs[i].fcStart <= fc && fc < runs[i].fcEnd {
		return runs[i].istd, true
	}
	return 0, false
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
