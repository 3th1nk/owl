package font

import "sort"

// Detection of an embedded Type0 /Encoding CMap stream: generators such as
// Prince emit Type0 with 1-byte codes (codespace <00> <XX>, cidrange code->CID
// linear identity; same shape as OneByteIdentityH but with an arbitrary
// CMapName, bug1019475_1). Previously only CMapName suffixes were recognized
// and other streams passed through as unsupported -> all codes split as
// 2-byte missed. This check reads CMap content: if codespace widths are
// uniform and merged cidrange/cidchar are exactly identity (dst0 == lo,
// contiguous ranges), it returns the code width; otherwise 0.

// EncodingCMapIdentity returns the identity code width (1/2/4) of an embedded
// Type0 /Encoding CMap stream, or 0 when the mapping is nonlinear or
// structurally invalid -- a nonzero result means code == CID and the caller
// splits/decodes with that width (same semantics as OneByteIdentityH).
func EncodingCMapIdentity(data string) int {
	return encodingCMapIdentity(data)
}

// encodingCMapIdentity returns the identity code width (1/2/4) of an embedded Encoding CMap,
// or 0 when the mapping is nonlinear or structurally invalid.
func encodingCMapIdentity(data string) int {
	toks := tokenize(data)
	width := 0
	var ranges []encodingRange
	for i := 0; i < len(toks); i++ {
		switch toks[i] {
		case "begincodespacerange":
			for i+2 < len(toks) && toks[i+1] != "endcodespacerange" {
				lo, hi := toks[i+1], toks[i+2]
				if isHexTok(lo) && isHexTok(hi) {
					w := (len(lo) - 2) / 2 // <XX> -> 1 byte
					if width == 0 {
						width = w
					} else if width != w {
						return 0 // mixed code widths
					}
				}
				i += 2
			}
		case "begincidrange":
			for i+3 < len(toks) && toks[i+1] != "endcidrange" {
				lo, hi, dst := toks[i+1], toks[i+2], toks[i+3]
				if isHexTok(lo) && isHexTok(hi) && isIntTok(dst) {
					l, h := hexNum(hexValue(lo)), hexNum(hexValue(hi))
					ranges = append(ranges, encodingRange{uint64(l), uint64(h), uint64(atoiTok(dst))})
				}
				i += 3
			}
		case "begincidchar":
			for i+2 < len(toks) && toks[i+1] != "endcidchar" {
				code, dst := toks[i+1], toks[i+2]
				if isHexTok(code) && isIntTok(dst) {
					c := hexNum(hexValue(code))
					ranges = append(ranges, encodingRange{uint64(c), uint64(c), uint64(atoiTok(dst))})
				}
				i += 2
			}
		}
	}
	if width == 0 || len(ranges) == 0 {
		return 0
	}
	sort.Slice(ranges, func(a, b int) bool { return ranges[a].lo < ranges[b].lo })
	// Identity check: first range has dst==lo; each following range has dst==lo and is contiguous with the previous one.
	if ranges[0].dst != ranges[0].lo {
		return 0
	}
	for k := 1; k < len(ranges); k++ {
		if ranges[k].dst != ranges[k].lo || ranges[k].lo != ranges[k-1].hi+1 {
			return 0
		}
	}
	return width
}

// encodingRange is an entry converted from cidrange/cidchar.
type encodingRange struct{ lo, hi, dst uint64 }

// hexNum converts a big-endian hex byte sequence to a number (overflow is harmless).
func hexNum(b []byte) int {
	n := 0
	for _, v := range b {
		n = n<<8 | int(v)
	}
	return n
}

func isHexTok(t string) bool { return len(t) >= 4 && t[0] == '<' && t[len(t)-1] == '>' }

func isIntTok(t string) bool {
	if len(t) == 0 {
		return false
	}
	for i := 0; i < len(t); i++ {
		if t[i] < '0' || t[i] > '9' {
			return false
		}
	}
	return true
}

func atoiTok(t string) int {
	n := 0
	for i := 0; i < len(t); i++ {
		n = n*10 + int(t[i]-'0')
	}
	return n
}

// EncodingCMapUtf8 reports whether an embedded Encoding CMap uses UTF-8
// variable-length codes (Uni-Utf8-like: codespace covers 1/2/3/4-byte ranges
// whose widths match the first-byte UTF-8 prefixes). The code stream is a
// UTF-8 byte sequence and CID = the decoded code point (issue18117).
func EncodingCMapUtf8(data string) bool {
	toks := tokenize(data)
	widths := map[int][2]int{} // width -> [min, max first byte for that width]
	saw := map[int]bool{}
	for i := 0; i < len(toks); i++ {
		if toks[i] != "begincodespacerange" {
			continue
		}
		for i+2 < len(toks) && toks[i+1] != "endcodespacerange" {
			lo, hi := toks[i+1], toks[i+2]
			if isHexTok(lo) && isHexTok(hi) {
				w := (len(lo) - 2) / 2
				loB := hexValue(lo)
				if len(loB) > 0 {
					first := int(loB[0])
					prev := widths[w]
					if prev == [2]int{} || first < prev[0] {
						prev[0] = first
					}
					if first > prev[1] {
						prev[1] = first
					}
					widths[w] = prev
					saw[w] = true
				}
			}
			i += 2
		}
	}
	// Shape check: 1-byte range first byte < 0x80; n-byte range first byte
	// falls in the matching UTF-8 prefix range (2:C0-DF 3:E0-EF 4:F0-F7).
	if !saw[1] || widths[1][0] >= 0x80 {
		return false
	}
	utf8Lead := map[int][2]int{2: {0xC0, 0xDF}, 3: {0xE0, 0xEF}, 4: {0xF0, 0xF7}}
	for w, lead := range utf8Lead {
		if !saw[w] {
			continue
		}
		r := widths[w]
		if r[0] < lead[0] || r[0] > lead[1] {
			return false
		}
	}
	// Must include at least the 4-byte range (pure-ASCII Type0 does not take this path).
	return saw[2] || saw[3] || saw[4]
}

// EncodingCMap is the general decode structure for an embedded Encoding CMap:
// codespace-based width splitting (with multiple codespaces, longest match
// wins at a given position, as in PerfSansCMap's mixed 1+2-byte form) plus
// cidrange/cidchar code -> CID mapping.
type EncodingCMap struct {
	spaces []encSpace
	ranges []encodingRange // ascending lo
}

type encSpace struct {
	width  int
	lo, hi uint64
}

// ParseEncodingCMap parses an embedded Encoding CMap stream; returns nil when
// there are no valid codespaces or mappings (the caller falls back to 2-byte identity).
func ParseEncodingCMap(data string) *EncodingCMap {
	toks := tokenize(data)
	cm := &EncodingCMap{}
	for i := 0; i < len(toks); i++ {
		switch toks[i] {
		case "begincodespacerange":
			for i+2 < len(toks) && toks[i+1] != "endcodespacerange" {
				lo, hi := toks[i+1], toks[i+2]
				if isHexTok(lo) && isHexTok(hi) {
					lb := hexValue(lo)
					hb := hexValue(hi)
					if len(lb) == len(hb) && len(lb) > 0 && len(lb) <= 8 {
						cm.spaces = append(cm.spaces, encSpace{
							width: len(lb),
							lo:    uint64(hexNum(lb)),
							hi:    uint64(hexNum(hb)),
						})
					}
				}
				i += 2
			}
		case "begincidrange":
			for i+3 < len(toks) && toks[i+1] != "endcidrange" {
				lo, hi, dst := toks[i+1], toks[i+2], toks[i+3]
				if isHexTok(lo) && isHexTok(hi) && isIntTok(dst) {
					cm.ranges = append(cm.ranges, encodingRange{
						lo:  uint64(hexNum(hexValue(lo))),
						hi:  uint64(hexNum(hexValue(hi))),
						dst: uint64(atoiTok(dst)),
					})
				}
				i += 3
			}
		case "begincidchar":
			for i+2 < len(toks) && toks[i+1] != "endcidchar" {
				code, dst := toks[i+1], toks[i+2]
				if isHexTok(code) && isIntTok(dst) {
					c := uint64(hexNum(hexValue(code)))
					cm.ranges = append(cm.ranges, encodingRange{c, c, uint64(atoiTok(dst))})
				}
				i += 2
			}
		}
	}
	if len(cm.spaces) == 0 || len(cm.ranges) == 0 {
		return nil
	}
	sort.Slice(cm.ranges, func(a, b int) bool { return cm.ranges[a].lo < cm.ranges[b].lo })
	return cm
}

// Decode splits the code stream by longest codespace match and maps CIDs.
// Returns CIDs, original code values, and whether each code was covered by a cidrange.
func (cm *EncodingCMap) Decode(data []byte) (cids, codes []uint32, mapped []bool) {
	for pos := 0; pos < len(data); {
		// Longest match: wider space wins.
		best := 0
		for _, sp := range cm.spaces {
			if sp.width <= best || pos+sp.width > len(data) {
				continue
			}
			v := uint64(0)
			for k := 0; k < sp.width; k++ {
				v = v<<8 | uint64(data[pos+k])
			}
			if v >= sp.lo && v <= sp.hi {
				best = sp.width
			}
		}
		if best == 0 {
			pos++ // no valid code: skip a byte (tolerant CMap decoding)
			continue
		}
		v := uint64(0)
		for k := 0; k < best; k++ {
			v = v<<8 | uint64(data[pos+k])
		}
		pos += best
		cid, hit := uint32(v), false
		for _, rg := range cm.ranges { // few ranges; linear scan suffices
			if v >= rg.lo && v <= rg.hi {
				cid = uint32(int(rg.dst) + int(v) - int(rg.lo))
				hit = true
				break
			}
		}
		cids = append(cids, cid)
		codes = append(codes, uint32(v))
		mapped = append(mapped, hit)
	}
	return cids, codes, mapped
}
