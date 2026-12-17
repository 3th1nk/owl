package rtf

// RTF 列表编号定义（listtable/listoverridetable）预解析：正文段落无
// \listtext 时按 \ls/\ilvl 查 override 定义生成编号标记（对齐 DocVortex
// _parse_lists/_format_marker）。

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// rtfListLevel 为一个列表层级的编号格式与起始值。
type rtfListLevel struct {
	marker string // decimal/upper_roman/lower_roman/upper_alpha/lower_alpha/bullet/none
	start  int
}

// rtfListDef 为一个 \ls 覆写实例对应的层级定义。
type rtfListDef struct {
	levels []rtfListLevel
}

var (
	reListID     = regexp.MustCompile(`\\listid(-?\d+)`)
	reLS         = regexp.MustCompile(`\\ls(-?\d+)`)
	reLevelNFC   = regexp.MustCompile(`\\levelnfc(-?\d+)`)
	reLevelStart = regexp.MustCompile(`\\levelstartat(-?\d+)`)
)

// rtfNFC 把 \levelnfc 值映射为内部 marker 名称。
func rtfNFC(n int) string {
	switch n {
	case 1:
		return "upper_roman"
	case 2:
		return "lower_roman"
	case 3:
		return "upper_alpha"
	case 4:
		return "lower_alpha"
	case 23:
		return "bullet"
	case 255:
		return "none"
	}
	return "decimal"
}

// matchingBrace 返回从 start 处 '{' 开始的匹配 '}' 下标（含嵌套，跳过
// 转义的结构字符）；未闭合返回 -1。
func matchingBrace(data []byte, start int) int {
	if start < 0 || start >= len(data) || data[start] != '{' {
		return -1
	}
	depth := 0
	for i := start; i < len(data); i++ {
		switch data[i] {
		case '\\':
			if i+1 < len(data) {
				switch data[i+1] {
				case '\\', '{', '}':
					i++ // 转义结构字符
				}
			}
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// matchControlWord 判断 data[pos:] 是否以 \name 后跟非字母边界开始。
func matchControlWord(data []byte, pos int, name string) bool {
	if pos < 0 || pos+1+len(name) > len(data) || data[pos] != '\\' {
		return false
	}
	if string(data[pos+1:pos+1+len(name)]) != name {
		return false
	}
	end := pos + 1 + len(name)
	return end >= len(data) || !isAlpha(data[end])
}

// destinationGroups 返回 data 中所有以 \name（允许前置 \*）为目标的组
// 字节区间（含外层花括号），跳过已匹配组的内部。
func destinationGroups(data []byte, name string) [][]byte {
	var out [][]byte
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '\\':
			if i+1 < len(data) {
				switch data[i+1] {
				case '\\', '{', '}':
					i++
				}
			}
		case '{':
			j := i + 1
			for j < len(data) && (data[j] == ' ' || data[j] == '\t' || data[j] == '\r' || data[j] == '\n') {
				j++
			}
			if j+1 < len(data) && data[j] == '\\' && data[j+1] == '*' {
				j += 2
			}
			if matchControlWord(data, j, name) {
				end := matchingBrace(data, i)
				if end < 0 {
					return out
				}
				out = append(out, data[i:end+1])
				i = end
			}
		}
	}
	return out
}

// firstIntMatch 从正则匹配中取第一个整数（无则返回 ok=false）。
func firstIntMatch(re *regexp.Regexp, group []byte, start int) (int, bool) {
	m := re.FindSubmatch(group)
	if m == nil {
		return 0, false
	}
	v, err := strconv.Atoi(string(m[1]))
	if err != nil {
		return 0, false
	}
	if start != 0 && v < start {
		v = start
	}
	return v, true
}

// parseRTFLists 预解析 \listtable 与 \listoverridetable，返回 ls 覆写号
// → 层级定义（无 listtext 时的编号来源）。
func parseRTFLists(data []byte) map[int]rtfListDef {
	byListID := map[int][]rtfListLevel{}
	for _, lt := range destinationGroups(data, "listtable") {
		for _, lg := range destinationGroups(lt, "list") {
			listID, ok := firstIntMatch(reListID, lg, 0)
			if !ok {
				continue
			}
			var levels []rtfListLevel
			for _, lv := range destinationGroups(lg, "listlevel") {
				marker := "decimal"
				if n, ok := firstIntMatch(reLevelNFC, lv, 0); ok {
					marker = rtfNFC(n)
				}
				start := 1
				if n, ok := firstIntMatch(reLevelStart, lv, 0); ok && n >= 0 {
					start = n
				}
				levels = append(levels, rtfListLevel{marker: marker, start: start})
			}
			if len(levels) == 0 {
				levels = []rtfListLevel{{marker: "decimal", start: 1}}
			}
			byListID[listID] = levels
		}
	}
	result := map[int]rtfListDef{}
	for _, ot := range destinationGroups(data, "listoverridetable") {
		for _, ov := range destinationGroups(ot, "listoverride") {
			listID, ok1 := firstIntMatch(reListID, ov, 0)
			ls, ok2 := firstIntMatch(reLS, ov, 0)
			if !ok1 || !ok2 {
				continue
			}
			levels := append([]rtfListLevel(nil), byListID[listID]...)
			if len(levels) == 0 {
				levels = []rtfListLevel{{marker: "decimal", start: 1}}
			}
			for idx, lf := range destinationGroups(ov, "lfolevel") {
				for len(levels) <= idx {
					levels = append(levels, rtfListLevel{marker: "decimal", start: 1})
				}
				if n, ok := firstIntMatch(reLevelNFC, lf, 0); ok {
					levels[idx].marker = rtfNFC(n)
				}
				if n, ok := firstIntMatch(reLevelStart, lf, 0); ok && n >= 0 {
					levels[idx].start = n
				}
			}
			result[ls] = rtfListDef{levels: levels}
		}
	}
	return result
}

// rtfRoman 把正整数格式化为罗马数字（越界回退十进制）。
func rtfRoman(value int) string {
	if value <= 0 || value > 3999 {
		return strconv.Itoa(value)
	}
	pairs := []struct {
		n int
		s string
	}{
		{1000, "M"}, {900, "CM"}, {500, "D"}, {400, "CD"}, {100, "C"}, {90, "XC"},
		{50, "L"}, {40, "XL"}, {10, "X"}, {9, "IX"}, {5, "V"}, {4, "IV"}, {1, "I"},
	}
	var b strings.Builder
	for _, p := range pairs {
		for value >= p.n {
			b.WriteString(p.s)
			value -= p.n
		}
	}
	return b.String()
}

// rtfAlpha 把正整数格式化为 Excel 风格字母编号。
func rtfAlpha(value int) string {
	if value <= 0 {
		return strconv.Itoa(value)
	}
	var parts []byte
	for value > 0 {
		value--
		parts = append(parts, byte('A'+value%26))
		value /= 26
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return string(parts)
}

// formatRTFMarker 按层级 marker 格式化编号值。
func formatRTFMarker(marker string, value int) string {
	switch marker {
	case "upper_roman":
		return rtfRoman(value)
	case "lower_roman":
		return strings.ToLower(rtfRoman(value))
	case "upper_alpha":
		return rtfAlpha(value)
	case "lower_alpha":
		return strings.ToLower(rtfAlpha(value))
	}
	return strconv.Itoa(value)
}

// nextListMarker 生成无 \listtext 时的列表标记（有序含 "." 后缀；无序
// 返回空串由调用方按项目符号处理）。
func (p *parser) nextListMarker(ls, level int, def rtfListDef) string {
	if level < 0 {
		level = 0
	}
	if level >= len(def.levels) {
		level = len(def.levels) - 1
	}
	if level < 0 || len(def.levels) == 0 {
		return ""
	}
	lv := def.levels[level]
	if lv.marker == "bullet" || lv.marker == "none" {
		return ""
	}
	key := [2]int{ls, level}
	count := p.listCounters[key] + 1
	p.listCounters[key] = count
	value := lv.start + count - 1
	if value < 0 {
		value = 0
	}
	return fmt.Sprintf("%s.", formatRTFMarker(lv.marker, value))
}
