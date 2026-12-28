package ppt

// PPT text style and structure parsing (compare DocVortex ppt/style_text.py and parser.py):
// StyleTextPropAtom (paragraph depth/bullet + character bold/italic/underline/strike/baseline)
// and TextMasterStyleAtom (per-level master defaults), plus in-text hyperlinks and list semantics.

import (
	"encoding/binary"
	"strings"
	"unicode"

	"github.com/3th1nk/owl/internal/officeart"
)

// Additional record type constants.
const (
	recSlideAtom               = 0x03EF
	recMainMaster              = 0x03F8
	recOutlineTextRefAtom      = 0x0F9E
	recStyleTextPropAtom       = 0x0FA1
	recTextMasterStyleAtom     = 0x0FA3
	recOEPlaceholderAtom       = 0x0BC3
	recExternalHyperlink       = 0x0FD7
	recExternalHyperlinkAtom   = 0x0FD3
	recCString                 = 0x0FBA
	recTextInteractiveInfoAtom = 0x0FDF
	recInteractiveInfo         = 0x0FF2
	recInteractiveInfoAtom     = 0x0FF3
)

// paragraphRun holds paragraph properties for a UTF-16 text range.
type paragraphRun struct {
	count   int
	depth   int
	bullet  *bool
	ordered *bool
	align   int // -1 undeclared; 0 left, 1 center, 2 right, 3 justify
	start   int
}

// characterRun holds character properties for a UTF-16 text range (nil means not explicitly set).
type characterRun struct {
	count     int
	bold      *bool
	italic    *bool
	underline *bool
	strike    *bool
	baseline  *int
	pp9rt     int
}

// masterLevel holds inheritable defaults for a master indent level.
type masterLevel struct {
	bullet    *bool
	bold      *bool
	italic    *bool
	underline *bool
	baseline  *int
	align     int // -1 undeclared; 0 left, 1 center, 2 right, 3 justify
}

// styleRuns holds paragraph and character property sequences for one text shape.
type styleRuns struct {
	paragraphs []paragraphRun
	characters []characterRun
}

func getU16At(b []byte, pos int) (uint16, bool) {
	if pos < 0 || pos+2 > len(b) {
		return 0, false
	}
	return binary.LittleEndian.Uint16(b[pos:]), true
}

func getI16At(b []byte, pos int) (int, bool) {
	v, ok := getU16At(b, pos)
	return int(int16(v)), ok
}

func getU32At(b []byte, pos int) (uint32, bool) {
	if pos < 0 || pos+4 > len(b) {
		return 0, false
	}
	return binary.LittleEndian.Uint32(b[pos:]), true
}

func boolPtr(v bool) *bool { return &v }
func intPtr(v int) *int    { return &v }

// pptAlignToken maps a TextPFException alignment value to its OOXML a:pPr
// token ("" when undeclared; distributed/thai/kashida are unmapped).
func pptAlignToken(v int) string {
	switch v {
	case 0:
		return "l"
	case 1:
		return "ctr"
	case 2:
		return "r"
	case 3:
		return "just"
	}
	return ""
}

// parseParagraphException parses TextPFException, returning the explicit
// bullet state, the alignment value (0 left / 1 center / 2 right / 3 justify;
// -1 undeclared or unmapped) and the next offset.
func parseParagraphException(body []byte, pos int) (*bool, int, int, bool) {
	mask, ok := getU32At(body, pos)
	if !ok {
		return nil, -1, pos, false
	}
	pos += 4
	var bullet *bool
	align := -1
	if mask&0x000F != 0 {
		flags, ok := getU16At(body, pos)
		if !ok {
			return nil, -1, pos, false
		}
		if mask&0x0001 != 0 {
			bullet = boolPtr(flags&0x0001 != 0)
		}
		pos += 2
	}
	// bullet.char(2) bullet.font(2) bullet.size(2) bullet.color(4) -- order per
	// [MS-PPT] 2.9.20 TextPFException (POI TextPropCollection).
	for _, f := range []struct {
		mask uint32
		size int
	}{{0x0080, 2}, {0x0010, 2}, {0x0040, 2}, {0x0020, 4}} {
		if mask&f.mask != 0 {
			pos += f.size
		}
	}
	if mask&0x0800 != 0 {
		v, ok := getU16At(body, pos)
		if !ok {
			return nil, -1, pos, false
		}
		if v <= 3 {
			align = int(v) // 0 left, 1 center, 2 right, 3 justify; 4+ unmapped
		}
		pos += 2
	}
	for _, f := range []struct {
		mask uint32
		size int
	}{{0x1000, 2}, {0x2000, 2}, {0x4000, 2}, {0x0100, 2}, {0x0400, 2}, {0x8000, 2}} {
		if mask&f.mask != 0 {
			pos += f.size
		}
	}
	if mask&0x00100000 != 0 {
		tabCount, ok := getU16At(body, pos)
		if !ok {
			return nil, -1, pos, false
		}
		pos += 2 + int(tabCount)*4
	}
	if mask&0x00010000 != 0 {
		pos += 2
	}
	if mask&0x000E0000 != 0 {
		pos += 2
	}
	if mask&0x00200000 != 0 {
		pos += 2
	}
	if pos > len(body) {
		return nil, -1, pos, false
	}
	return bullet, align, pos, true
}

// parseCharacterException parses TextCFException, preserving the tri-state value of each inheritable property.
func parseCharacterException(body []byte, pos int) (characterRun, int, bool) {
	var cr characterRun
	mask, ok := getU32At(body, pos)
	if !ok {
		return cr, pos, false
	}
	pos += 4
	if mask&0xFFFF != 0 {
		flags, ok := getU16At(body, pos)
		if !ok {
			return cr, pos, false
		}
		if mask&0x0001 != 0 {
			cr.bold = boolPtr(flags&0x0001 != 0)
		}
		if mask&0x0002 != 0 {
			cr.italic = boolPtr(flags&0x0002 != 0)
		}
		if mask&0x0004 != 0 {
			cr.underline = boolPtr(flags&0x0004 != 0)
		}
		if mask&0x0100 != 0 {
			cr.strike = boolPtr(flags&0x0100 != 0)
		}
		cr.pp9rt = int((flags >> 10) & 0xF)
		pos += 2
	}
	for _, m := range []uint32{0x00010000, 0x00200000, 0x00400000, 0x00800000} {
		if mask&m != 0 {
			pos += 2
		}
	}
	if mask&0x00020000 != 0 {
		pos += 2
	}
	if mask&0x00040000 != 0 {
		pos += 4
	}
	if mask&0x00080000 != 0 {
		v, ok := getI16At(body, pos)
		if !ok {
			return cr, pos, false
		}
		cr.baseline = intPtr(v)
		pos += 2
	}
	if pos > len(body) {
		return cr, pos, false
	}
	return cr, pos, true
}

// parseStyleText parses a StyleTextPropAtom using UTF-16 unit lengths.
func parseStyleText(body []byte, textUTF16Len int) styleRuns {
	var runs styleRuns
	pos := 0
	covered := 0
	for covered <= textUTF16Len {
		count, ok1 := getU32At(body, pos)
		depth, ok2 := getU16At(body, pos+4)
		if !ok1 || !ok2 {
			break
		}
		pos += 6
		bullet, align, np, ok := parseParagraphException(body, pos)
		if !ok {
			return runs
		}
		pos = np
		d := int(depth)
		if d > 8 {
			d = 8
		}
		runs.paragraphs = append(runs.paragraphs, paragraphRun{count: int(count), depth: d, bullet: bullet, align: align})
		covered += int(count)
		if count == 0 {
			break
		}
	}
	covered = 0
	for covered <= textUTF16Len {
		count, ok := getU32At(body, pos)
		if !ok {
			break
		}
		pos += 4
		cr, np, ok := parseCharacterException(body, pos)
		if !ok {
			break
		}
		pos = np
		cr.count = int(count)
		runs.characters = append(runs.characters, cr)
		covered += int(count)
		if count == 0 {
			break
		}
	}
	return runs
}

// parseMasterStyle parses per-level default character and list properties of TextMasterStyleAtom.
func parseMasterStyle(body []byte, instance int) []masterLevel {
	levelCount, ok := getU16At(body, 0)
	if !ok {
		return nil
	}
	pos := 2
	n := int(levelCount)
	if n > 10 {
		n = 10
	}
	var out []masterLevel
	for i := 0; i < n; i++ {
		if instance >= 5 {
			pos += 2
		}
		bullet, align, np, ok := parseParagraphException(body, pos)
		if !ok {
			break
		}
		pos = np
		cr, np2, ok := parseCharacterException(body, pos)
		if !ok {
			break
		}
		pos = np2
		out = append(out, masterLevel{
			bullet: bullet, bold: cr.bold, italic: cr.italic,
			underline: cr.underline, baseline: cr.baseline, align: align,
		})
	}
	return out
}

// masterAt returns master defaults by depth, falling back to the last available level when out of range.
func masterAt(levels []masterLevel, depth int) masterLevel {
	if len(levels) == 0 {
		return masterLevel{}
	}
	if depth < 0 {
		depth = 0
	}
	if depth >= len(levels) {
		depth = len(levels) - 1
	}
	return levels[depth]
}

func paragraphRunAt(runs []paragraphRun, off int) paragraphRun {
	cursor := 0
	for _, r := range runs {
		if cursor <= off && off < cursor+r.count {
			return r
		}
		cursor += r.count
	}
	return paragraphRun{}
}

func characterRunAt(runs []characterRun, off int) characterRun {
	cursor := 0
	for _, r := range runs {
		if cursor <= off && off < cursor+r.count {
			return r
		}
		cursor += r.count
	}
	return characterRun{}
}

// runStyle is the resolved character style (master defaults and hyperlink underline already merged).
type runStyle struct {
	bold, italic, underline, strike bool
	baseline                        int
	link                            string
}

// linkSpan is a hyperlink target over a UTF-16 offset range.
type linkSpan struct {
	start, end int
	target     string
}

func linkAt(spans []linkSpan, off int) string {
	for _, s := range spans {
		if s.start <= off && off < s.end {
			return s.target
		}
	}
	return ""
}

// utf16Width returns the number of UTF-16 code units occupied by s.
func utf16Width(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// numberingStyle is one auto-numbering slot in StyleTextProp9.
type numberingStyle struct {
	enabled *bool
	start   *int
}

// parseStyleText9Numbering parses auto-numbering fields in the StyleTextProp9 array
// (aligned with DocVortex _parse_style_text9_numbering).
func parseStyleText9Numbering(payload []byte) map[int]numberingStyle {
	out := map[int]numberingStyle{}
	pos := 0
	slot := 0
	for pos+12 <= len(payload) && slot < 16 {
		mask, ok := getU32At(payload, pos)
		if !ok || mask&^uint32(0x03800000) != 0 {
			break
		}
		pos += 4
		if mask&0x00800000 != 0 {
			pos += 2
		}
		var enabled *bool
		if mask&0x02000000 != 0 {
			v, ok := getI16At(payload, pos)
			if !ok {
				break
			}
			enabled = boolPtr(v == 1)
			pos += 2
		}
		var start *int
		if mask&0x01000000 != 0 {
			if pos+4 > len(payload) {
				break
			}
			sv := int(binary.LittleEndian.Uint16(payload[pos+2:]))
			if sv < 0 {
				sv = 0
			}
			start = intPtr(sv)
			pos += 4
		}
		cfMask, ok := getU32At(payload, pos)
		if !ok {
			break
		}
		pos += 4
		if cfMask != 0 {
			break
		}
		siMask, ok := getU32At(payload, pos)
		if !ok {
			break
		}
		pos += 4
		for _, e := range []struct {
			bit  uint
			size int
		}{{0, 2}, {1, 2}, {2, 2}, {5, 4}, {6, 2}} {
			if siMask&(1<<e.bit) != 0 {
				pos += e.size
			}
		}
		if siMask&(1<<9) != 0 || pos > len(payload) {
			break
		}
		out[slot] = numberingStyle{enabled: enabled, start: start}
		slot++
	}
	return out
}

const recPP9BinaryTagExt = 0x138A

// shapeNumberingStyles extracts StyleTextProp9 auto-numbering from PP9ShapeBinaryTagExtension.
func shapeNumberingStyles(containerPayload []byte) map[int]numberingStyle {
	var out map[int]numberingStyle
	officeart.Walk(containerPayload, func(r officeart.Record) {
		if out != nil || r.Type != recPP9BinaryTagExt || r.Ver != 0xF {
			return
		}
		var hasMarker bool
		var blob []byte
		for _, c := range officeart.Children(r.Payload) {
			if c.Type == recCString && decodeUTF16LE(c.Payload) == "___PPT9" {
				hasMarker = true
			}
			if c.Type == 0x138B {
				blob = c.Payload
			}
		}
		if !hasMarker || blob == nil {
			return
		}
		atom, ok := officeart.ReadRecord(blob, 0)
		if !ok || atom.Type != 0x0FAC {
			return
		}
		out = parseStyleText9Numbering(atom.Payload)
	})
	return out
}

// buildParagraphBlocks converts text and style runs into paragraph blocks with list/link/style properties.
func buildParagraphBlocks(text string, styles styleRuns, masters []masterLevel, spans []linkSpan, numbering map[int]numberingStyle) []Block {
	var out []Block
	var curRuns []pptRun
	var runText strings.Builder
	var activeStyle runStyle
	hasActive := false
	utf16Off := 0
	paraStart := 0

	flushRun := func() {
		if runText.Len() == 0 || !hasActive {
			runText.Reset()
			return
		}
		curRuns = append(curRuns, pptRun{text: runText.String(), style: activeStyle})
		runText.Reset()
	}
	flushParagraph := func() {
		flushRun()
		ps := paragraphRunAt(styles.paragraphs, paraStart)
		master := masterAt(masters, ps.depth)
		bullet := false
		if ps.bullet != nil {
			bullet = *ps.bullet
		} else if master.bullet != nil {
			bullet = *master.bullet
		}
		ordered := false
		if numbering != nil {
			if st, ok := numbering[characterRunAt(styles.characters, paraStart).pp9rt]; ok && st.enabled != nil {
				if *st.enabled {
					bullet = true
					ordered = true
				} else {
					bullet = false
					ordered = false
				}
			}
		}
		depth := ps.depth
		if depth < 0 {
			depth = 0
		}
		align := ps.align
		if align < 0 && master.align >= 0 {
			align = master.align
		}
		visible := false
		var style runStyle
		styleSet := false
		var b strings.Builder
		var links []string
		for _, r := range curRuns {
			if strings.TrimSpace(r.text) != "" && !styleSet {
				style = r.style
				styleSet = true
			}
			if strings.TrimSpace(r.text) != "" {
				visible = true
			}
			b.WriteString(r.text)
			if r.style.link != "" {
				dup := false
				for _, l := range links {
					if l == r.style.link {
						dup = true
						break
					}
				}
				if !dup {
					links = append(links, r.style.link)
				}
			}
		}
		if visible {
			out = append(out, Block{
				Text:      strings.TrimSpace(b.String()),
				Bold:      style.bold,
				Italic:    style.italic,
				Underline: style.underline,
				Strike:    style.strike,
				Baseline:  style.baseline,
				Depth:     depth,
				List:      bullet,
				Ordered:   ordered,
				Align:     pptAlignToken(align),
				Links:     links,
			})
		}
		curRuns = nil
	}

	for _, ch := range text {
		ps := paragraphRunAt(styles.paragraphs, utf16Off)
		master := masterAt(masters, ps.depth)
		cr := characterRunAt(styles.characters, utf16Off)
		link := linkAt(spans, utf16Off)
		style := runStyle{link: link}
		if cr.bold != nil {
			style.bold = *cr.bold
		} else if master.bold != nil {
			style.bold = *master.bold
		}
		if cr.italic != nil {
			style.italic = *cr.italic
		} else if master.italic != nil {
			style.italic = *master.italic
		}
		if master.underline != nil && *master.underline || link != "" {
			style.underline = true
		}
		if cr.underline != nil {
			style.underline = *cr.underline
		}
		if cr.strike != nil {
			style.strike = *cr.strike
		}
		if cr.baseline != nil {
			style.baseline = *cr.baseline
		} else if master.baseline != nil {
			style.baseline = *master.baseline
		}
		if !hasActive || !sameRunStyle(style, activeStyle) {
			flushRun()
			activeStyle = style
			hasActive = true
		}
		switch {
		case ch == '\r':
			flushParagraph()
			paraStart = utf16Off + 1
			hasActive = false
		case ch == '\x0b' || ch == '\n':
			runText.WriteByte('\n')
		case !unicode.IsControl(ch) || ch == '\t':
			runText.WriteRune(ch)
		}
		if ch > 0xFFFF {
			utf16Off += 2
		} else {
			utf16Off++
		}
	}
	if runText.Len() > 0 || len(curRuns) > 0 {
		flushParagraph()
	}
	return out
}

type pptRun struct {
	text  string
	style runStyle
}

func sameRunStyle(a, b runStyle) bool {
	return a.bold == b.bold && a.italic == b.italic &&
		a.underline == b.underline && a.strike == b.strike &&
		a.baseline == b.baseline && a.link == b.link
}

// interactiveSpans resolves hyperlink ranges (UTF-16 offsets) from the InteractiveInfo and
// TextInteractiveInfoAtom records following a text run.
func interactiveSpans(related []officeartRecord, links map[uint32]string) []linkSpan {
	var spans []linkSpan
	var pendingID uint32
	hasPending := false
	for _, r := range related {
		switch r.Type {
		case recInteractiveInfoAtom:
			if len(r.Payload) >= 8 {
				pendingID = binary.LittleEndian.Uint32(r.Payload[4:])
				hasPending = true
			}
		case recTextInteractiveInfoAtom:
			if !hasPending || len(r.Payload) < 8 {
				continue
			}
			start := int(binary.LittleEndian.Uint32(r.Payload[0:]))
			end := int(binary.LittleEndian.Uint32(r.Payload[4:]))
			target := links[pendingID]
			if start < end && target != "" {
				spans = append(spans, linkSpan{start: start, end: end, target: target})
			}
			hasPending = false
		}
	}
	return spans
}

type officeartRecord struct {
	Type    uint16
	Payload []byte
}

// sanitizePPTHyperlink restricts external hyperlink schemes (aligned with the DocVortex allowlist).
func sanitizePPTHyperlink(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	low := strings.ToLower(s)
	for _, scheme := range []string{"http://", "https://", "mailto:"} {
		if strings.HasPrefix(low, scheme) {
			return s
		}
	}
	return ""
}

// hyperlinkTargets scans document records and builds an ExHyperlinkId -> safe external link target map.
func hyperlinkTargets(documentData []byte) map[uint32]string {
	out := map[uint32]string{}
	var walk func([]byte, int)
	walk = func(b []byte, depth int) {
		if depth > 12 {
			return
		}
		off := 0
		for off+8 <= len(b) {
			r, ok := readOfficeArtRecord(b, off)
			if !ok {
				return
			}
			if r.Type == recExternalHyperlink && r.Ver == 0xF {
				var id uint32
				hasID := false
				var strs []string
				for _, c := range officeartChildren(r.Payload) {
					if c.Type == recExternalHyperlinkAtom && len(c.Payload) >= 4 {
						id = binary.LittleEndian.Uint32(c.Payload)
						hasID = true
					} else if c.Type == recCString {
						strs = append(strs, decodeUTF16LE(c.Payload))
					}
				}
				if hasID && len(strs) > 0 {
					if target := sanitizePPTHyperlink(strs[len(strs)-1]); target != "" {
						out[id] = target
					}
				}
			}
			if r.Ver == 0xF {
				walk(r.Payload, depth+1)
			}
			off += 8 + len(r.Payload)
		}
	}
	walk(documentData, 0)
	return out
}

type officeartRecordFull struct {
	Ver  int
	Inst int
	Type uint16
	officeartRecord
}

func readOfficeArtRecord(b []byte, off int) (officeartRecordFull, bool) {
	if off < 0 || off+8 > len(b) {
		return officeartRecordFull{}, false
	}
	vi := binary.LittleEndian.Uint16(b[off:])
	typ := binary.LittleEndian.Uint16(b[off+2:])
	ln := int(binary.LittleEndian.Uint32(b[off+4:]))
	if ln < 0 || off+8+ln > len(b) {
		return officeartRecordFull{}, false
	}
	return officeartRecordFull{
		Ver: int(vi & 0xF), Inst: int(vi >> 4), Type: typ,
		officeartRecord: officeartRecord{Type: typ, Payload: b[off+8 : off+8+ln]},
	}, true
}

func officeartChildren(payload []byte) []officeartRecordFull {
	var out []officeartRecordFull
	off := 0
	for off+8 <= len(payload) {
		r, ok := readOfficeArtRecord(payload, off)
		if !ok {
			break
		}
		out = append(out, r)
		off += 8 + len(r.Payload)
	}
	return out
}

// flattenOfficeArt flattens OfficeArt records in pre-order (container before its children).
func flattenOfficeArt(payload []byte, out *[]officeartRecord) {
	var walk func([]byte, int)
	walk = func(b []byte, depth int) {
		if depth > 16 {
			return
		}
		off := 0
		for off+8 <= len(b) {
			r, ok := readOfficeArtRecord(b, off)
			if !ok {
				return
			}
			*out = append(*out, r.officeartRecord)
			if r.Ver == 0xF {
				walk(r.Payload, depth+1)
			}
			off += 8 + len(r.Payload)
		}
	}
	walk(payload, 0)
}

// isPlaceholderShape reports whether the shape's ClientData contains OEPlaceholderAtom.
func isPlaceholderShape(containerPayload []byte) bool {
	for _, c := range officeartChildren(containerPayload) {
		if c.Type != 0xF011 { // OfficeArtClientData
			continue
		}
		var recs []officeartRecord
		if c.Ver == 0xF {
			flattenOfficeArt(c.Payload, &recs)
		} else {
			for _, d := range officeartChildren(c.Payload) {
				recs = append(recs, d.officeartRecord)
			}
		}
		for _, r := range recs {
			if r.Type == recOEPlaceholderAtom {
				return true
			}
		}
	}
	return false
}

// masterEntry is a main master persist ref and master id.
type masterEntry struct {
	ref uint32
	id  int
}

// masterStylesFromData extracts per-text-type default styles from TextMasterStyleAtom
// in a node (master/slide container).
func masterStylesFromData(data []byte) map[int][]masterLevel {
	out := map[int][]masterLevel{}
	var walk func(off, end, depth int)
	walk = func(off, end, depth int) {
		if depth > 12 {
			return
		}
		for off+8 <= end {
			r, ok := readRecordAt(data, off)
			if !ok || off+8+r.length > end {
				return
			}
			if r.typ == recTextMasterStyleAtom {
				if _, exists := out[r.inst]; !exists {
					out[r.inst] = parseMasterStyle(r.data, r.inst)
				}
			}
			if r.ver == 0xF {
				walk(r.off+8, r.off+8+r.length, depth+1)
			}
			off += 8 + r.length
		}
	}
	walk(0, len(data), 0)
	return out
}

// findMainMaster finds the first MainMaster container in the stream (fallback when no master list exists).
func findMainMaster(stream []byte) (record, bool) {
	var walk func(off, end, depth int) (record, bool)
	walk = func(off, end, depth int) (record, bool) {
		if depth > 12 {
			return record{}, false
		}
		for off+8 <= end {
			r, ok := readRecordAt(stream, off)
			if !ok || off+8+r.length > end {
				return record{}, false
			}
			if r.typ == recMainMaster && r.ver == 0xF {
				return r, true
			}
			if r.ver == 0xF {
				if q, ok := walk(r.off+8, r.off+8+r.length, depth+1); ok {
					return q, true
				}
			}
			off += 8 + r.length
		}
		return record{}, false
	}
	return walk(0, len(stream), 0)
}

// collectMasterStyles resolves text default styles per master id from the main master list.
// Returns masterID -> (textType -> levels) and a fallback style table.
func collectMasterStyles(stream []byte, persist map[uint32]int, entries []masterEntry) (map[int]map[int][]masterLevel, map[int][]masterLevel) {
	out := map[int]map[int][]masterLevel{}
	var fallback map[int][]masterLevel
	for _, e := range entries {
		off, ok := persist[e.ref]
		if !ok {
			continue
		}
		r, ok := readRecordAt(stream, off)
		if !ok || (r.typ != recMainMaster && r.typ != recSlide) {
			continue
		}
		if _, exists := out[e.id]; exists {
			continue
		}
		st := masterStylesFromData(r.data)
		if len(st) == 0 {
			continue
		}
		out[e.id] = st
		if fallback == nil {
			fallback = st
		}
	}
	if len(out) == 0 {
		if r, ok := findMainMaster(stream); ok {
			if st := masterStylesFromData(r.data); len(st) > 0 {
				out[0] = st
				fallback = st
			}
		}
	}
	return out, fallback
}

// slideMasterID reads SlideAtom.masterIdRef (payload offset 12).
func slideMasterID(slideData []byte) int {
	var walk func(off, end, depth int) (int, bool)
	walk = func(off, end, depth int) (int, bool) {
		if depth > 12 {
			return 0, false
		}
		for off+8 <= end {
			r, ok := readRecordAt(slideData, off)
			if !ok || off+8+r.length > end {
				return 0, false
			}
			if r.typ == recSlideAtom && len(r.data) >= 16 {
				id := binary.LittleEndian.Uint32(r.data[12:])
				if id != 0 {
					return int(id), true
				}
			}
			if r.ver == 0xF {
				if v, ok := walk(r.off+8, r.off+8+r.length, depth+1); ok {
					return v, true
				}
			}
			off += 8 + r.length
		}
		return 0, false
	}
	if v, ok := walk(0, len(slideData), 0); ok {
		return v
	}
	return 0
}
