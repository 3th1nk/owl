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

// resolveCellText turns a cell's value text into readable text based on the t
// attribute (matching craft-xlsx cell() type dispatch). Numbers use the style's
// number format (see format.go); when formatting scaled or rounded the text
// away from the original value, the raw number is kept in cell.Raw for lossless
// access by callers.
func resolveCellText(cell *Cell, v string, shared []SharedString, styles *Styles) string {
	v = strings.TrimSpace(v)
	switch cell.typed {
	case "s": // sharedStrings index
		if idx, err := strconv.Atoi(v); err == nil && idx >= 0 && idx < len(shared) {
			cell.Runs = shared[idx].Runs
			return shared[idx].Text
		}
		if v == "" {
			return ""
		}
		return v
	case "str": // formula string result
		return decodeXString(v)
	case "inlineStr": // text inside is
		return decodeXString(v)
	case "b":
		if v == "1" || strings.EqualFold(v, "true") {
			return "true"
		}
		return "false"
	case "e": // errors kept as-is, e.g. #DIV/0!
		return v
	case "d": // ISO date string kept as-is
		return v
	default: // n: number rendered with number format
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

// formatNumber converts a number to text: integral values print as integers,
// others in decimal.
func formatNumber(n float64) string {
	if n == math.Trunc(n) && math.Abs(n) < 1e15 {
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return strconv.FormatFloat(n, 'g', -1, 64)
}

// xEscapeRe matches Excel's _xHHHH_ private escapes.
var xEscapeRe = regexp.MustCompile(`_x([0-9A-Fa-f]{4})_`)

// decodeXString decodes _xHHHH_ escapes (e.g. _x000A_ -> newline).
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

// Epoch base dates: Excel serial 1 = 1900-01-01; from serial 61 on the
// fictitious 1900-02-29 shifts everything one day, so the two ranges use
// different epochs.
var (
	epoch1899Dec31 = time.Date(1899, 12, 31, 0, 0, 0, 0, time.UTC)
	epoch1899Dec30 = time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	epoch1904Jan1  = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
)

// serialToText converts an Excel date serial to text, with an ISO time part
// when it has a time (time of day rounded to the nearest second, matching Excel
// display).
func serialToText(serial float64, date1904 bool) string {
	if serial < 0 || serial > 2958465 { // beyond 9999-12-31: do not convert
		return formatNumber(serial)
	}
	days := int(serial)
	frac := serial - float64(days)

	var t time.Time
	if date1904 {
		t = epoch1904Jan1
	} else if days == 60 {
		// Serial 60 is the fictitious 1900-02-29 Excel keeps for Lotus 1-2-3
		// compatibility; map it to 1900-02-28.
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

// Built-in date/time format IDs (ECMA-376 §18.8.30): 14-22 are general
// date/time, 27-36 and 50-58 East Asian calendar variants (classification in
// builtinDateKind in format.go).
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

// FontStyle is the typographic attributes of one font definition in styles.xml.
type FontStyle struct {
	Name   string
	Size   float64 // in pt
	Bold   bool
	Italic bool
}

// Styles holds the styles.xml info needed for number rendering and cell font
// styles.
type Styles struct {
	Date1904  bool // passed in from the workbook
	numFmts   map[uint64]string
	fonts     []FontStyle
	xfFmtIDs  []uint64                // numFmtId of each cellXfs xf
	xfFontIDs []int                   // fontId of each cellXfs xf (-1 when no matching font)
	xfAligns  []string                // raw alignment/horizontal of each cellXfs xf ("" when undeclared)
	formats   map[uint64]*excelFormat // numFmtId -> parse result; nil for General/text/unsupported (raw number output)
}

// Font returns the read-only font style for a cell style index; nil when no
// font is defined or all fields are zero.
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

// FontByID returns the read-only font style for a font table index (rich-text
// run fonts in XLSB); nil when the index is out of range.
func (s *Styles) FontByID(id int) *FontStyle {
	if s == nil || id < 0 || id >= len(s.fonts) {
		return nil
	}
	return &s.fonts[id]
}

// Run is one rich-text formatting run of a cell string: Start is the zero-based
// rune offset into the cell text where the run begins (it applies up to the
// next run's start), Font the run's font (nil when the run carries no font
// properties or the font index is out of range).
type Run struct {
	Start int
	Font  *FontStyle
}

// utf16OffsetToRune converts a UTF-16 code unit offset into a rune offset in s
// (offsets past the end clamp to the rune count).
func utf16OffsetToRune(s string, ich int) int {
	if ich <= 0 {
		return 0
	}
	units, runes := 0, 0
	for _, r := range s {
		if units >= ich {
			return runes
		}
		units++
		if r > 0xFFFF {
			units++
		}
		runes++
	}
	return runes
}

// Align returns the raw horizontal alignment of a cell style index (the
// cellXfs xf's alignment/horizontal; "" when undeclared or out of range).
func (s *Styles) Align(styleIdx int) string {
	if s == nil || styleIdx < 0 || styleIdx >= len(s.xfAligns) {
		return ""
	}
	return s.xfAligns[styleIdx]
}

// FormatCode returns the number format code of a cell style index ("" for
// General, unsupported or out of range). Built-in ids resolve through
// builtinFormatCodes (writers reference them by id without a numFmt element).
func (s *Styles) FormatCode(styleIdx int) string {
	if s == nil || styleIdx < 0 || styleIdx >= len(s.xfFmtIDs) {
		return ""
	}
	id := s.xfFmtIDs[styleIdx]
	if code, ok := s.numFmts[id]; ok && code != "" {
		return code
	}
	return builtinFormatCodes[id]
}

// xlsHorizAlign maps the 3-bit horizontal alignment of a BIFF8 XF / MS-XLSB
// XF alignment byte to its OOXML-style token ("" for general and values
// without an IR equivalent: fill, center-across-selection, distributed).
func xlsHorizAlign(v int) string {
	switch v {
	case 1:
		return "left"
	case 2:
		return "center"
	case 3:
		return "right"
	case 5:
		return "justify"
	}
	return ""
}

// ParseStyles parses styles.xml; returns an empty table when the part is
// missing or malformed (numbers get no format rendering). Only xf entries in
// cellXfs map to cell style indices; cellStyleXfs is ignored.
func ParseStyles(data []byte, date1904 bool) *Styles {
	s := &Styles{Date1904: date1904, numFmts: map[uint64]string{}}
	if data == nil {
		return s
	}
	inFonts, inFont := false, false
	inCellXfs := false
	inXf := false
	var curFont FontStyle
	var curFmtID uint64
	curFontID := -1
	curAlign := ""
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
				curAlign = ""
				inXf = true
				if id, err := strconv.ParseUint(attrVal(t, "numFmtId"), 10, 64); err == nil {
					curFmtID = id
				}
				if fid, err := strconv.Atoi(attrVal(t, "fontId")); err == nil && fid >= 0 {
					curFontID = fid
				}
			case "alignment":
				if inXf {
					curAlign = attrVal(t, "horizontal")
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
					s.xfAligns = append(s.xfAligns, curAlign)
				}
				inXf = false
			}
		}
		return nil
	})
	// Format codes are evaluated once after parsing; Styles is not modified while reading worksheets.
	s.indexFormats()
	return s
}

func (s *Styles) indexFormats() {
	s.formats = map[uint64]*excelFormat{}
	for _, id := range s.xfFmtIDs {
		if _, ok := s.formats[id]; !ok {
			s.formats[id] = s.parseFormatID(id)
		}
	}
}

// parseXMLBoolDefaultTrue parses an OOXML boolean attribute (<b/> defaults to
// true when val is absent; val="0"/"false" is false).
func parseXMLBoolDefaultTrue(v string) bool {
	if v == "" {
		return true
	}
	return v != "0" && !strings.EqualFold(v, "false")
}

// valueText renders a number with the cell style's number format. The scope
// matches docling's conservative policy (its Excel backend intentionally
// "restores only percentage and currency, keeps raw values for the rest"):
// percentage and currency are display transforms (x100, added symbols) and
// skipping them loses document semantics; plain numeric formats (0.00,
// thousands separators, scientific notation, etc.) output the raw value --
// display forms lose precision to rounding, and docling leaves those untouched
// too. Dates/times are always ISO (a lossless representation change, see
// renderDate in format.go). formatted=false means the output matches the raw
// value one-to-one and Raw is not set.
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

// hasCurrencyMark reports whether a numeric section has a currency mark:
// literal currency symbols such as $ and € ([$€-407] markers are converted to
// literals during parsing).
func hasCurrencyMark(sec *section) bool {
	for _, t := range sec.tokens {
		if t.kind == 'L' && strings.ContainsAny(t.text, currencyChars) {
			return true
		}
	}
	return false
}

// currencyChars lists common currency symbols (a frequent subset of Unicode Sc,
// covering every actual use in the corpus).
const currencyChars = "$¢£¤¥€₹₽₩₫₱₴₸ƒ￥￡＄"

// parseFormatID looks up and parses the format code for an ID; custom numFmt
// definitions take precedence over built-in IDs.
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
	// Built-in date IDs without a general code (East Asian calendar variants): classify only, do not parse tokens.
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

// RenderNumber renders a number with an Excel number format (reused by legacy
// Office backends using the same format): numFmtID is the built-in ID, code is
// the custom format code (non-empty wins); the policy matches XLSX cells --
// dates/times use ISO, percentage and currency display transforms apply, and
// plain numeric formats return false so the caller outputs the raw value.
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

// attrVal returns an element attribute value matched by Local name, or "" if absent.
func attrVal(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// attrValNS returns an attribute value from a relationship namespace prefix
// (e.g. r:id), matched by Local name.
func attrValNS(se xml.StartElement, name string) string {
	return attrVal(se, name)
}
