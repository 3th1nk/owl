package xlsx

import (
	"encoding/xml"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/3th1nk/owl/internal/ooxml"
)

// resolveCellText 按 t 属性把单元格的值文本解析为可读文本
// （对齐 craft-xlsx cell() 的类型分派）。数值按样式的数字格式渲染
// （见 format.go）；显示文本经缩放或舍入而偏离原值时，原始数值留在
// cell.Raw 供调用方无损取值。
func resolveCellText(cell *Cell, v string, shared []string, styles *Styles) string {
	v = strings.TrimSpace(v)
	switch cell.typed {
	case "s": // sharedStrings 索引
		if idx, err := strconv.Atoi(v); err == nil && idx >= 0 && idx < len(shared) {
			return shared[idx]
		}
		if v == "" {
			return ""
		}
		return v
	case "str": // 公式的文本结果
		return decodeXString(v)
	case "inlineStr": // is 内文本
		return decodeXString(v)
	case "b":
		if v == "1" || strings.EqualFold(v, "true") {
			return "true"
		}
		return "false"
	case "e": // 错误原样，如 #DIV/0!
		return v
	case "d": // ISO 日期字符串原样
		return v
	default: // n：数值，按数字格式渲染
		if v == "" {
			return ""
		}
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
			return v
		}
		if styles != nil {
			text, formatted := styles.valueText(n, cell.Style)
			if formatted {
				cell.Raw = v
			}
			return text
		}
		return formatNumber(n)
	}
}

// formatNumber 数值转文本：整值输出整数，其余十进制。
func formatNumber(n float64) string {
	if n == math.Trunc(n) && math.Abs(n) < 1e15 {
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return strconv.FormatFloat(n, 'g', -1, 64)
}

// xEscapeRe 匹配 Excel 的 _xHHHH_ 私有转义。
var xEscapeRe = regexp.MustCompile(`_x([0-9A-Fa-f]{4})_`)

// decodeXString 解码 _xHHHH_ 转义（如 _x000A_ → 换行）。
func decodeXString(s string) string {
	if !strings.Contains(s, "_x") {
		return s
	}
	return xEscapeRe.ReplaceAllStringFunc(s, func(m string) string {
		code, err := strconv.ParseUint(xEscapeRe.FindStringSubmatch(m)[1], 16, 32)
		if err != nil || code == 0 || code > 0x10FFFF || (code >= 0xD800 && code <= 0xDFFF) {
			return m
		}
		return string(rune(code))
	})
}

// 1900 纪元的基准日期：Excel 序列 1 = 1900-01-01，序列 61 起
// 因虚构的 1900-02-29 整体后移一天，故两段分别换算。
var (
	epoch1899Dec31 = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	epoch1899Dec30 = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	epoch1904Jan1  = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
)

// serialToText 把 Excel 日期序列号转为文本，含时间时带 ISO 时间部分
// （时刻按秒四舍五入，与 Excel 的显示一致）。
func serialToText(serial float64, date1904 bool) string {
	if serial < 0 || serial > 2958465 { // 9999-12-31 之外不换算
		return formatNumber(serial)
	}
	days := int(serial)
	frac := serial - float64(days)

	var t time.Time
	if date1904 {
		t = epoch1904Jan1
	} else if days == 60 {
		// 序列 60 是 Excel 为 Lotus 1-2-3 兼容保留的虚构日 1900-02-29，
		// 映射为 1900-02-28。
		return "1900-02-28"
	} else if days >= 61 {
		t = epoch1899Dec30
	} else {
		t = epoch1899Dec31
		if days <= 0 {
			days = 0
		}
	}
	t = t.AddDate(0, 0, days)
	if frac > 0 {
		t = t.Add(time.Duration(math.Round(frac*86400)) * time.Second)
		return t.Format("2006-01-02 15:04:05")
	}
	return t.Format("2006-01-02")
}

// 内置日期/时间格式编号（ECMA-376 §18.8.30）：14–22 为通用日期时间，
// 27–36 与 50–58 为东亚日历变体（归类见 format.go 的 builtinDateKind）。
func builtinDateFmt(id uint64) bool {
	switch {
	case id >= 14 && id <= 22:
		return true
	case id >= 27 && id <= 36:
		return true
	case id >= 45 && id <= 47:
		return true
	case id >= 50 && id <= 58:
		return true
	}
	return false
}

// FontStyle 为 styles.xml 中单个字体定义的排版属性。
type FontStyle struct {
	Name   string
	Size   float64 // 单位 pt
	Bold   bool
	Italic bool
}

// Styles 为 styles.xml 中数值渲染与单元格字体样式所需的信息。
type Styles struct {
	Date1904  bool // 由 workbook 传入
	numFmts   map[uint64]string
	fonts     []FontStyle
	xfFmtIDs  []uint64                // cellXfs 各 xf 的 numFmtId
	xfFontIDs []int                   // cellXfs 各 xf 的 fontId（无对应字体为 -1）
	formats   map[uint64]*excelFormat // numFmtId → 解析结果；nil 为 General/文本/不支持（输出原始数值）
}

// Font 返回单元格样式索引对应的只读字体样式；无字体定义或全零字段返回 nil。
func (s *Styles) Font(styleIdx int) *FontStyle {
	if s == nil || styleIdx < 0 || styleIdx >= len(s.xfFontIDs) {
		return nil
	}
	fid := s.xfFontIDs[styleIdx]
	if fid < 0 || fid >= len(s.fonts) {
		return nil
	}
	f := &s.fonts[fid]
	if f.Name == "" && f.Size == 0 && !f.Bold && !f.Italic {
		return nil
	}
	return f
}

// ParseStyles 解析 styles.xml；部件缺失或损坏时返回空表（数值不做格式
// 渲染）。只有 cellXfs 段的 xf 对应单元格样式索引，cellStyleXfs 段不计。
func ParseStyles(data []byte, date1904 bool) *Styles {
	s := &Styles{Date1904: date1904, numFmts: map[uint64]string{}}
	if data == nil {
		return s
	}
	inFonts, inFont := false, false
	inCellXfs := false
	var curFont FontStyle
	var curFmtID uint64
	curFontID := -1
	_ = ooxml.DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "numFmt":
				if id, err := strconv.ParseUint(attrVal(t, "numFmtId"), 10, 64); err == nil {
					s.numFmts[id] = attrVal(t, "formatCode")
				}
			case "fonts":
				inFonts = true
			case "font":
				if inFonts {
					inFont = true
					curFont = FontStyle{}
				}
			case "name":
				if inFont {
					curFont.Name = attrVal(t, "val")
				}
			case "sz":
				if inFont {
					if v, err := strconv.ParseFloat(attrVal(t, "val"), 64); err == nil && v > 0 {
						curFont.Size = v
					}
				}
			case "b":
				if inFont {
					curFont.Bold = parseXMLBoolDefaultTrue(attrVal(t, "val"))
				}
			case "i":
				if inFont {
					curFont.Italic = parseXMLBoolDefaultTrue(attrVal(t, "val"))
				}
			case "cellStyleXfs":
				inCellXfs = false
			case "cellXfs":
				inCellXfs = true
			case "xf":
				curFmtID = 0
				curFontID = -1
				if id, err := strconv.ParseUint(attrVal(t, "numFmtId"), 10, 64); err == nil {
					curFmtID = id
				}
				if fid, err := strconv.Atoi(attrVal(t, "fontId")); err == nil && fid >= 0 {
					curFontID = fid
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "fonts":
				inFonts = false
			case "font":
				if inFont {
					s.fonts = append(s.fonts, curFont)
					inFont = false
				}
			case "cellXfs":
				inCellXfs = false
			case "xf":
				if inCellXfs {
					s.xfFmtIDs = append(s.xfFmtIDs, curFmtID)
					s.xfFontIDs = append(s.xfFontIDs, curFontID)
				}
			}
		}
		return nil
	})
	// 各样式的格式码在解析后一次性求值，读取工作表时不再改动 Styles。
	s.formats = map[uint64]*excelFormat{}
	for _, id := range s.xfFmtIDs {
		if _, ok := s.formats[id]; !ok {
			s.formats[id] = s.parseFormatID(id)
		}
	}
	return s
}

// parseXMLBoolDefaultTrue 解析 OOXML 布尔属性（如 <b/> 缺省 val 为 true，
// val="0"/"false" 为 false）。
func parseXMLBoolDefaultTrue(v string) bool {
	if v == "" {
		return true
	}
	return v != "0" && !strings.EqualFold(v, "false")
}

// valueText 按单元格样式的数字格式渲染数值。渲染范围对齐 docling 的
// 保守口径（其 Excel 后端有意"只还原百分比与货币，其余保持原值"）：
// 百分比与货币是显示变换（×100、加符号），不渲染会丢失文档语义；普通
// 数字格式（0.00、千分位、科学计数等）输出原值——显示式会舍入丢精度，
// docling 对这些同样不动。日期时间始终 ISO（换表示法无损，见 format.go
// 的 renderDate）。formatted 为 false 表示输出与原值一一对应，Raw 不写。
func (s *Styles) valueText(v float64, styleIdx int) (text string, formatted bool) {
	if styleIdx < 0 || styleIdx >= len(s.xfFmtIDs) {
		return formatNumber(v), false
	}
	f := s.formats[s.xfFmtIDs[styleIdx]]
	if f == nil {
		return formatNumber(v), false
	}
	idx, ok := f.pick(v)
	if !ok {
		return formatNumber(v), false
	}
	sec := f.sections[idx]
	if sec.kind == secDate {
		return sec.render(v, idx == 0, s.Date1904), false
	}
	if sec.pct == 0 && !hasCurrencyMark(sec) {
		return formatNumber(v), false
	}
	return sec.render(v, idx == 0, s.Date1904), true
}

// hasCurrencyMark 判断数值段是否带货币记号：$、€ 等货币符号字面量
// （[$€-407] 标记解析时已转为字面量）。
func hasCurrencyMark(sec *section) bool {
	for _, t := range sec.tokens {
		if t.kind == 'L' && strings.ContainsAny(t.text, currencyChars) {
			return true
		}
	}
	return false
}

// currencyChars 为常见货币符号（Unicode Sc 类的高频子集，覆盖语料中的
// 全部实际用法）。
const currencyChars = "$¢£¤¥€₹₽₩₫₱₴₸ƒ￥￡＄"

// parseFormatID 取编号对应的格式码并解析：自定义 numFmt 的定义优先于
// 内置编号。
func (s *Styles) parseFormatID(id uint64) *excelFormat {
	if code, ok := s.numFmts[id]; ok {
		return parseFormat(code)
	}
	if code, ok := builtinFormatCodes[id]; ok {
		return parseFormat(code)
	}
	if !builtinDateFmt(id) {
		return nil
	}
	// 无通用码的内置日期编号（东亚日历变体）：只归类，不解析记号。
	date := dateFlags{hasDate: true}
	switch builtinDateKind(id) {
	case 1:
		date = dateFlags{hasTime: true}
	case 2:
		date = dateFlags{hasDate: true, hasTime: true}
	case 3:
		date = dateFlags{hasElapsed: true}
	}
	return &excelFormat{sections: []*section{{kind: secDate, date: date}}}
}

// RenderNumber 按 Excel 数字格式渲染数值（供 XLSX 之外同格式的旧版
// Office 后端复用）：numFmtID 为内置编号，code 为自定义格式码（非空
// 优先）；口径与 XLSX 单元格一致——日期时间走 ISO、百分比与货币显示
// 变换生效，普通数字格式返回 false 交调用方输出原值。
func RenderNumber(numFmtID int, code string, v float64, date1904 bool) (string, bool) {
	var f *excelFormat
	if code != "" {
		f = parseFormat(code)
	} else {
		id := uint64(numFmtID)
		if c, ok := builtinFormatCodes[id]; ok {
			f = parseFormat(c)
		} else if builtinDateFmt(id) {
			date := dateFlags{hasDate: true}
			switch builtinDateKind(id) {
			case 1:
				date = dateFlags{hasTime: true}
			case 2:
				date = dateFlags{hasDate: true, hasTime: true}
			case 3:
				date = dateFlags{hasElapsed: true}
			}
			f = &excelFormat{sections: []*section{{kind: secDate, date: date}}}
		}
	}
	if f == nil {
		return "", false
	}
	idx, ok := f.pick(v)
	if !ok {
		return "", false
	}
	sec := f.sections[idx]
	if sec.kind == secDate {
		return sec.render(v, idx == 0, date1904), true
	}
	if sec.pct == 0 && !hasCurrencyMark(sec) {
		return "", false
	}
	return sec.render(v, idx == 0, date1904), true
}

// attrVal 取元素属性值（按 Local 名匹配），缺失返回空串。
func attrVal(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// attrValNS 取关系命名空间前缀的属性值（如 r:id），按 Local 名匹配。
func attrValNS(se xml.StartElement, name string) string {
	return attrVal(se, name)
}
