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
					ranges = append(ranges, encodingRange{l, h, atoiTok(dst)})
				}
				i += 3
			}
		case "begincidchar":
			for i+2 < len(toks) && toks[i+1] != "endcidchar" {
				code, dst := toks[i+1], toks[i+2]
				if isHexTok(code) && isIntTok(dst) {
					c := hexNum(hexValue(code))
					ranges = append(ranges, encodingRange{c, c, atoiTok(dst)})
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
type encodingRange struct{ lo, hi, dst int }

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
