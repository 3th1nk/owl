package docx

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// 编号定义与计数器（ECMA-376 §17.9）：numbering.xml 的 abstractNum/lvl
// 给出各级的起始值、格式与标签模板（lvlText，%N 引用第 N 级计数），
// num 经 abstractNumId 引用 abstract 并可用 lvlOverride/startOverride
// 覆盖。段落经 numPr 直接引用，或经样式的 numPr（沿 basedOn 链继承，
// 见 styles.go）。计数按 (numId, ilvl) 推进：首次使用为 start，更深
// 层级在使用更浅层级时复位——语义对齐 docling msword_backend 与 Word。

// numLvl 为一级编号定义。
type numLvl struct {
	start int    // w:start，缺省 1
	fmt   string // w:numFmt
	text  string // w:lvlText 模板
}

// numOverride 为 num 对某一级的覆盖。
type numOverride struct {
	start   int     // startOverride，-1 表示无
	replace *numLvl // w:lvl 完整替换，nil 表示无
}

// abstractNum 为一个 abstractNum 的 9 级定义。
type abstractNum struct {
	lvls [9]numLvl
}

// numDef 为一个 num：引用的 abstract 与各级覆盖。
type numDef struct {
	abstract  int
	overrides map[int]numOverride
}

// Numbering 为 numbering.xml 的解析结果与文档内的计数器状态。
type Numbering struct {
	abstracts map[int]*abstractNum
	nums      map[int]*numDef
	counters  map[[2]int]int // (numId, ilvl) → 当前值
	used      map[[2]int]bool
}

// ReadNumbering 定位并解析 numbering.xml（主部件 rels 的 numbering
// 关系，回退 word/numbering.xml）。缺失或损坏返回 nil（无编号还原）。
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

// parseNumbering 解析 numbering.xml。mc:AlternateContent 里 Choice 与
// Fallback 的同名子元素按文档序取首个（custom 格式的 Fallback 为
// decimal，两路都收时等价于取 Choice 的 custom，经 formatCounter 的
// 缺省分支同样落到十进制）。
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

// parseLvl 解析一级定义（abstractNum 的 lvl 或 lvlOverride 的 lvl）。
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

// level 取 (numId, ilvl) 的有效定义：num 的 lvlOverride 优先于
// abstract 的定义。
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

// Marker 推进 (numId, ilvl) 的计数器并返回标签。项目符号（bullet）与
// 无编号（none）返回空串——owl 以无序列表表达，不加字符标签；格式未知
// 时按十进制（custom 与 ECMA 缺省分支）。未定义的 numId 返回空串。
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
	// 标签模板：%N 引用第 N 级（1 基）计数；被引用层级尚未使用时取其
	// 起始值（Word 语义：模板层级必先在浅层出现过，此为兜底）。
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

// resetDeeper 复位同一 numId 下更深层级的计数（切回浅层时，Word 重新
// 从 start 计数）。
func (n *Numbering) resetDeeper(numId, ilvl int) {
	for j := ilvl + 1; j <= 8; j++ {
		key := [2]int{numId, j}
		delete(n.used, key)
		delete(n.counters, key)
	}
}

// placeholderRe 匹配 lvlText 的 %N 占位。
var placeholderRe = regexp.MustCompile(`%\d`)

// formatCounter 把计数按编号格式转成文本（集合对齐 docling 的可见
// 编号格式；ideographTraditional/Zodiac 与 decimalEnclosedCircle 超出
// 符号表时按 ECMA 落回十进制）。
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
		return fmt.Sprintf("%02d", v) // 占位：见下方 import 修正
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
		if v >= 10 && v <= 19 { // 十..十九不带一（Word 同）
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
	default: // decimal、ordinal、custom 与未知格式
		return strconv.Itoa(v)
	}
}

// letterMarker 字母编号：1→a、26→z、27→aa（docling/Word 同公式）。
func letterMarker(v int, base rune) string {
	if v < 1 {
		return strconv.Itoa(v)
	}
	n := (v-1)%26 + 1
	repeat := (v-1)/26 + 1
	return strings.Repeat(string(base+rune(n-1)), repeat)
}

// positionalMarker 位置数字：逐位映射（10 → 一〇），越界落回十进制。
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

// sequenceMarker 符号序列（1 基），越界落回十进制（ECMA 缺省）。
func sequenceMarker(v int, symbols string) string {
	runes := []rune(symbols)
	if v >= 1 && v <= len(runes) {
		return string(runes[v-1])
	}
	return strconv.Itoa(v)
}

// roman 罗马数字（1..3999，越界落回十进制）。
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

// chineseCounting 中文计数：1..99 按十一、二十一（十不带一），100 起
// 逐位映射（零为 ECMA 的 ○）。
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

// chineseGrouped 带位分组（对齐 docling/Word）：每个非零数字跟其单位
// （个十百千循环），万位处理后接万字符，其后首个非零数字前补一个零字
// （101 → 一百〇一，100010 → 一十万〇一十）。
func chineseGrouped(v int, digits string, units [4]string, myriad, zero string) string {
	if v < 0 {
		return strconv.Itoa(v)
	}
	if v == 0 {
		return zero
	}
	if v >= 1000000 { // Word：百万起渲染为空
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

// japaneseCounting 日文计数：千/百/十前的一省略（千以下），万组后带一千。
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
