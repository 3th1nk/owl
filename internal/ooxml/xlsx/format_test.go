package xlsx

import "testing"

// formatCases expectations come from Excel's display result for the same
// format code (the "Result (expected)" column of POI NumberFormatTests.xlsx
// and actual Excel behavior).
var formatCases = []struct {
	code string
	v    float64
	want string
}{
	// General and text formats: raw value
	{"General", 12.344, "12.344"},
	{"GENERAL", 12.344, "12.344"},
	{"@", 12, "12"},
	{"", 12, "12"},

	// Decimal places and zero padding
	{"0.00", 12.344, "12.34"},
	{"0.00", 2.675, "2.68"}, // decimal rounding at 15 significant digits, not binary value
	{"0.0", 12.344, "12.3"},
	{"0.000", 0.3333333333, "0.333"},
	{"000.00", 12.3, "012.30"},
	{"###.##", 12.344, "12.34"},
	{"#.##", 12.3, "12.3"},
	{"0.##", 5, "5."},
	{"#.#", 0.4, ".4"},
	{"#", 0.4, ""}, // format with no required digits displays blank for zero
	{"0000", 42, "0042"},

	// Thousands grouping and scaling (group size is always 3, independent of placeholder count)
	{"#,##0", 1234567.891, "1,234,568"},
	{"#,##0.00", 1234.5, "1,234.50"},
	{"#,###", 1234567, "1,234,567"},
	{"#,##", 1234567, "1,234,567"},
	{"0,0", 12, "12"},
	{"0,0", 1234567, "1,234,567"},
	{"0,000", 1234567, "1,234,567"},
	{"0,00000", 123456, "123,456"},
	{"0,0000000", 1234567, "01,234,567"},
	{",#", 1234567, ",1234567"}, // comma before any placeholder is a literal
	{"#,##0,", 1234567, "1,235"},
	{"0.0,", 12345678, "12345.7"},
	{"#,##0.000_ ", 1.2345, "1.235"}, // trailing space is layout only

	// Percent
	{"0%", 0.0617, "6%"},
	{"0.0%", 0.0617, "6.2%"},
	{"0.00%", 0.123456, "12.35%"},
	{"0.0%", 0.13079200000000002, "13.1%"},
	{"0%", 0.004, "0%"},
	{"0%", -0.0617, "-6%"},
	{"0.0%", 1.23456789, "123.5%"},

	// Currency and literals
	{`"$"#,##0.00`, 1234.5, "$1,234.50"},
	{`£000.00`, 12.3, "£012.30"},
	{`$###.00`, 12.3, "$12.30"},
	{`#,##0.00\ [$USD];\-#,##0.00\ [$USD]`, -1234.5, "-1,234.50 USD"},
	{`#,##0.00\ [$€-40C]`, 1234.5, "1,234.50 €"},
	{`[$HKD $]#,##0`, 1234, "HKD $1,234"},
	{`\a $#.00" profit"`, 12.3, "a $12.30 profit"},
	{`"before "¥#.00`, 12.3, "before ¥12.30"},
	{`#,##0.00"°"`, 12.345, "12.35°"},

	// Sections: positive;negative;zero
	{`"$"#,##0_);\("$"#,##0\)`, -1234, "($1,234)"},
	{`"$"#,##0_);\("$"#,##0\)`, 1234, "$1,234"},
	{`#,##0.00_);\(#,##0.00\)`, -1234.5, "(1,234.50)"},
	{`0.00_);[Red]\-0.00\ `, -3.456, "-3.46"},
	{`###0;-###0`, -12, "-12"},
	{`#,##0;-#,##0;0`, 0, "0"},
	{`#,##0;-#,##0;0`, -5, "-5"},
	{`_(* #,##0_);_(* \(#,##0\);_(* "-"_);_(@_)`, 0, "-"},
	{`_(* #,##0_);_(* \(#,##0\);_(* "-"_);_(@_)`, -1234567, "(1,234,567)"},
	{`_("$"* #,##0.00_);_("$"* \(#,##0.00\);_("$"* "-"??_);_(@_)`, 0, "$-"},
	{`_("$"* #,##0.00_);_("$"* \(#,##0.00\);_("$"* "-"??_);_(@_)`, 1234.5, "$1,234.50"},
	{`[$$-409]#,##0.00_);[Red]\([$$-409]#,##0.00\)`, -1234.5, "($1,234.50)"},
	{`"TRUE";"TRUE";"FALSE"`, 0, "FALSE"},
	{`"TRUE";"TRUE";"FALSE"`, 5, "TRUE"},

	// Condition sections
	{`[<0]"";0%`, -0.5, ""},
	{`[<0]"";0%`, 0.5, "50%"},
	{`[=0]?;#,##0.00`, 0, ""},
	{`[=0]?;#,##0.00`, 1234.5, "1,234.50"},
	{`[>999999]#,,"M";[>999]#,"K";#`, 1500000, "2M"},
	{`[>999999]#,,"M";[>999]#,"K";#`, 1500, "2K"},
	{`[>999999]#,,"M";[>999]#,"K";#`, 999, "999"},
	{`[>0]0.0;[<=0]-0.0`, -2.5, "-2.5"},

	// Scientific and engineering notation
	{"0.00E+00", 12345.6789, "1.23E+04"},
	{"0.00000000E+00", 1234.5, "1.23450000E+03"},
	{"0.00E+00", 0, "0.00E+00"},
	{"0.00E+00", 0.0000123, "1.23E-05"},
	{"0.00e+00", 12345.6789, "1.23e+04"},
	{"##0.0E+0", 12345.6789, "12.3E+3"},
	{"##0.0E+0", 123456.789, "123.5E+3"},
	{"0.00E+00", 1.5e+300, "1.50E+300"},
	// In scientific notation, % and scaling commas do not scale; E may be
	// followed by literals before placeholders (measured in Excel/POI
	// NumberFormatApproxTests).
	{"#%e+#", 123456.789, "1%e+5"},
	{"#e+#%", 123456.789, "1e+5%"},
	{"#,e+#", 123456.789, "1e+5"},
	{"#e+#,", 123456.789, "1e+5"},
	{`|#.#|E+|#|`, 123456.789, "|1.2|E|+5|"},
	{`|#.#|e+|000,00|`, 1.2345678e+142, "|1.2|e|+00142|"},
	{"0,000000.0000e+0", 123456.789, "0,123,456.7890e+0"},

	// Unsupported syntax: raw value
	{"# ?/?", 1.25, "1.25"},
	{`[$-3000401]0`, 123, "123"},           // localized digit shape
	{`[DBNum1][$-804]General`, 123, "123"}, // Chinese numerals
	{"0.0", 12.3, "12.3"},                  // control
}

func TestFormatRender(t *testing.T) {
	for _, c := range formatCases {
		f := parseFormat(c.code)
		var got string
		if f == nil {
			got = formatNumber(c.v)
		} else {
			got = f.render(c.v, false)
		}
		if got != c.want {
			t.Errorf("format %q x %v = %q, want %q", c.code, c.v, got, c.want)
		}
	}
}

// TestFormatUnsupported verifies unsupported formats parse to nil (callers output the raw value).
func TestFormatUnsupported(t *testing.T) {
	for _, code := range []string{
		"# ??/??",      // fraction
		`[$-1010409]0`, // localized digit shape
		"0;0;0;0;0",    // more than four sections
		`0.0"x`,        // unclosed quote
		"0.00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000",
	} {
		if parseFormat(code) != nil {
			t.Errorf("format %q should be unsupported", code)
		}
	}
}

// Date/time formats do not use display style; they uniformly output ISO
// (time-only has no 1900 date; elapsed formats output total duration).
var dateCases = []struct {
	code string
	v    float64
	want string
}{
	{"mm-dd-yy", 45292, "2024-01-01"}, // built-in 14
	{"yyyy/mm/dd", 45292, "2024-01-01"},
	{"yyyy\\-mm\\-dd", 45292, "2024-01-01"},
	{"dd.mm.yyyy", 40544, "2011-01-01"},
	{"mm/dd/yyyy", 40544, "2011-01-01"},
	{"mmm\\ d\\,\\ yyyy", 40544, "2011-01-01"},
	{`[$-409]mmmm\ d\,\ yyyy;@`, 45292, "2024-01-01"},
	{`[$-F800]dddd\,\ mmmm\ dd\,\ yyyy`, 45292, "2024-01-01"},
	{"mm-dd-yy", 45292.5, "2024-01-01 12:00:00"},
	{"m/d/yy h:mm", 45292, "2024-01-01 00:00:00"}, // built-in 22: datetime
	{"yyyy\\-mm\\-dd\\ h:mm", 45292.520833333, "2024-01-01 12:30:00"},
	{"dd\\-mmm\\-yyyy\\ hh:mm:ss.000", 40544.5, "2011-01-01 12:00:00"},
	{`h"h"mm"m"ss"s";@`, 0.5625, "13:30:00"},
	{"h:mm", 0.5625, "13:30:00"},                  // built-in 20: time only
	{"h:mm:ss AM/PM", 0.5625, "13:30:00"},         // built-in 19
	{"mm:ss", 0.5625, "13:30:00"},                 // built-in 45
	{"mmss.0", 0.5625, "13:30:00"},                // built-in 47
	{"[h]:mm:ss", 1.1041666666666667, "26:30:00"}, // built-in 46: elapsed
	{"[hh]:mm", 26.5 / 24, "26:30:00"},
	{"[=0]?;[<4.16666666666667][hh]:mm:ss;[hh]:mm", 1.5, "36:00:00"},
	{"h:mm", -1, "-1"}, // negative serial has no date meaning
}

func TestFormatDates(t *testing.T) {
	for _, c := range dateCases {
		f := parseFormat(c.code)
		if f == nil {
			t.Errorf("format %q should parse", c.code)
			continue
		}
		if got := f.render(c.v, false); got != c.want {
			t.Errorf("format %q x %v = %q, want %q", c.code, c.v, got, c.want)
		}
	}
}

// TestBuiltinFormats exercises built-in IDs through ParseStyles (without explicit format codes).
func TestBuiltinFormats(t *testing.T) {
	const stylesXML = `<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cellXfs>` +
		`<xf numFmtId="2"/><xf numFmtId="5"/><xf numFmtId="9"/><xf numFmtId="10"/><xf numFmtId="11"/><xf numFmtId="43"/>` +
		`<xf numFmtId="20"/><xf numFmtId="27"/><xf numFmtId="46"/><xf numFmtId="12"/><xf numFmtId="0"/></cellXfs></styleSheet>`
	s := ParseStyles([]byte(stylesXML), false)
	cases := []struct {
		style int
		v     float64
		want  string
	}{
		{0, 12.344, "12.344"},         // 2: 0.00 -- plain number format not rendered (same as docling)
		{1, -1234, "($1,234)"},        // 5: currency, rendered
		{2, 0.0617, "6%"},             // 9: 0%, rendered
		{3, 0.0617, "6.17%"},          // 10: 0.00%, rendered
		{4, 12345.6789, "12345.6789"}, // 11: scientific notation not rendered
		{5, -1234567, "-1234567"},     // 43: accounting without currency symbol, not rendered
		{6, 0.5625, "13:30:00"},       // 20: h:mm
		{7, 45292, "2024-01-01"},      // 27: East Asian date variant
		{8, 26.5 / 24, "26:30:00"},    // 46: [h]:mm:ss
		{9, 1.25, "1.25"},             // 12: fraction, unsupported
		{10, 12.344, "12.344"},        // 0: General
	}
	for _, c := range cases {
		if got, _ := s.valueText(c.v, c.style); got != c.want {
			t.Errorf("style %d x %v = %q, want %q", c.style, c.v, got, c.want)
		}
	}
	if _, ok := s.valueText(5, 1); !ok {
		t.Error("currency format should report formatted")
	}
	if _, ok := s.valueText(0.5, 2); !ok {
		t.Error("percent format should report formatted")
	}
	if _, ok := s.valueText(45292, 7); ok {
		t.Error("date format only changes representation, should not report formatted")
	}
	if _, ok := s.valueText(5, 0); ok {
		t.Error("plain number format is not rendered, should not report formatted")
	}
}
