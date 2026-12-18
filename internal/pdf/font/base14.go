package font

import "strings"

// base14 width fallback: width source for non-embedded base14 fonts lacking
// /Widths (the 14 standard fonts in ISO 32000 Annex A). Same order as poppler
// Gfx8BitFont: use /Widths when present, fall back here only when missing.
// Width table data lives in base14_widths.go (Adobe AFM metrics) and is keyed
// by rune -- code points are converted to runes via the font's own encoding
// before lookup, so WinAnsi high positions (quotes, dashes, etc.) are covered
// naturally by the encoding table. Symbol/ZapfDingbats have no encoding table
// here and do not participate.
//
// base14Aliases covers common unofficial names (matched after stripping the
// subset prefix and removing spaces), modeled on poppler base14FontMap:
// hyphen and comma variants plus MT/PS suffixes for metric-compatible families
// (Arial -> Helvetica, TimesNewRoman -> Times, CourierNew -> Courier).
var base14Aliases = map[string]string{
	"Symbol":                       "Symbol",
	"Symbol,Bold":                  "Symbol",
	"Symbol,BoldItalic":            "Symbol",
	"Symbol,Italic":                "Symbol",
	"SymbolMT":                     "Symbol",
	"SymbolMT,Bold":                "Symbol",
	"SymbolMT,BoldItalic":          "Symbol",
	"SymbolMT,Italic":              "Symbol",
	"ZapfDingbats":                 "ZapfDingbats",
	"Arial":                        "Helvetica",
	"Arial,Bold":                   "Helvetica-Bold",
	"Arial,BoldItalic":             "Helvetica-BoldOblique",
	"Arial,Italic":                 "Helvetica-Oblique",
	"Arial-Bold":                   "Helvetica-Bold",
	"Arial-BoldItalic":             "Helvetica-BoldOblique",
	"Arial-BoldItalicMT":           "Helvetica-BoldOblique",
	"Arial-BoldMT":                 "Helvetica-Bold",
	"Arial-Italic":                 "Helvetica-Oblique",
	"Arial-ItalicMT":               "Helvetica-Oblique",
	"ArialMT":                      "Helvetica",
	"Courier":                      "Courier",
	"Courier,Bold":                 "Courier-Bold",
	"Courier,BoldItalic":           "Courier-BoldOblique",
	"Courier,Italic":               "Courier-Oblique",
	"Courier-Bold":                 "Courier-Bold",
	"Courier-BoldOblique":          "Courier-BoldOblique",
	"Courier-Oblique":              "Courier-Oblique",
	"CourierNew":                   "Courier",
	"CourierNew,Bold":              "Courier-Bold",
	"CourierNew,BoldItalic":        "Courier-BoldOblique",
	"CourierNew,Italic":            "Courier-Oblique",
	"CourierNew-Bold":              "Courier-Bold",
	"CourierNew-BoldItalic":        "Courier-BoldOblique",
	"CourierNew-Italic":            "Courier-Oblique",
	"CourierNewPS-BoldItalicMT":    "Courier-BoldOblique",
	"CourierNewPS-BoldMT":          "Courier-Bold",
	"CourierNewPS-ItalicMT":        "Courier-Oblique",
	"CourierNewPSMT":               "Courier",
	"Helvetica":                    "Helvetica",
	"Helvetica,Bold":               "Helvetica-Bold",
	"Helvetica,BoldItalic":         "Helvetica-BoldOblique",
	"Helvetica,Italic":             "Helvetica-Oblique",
	"Helvetica-Bold":               "Helvetica-Bold",
	"Helvetica-BoldItalic":         "Helvetica-BoldOblique",
	"Helvetica-BoldOblique":        "Helvetica-BoldOblique",
	"Helvetica-Italic":             "Helvetica-Oblique",
	"Helvetica-Oblique":            "Helvetica-Oblique",
	"Times-Bold":                   "Times-Bold",
	"Times-BoldItalic":             "Times-BoldItalic",
	"Times-Italic":                 "Times-Italic",
	"Times-Roman":                  "Times-Roman",
	"TimesNewRoman":                "Times-Roman",
	"TimesNewRoman,Bold":           "Times-Bold",
	"TimesNewRoman,BoldItalic":     "Times-BoldItalic",
	"TimesNewRoman,Italic":         "Times-Italic",
	"TimesNewRoman-Bold":           "Times-Bold",
	"TimesNewRoman-BoldItalic":     "Times-BoldItalic",
	"TimesNewRoman-Italic":         "Times-Italic",
	"TimesNewRomanPS":              "Times-Roman",
	"TimesNewRomanPS-Bold":         "Times-Bold",
	"TimesNewRomanPS-BoldItalic":   "Times-BoldItalic",
	"TimesNewRomanPS-BoldItalicMT": "Times-BoldItalic",
	"TimesNewRomanPS-BoldMT":       "Times-Bold",
	"TimesNewRomanPS-Italic":       "Times-Italic",
	"TimesNewRomanPS-ItalicMT":     "Times-Italic",
	"TimesNewRomanPSMT":            "Times-Roman",
	"TimesNewRomanPSMT,Bold":       "Times-Bold",
	"TimesNewRomanPSMT,BoldItalic": "Times-BoldItalic",
	"TimesNewRomanPSMT,Italic":     "Times-Italic",
}

// Base14Widths returns the expanded width table for a matching base14 name
// (code -> width, 256 entries; uncovered codes fall back to an estimated 500);
// returns nil on no match. name is the raw /BaseFont value (including any
// subset prefix); encoding and differences are as in FromDict.
func Base14Widths(name, encoding string, differences map[byte]rune) *Widths {
	table := base14TableOf(name)
	if table == nil {
		return nil
	}
	arr := make([]float64, 256)
	if table.uniform == 0 && table.runes == nil {
		// Symbol/ZapfDingbats: direct code lookup (the C column codes in
		// Symbol.afm are Symbol-encoding codes, not the Latin rune bridge).
		widths := (*[256]uint16)(table.custom)
		for c := 0; c < 256; c++ {
			arr[c] = 500
			if w := widths[c]; w != 0 {
				arr[c] = float64(w)
			}
		}
		return ParseSimpleWidths(0, arr, 0)
	}
	for c := 0; c < 256; c++ {
		arr[c] = 500 // uncovered code: default estimate (same fallback as ParseSimpleWidths)
		if table.uniform != 0 {
			arr[c] = float64(table.uniform)
			continue
		}
		// Codes overridden by /Differences look up the replacement glyph's
		// rune (poppler looks up by encoded glyph name; same rune implies same width).
		r := rune(0)
		if differences != nil {
			if v, ok := differences[byte(c)]; ok {
				r = v
			}
		}
		if r == 0 {
			r = simpleRune(encoding, byte(c))
		}
		if w := base14Lookup(table, r); w > 0 {
			arr[c] = float64(w)
		}
	}
	return ParseSimpleWidths(0, arr, 0)
}

// base14TableOf normalizes the font name and looks it up in the alias map:
// strips the subset prefix (AAAAAA+) and removes spaces
// ("Times New Roman" -> "TimesNewRoman").
func base14TableOf(name string) *base14Table {
	if i := strings.IndexByte(name, '+'); i > 0 && i <= 7 {
		name = name[i+1:]
	}
	name = strings.ReplaceAll(name, " ", "")
	switch base14Aliases[name] {
	case "Symbol":
		return &base14Table{custom: &symbolWidths}
	case "ZapfDingbats":
		return &base14Table{custom: &zapfDingbatsWidths}
	}
	if t, ok := base14Fonts[base14Aliases[name]]; ok {
		return &t
	}
	return nil
}

// Base14BuiltinEncoding returns the built-in encoding table of non-embedded
// base14 special fonts (Symbol/ZapfDingbats; Latin base14 fonts default to
// Standard, handled by simpleRune, and are not included). Used only for fonts
// without an /Encoding declaration (poppler takes builtinFonts'
// defaultBaseEnc for non-embedded Type1 fonts lacking encoding, giving
// Symbol/ZapfDingbats their symbol encoding rather than Standard passthrough
// garbage). Returns nil on no match.
func Base14BuiltinEncoding(name, encoding string) *[256]rune {
	if encoding != "" {
		return nil
	}
	if i := strings.IndexByte(name, '+'); i > 0 && i <= 7 {
		name = name[i+1:]
	}
	name = strings.ReplaceAll(name, " ", "")
	switch base14Aliases[name] {
	case "Symbol":
		return &symbolEncoding
	case "ZapfDingbats":
		return &zapfDingbatsEncoding
	}
	return nil
}

// base14Lookup binary-searches the sorted rune array for a width; returns 0 on miss.
func base14Lookup(t *base14Table, r rune) uint16 {
	if t.runes == nil {
		return 0
	}
	lo, hi := 0, len(t.runes)
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		switch {
		case t.runes[m] < r:
			lo = m + 1
		case t.runes[m] > r:
			hi = m
		default:
			return t.widths[m]
		}
	}
	return 0
}
