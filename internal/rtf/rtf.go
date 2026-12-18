// Package rtf parses RTF (Rich Text Format) documents into a lightweight block
// model: paragraphs (including heading levels and list item markers) and
// tables. It covers common control words exported by Word/LibreOffice:
// charsets and Unicode, paragraph/character styles, \outlinelevel headings,
// \ls/\listtext lists, \trowd/\cell/\row tables, and \clmgf/\clmrg horizontal
// merges.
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

// Kind is the block type.
type Kind int

const (
	Paragraph Kind = iota
	Table
	Formula
)

// Block is a parsed block: paragraph, table or formula (mutually exclusive).
type Block struct {
	Kind Kind
	Text string // paragraph text (LaTeX for Formula; empty for tables)
	// Style holds paragraph style info.
	FontName string
	FontSize float64
	Bold     bool
	Italic   bool
	// Level is the heading level (1-based; 0 means body text).
	Level int
	// List marks a list item along with its numbering/bullet text.
	List   bool
	Marker string
	// Layer is the content layer (empty = body; "notes" = footnote; "furniture" = header/footer).
	Layer string
	// Links is the list of HYPERLINK field targets in this paragraph.
	Links []string
	// Images holds the \pict images in this paragraph.
	Images []Image
	// Rows holds the table rows (Kind == Table).
	Rows [][]Cell
}

// Image is a picture payload captured from \pict.
type Image struct {
	Data []byte
	Ext  string // png/jpg/emf/wmf/bmp/gif/tiff...
	MIME string
}

// Cell is a table cell.
type Cell struct {
	Text    string
	RowSpan int
	ColSpan int
	Header  bool
	Nested  []TableData // nested tables in the cell (deeper \itap levels)
}

// TableData is the row grid of a nested table.
type TableData struct {
	Rows [][]Cell
}

// Parse parses an RTF byte stream. Unknown control words and truncation are
// handled tolerantly; an error is returned when the stream cannot be read.
// meta holds \info metadata (keys prefixed with rtf.: title/author/subject/
// keywords/comment/company/created/modified).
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

// formatRTFMetaDate joins yr/mo/dy/hr/min/sec of \creatim/\revtim into an ISO
// timestamp (truncated at the first missing component, aligned with DocVortex's
// _rtf_date).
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
	modeObject // inside an \object target: suppressed by default; only the \result subgroup restores body text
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
	outlineLevel int // -1 unset
	listID       int
	listLevel    int
	inTable      bool
	tableDepth   int  // \itap: table nesting depth (1 = outer, 0 = not in a table)
	noPict       bool // inside a \nonshppict group: suppress \pict capture
}

type fontInfo struct {
	Name    string
	Charset int
}

type styleInfo struct {
	Name     string
	Outline  int // -1 unset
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

// cellMeta records the vertical merge role and column index of each cell in
// the current row.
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

	textBuf      strings.Builder // current paragraph text
	pendingBytes []byte          // pending text bytes to decode
	highSur      rune
	ucSkipLeft   int

	pict         *pictCapture // \pict target being captured
	paraImages   []Image      // images captured for the current paragraph
	pendingLinks []string     // HYPERLINK targets pending attachment to the current paragraph
	math         *mathCapture // \mmath formula group being captured

	meta        map[string]string         // \info field text
	metaDates   map[string]map[string]int // \creatim/\revtim date parts
	metaDateCur string                    // current date field name

	// Text/style capture (font table, stylesheet, listtext).
	capKind     string // "", "font", "style", "listtext"
	capDepth    int
	capIndex    int
	capCharset  int
	capOutline  int // -1 unset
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

	// Paragraph properties.
	listMarker   string
	listDefs     map[int]rtfListDef // \ls override number -> level numbering definition
	listCounters map[[2]int]int     // (ls, level) -> generated number count

	// Table construction: bucketed by \itap nesting depth (depth 1 is the outer table).
	tables map[int]*tableBuilder
}

// maxTableDepth is the maximum RTF table nesting depth (aligned with DocVortex).
const maxTableDepth = 4

// tableBuilder is the table construction state at a given nesting depth.
type tableBuilder struct {
	rows        [][]Cell   // finished rows waiting to become a block
	rowCells    []Cell     // cells produced for the current row
	rowProps    []cellProp // per-cell definitions of the current row (\trowd ... \cellx)
	curCellProp cellProp
	rowHasProps bool
	rowHeader   bool
	cellIdx     int
	rowMeta     []cellMeta
	vmerge      map[int]int // column -> index of the first row in an ongoing vertical merge
	cellBuf     strings.Builder
	cellNested  []TableData
}

// activeDepth returns the currently effective table depth (at least 1, capped
// at maxTableDepth).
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

// tableBuilder returns the builder for depth, creating it if needed.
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

// finishTableDepth finishes the table at depth: attaches it to the parent
// table's current cell or emits a table block.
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

// setTableDepth switches the \itap depth and finishes deeper tables, attaching
// them back to their parent cell.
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

// flushTables finishes all table builders from deepest to shallowest.
func (p *parser) flushTables() {
	for d := maxTableDepth; d >= 1; d-- {
		if _, ok := p.tables[d]; ok {
			p.finishTableDepth(d)
		}
	}
	p.tables = nil
}

// textStyle is the character style finally used by a paragraph.
type textStyle struct {
	FontName string
	FontSize float64
	Bold     bool
	Italic   bool
}

// suppressing reports whether the current mode suppresses normal text and
// control word processing.
func (m mode) suppressing() bool {
	return m == modeSkip || m == modeObject
}

// mathCapture is the \mmath group capture state: depth is the depth of the
// enclosing group, and start is the raw byte offset just after the \mmath
// control word.
type mathCapture struct {
	depth int
	start int
}

// captureMath scans the remaining bytes of the \mmath group up to the matching
// closing brace and hands them to math parsing; the closing brace itself is
// left to the main loop for normal stack popping.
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

// finishMath converts the captured \mmath group content to LaTeX: display math
// (oMathPara) emits a formula block, inline math appends $...$ to the current
// paragraph text; on parse failure it falls back to \pict inside the group.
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

// rtfSingleInlineFormula reports whether the paragraph text is exactly a single
// inline formula $...$.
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
	// Token loop: lexing is inlined to handle \binN and raw bytes easily.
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
			p.pos++ // raw newlines in the RTF text stream are ignored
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

// readControl parses the control word/control symbol after '\'.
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
		// Control word delimiter: a space is consumed; other characters are left
		// to the main loop.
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
	// Control symbols.
	p.pos++
	switch c {
	case '\'':
		// \'hh hex byte.
		if p.pos+1 < len(p.data) {
			if h, ok := hexByte(p.data[p.pos], p.data[p.pos+1]); ok {
				p.pos += 2
				p.handleChar(h)
				return
			}
		}
		// Invalid: skip 1-2 characters.
	case '\\', '{', '}':
		p.flushPending()
		p.handleChar(c)
	case '~':
		p.flushPending()
		p.emitRune('\u00a0')
	case '-':
		// Optional hyphen: not emitted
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
		// Unknown control symbols are ignored.
	}
}

func (p *parser) processCtrl(word string, param int, hasParam bool) {
	// Skipped destinations: after \* or known non-content destinations.
	if p.st.mode == modeSkip && word != "u" {
		// Nested closing is still possible inside skip; no parsing needed.
	}
	if word != "u" {
		p.ucSkipLeft = 0
	}
	// Inside pict only picture-type control words matter; others (size/target
	// etc.) are ignored.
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
	// \mmath formula group: the whole group's bytes go to math parsing (also
	// recognized under a \* prefix).
	if word == "mmath" {
		if p.math == nil {
			p.flushPending()
			p.math = &mathCapture{depth: p.depth, start: p.pos}
		}
		return
	}
	// Field capture and date parts inside an \info group.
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
	// Destination switches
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
		// OLE object: direct content is suppressed; cached text in the \result
		// subgroup is emitted as usual.
		p.st.mode = modeObject
		return
	case "result":
		if p.st.mode == modeObject {
			p.st.mode = modeNormal
		}
		return
	case "nonshppict":
		// Suppress the non-shape picture fallback (duplicates shppict) and
		// disallow \pict capture inside it.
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
		// A nested row's \trowd is defined after the cell content inside this
		// destination group; clear the skip from \* so row/column definitions
		// and \nestrow are processed.
		p.st.mode = modeNormal
		return
	case "fldrslt":
		p.st.mode = modeNormal
		return
	}

	if p.st.mode.suppressing() {
		return
	}

	// Control words inside font table/stylesheet entries.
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

	// Paragraph/character properties and structural control words.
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
		// \pard resets paragraph properties: it only clears the current
		// paragraph's table depth and does not end accumulated nested tables
		// (later paragraphs redeclare depth with \itapN; deeper tables are
		// attached back when the parent cell/row is finished or the parent
		// paragraph is emitted).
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

// startCapture starts a font/style/listtext capture.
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

// flushCapture commits the current capture into fonts/styles/list markers.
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

// flushCaptureIfDepth commits a capture when its depth's group closes; closing
// nested subgroups does not commit it.
func (p *parser) flushCaptureIfDepth() {
	if p.capKind != "" && p.depth == p.capDepth {
		p.flushCapture()
	}
}

// maybeEndCaptureOnSemi ends the current font/style entry at a semicolon
// (listtext does not end at a semicolon).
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

// decode decodes a byte string using the current font charset/codepage.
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

// handleChar handles one raw byte (including from \'hh).
func (p *parser) handleChar(b byte) {
	if p.pict != nil && p.depth >= p.pict.depth {
		p.pict.feedHex(b)
		return
	}
	if p.st.mode.suppressing() {
		return
	}
	// Fallback characters after \uN are skipped per \ucN.
	if p.ucSkipLeft > 0 {
		p.ucSkipLeft--
		return
	}
	p.pendingBytes = append(p.pendingBytes, b)
	// A semicolon ends a font/style entry (may be escaped as \'3b).
	if b == ';' && (p.capKind == "font" || p.capKind == "style") {
		p.flushPending()
		p.maybeEndCaptureOnSemi()
	}
}

// emitRune emits one Unicode code point (handling surrogate pairs).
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

// flushParagraph ends the current paragraph: inside a table it is merged into
// the cell text, otherwise a paragraph block is emitted.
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
	// A purely inline-formula paragraph (no other text/images) is promoted to a
	// formula block, matching the ODF pure-formula paragraph convention.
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

// finishDeeper finishes all tables deeper than depth (nested tables attach to
// the parent cell).
func (p *parser) finishDeeper(depth int) {
	for d := maxTableDepth; d > depth; d-- {
		if _, ok := p.tables[d]; ok {
			p.finishTableDepth(d)
		}
	}
}

// finishTableCell finishes the cell at the current depth (first finishing
// deeper nested tables attached to that cell).
func (p *parser) finishTableCell() {
	d := p.activeDepth()
	p.finishDeeper(d)
	p.tableBuilder(d).finishCell(p)
}

// finishTableRow finishes the row at the current depth (first finishing deeper
// nested tables attached to the current cell of that row).
func (p *parser) finishTableRow() {
	d := p.activeDepth()
	p.finishDeeper(d)
	p.tableBuilder(d).finishRow(p, d)
}

// finishCell finishes the current table cell.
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
		// First find the merged first cell (several placeholder cells may
		// precede it), accumulate the span and add zero-value placeholders.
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

// finishRow finishes the current table row and computes vertical merge spans
// on the fly from \clvmgf/\clvmrg.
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

// pictCapture is the \pict target capture state: the type comes from
// \pngblip etc. or from the data signature, and data comes from hex text or
// \binN raw bytes.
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

// finishPictIfDepth commits the picture when the pict group closes and attaches
// it to the current paragraph.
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

// detectPictType infers the extension and MIME of an undeclared picture type
// from its file magic bytes.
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

// rtfHyperlinkRe matches the RTF HYPERLINK field instruction form used by
// DocVortex.
var rtfHyperlinkRe = regexp.MustCompile(`(?i)\bHYPERLINK\b(\s+\\l)?\s+(?:"([^"]*)"|(\S+))`)

// parseRTFHyperlink parses the link target from a \fldinst instruction (the \l
// switch means an in-page anchor).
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

// charsetCodepage maps RTF \fcharsetN to a Windows codepage (0 means
// unspecified).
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

// codepageLabel maps a codepage to an encoding label recognized by htmlindex.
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
