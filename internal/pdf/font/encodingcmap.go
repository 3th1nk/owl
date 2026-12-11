package font

import "sort"

// Type0 的 /Encoding 嵌入 CMap 流判定：Prince 等生成器用 1 字节码的
// Type0（codespace <00> <XX>、cidrange code→CID 恒等线性，与
// OneByteIdentityH 同形态但 CMapName 任意，bug1019475_1）。此前仅按
// CMapName 后缀识别，其余流一律透传不支持 → 按双字节切码全部 miss。
// 本判定读 CMap 内容：codespace 宽度一致且 cidrange/cidchar 合并后
// 恰为恒等（dst0 == lo、区间相接）时返回码宽，否则返回 0。

// EncodingCMapIdentity 返回 Type0 /Encoding 嵌入 CMap 流的恒等码宽
// （1/2/4），映射非线性或结构异常返回 0——返回非 0 时 code 即 CID，
// 调用方按该码宽切分解码（与 OneByteIdentityH 同语义）。
func EncodingCMapIdentity(data string) int {
	return encodingCMapIdentity(data)
}

// encodingCMapIdentity 返回嵌入 Encoding CMap 的恒等码宽（1/2/4），
// 映射非线性或结构异常返回 0。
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
					w := (len(lo) - 2) / 2 // <XX> → 1 字节
					if width == 0 {
						width = w
					} else if width != w {
						return 0 // 混合码宽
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
	// 恒等判定：首段 dst==lo，后续段 dst==lo 且与前一区间相接。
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

// encodingRange 为 cidrange/cidchar 折算的条目。
type encodingRange struct{ lo, hi, dst uint64 }

// hexNum 把十六进制字节序列按大端转数值（溢出无妨）。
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

// EncodingCMapUtf8 判定嵌入 Encoding CMap 是否 UTF-8 变长码
// （Uni-Utf8 类：codespace 覆盖 1/2/3/4 字节段，段宽与首字节 UTF-8
// 前缀一致）。码流即 UTF-8 字节序列，CID=解码后码位（issue18117）。
func EncodingCMapUtf8(data string) bool {
	toks := tokenize(data)
	widths := map[int][2]int{} // 宽 → [该宽段首字节最小, 最大]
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
	// 形态校验：1 字节段首字节 < 0x80；n 字节段首字节落在对应
	// UTF-8 前缀区（2:C0-DF 3:E0-EF 4:F0-F7）。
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
	// 至少含 4 字节段（纯 ASCII 码的 Type0 不走此路径）。
	return saw[2] || saw[3] || saw[4]
}

// EncodingCMap 为嵌入 Encoding CMap 的通用解码结构：codespace 按宽
// 度切分（多 codespace 时同起点取最长匹配，PerfSansCMap 的 1+2 字节
// 混合形态）+ cidrange/cidchar 的 code→CID 映射。
type EncodingCMap struct {
	spaces []encSpace
	ranges []encodingRange // lo 升序
}

type encSpace struct {
	width  int
	lo, hi uint64
}

// ParseEncodingCMap 解析嵌入 Encoding CMap 流；无有效 codespace 或
// 映射时返回 nil（调用方回退双字节恒等）。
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

// Decode 按 codespace 最长匹配切分码流并映射 CID。返回 CID 与原码
// 序列及"该码是否被 cidrange 覆盖"。
func (cm *EncodingCMap) Decode(data []byte) (cids, codes []uint32, mapped []bool) {
	for pos := 0; pos < len(data); {
		// 最长匹配：宽度大的 space 优先。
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
			pos++ // 无合法码：跳字节（对齐 CMap 解码的容错）
			continue
		}
		v := uint64(0)
		for k := 0; k < best; k++ {
			v = v<<8 | uint64(data[pos+k])
		}
		pos += best
		cid, hit := uint32(v), false
		for _, rg := range cm.ranges { // 段少，线性足够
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
