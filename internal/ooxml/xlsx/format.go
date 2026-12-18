package xlsx

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// This file renders Excel number format codes (formatCode, ECMA-376 §18.8.30)
// using the "cell display text" convention: percent scaling, decimal places,
// thousands grouping, currency and literal prefixes/suffixes, sign and
// condition sections, thousands scaling (#,##0,), and scientific notation --
// consistent with Excel and Apache POI DataFormatter. Date/time formats do not
// use display style; they uniformly output ISO (see renderDate). Unsupported
// syntax (fractions, localized digit shapes, etc.) parses to nil, and callers
// fall back to the raw number rather than emitting a wrong value.

// maxFormatLen is the format code length cap: longer codes are not rendered (guards against pathological input).
const maxFormatLen = 1024

// builtinFormatCodes maps built-in IDs (< 164) to en-US format codes. 23-26
// are reserved IDs; 27-36 and 50-58 are East Asian calendar variants (no
// universal code; classified as dates by builtinDateKind).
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

// builtinDateKind classifies built-in IDs without a universal code (see
// builtinFormatCodes): 0 date, 1 time, 2 datetime, 3 elapsed time.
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

// sectionKind is the category of a format code section.
type sectionKind int

const (
	secNumber  sectionKind = iota // numeric section (with digit placeholders, % or exponent)
	secLiteral                    // literal only, e.g. "-" in the zero section
	secDate                       // date/time section
	secGeneral                    // General: raw value
)

// numTok is one component of a numeric section.
type numTok struct {
	kind    byte // 'L' literal, 'I' integer part, '.' decimal point, 'F' fractional part, '%' percent, 'E' exponent
	text    string
	min     int  // integer part: minimum digits (count of "0")
	group   int  // integer part: thousands group size; 0 means no grouping
	decMin  int  // fractional part: minimum digits
	expMin  int  // exponent: minimum digits
	expPlus bool // E+: positive exponent gets a plus sign
}

// section is one part of a format code split by ";".
type section struct {
	kind    sectionKind
	cond    string // condition operator; empty if unconditional
	condVal float64
	tokens  []numTok
	pct     int // count of "%"; each multiplies by 100
	scale   int // count of trailing ","; each divides by 1000
	intMax  int // total integer placeholders (engineering notation exponent is a multiple of this)
	decMax  int // total fractional placeholders
	exp     bool
	date    dateFlags
}

// dateFlags holds the components present in a date/time section.
type dateFlags struct {
	hasDate    bool // year, month, day
	hasTime    bool // hour, minute, second, or AM/PM
	hasElapsed bool // [h]/[m]/[s] elapsed time
}

// excelFormat is the parse result of a format code.
type excelFormat struct {
	sections []*section
}

// parseFormat parses a format code. Returns nil for General, text formats, and
// unsupported syntax (callers output the raw number).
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

// splitSections splits by semicolon: semicolons inside quotes or backslash-escaped are not split.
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

// parseSection parses one section: leading color and condition, date/time
// tokens, or numeric syntax. Returns nil for unsupported syntax.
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
		break // remaining bracket syntax ([$€-407], [h], etc.) belongs to the body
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

// isColorSpec reports whether bracket content is a color: the eight colors like [Red] or [Color n].
func isColorSpec(inner string) bool {
	switch strings.ToLower(strings.TrimSpace(inner)) {
	case "black", "blue", "cyan", "green", "magenta", "red", "white", "yellow":
		return true
	}
	return strings.HasPrefix(strings.ToLower(inner), "color")
}

// parseCondition parses a condition [operator value], e.g. [=0], [>999999].
func parseCondition(inner string) (op string, val float64, ok bool) {
	for _, op := range []string{"<>", "<=", ">=", "=", "<", ">"} {
		if strings.HasPrefix(inner, op) {
			val, err := strconv.ParseFloat(strings.TrimSpace(inner[len(op):]), 64)
			return op, val, err == nil
		}
	}
	return "", 0, false
}

// scanDate detects date/time tokens in a section (those inside quotes,
// backslash escapes, and brackets do not count, except elapsed [h]/[m]/[s]).
// m is minutes when right after h or right before s; otherwise it is month.
func scanDate(s string) dateFlags {
	var flags dateFlags
	type run struct {
		letter byte // lowercase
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
				runs = append(runs, run{'a', 1}) // placeholder, does not participate in m minute detection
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

// parseNumeric parses a numeric section. Anything other than digit
// placeholders, commas, decimal point, percent, and exponent is a literal;
// _x (placeholder width) and *x (fill) affect layout only and are dropped.
func parseNumeric(sec *section, s string) *section {
	var lit strings.Builder
	var toks []numTok
	flush := func() {
		if lit.Len() > 0 {
			toks = append(toks, numTok{kind: 'L', text: lit.String()})
			lit.Reset()
		}
	}
	inInt, seenDigits := true, false // inInt: still in the integer part (decimal point not seen yet)
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == '"':
			j := strings.IndexByte(s[i+1:], '"')
			if j < 0 {
				return nil // unclosed quote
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
			// A locale tag only ([$-409]) produces no literal; when the locale's first
			// character selects a localized digit shape ([$-3000401]), it cannot be
			// rendered, so abandon the format.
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
			// Integer part: commas between placeholders enable thousands grouping --
			// Excel always groups by 3 regardless of placeholder count per group
			// ("#,##", "0,0", "0,00000" all use 3; see POI NumberFormatTests' Excel
			// expectations); commas not followed by another placeholder are thousands
			// scaling (each divides by 1000).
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
				toks = append(toks, numTok{kind: 'L', text: ","}) // comma before any placeholder is a literal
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
				// literals between E and placeholders are still output ("E+|" + "5").
				toks = append(toks, numTok{kind: 'E', text: string(c) + lits, expMin: expMin, expPlus: plus})
				i += 1 + end
			} else {
				lit.WriteByte(c) // e/E not followed by digit placeholders is a literal
				i++
			}
		case c == '/':
			return nil // fraction format
		case isASCIILetter(c):
			return nil // bare letter in a numeric section: date tokens were detected earlier; others (localized General variants, etc.) are unsupported
		case c == '@':
			i++ // text placeholder: meaningless for numbers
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

// digitRunLen returns the count of consecutive digit placeholders from the start.
func digitRunLen(s string) int {
	i := 0
	for i < len(s) && isDigitPlaceholder(s[i]) {
		i++
	}
	return i
}

// scanExponent checks whether an exponent part follows E/e: optional sign,
// then digit placeholders (possibly after literals; Excel allows
// "E+literal#", measured in POI NumberFormatApproxTests). Commas inside the
// placeholder region are dropped. Returns the end index of the placeholder
// region (relative to rest), the literals between E and placeholders, the
// minimum digit count, and whether a plus sign is present.
func scanExponent(rest string) (end int, lits string, expMin int, plus, ok bool) {
	pos := 0
	if rest != "" && (rest[0] == '+' || rest[0] == '-') {
		plus = rest[0] == '+'
		pos++
	}
	for j := pos; j < len(rest); {
		if isDigitPlaceholder(rest[j]) {
			lits = rest[pos:j]
			// Mixed placeholder/comma region: count placeholders, drop commas.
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
		j++ // literal: skip ahead looking for placeholders
	}
	return 0, "", 0, false, false
}

// innerCurrency splits bracket content [$...] (with the syntax marker $ already
// removed): [$€-407] and [$HKD $] are currency symbol plus optional locale tag;
// [$-409] is a locale tag only.
func innerCurrency(inner string) (symbol, locale string) {
	if k := strings.LastIndexByte(inner, '-'); k >= 0 {
		return inner[:k], inner[k+1:]
	}
	return inner, ""
}

// render outputs the display text of value v under this format.
func (f *excelFormat) render(v float64, date1904 bool) string {
	idx, ok := f.pick(v)
	if !ok {
		return formatNumber(v)
	}
	return f.sections[idx].render(v, idx == 0, date1904)
}

// pick selects a section: with condition sections, take the first whose
// condition holds; if none hold, take the first unconditional one. When all
// are unconditional, select by sign (negative uses the second, zero the third).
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

// matchCond reports whether the value satisfies the condition.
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

// render outputs the display text of the value in this section. first reports
// whether this is the first section: the first section supplies the minus sign
// (single-section formats add it automatically); negative sections get their
// sign or parentheses from in-section literals.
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

// renderNumber renders digits and literals of a numeric section. v may be negative (the caller adds the sign).
func (sec *section) renderNumber(v float64) string {
	r := new(big.Rat)
	if v != 0 {
		// Excel displays 15 significant digits: take the decimal representation at
		// that precision, then round decimal half-up (2.675 displays as 2.68, not 2.67
		// as binary rounding would give).
		r.SetString(strconv.FormatFloat(math.Abs(v), 'e', 14, 64))
	}
	if sec.exp {
		// In scientific notation, % and thousands-scaling commas do not scale the
		// mantissa -- the exponent is computed from the unscaled value, and the tokens
		// are output literally ("#%e+#" x 123456.789 displays "1%e+5", matching Excel).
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
			// Engineering notation: exponent is a multiple of the integer digit count
			// (negative exponents round down; Excel shows -4 as -5 with 5 integer digits).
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
		intStr = "0" // scientific notation has at least one integer digit (0 displays as 0.e+0)
	}
	var b strings.Builder
	for _, t := range sec.tokens {
		switch t.kind {
		case 'L':
			if sec.exp && t.text == "," {
				continue // commas are not rendered in scientific notation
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

// renderInt renders the integer part: pad to minimum digits, then insert thousands separators by group size.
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

// renderDec renders the fractional part: drop optional trailing zeros, keeping at least min digits.
func renderDec(decStr string, min int) string {
	for len(decStr) > min && strings.HasSuffix(decStr, "0") {
		decStr = decStr[:len(decStr)-1]
	}
	return decStr
}

// roundHalfUp rounds a non-negative fraction half-up (away from zero) to
// decimals places; returns the integer digit string without leading zeros
// (empty for zero) and a fixed-length fractional digit string.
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

// decimalExponent returns v's decimal order of magnitude (exponent of the shortest d.ddde+/-xx form).
func decimalExponent(v float64) int {
	_, exp, _ := strings.Cut(strconv.FormatFloat(math.Abs(v), 'e', -1, 64), "e")
	e, _ := strconv.Atoi(exp)
	return e
}

// pow10 returns 10 to the n-th power (n non-negative).
func pow10(n int) *big.Int {
	if n < 0 {
		n = 0
	}
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

// renderDate outputs ISO text for dates/times. Unlike display style, this is
// owl's convention: time-only outputs just the time (no noisy 1900-01-01 date),
// and elapsed formats output total duration ([h]:mm:ss of 26.5 hours is
// 26:30:00, not 1900-01-01 02:30:00).
func renderDate(v float64, flags dateFlags, date1904 bool) string {
	if v < 0 {
		return formatNumber(v) // negative serial has no date meaning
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
		text += " 00:00:00" // datetime format: whole-day serials also include a time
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
