// Package doc parses the WordDocument stream of Word 97-2003 binary documents
// ([MS-DOC]): FIB + piece table (CLX/PlcPcd) reconstruct main-document text,
// handling field codes and special characters.
package doc

import (
	"context"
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

// Block is a parsed paragraph or table: Text is the body text, Level is the
// heading level (0 body, 1-9 heading), Bold/Italic are uniform paragraph
// character styles, List non-nil marks a list item, Links lists HYPERLINK
// field targets, and Table non-nil marks a table block.
type Block struct {
	Text   string
	Level  int
	Bold   bool
	Italic bool
	Align  string // raw w:jc token from PAPX sprmPJc ("" when undeclared)
	List   *ListInfo
	Links  []string
	Images []Image
	Table  *Table
}

// ListInfo is numbering info for a list item. Marker is the visible label
// text (e.g. "1."), empty for bullet lists.
type ListInfo struct {
	Ordered bool
	Level   int
	Marker  string
}

// Cell is a table cell (grid convention: row index is column index, span-covered
// positions are zero-value placeholders); Nested holds nested tables inside the
// cell (table paragraphs with greater tableDepth).
type Cell struct {
	Text    string
	RowSpan int
	ColSpan int
	Header  bool
	Nested  []Table
}

// Table is the logical grid of a table block.
type Table struct {
	Rows [][]Cell
}

// Result is the parsed DOC document: main-document blocks plus header/footer/footnote text.
type Result struct {
	Blocks    []Block
	Headers   []string
	Footers   []string
	Footnotes []string
	// Revisions lists tracked-change regions of the main text (insertion and
	// deletion spans with author/date from SttbfRMark); empty when the
	// document has no tracked changes.
	Revisions []RevisionSpan
}

// Parse parses the WordDocument, table stream (0Table/1Table), and Data stream
// (images), returning results with heading levels, lists, tables, images,
// headers/footers, and footnotes.
func Parse(wordDoc, table, data []byte) (*Result, error) {
	return ParseCtx(nil, wordDoc, table, data)
}

// ParseCtx is Parse with cooperative cancellation: ctx may be nil. The
// character-level paragraph scan (the dominant pass on large documents) polls
// ctx every 64k characters; a cancel never yields a truncated Result — it
// returns an error.
func ParseCtx(ctx context.Context, wordDoc, table, data []byte) (*Result, error) {
	s, err := setupParse(wordDoc, table, data)
	if err != nil {
		return nil, err
	}
	mainParas := scanParas(ctx, s.raw, s.pieces, s.runs, s.charRuns, s.styleLevels, s.styleProps, 0, s.ccpText, s.lists, true, s.data)
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	res := &Result{Blocks: buildMainBlocks(mainParas, floatingPictures(wordDoc, table))}
	s.fillMeta(ctx, res)
	return res, nil
}

// parsedSetup is the document structure parsed before the paragraph scan
// (shared by ParseCtx and Streamer).
type parsedSetup struct {
	wordDoc, table, data []byte
	raw                  string
	pieces               []piece
	runs                 []papxRun
	charRuns             []charRun
	styleLevels          map[int]int
	styleProps           map[int]papxRun
	lists                *listTables
	ccpText              int
	ccpFtn, ccpHdd       int
	ccpMcr, ccpAtn       int
	ccpEdn               int
}

func setupParse(wordDoc, table, data []byte) (*parsedSetup, error) {
	if len(wordDoc) < 0x1AA {
		return nil, errors.New("doc: WordDocument stream too short")
	}
	if wIdent := binary.LittleEndian.Uint16(wordDoc); wIdent != 0xA5EC && wIdent != 0xA5DC {
		return nil, fmt.Errorf("doc: invalid FIB identifier 0x%04X", wIdent)
	}
	if flags := binary.LittleEndian.Uint16(wordDoc[0x0A:]); flags&0x0100 != 0 {
		return nil, errors.New("doc: encrypted documents not supported yet")
	}
	s := &parsedSetup{wordDoc: wordDoc, table: table, data: data}
	s.ccpText = int(binary.LittleEndian.Uint32(wordDoc[0x4C:]))
	s.ccpFtn = int(binary.LittleEndian.Uint32(wordDoc[0x50:]))
	s.ccpHdd = int(binary.LittleEndian.Uint32(wordDoc[0x54:]))
	s.ccpMcr = int(binary.LittleEndian.Uint32(wordDoc[0x58:]))
	s.ccpAtn = int(binary.LittleEndian.Uint32(wordDoc[0x5C:]))
	s.ccpEdn = int(binary.LittleEndian.Uint32(wordDoc[0x60:]))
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
	s.raw, s.pieces = raw, pieces
	defs := parseStyleDefs(wordDoc, table)
	s.styleLevels = resolveStyleLevels(defs)
	s.styleProps = resolveStyleRuns(defs)
	s.runs = parsePapxRuns(wordDoc, table)
	s.charRuns = parseChpxRuns(wordDoc, table)
	s.lists = parseListTables(wordDoc, table)
	return s, nil
}

// fillMeta reads footnotes, endnotes, headers/footers and tracked revisions
// into res.
func (s *parsedSetup) fillMeta(ctx context.Context, res *Result) {
	if s.ccpFtn > 0 {
		res.Footnotes = noteTexts(ctx, s.raw, s.pieces, s.wordDoc, s.table, 3, s.ccpText, s.ccpFtn)
	}
	if s.ccpEdn > 0 {
		endnoteBase := s.ccpText + s.ccpFtn + s.ccpHdd + s.ccpMcr + s.ccpAtn
		if notes := noteTexts(ctx, s.raw, s.pieces, s.wordDoc, s.table, 47, endnoteBase, s.ccpEdn); len(notes) > 0 {
			res.Footnotes = append(res.Footnotes, notes...)
		}
	}
	if s.ccpHdd > 0 {
		base := s.ccpText + s.ccpFtn
		res.Headers, res.Footers = headerFooterTexts(ctx, s.raw, s.pieces, s.wordDoc, s.table, base, s.ccpHdd)
	}
	if fc, lcb := fibPair(s.wordDoc, 51); lcb > 0 && fc >= 0 && fc+lcb <= len(s.table) {
		authors := sttbStrings(s.table[fc : fc+lcb])
		res.Revisions = revisionSpans(s.wordDoc, s.pieces, s.charRuns, s.ccpText, authors)
	}
}

// Streamer parses the main-document paragraph stream incrementally:
// NewStreamer performs the FIB/table/style setup and reads the auxiliary
// story metadata; Run scans paragraphs and calls yield for each body block in
// document order, grouping tables and attaching floating images like
// buildMainBlocks.
type Streamer struct {
	setup    *parsedSetup
	ctx      context.Context
	floating []positionedImage
}

// NewStreamer prepares a streaming parse and returns the auxiliary metadata
// (footnotes, headers/footers, revisions); Blocks stays nil.
func NewStreamer(ctx context.Context, wordDoc, table, data []byte) (*Streamer, *Result, error) {
	s, err := setupParse(wordDoc, table, data)
	if err != nil {
		return nil, nil, err
	}
	meta := &Result{}
	s.fillMeta(ctx, meta)
	if ctx != nil && ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	return &Streamer{setup: s, ctx: ctx, floating: floatingPictures(wordDoc, table)}, meta, nil
}

// Run scans the main-document paragraphs and yields blocks in document order.
func (st *Streamer) Run(yield func(Block) error) error {
	b := &docBlockBuilder{floating: st.floating, assigned: make([]bool, len(st.floating)), yield: yield}
	err := scanParasEach(st.ctx, st.setup.raw, st.setup.pieces, st.setup.runs, st.setup.charRuns, st.setup.styleLevels, st.setup.styleProps, 0, st.setup.ccpText, st.setup.lists, true, st.setup.data, b.addPara)
	if err != nil {
		return err
	}
	if st.ctx != nil && st.ctx.Err() != nil {
		return st.ctx.Err()
	}
	return b.finish()
}

// StreamSimple parses a Word 6/95 body stream incrementally (one text block per
// paragraph).
func StreamSimple(ctx context.Context, wordDoc []byte, yield func(Block) error) error {
	if len(wordDoc) < 0x20 {
		return errors.New("doc: WordDocument stream too short")
	}
	fcMin := int(binary.LittleEndian.Uint32(wordDoc[0x18:]))
	fcMac := int(binary.LittleEndian.Uint32(wordDoc[0x1C:]))
	if fcMin < 0 || fcMac < fcMin || fcMac > len(wordDoc) {
		return fmt.Errorf("doc: invalid Word 6 text range (fcMin=%d fcMac=%d)", fcMin, fcMac)
	}
	lid := int(binary.LittleEndian.Uint16(wordDoc[6:]))
	raw := decodeLegacyBytes(wordDoc[fcMin:fcMac], lid)
	return scanParasEach(ctx, raw, nil, nil, nil, nil, nil, 0, len(raw)+1, nil, false, nil, func(p para) error {
		return yield(Block{Text: p.text})
	})
}

// docBlockBuilder assembles streamed paragraphs into blocks, buffering one
// table at a time; when floating pictures exist it keeps the previous
// non-table block pending until the next block's CP bounds its image anchors
// (matching buildMainBlocks' nearest-preceding-CP assignment).
type docBlockBuilder struct {
	floating []positionedImage
	assigned []bool
	yield    func(Block) error
	table    []para
	pending  *Block
	queued   []Block
}

func (b *docBlockBuilder) addPara(p para) error {
	if p.inTable && p.tableDepth > 0 {
		b.table = append(b.table, p)
		return nil
	}
	if len(b.table) > 0 {
		if err := b.flushTable(); err != nil {
			return err
		}
	}
	if p.text == "" && len(p.images) == 0 {
		return nil
	}
	blk := Block{
		Text: p.text, Level: p.level, Bold: p.bold, Italic: p.italic,
		List: p.list, Links: append([]string(nil), p.links...),
		Images: append([]Image(nil), p.images...),
		Align:  docJCToken(p.jc),
	}
	return b.addBlock(blk, p.cpStart, true)
}

func (b *docBlockBuilder) flushTable() error {
	if len(b.table) == 0 {
		return nil
	}
	buf := b.table
	b.table = nil
	var imgs []Image
	tbl, _ := parseDocTable(buf, 0, 1, &imgs)
	if tbl == nil {
		return nil
	}
	return b.addBlock(Block{Table: tbl, Images: imgs}, -1, false)
}

// addBlock routes one finished block either directly (no floating pictures) or
// through the pending queue that carries floating image anchors.
func (b *docBlockBuilder) addBlock(blk Block, cp int, isTarget bool) error {
	if len(b.floating) == 0 {
		return b.yield(blk)
	}
	if !isTarget {
		if b.pending != nil {
			b.queued = append(b.queued, blk)
			return nil
		}
		return b.yield(blk)
	}
	if b.pending == nil {
		b.pending = &blk
		return nil
	}
	if err := b.finalizePending(false, cp); err != nil {
		return err
	}
	if err := b.emitPending(); err != nil {
		return err
	}
	b.pending = &blk
	return nil
}

// finalizePending attaches the unassigned floating pictures targeting the
// pending block: with final all remaining anchors; otherwise anchors cp < limit.
func (b *docBlockBuilder) finalizePending(final bool, limit int) error {
	if b.pending == nil {
		return nil
	}
	for i := range b.floating {
		if b.assigned[i] {
			continue
		}
		if final || b.floating[i].cp < limit {
			b.pending.Images = append(b.pending.Images, b.floating[i].img)
			b.assigned[i] = true
		}
	}
	return nil
}

func (b *docBlockBuilder) emitPending() error {
	if b.pending == nil {
		return nil
	}
	blk := *b.pending
	b.pending = nil
	if err := b.yield(blk); err != nil {
		return err
	}
	for len(b.queued) > 0 {
		q := b.queued[0]
		b.queued = b.queued[1:]
		if err := b.yield(q); err != nil {
			return err
		}
	}
	return nil
}

func (b *docBlockBuilder) finish() error {
	if len(b.table) > 0 {
		if err := b.flushTable(); err != nil {
			return err
		}
	}
	if b.pending != nil {
		if err := b.finalizePending(true, 0); err != nil {
			return err
		}
		return b.emitPending()
	}
	if len(b.floating) > 0 {
		for i := range b.floating {
			if b.assigned[i] {
				continue
			}
			b.assigned[i] = true
			if err := b.yield(Block{Images: []Image{b.floating[i].img}}); err != nil {
				return err
			}
		}
	}
	return nil
}

// ParseSimple parses Word 6/95 documents (no 0Table/1Table stream): the body
// sits directly in the WordDocument stream at fcMin..fcMac (single-byte
// characters), decoded using the code page selected by lid.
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
	for _, p := range scanParas(nil, raw, nil, nil, nil, nil, nil, 0, len(raw)+1, nil, false, nil) {
		blocks = append(blocks, Block{Text: p.text})
	}
	return &Result{Blocks: blocks}, nil
}

// piece is a main-document piece: CP range and starting FC in WordDocument.
type piece struct {
	cpStart, cpEnd int
	fc             int
	compressed     bool
}

// pieceTableText parses CLX and concatenates main-document text within the CP
// range, also returning the piece mapping.
func pieceTableText(wordDoc, clx []byte, totalCP int) (string, []piece, error) {
	pos := 0
	for pos < len(clx) {
		switch clx[pos] {
		case 0x01: // Prc: skip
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

// cpToFC maps a main-document CP to an FC in WordDocument.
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

// styleDef holds key fields of an STSH style definition.
type styleDef struct {
	name   string
	sti    int    // built-in style index (1-9 = Heading 1-9, 15 = Title)
	base   int    // base style istd (0xFFF = none)
	grpprl []byte // paragraph style UPX[0] properties (after istd)
}

// parseStyleDefs parses the style sheet (STSH) into istd -> style definitions.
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
		kind := info2 & 0x000F // 1 = paragraph style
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
		// UPX array: the first entry (paragraph style) is PAPX (2-byte istd + sprms).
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

// resolveStyleLevels maps style definitions to istd -> heading level (1-9;
// 0 = not a heading), preferring the style's own sti/name, then inheriting
// along the base-style chain.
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
		} else if d.sti == 15 { // built-in Title style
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

// resolveStyleRuns resolves paragraph style UPX properties (outline level /
// list index and level) along the based-on chain, as the base for paragraph
// PAPX (aligned with DocVortex Stylesheet).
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

// papxRun is a character range and its paragraph properties in a PAPX FKP:
// style index plus table/list/outline properties parsed from grpprl. The Set
// fields distinguish explicit settings from defaults for merging style
// inheritance and paragraph overrides.
type papxRun struct {
	fcStart, fcEnd int
	istd           int
	outline        int // sprmPOutLvl: 0-based outline level, -1 unset
	outlineSet     bool
	ilfo           int // sprmPIlfo: list index (0 = none)
	ilfoSet        bool
	ilvl           int // sprmPIlvl: list level (0-based)
	ilvlSet        bool
	jc             int // sprmPJc: -1 undeclared, 0-3 left/center/right/both
	jcSet          bool
	inTable        bool
	rowMark        bool // fTtp (row-end mark paragraph)
	innerCell      bool
	innerRow       bool
	tableDepth     int
	tableHeader    bool
	tfmt           *rowTableFormat
}

// parsePapxRuns parses PAPX FKP pages referenced by PlcfBtePapx into FC ranges -> istd.
func parsePapxRuns(wordDoc, table []byte) []papxRun {
	if len(wordDoc) < 0x10A {
		return nil
	}
	// FIB FibRgFcLcb97 pair 13: fcPlcfBtePapx / lcbPlcfBtePapx.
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

// decodeLegacyBytes decodes the body using the ANSI code page selected by the
// Word 6/95 language ID lid.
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

// win1252Rune maps a compressed 8-bit piece byte to Unicode (Windows-1252).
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
