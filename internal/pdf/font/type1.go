package font

import "bytes"

// Type 1 字体程序（/FontFile，PFB 或裸 PS）的内建编码解析：文本提取
// 只需明文段的 /Encoding 数组（code → glyph 名 → Rune）。加密段
//（eexec，/Private 与 /CharStrings）不涉及。明文段以 "eexec" 为界
//（issue6231_1 的 TeX CMR10/CMMI10 子集：/Encoding 为 `256 array`
// + `dup N /name put` 序列，只列实际用到的码位）。

// type1BuiltinEncoding 解析 Type 1 明文段的 /Encoding，返回码位 →
// Rune（未映射为 0）。/Encoding 引用 StandardEncoding 时返回 nil
// （调用方的 Standard 缺省即正确）。解析失败返回 nil。
func type1BuiltinEncoding(data []byte) *[256]rune {
	end := bytes.Index(data, []byte("eexec"))
	if end < 0 {
		return nil
	}
	plain := data[:end]
	enc := bytes.Index(plain, []byte("/Encoding"))
	if enc < 0 {
		return nil
	}
	rest := plain[enc+len("/Encoding"):]

	// /Encoding StandardEncoding def：引用标准编码（Standard 缺省
	// 已覆盖），返回 nil 让调用方走缺省。
	std := bytes.Index(rest, []byte("StandardEncoding"))
	arr := bytes.Index(rest, []byte("array"))
	if arr < 0 {
		return nil
	}
	if std >= 0 && std < arr {
		return nil
	}
	body := rest[arr+len("array"):]

	out := &[256]rune{}
	// 逐条 `dup N /name put`。初始化 for 循环（/.notdef put）、
	// readonly def 等其他 token 天然跳过。
	i := 0
	for i+4 < len(body) {
		d := bytes.Index(body[i:], []byte("dup"))
		if d < 0 {
			break
		}
		i += d + 3
		n, adv := scanInt(body[i:])
		if adv == 0 {
			break
		}
		i += adv
		name, m := scanName(body[i:])
		if m <= 0 {
			break
		}
		i += m
		if n >= 0 && n < 256 {
			if r := GlyphNameRune(name); r > 0 {
				out[n] = r
			}
		}
	}
	return out
}

// scanInt 从 pos 起读一个十进制整数字面量，返回数值与消耗长度。
func scanInt(b []byte) (int, int) {
	i := 0
	for i < len(b) && b[i] == ' ' {
		i++
	}
	start := i
	n := 0
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		n = n*10 + int(b[i]-'0')
		i++
	}
	if i == start {
		return 0, 0
	}
	return n, i
}

// scanName 从 pos 起读一个 /Name（PostScript 字面名），返回名字
// 内容与消耗长度。
func scanName(b []byte) (string, int) {
	i := 0
	for i < len(b) && b[i] == ' ' {
		i++
	}
	if i >= len(b) || b[i] != '/' {
		return "", 0
	}
	i++
	start := i
	for i < len(b) {
		c := b[i]
		if c == ' ' || c == '\n' || c == '\r' || c == '/' || c == '{' ||
			c == '}' || c == '[' || c == ']' || c == '(' || c == ')' {
			break
		}
		i++
	}
	if i == start {
		return "", 0
	}
	return string(b[start:i]), i
}
