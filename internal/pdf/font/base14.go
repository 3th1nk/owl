package font

import "strings"

// base14 宽度兜底：非嵌入 base14 字体缺 /Widths 时的宽度来源
// （ISO 32000 附录 A 的 14 种标准字体）。poppler Gfx8BitFont 同序：
// /Widths 存在时优先使用；缺失才落这里。宽度表数据见
// base14_widths.go（Adobe AFM 度量），查询以 rune 为键——码位经
// 字体自身编码转 rune 再查表，WinAnsi 高位段（引号、破折号等）由
// 编码表自然覆盖。Symbol/ZapfDingbats 无编码表，不参与。
//
// base14Aliases 覆盖常见非官方名（剥子集前缀并去掉空格后匹配），
// 形态参照 poppler base14FontMap：度量兼容家族（Arial→Helvetica、
// TimesNewRoman→Times、CourierNew→Courier）的连字符/逗号两种连接
// 与 MT/PS 后缀变体。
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

// base14Widths 返回 base14 名匹配的展开宽度表（码位 → 宽度，256 项，
// 未覆盖码位 500 估值兜底）；不匹配时返回 nil。name 为 /BaseFont
// 原始值（含可能的子集前缀）；encoding 与 differences 同 FromDict。
func Base14Widths(name, encoding string, differences map[byte]rune) *Widths {
	table := base14TableOf(name)
	if table == nil {
		return nil
	}
	arr := make([]float64, 256)
	if table.uniform == 0 && table.runes == nil {
		// Symbol/ZapfDingbats：码位直查（Symbol.afm 的 C 列码位即
		// Symbol 编码的码位，不走拉丁字体的 rune 编码桥）。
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
		arr[c] = 500 // 未覆盖码位：缺省估值（ParseSimpleWidths 同兜底）
		if table.uniform != 0 {
			arr[c] = float64(table.uniform)
			continue
		}
		// /Differences 覆盖的码位按替换字形的 rune 查（poppler 以
		// 编码后的 glyph 名查表，rune 相同则宽度相同）。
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

// base14TableOf 规范化字体名并查别名表：剥子集前缀（AAAAAA+）、
// 去空格（"Times New Roman" → "TimesNewRoman"）。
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

// Base14BuiltinEncoding 返回非嵌入 base14 特殊字体的内建编码表
// （Symbol/ZapfDingbats；拉丁 base14 的缺省编码是 Standard，由
// simpleRune 处理，不在此列）。仅用于无 /Encoding 声明的字体
// （poppler 对非嵌入 Type1 缺编码时取 builtinFonts 的
// defaultBaseEnc，Symbol/ZapfDingbats 由此得到符号编码而非
// Standard 直通乱码）。不匹配时返回 nil。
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

// base14Lookup 排序 rune 数组二分查宽度；未命中返回 0。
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
