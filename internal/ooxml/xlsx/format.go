package xlsx

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// 本文件实现 Excel 数字格式码（ECMA-376 §18.8.30 的 formatCode）的渲染，
// 口径是"单元格显示文本"：百分比缩放、小数位数、千分位、货币与字面
// 前后缀、按符号分段与条件分段、千位缩放（#,##0,）与科学计数——与
// Excel、Apache POI DataFormatter 一致。日期时间格式不走显示式，统一
// 输出 ISO（见 renderDate）。不支持的语法（分数、本地化数字形状等）
// 解析为 nil，调用方回退原始数值而不是给出错值。

// maxFormatLen 为格式码长度上限：超长格式码不渲染（防病态输入）。
const maxFormatLen = 1024

// builtinFormatCodes 为内置编号（< 164）的 en-US 格式码。23–26 为保留
// 编号，27–36 与 50–58 是东亚日历变体（没有通用码，按 builtinDateKind
// 归类为日期）。
var builtinFormatCodes = map[uint64]string{
	0: "General", 1: "0", 2: "0.00", 3: "#,##0", 4: "#,##0.00",
	5: `"$"#,##0_);\("$"#,##0\)`, 6: `"$"#,##0_);[Red]\("$"#,##0\)`,
	7: `"$"#,##0.00_);\("$"#,##0.00\)`, 8: `"$"#,##0.00_);[Red]\("$"#,##0.00\)`,
	9: "0%", 10: "0.00%", 11: "0.00E+00", 12: "# ?/?", 13: "# ??/??",
	14: "mm-dd-yy", 15: "d-mmm-yy", 16: "d-mmm", 17: "mmm-yy",
	18: "h:mm AM/PM", 19: "h:mm:ss AM/PM", 20: "h:mm", 21: "h:mm:ss", 22: "m/d/yy h:mm",
	37: `#,##0_);\(#,##0\)`, 38: `#,##0_);[Red]\(#,##0\)`,
	39: `#,##0.00_);\(#,##0.00\)`, 40: `#,##0.00_);[Red]\(#,##0.00\)`,
	41: `_(* #,##0_);_(* \(#,##0\);_(* "-"_);_(@_)`,
	42: `_("$"* #,##0_);_("$"* \(#,##0\);_("$"* "-"_);_(@_)`,
	43: `_(* #,##0.00_);_(* \(#,##0.00\);_(* "-"??_);_(@_)`,
	44: `_("$"* #,##0.00_);_("$"* \(#,##0.00\);_("$"* "-"??_);_(@_)`,
	45: "mm:ss", 46: "[h]:mm:ss", 47: "mmss.0", 48: "##0.0E+0", 49: "@",
}

// builtinDateKind 给没有通用码的内置编号归类（见 builtinFormatCodes）：
// 0 日期、1 时间、2 日期时间、3 计时。
func builtinDateKind(id uint64) int {
	switch id {
	case 18, 19, 20, 21, 32, 33, 45, 47:
		return 1
	case 22:
		return 2
	case 46:
		return 3
	}
	return 0
}

// sectionKind 为格式码一段的类别。
type sectionKind int

const (
	secNumber  sectionKind = iota // 数值段（含数位占位、% 或指数）
	secLiteral                    // 只有字面量，如零值段的 "-"
	secDate                       // 日期/时间段
	secGeneral                    // General：原始数值
)

// numTok 为数值段的一个组成。
type numTok struct {
	kind    byte // 'L' 字面量 'I' 整数位 '.' 小数点 'F' 小数位 '%' 百分号 'E' 指数
	text    string
	min     int  // 整数位：最少位数（"0" 的个数）
	group   int  // 整数位：千分位组大小，0 不分组
	decMin  int  // 小数位：最少位数
	expMin  int  // 指数：最少位数
	expPlus bool // E+：正指数带加号
}

// section 为格式码按 ";" 拆出的一段。
type section struct {
	kind    sectionKind
	cond    string // 条件比较符，空为无条件
	condVal float64
	tokens  []numTok
	pct     int // "%" 个数，每个 ×100
	scale   int // 末尾 "," 个数，每个 ÷1000
	intMax  int // 整数位占位总数（工程记数的指数为其倍数）
	decMax  int // 小数位占位总数
	exp     bool
	date    dateFlags
}

// dateFlags 为日期/时间段含有的成分。
type dateFlags struct {
	hasDate    bool // 年月日
	hasTime    bool // 时分秒或 AM/PM
	hasElapsed bool // [h]/[m]/[s] 计时
}

// excelFormat 为一个格式码的解析结果。
type excelFormat struct {
	sections []*section
}

// parseFormat 解析格式码。General、文本格式与不支持的语法返回 nil
// （调用方输出原始数值）。
func parseFormat(code string) *excelFormat {
	code = strings.TrimSpace(code)
	if code == "" || len(code) > maxFormatLen || strings.EqualFold(code, "General") || code == "@" {
		return nil
	}
	parts := splitSections(code)
	if len(parts) > 4 {
		return nil
	}
	f := &excelFormat{}
	for _, part := range parts {
		sec := parseSection(part)
		if sec == nil {
			return nil
		}
		f.sections = append(f.sections, sec)
	}
	return f
}

// splitSections 按分号拆段：引号内与反斜杠转义的分号不拆。
func splitSections(code string) []string {
	var parts []string
	start, inQuote := 0, false
	for i := 0; i < len(code); i++ {
		switch c := code[i]; {
		case c == '"':
			inQuote = !inQuote
		case c == '\\' && i+1 < len(code):
			i++
		case c == ';' && !inQuote:
			parts = append(parts, code[start:i])
			start = i + 1
		}
	}
	return append(parts, code[start:])
}

// parseSection 解析一段：段首的颜色与条件、日期时间记号，或数值语法。
// 不支持的语法返回 nil。
func parseSection(src string) *section {
	s := src
	sec := &section{}
	for strings.HasPrefix(s, "[") {
		end := strings.IndexByte(s, ']')
		if end < 0 {
			return nil
		}
		inner := s[1:end]
		if isColorSpec(inner) {
			s = s[end+1:]
			continue
		}
		if op, val, ok := parseCondition(inner); ok {
			sec.cond, sec.condVal = op, val
			s = s[end+1:]
			continue
		}
		break // 其余方括号语法（[$€-407]、[h] 等）属于主体
	}
	if strings.EqualFold(strings.TrimSpace(s), "General") {
		sec.kind = secGeneral
		return sec
	}
	if date := scanDate(s); date.hasDate || date.hasTime {
		sec.kind, sec.date = secDate, date
		return sec
	}
	return parseNumeric(sec, s)
}

// isColorSpec 判断方括号内容是否为颜色：[Red] 等八色或 [Color n]。
func isColorSpec(inner string) bool {
	switch strings.ToLower(strings.TrimSpace(inner)) {
	case "black", "blue", "cyan", "green", "magenta", "red", "white", "yellow":
		return true
	}
	return strings.HasPrefix(strings.ToLower(inner), "color")
}

// parseCondition 解析条件段 [比较符 数值]，如 [=0]、[>999999]。
func parseCondition(inner string) (op string, val float64, ok bool) {
	for _, op := range []string{"<>", "<=", ">=", "=", "<", ">"} {
		if strings.HasPrefix(inner, op) {
			val, err := strconv.ParseFloat(strings.TrimSpace(inner[len(op):]), 64)
			return op, val, err == nil
		}
	}
	return "", 0, false
}

// scanDate 识别段内的日期时间记号（引号内、反斜杠转义与方括号内的
// 不算，计时的 [h]/[m]/[s] 除外）。m 紧跟 h 或紧接 s 时为分钟，否则为月。
func scanDate(s string) dateFlags {
	var flags dateFlags
	type run struct {
		letter byte // 小写
		n      int
	}
	var runs []run
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '"':
			if j := strings.IndexByte(s[i+1:], '"'); j >= 0 {
				i += j + 2
			} else {
				i = len(s)
			}
		case c == '\\':
			i += 2
		case c == '[':
			end := strings.IndexByte(s[i:], ']')
			if end < 0 {
				return flags
			}
			if inner := strings.ToLower(s[i+1 : i+end]); inner != "" && strings.Trim(inner, "hms") == "" {
				flags.hasElapsed, flags.hasTime = true, true
			}
			i += end + 1
		case isASCIILetter(c):
			if rest := strings.ToLower(s[i:]); strings.HasPrefix(rest, "am/pm") || strings.HasPrefix(rest, "a/p") {
				flags.hasTime = true
				runs = append(runs, run{'a', 1}) // 占位，不参与 m 的分钟判定
				n := len("a/p")
				if strings.HasPrefix(rest, "am/pm") {
					n = len("am/pm")
				}
				i += n
				continue
			}
			j := i
			for j < len(s) && lowerByte(s[j]) == lowerByte(c) {
				j++
			}
			runs = append(runs, run{lowerByte(c), j - i})
			i = j
		default:
			i++
		}
	}
	for k, r := range runs {
		switch r.letter {
		case 'y', 'd':
			flags.hasDate = true
		case 'h', 's':
			flags.hasTime = true
		case 'm':
			afterH := k > 0 && runs[k-1].letter == 'h'
			beforeS := k+1 < len(runs) && runs[k+1].letter == 's' && runs[k+1].n <= 2
			if r.n <= 2 && (afterH || beforeS) {
				flags.hasTime = true
			} else {
				flags.hasDate = true
			}
		}
	}
	return flags
}

// parseNumeric 解析数值段。数位占位与逗号、小数点、百分号、指数之外
// 都是字面量；_x（占位宽度）与 *x（填充）只影响排版，丢弃。
func parseNumeric(sec *section, s string) *section {
	var lit strings.Builder
	var toks []numTok
	flush := func() {
		if lit.Len() > 0 {
			toks = append(toks, numTok{kind: 'L', text: lit.String()})
			lit.Reset()
		}
	}
	inInt, seenDigits := true, false // inInt：仍在整数位（未遇到小数点）
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '"':
			j := strings.IndexByte(s[i+1:], '"')
			if j < 0 {
				return nil // 引号未闭合
			}
			lit.WriteString(s[i+1 : i+1+j])
			i += j + 2
		case c == '\\':
			if i+1 < len(s) {
				lit.WriteByte(s[i+1])
				i += 2
			} else {
				i++
			}
		case c == '_' || c == '*':
			if i+1 < len(s) {
				i += 2
			} else {
				i++
			}
		case c == '[':
			end := strings.IndexByte(s[i:], ']')
			if end < 0 {
				return nil
			}
			sym, locale := innerCurrency(s[i+2 : i+end])
			// 只有语言标记（[$-409]）时不产生字面量；语言标记的首位数字
			// 指定了本地化数字形状（[$-3000401]）的渲染不了，放弃该格式。
			if sym == "" && locale != "" && !isASCIILetter(locale[0]) && locale[0] != '0' {
				return nil
			}
			lit.WriteString(sym)
			i += end + 1
		case isDigitPlaceholder(c):
			n := digitRunLen(s[i:])
			run := s[i : i+n]
			flush()
			seenDigits = true
			if !inInt {
				sec.decMax += n
				toks = append(toks, numTok{kind: 'F', decMin: strings.Count(run, "0")})
				i += n
				continue
			}
			// 整数位：占位之间夹着逗号即按千分位分组——Excel 恒按 3 位一组，
			// 不随组内占位数变化（"#,##"、"0,0"、"0,00000" 都按 3 位，见 POI
			// NumberFormatTests 的 Excel 期望值）；其后不再接占位的逗号是
			// 千位缩放（每个 ÷1000）。
			min, total, group := strings.Count(run, "0"), n, 0
			k := i + n
			for k+1 < len(s) && s[k] == ',' && isDigitPlaceholder(s[k+1]) {
				g := digitRunLen(s[k+1:])
				group = 3
				min += strings.Count(s[k+1:k+1+g], "0")
				total += g
				k += 1 + g
			}
			for k < len(s) && s[k] == ',' {
				sec.scale++
				k++
			}
			sec.intMax += total
			toks = append(toks, numTok{kind: 'I', min: min, group: group})
			i = k
		case c == '.':
			flush()
			inInt = false
			toks = append(toks, numTok{kind: '.'})
			i++
		case c == ',':
			flush()
			if inInt {
				toks = append(toks, numTok{kind: 'L', text: ","}) // 占位之前的逗号是字面量
			} else {
				sec.scale++
			}
			i++
		case c == '%':
			flush()
			sec.pct++
			toks = append(toks, numTok{kind: '%'})
			i++
		case (c == 'E' || c == 'e'):
			if end, lits, expMin, plus, ok := scanExponent(s[i+1:]); ok {
				flush()
				sec.exp = true
				// E 与占位之间的字面量照常输出（"E+|" + "5"）。
				toks = append(toks, numTok{kind: 'E', text: string(c) + lits, expMin: expMin, expPlus: plus})
				i += 1 + end
			} else {
				lit.WriteByte(c) // 后面没有数位占位的 e/E 是字面量
				i++
			}
		case c == '/':
			return nil // 分数格式
		case isASCIILetter(c):
			return nil // 数值段里的裸字母：日期记号已先行识别，其余（General 的本地化变体等）不支持
		case c == '@':
			i++ // 文本占位符：对数值无意义
		default:
			lit.WriteByte(c)
			i++
		}
	}
	flush()
	if sec.intMax > 200 || sec.decMax > 100 {
		return nil
	}
	sec.tokens = toks
	switch {
	case !seenDigits && sec.pct == 0 && !sec.exp:
		sec.kind = secLiteral
	default:
		sec.kind = secNumber
	}
	return sec
}

func isDigitPlaceholder(c byte) bool { return c == '0' || c == '#' || c == '?' }

// digitRunLen 返回从串首起的连续数位占位个数。
func digitRunLen(s string) int {
	i := 0
	for i < len(s) && isDigitPlaceholder(s[i]) {
		i++
	}
	return i
}

// scanExponent 判断 E/e 之后是否为指数部分：可选正负号，隔字面量后
// 须出现数位占位（Excel 允许 "E+字面量#"，POI NumberFormatApproxTests
// 实测）。占位区内的逗号丢弃不计。返回占位区结束的下标（相对 rest）、
// E 与占位之间的字面量、最少位数与是否带正号。
func scanExponent(rest string) (end int, lits string, expMin int, plus, ok bool) {
	pos := 0
	if rest != "" && (rest[0] == '+' || rest[0] == '-') {
		plus = rest[0] == '+'
		pos++
	}
	for j := pos; j < len(rest); {
		if isDigitPlaceholder(rest[j]) {
			lits = rest[pos:j]
			// 占位与逗号的混合区：占位计数，逗号丢弃。
			for j < len(rest) && (isDigitPlaceholder(rest[j]) || rest[j] == ',') {
				if rest[j] != ',' {
					if rest[j] == '0' {
						expMin++
					}
					end = j + 1
				}
				j++
			}
			return end, lits, expMin, plus, true
		}
		j++ // 字面量：跳过继续找占位
	}
	return 0, "", 0, false, false
}

// innerCurrency 拆解 [$...] 标记里的内容（已去掉语法标记 $）：[$€-407]、
// [$HKD $] 为货币符号与可选语言标记；[$-409] 只有语言标记。
func innerCurrency(inner string) (symbol, locale string) {
	if k := strings.LastIndexByte(inner, '-'); k >= 0 {
		return inner[:k], inner[k+1:]
	}
	return inner, ""
}

// render 输出数值 v 在该格式下的显示文本。
func (f *excelFormat) render(v float64, date1904 bool) string {
	idx, ok := f.pick(v)
	if !ok {
		return formatNumber(v)
	}
	return f.sections[idx].render(v, idx == 0, date1904)
}

// pick 选段：有条件段时取第一个条件成立的段，都不成立则取第一个
// 无条件段；全部无条件时按符号取（负数用第二段、零用第三段）。
func (f *excelFormat) pick(v float64) (int, bool) {
	hasCond := false
	for i, sec := range f.sections {
		if sec.cond != "" {
			hasCond = true
			if matchCond(sec.cond, sec.condVal, v) {
				return i, true
			}
		}
	}
	if hasCond {
		for i, sec := range f.sections {
			if sec.cond == "" {
				return i, true
			}
		}
		return 0, false
	}
	switch {
	case v < 0 && len(f.sections) > 1:
		return 1, true
	case v == 0 && len(f.sections) > 2:
		return 2, true
	}
	return 0, true
}

// matchCond 判断数值是否满足条件段。
func matchCond(op string, target, v float64) bool {
	switch op {
	case "=":
		return v == target
	case "<>":
		return v != target
	case "<":
		return v < target
	case "<=":
		return v <= target
	case ">":
		return v > target
	case ">=":
		return v >= target
	}
	return false
}

// render 输出数值在本段的显示文本。first 为本段是否是首段：首段承担
// 负号（单段格式自动加负号），负数段的负号或括号由段内字面量给出。
func (sec *section) render(v float64, first bool, date1904 bool) string {
	switch sec.kind {
	case secGeneral:
		return formatNumber(v)
	case secDate:
		return renderDate(v, sec.date, date1904)
	case secLiteral:
		var b strings.Builder
		for _, t := range sec.tokens {
			b.WriteString(t.text)
		}
		return b.String()
	}
	text := strings.TrimSpace(sec.renderNumber(math.Abs(v)))
	if v < 0 && first {
		return "-" + text
	}
	return text
}

// renderNumber 渲染数值段的数位与字面量。v 可以是负数（由调用方加号）。
func (sec *section) renderNumber(v float64) string {
	r := new(big.Rat)
	if v != 0 {
		// Excel 的显示精度是 15 位有效数字：先按它取十进制表示，再做
		// 十进制四舍五入（2.675 显示 2.68，而不是按二进制值舍成 2.67）。
		r.SetString(strconv.FormatFloat(math.Abs(v), 'e', 14, 64))
	}
	if sec.exp {
		// 科学计数下 % 与千位缩放逗号不参与尾数缩放——指数按未缩放的
		// 原值计算，记号仅作字面输出（"#%e+#" × 123456.789 显示
		// "1%e+5"，Excel 实测同）。
	} else {
		for i := 0; i < sec.pct; i++ {
			r.Mul(r, new(big.Rat).SetInt64(100))
		}
		if sec.scale > 0 {
			r.Quo(r, new(big.Rat).SetInt(pow10(3*sec.scale)))
		}
	}
	exp := 0
	if sec.exp && v != 0 {
		exp = decimalExponent(v)
		if n := sec.intMax; n > 1 {
			// 工程记数：指数取整数位个数的倍数（负指数向下取整，
			// Excel 实测 -4 按 5 位整数显示为 -5）。
			exp -= ((exp % n) + n) % n
		}
		if exp >= 0 {
			r.Quo(r, new(big.Rat).SetInt(pow10(exp)))
		} else {
			r.Mul(r, new(big.Rat).SetInt(pow10(-exp)))
		}
	}
	intStr, decStr := roundHalfUp(r, sec.decMax)
	if sec.exp && intStr == "" {
		intStr = "0" // 科学计数的整数位至少一位（0 显示为 0.e+0）
	}
	var b strings.Builder
	for _, t := range sec.tokens {
		switch t.kind {
		case 'L':
			if sec.exp && t.text == "," {
				continue // 科学计数下的逗号不渲染
			}
			b.WriteString(t.text)
		case 'I':
			b.WriteString(renderInt(intStr, t.min, t.group))
		case '.':
			b.WriteByte('.')
		case 'F':
			b.WriteString(renderDec(decStr, t.decMin))
		case '%':
			b.WriteByte('%')
		case 'E':
			b.WriteString(t.text)
			sign := ""
			if exp < 0 {
				sign, exp = "-", -exp
			} else if t.expPlus {
				sign = "+"
			}
			digits := strconv.Itoa(exp)
			if n := t.expMin - len(digits); n > 0 {
				digits = strings.Repeat("0", n) + digits
			}
			b.WriteString(sign + digits)
		}
	}
	return b.String()
}

// renderInt 渲染整数位：补足最少位数后按组大小加千分位。
func renderInt(intStr string, min, group int) string {
	if n := min - len(intStr); n > 0 {
		intStr = strings.Repeat("0", n) + intStr
	}
	if group > 0 && len(intStr) > group {
		var b strings.Builder
		for i, r := range intStr {
			if i > 0 && (len(intStr)-i)%group == 0 {
				b.WriteByte(',')
			}
			b.WriteRune(r)
		}
		return b.String()
	}
	return intStr
}

// renderDec 渲染小数位：去掉可省的尾零，至少保留 min 位。
func renderDec(decStr string, min int) string {
	for len(decStr) > min && strings.HasSuffix(decStr, "0") {
		decStr = decStr[:len(decStr)-1]
	}
	return decStr
}

// roundHalfUp 把非负分数四舍五入（远离零）到 decimals 位小数，返回
// 不含前导零的整数位数字串（零为空串）与定长的小数位数字串。
func roundHalfUp(r *big.Rat, decimals int) (intStr, decStr string) {
	num := new(big.Int).Set(r.Num())
	if decimals > 0 {
		num.Mul(num, pow10(decimals))
	}
	q, rem := new(big.Int).QuoRem(num, r.Denom(), new(big.Int))
	if rem.Lsh(rem, 1).Cmp(r.Denom()) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	digits := q.String()
	if decimals > 0 {
		if n := decimals + 1 - len(digits); n > 0 {
			digits = strings.Repeat("0", n) + digits
		}
		return strings.TrimLeft(digits[:len(digits)-decimals], "0"), digits[len(digits)-decimals:]
	}
	return strings.TrimLeft(digits, "0"), ""
}

// decimalExponent 返回 v 的十进制数量级（最短表示 d.ddde±xx 的指数）。
func decimalExponent(v float64) int {
	_, exp, _ := strings.Cut(strconv.FormatFloat(math.Abs(v), 'e', -1, 64), "e")
	e, _ := strconv.Atoi(exp)
	return e
}

// pow10 返回 10 的 n 次幂（n 非负）。
func pow10(n int) *big.Int {
	if n < 0 {
		n = 0
	}
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

// renderDate 输出日期/时间的 ISO 文本。与显示式不同，这是 owl 的约定：
// 纯时间只输出时刻（不带 1900-01-01 的噪声日期），计时格式输出总时长
// （[h]:mm:ss 的 26.5 小时是 26:30:00，不是 1900-01-01 02:30:00）。
func renderDate(v float64, flags dateFlags, date1904 bool) string {
	if v < 0 {
		return formatNumber(v) // 负序列号无日期意义
	}
	switch {
	case flags.hasElapsed:
		secs := int(math.Round(v * 86400))
		return fmt.Sprintf("%d:%02d:%02d", secs/3600, secs%3600/60, secs%60)
	case !flags.hasDate:
		secs := int(math.Round((v-math.Trunc(v))*86400)) % 86400
		return fmt.Sprintf("%02d:%02d:%02d", secs/3600, secs%3600/60, secs%60)
	}
	text := serialToText(v, date1904)
	if flags.hasTime && v <= 2958465 && v == math.Trunc(v) {
		text += " 00:00:00" // 日期时间格式：整日序列号也带时刻
	}
	return text
}

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func lowerByte(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}
