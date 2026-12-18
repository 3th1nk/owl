package font

import (
	"strconv"
	"strings"
)

// Diffs of the built-in encoding tables: 0x20-0x7E and 0xA0-0xFF map directly
// like Latin-1, so the tables record only differing positions. Data from
// ISO 32000 Annex D (StandardEncoding) and Microsoft CP1252 (WinAnsiEncoding).

// standardDiff holds StandardEncoding's differences from Latin-1.
var standardDiff = map[byte]rune{
	0xA0: ' ', 0xA8: '¨', 0xAF: '¯', 0xAD: '-',
	// 0x80-0x9F range (undefined in Latin-1): aligned to the usual CP1252 positions.
	0x82: '‚', 0x83: 'ƒ', 0x84: '„', 0x85: '…', 0x86: '†', 0x87: '‡',
	0x88: 'ˆ', 0x89: '‰', 0x8A: 'Š', 0x8B: '‹', 0x8C: 'Œ', 0x8E: 'Ž',
	0x91: '\'', 0x92: '\'', 0x93: '"', 0x94: '"', 0x95: '•', 0x96: '–',
	0x97: '—', 0x98: '˜', 0x99: '™', 0x9A: 'š', 0x9B: '›', 0x9C: 'œ',
	0x9E: 'ž', 0x9F: 'Ÿ',
}

// winAnsiDiff holds WinAnsiEncoding's differences from Latin-1. Per spec
// Annex D, 0xAD is hyphen (U+002D), unlike CP1252's soft hyphen (U+00AD) --
// previously passed through per CP1252; poppler outputs '-'.
var winAnsiDiff = map[byte]rune{
	0x80: '€', 0x82: '‚', 0x83: 'ƒ', 0x84: '„', 0x85: '…', 0x86: '†',
	0x87: '‡', 0x88: 'ˆ', 0x89: '‰', 0x8A: 'Š', 0x8B: '‹', 0x8C: 'Œ',
	0x8E: 'Ž', 0x91: '\'', 0x92: '\'', 0x93: '"', 0x94: '"', 0x95: '•',
	0x96: '–', 0x97: '—', 0x98: '˜', 0x99: '™', 0x9A: 'š', 0x9B: '›',
	0x9C: 'œ', 0x9E: 'ž', 0x9F: 'Ÿ', 0xAD: '-',
}

// macRomanDiff is the byte->Rune mapping for MacRomanEncoding (ISO 32000
// Annex D.3) in the 0x80-0xFF range (0x20-0x7E matches ASCII and uses the
// default path). Data source: Adobe AGL, checked against pdf.js glyphlist.js
// (NOTICE item 7).
var macRomanDiff = map[byte]rune{
	0x80: 0x00C4, // Adieresis
	0x81: 0x00C5, // Aring
	0x82: 0x00C7, // Ccedilla
	0x83: 0x00C9, // Eacute
	0x84: 0x00D1, // Ntilde
	0x85: 0x00D6, // Odieresis
	0x86: 0x00DC, // Udieresis
	0x87: 0x00E1, // aacute
	0x88: 0x00E0, // agrave
	0x89: 0x00E2, // acircumflex
	0x8A: 0x00E4, // adieresis
	0x8B: 0x00E3, // atilde
	0x8C: 0x00E5, // aring
	0x8D: 0x00E7, // ccedilla
	0x8E: 0x00E9, // eacute
	0x8F: 0x00E8, // egrave
	0x90: 0x00EA, // ecircumflex
	0x91: 0x00EB, // edieresis
	0x92: 0x00ED, // iacute
	0x93: 0x00EC, // igrave
	0x94: 0x00EE, // icircumflex
	0x95: 0x00EF, // idieresis
	0x96: 0x00F1, // ntilde
	0x97: 0x00F3, // oacute
	0x98: 0x00F2, // ograve
	0x99: 0x00F4, // ocircumflex
	0x9A: 0x00F6, // odieresis
	0x9B: 0x00F5, // otilde
	0x9C: 0x00FA, // uacute
	0x9D: 0x00F9, // ugrave
	0x9E: 0x00FB, // ucircumflex
	0x9F: 0x00FC, // udieresis
	0xA0: 0x2020, // dagger
	0xA1: 0x00B0, // degree
	0xA2: 0x00A2, // cent
	0xA3: 0x00A3, // sterling
	0xA4: 0x00A7, // section
	0xA5: 0x2022, // bullet
	0xA6: 0x00B6, // paragraph
	0xA7: 0x00DF, // germandbls
	0xA8: 0x00AE, // registered
	0xA9: 0x00A9, // copyright
	0xAA: 0x2122, // trademark
	0xAB: 0x00B4, // acute
	0xAC: 0x00A8, // dieresis
	0xAD: 0x2260, // notequal
	0xAE: 0x00C6, // AE
	0xAF: 0x00D8, // Oslash
	0xB0: 0x221E, // infinity
	0xB1: 0x00B1, // plusminus
	0xB2: 0x2264, // lessequal
	0xB3: 0x2265, // greaterequal
	0xB4: 0x00A5, // yen
	0xB5: 0x00B5, // mu
	0xB6: 0x2202, // partialdiff
	0xB7: 0x2211, // summation
	0xB8: 0x220F, // product
	0xB9: 0x03C0, // pi
	0xBA: 0x222B, // integral
	0xBB: 0x00AA, // ordfeminine
	0xBC: 0x00BA, // ordmasculine
	0xBD: 0x2126, // Omega
	0xBE: 0x00E6, // ae
	0xBF: 0x00F8, // oslash
	0xC0: 0x00BF, // questiondown
	0xC1: 0x00A1, // exclamdown
	0xC2: 0x00AC, // logicalnot
	0xC3: 0x221A, // radical
	0xC4: 0x0192, // florin
	0xC5: 0x2248, // approxequal
	0xC6: 0x2206, // Delta
	0xC7: 0x00AB, // guillemotleft
	0xC8: 0x00BB, // guillemotright
	0xC9: 0x2026, // ellipsis
	0xCA: 0x0020, // space
	0xCB: 0x00C0, // Agrave
	0xCC: 0x00C3, // Atilde
	0xCD: 0x00D5, // Otilde
	0xCE: 0x0152, // OE
	0xCF: 0x0153, // oe
	0xD0: 0x2013, // endash
	0xD1: 0x2014, // emdash
	0xD2: 0x201C, // quotedblleft
	0xD3: 0x201D, // quotedblright
	0xD4: 0x2018, // quoteleft
	0xD5: 0x2019, // quoteright
	0xD6: 0x00F7, // divide
	0xD7: 0x25CA, // lozenge
	0xD8: 0x00FF, // ydieresis
	0xD9: 0x0178, // Ydieresis
	0xDA: 0x2044, // fraction
	0xDB: 0x00A4, // currency
	0xDC: 0x2039, // guilsinglleft
	0xDD: 0x203A, // guilsinglright
	0xDE: 0xFB01, // fi
	0xDF: 0xFB02, // fl
	0xE0: 0x2021, // daggerdbl
	0xE1: 0x00B7, // periodcentered
	0xE2: 0x201A, // quotesinglbase
	0xE3: 0x201E, // quotedblbase
	0xE4: 0x2030, // perthousand
	0xE5: 0x00C2, // Acircumflex
	0xE6: 0x00CA, // Ecircumflex
	0xE7: 0x00C1, // Aacute
	0xE8: 0x00CB, // Edieresis
	0xE9: 0x00C8, // Egrave
	0xEA: 0x00CD, // Iacute
	0xEB: 0x00CE, // Icircumflex
	0xEC: 0x00CF, // Idieresis
	0xED: 0x00CC, // Igrave
	0xEE: 0x00D3, // Oacute
	0xEF: 0x00D4, // Ocircumflex
	0xF0: 0xF8FF, // apple
	0xF1: 0x00D2, // Ograve
	0xF2: 0x00DA, // Uacute
	0xF3: 0x00DB, // Ucircumflex
	0xF4: 0x00D9, // Ugrave
	0xF5: 0x0131, // dotlessi
	0xF6: 0x02C6, // circumflex
	0xF7: 0x02DC, // tilde
	0xF8: 0x00AF, // macron
	0xF9: 0x02D8, // breve
	0xFA: 0x02D9, // dotaccent
	0xFB: 0x02DA, // ring
	0xFC: 0x00B8, // cedilla
	0xFD: 0x02DD, // hungarumlaut
	0xFE: 0x02DB, // ogonek
	0xFF: 0x02C7, // caron
}

// latin1Rune maps directly; control characters map to the replacement character.
func latin1Rune(c byte) rune {
	if c < 0x20 || c == 0x7F {
		return '\uFFFD'
	}
	return rune(c)
}

// standardRune maps via StandardEncoding.
func standardRune(c byte) rune {
	if r, ok := standardDiff[c]; ok {
		return r
	}
	if c >= 0x20 {
		return rune(c)
	}
	return latin1Rune(c)
}

// winAnsiRune maps via WinAnsiEncoding.
func winAnsiRune(c byte) rune {
	if r, ok := winAnsiDiff[c]; ok {
		return r
	}
	return latin1Rune(c)
}

// macRomanRune maps via MacRomanEncoding (0x20-0x7E matches ASCII and uses the default).
func macRomanRune(c byte) rune {
	if r, ok := macRomanDiff[c]; ok {
		return r
	}
	if c >= 0x20 {
		return rune(c)
	}
	return latin1Rune(c)
}

// glyphNames maps PDF glyph names to Runes: covers the common name set in
// /Differences arrays (WinAnsi names from ISO 32000 Annex D and common AGL
// names). Compiled by checking names against spec code positions (verified
// 2026-12-11).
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

// GlyphNameRune resolves a glyph name to a Rune: uniXXXX/uXXXX variants take
// the code point directly, others look up the built-in name table; unknown
// names return -1.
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

// DingbatsNameRune resolves ZapfDingbats-specific glyph names (aNN, not in
// AGL) to a Rune; returns 0 if not found. Call only in the ZapfDingbats font
// context -- aNN is also a code-position naming convention in Type 3 and other
// fonts, so a global mapping would mismatch.
func DingbatsNameRune(name string) rune {
	if r, ok := dingbatsNames[name]; ok {
		return r
	}
	return 0
}

// WinAnsiRunes returns the code -> rune table for WinAnsiEncoding (CP1252)
// over 0-255 (for the write path: reverse-lookup a rune to a code, then take
// its width/write the content stream). The table shares its source with the
// decode path (winAnsiDiff + Latin-1 default); position 0 is 0.
func WinAnsiRunes() *[256]rune {
	var arr [256]rune
	for c := 0; c < 256; c++ {
		if c < 0x20 || c == 0x7F {
			continue
		}
		if r := winAnsiRune(byte(c)); r > 0 {
			arr[c] = r
		}
	}
	return &arr
}
