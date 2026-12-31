package doc

import "context"
import (
	"encoding/binary"
	"sort"
	"strings"
)

// walkSprms sequentially walks sprms in a Word binary grpprl ([MS-DOC] 2.2.4.1):
// 2-byte opcode + operand length determined by spra (top 3 bits); spra=6 is
// variable-length (first byte + 1; sprmTDefTable 0xD608 uses the first 2 bytes + 1).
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
		default: // spra == 6: variable length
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

// tableCellFmt holds horizontal/vertical merge flags for a TDefTable cell.
type tableCellFmt struct {
	horizontalFirst    bool
	horizontalContinue bool
	verticalFirst      bool
	verticalContinue   bool
}

// rowTableFormat holds table-row properties from PAPX (sprmTDefTable and header flag).
type rowTableFormat struct {
	boundaries []int
	cells      []tableCellFmt
	header     bool
}

// parseTDefTable parses the sprmTDefTable operand: after the 2-byte length
// prefix come the column count, column boundary array (i16), and 20-byte
// per-cell properties (first u16 is the merge flags).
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

// applyPapxSprms applies paragraph properties from a PAPX grpprl (bytes after istd) to run.
func applyPapxSprms(grpprl []byte, run *papxRun) {
	walkSprms(grpprl, func(op uint16, operand []byte) {
		switch op {
		case 0x2416: // sprmPFInTable
			if len(operand) > 0 {
				run.inTable = operand[0] != 0
			}
		case 0x2417: // sprmPFTtp (row-end mark)
			if len(operand) > 0 {
				run.rowMark = operand[0] != 0
			}
		case 0x2640: // sprmPOutLvl (0-based outline level; 9 = body text)
			if len(operand) > 0 {
				run.outlineSet = true
				if operand[0] < 9 {
					run.outline = int(operand[0])
				} else {
					run.outline = -1
				}
			}
		case 0x8409: // sprmPJc (justification; low 3 bits, 0-3 = left/center/right/both)
			if len(operand) > 0 {
				run.jcSet = true
				jc := int(operand[0]) & 0x07
				if jc <= 3 {
					run.jc = jc
				} else {
					run.jc = -1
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
		case 0xD62B: // sprmTCellMerge (sets vertical merge flag of a specific cell)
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

// fibPair reads pair idx (fc, lcb) from FIB FibRgFcLcb97; FibRgFcLcb97 starts
// at 0x9A (FibBase 32 + csw/rgw 30 + cslw/rglw 90 + cbRgFcLcb 2).
func fibPair(wordDoc []byte, idx int) (int, int) {
	off := 0x9A + idx*8
	if off < 0 || off+8 > len(wordDoc) {
		return 0, 0
	}
	return int(binary.LittleEndian.Uint32(wordDoc[off:])), int(binary.LittleEndian.Uint32(wordDoc[off+4:]))
}

// docJCToken maps a sprmPJc justification value to its OOXML w:jc token
// ("" when undeclared; values 4+ without an IR equivalent are dropped).
func docJCToken(jc int) string {
	switch jc {
	case 0:
		return "left"
	case 1:
		return "center"
	case 2:
		return "right"
	case 3:
		return "both"
	}
	return ""
}

// para is a scanned paragraph and its paragraph properties.
type para struct {
	text       string
	cpStart    int
	level      int
	bold       bool
	italic     bool
	jc         int // PAPX sprmPJc justification: -1 undeclared, 0-3 left/center/right/both
	list       *ListInfo
	links      []string
	images     []Image
	inTable    bool
	tableDepth int
	rowMark    bool
	cellMark   bool
	tfmt       *rowTableFormat
}

// charProps holds character properties parsed from CHPX (a visible-set subset
// aligned with DocVortex apply_character_sprms).
type charProps struct {
	bold            bool
	italic          bool
	hidden          bool
	deleted         bool
	picOffset       int  // sprmCPicLocation: PICF offset in the Data stream
	hasPic          bool // whether sprmCPicLocation was set
	rmark           bool // sprmCFRMark: run was revision-inserted (some writers omit the toggle)
	rmarkAuthor     int  // sprmCIbstRMark: author index into SttbfRMark
	rmarkAuthorSeen bool
	rmarkDTTM       uint32 // sprmCDttmRMark: packed revision date
	rmarkDTTMSeen   bool
	delAuthor       int // sprmCIbstRMarkDel: deleting author index
	delAuthorSeen   bool
	delDTTM         uint32 // sprmCDttmRMarkDel: packed deletion date
	delDTTMSeen     bool
}

// charRun is an FC range and its character properties in a CHPX FKP.
type charRun struct {
	fcStart, fcEnd int
	props          charProps
}

// chpxToggle interprets a Word ToggleOperand (0 off, 1 on, 0x80 inherit base,
// 0x81 invert); the base is false when no character style is inherited.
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
		case 0x0800: // sprmCFRMarkDel (revision-deleted)
			p.deleted = chpxToggle(operand[0])
		case 0x0042: // sprmCFRMark (revision-inserted)
			p.rmark = chpxToggle(operand[0])
		case 0x4804: // sprmCIbstRMark (inserting author index into SttbfRMark)
			if len(operand) >= 2 {
				p.rmarkAuthor = int(binary.LittleEndian.Uint16(operand))
				p.rmarkAuthorSeen = true
			}
		case 0x6805: // sprmCDttmRMark (packed insertion date)
			if len(operand) >= 4 {
				p.rmarkDTTM = binary.LittleEndian.Uint32(operand)
				p.rmarkDTTMSeen = true
			}
		case 0x4863: // sprmCIbstRMarkDel (deleting author index)
			if len(operand) >= 2 {
				p.delAuthor = int(binary.LittleEndian.Uint16(operand))
				p.delAuthorSeen = true
			}
		case 0x6864: // sprmCDttmRMarkDel (packed deletion date)
			if len(operand) >= 4 {
				p.delDTTM = binary.LittleEndian.Uint32(operand)
				p.delDTTMSeen = true
			}
		case 0x083C: // sprmCFVanish (hidden text)
			p.hidden = chpxToggle(operand[0])
		case 0x6A03: // sprmCPicLocation (inline picture offset in Data stream)
			if len(operand) >= 4 {
				p.picOffset = int(binary.LittleEndian.Uint32(operand))
				p.hasPic = true
			}
		}
	})
	return p
}

// parseChpxRuns parses CHPX FKP pages referenced by PlcfBteChpx (FIB pair 12):
// count at page end, first (count+1) u32 FC boundaries, then count u8 offsets
// (*2 points to [length byte][grpprl]).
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

// docField is a Word field being parsed: before inResult is the instruction
// area; HYPERLINK fields resolve the target at the separator and bind it to
// the paragraph containing the field result.
type docField struct {
	instr    strings.Builder
	inResult bool
	link     string
}

// scanParas parses paragraphs in the given CP range: handles field codes
// (skip instructions, keep only results; HYPERLINK fields extract link
// targets), paragraph/line/page/cell marks, and special characters, and
// resolves heading, list, and table properties from PAPX and the style chain.
// When main is false all property lookups are skipped (footnote/header/footer
// stories only extract text).
// scanParas walks the raw text and emits paragraphs; ctx may be nil. On
// cancellation it returns the paragraphs scanned so far — the caller must
// check ctx before using the result.
func scanParas(ctx context.Context, raw string, pieces []piece, runs []papxRun, charRuns []charRun, styleLevels map[int]int, styleProps map[int]papxRun, startCP, endCP int, lists *listTables, main bool, data []byte) []para {
	var out []para
	_ = scanParasEach(ctx, raw, pieces, runs, charRuns, styleLevels, styleProps, startCP, endCP, lists, main, data, func(p para) error {
		out = append(out, p)
		return nil
	})
	return out
}

// scanParasEach is scanParas with a per-paragraph callback; a callback error
// stops the scan and is returned unchanged (cancellation returns ctx.Err()).
func scanParasEach(ctx context.Context, raw string, pieces []piece, runs []papxRun, charRuns []charRun, styleLevels map[int]int, styleProps map[int]papxRun, startCP, endCP int, lists *listTables, main bool, data []byte, emit func(para) error) error {
	var (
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
	finish := func(term rune) error {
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
		// Style-chain properties form the base; explicit paragraph PAPX properties override (outline/list).
		merged := papxRun{outline: -1}
		if main {
			if base, ok := styleProps[istd]; ok {
				merged.outline = base.outline
				merged.ilfo = base.ilfo
				merged.ilvl = base.ilvl
				merged.tableDepth = base.tableDepth
				if base.jcSet {
					merged.jc, merged.jcSet = base.jc, true
				}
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
				if prop.jcSet {
					merged.jc, merged.jcSet = prop.jc, true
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
			p.jc = merged.jc
		}
		// Top-level cells end with 0x07; cell paragraphs of nested tables (inner
		// cell) are marked by sprmPFInnerTableCell, and the paragraph text itself
		// is the cell content (aligned with DocVortex).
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
				return emit(p)
			}
			return nil
		}
		if merged.ilfo != 0 && lists != nil && (text != "" || p.inTable) {
			p.list = lists.info(merged.ilfo, merged.ilvl)
		}
		if text != "" || p.inTable || len(p.images) > 0 {
			return emit(p)
		}
		return nil
	}
	ticks := 0
	for _, r := range raw {
		if ctx != nil {
			if ticks++; ticks&65535 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
		}
		step := 1
		if r > 0xFFFF {
			step = 2 // supplementary-plane characters occupy two UTF-16 code units in Word CP space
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
		case 0x13: // field begin
			fields = append(fields, &docField{})
		case 0x14: // field separator -> enter field result and parse instruction
			if n := len(fields); n > 0 {
				f := fields[n-1]
				f.inResult = true
				f.link = fieldHyperlinkTarget(f.instr.String())
			}
		case 0x15: // field end: bind HYPERLINK target to current paragraph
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
		case 0x0D, 0x0C, 0x07: // paragraph / page break / cell and row marks: end paragraph
			if err := finish(r); err != nil {
				return err
			}
			cp = nextCP
			paraStart = cp
			continue
		case 0x0B: // soft line break
			if instrActive() {
				fields[len(fields)-1].instr.WriteByte(' ')
			} else if !skip() {
				if cp0 := charAt(cp); !cp0.hidden && !cp0.deleted {
					cur.WriteByte('\n')
				}
			}
		case 0x09: // tab
			if instrActive() {
				fields[len(fields)-1].instr.WriteByte(' ')
			} else if !skip() {
				if cp0 := charAt(cp); !cp0.hidden && !cp0.deleted {
					cur.WriteByte('\t')
				}
			}
		case 0x1E: // non-breaking hyphen
			if !skip() {
				if cp0 := charAt(cp); !cp0.hidden && !cp0.deleted {
					cur.WriteByte('-')
				}
			}
		case 0x01: // graphic/inline-picture placeholder: decode via CHPX sprmCPicLocation
			if !skip() && main && data != nil {
				cp0 := charAt(cp)
				if cp0.hasPic && !cp0.hidden && !cp0.deleted {
					if img, ok := inlinePicture(data, cp0.picOffset); ok {
						curImages = append(curImages, img)
					}
				}
			}
		case 0x1F, 0x02, 0x05, 0x08: // optional hyphen / footnote ref / annotation
			// discard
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
		if err := finish(0); err != nil {
			return err
		}
	}
	return nil
}

// fieldHyperlinkTarget parses the link target (URL and optional \l bookmark)
// from a HYPERLINK field instruction, aligned with DocVortex
// fields.hyperlink_target's lenient tokenization.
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

// tokenizeFieldInstruction tokenizes by quoted strings / backslash switches / whitespace.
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

// unquoteFieldToken strips surrounding quotes and decodes \" and \\ escapes.
func unquoteFieldToken(tok string) string {
	if len(tok) >= 2 && tok[0] == '"' && tok[len(tok)-1] == '"' {
		tok = tok[1 : len(tok)-1]
	}
	return strings.ReplaceAll(strings.ReplaceAll(tok, `\"`, `"`), `\\`, `\`)
}

// rawCellContent is cell content: paragraph list and nested tables (greater tableDepth).
type rawCellContent struct {
	paras  []para
	nested []Table
}

// rawTableRow is one row of cells before unifying column boundaries across the table.
type rawTableRow struct {
	cells  []rawCellContent
	format *rowTableFormat
}

// buildMainBlocks assembles main-document paragraphs into blocks: table
// paragraphs recursively collapse into tables by tableDepth (deeper depths are
// nested tables inside cells), others become paragraphs; images (inline in
// paragraphs and floating anchored by CP) attach to the corresponding block,
// with in-table images attached to the table block.
func buildMainBlocks(paras []para, floating []positionedImage) []Block {
	var blocks []Block
	var parasCP []int // parallel to blocks: starting CP of non-table blocks (-1 for table blocks)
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
			Align: docJCToken(p.jc),
		})
		parasCP = append(parasCP, p.cpStart)
		i++
	}
	// Floating images attach to the nearest preceding text block by anchor CP;
	// if none, the first text block; if there are no text blocks, append an
	// image-only block.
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

// parseDocTable recursively assembles a table from paras[start:] at the given
// tableDepth: deeper-depth table paragraphs become nested tables in the
// current cell (aligned with DocVortex _parse_table). Returns the table and
// the next unconsumed paragraph index; table images are collected into images.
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

// joinCellParas joins multiple paragraph texts in a cell with newlines.
func joinCellParas(ps []para) string {
	var parts []string
	for _, p := range ps {
		if p.text != "" {
			parts = append(parts, p.text)
		}
	}
	return strings.Join(parts, "\n")
}

// buildTable unifies raw table rows into a logical grid using TDefTable column
// boundaries: horizontal/vertical merges become spans, and span-covered
// positions keep zero-value placeholders (cell index = column index, consistent
// with the ODF/RTF/DOCX grid convention).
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
	// Degenerate table with missing in-row boundaries: width is the max cell count.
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

// headerStoryRanges reads the PlcfHdd (FIB pair 11) CP array and splits it
// into relative ranges for each header/footer story (index alignment kept;
// empty ranges retained).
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

// headerFooterTexts groups header/footer story paragraphs by story type: the
// first 6 PlcfHdd entries are reserved, then 6 per section (0/1/4 headers, 2/3/5 footers).
func headerFooterTexts(ctx context.Context, raw string, pieces []piece, wordDoc, table []byte, base, ccpHdd int) (headers, footers []string) {
	ranges := headerStoryRanges(wordDoc, table)
	if len(ranges) == 0 {
		for _, p := range scanParas(ctx, raw, pieces, nil, nil, nil, nil, base, base+ccpHdd, nil, false, nil) {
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
		for _, p := range scanParas(ctx, raw, pieces, nil, nil, nil, nil, base+start, base+end, nil, false, nil) {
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

// noteTexts extracts each note's text by the CP boundaries of the footnote/endnote
// text PLC (pairIdx: 3=PlcffndTxt, 47=PlcfendTxt); if boundaries are missing,
// falls back to emitting the whole story paragraph by paragraph.
func noteTexts(ctx context.Context, raw string, pieces []piece, wordDoc, table []byte, pairIdx int, base, storyLen int) []string {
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
			for _, p := range scanParas(ctx, raw, pieces, nil, nil, nil, nil, base+start, base+end, nil, false, nil) {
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
		for _, p := range scanParas(ctx, raw, pieces, nil, nil, nil, nil, base, base+storyLen, nil, false, nil) {
			if p.text != "" {
				out = append(out, p.text)
			}
		}
	}
	return out
}
