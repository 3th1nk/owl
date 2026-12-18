package rtf

// RTF list numbering definitions (listtable/listoverridetable) pre-parsing: when a body paragraph has no
// \listtext, look up the override definition by \ls/\ilvl to generate the number marker
// (aligned with DocVortex _parse_lists/_format_marker).

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// rtfListLevel is the number format and start value for one list level.
type rtfListLevel struct {
	marker string // decimal/upper_roman/lower_roman/upper_alpha/lower_alpha/bullet/none
	start  int
}

// rtfListDef holds level definitions for one \ls override instance.
type rtfListDef struct {
	levels []rtfListLevel
}

var (
	reListID     = regexp.MustCompile(`\\listid(-?\d+)`)
	reLS         = regexp.MustCompile(`\\ls(-?\d+)`)
	reLevelNFC   = regexp.MustCompile(`\\levelnfc(-?\d+)`)
	reLevelStart = regexp.MustCompile(`\\levelstartat(-?\d+)`)
)

// rtfNFC maps a \levelnfc value to the internal marker name.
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

// matchingBrace returns the index of the '}' matching the '{' at start (nested groups handled,
// escaped structural characters skipped); returns -1 if unclosed.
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
					i++ // escaped structural character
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

// matchControlWord reports whether data[pos:] starts with \name followed by a non-letter boundary.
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

// destinationGroups returns byte ranges (including outer braces) of all groups in data targeting \name
// (optional leading \*), skipping the interior of matched groups.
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

// firstIntMatch takes the first integer from the regex match (ok=false if none).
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

// parseRTFLists pre-parses \listtable and \listoverridetable, returning ls override number
// -> level definitions (the numbering source when there is no listtext).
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

// rtfRoman formats a positive integer as Roman numerals (falls back to decimal when out of range).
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

// rtfAlpha formats a positive integer as Excel-style letter numbering.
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

// formatRTFMarker formats a numbering value according to the level marker.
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

// nextListMarker generates the list marker when there is no \listtext (ordered markers have a "."
// suffix; unordered returns an empty string and the caller handles it as a bullet).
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
