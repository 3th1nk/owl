package font

// 内置编码表的差异项：0x20–0x7E 与 0xA0–0xFF 同 Latin-1 直映，
// 表只记录差异位。数据取自 ISO 32000 附录 D（StandardEncoding）
// 与 Microsoft CP1252（WinAnsiEncoding）。

// standardDiff 为 StandardEncoding 相对 Latin-1 的差异。
var standardDiff = map[byte]rune{
	0xA0: ' ', 0xA8: '¨', 0xAF: '¯', 0xAD: '-',
	// 0x80–0x9F 区（Latin-1 未定义）：对齐 CP1252 惯用位。
	0x82: '‚', 0x83: 'ƒ', 0x84: '„', 0x85: '…', 0x86: '†', 0x87: '‡',
	0x88: 'ˆ', 0x89: '‰', 0x8A: 'Š', 0x8B: '‹', 0x8C: 'Œ', 0x8E: 'Ž',
	0x91: '\'', 0x92: '\'', 0x93: '"', 0x94: '"', 0x95: '•', 0x96: '–',
	0x97: '—', 0x98: '˜', 0x99: '™', 0x9A: 'š', 0x9B: '›', 0x9C: 'œ',
	0x9E: 'ž', 0x9F: 'Ÿ',
}

// winAnsiDiff 为 WinAnsiEncoding（CP1252）相对 Latin-1 的差异。
var winAnsiDiff = map[byte]rune{
	0x80: '€', 0x82: '‚', 0x83: 'ƒ', 0x84: '„', 0x85: '…', 0x86: '†',
	0x87: '‡', 0x88: 'ˆ', 0x89: '‰', 0x8A: 'Š', 0x8B: '‹', 0x8C: 'Œ',
	0x8E: 'Ž', 0x91: '\'', 0x92: '\'', 0x93: '"', 0x94: '"', 0x95: '•',
	0x96: '–', 0x97: '—', 0x98: '˜', 0x99: '™', 0x9A: 'š', 0x9B: '›',
	0x9C: 'œ', 0x9E: 'ž', 0x9F: 'Ÿ',
}

// latin1Rune 直接映射；控制区映射为替换符。
func latin1Rune(c byte) rune {
	if c < 0x20 || c == 0x7F {
		return '\uFFFD'
	}
	return rune(c)
}

// standardRune 按标准编码映射。
func standardRune(c byte) rune {
	if r, ok := standardDiff[c]; ok {
		return r
	}
	if c >= 0x20 {
		return rune(c)
	}
	return latin1Rune(c)
}

// winAnsiRune 按 WinAnsi 编码映射。
func winAnsiRune(c byte) rune {
	if r, ok := winAnsiDiff[c]; ok {
		return r
	}
	return latin1Rune(c)
}
