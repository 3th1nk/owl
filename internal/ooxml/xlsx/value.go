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
// （对齐 craft-xlsx cell() 的类型分派）。
func resolveCellText(cell Cell, v string, shared []string, styles *Styles) string {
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
	default: // n：数值，日期格式转日期文本
		if v == "" {
			return ""
		}
		n, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsInf(n, 0) || math.IsNaN(n) {
			return v
		}
		if styles != nil && styles.IsDate(cell.Style) {
			return serialToText(n, styles.Date1904)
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

// serialToText 把 Excel 日期序列号转为文本，含时间时带 ISO 时间部分。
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
		t = t.Add(time.Duration(frac * float64(24*time.Hour)))
	}
	if frac > 0 {
		return t.Format("2006-01-02 15:04:05")
	}
	return t.Format("2006-01-02")
}

// 内置日期/时间格式编号（ECMA-376 §18.8.30）。
func builtinDateFmt(id uint64) bool {
	switch {
	case id >= 14 && id <= 22:
		return true
	case id >= 27 && id <= 36: // 东亚日历日期
		return true
	case id >= 45 && id <= 47: // 时间
		return true
	case id >= 50 && id <= 58: // 东亚日历变体
		return true
	}
	return false
}

// customDateFmt 粗判自定义格式串是否为日期/时间：剔除方括号段
// （如 [Red]、[h]）与反斜杠转义后，含 y/m/d/h/s 字母即视为日期。
// m 的月分歧按"含即日期"处理，属已知简化。
func customDateFmt(code string) bool {
	code = bracketRe.ReplaceAllString(code, "")
	code = strings.ReplaceAll(code, "\\", "")
	return strings.ContainsAny(code, "ymdhsYMDHS")
}

var bracketRe = regexp.MustCompile(`\[[^\]]*\]`)

// Styles 为 styles.xml 中日期判定所需的最小信息。
type Styles struct {
	Date1904 bool // 由 workbook 传入
	numFmts  map[uint64]string
	xfFmtIDs []uint64 // cellXfs 各 xf 的 numFmtId
}

// ParseStyles 解析 styles.xml；部件缺失或损坏时返回空表（无日期判定）。
// 只有 cellXfs 段的 xf 对应单元格样式索引，cellStyleXfs 段不计。
func ParseStyles(data []byte, date1904 bool) *Styles {
	s := &Styles{Date1904: date1904, numFmts: map[uint64]string{}}
	if data == nil {
		return s
	}
	inCellXfs := false
	var curFmtID uint64
	_ = ooxml.DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "numFmt":
				if id, err := strconv.ParseUint(attrVal(t, "numFmtId"), 10, 64); err == nil {
					s.numFmts[id] = attrVal(t, "formatCode")
				}
			case "cellStyleXfs":
				inCellXfs = false
			case "cellXfs":
				inCellXfs = true
			case "xf":
				curFmtID = 0
				if id, err := strconv.ParseUint(attrVal(t, "numFmtId"), 10, 64); err == nil {
					curFmtID = id
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "cellXfs":
				inCellXfs = false
			case "xf":
				if inCellXfs {
					s.xfFmtIDs = append(s.xfFmtIDs, curFmtID)
				}
			}
		}
		return nil
	})
	return s
}

// IsDate 判断单元格样式索引是否为日期/时间格式。
func (s *Styles) IsDate(styleIdx int) bool {
	if styleIdx < 0 || styleIdx >= len(s.xfFmtIDs) {
		return false
	}
	id := s.xfFmtIDs[styleIdx]
	if builtinDateFmt(id) {
		return true
	}
	if code, ok := s.numFmts[id]; ok {
		return customDateFmt(code)
	}
	return false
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
