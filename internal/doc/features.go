package doc

import (
	"encoding/binary"
	"sort"
	"strings"
)

// walkSprms 顺序遍历 Word 二进制 grpprl 中的 sprm（[MS-DOC] 2.2.4.1）：
// 操作码 2 字节 + 操作数长度由 spra（高 3 位）决定；spra=6 为变长
// （首字节加一；sprmTDefTable 0xD608 取前 2 字节长度加一）。
func walkSprms(grpprl []byte, fn func(op uint16, operand []byte)) {
	for i := 0; i+2 <= len(grpprl); {
		op := binary.LittleEndian.Uint16(grpprl[i:])
		i += 2
		var n int
		switch op >> 13 {
		case 0, 1:
			n = 1
		case 2, 4, 5:
			n = 2
		case 3:
			n = 4
		case 7:
			n = 3
		default: // spra == 6：变长
			if op == 0xD608 {
				if i+2 > len(grpprl) {
					return
				}
				n = int(binary.LittleEndian.Uint16(grpprl[i:])) + 1
			} else {
				if i >= len(grpprl) {
					return
				}
				n = int(grpprl[i]) + 1
			}
		}
		if n <= 0 || i+n > len(grpprl) {
			return
		}
		fn(op, grpprl[i:i+n])
		i += n
	}
}

// tableCellFmt 为 TDefTable 单元格的横/纵向合并标志。
type tableCellFmt struct {
	horizontalFirst    bool
	horizontalContinue bool
	verticalFirst      bool
	verticalContinue   bool
}

// rowTableFormat 为 PAPX 中表格行属性（sprmTDefTable 与表头标志）。
type rowTableFormat struct {
	boundaries []int
	cells      []tableCellFmt
	header     bool
}

// parseTDefTable 解析 sprmTDefTable 操作数：前 2 字节长度前缀之后为
// 列数、列边界数组（i16）与每格 20 字节的属性（首 u16 为合并标志）。
func parseTDefTable(operand []byte) *rowTableFormat {
	if len(operand) < 3 {
		return nil
	}
	cols := int(operand[2])
	if cols > 63 {
		return nil
	}
	need := 3 + (cols+1)*2
	if len(operand) < need {
		return nil
	}
	f := &rowTableFormat{}
	for i := 0; i <= cols; i++ {
		v := int(int16(binary.LittleEndian.Uint16(operand[3+i*2:])))
		f.boundaries = append(f.boundaries, v)
	}
	for i := 0; i < cols; i++ {
		off := need + i*20
		flags := 0
		if off+2 <= len(operand) {
			flags = int(binary.LittleEndian.Uint16(operand[off:]))
		}
		h := flags & 3
		v := (flags >> 5) & 3
		f.cells = append(f.cells, tableCellFmt{
			horizontalFirst:    h >= 2,
			horizontalContinue: h == 1,
			verticalFirst:      v == 3,
			verticalContinue:   v == 1,
		})
	}
	return f
}

// applyPapxSprms 把 PAPX grpprl（istd 之后的字节）中的段落属性写入 run。
func applyPapxSprms(grpprl []byte, run *papxRun) {
	walkSprms(grpprl, func(op uint16, operand []byte) {
		switch op {
		case 0x2416: // sprmPFInTable
			if len(operand) > 0 {
				run.inTable = operand[0] != 0
			}
		case 0x2417: // sprmPFTtp（行结束标记）
			if len(operand) > 0 {
				run.rowMark = operand[0] != 0
			}
		case 0x2640: // sprmPOutLvl（0 基大纲级别，9 表示正文）
			if len(operand) > 0 {
				run.outlineSet = true
				if operand[0] < 9 {
					run.outline = int(operand[0])
				} else {
					run.outline = -1
				}
			}
		case 0x260A: // sprmPIlvl
			if len(operand) > 0 {
				run.ilvlSet = true
				run.ilvl = int(operand[0])
			}
		case 0x460B: // sprmPIlfo
			if len(operand) >= 2 {
				run.ilfoSet = true
				run.ilfo = int(binary.LittleEndian.Uint16(operand))
			}
		case 0x6649: // sprmTTableDepth
			if len(operand) >= 4 {
				run.tableDepth = int(binary.LittleEndian.Uint32(operand))
			}
		case 0x664A: // sprmTTableDepthDelta
			if len(operand) >= 4 {
				run.tableDepth += int(int32(binary.LittleEndian.Uint32(operand)))
				if run.tableDepth < 0 {
					run.tableDepth = 0
				}
			}
		case 0x244B: // sprmPFInnerTableCell
			if len(operand) > 0 {
				run.innerCell = operand[0] != 0
			}
		case 0x244C: // sprmPFInnerTtp
			if len(operand) > 0 {
				run.innerRow = operand[0] != 0
			}
		case 0xD608: // sprmTDefTable
			if f := parseTDefTable(operand); f != nil {
				f.header = run.tableHeader
				run.tfmt = f
			}
		case 0x3404: // sprmTTableHeader
			if len(operand) > 0 {
				run.tableHeader = operand[0] != 0
				if run.tfmt != nil {
					run.tfmt.header = run.tableHeader
				}
			}
		case 0xD62B: // sprmTCellMerge（指定单元格纵向合并标志）
			if len(operand) >= 3 && run.tfmt != nil {
				idx := int(operand[1])
				flag := operand[2]
				if idx < len(run.tfmt.cells) {
					run.tfmt.cells[idx].verticalContinue = flag == 1
					run.tfmt.cells[idx].verticalFirst = flag == 3
				}
			}
		}
	})
}

// fibPair 读取 FIB FibRgFcLcb97 第 idx 对（fc, lcb）；FibRgFcLcb97 从
// 0x9A 开始（FibBase 32 + csw/rgw 30 + cslw/rglw 90 + cbRgFcLcb 2）。
func fibPair(wordDoc []byte, idx int) (int, int) {
	off := 0x9A + idx*8
	if off < 0 || off+8 > len(wordDoc) {
		return 0, 0
	}
	return int(binary.LittleEndian.Uint32(wordDoc[off:])), int(binary.LittleEndian.Uint32(wordDoc[off+4:]))
}

// para 为扫描出的段落及其段落属性。
type para struct {
	text       string
	cpStart    int
	level      int
	bold       bool
	italic     bool
	list       *ListInfo
	links      []string
	images     []Image
	inTable    bool
	tableDepth int
	rowMark    bool
	cellMark   bool
	tfmt       *rowTableFormat
}

// charProps 为 CHPX 解析出的字符属性（对齐 DocVortex apply_character_sprms
// 的可见集子集）。
type charProps struct {
	bold      bool
	italic    bool
	hidden    bool
	deleted   bool
	picOffset int  // sprmCPicLocation：Data 流中的 PICF 偏移
	hasPic    bool // 是否设置了 sprmCPicLocation
}

// charRun 为 CHPX FKP 中的一段 FC 区间与字符属性。
type charRun struct {
	fcStart, fcEnd int
	props          charProps
}

// chpxToggle 解析 Word ToggleOperand（0 关、1 开、0x80 随基值、0x81 反转）；
// 未继承字符样式时基值为 false。
func chpxToggle(v byte) bool {
	switch v {
	case 1, 0x81:
		return true
	}
	return false
}

func parseCharProps(grpprl []byte) charProps {
	var p charProps
	walkSprms(grpprl, func(op uint16, operand []byte) {
		if len(operand) == 0 {
			return
		}
		switch op {
		case 0x0835: // sprmCFBold
			p.bold = chpxToggle(operand[0])
		case 0x0836: // sprmCFItalic
			p.italic = chpxToggle(operand[0])
		case 0x0800: // sprmCFRMarkDel（修订删除）
			p.deleted = chpxToggle(operand[0])
		case 0x083C: // sprmCFVanish（隐藏文本）
			p.hidden = chpxToggle(operand[0])
		case 0x6A03: // sprmCPicLocation（内联图片在 Data 流中的偏移）
			if len(operand) >= 4 {
				p.picOffset = int(binary.LittleEndian.Uint32(operand))
				p.hasPic = true
			}
		}
	})
	return p
}

// parseChpxRuns 解析 PlcfBteChpx（FIB 第 12 对）指向的 CHPX FKP 页面：
// 页尾 count，前 (count+1) 个 u32 FC 边界，随后 count 个 u8 偏移
// （*2 指向 [长度字节][grpprl]）。
func parseChpxRuns(wordDoc, table []byte) []charRun {
	fc, lcb := fibPair(wordDoc, 12)
	if lcb < 12 || fc < 0 || fc+lcb > len(table) {
		return nil
	}
	n := (lcb - 4) / 8
	if n <= 0 || 4*(n+1)+4*n > lcb {
		return nil
	}
	var runs []charRun
	for i := 0; i < n; i++ {
		pn := int(binary.LittleEndian.Uint32(table[fc+4*(n+1)+i*4:])) & 0x3FFFFF
		pageOff := pn * 512
		if pageOff < 0 || pageOff+512 > len(wordDoc) {
			continue
		}
		count := int(wordDoc[pageOff+511])
		if count <= 0 || (count+1)*4+count > 511 {
			continue
		}
		offBase := pageOff + (count+1)*4
		for x := 0; x < count; x++ {
			fcStart := int(binary.LittleEndian.Uint32(wordDoc[pageOff+x*4:]))
			fcEnd := int(binary.LittleEndian.Uint32(wordDoc[pageOff+(x+1)*4:]))
			if fcStart >= fcEnd {
				continue
			}
			var grpprl []byte
			if bo := int(wordDoc[offBase+x]); bo != 0 {
				p := pageOff + bo*2
				if p < pageOff+511 {
					ln := int(wordDoc[p])
					if p+1+ln <= pageOff+511 {
						grpprl = wordDoc[p+1 : p+1+ln]
					}
				}
			}
			runs = append(runs, charRun{fcStart: fcStart, fcEnd: fcEnd, props: parseCharProps(grpprl)})
		}
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].fcStart < runs[j].fcStart })
	return runs
}

func lookupCharRun(runs []charRun, fc int) (charProps, bool) {
	i := sort.Search(len(runs), func(i int) bool { return runs[i].fcEnd > fc })
	if i < len(runs) && runs[i].fcStart <= fc && fc < runs[i].fcEnd {
		return runs[i].props, true
	}
	return charProps{}, false
}

// docField 为解析中的 Word 域：inResult 之前为指令区，HYPERLINK 域在
// 分隔符处解析出目标并绑定到域结果所在段落。
type docField struct {
	instr    strings.Builder
	inResult bool
	link     string
}

// scanParas 解析指定 CP 范围内的段落：处理域代码（跳过指令仅保留
// 结果，HYPERLINK 域抽取链接目标）、段落/行/分页/单元格标记与特殊
// 字符，并按 PAPX 与样式链解析标题、列表与表格属性。main 为 false 时
// 跳过全部属性查询（脚注/页眉页脚 story 仅取文本）。
func scanParas(raw string, pieces []piece, runs []papxRun, charRuns []charRun, styleLevels map[int]int, styleProps map[int]papxRun, startCP, endCP int, lists *listTables, main bool, data []byte) []para {
	var (
		out         []para
		cur         strings.Builder
		curLinks    []string
		curImages   []Image
		fields      []*docField
		visibleSeen bool
		allBold     bool
		allItalic   bool
		cp          int
		paraStart   = startCP
	)
	instrActive := func() bool {
		return len(fields) > 0 && !fields[len(fields)-1].inResult
	}
	skip := func() bool {
		return instrActive()
	}
	propAt := func(cpStart int) (papxRun, bool) {
		if !main || len(pieces) == 0 || len(runs) == 0 {
			return papxRun{}, false
		}
		fc, ok := cpToFC(pieces, cpStart)
		if !ok {
			return papxRun{}, false
		}
		return lookupPapx(runs, fc)
	}
	charAt := func(cpPos int) charProps {
		if !main || len(pieces) == 0 || len(charRuns) == 0 {
			return charProps{}
		}
		fc, ok := cpToFC(pieces, cpPos)
		if !ok {
			return charProps{}
		}
		props, _ := lookupCharRun(charRuns, fc)
		return props
	}
	finish := func(term rune) {
		text := strings.TrimSpace(cur.String())
		cur.Reset()
		p := para{text: text, cpStart: paraStart}
		if len(curImages) > 0 {
			p.images = append([]Image(nil), curImages...)
			curImages = nil
		}
		if visibleSeen && allBold {
			p.bold = true
		}
		if visibleSeen && allItalic {
			p.italic = true
		}
		visibleSeen, allBold, allItalic = false, false, false
		prop, hasProp := propAt(paraStart)
		istd := 0
		if hasProp {
			istd = prop.istd
		}
		// 样式链属性为基底，段落 PAPX 显式属性覆盖（大纲/列表）。
		merged := papxRun{outline: -1}
		if main {
			if base, ok := styleProps[istd]; ok {
				merged.outline = base.outline
				merged.ilfo = base.ilfo
				merged.ilvl = base.ilvl
				merged.tableDepth = base.tableDepth
			}
			if hasProp {
				if prop.outlineSet {
					merged.outline = prop.outline
				}
				if prop.ilfoSet {
					merged.ilfo = prop.ilfo
				}
				if prop.ilvlSet {
					merged.ilvl = prop.ilvl
				}
				merged.inTable = prop.inTable
				merged.rowMark = prop.rowMark
				merged.innerCell = prop.innerCell
				merged.innerRow = prop.innerRow
				merged.tableDepth = prop.tableDepth
				merged.tfmt = prop.tfmt
			}
			if lv := styleLevels[istd]; lv >= 1 && lv <= 9 {
				p.level = lv
			} else if merged.outline >= 0 && merged.outline < 9 {
				p.level = merged.outline + 1
			}
			p.inTable = merged.inTable || merged.innerCell
			p.rowMark = merged.rowMark || merged.innerRow
			p.tfmt = merged.tfmt
			p.tableDepth = merged.tableDepth
		}
		// 顶层单元格以 0x07 终止；嵌套表（inner cell）的单元格段落以
		// sprmPFInnerTableCell 标记，段落正文本身即格内容（对齐 DocVortex）。
		if term == 0x07 || (main && merged.innerCell) {
			p.cellMark = true
			p.inTable = true
		}
		if p.inTable && p.tableDepth < 1 {
			p.tableDepth = 1
		}
		if len(curLinks) > 0 {
			p.links = append([]string(nil), curLinks...)
			curLinks = nil
		}
		if !main {
			if text != "" {
				out = append(out, p)
			}
			return
		}
		if merged.ilfo != 0 && lists != nil && (text != "" || p.inTable) {
			p.list = lists.info(merged.ilfo, merged.ilvl)
		}
		if text != "" || p.inTable || len(p.images) > 0 {
			out = append(out, p)
		}
	}
	for _, r := range raw {
		step := 1
		if r > 0xFFFF {
			step = 2 // 增补平面字在 Word CP 空间占两个 UTF-16 码元
		}
		nextCP := cp + step
		if cp < startCP {
			cp = nextCP
			paraStart = cp
			continue
		}
		if cp >= endCP {
			break
		}
		switch r {
		case 0x13: // 域开始
			fields = append(fields, &docField{})
		case 0x14: // 域分隔符 → 进入域结果并解析域指令
			if n := len(fields); n > 0 {
				f := fields[n-1]
				f.inResult = true
				f.link = fieldHyperlinkTarget(f.instr.String())
			}
		case 0x15: // 域结束：HYPERLINK 目标绑定到当前段落
			if n := len(fields); n > 0 {
				f := fields[n-1]
				fields = fields[:n-1]
				if f.link != "" {
					link := f.link
					dup := false
					for _, e := range curLinks {
						if e == link {
							dup = true
							break
						}
					}
					if !dup {
						curLinks = append(curLinks, link)
					}
				}
			}
		case 0x0D, 0x0C, 0x07: // 段落 / 分页 / 单元格与行标记：结束段落
			finish(r)
			cp = nextCP
			paraStart = cp
			continue
		case 0x0B: // 软换行
			if instrActive() {
				fields[len(fields)-1].instr.WriteByte(' ')
			} else if !skip() {
				if cp0 := charAt(cp); !cp0.hidden && !cp0.deleted {
					cur.WriteByte('\n')
				}
			}
		case 0x09: // 制表
			if instrActive() {
				fields[len(fields)-1].instr.WriteByte(' ')
			} else if !skip() {
				if cp0 := charAt(cp); !cp0.hidden && !cp0.deleted {
					cur.WriteByte('\t')
				}
			}
		case 0x1E: // 不间断连字符
			if !skip() {
				if cp0 := charAt(cp); !cp0.hidden && !cp0.deleted {
					cur.WriteByte('-')
				}
			}
		case 0x01: // 图形/内联图片占位：按 CHPX 的 sprmCPicLocation 解码
			if !skip() && main && data != nil {
				cp0 := charAt(cp)
				if cp0.hasPic && !cp0.hidden && !cp0.deleted {
					if img, ok := inlinePicture(data, cp0.picOffset); ok {
						curImages = append(curImages, img)
					}
				}
			}
		case 0x1F, 0x02, 0x05, 0x08: // 可选连字符/脚注引用/批注
			// 丢弃
		default:
			if instrActive() {
				if r >= 0x20 {
					fields[len(fields)-1].instr.WriteRune(r)
				}
			} else if !skip() && (r >= 0x20 || r == '\t' || r == '\n') {
				cp0 := charAt(cp)
				if !cp0.hidden && !cp0.deleted {
					cur.WriteRune(r)
					if r != ' ' && r != '\t' && r != '\n' {
						if !visibleSeen {
							visibleSeen = true
							allBold = cp0.bold
							allItalic = cp0.italic
						} else {
							if !cp0.bold {
								allBold = false
							}
							if !cp0.italic {
								allItalic = false
							}
						}
					}
				}
			}
		}
		cp = nextCP
	}
	if cur.Len() > 0 {
		finish(0)
	}
	return out
}

// fieldHyperlinkTarget 从 HYPERLINK 域指令解析链接目标（URL 与可选
// \l 书签），对齐 DocVortex fields.hyperlink_target 的宽松分词。
func fieldHyperlinkTarget(instruction string) string {
	tokens := tokenizeFieldInstruction(instruction)
	if len(tokens) == 0 || !strings.EqualFold(unquoteFieldToken(tokens[0]), "hyperlink") {
		return ""
	}
	var url, anchor string
	for i := 1; i < len(tokens); i++ {
		tok := tokens[i]
		if strings.HasPrefix(tok, "\\") {
			sw := strings.ToLower(tok[1:])
			if (sw == "l" || sw == "o" || sw == "t") && i+1 < len(tokens) && !strings.HasPrefix(tokens[i+1], "\\") {
				i++
				if sw == "l" {
					anchor = strings.TrimSpace(unquoteFieldToken(tokens[i]))
				}
			}
		} else if url == "" {
			url = strings.TrimSpace(unquoteFieldToken(tok))
		}
	}
	switch {
	case url != "" && anchor != "":
		return url + "#" + anchor
	case url != "":
		return url
	case anchor != "":
		return "#" + anchor
	}
	return ""
}

// tokenizeFieldInstruction 按引号串 / 反斜线开关 / 空白分词。
func tokenizeFieldInstruction(s string) []string {
	var out []string
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\r' || s[i] == '\n') {
			i++
		}
		if i >= len(s) {
			break
		}
		if s[i] == '"' {
			start := i
			i++
			for i < len(s) {
				if s[i] == '\\' && i+1 < len(s) {
					i += 2
					continue
				}
				if s[i] == '"' {
					i++
					break
				}
				i++
			}
			out = append(out, s[start:i])
			continue
		}
		if s[i] == '\\' {
			start := i
			i++
			for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\r' && s[i] != '\n' {
				i++
			}
			out = append(out, s[start:i])
			continue
		}
		start := i
		for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\r' && s[i] != '\n' {
			i++
		}
		out = append(out, s[start:i])
	}
	return out
}

// unquoteFieldToken 去掉引号并解码 \" 与 \\ 转义。
func unquoteFieldToken(tok string) string {
	if len(tok) >= 2 && tok[0] == '"' && tok[len(tok)-1] == '"' {
		tok = tok[1 : len(tok)-1]
	}
	return strings.ReplaceAll(strings.ReplaceAll(tok, `\"`, `"`), `\\`, `\`)
}

// rawCellContent 为单元格内容：段落列表与格内嵌套表格（更深 tableDepth）。
type rawCellContent struct {
	paras  []para
	nested []Table
}

// rawTableRow 为应用全表统一列边界之前的一行单元格。
type rawTableRow struct {
	cells  []rawCellContent
	format *rowTableFormat
}

// buildMainBlocks 把主文档段落组装为块：表格段落按 tableDepth 递归收敛
// 为表格（更深深度为格内嵌套表），其余为段落；图片（段落内联与按 CP
// 锚定的浮动）挂到对应块上，表格内图片挂到表格块。
func buildMainBlocks(paras []para, floating []positionedImage) []Block {
	var blocks []Block
	var parasCP []int // 与 blocks 平行：非表格块起始 CP（表格块 -1）
	for i := 0; i < len(paras); {
		p := paras[i]
		if p.inTable && p.tableDepth > 0 {
			var tableImgs []Image
			tbl, next := parseDocTable(paras, i, 1, &tableImgs)
			if tbl != nil {
				blocks = append(blocks, Block{Table: tbl, Images: tableImgs})
				parasCP = append(parasCP, -1)
			}
			if next <= i {
				next = i + 1
			}
			i = next
			continue
		}
		if p.text == "" && len(p.images) == 0 {
			i++
			continue
		}
		blocks = append(blocks, Block{
			Text: p.text, Level: p.level, Bold: p.bold, Italic: p.italic,
			List: p.list, Links: p.links, Images: append([]Image(nil), p.images...),
		})
		parasCP = append(parasCP, p.cpStart)
		i++
	}
	// 浮动图片按锚点 CP 挂到最近的前序正文块；无前序取首个正文块；
	// 无正文块时追加纯图片块。
	for _, fi := range floating {
		target := -1
		for i, cp := range parasCP {
			if cp >= 0 && cp <= fi.cp && (target < 0 || parasCP[target] < cp) {
				target = i
			}
		}
		if target < 0 {
			for i, cp := range parasCP {
				if cp >= 0 {
					target = i
					break
				}
			}
		}
		if target < 0 {
			blocks = append(blocks, Block{Images: []Image{fi.img}})
			parasCP = append(parasCP, -1)
			continue
		}
		blocks[target].Images = append(blocks[target].Images, fi.img)
	}
	return blocks
}

// parseDocTable 从 paras[start:] 按指定 tableDepth 递归组装表格：更深深度
// 的表格段落成为当前格的嵌套表（对齐 DocVortex _parse_table）。返回
// 表格与下一个未消费段落下标；表格图片收集到 images。
func parseDocTable(paras []para, start, depth int, images *[]Image) (*Table, int) {
	if depth > 16 {
		return nil, start
	}
	var rows []rawTableRow
	var rowCells []rawCellContent
	var cur rawCellContent
	appendPara := func(p para) {
		if len(p.images) > 0 {
			*images = append(*images, p.images...)
		}
		if p.text != "" {
			cur.paras = append(cur.paras, p)
		}
	}
	curHasContent := func() bool {
		return len(cur.paras) > 0 || len(cur.nested) > 0
	}
	i := start
	for i < len(paras) {
		p := paras[i]
		d := p.tableDepth
		if d < 1 && p.inTable {
			d = 1
		}
		if !p.inTable || d < depth {
			break
		}
		if d > depth {
			nested, next := parseDocTable(paras, i, d, images)
			if nested != nil {
				cur.nested = append(cur.nested, *nested)
			}
			if next <= i {
				next = i + 1
			}
			i = next
			continue
		}
		switch {
		case p.rowMark:
			appendPara(p)
			if curHasContent() {
				rowCells = append(rowCells, cur)
				cur = rawCellContent{}
			}
			if len(rowCells) > 0 {
				rows = append(rows, rawTableRow{cells: rowCells, format: p.tfmt})
				rowCells = nil
			}
		case p.cellMark:
			appendPara(p)
			rowCells = append(rowCells, cur)
			cur = rawCellContent{}
		default:
			appendPara(p)
		}
		i++
	}
	if curHasContent() {
		rowCells = append(rowCells, cur)
	}
	if len(rowCells) > 0 {
		rows = append(rows, rawTableRow{cells: rowCells})
	}
	if len(rows) == 0 {
		return nil, i
	}
	return buildTable(rows), i
}

// joinCellParas 把单元格内多段落文本以换行连接。
func joinCellParas(ps []para) string {
	var parts []string
	for _, p := range ps {
		if p.text != "" {
			parts = append(parts, p.text)
		}
	}
	return strings.Join(parts, "\n")
}

// buildTable 把原始表格行按 TDefTable 的列边界统一为逻辑网格：横/纵向
// 合并转为跨度，被跨度覆盖的位置保留零值占位（格下标即列下标，与
// ODF/RTF/DOCX 的网格口径一致）。
func buildTable(rows []rawTableRow) *Table {
	type rowView struct {
		boundaries []int
		fmts       []tableCellFmt
		header     bool
	}
	views := make([]rowView, len(rows))
	edgeSet := map[int]bool{}
	for i, row := range rows {
		n := len(row.cells)
		v := rowView{header: row.format != nil && row.format.header}
		v.boundaries = make([]int, n+1)
		v.fmts = make([]tableCellFmt, n)
		if row.format != nil && len(row.format.boundaries) >= n+1 {
			copy(v.boundaries, row.format.boundaries[:n+1])
			copy(v.fmts, row.format.cells)
		} else {
			for j := range v.boundaries {
				v.boundaries[j] = j
			}
		}
		for _, b := range v.boundaries {
			edgeSet[b] = true
		}
		views[i] = v
	}
	edges := make([]int, 0, len(edgeSet))
	for b := range edgeSet {
		edges = append(edges, b)
	}
	sort.Ints(edges)
	edgeIdx := make(map[int]int, len(edges))
	for i, b := range edges {
		edgeIdx[b] = i
	}
	cols := len(edges) - 1
	if cols < 1 {
		cols = 1
	}
	// 行内边界缺失的退化表：按最大单元格数定宽。
	for _, row := range rows {
		if len(row.cells) > cols {
			cols = len(row.cells)
		}
	}
	grid := make([][]Cell, len(rows))
	for i := range grid {
		grid[i] = make([]Cell, cols)
	}
	type pos struct{ row, col int }
	origin := map[[2]int]pos{}
	hasContent := false
	for i, row := range rows {
		v := views[i]
		prevCol := -1
		for c, content := range row.cells {
			left := edgeIdx[v.boundaries[c]]
			right := edgeIdx[v.boundaries[c+1]]
			if right <= left {
				right = left + 1
			}
			colSpan := right - left
			fmt := tableCellFmt{}
			if c < len(v.fmts) {
				fmt = v.fmts[c]
			}
			text := joinCellParas(content.paras)
			if fmt.horizontalContinue && prevCol >= 0 && prevCol < cols {
				g := &grid[i][prevCol]
				if g.ColSpan < 1 {
					g.ColSpan = 1
				}
				g.ColSpan += colSpan
				if text != "" {
					if g.Text != "" {
						g.Text += "\n"
					}
					g.Text += text
				}
				g.Nested = append(g.Nested, content.nested...)
				hasContent = true
				continue
			}
			if fmt.verticalContinue {
				key := [2]int{left, right}
				if p, ok := origin[key]; ok {
					g := &grid[p.row][p.col]
					if g.RowSpan < 1 {
						g.RowSpan = 1
					}
					g.RowSpan++
					if text != "" {
						if g.Text != "" {
							g.Text += "\n"
						}
						g.Text += text
					}
					g.Nested = append(g.Nested, content.nested...)
					continue
				}
			}
			if left >= cols {
				continue
			}
			cell := Cell{Text: text, Header: v.header, Nested: append([]Table(nil), content.nested...)}
			if colSpan > 1 {
				cell.ColSpan = colSpan
			}
			grid[i][left] = cell
			if text != "" || colSpan > 1 || len(content.nested) > 0 {
				hasContent = true
			}
			if fmt.verticalFirst {
				origin[[2]int{left, right}] = pos{row: i, col: left}
			}
			prevCol = left
		}
	}
	if !hasContent {
		return nil
	}
	return &Table{Rows: grid}
}

// headerStoryRanges 读取 PlcfHdd（FIB 第 11 对）的 CP 数组并切分为
// 各 header/footer story 的相对区间（保持索引对齐，空区间保留）。
func headerStoryRanges(wordDoc, table []byte) [][2]int {
	fc, lcb := fibPair(wordDoc, 11)
	if lcb < 8 || lcb%4 != 0 || fc < 0 || fc+lcb > len(table) {
		return nil
	}
	n := lcb / 4
	cps := make([]int, n)
	for i := range cps {
		cps[i] = int(binary.LittleEndian.Uint32(table[fc+i*4:]))
	}
	var out [][2]int
	for i := 0; i+1 < n; i++ {
		if cps[i] <= cps[i+1] {
			out = append(out, [2]int{cps[i], cps[i+1]})
		}
	}
	return out
}

// headerFooterTexts 把 header/footer story 的段落按 story 类型分开：
// PlcfHdd 前 6 项保留，之后每节 6 种（0/1/4 为页眉，2/3/5 为页脚）。
func headerFooterTexts(raw string, pieces []piece, wordDoc, table []byte, base, ccpHdd int) (headers, footers []string) {
	ranges := headerStoryRanges(wordDoc, table)
	if len(ranges) == 0 {
		for _, p := range scanParas(raw, pieces, nil, nil, nil, nil, base, base+ccpHdd, nil, false, nil) {
			if p.text != "" {
				headers = append(headers, p.text)
			}
		}
		return
	}
	for i, r := range ranges {
		if i < 6 {
			continue
		}
		story := (i - 6) % 6
		start, end := r[0], r[1]
		if start < 0 || end <= start || end > ccpHdd {
			continue
		}
		isHeader := story == 0 || story == 1 || story == 4
		for _, p := range scanParas(raw, pieces, nil, nil, nil, nil, base+start, base+end, nil, false, nil) {
			if p.text == "" {
				continue
			}
			if isHeader {
				headers = append(headers, p.text)
			} else {
				footers = append(footers, p.text)
			}
		}
	}
	return
}

// noteTexts 按脚注/尾注文本 PLC（pairIdx: 3=PlcffndTxt，47=PlcfendTxt）的
// CP 分界提取各注释文本；分界缺失时回退为整段 story 逐段输出。
func noteTexts(raw string, pieces []piece, wordDoc, table []byte, pairIdx int, base, storyLen int) []string {
	var out []string
	fc, lcb := fibPair(wordDoc, pairIdx)
	if lcb >= 8 && lcb%4 == 0 && fc >= 0 && fc+lcb <= len(table) {
		n := lcb / 4
		for i := 0; i+1 < n; i++ {
			start := int(binary.LittleEndian.Uint32(table[fc+i*4:]))
			end := int(binary.LittleEndian.Uint32(table[fc+(i+1)*4:]))
			if start < 0 || end <= start || end > storyLen {
				continue
			}
			var parts []string
			for _, p := range scanParas(raw, pieces, nil, nil, nil, nil, base+start, base+end, nil, false, nil) {
				if p.text != "" {
					parts = append(parts, p.text)
				}
			}
			if len(parts) > 0 {
				out = append(out, strings.Join(parts, "\n"))
			}
		}
	}
	if len(out) == 0 {
		for _, p := range scanParas(raw, pieces, nil, nil, nil, nil, base, base+storyLen, nil, false, nil) {
			if p.text != "" {
				out = append(out, p.text)
			}
		}
	}
	return out
}
