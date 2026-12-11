package font

import (
	"strconv"
	"strings"
)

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

// glyphNames 为 PDF glyph 名到 Rune 的映射：覆盖 /Differences 数组
// 里常见的名字集（ISO 32000 附录 D 的 WinAnsi 名与 Agl 常用名）。
// 数据按名与码位的规范对照整理（2026-12-11 核对）。
var glyphNames = map[string]rune{
	"space": 0x20, "exclam": '!', "quotedbl": '"', "numbersign": '#',
	"dollar": '$', "percent": '%', "ampersand": '&', "quotesingle": '\'',
	"parenleft": '(', "parenright": ')', "asterisk": '*', "plus": '+',
	"comma": ',', "hyphen": '-', "period": '.', "slash": '/',
	"zero": '0', "one": '1', "two": '2', "three": '3', "four": '4',
	"five": '5', "six": '6', "seven": '7', "eight": '8', "nine": '9',
	"colon": ':', "semicolon": ';', "less": '<', "equal": '=', "greater": '>',
	"question": '?', "at": '@',
	"bracketleft": '[', "backslash": '\\', "bracketright": ']',
	"asciicircum": '^', "underscore": '_', "grave": '`',
	"braceleft": '{', "bar": '|', "braceright": '}', "asciitilde": '~',
	"A": 'A', "B": 'B', "C": 'C', "D": 'D', "E": 'E', "F": 'F', "G": 'G',
	"H": 'H', "I": 'I', "J": 'J', "K": 'K', "L": 'L', "M": 'M', "N": 'N',
	"O": 'O', "P": 'P', "Q": 'Q', "R": 'R', "S": 'S', "T": 'T', "U": 'U',
	"V": 'V', "W": 'W', "X": 'X', "Y": 'Y', "Z": 'Z',
	"a": 'a', "b": 'b', "c": 'c', "d": 'd', "e": 'e', "f": 'f', "g": 'g',
	"h": 'h', "i": 'i', "j": 'j', "k": 'k', "l": 'l', "m": 'm', "n": 'n',
	"o": 'o', "p": 'p', "q": 'q', "r": 'r', "s": 's', "t": 't', "u": 'u',
	"v": 'v', "w": 'w', "x": 'x', "y": 'y', "z": 'z',
	"exclamdown": 0xA1, "cent": 0xA2, "sterling": 0xA3, "currency": 0xA4,
	"yen": 0xA5, "brokenbar": 0xA6, "section": 0xA7, "dieresis": 0xA8,
	"copyright": 0xA9, "ordfeminine": 0xAA, "guillemotleft": 0xAB,
	"logicalnot": 0xAC, "registered": 0xAE, "macron": 0xAF, "degree": 0xB0,
	"plusminus": 0xB1, "superscripttwo": 0xB2, "superscriptthree": 0xB3,
	"acute": 0xB4, "mu": 0xB5, "paragraph": 0xB6, "periodcentered": 0xB7,
	"cedilla": 0xB8, "superscriptone": 0xB9, "ordmasculine": 0xBA,
	"guillemotright": 0xBB, "onequarter": 0xBC, "onehalf": 0xBD,
	"threequarters": 0xBE, "questiondown": 0xBF,
	"Agrave": 0xC0, "Aacute": 0xC1, "Acircumflex": 0xC2, "Atilde": 0xC3,
	"Adieresis": 0xC4, "Aring": 0xC5, "AE": 0xC6, "Ccedilla": 0xC7,
	"Egrave": 0xC8, "Eacute": 0xC9, "Ecircumflex": 0xCA, "Edieresis": 0xCB,
	"Igrave": 0xCC, "Iacute": 0xCD, "Icircumflex": 0xCE, "Idieresis": 0xCF,
	"Eth": 0xD0, "Ntilde": 0xD1, "Ograve": 0xD2, "Oacute": 0xD3,
	"Ocircumflex": 0xD4, "Otilde": 0xD5, "Odieresis": 0xD6, "multiply": 0xD7,
	"Oslash": 0xD8, "Ugrave": 0xD9, "Uacute": 0xDA, "Ucircumflex": 0xDB,
	"Udieresis": 0xDC, "Yacute": 0xDD, "Thorn": 0xDE, "germandbls": 0xDF,
	"agrave": 0xE0, "aacute": 0xE1, "acircumflex": 0xE2, "atilde": 0xE3,
	"adieresis": 0xE4, "aring": 0xE5, "ae": 0xE6, "ccedilla": 0xE7,
	"egrave": 0xE8, "eacute": 0xE9, "ecircumflex": 0xEA, "edieresis": 0xEB,
	"igrave": 0xEC, "iacute": 0xED, "icircumflex": 0xEE, "idieresis": 0xEF,
	"eth": 0xF0, "ntilde": 0xF1, "ograve": 0xF2, "oacute": 0xF3,
	"ocircumflex": 0xF4, "otilde": 0xF5, "odieresis": 0xF6, "divide": 0xF7,
	"oslash": 0xF8, "ugrave": 0xF9, "uacute": 0xFA, "ucircumflex": 0xFB,
	"udieresis": 0xFC, "yacute": 0xFD, "thorn": 0xFE, "ydieresis": 0xFF,
	"Euro":           0x80,
	"quotesinglbase": 0x82, "quotedblbase": 0x84, "ellipsis": 0x85,
	"dagger": 0x86, "daggerdbl": 0x87, "circumflexperthousand": 0x88,
	"perthousand": 0x89, "Scaron": 0x8A, "guilsinglleft": 0x8B,
	"OE": 0x8C, "Zcaron": 0x8E, "quoteleft": 0x91, "quoteright": 0x92,
	"quotedblleft": 0x93, "quotedblright": 0x94, "bullet": 0x95,
	"endash": 0x96, "emdash": 0x97, "tildeperthousand": 0x98,
	"trademark": 0x99, "scaron": 0x9A, "guilsinglright": 0x9B,
	"oe": 0x9C, "zcaron": 0x9E, "ydieresis2": 0x9F,
	"florin": 0x83, "Gold": 0x80,
}

// glyphNameRune 把 glyph 名解析为 Rune：uniXXXX/uXXXX 变体直接取码点，
// 其余查内置名表；未知名返回 -1。
func GlyphNameRune(name string) rune {
	if strings.HasPrefix(name, "uni") && len(name) >= 7 && len(name)%2 == 1 {
		if v, err := strconv.ParseUint(name[3:], 16, 32); err == nil && v <= 0x10FFFF && !(v >= 0xD800 && v <= 0xDFFF) {
			return rune(v)
		}
	}
	if strings.HasPrefix(name, "u") && len(name) >= 5 {
		if v, err := strconv.ParseUint(name[1:], 16, 32); err == nil && v <= 0x10FFFF && !(v >= 0xD800 && v <= 0xDFFF) {
			return rune(v)
		}
	}
	if r, ok := glyphNames[name]; ok {
		return r
	}
	return -1
}
