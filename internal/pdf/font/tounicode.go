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
	lo, hi   uint16
	dst      []rune // 逐项列表；为空时按 dstStr/dstBytes 递增
	dstStr   string
	dstBytes []byte // 递增型 dst 的原始字节（按宽重编码，代理对友好）
	step     bool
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

// parseBFChar 处理 bfchar 段，返回段结束后的词元下标。同 src 键的
// 重复条目后写覆盖——生成器损坏的表（issue6286，src 乱序、dst 全局
// 递增）中正确条目多在后方，覆盖恰得正确值，与 poppler 实测一致。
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
		case strings.HasPrefix(dst, "/"): // 字形名 dst：经 AGL 映射
			if r := GlyphNameRune(strings.TrimPrefix(dst, "/")); r > 0 {
				val = string(r)
			}
		}
		if len(src) == 4 { // <XX> 单字节
			if len(code) >= 1 {
				m.single[byte(code[0])] = val
			}
		} else if len(code) >= 2 { // <XXXX> 双字节
			if cid := uint16(code[0])<<8 | uint16(code[1]); len(dst) > 0 {
				m.double[cid] = val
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
			// 逐项列表：[<XXXX> <XXXX> ...]（dst 串可含 UTF-16BE 代理对）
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

// MapDouble 按双字节码点映射（CID → Unicode）。表未覆盖的 CID 不产
// 出——poppler 对 ToUnicode miss 同样跳过（issue5874：owl 的 FFFD
// 是纯噪声字符，poppler 侧不存在）。
func (m *CMap) MapDouble(data []byte) string {
	s, _ := m.DecodeDouble(data, false)
	return s
}

// DecodeDouble 同 MapDouble 并报告逻辑序标记。**定性（2026-12-11，
// 暂不启用）**：单 CID 多字符 dst（lam-alef 连字等）规范上为逻辑
// 序（ISO 32000 9.10.3），直出不再反转可修复 poppler 系的连字颠
// 倒（构造 PDF 实测 poppler 输出 0623 0644、规范序 0644 0623；
// PDFBox/Docling 直出正确）；但视觉序 dst 的生成器真实存在
// （basmala 类呈现形连写，poppler 反转后才与参照一致），直出会
// 掉 4 个样本分。dst 序无法静态判定，跟随 poppler 口径（恒
// false），双模式判定留待后续。
func (m *CMap) DecodeDouble(data []byte, logicalEnabled bool) (string, bool) {
	var b strings.Builder
	logical := false
	for i := 0; i+1 < len(data); i += 2 {
		cid := uint16(data[i])<<8 | uint16(data[i+1])
		if s, ok := m.lookup(cid); ok {
			if logicalEnabled && len([]rune(s)) > 1 {
				logical = true // 单码位 dst 多字符（连字）：dst 逻辑序直出
			}
			b.WriteString(s)
		}
	}
	return b.String(), logical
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
			if len(r.dstBytes) > 2 {
				// 递增型 dst 按原始字节宽重编码（UTF-16BE 代理对/多
				// rune 步进均正确）：dst 十六进制整数 + 偏移。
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

// Empty 判定 CMap 是否不含任何可用映射——空 CMap（损坏或 filter
// 缺失导致解析全空）不参与覆盖，保住调用方的恒等回退。
func (m *CMap) Empty() bool {
	return len(m.single) == 0 && len(m.double) == 0 && len(m.ranges) == 0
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

// utf16Decode 把 UTF-16BE 字节解码为文本：代理对合并（星光面字符
// 经 bfrange 数组 dst 大量出现，issue7426）；单个尾字节按 Latin-1
// 直映（hexValue 尾半字节补 0 的产物；<20>→空格场景）。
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
