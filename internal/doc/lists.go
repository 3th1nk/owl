package doc

import (
	"encoding/binary"
	"strconv"
	"strings"
)

// listLevel is the numbering definition for one level of a Word list.
type listLevel struct {
	marker string // decimal/upper_roman/lower_roman/upper_alpha/lower_alpha/bullet/none
	start  int
	tokens []listToken
}

// listToken is one item in a numbering template: level >= 0 is a level placeholder, level < 0 is text.
type listToken struct {
	level int
	text  string
}

// listDef is the complete list definition parsed from an LFO.
type listDef struct {
	lsid        int
	levels      [9]listLevel
	overrides   [9]int
	hasOverride [9]bool
}

// listCounter is the multilevel numbering state shared by one lsid.
type listCounter struct {
	values  [9]int
	started [9]bool
}

// listTables holds the parsed PlfLst/PlfLfo and per-paragraph numbering state.
type listTables struct {
	defs         map[int]*listDef // ilfo (1-based) -> definition
	counters     map[int]*listCounter
	overrideUsed map[[2]int]bool
}

// listMarkerForNFC maps an MS-OSHARED numbering format (nfc) to an internal marker.
func listMarkerForNFC(nfc int) string {
	switch nfc {
	case 0:
		return "decimal"
	case 1:
		return "upper_roman"
	case 2:
		return "lower_roman"
	case 3:
		return "upper_alpha"
	case 4:
		return "lower_alpha"
	case 23:
		return "bullet"
	case 0xFF:
		return "none"
	}
	return "decimal"
}

// parseListLevel parses one LVL (28-byte header + papx/chpx + numbering template text).
func parseListLevel(data []byte, off int) (listLevel, int, bool) {
	if off < 0 || off+28 > len(data) {
		return listLevel{}, off, false
	}
	h := data[off : off+28]
	start := int(binary.LittleEndian.Uint32(h))
	nfc := int(h[4])
	chpxSize := int(h[24])
	papxSize := int(h[25])
	var placeholders [9]bool
	for i := 0; i < 9; i++ {
		if v := int(h[6+i]); v > 0 && v <= 9 {
			placeholders[v-1] = true
		}
	}
	cursor := off + 28 + papxSize + chpxSize
	if cursor+2 > len(data) {
		return listLevel{}, off, false
	}
	charCount := int(binary.LittleEndian.Uint16(data[cursor:]))
	cursor += 2
	if charCount > 4096 || cursor+charCount*2 > len(data) {
		return listLevel{}, off, false
	}
	marker := listMarkerForNFC(nfc)
	var tokens []listToken
	if marker != "bullet" && marker != "none" {
		for i := 0; i < charCount; i++ {
			u := binary.LittleEndian.Uint16(data[cursor+i*2:])
			if int(u) <= 8 && i < 9 && placeholders[i] {
				tokens = append(tokens, listToken{level: int(u)})
			} else if u >= 0x20 {
				ch := string(rune(u))
				if n := len(tokens); n > 0 && tokens[n-1].level < 0 {
					tokens[n-1].text += ch
				} else {
					tokens = append(tokens, listToken{level: -1, text: ch})
				}
			}
		}
	}
	if start < 0 {
		start = 0
	}
	return listLevel{marker: marker, start: start, tokens: tokens}, cursor + charCount*2, true
}

// defaultListLevels returns nine default levels all using marker.
func defaultListLevels(marker string) [9]listLevel {
	var lv [9]listLevel
	for i := range lv {
		lv[i] = listLevel{marker: marker, start: 1}
	}
	return lv
}

// parseListTables parses PlfLst (FIB pair 73) and PlfLfo (pair 74).
// The PlfLst LVL array immediately follows the LSTF array (not counted in lcb),
// read starting at fc+2+count*28.
func parseListTables(wordDoc, table []byte) *listTables {
	lfc, llcb := fibPair(wordDoc, 73)
	if lfc < 0 || llcb < 2 || lfc+llcb > len(table) {
		return nil
	}
	data := table[lfc:]
	count := int(binary.LittleEndian.Uint16(data))
	if count <= 0 || count > 512 || llcb < 2+count*28 || 2+count*28 > len(data) {
		return nil
	}
	type ldesc struct {
		lsid   int
		simple bool
	}
	descs := make([]ldesc, 0, count)
	for i := 0; i < count; i++ {
		rec := data[2+i*28 : 2+(i+1)*28]
		descs = append(descs, ldesc{
			lsid:   int(binary.LittleEndian.Uint32(rec)),
			simple: rec[26]&1 != 0,
		})
	}
	byLsid := map[int][9]listLevel{}
	cursor := 2 + count*28
	for _, d := range descs {
		levels := defaultListLevels("bullet")
		n := 9
		if d.simple {
			n = 1
		}
		ok := true
		for i := 0; i < n; i++ {
			lv, next, good := parseListLevel(data, cursor)
			if !good {
				ok = false
				break
			}
			levels[i] = lv
			cursor = next
		}
		if !ok {
			break
		}
		if d.simple {
			for i := 1; i < 9; i++ {
				levels[i] = levels[0]
			}
		}
		byLsid[d.lsid] = levels
	}

	lt := &listTables{
		defs:         map[int]*listDef{},
		counters:     map[int]*listCounter{},
		overrideUsed: map[[2]int]bool{},
	}
	ofc, olcb := fibPair(wordDoc, 74)
	if ofc < 0 || olcb < 16 || ofc+olcb > len(table) {
		return lt
	}
	ov := table[ofc : ofc+olcb]
	ocount := int(binary.LittleEndian.Uint32(ov))
	if ocount <= 0 || ocount > 4096 || 4+ocount*16 > len(ov) {
		return lt
	}
	type odesc struct {
		lsid  int
		ovCnt int
	}
	odescs := make([]odesc, 0, ocount)
	for i := 0; i < ocount; i++ {
		rec := ov[4+i*16 : 4+(i+1)*16]
		odescs = append(odescs, odesc{
			lsid:  int(binary.LittleEndian.Uint32(rec)),
			ovCnt: int(rec[12]),
		})
	}
	cur := 4 + ocount*16
	for i, d := range odescs {
		levels, ok := byLsid[d.lsid]
		if !ok {
			levels = defaultListLevels("bullet")
		}
		def := &listDef{lsid: d.lsid, levels: levels}
		for j := 0; j < d.ovCnt; j++ {
			if cur+8 > len(ov) {
				break
			}
			rec := ov[cur : cur+8]
			cur += 8
			start := int(binary.LittleEndian.Uint32(rec))
			bits := rec[4]
			lvlIdx := int(bits & 0x0F)
			hasStart := bits&0x10 != 0
			hasFormat := bits&0x20 != 0
			if lvlIdx >= 9 {
				if hasFormat {
					_, next, good := parseListLevel(ov, cur)
					if !good {
						break
					}
					cur = next
				}
				continue
			}
			if hasFormat {
				lv, next, good := parseListLevel(ov, cur)
				if !good {
					break
				}
				cur = next
				def.levels[lvlIdx] = lv
				if hasStart {
					def.overrides[lvlIdx] = lv.start
					def.hasOverride[lvlIdx] = true
				}
			} else if hasStart {
				lv := def.levels[lvlIdx]
				lv.start = start
				def.levels[lvlIdx] = lv
				def.overrides[lvlIdx] = start
				def.hasOverride[lvlIdx] = true
			}
		}
		lt.defs[i+1] = def
	}
	return lt
}

// info advances the counter for the given list level and returns the
// paragraph's list info (aligned with DocVortex ListTables.paragraph_info:
// unknown ilfo falls back to bullet).
func (lt *listTables) info(ilfo, level int) *ListInfo {
	if lt == nil || ilfo == 0 || ilfo == 0xF801 {
		return nil
	}
	if level < 0 {
		level = 0
	}
	if level > 8 {
		level = 8
	}
	def, ok := lt.defs[ilfo]
	if !ok {
		return &ListInfo{Ordered: false, Level: level}
	}
	lv := def.levels[level]
	if lv.marker == "none" {
		return nil
	}
	if lv.marker == "bullet" {
		return &ListInfo{Ordered: false, Level: level}
	}
	counter := lt.counters[def.lsid]
	if counter == nil {
		counter = &listCounter{}
		lt.counters[def.lsid] = counter
	}
	key := [2]int{ilfo, level}
	first := !lt.overrideUsed[key]
	lt.overrideUsed[key] = true
	var value int
	switch {
	case first && def.hasOverride[level]:
		value = def.overrides[level]
	case counter.started[level]:
		value = counter.values[level] + 1
	default:
		value = lv.start
	}
	counter.values[level] = value
	counter.started[level] = true
	for deeper := level + 1; deeper < 9; deeper++ {
		counter.started[deeper] = false
	}
	return &ListInfo{Ordered: true, Level: level, Marker: renderListLabel(def, counter, level, value)}
}

// formatListMarker formats a numbering value by marker type.
func formatListMarker(marker string, value int) string {
	switch marker {
	case "upper_roman":
		return upperRoman(value)
	case "lower_roman":
		return strings.ToLower(upperRoman(value))
	case "upper_alpha":
		return alphaNum(value)
	case "lower_alpha":
		return strings.ToLower(alphaNum(value))
	}
	return strconv.Itoa(value)
}

// renderListLabel replaces placeholders in the LVL template with current level numbering.
func renderListLabel(def *listDef, counter *listCounter, level, value int) string {
	lv := def.levels[level]
	if len(lv.tokens) == 0 {
		return formatListMarker(lv.marker, value) + "."
	}
	var b strings.Builder
	for _, tok := range lv.tokens {
		if tok.level < 0 {
			b.WriteString(tok.text)
			continue
		}
		src := tok.level
		if src > 8 {
			src = 8
		}
		sl := def.levels[src]
		v := sl.start
		if counter.started[src] {
			v = counter.values[src]
		}
		b.WriteString(formatListMarker(sl.marker, v))
	}
	return strings.TrimSpace(b.String())
}

// upperRoman formats a positive integer as Roman numerals.
func upperRoman(value int) string {
	if value <= 0 {
		return strconv.Itoa(value)
	}
	pairs := []struct {
		n int
		s string
	}{
		{1000, "M"}, {900, "CM"}, {500, "D"}, {400, "CD"},
		{100, "C"}, {90, "XC"}, {50, "L"}, {40, "XL"},
		{10, "X"}, {9, "IX"}, {5, "V"}, {4, "IV"}, {1, "I"},
	}
	var b strings.Builder
	remaining := value
	for _, p := range pairs {
		for remaining >= p.n {
			b.WriteString(p.s)
			remaining -= p.n
		}
	}
	return b.String()
}

// alphaNum formats a positive integer as Excel-style letters (1->A, 26->Z, 27->AA).
func alphaNum(value int) string {
	if value <= 0 {
		return strconv.Itoa(value)
	}
	var out []byte
	remaining := value
	for remaining > 0 {
		remaining--
		out = append(out, byte('A'+remaining%26))
		remaining /= 26
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}
