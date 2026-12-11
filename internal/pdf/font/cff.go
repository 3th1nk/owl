package font

// CFF（Type1C）内建编码的最小解析：只读 Top DICT 的 charset/Encoding/
// CharStrings 偏移、String INDEX 与编码表本身，不碰字形轮廓——文本提取
// 只需要 码位 → GID → SID → glyph 名 → Rune 这条链。容错原则：任何一步
// 结构异常即返回 nil，回退到调用方原有的编码路径。字节布局按 CFF 规范
// （Adobe TN 5176 第 7/8/9 节）实现，并与 pdf.js cff_parser.js 逐字节
// 核对（2026-12-11）；Expert Encoding 与预定义 Expert/ExpertSubset
// charset 未实现（仓库 AGENTS.md 欠账）。

// cffBuiltinEncoding 解析 CFF 字体数据的内建编码，返回码位 → Rune
// （未映射码位为 0）。编码为预定义 Standard（偏移 0，与内置表一致）、
// Expert（偏移 1）或解析失败时返回 nil。
func cffBuiltinEncoding(data []byte) *[256]rune {
	if len(data) < 6 || data[0] != 1 {
		return nil
	}
	pos := int(data[2]) // hdrSize
	if pos < 4 || pos > len(data) {
		return nil
	}
	// 依次为 Name、Top DICT、String、Global Subr INDEX。
	var ok bool
	var names, tops, strs [][]byte
	names, pos, ok = readCFFIndex(data, pos)
	if !ok || len(names) == 0 {
		return nil
	}
	tops, pos, ok = readCFFIndex(data, pos)
	if !ok || len(tops) == 0 {
		return nil
	}
	strs, pos, ok = readCFFIndex(data, pos)
	if !ok {
		return nil
	}
	if _, _, ok = readCFFIndex(data, pos); !ok {
		return nil
	}

	var charsetOff, encOff, csOff = 0, -1, 0
	for _, e := range parseCFFDict(tops[0]) {
		switch e.op {
		case 15:
			charsetOff = e.val
		case 16:
			encOff = e.val
		case 17:
			csOff = e.val
		}
	}
	if encOff < 0 || csOff <= 0 || csOff >= len(data) {
		return nil
	}
	charstrings, _, ok := readCFFIndex(data, csOff)
	if !ok || len(charstrings) == 0 {
		return nil
	}
	charset, ok := parseCFFCharset(data, charsetOff, len(charstrings))
	if !ok {
		return nil
	}
	return composeCFFEncoding(data, encOff, charset, strs)
}

// cffDictEntry 为 DICT 条目：算子（12 x 记 1200+x）与取末位操作数的值。
type cffDictEntry struct {
	op  int
	val int
}

// parseCFFDict 提取 DICT 中的条目。实数与定点操作数对偏移无意义，记 0。
func parseCFFDict(b []byte) []cffDictEntry {
	var out []cffDictEntry
	var ops []int
	take := func(op int) {
		v := 0
		if len(ops) > 0 {
			v = ops[len(ops)-1]
		}
		out = append(out, cffDictEntry{op: op, val: v})
		ops = ops[:0]
	}
	i := 0
	for i < len(b) {
		v := int(b[i])
		switch {
		case v <= 21:
			if v == 12 {
				if i+1 >= len(b) {
					return out
				}
				take(1200 + int(b[i+1]))
				i += 2
			} else {
				take(v)
				i++
			}
		case v == 28:
			if i+2 >= len(b) {
				return out
			}
			ops = append(ops, int(int16(uint16(b[i+1])<<8|uint16(b[i+2]))))
			i += 3
		case v == 29:
			if i+4 >= len(b) {
				return out
			}
			ops = append(ops, int(int32(uint32(b[i+1])<<24|uint32(b[i+2])<<16|uint32(b[i+3])<<8|uint32(b[i+4]))))
			i += 5
		case v == 30:
			i++
			for i < len(b) {
				n1, n2 := int(b[i]>>4), int(b[i]&0xf)
				i++
				if n1 == 0xf || n2 == 0xf {
					break
				}
			}
			ops = append(ops, 0)
		case v == 255:
			ops = append(ops, 0)
			i++
		case v <= 246:
			ops = append(ops, v-139)
			i++
		case v <= 250:
			if i+1 >= len(b) {
				return out
			}
			ops = append(ops, (v-247)*256+int(b[i+1])+108)
			i += 2
		default: // 251–254
			if i+1 >= len(b) {
				return out
			}
			ops = append(ops, -((v-251)*256)-int(b[i+1])-108)
			i += 2
		}
	}
	return out
}

// readCFFIndex 读一个 INDEX 结构，返回条目与新位置。
func readCFFIndex(data []byte, pos int) ([][]byte, int, bool) {
	if pos < 0 || pos+2 > len(data) {
		return nil, 0, false
	}
	count := int(data[pos])<<8 | int(data[pos+1])
	pos += 2
	if count == 0 {
		return nil, pos, true
	}
	if pos >= len(data) {
		return nil, 0, false
	}
	offSize := int(data[pos])
	pos++
	if offSize < 1 || offSize > 4 || pos+(count+1)*offSize > len(data) {
		return nil, 0, false
	}
	offs := make([]int, count+1)
	for i := range offs {
		v := 0
		for j := 0; j < offSize; j++ {
			v = v<<8 | int(data[pos])
			pos++
		}
		offs[i] = v
	}
	if offs[0] < 1 || offs[count] < offs[0] {
		return nil, 0, false
	}
	base := pos - 1 // 偏移相对数据首字节的前一字节
	if base+offs[count] > len(data) {
		return nil, 0, false
	}
	entries := make([][]byte, count)
	for i := 0; i < count; i++ {
		entries[i] = data[base+offs[i] : base+offs[i+1]]
	}
	return entries, base + offs[count], true
}

// parseCFFCharset 读 charset（GID→SID）。预定义 0=ISOAdobe 恒等映射；
// 1/2=Expert/ExpertSubset 未实现返回 false。nGlyphs 来自 CharStrings
// 条目数（charset 自身不带长度，需它限定 format 0 的读取量）。
func parseCFFCharset(data []byte, off, nGlyphs int) ([]int, bool) {
	if off < 0 {
		off = 0
	}
	sids := make([]int, nGlyphs)
	if off == 0 {
		for i := range sids {
			sids[i] = i
		}
		return sids, true
	}
	if off == 1 || off == 2 || off >= len(data) {
		return nil, false
	}
	format := int(data[off])
	pos := off + 1
	switch format {
	case 0:
		if pos+2*(nGlyphs-1) > len(data) {
			return nil, false
		}
		for i := 1; i < nGlyphs; i++ {
			sids[i] = int(data[pos])<<8 | int(data[pos+1])
			pos += 2
		}
	case 1, 2:
		leftSize := 1
		if format == 2 {
			leftSize = 2
		}
		if pos >= len(data) {
			return nil, false
		}
		nRanges := int(data[pos])
		pos++
		i := 1
		for r := 0; r < nRanges && i < nGlyphs; r++ {
			if pos+2+leftSize > len(data) {
				return nil, false
			}
			first := int(data[pos])<<8 | int(data[pos+1])
			left := int(data[pos+2])
			if leftSize == 2 {
				left = left<<8 | int(data[pos+3])
			}
			pos += 2 + leftSize
			for j := 0; j <= left && i < nGlyphs; j++ {
				sids[i] = first + j
				i++
			}
		}
	default:
		return nil, false
	}
	return sids, true
}

// composeCFFEncoding 组装内建编码：自定义 Encoding 的表项是按 GID 顺序
// 排列的码位（非 SID），须经 charset 反查 SID 才能取到字形名；supplemental
// 项直接给 SID。预定义编码（偏移 0/1）返回 nil。
func composeCFFEncoding(data []byte, off int, charset []int, strs [][]byte) *[256]rune {
	if off <= 0 || off == 1 || off >= len(data) {
		return nil
	}
	format := int(data[off])
	pos := off + 1
	gidByCode := [256]int{}
	sidByCode := [256]int{}
	switch format & 0x7f {
	case 0:
		if pos >= len(data) {
			return nil
		}
		n := int(data[pos])
		pos++
		gid := 1
		for i := 0; i < n; i++ {
			if pos >= len(data) {
				return nil
			}
			if gid < len(charset) {
				gidByCode[data[pos]] = gid
			}
			gid++
			pos++
		}
	case 1:
		if pos >= len(data) {
			return nil
		}
		n := int(data[pos])
		pos++
		gid := 1
		for i := 0; i < n; i++ {
			if pos+2 > len(data) {
				return nil
			}
			start := int(data[pos])
			left := int(data[pos+1])
			pos += 2
			for c := start; c <= start+left; c++ {
				if gid >= len(charset) {
					break
				}
				if c <= 255 {
					gidByCode[c] = gid
				}
				gid++
			}
		}
	default:
		return nil
	}
	if format&0x80 != 0 {
		if pos >= len(data) {
			return nil
		}
		n := int(data[pos])
		pos++
		for i := 0; i < n; i++ {
			if pos+3 > len(data) {
				return nil
			}
			sidByCode[data[pos]] = int(data[pos+1])<<8 | int(data[pos+2])
			pos += 3
		}
	}

	out := &[256]rune{}
	for code, gid := range gidByCode {
		if r := cffSIDRune(charset[gid], strs); r > 0 {
			out[code] = r
		}
	}
	for code, sid := range sidByCode {
		if r := cffSIDRune(sid, strs); r > 0 {
			out[code] = r
		}
	}
	return out
}

// cffSIDRune 把 SID 解析为 glyph 名再转 Rune；未知名返回 0。
func cffSIDRune(sid int, strs [][]byte) rune {
	var name string
	if sid >= 391 {
		if sid-391 >= len(strs) {
			return 0
		}
		name = string(strs[sid-391])
	} else if sid >= 0 && sid < len(cffStandardStrings) {
		name = cffStandardStrings[sid]
	}
	if name == "" || name == ".notdef" {
		return 0
	}
	if r := GlyphNameRune(name); r > 0 {
		return r
	}
	return 0
}
