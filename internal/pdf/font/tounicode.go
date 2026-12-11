package font

import (
	"strconv"
	"strings"
)

// CMap 为 ToUnicode CMap 的解析结果：编码值 → Unicode 字符串。
type CMap struct {
	single map[byte]string   // 单字节码点（bfchar 1 字节源）
	double map[uint16]string // 双字节码点（CID）
	ranges []cmapRange       // bfrange 区间
}

type cmapRange struct {
	lo, hi uint16
	dst    []rune // 逐项列表；为空时按 dstStart 递增
	dstStr string
	step   bool
}

// ParseCMap 解析 ToUnicode CMap 文本（PostScript 语法子集）：
// 只提取 beginbfchar/endbfchar 与 beginbfrange/endbfrange 段。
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

// tokenize 把 CMap 文本切成词元：十六进制串 <...>、名字/数字、标点。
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

// isDelim 判断 PostScript 定界符。
func isDelim(c byte) bool {
	return c == '(' || c == ')' || c == '<' || c == '>' || c == '[' ||
		c == ']' || c == '{' || c == '}' || c == '/'
}

// parseBFChar 处理 bfchar 段，返回段结束后的词元下标。
func parseBFChar(toks []string, i int, m *CMap) int {
	for i+2 < len(toks) {
		if toks[i] == "endbfchar" {
			return i
		}
		src, dst := toks[i], toks[i+1]
		if !strings.HasPrefix(src, "<") || !strings.HasPrefix(dst, "<") {
			i++
			continue
		}
		code := hexValue(src)
		if len(src) == 4 { // <XX> 单字节
			if len(code) >= 1 {
				m.single[byte(code[0])] = utf16Decode(hexValue(dst))
			}
		} else if len(code) >= 2 { // <XXXX> 双字节
			if cid := uint16(code[0])<<8 | uint16(code[1]); len(dst) > 0 {
				m.double[cid] = utf16Decode(hexValue(dst))
			}
		}
		i += 2
	}
	return i
}

// parseBFRange 处理 bfrange 段。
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
			// 逐项列表：[<XXXX> <XXXX> ...]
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
			start := hexPair(dst)
			if start >= 0 {
				r.dstStr = string(rune(start))
				r.step = true
			}
		}
		m.ranges = append(m.ranges, r)
		i += 3
	}
	return i
}

// MapDouble 按双字节码点映射（CID → Unicode）。
func (m *CMap) MapDouble(data []byte) string {
	var b strings.Builder
	for i := 0; i+1 < len(data); i += 2 {
		cid := uint16(data[i])<<8 | uint16(data[i+1])
		if s, ok := m.lookup(cid); ok {
			b.WriteString(s)
		} else {
			b.WriteRune('\uFFFD')
		}
	}
	return b.String()
}

// OverrideSingle 用单字节 CMap 覆盖内置编码的解码结果：
// bfchar 精确表与单字节 bfrange 区间均参与。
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

// lookup 查单码点：精确表 → 区间。第二个返回值表示是否命中。
func (m *CMap) lookup(cid uint16) (string, bool) {
	if s, ok := m.double[cid]; ok {
		return s, true
	}
	for _, r := range m.ranges {
		if cid < r.lo || cid > r.hi {
			continue
		}
		if r.step {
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

// hexValue 把 <XXXX> 词元转为字节序列。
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

// hexPair 取 <XXXX> 的首个双字节值，失败返回 -1。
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

// utf16Decode 把 UTF-16BE 字节解码为文本。
func utf16Decode(data []byte) string {
	if len(data) < 2 {
		return ""
	}
	var b strings.Builder
	for i := 0; i+1 < len(data); i += 2 {
		b.WriteRune(rune(data[i])<<8 | rune(data[i+1]))
	}
	return b.String()
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
