// Package rtf 解析 RTF（Rich Text Format）文档为轻量块模型：段落
// （含标题层级与列表项标记）与表格。覆盖 Word/LibreOffice 导出的常见
// 控制字：字符集与 Unicode、段落/字符样式、\outlinelevel 标题、
// \ls/\listtext 列表、\trowd/\cell/\row 表格及 \clmgf/\clmrg 水平合并。
package rtf

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/htmlindex"
)

// Kind 为块类型。
type Kind int

const (
	Paragraph Kind = iota
	Table
	Formula
)

// Block 为解析产出的块：段落、表格或公式（互斥）。
type Block struct {
	Kind Kind
	Text string // 段落文本（Formula 为其 LaTeX；表格为空）
	// Style 为段落样式信息。
	FontName string
	FontSize float64
	Bold     bool
	Italic   bool
	// Level 为标题层级（1 起；0 表示正文）。
	Level int
	// List 标记列表项与其编号/项目符号文本。
	List   bool
	Marker string
	// Layer 为所属层（空为正文；"notes" 脚注；"furniture" 页眉页脚）。
	Layer string
	// Links 为该段落内 HYPERLINK 域目标列表。
	Links []string
	// Images 为该段落内 \pict 图片。
	Images []Image
	// Rows 为表格行（Kind == Table）。
	Rows [][]Cell
}

// Image 为 \pict 捕获的图片载荷。
type Image struct {
	Data []byte
	Ext  string // png/jpg/emf/wmf/bmp/gif/tiff...
	MIME string
}

// Cell 为表格单元格。
type Cell struct {
	Text    string
	RowSpan int
	ColSpan int
	Header  bool
	Nested  []TableData // 格内嵌套表格（\itap 更深层）
}

// TableData 为嵌套表格的行网格。
type TableData struct {
	Rows [][]Cell
}

// Parse 解析 RTF 字节流。宽容处理未知控制字与截断；无法读取时返回错误。
// meta 为 \info 元数据（键带 rtf. 前缀：title/author/subject/keywords/
// comment/company/created/modified）。
func Parse(data []byte) ([]Block, map[string]string, error) {
	b := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	trimmed := bytes.TrimLeft(b, " \t\r\n")
	if !bytes.HasPrefix(trimmed, []byte("{\\rtf")) {
		return nil, nil, fmt.Errorf("rtf: missing {\\rtf header")
	}
	p := &parser{
		data:         trimmed,
		fonts:        map[int]fontInfo{},
		styles:       map[int]styleInfo{},
		encCache:     map[string]encoding.Encoding{},
		meta:         map[string]string{},
		metaDates:    map[string]map[string]int{},
		listDefs:     parseRTFLists(trimmed),
		listCounters: map[[2]int]int{},
		capOutline:   -1,
		capDepth:     -1,
	}
	p.st = state{
		mode:         modeNormal,
		codepage:     1252,
		fontCharset:  0,
		fontSize:     12,
		ucSkip:       1,
		outlineLevel: -1,
	}
	p.run()
	meta := map[string]string{}
	for _, key := range []string{"title", "author", "subject", "keywords", "doccomm", "company", "operator"} {
		if v := strings.TrimSpace(p.meta[key]); v != "" {
			name := key
			if key == "doccomm" {
				name = "comment"
			}
			meta["rtf."+name] = v
		}
	}
	for _, kind := range []struct{ src, dst string }{{"creatim", "rtf.created"}, {"revtim", "rtf.modified"}} {
		if s := formatRTFMetaDate(p.metaDates[kind.src]); s != "" {
			meta[kind.dst] = s
		}
	}
	return p.blocks, meta, nil
}

// formatRTFMetaDate 把 \creatim/\revtim 的 yr/mo/dy/hr/min/sec 拼为
// ISO 时间（缺失组件即截断，对齐 DocVortex 的 _rtf_date）。
func formatRTFMetaDate(parts map[string]int) string {
	if len(parts) == 0 {
		return ""
	}
	yr, ok := parts["yr"]
	if !ok {
		return ""
	}
	s := fmt.Sprintf("%04d", yr)
	for _, f := range []struct{ key, sep string }{
		{"mo", "-"}, {"dy", "-"}, {"hr", "T"}, {"min", ":"}, {"sec", ":"},
	} {
		v, ok := parts[f.key]
		if !ok {
			break
		}
		s += fmt.Sprintf("%s%02d", f.sep, v)
	}
	return s
}

type mode int

const (
	modeNormal mode = iota
	modeSkip
	modeFontTbl
	modeStyleSheet
	modeListText
	modeNotes
	modeFurniture
	modeInfo
	modeObject // \object 目标内：默认抑制，仅 \result 子组恢复正文
)

type state struct {
	mode         mode
	codepage     int
	fontIdx      int
	fontCharset  int
	fontSize     float64
	bold         bool
	italic       bool
	ucSkip       int
	styleNum     int
	outlineLevel int // -1 未设置
	listID       int
	listLevel    int
	inTable      bool
	tableDepth   int  // \itap：表格嵌套深度（1 外层，0 不在表内）
	noPict       bool // \nonshppict 组内：抑制 \pict 捕获
}

type fontInfo struct {
	Name    string
	Charset int
}

type styleInfo struct {
	Name     string
	Outline  int // -1 未设置
	Bold     bool
	Italic   bool
	FontSize float64
	FontIdx  int
	HasFont  bool
}

type cellProp struct {
	mergeFirst    bool
	mergeCont     bool
	verticalFirst bool
	verticalCont  bool
}

// cellMeta 记录当前行每格的垂直合并角色与列下标。
type cellMeta struct {
	col    int
	vFirst bool
	vCont  bool
}

type parser struct {
	data []byte
	pos  int

	st    state
	stack []state
	depth int

	blocks []Block

	textBuf      strings.Builder // 当前段落文本
	pendingBytes []byte          // 待解码文本字节
	highSur      rune
	ucSkipLeft   int

	pict         *pictCapture // 正在捕获的 \pict 目标
	paraImages   []Image      // 当前段落已捕获图片
	pendingLinks []string     // 当前段落待挂载的 HYPERLINK 目标
	math         *mathCapture // 正在捕获的 \mmath 公式组

	meta        map[string]string         // \info 字段文本
	metaDates   map[string]map[string]int // \creatim/\revtim 日期部件
	metaDateCur string                    // 当前日期字段名

	// 文本/样式采集（字体表、样式表、listtext）。
	capKind     string // "", "font", "style", "listtext"
	capDepth    int
	capIndex    int
	capCharset  int
	capOutline  int // -1 未设置
	capBold     bool
	capItalic   bool
	capFontSize float64
	capFontIdx  int
	capHasFont  bool
	capBytes    []byte
	capText     strings.Builder

	fonts     map[int]fontInfo
	styles    map[int]styleInfo
	encCache  map[string]encoding.Encoding
	defaultFn int

	// 段落属性。
	listMarker   string
	listDefs     map[int]rtfListDef // \ls 覆写号 → 层级编号定义
	listCounters map[[2]int]int     // (ls, level) → 已生成编号计数

	// 表格构造：按 \itap 嵌套深度分桶（深度 1 为外层表格）。
	tables map[int]*tableBuilder
}

// maxTableDepth 为 RTF 表格最大嵌套深度（对齐 DocVortex）。
const maxTableDepth = 4

// tableBuilder 为某一嵌套深度上的表格构建状态。
type tableBuilder struct {
	rows        [][]Cell   // 已完结的行，等待成块
	rowCells    []Cell     // 当前行已产出单元格
	rowProps    []cellProp // 当前行各单元格定义（\trowd ... \cellx）
	curCellProp cellProp
	rowHasProps bool
	rowHeader   bool
	cellIdx     int
	rowMeta     []cellMeta
	vmerge      map[int]int // 列 → 进行中的垂直合并首行下标
	cellBuf     strings.Builder
	cellNested  []TableData
}

// activeDepth 返回当前生效的表格深度（至少 1，封顶 maxTableDepth）。
func (p *parser) activeDepth() int {
	d := p.st.tableDepth
	if d < 1 {
		d = 1
	}
	if d > maxTableDepth {
		d = maxTableDepth
	}
	return d
}

// tableBuilder 取（必要时创建）指定深度的构建器。
func (p *parser) tableBuilder(depth int) *tableBuilder {
	if depth < 1 {
		depth = 1
	}
	if depth > maxTableDepth {
		depth = maxTableDepth
	}
	if p.tables == nil {
		p.tables = map[int]*tableBuilder{}
	}
	tb := p.tables[depth]
	if tb == nil {
		tb = &tableBuilder{}
		p.tables[depth] = tb
	}
	return tb
}

// finishTableDepth 结束指定深度的表格：挂到父表格当前单元格或产出表格块。
func (p *parser) finishTableDepth(depth int) {
	tb := p.tables[depth]
	if tb == nil {
		return
	}
	delete(p.tables, depth)
	tb.finishRow(p, depth)
	rows := tb.rows
	hasContent := false
	for _, row := range rows {
		for _, c := range row {
			if c.Text != "" || c.ColSpan > 1 || c.RowSpan > 1 || len(c.Nested) > 0 {
				hasContent = true
				break
			}
		}
	}
	if !hasContent {
		return
	}
	if depth > 1 {
		parent := p.tableBuilder(depth - 1)
		parent.cellNested = append(parent.cellNested, TableData{Rows: rows})
		return
	}
	p.blocks = append(p.blocks, Block{Kind: Table, Rows: rows})
}

// setTableDepth 切换 \itap 深度，并收束更深的表格挂回父格。
func (p *parser) setTableDepth(depth int) {
	if depth < 0 {
		depth = 0
	}
	if depth > maxTableDepth {
		depth = maxTableDepth
	}
	for d := maxTableDepth; d > depth; d-- {
		if _, ok := p.tables[d]; ok {
			p.finishTableDepth(d)
		}
	}
	p.st.tableDepth = depth
}

// flushTables 从深到浅结束全部表格构建器。
func (p *parser) flushTables() {
	for d := maxTableDepth; d >= 1; d-- {
		if _, ok := p.tables[d]; ok {
			p.finishTableDepth(d)
		}
	}
	p.tables = nil
}

// textStyle 为段落最终采用的字符样式。
type textStyle struct {
	FontName string
	FontSize float64
	Bold     bool
	Italic   bool
}

// suppressing 判断当前模式是否抑制普通文本与控制字处理。
func (m mode) suppressing() bool {
	return m == modeSkip || m == modeObject
}

// mathCapture 为 \mmath 组捕获状态：depth 为所在组深度，start 为
// \mmath 控制字之后的原始字节起点。
type mathCapture struct {
	depth int
	start int
}

// captureMath 扫描 \mmath 组剩余字节直到匹配的右花括号，再交给数学
// 解析；右花括号本身留给主循环按常规弹栈处理。
func (p *parser) captureMath() {
	mc := p.math
	data := p.data
	depth := mc.depth
	i := p.pos
	for i < len(data) {
		switch data[i] {
		case '{':
			depth++
			i++
		case '}':
			if depth == mc.depth {
				raw := data[mc.start:i]
				p.math = nil
				p.pos = i
				p.finishMath(raw)
				return
			}
			depth--
			i++
		case '\\':
			next := i + 1
			if next >= len(data) {
				i = len(data)
				break
			}
			if isAlpha(data[next]) {
				ws := next
				for next < len(data) && isAlpha(data[next]) {
					next++
				}
				word := strings.ToLower(string(data[ws:next]))
				param, hasParam := 0, false
				if next < len(data) && (data[next] == '-' || isDigit(data[next])) {
					neg := false
					if data[next] == '-' {
						neg = true
						next++
					}
					ns := next
					for next < len(data) && isDigit(data[next]) {
						next++
					}
					if next > ns {
						v, _ := strconv.Atoi(string(data[ns:next]))
						if neg {
							v = -v
						}
						param, hasParam = v, true
					}
				}
				if next < len(data) && data[next] == ' ' {
					next++
				}
				if word == "bin" && hasParam && param > 0 {
					next += param
					if next > len(data) {
						next = len(data)
					}
				}
				i = next
			} else if data[next] == '\'' && next+2 < len(data) {
				i = next + 3
			} else {
				i = next + 1
			}
		default:
			i++
		}
	}
	raw := data[mc.start:]
	p.math = nil
	p.pos = len(data)
	p.finishMath(raw)
}

// finishMath 把捕获的 \mmath 组内容转为 LaTeX：行间（oMathPara）产出
// 公式块，行内追加 $...$ 到当前段落文本；解析失败时回退组内 \pict。
func (p *parser) finishMath(raw []byte) {
	formulas, display := parseRTFMath(raw, p.decode)
	if len(formulas) == 0 {
		if imgs := mathPicts(raw); len(imgs) > 0 {
			p.paraImages = append(p.paraImages, imgs...)
		}
		return
	}
	if p.st.inTable {
		display = false
	}
	if !display {
		for _, latex := range formulas {
			p.textBuf.WriteString("$" + latex + "$")
		}
		return
	}
	p.flushParagraph()
	for _, latex := range formulas {
		p.blocks = append(p.blocks, Block{Kind: Formula, Text: latex})
	}
}

// rtfSingleInlineFormula 判断段落文本是否恰为单个行内公式 $...$。
func rtfSingleInlineFormula(text string) (string, bool) {
	if len(text) < 3 || text[0] != '$' || text[len(text)-1] != '$' {
		return "", false
	}
	inner := text[1 : len(text)-1]
	if strings.TrimSpace(inner) == "" || strings.Contains(inner, "$") {
		return "", false
	}
	return inner, true
}

func (p *parser) run() {
	// token 循环：内联实现词法，便于处理 \binN 与原始字节。
	for p.pos < len(p.data) {
		if p.math != nil {
			p.captureMath()
			continue
		}
		c := p.data[p.pos]
		switch c {
		case '{':
			p.flushPending()
			p.stack = append(p.stack, p.st)
			p.depth++
			p.pos++
		case '}':
			p.flushPending()
			p.flushCaptureIfDepth()
			p.finishPictIfDepth()
			if len(p.stack) > 0 {
				p.st = p.stack[len(p.stack)-1]
				p.stack = p.stack[:len(p.stack)-1]
			}
			if p.depth > 0 {
				p.depth--
			}
			p.ucSkipLeft = 0
			p.pos++
		case '\\':
			p.pos++
			p.readControl()
		case '\r', '\n':
			p.pos++ // RTF 文本流中的原始换行忽略
		default:
			p.pos++
			p.handleChar(c)
		}
	}
	p.flushPending()
	p.flushCaptureIfDepth()
	p.finishPictIfDepth()
	p.flushParagraph()
	p.flushTables()
}

// readControl 解析 '\' 后的控制字/控制符号。
func (p *parser) readControl() {
	if p.pos >= len(p.data) {
		return
	}
	c := p.data[p.pos]
	if isAlpha(c) {
		start := p.pos
		for p.pos < len(p.data) && isAlpha(p.data[p.pos]) {
			p.pos++
		}
		word := strings.ToLower(string(p.data[start:p.pos]))
		param, hasParam := 0, false
		if p.pos < len(p.data) && (p.data[p.pos] == '-' || isDigit(p.data[p.pos])) {
			neg := false
			if p.data[p.pos] == '-' {
				neg = true
				p.pos++
			}
			numStart := p.pos
			for p.pos < len(p.data) && isDigit(p.data[p.pos]) {
				p.pos++
			}
			if p.pos > numStart {
				v, _ := strconv.Atoi(string(p.data[numStart:p.pos]))
				if neg {
					v = -v
				}
				param, hasParam = v, true
			}
		}
		// 控制字的分隔符：空格被消费；其余字符留给主循环。
		if p.pos < len(p.data) && p.data[p.pos] == ' ' {
			p.pos++
		}
		if word == "bin" && param > 0 {
			if p.pict != nil && p.depth >= p.pict.depth {
				n := param
				if p.pos+n > len(p.data) {
					n = len(p.data) - p.pos
				}
				p.pict.data = append(p.pict.data, p.data[p.pos:p.pos+n]...)
				p.pos += n
				return
			}
			p.pos += param
			if p.pos > len(p.data) {
				p.pos = len(p.data)
			}
			return
		}
		p.flushPending()
		p.processCtrl(word, param, hasParam)
		return
	}
	// 控制符号。
	p.pos++
	switch c {
	case '\'':
		// \'hh 十六进制字节。
		if p.pos+1 < len(p.data) {
			if h, ok := hexByte(p.data[p.pos], p.data[p.pos+1]); ok {
				p.pos += 2
				p.handleChar(h)
				return
			}
		}
		// 非法则跳过 1-2 个字符。
	case '\\', '{', '}':
		p.flushPending()
		p.handleChar(c)
	case '~':
		p.flushPending()
		p.emitRune('\u00a0')
	case '-':
		// 可选连字符：不输出
	case '_':
		p.flushPending()
		p.emitRune('-')
	case ':':
	case '|':
	case '*':
		p.st.mode = modeSkip
	case '\r':
		if p.pos < len(p.data) && p.data[p.pos] == '\n' {
			p.pos++
		}
		p.flushPending()
		p.processCtrl("par", 0, false)
	case '\n':
		p.flushPending()
		p.processCtrl("par", 0, false)
	default:
		// 未知控制符号忽略。
	}
}

func (p *parser) processCtrl(word string, param int, hasParam bool) {
	// 跳过目标：\* 之后或已知非内容目标。
	if p.st.mode == modeSkip && word != "u" {
		// 仍可在 skip 内嵌套关闭，无需解析。
	}
	if word != "u" {
		p.ucSkipLeft = 0
	}
	// pict 内只关心图片类型控制字，其余（尺寸/目标等）忽略。
	if p.pict != nil && p.depth >= p.pict.depth && word != "pict" {
		switch word {
		case "pngblip":
			p.pict.ext, p.pict.mime = "png", "image/png"
		case "jpegblip":
			p.pict.ext, p.pict.mime = "jpg", "image/jpeg"
		case "emfblip":
			p.pict.ext, p.pict.mime = "emf", "image/emf"
		case "macpict":
			p.pict.ext, p.pict.mime = "pict", "image/pict"
		case "wmetafile", "pmmetafile":
			p.pict.ext, p.pict.mime = "wmf", "image/x-wmf"
		case "dibitmap", "wbitmap":
			p.pict.ext, p.pict.mime = "bmp", "image/bmp"
		}
		return
	}
	// \mmath 公式组：整组字节交给数学解析（\* 前缀下也识别）。
	if word == "mmath" {
		if p.math == nil {
			p.flushPending()
			p.math = &mathCapture{depth: p.depth, start: p.pos}
		}
		return
	}
	// \info 组内的字段捕获与日期部件。
	if p.st.mode == modeInfo {
		switch word {
		case "title", "author", "subject", "keywords", "doccomm", "company", "operator":
			p.startCapture("meta:"+word, -1)
			return
		case "creatim":
			p.metaDateCur = "creatim"
			return
		case "revtim":
			p.metaDateCur = "revtim"
			return
		case "yr", "mo", "dy", "hr", "min", "sec":
			if p.metaDateCur != "" && hasParam {
				m := p.metaDates[p.metaDateCur]
				if m == nil {
					m = map[string]int{}
					p.metaDates[p.metaDateCur] = m
				}
				m[word] = param
			}
			return
		}
		return
	}

	switch word {
	// 目标切换
	case "fonttbl":
		p.st.mode = modeFontTbl
		return
	case "pict":
		if !p.st.noPict {
			p.pict = &pictCapture{depth: p.depth}
		}
		return
	case "fldinst":
		p.startCapture("fldinst", -1)
		p.st.mode = modeNormal
		return
	case "stylesheet":
		p.st.mode = modeStyleSheet
		return
	case "listtext":
		p.st.mode = modeListText
		p.startCapture("listtext", -1)
		return
	case "info":
		p.st.mode = modeInfo
		p.metaDateCur = ""
		return
	case "footnote", "annotation":
		p.st.mode = modeNotes
		p.startCapture("note", -1)
		return
	case "header", "headerl", "headerr", "headerf", "footer", "footerl", "footerr", "footerf":
		p.st.mode = modeFurniture
		p.startCapture("furniture", -1)
		return
	case "object":
		// OLE 对象：直接内容抑制，\result 子组内的缓存文本照常输出。
		p.st.mode = modeObject
		return
	case "result":
		if p.st.mode == modeObject {
			p.st.mode = modeNormal
		}
		return
	case "nonshppict":
		// 屏蔽非形状图片回退（与 shppict 重复），也不允许其内 \pict 捕获。
		p.st.mode = modeSkip
		p.st.noPict = true
		return
	case "objdata", "colortbl",
		"xmlnstbl", "themedata", "colorschememapping", "latentstyles",
		"datastore", "pgdsctbl", "generator", "listtable", "listoverridetable",
		"rsidtbl", "revtbl", "filetbl", "bkmkstart", "bkmkend", "listlevel",
		"mmathPr", "panose", "nonesttables":
		p.st.mode = modeSkip
		return
	case "nesttableprops":
		// 嵌套行的 \trowd 定义在 cell 内容之后、位于该目标组内；
		// 解除 \* 带来的跳过以便处理行/列定义与 \nestrow。
		p.st.mode = modeNormal
		return
	case "fldrslt":
		p.st.mode = modeNormal
		return
	}

	if p.st.mode.suppressing() {
		return
	}

	// 字体表/样式表条目内控制字处理。
	if p.st.mode == modeFontTbl {
		switch word {
		case "f":
			p.startCapture("font", param)
			return
		case "fcharset":
			p.capCharset = param
			return
		}
		return
	}
	if p.st.mode == modeStyleSheet {
		switch word {
		case "s":
			p.startCapture("style", param)
			p.capOutline = -1
			return
		case "outlinelevel":
			if p.capKind == "style" {
				p.capOutline = param
			}
			return
		}
		if p.capKind != "style" {
			return
		}
		switch word {
		case "b":
			p.capBold = !(hasParam && param == 0)
		case "i":
			p.capItalic = !(hasParam && param == 0)
		case "fs":
			if param > 0 {
				p.capFontSize = float64(param) / 2
			}
		case "f":
			p.capFontIdx = param
			p.capHasFont = true
		}
		return
	}
	if p.st.mode == modeListText {
		switch word {
		case "tab":
			p.capText.WriteByte(' ')
		case "par", "line":
			p.capText.WriteByte(' ')
		}
		return
	}
	if p.st.mode == modeNotes || p.st.mode == modeFurniture {
		switch word {
		case "tab":
			p.capText.WriteByte(' ')
		case "par", "line", "sect", "page":
			p.capText.WriteByte('\n')
		}
		return
	}

	// 段落/字符属性与结构控制字。
	switch word {
	case "par":
		p.flushParagraph()
	case "line":
		p.appendText("\n")
	case "tab":
		p.appendText("\t")
	case "sect", "page":
		p.flushParagraph()
	case "cell", "nestcell":
		p.finishTableCell()
	case "row", "nestrow":
		p.finishTableRow()
	case "intbl":
		p.st.inTable = true
		if p.st.tableDepth == 0 {
			p.st.tableDepth = 1
		}
	case "itap":
		p.setTableDepth(param)
	case "trowd":
		p.st.inTable = true
		if p.st.tableDepth == 0 {
			p.st.tableDepth = 1
		}
		tb := p.tableBuilder(p.activeDepth())
		tb.rowProps = nil
		tb.curCellProp = cellProp{}
		tb.rowHasProps = true
		tb.rowHeader = false
	case "cellx":
		if tb := p.tableBuilder(p.activeDepth()); tb.rowHasProps {
			tb.rowProps = append(tb.rowProps, tb.curCellProp)
			tb.curCellProp = cellProp{}
		}
	case "clmgf":
		if tb := p.tableBuilder(p.activeDepth()); tb.rowHasProps {
			tb.curCellProp.mergeFirst = true
		}
	case "clmrg":
		if tb := p.tableBuilder(p.activeDepth()); tb.rowHasProps {
			tb.curCellProp.mergeCont = true
		}
	case "clvmgf":
		if tb := p.tableBuilder(p.activeDepth()); tb.rowHasProps {
			tb.curCellProp.verticalFirst = true
		}
	case "clvmrg":
		if tb := p.tableBuilder(p.activeDepth()); tb.rowHasProps {
			tb.curCellProp.verticalCont = true
		}
	case "trhdr":
		p.tableBuilder(p.activeDepth()).rowHeader = true
	case "pard":
		// \pard 重置段落属性：只清当前段落表格深度，不结束已积累的
		// 嵌套表（后续段落会以 \itapN 重新声明深度；更深表在父层
		// 单元格/行收束或父层段落输出时统一挂回）。
		p.st.tableDepth = 0
		p.st.styleNum = 0
		p.st.outlineLevel = -1
		p.st.listID = 0
		p.st.listLevel = 0
		p.st.inTable = false
	case "plain":
		p.st.bold = false
		p.st.italic = false
		p.st.fontSize = 12
		p.st.fontIdx = p.defaultFn
		p.st.fontCharset = 0
		if f, ok := p.fonts[p.st.fontIdx]; ok {
			p.st.fontCharset = f.Charset
		}
	case "b":
		p.st.bold = !(hasParam && param == 0)
	case "i":
		p.st.italic = !(hasParam && param == 0)
	case "fs":
		if param > 0 {
			p.st.fontSize = float64(param) / 2
		}
	case "f":
		p.st.fontIdx = param
		p.st.fontCharset = 0
		if f, ok := p.fonts[param]; ok {
			p.st.fontCharset = f.Charset
		}
	case "s":
		p.st.styleNum = param
		if st, ok := p.styles[param]; ok && param > 0 {
			p.st.bold = st.Bold
			p.st.italic = st.Italic
			if st.FontSize > 0 {
				p.st.fontSize = st.FontSize
			}
			if st.HasFont {
				p.st.fontIdx = st.FontIdx
				p.st.fontCharset = 0
				if f, ok := p.fonts[st.FontIdx]; ok {
					p.st.fontCharset = f.Charset
				}
			}
		}
	case "outlinelevel":
		p.st.outlineLevel = param
	case "ls":
		p.st.listID = param
	case "ilvl":
		p.st.listLevel = param
	case "uc":
		if param >= 0 {
			p.st.ucSkip = param
		}
	case "ansicpg":
		p.st.codepage = param
		p.st.fontCharset = 0
	case "ansi":
		p.st.codepage = 1252
	case "pc":
		p.st.codepage = 437
	case "mac":
		p.st.codepage = 10000
	case "deff":
		p.defaultFn = param
	case "u":
		v := param
		if v < 0 {
			v += 65536
		}
		p.emitRune(rune(v))
		p.ucSkipLeft = p.st.ucSkip
	case "emdash":
		p.emitRune('\u2014')
	case "endash":
		p.emitRune('\u2013')
	case "lquote":
		p.emitRune('\u2018')
	case "rquote":
		p.emitRune('\u2019')
	case "ldblquote":
		p.emitRune('\u201c')
	case "rdblquote":
		p.emitRune('\u201d')
	case "bullet":
		p.emitRune('\u2022')
	case "emspace":
		p.emitRune('\u2003')
	case "enspace":
		p.emitRune('\u2002')
	case "qmspace":
		p.emitRune('\u2005')
	}
}

// startCapture 开始一次字体/样式/listtext 捕获。
func (p *parser) startCapture(kind string, index int) {
	p.capKind = kind
	p.capDepth = p.depth
	p.capIndex = index
	p.capCharset = 0
	p.capOutline = -1
	p.capBold = false
	p.capItalic = false
	p.capFontSize = 0
	p.capFontIdx = 0
	p.capHasFont = false
	p.capBytes = p.capBytes[:0]
	p.capText.Reset()
}

func (p *parser) capturable() bool {
	return p.capKind != "" && p.depth >= p.capDepth
}

// flushCapture 把当前捕获内容落入字体/样式/列表标记。
func (p *parser) flushCapture() {
	if p.capKind == "" {
		return
	}
	p.flushCapBytes()
	text := strings.TrimSpace(p.capText.String())
	switch p.capKind {
	case "font":
		name := strings.TrimSpace(strings.TrimSuffix(text, ";"))
		p.fonts[p.capIndex] = fontInfo{Name: name, Charset: p.capCharset}
	case "style":
		name := strings.TrimSpace(strings.TrimSuffix(text, ";"))
		p.styles[p.capIndex] = styleInfo{
			Name:     name,
			Outline:  p.capOutline,
			Bold:     p.capBold,
			Italic:   p.capItalic,
			FontSize: p.capFontSize,
			FontIdx:  p.capFontIdx,
			HasFont:  p.capHasFont,
		}
	case "listtext":
		m := strings.TrimSpace(text)
		if m != "" {
			p.listMarker = m
		}
	case "note":
		if text != "" {
			p.blocks = append(p.blocks, Block{Kind: Paragraph, Text: text, Layer: "notes"})
		}
	case "furniture":
		if text != "" {
			p.blocks = append(p.blocks, Block{Kind: Paragraph, Text: text, Layer: "furniture"})
		}
	case "fldinst":
		if link := parseRTFHyperlink(text); link != "" {
			p.pendingLinks = append(p.pendingLinks, link)
		}
	default:
		if strings.HasPrefix(p.capKind, "meta:") && text != "" {
			p.meta[strings.TrimPrefix(p.capKind, "meta:")] = text
		}
	}
	p.capKind = ""
	p.capDepth = -1
	p.capBytes = p.capBytes[:0]
	p.capText.Reset()
}

// flushCaptureIfDepth 在组关闭时结算对应深度的捕获；嵌套子组关闭不结算。
func (p *parser) flushCaptureIfDepth() {
	if p.capKind != "" && p.depth == p.capDepth {
		p.flushCapture()
	}
}

// maybeEndCaptureOnSemi 遇到分号时结束当前字体/样式条目（listtext 不因分号结束）。
func (p *parser) maybeEndCaptureOnSemi() {
	if p.capKind == "font" || p.capKind == "style" {
		p.flushCapture()
	}
}

func (p *parser) flushPending() {
	p.flushTextBytes()
	p.flushCapBytes()
}

func (p *parser) flushTextBytes() {
	if len(p.pendingBytes) == 0 {
		return
	}
	s := p.decode(p.pendingBytes)
	p.pendingBytes = p.pendingBytes[:0]
	if p.capturable() {
		p.capText.WriteString(s)
		return
	}
	if p.st.mode != modeNormal {
		return
	}
	p.textBuf.WriteString(s)
}

func (p *parser) flushCapBytes() {
	if len(p.capBytes) == 0 {
		return
	}
	s := p.decode(p.capBytes)
	p.capBytes = p.capBytes[:0]
	p.capText.WriteString(s)
}

// decode 用当前字体字符集/代码页解码字节串。
func (p *parser) decode(b []byte) string {
	cp := p.st.codepage
	if p.st.fontCharset != 0 {
		if c := charsetCodepage(p.st.fontCharset); c != 0 {
			cp = c
		}
	}
	label := codepageLabel(cp)
	enc, ok := p.encCache[label]
	if !ok {
		if e, err := htmlindex.Get(label); err == nil {
			enc = e
		}
		p.encCache[label] = enc
	}
	if enc == nil {
		return string(b)
	}
	out, err := enc.NewDecoder().Bytes(b)
	if err != nil {
		return string(b)
	}
	return string(out)
}

// handleChar 处理一个原文字节（含 \'hh）。
func (p *parser) handleChar(b byte) {
	if p.pict != nil && p.depth >= p.pict.depth {
		p.pict.feedHex(b)
		return
	}
	if p.st.mode.suppressing() {
		return
	}
	// \uN 之后的回退字符按 \ucN 跳过。
	if p.ucSkipLeft > 0 {
		p.ucSkipLeft--
		return
	}
	p.pendingBytes = append(p.pendingBytes, b)
	// 分号结束字体/样式条目（可能转义为 \'3b）。
	if b == ';' && (p.capKind == "font" || p.capKind == "style") {
		p.flushPending()
		p.maybeEndCaptureOnSemi()
	}
}

// emitRune 输出一个 Unicode 码位（处理代理对）。
func (p *parser) emitRune(r rune) {
	if p.st.mode.suppressing() {
		return
	}
	if p.highSur != 0 {
		if r >= 0xDC00 && r <= 0xDFFF {
			combined := 0x10000 + (p.highSur-0xD800)<<10 + (r - 0xDC00)
			p.highSur = 0
			p.appendRune(combined)
			return
		}
		p.appendRune(p.highSur)
		p.highSur = 0
	}
	if r >= 0xD800 && r <= 0xDBFF {
		p.highSur = r
		return
	}
	p.appendRune(r)
}

func (p *parser) appendRune(r rune) {
	if p.capturable() {
		var buf [utf8.UTFMax]byte
		n := utf8.EncodeRune(buf[:], r)
		p.capText.Write(buf[:n])
		return
	}
	var buf [utf8.UTFMax]byte
	n := utf8.EncodeRune(buf[:], r)
	p.textBuf.Write(buf[:n])
}

func (p *parser) appendText(s string) {
	if p.st.mode.suppressing() {
		return
	}
	if p.capturable() {
		p.capText.WriteString(s)
		return
	}
	p.textBuf.WriteString(s)
}

// flushParagraph 结束当前段落：在表格内并入单元格文本，否则产出段落块。
func (p *parser) flushParagraph() {
	if p.highSur != 0 {
		p.appendRune('\uFFFD')
		p.highSur = 0
	}
	raw := p.textBuf.String()
	p.textBuf.Reset()
	if p.st.inTable {
		d := p.activeDepth()
		p.finishDeeper(d)
		tb := p.tableBuilder(d)
		if cellText := strings.TrimSpace(raw); cellText != "" {
			if tb.cellBuf.Len() > 0 {
				tb.cellBuf.WriteString("\n")
			}
			tb.cellBuf.WriteString(cellText)
		}
		p.paraImages = nil
		p.pendingLinks = nil
		return
	}
	text := strings.TrimSpace(raw)
	if text == "" && len(p.paraImages) == 0 {
		p.listMarker = ""
		p.pendingLinks = nil
		return
	}
	p.flushTables()
	// 纯行内公式段（无其它文本/图片）提升为公式块，与 ODF 纯公式段口径一致。
	if len(p.paraImages) == 0 {
		if latex, ok := rtfSingleInlineFormula(text); ok {
			p.listMarker = ""
			p.pendingLinks = nil
			p.blocks = append(p.blocks, Block{Kind: Formula, Text: latex})
			return
		}
	}
	level := p.headingLevel()
	marker := strings.TrimSpace(p.listMarker)
	if marker == "" && p.st.listID != 0 {
		if def, ok := p.listDefs[p.st.listID]; ok {
			marker = p.nextListMarker(p.st.listID, p.st.listLevel, def)
		}
	}
	p.listMarker = ""
	isList := marker != "" || p.st.listID != 0
	style := p.currentStyle()
	b := Block{
		Kind:     Paragraph,
		Text:     text,
		FontName: style.FontName,
		FontSize: style.FontSize,
		Bold:     style.Bold,
		Italic:   style.Italic,
		Level:    level,
		List:     isList,
		Marker:   marker,
		Links:    append([]string(nil), p.pendingLinks...),
		Images:   append([]Image(nil), p.paraImages...),
	}
	p.pendingLinks = nil
	p.paraImages = nil
	p.blocks = append(p.blocks, b)
}

func (p *parser) currentStyle() textStyle {
	s := textStyle{
		FontSize: p.st.fontSize,
		Bold:     p.st.bold,
		Italic:   p.st.italic,
	}
	if f, ok := p.fonts[p.st.fontIdx]; ok {
		s.FontName = f.Name
	}
	return s
}

func (p *parser) headingLevel() int {
	if p.st.outlineLevel >= 0 {
		return clampLevel(p.st.outlineLevel + 1)
	}
	if st, ok := p.styles[p.st.styleNum]; ok {
		if st.Outline >= 0 {
			return clampLevel(st.Outline + 1)
		}
		name := strings.ToLower(strings.TrimSpace(st.Name))
		if strings.HasPrefix(name, "heading") {
			n := strings.TrimSpace(strings.TrimPrefix(name, "heading"))
			if v, err := strconv.Atoi(n); err == nil && v >= 1 && v <= 9 {
				return v
			}
		}
		if name == "title" {
			return 1
		}
	}
	return 0
}

func clampLevel(l int) int {
	if l < 1 {
		return 1
	}
	if l > 9 {
		return 9
	}
	return l
}

// finishDeeper 结束所有比 depth 更深的表格（嵌套表挂到父格）。
func (p *parser) finishDeeper(depth int) {
	for d := maxTableDepth; d > depth; d-- {
		if _, ok := p.tables[d]; ok {
			p.finishTableDepth(d)
		}
	}
}

// finishTableCell 结束当前深度单元格（先收束更深嵌套表挂到该格）。
func (p *parser) finishTableCell() {
	d := p.activeDepth()
	p.finishDeeper(d)
	p.tableBuilder(d).finishCell(p)
}

// finishTableRow 结束当前深度行（先收束更深嵌套表挂到该行当前格）。
func (p *parser) finishTableRow() {
	d := p.activeDepth()
	p.finishDeeper(d)
	p.tableBuilder(d).finishRow(p, d)
}

// finishCell 结束当前表格单元格。
func (tb *tableBuilder) finishCell(p *parser) {
	cellText := strings.TrimSpace(p.textBuf.String())
	if cellText != "" {
		if tb.cellBuf.Len() > 0 {
			tb.cellBuf.WriteString("\n")
		}
		tb.cellBuf.WriteString(cellText)
	}
	p.textBuf.Reset()
	text := strings.TrimSpace(tb.cellBuf.String())
	tb.cellBuf.Reset()
	nested := tb.cellNested
	tb.cellNested = nil
	var prop cellProp
	if tb.rowHasProps && tb.cellIdx < len(tb.rowProps) {
		prop = tb.rowProps[tb.cellIdx]
	}
	tb.cellIdx++
	col := len(tb.rowCells)
	meta := cellMeta{col: col, vFirst: prop.verticalFirst, vCont: prop.verticalCont}
	switch {
	case prop.verticalCont:
		tb.rowCells = append(tb.rowCells, Cell{})
	case prop.mergeCont && len(tb.rowCells) > 0:
		// 先找到被合并的首格（可能已有若干占位格），累加跨度并补零值占位。
		idx := len(tb.rowCells) - 1
		for idx > 0 && tb.rowCells[idx].Text == "" && tb.rowCells[idx].ColSpan == 0 {
			idx--
		}
		if tb.rowCells[idx].ColSpan < 1 {
			tb.rowCells[idx].ColSpan = 1
		}
		tb.rowCells[idx].ColSpan++
		if len(nested) > 0 {
			tb.rowCells[idx].Nested = append(tb.rowCells[idx].Nested, nested...)
		}
		tb.rowCells = append(tb.rowCells, Cell{})
	case prop.mergeCont:
		tb.rowCells = append(tb.rowCells, Cell{})
	case prop.mergeFirst:
		tb.rowCells = append(tb.rowCells, Cell{Text: text, ColSpan: 1, Nested: nested})
	default:
		tb.rowCells = append(tb.rowCells, Cell{Text: text, Nested: nested})
	}
	tb.rowMeta = append(tb.rowMeta, meta)
}

// finishRow 结束当前表格行，并按 \clvmgf/\clvmrg 现算垂直合并跨度。
func (tb *tableBuilder) finishRow(p *parser, depth int) {
	if len(tb.rowCells) > 0 {
		row := make([]Cell, len(tb.rowCells))
		copy(row, tb.rowCells)
		if tb.rowHeader {
			for i := range row {
				row[i].Header = true
			}
		}
		tb.rows = append(tb.rows, row)
		rowIdx := len(tb.rows) - 1
		contSet := map[int]bool{}
		for _, m := range tb.rowMeta {
			if m.vCont {
				contSet[m.col] = true
			}
		}
		for col := range tb.vmerge {
			if !contSet[col] {
				delete(tb.vmerge, col)
			}
		}
		seen := map[[2]int]bool{}
		for _, m := range tb.rowMeta {
			if !m.vCont {
				continue
			}
			sr, ok := tb.vmerge[m.col]
			if !ok || sr >= rowIdx || m.col >= len(tb.rows[sr]) {
				continue
			}
			if seen[[2]int{sr, m.col}] {
				continue
			}
			seen[[2]int{sr, m.col}] = true
			c := &tb.rows[sr][m.col]
			if c.RowSpan < 1 {
				c.RowSpan = 1
			}
			c.RowSpan++
		}
		for _, m := range tb.rowMeta {
			if m.vFirst && !m.vCont {
				if tb.vmerge == nil {
					tb.vmerge = map[int]int{}
				}
				tb.vmerge[m.col] = rowIdx
			}
		}
	}
	tb.rowCells = nil
	tb.rowMeta = nil
	tb.rowProps = nil
	tb.rowHasProps = false
	tb.rowHeader = false
	tb.cellIdx = 0
	tb.curCellProp = cellProp{}
	if depth <= 1 {
		p.st.inTable = false
	}
	p.textBuf.Reset()
}

// pictCapture 为 \pict 目标捕获状态：类型由 \pngblip 等或数据签名确定，
// 数据来自十六进制文本或 \binN 原始字节。
type pictCapture struct {
	depth  int
	ext    string
	mime   string
	data   []byte
	nib    byte
	hasNib bool
}

func (pc *pictCapture) feedHex(b byte) {
	v, ok := hexVal(b)
	if !ok {
		return
	}
	if !pc.hasNib {
		pc.nib = v << 4
		pc.hasNib = true
		return
	}
	pc.data = append(pc.data, pc.nib|v)
	pc.hasNib = false
}

// finishPictIfDepth 在 pict 所在组关闭时结算图片并挂到当前段落。
func (p *parser) finishPictIfDepth() {
	if p.pict == nil || p.depth != p.pict.depth {
		return
	}
	pc := p.pict
	p.pict = nil
	if len(pc.data) == 0 {
		return
	}
	ext, mime := pc.ext, pc.mime
	if ext == "" {
		ext, mime = detectPictType(pc.data)
	}
	if ext == "" {
		return
	}
	p.paraImages = append(p.paraImages, Image{Data: pc.data, Ext: ext, MIME: mime})
}

// detectPictType 按文件魔数推断未声明类型的图片扩展名与 MIME。
func detectPictType(data []byte) (string, string) {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "png", "image/png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "jpg", "image/jpeg"
	case len(data) >= 4 && string(data[:4]) == "GIF8":
		return "gif", "image/gif"
	case len(data) >= 2 && string(data[:2]) == "BM":
		return "bmp", "image/bmp"
	case len(data) >= 4 && (string(data[:4]) == "II*\x00" || string(data[:4]) == "MM\x00*"):
		return "tiff", "image/tiff"
	case len(data) >= 4 && bytes.Equal(data[:4], []byte{0xd7, 0xcd, 0xc6, 0x9a}):
		return "wmf", "image/x-wmf"
	case len(data) >= 4 && bytes.Equal(data[:4], []byte{0x01, 0x00, 0x09, 0x00}):
		return "wmf", "image/x-wmf"
	case len(data) >= 44 && string(data[40:44]) == " EMF":
		return "emf", "image/emf"
	}
	return "", ""
}

// rtfHyperlinkRe 匹配 DocVortex 的 RTF HYPERLINK 域指令形态。
var rtfHyperlinkRe = regexp.MustCompile(`(?i)\bHYPERLINK\b(\s+\\l)?\s+(?:"([^"]*)"|(\S+))`)

// parseRTFHyperlink 从 \fldinst 指令解析链接目标（\l 开关表示站内锚点）。
func parseRTFHyperlink(instruction string) string {
	m := rtfHyperlinkRe.FindStringSubmatch(instruction)
	if m == nil {
		return ""
	}
	target := strings.TrimSpace(m[2])
	if target == "" {
		target = strings.TrimSpace(m[3])
	}
	if target == "" {
		return ""
	}
	if strings.TrimSpace(m[1]) != "" {
		return "#" + strings.TrimLeft(target, "#")
	}
	return target
}

func isAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func hexByte(a, b byte) (byte, bool) {
	hi, ok1 := hexVal(a)
	lo, ok2 := hexVal(b)
	if !ok1 || !ok2 {
		return 0, false
	}
	return hi<<4 | lo, true
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// charsetCodepage 把 RTF \fcharsetN 映射到 Windows 代码页（0 表示未指定）。
func charsetCodepage(charset int) int {
	switch charset {
	case 0, 1, 2:
		return 1252
	case 77:
		return 10000
	case 128:
		return 932
	case 129, 130:
		return 949
	case 134:
		return 936
	case 136:
		return 950
	case 161:
		return 1253
	case 162:
		return 1254
	case 163:
		return 1258
	case 177:
		return 1255
	case 178:
		return 1256
	case 186:
		return 1257
	case 204:
		return 1251
	case 222:
		return 874
	}
	return 0
}

// codepageLabel 把代码页映射到 htmlindex 可识别的编码标签。
func codepageLabel(cp int) string {
	switch cp {
	case 936:
		return "gbk"
	case 54936:
		return "gb18030"
	case 950:
		return "big5"
	case 932:
		return "shift_jis"
	case 949:
		return "euc-kr"
	case 65001:
		return "utf-8"
	case 10000:
		return "macintosh"
	case 1250, 1251, 1252, 1253, 1254, 1255, 1256, 1257, 1258, 874:
		return "windows-" + strconv.Itoa(cp)
	case 28591:
		return "iso-8859-1"
	}
	return "windows-1252"
}
