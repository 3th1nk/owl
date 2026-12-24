package font

import (
	"strconv"
	"strings"
)

// CMap is the parsed ToUnicode CMap: encoded value -> Unicode string.
type CMap struct {
	single map[byte]string   // single-byte code points (1-byte bfchar sources)
	double map[uint16]string // double-byte code points (CIDs)
	ranges []cmapRange       // bfrange intervals
}

type cmapRange struct {
	lo, hi   uint16
	dst      []rune // item list; when empty, increments from dstStr/dstBytes
	dstStr   string
	dstBytes []byte // raw bytes of an incrementing dst (re-encoded at original width, surrogate-pair safe)
	step     bool
}

// ParseCMap parses ToUnicode CMap text (a PostScript syntax subset):
// extracts only beginbfchar/endbfchar and beginbfrange/endbfrange blocks.
func ParseCMap(data string) *CMap {
	m := &CMap{
		single: map[byte]string{},
		double: map[uint16]string{},
	}
	toks := tokenize(data)
	for i := 0; i < len(toks); i++ {
		switch toks[i] {
		case "beginbfchar":
			i = parseBFChar(toks, i+1, m)
		case "beginbfrange":
			i = parseBFRange(toks, i+1, m)
		}
	}
	return m
}

// tokenize splits CMap text into tokens: hex strings <...>, names/numbers, punctuation.
func tokenize(data string) []string {
	var out []string
	i := 0
	for i < len(data) {
		c := data[i]
		switch {
		case c == '<':
			j := strings.IndexByte(data[i:], '>')
			if j < 0 {
				return out
			}
			out = append(out, "<"+data[i+1:i+j]+">")
			i += j + 1
		case c == '%' || c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case isDelim(c):
			out = append(out, string(c))
			i++
		default:
			j := i
			for j < len(data) && !isDelim(data[j]) && data[j] != '<' &&
				data[j] != '%' && data[j] != ' ' && data[j] != '\t' &&
				data[j] != '\r' && data[j] != '\n' {
				j++
			}
			out = append(out, data[i:j])
			i = j
		}
	}
	return out
}

// isDelim reports PostScript delimiters.
func isDelim(c byte) bool {
	return c == '(' || c == ')' || c == '<' || c == '>' || c == '[' ||
		c == ']' || c == '{' || c == '}' || c == '/'
}

// parseBFChar handles a bfchar block and returns the token index after the
// block. Duplicate src keys overwrite with the later entry -- in tables from
// broken generators (issue6286, src out of order, dst globally incrementing)
// the correct entries tend to come later, so overwriting yields the right
// value, matching poppler in measurements.
func parseBFChar(toks []string, i int, m *CMap) int {
	for i+2 < len(toks) {
		if toks[i] == "endbfchar" {
			return i
		}
		src, dst := toks[i], toks[i+1]
		if !strings.HasPrefix(src, "<") {
			i++
			continue
		}
		code := hexValue(src)
		var val string
		switch {
		case strings.HasPrefix(dst, "<"):
			val = utf16Decode(hexValue(dst))
		case strings.HasPrefix(dst, "/"): // glyph-name dst: mapped via AGL
			if r := GlyphNameRune(strings.TrimPrefix(dst, "/")); r > 0 {
				val = string(r)
			}
		}
		if len(src) == 4 { // <XX> single byte
			if len(code) >= 1 {
				m.single[byte(code[0])] = val
			}
		} else if len(code) >= 2 { // <XXXX> double byte
			if cid := uint16(code[0])<<8 | uint16(code[1]); len(dst) > 0 {
				m.double[cid] = val
			}
		}
		i += 2
	}
	return i
}

// parseBFRange handles a bfrange block.
func parseBFRange(toks []string, i int, m *CMap) int {
	for i+3 < len(toks) {
		if toks[i] == "endbfrange" {
			return i
		}
		lo, hi, dst := toks[i], toks[i+1], toks[i+2]
		if !strings.HasPrefix(lo, "<") || !strings.HasPrefix(hi, "<") {
			i++
			continue
		}
		loV, hiV := hexPair(lo), hexPair(hi)
		if loV < 0 || hiV < 0 || loV > hiV {
			i += 3
			continue
		}
		r := cmapRange{lo: uint16(loV), hi: uint16(hiV)}
		switch {
		case strings.HasPrefix(dst, "["):
			// Item list: [<XXXX> <XXXX> ...] (dst strings may contain UTF-16BE surrogate pairs)
			i += 3
			var runes []rune
			for i < len(toks) && toks[i] != "]" {
				if strings.HasPrefix(toks[i], "<") {
					runes = append(runes, []rune(utf16Decode(hexValue(toks[i])))...)
				}
				i++
			}
			r.dst = runes
			m.ranges = append(m.ranges, r)
			continue
		case strings.HasPrefix(dst, "<"):
			b := hexValue(dst)
			if len(b) == 2 {
				r.dstStr = string(rune(int(b[0])<<8 | int(b[1])))
				r.step = true
			} else if len(b) > 2 {
				r.dstBytes = b
				r.step = true
			}
		}
		m.ranges = append(m.ranges, r)
		i += 3
	}
	return i
}

// MapDouble maps double-byte code points (CID -> Unicode). Uncovered CIDs
// produce nothing -- poppler also skips ToUnicode misses (issue5874: owl's
// FFFD was pure noise absent on the poppler side).
func (m *CMap) MapDouble(data []byte) string {
	s, _, _ := m.DecodeDoubleState(data, false)
	return s
}

// DecodeDouble is like MapDouble and reports the logical-order flag.
// Finding (2026-12-11, not enabled yet): multi-character dst for a single
// CID (lam-alef ligatures etc.) is logical order per ISO 32000 9.10.3, and
// emitting it directly without reversal fixes poppler-family ligature
// inversions (synthetic PDF measured: poppler outputs 0623 0644 while spec
// order is 0644 0623; PDFBox/Docling emit directly and are correct); but
// generators with visual-order dst really exist (basmala-like presentation
// ligatures, where poppler matches the reference only after reversal), and
// direct emission loses 4 sample points. dst order cannot be decided
// statically, so follow poppler's convention (always false); dual-mode
// detection is left for later.
func (m *CMap) DecodeDouble(data []byte, logicalEnabled bool) (string, bool) {
	s, logical, _ := m.DecodeDoubleState(data, logicalEnabled)
	return s, logical
}

// DecodeDoubleState is DecodeDouble that also reports uncovered CIDs: a miss
// produces nothing (poppler parity) but is positive evidence that the
// text-layer mapping is unreliable (the selective OCR fallback consumes it).
func (m *CMap) DecodeDoubleState(data []byte, logicalEnabled bool) (string, bool, bool) {
	var b strings.Builder
	logical := false
	uncovered := false
	for i := 0; i+1 < len(data); i += 2 {
		cid := uint16(data[i])<<8 | uint16(data[i+1])
		if s, ok := m.lookup(cid); ok {
			if logicalEnabled && len([]rune(s)) > 1 {
				logical = true // multi-character dst for one code (ligature): emit dst in logical order
			}
			b.WriteString(s)
			continue
		}
		uncovered = true
	}
	return b.String(), logical, uncovered
}

// OverrideSingle overrides the built-in encoding's decoded result with a
// single-byte CMap; both the bfchar exact table and single-byte bfrange
// intervals participate.
func (m *CMap) OverrideSingle(data []byte, fallback string) string {
	var b strings.Builder
	fallbackRunes := []rune(fallback)
	for i, c := range data {
		if s, ok := m.single[c]; ok {
			b.WriteString(s)
			continue
		}
		if s, ok := m.lookup(uint16(c)); ok {
			b.WriteString(s)
			continue
		}
		if i < len(fallbackRunes) {
			b.WriteRune(fallbackRunes[i])
			continue
		}
		b.WriteRune(latin1Rune(c))
	}
	return b.String()
}

// lookup finds a single code point: exact table, then ranges. The second result is whether it hit.
func (m *CMap) lookup(cid uint16) (string, bool) {
	if s, ok := m.double[cid]; ok {
		return s, true
	}
	for _, r := range m.ranges {
		if cid < r.lo || cid > r.hi {
			continue
		}
		if r.step {
			if len(r.dstBytes) > 2 {
				// Incrementing dst re-encoded at its original byte width
				// (correct for UTF-16BE surrogate pairs and multi-rune steps):
				// dst hex integer + offset.
				v := int64(0)
				for _, x := range r.dstBytes {
					v = v<<8 | int64(x)
				}
				v += int64(cid - r.lo)
				out := make([]byte, len(r.dstBytes))
				for i := len(out) - 1; i >= 0; i-- {
					out[i] = byte(v)
					v >>= 8
				}
				return utf16Decode(out), true
			}
			start := []rune(r.dstStr)
			if len(start) == 1 {
				return string(start[0] + rune(cid-r.lo)), true
			}
			return r.dstStr, true
		}
		idx := int(cid - r.lo)
		if idx < len(r.dst) {
			return string(r.dst[idx]), true
		}
		return "\uFFFD", true
	}
	return "", false
}

// Empty reports whether the CMap has no usable mappings -- an empty CMap
// (corrupt or missing filter causing an all-empty parse) must not
// participate in overrides, preserving the caller's identity fallback.
func (m *CMap) Empty() bool {
	return len(m.single) == 0 && len(m.double) == 0 && len(m.ranges) == 0
}

// hexValue converts a <XXXX> token to bytes.
func hexValue(tok string) []byte {
	if !strings.HasPrefix(tok, "<") || !strings.HasSuffix(tok, ">") {
		return nil
	}
	h := strings.TrimSuffix(strings.TrimPrefix(tok, "<"), ">")
	if len(h)%2 == 1 {
		h += "0"
	}
	out := make([]byte, len(h)/2)
	for i := 0; i < len(out); i++ {
		v, err := strconv.ParseUint(h[i*2:i*2+2], 16, 8)
		if err != nil {
			return nil
		}
		out[i] = byte(v)
	}
	return out
}

// hexPair returns the first 2-byte value of <XXXX>, or -1 on failure.
func hexPair(tok string) int {
	b := hexValue(tok)
	if len(b) < 2 {
		if len(b) == 1 {
			return int(b[0])
		}
		return -1
	}
	return int(b[0])<<8 | int(b[1])
}

// utf16Decode decodes UTF-16BE bytes to text: surrogate pairs are combined
// (supplementary-plane characters appear a lot in bfrange array dsts,
// issue7426); a single trailing byte maps directly as Latin-1 (produced by
// hexValue padding an odd trailing nibble with 0; the <20> -> space case).
func utf16Decode(data []byte) string {
	var b strings.Builder
	for i := 0; i < len(data); i += 2 {
		if i+1 == len(data) {
			b.WriteRune(rune(data[i]))
			break
		}
		u := rune(data[i])<<8 | rune(data[i+1])
		if u >= 0xD800 && u < 0xDC00 && i+3 < len(data) {
			lo := rune(data[i+2])<<8 | rune(data[i+3])
			if lo >= 0xDC00 && lo < 0xE000 {
				b.WriteRune(0x10000 + (u-0xD800)<<10 + (lo - 0xDC00))
				i += 2
				continue
			}
		}
		b.WriteRune(u)
	}
	return b.String()
}
