package docx

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Numbering definitions and counters (ECMA-376 §17.9): abstractNum/lvl in
// numbering.xml gives each level's start value, format and label template
// (lvlText, %N references level N's counter); num references an abstract via
// abstractNumId and may override with lvlOverride/startOverride. Paragraphs
// reference numbering directly via numPr, or via the style's numPr (inherited
// along the basedOn chain, see styles.go). Counts advance by (numId, ilvl):
// first use takes start, and deeper levels reset when a shallower level is
// used -- semantics aligned with docling msword_backend and Word.

// numLvl is one level's numbering definition.
type numLvl struct {
	start int    // w:start, default 1
	fmt   string // w:numFmt
	text  string // w:lvlText template
}

// numOverride is a num's override for one level.
type numOverride struct {
	start   int     // startOverride; -1 means none
	replace *numLvl // full w:lvl replacement; nil means none
}

// abstractNum is the 9-level definition of one abstractNum.
type abstractNum struct {
	lvls [9]numLvl
}

// numDef is one num: referenced abstract and per-level overrides.
type numDef struct {
	abstract  int
	overrides map[int]numOverride
}

// Numbering holds the parsed numbering.xml and in-document counter state.
type Numbering struct {
	abstracts map[int]*abstractNum
	nums      map[int]*numDef
	counters  map[[2]int]int // (numId, ilvl) -> current value
	used      map[[2]int]bool
}

// ReadNumbering locates and parses numbering.xml (the numbering relationship
// of the main part rels, falling back to word/numbering.xml). Returns nil if
// missing or malformed (no numbering restoration).
func ReadNumbering(p *ooxml.Package, mainPart string) *Numbering {
	var data []byte
	if rel, ok := p.RelsOf(mainPart).First("numbering"); ok && !rel.External {
		data, _ = p.Part(rel.Target)
	}
	if data == nil {
		data, _ = p.Part("word/numbering.xml")
	}
	if data == nil {
		return nil
	}
	return parseNumbering(data)
}

// parseNumbering parses numbering.xml. Among same-named children in
// mc:AlternateContent, Choice and Fallback take the first in document order
// (a custom-format Fallback is decimal, so collecting both is equivalent to
// taking Choice's custom, which also falls into decimal via formatCounter's
// default branch).
func parseNumbering(data []byte) *Numbering {
	root, _ := ooxml.ParseTree(data)
	n := &Numbering{
		abstracts: map[int]*abstractNum{},
		nums:      map[int]*numDef{},
		counters:  map[[2]int]int{},
		used:      map[[2]int]bool{},
	}
	for _, a := range root.ChildrenOf("abstractNum") {
		id, err := parseInt(a.Attr("abstractNumId"))
		if err != nil {
			continue
		}
		an := &abstractNum{}
		for i := range an.lvls {
			an.lvls[i].start = 1
		}
		for _, l := range a.ChildrenOf("lvl") {
			ilvl, err := parseInt(l.Attr("ilvl"))
			if err != nil || ilvl < 0 || ilvl > 8 {
				continue
			}
			an.lvls[ilvl] = parseLvl(l)
		}
		n.abstracts[id] = an
	}
	for _, num := range root.ChildrenOf("num") {
		id, err := parseInt(num.Attr("numId"))
		if err != nil {
			continue
		}
		d := &numDef{overrides: map[int]numOverride{}}
		if a := num.Child("abstractNumId"); a != nil {
			d.abstract, _ = parseInt(a.Attr("val"))
		}
		for _, lo := range num.ChildrenOf("lvlOverride") {
			ilvl, err := parseInt(lo.Attr("ilvl"))
			if err != nil || ilvl < 0 || ilvl > 8 {
				continue
			}
			ov := numOverride{start: -1}
			if so := lo.Child("startOverride"); so != nil {
				ov.start, _ = parseInt(so.Attr("val"))
			}
			if l := lo.Child("lvl"); l != nil {
				lv := parseLvl(l)
				ov.replace = &lv
			}
			d.overrides[ilvl] = ov
		}
		n.nums[id] = d
	}
	return n
}

// parseLvl parses one level definition (lvl in abstractNum or lvlOverride).
func parseLvl(l *ooxml.TreeNode) numLvl {
	lvl := numLvl{start: 1}
	if e := l.Child("start"); e != nil {
		if v, err := parseInt(e.Attr("val")); err == nil {
			lvl.start = v
		}
	}
	if e := l.Child("numFmt"); e != nil {
		lvl.fmt = e.Attr("val")
	}
	if e := l.Child("lvlText"); e != nil {
		lvl.text = e.Attr("val")
	}
	return lvl
}

// level returns the effective definition for (numId, ilvl): num's lvlOverride
// takes precedence over the abstract definition.
func (n *Numbering) level(numId, ilvl int) (numLvl, bool) {
	d, ok := n.nums[numId]
	if !ok {
		return numLvl{}, false
	}
	if ov, ok := d.overrides[ilvl]; ok {
		if ov.replace != nil {
			return *ov.replace, true
		}
		lvl, ok := n.abstractLevel(d.abstract, ilvl)
		if !ok {
			return numLvl{}, false
		}
		if ov.start >= 0 {
			lvl.start = ov.start
		}
		return lvl, true
	}
	return n.abstractLevel(d.abstract, ilvl)
}

func (n *Numbering) abstractLevel(abstract, ilvl int) (numLvl, bool) {
	an, ok := n.abstracts[abstract]
	if !ok {
		return numLvl{}, false
	}
	return an.lvls[ilvl], true
}

// Marker advances the (numId, ilvl) counter and returns the label. Bullets
// and none return an empty string -- owl expresses them as unordered lists
// without character labels; unknown formats fall back to decimal (custom and
// the ECMA default branch). Undefined numId returns an empty string.
func (n *Numbering) Marker(numId, ilvl int) string {
	if n == nil || numId <= 0 {
		return ""
	}
	if ilvl < 0 || ilvl > 8 {
		ilvl = 0
	}
	lvl, ok := n.level(numId, ilvl)
	if !ok {
		return ""
	}
	switch lvl.fmt {
	case "bullet", "none":
		n.resetDeeper(numId, ilvl)
		return ""
	}
	key := [2]int{numId, ilvl}
	if n.used[key] {
		n.counters[key]++
	} else {
		n.counters[key] = lvl.start
		n.used[key] = true
	}
	n.resetDeeper(numId, ilvl)
	// Label template: %N references level N's (1-based) counter; a referenced
	// level not yet used takes its start value (Word semantics: template levels
	// must have appeared at a shallower level first; this is the fallback).
	return placeholderRe.ReplaceAllStringFunc(lvl.text, func(s string) string {
		d, err := parseInt(s[1:])
		if err != nil || d < 1 || d > 9 {
			return s
		}
		ref, ok := n.level(numId, d-1)
		if !ok {
			return ""
		}
		v := ref.start
		if key := [2]int{numId, d - 1}; n.used[key] {
			v = n.counters[key]
		}
		return formatCounter(v, ref.fmt)
	})
}

// resetDeeper resets counters of deeper levels under the same numId (when
// returning to a shallower level, Word restarts counting from start).
func (n *Numbering) resetDeeper(numId, ilvl int) {
	for j := ilvl + 1; j <= 8; j++ {
		key := [2]int{numId, j}
		delete(n.used, key)
		delete(n.counters, key)
	}
}

// placeholderRe matches %N placeholders in lvlText.
var placeholderRe = regexp.MustCompile(`%\d`)

// formatCounter converts a counter to text by numbering format (the set
// aligns with docling's visible numbering formats; ideographTraditional/Zodiac
// and decimalEnclosedCircle fall back to decimal per ECMA beyond the symbol
// table).
func formatCounter(v int, kind string) string {
	switch kind {
	case "lowerRoman":
		return strings.ToLower(roman(v))
	case "upperRoman":
		return roman(v)
	case "lowerLetter":
		return letterMarker(v, 'a')
	case "upperLetter":
		return letterMarker(v, 'A')
	case "decimalZero":
		return fmt.Sprintf("%02d", v) // placeholder: see import fix below
	case "decimalFullWidth":
		if v < 0 {
			return strconv.Itoa(v)
		}
		return positionalMarker(v, "０１２３４５６７８９")
	case "ideographDigital":
		return positionalMarker(v, "〇一二三四五六七八九")
	case "chineseCounting":
		return chineseCounting(v)
	case "chineseCountingThousand":
		if v >= 10 && v <= 19 { // 10..19 have no leading 1 (same as Word)
			return "十" + string(letterDigit(v-10))
		}
		return chineseGrouped(v, "一二三四五六七八九", [4]string{"", "十", "百", "千"}, "万", "〇")
	case "chineseLegalSimplified":
		return chineseGrouped(v, "壹贰叁肆伍陆柒捌玖", [4]string{"", "拾", "佰", "仟"}, "萬", "零")
	case "japaneseCounting":
		return japaneseCounting(v)
	case "ideographTraditional":
		return sequenceMarker(v, "甲乙丙丁戊己庚辛壬癸")
	case "ideographZodiac":
		return sequenceMarker(v, "子丑寅卯辰巳午未申酉戌亥")
	case "decimalEnclosedCircle":
		return sequenceMarker(v, "①②③④⑤⑥⑦⑧⑨⑩⑪⑫⑬⑭⑮⑯⑰⑱⑲⑳")
	default: // decimal, ordinal, custom and unknown formats
		return strconv.Itoa(v)
	}
}

// letterMarker produces alphabetic numbering: 1->a, 26->z, 27->aa (same formula as docling/Word).
func letterMarker(v int, base rune) string {
	if v < 1 {
		return strconv.Itoa(v)
	}
	n := (v-1)%26 + 1
	repeat := (v-1)/26 + 1
	return strings.Repeat(string(base+rune(n-1)), repeat)
}

// positionalMarker maps digits positionally (digit by digit), falling back to decimal when out of range.
func positionalMarker(v int, digits string) string {
	if v < 0 {
		return strconv.Itoa(v)
	}
	var b strings.Builder
	for _, c := range strconv.Itoa(v) {
		dr := []rune(digits)
		if d := int(c - '0'); d < len(dr) {
			b.WriteRune(dr[d])
		} else {
			b.WriteRune(c)
		}
	}
	return b.String()
}

// sequenceMarker indexes a symbol sequence (1-based), falling back to decimal out of range (ECMA default).
func sequenceMarker(v int, symbols string) string {
	runes := []rune(symbols)
	if v >= 1 && v <= len(runes) {
		return string(runes[v-1])
	}
	return strconv.Itoa(v)
}

// roman converts to Roman numerals (1..3999, decimal out of range).
func roman(v int) string {
	if v < 1 || v > 3999 {
		return strconv.Itoa(v)
	}
	pairs := []struct {
		val  int
		word string
	}{
		{1000, "M"}, {900, "CM"}, {500, "D"}, {400, "CD"},
		{100, "C"}, {90, "XC"}, {50, "L"}, {40, "XL"},
		{10, "X"}, {9, "IX"}, {5, "V"}, {4, "IV"}, {1, "I"},
	}
	var b strings.Builder
	for _, p := range pairs {
		for v >= p.val {
			b.WriteString(p.word)
			v -= p.val
		}
	}
	return b.String()
}

// chineseCounting: Chinese counting: below 100 uses tens and ones (no
// leading one before ten); 100+ mapped positionally (zero is ECMA's ○).
func chineseCounting(v int) string {
	if v < 0 {
		return strconv.Itoa(v)
	}
	if v == 0 {
		return "○"
	}
	if v >= 100 {
		return positionalMarker(v, "〇一二三四五六七八九")
	}
	tens, ones := divmod(v, 10)
	var b strings.Builder
	if tens > 0 {
		if tens > 1 {
			b.WriteRune([]rune("一二三四五六七八九")[tens-1])
		}
		b.WriteRune('十')
	}
	if ones > 0 {
		b.WriteRune(letterDigit(ones - 1))
	}
	return b.String()
}

func letterDigit(i int) rune { return []rune("一二三四五六七八九")[i] }

// chineseGrouped does positional grouping (aligned with docling/Word): each
// nonzero digit is followed by its unit (ones/tens/hundreds/thousands cycle),
// the myriad position is followed by the myriad char, and a zero char precedes
// the next nonzero digit after it (101 and 100010 include the zero marker).
func chineseGrouped(v int, digits string, units [4]string, myriad, zero string) string {
	if v < 0 {
		return strconv.Itoa(v)
	}
	if v == 0 {
		return zero
	}
	if v >= 1000000 { // Word: renders as empty from one million
		return ""
	}
	d := []rune(digits)
	text := strconv.Itoa(v)
	var b strings.Builder
	pendingZero := false
	for i, c := range text {
		power := len(text) - 1 - i
		digit := int(c - '0')
		if digit == 0 {
			pendingZero = b.Len() > 0
		} else {
			if pendingZero {
				b.WriteString(zero)
				pendingZero = false
			}
			b.WriteRune(d[digit-1])
			b.WriteString(units[power%4])
		}
		if power == 4 {
			b.WriteString(myriad)
		}
	}
	return b.String()
}

// japaneseCounting: Japanese counting: omits the leading one before
// thousand/hundred/ten (below 1000), and writes one before thousand after a
// myriad group.
func japaneseCounting(v int) string {
	if v < 0 {
		return strconv.Itoa(v)
	}
	if v == 0 {
		return "〇"
	}
	if v >= 1000000 {
		return ""
	}
	digits := []rune("一二三四五六七八九")
	group := func(v int, explicitThousand bool) string {
		var b strings.Builder
		for _, p := range []struct {
			val  int
			unit string
		}{{1000, "千"}, {100, "百"}, {10, "十"}} {
			d, rest := divmod(v, p.val)
			v = rest
			if d == 0 {
				continue
			}
			keep := d > 1 || (p.unit == "千" && explicitThousand)
			if keep {
				b.WriteRune(digits[d-1])
			}
			b.WriteString(p.unit)
		}
		if v > 0 {
			b.WriteRune(digits[v-1])
		}
		return b.String()
	}
	myriads, rest := divmod(v, 10000)
	var b strings.Builder
	if myriads > 0 {
		if myriads == 1 {
			b.WriteRune(digits[0])
		} else {
			b.WriteString(group(myriads, false))
		}
		b.WriteRune('万')
	}
	if rest > 0 {
		b.WriteString(group(rest, myriads > 0))
	}
	return b.String()
}

func divmod(a, b int) (int, int) { return a / b, a % b }
