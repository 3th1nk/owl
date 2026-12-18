package docx

import (
	"testing"
)

// parseNumberingForTest constructs Numbering from a minimal numbering.xml.
const numberingXML = `<?xml version="1.0"?><numbering xmlns:w="urn:test">
<w:abstractNum w:abstractNumId="0">
  <w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl>
  <w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="lowerLetter"/><w:lvlText w:val="%2)"/></w:lvl>
  <w:lvl w:ilvl="2"><w:start w:val="1"/><w:numFmt w:val="lowerRoman"/><w:lvlText w:val="(%3)"/></w:lvl>
</w:abstractNum>
<w:abstractNum w:abstractNumId="1">
  <w:lvl w:ilvl="0"><w:start w:val="5"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1."/></w:lvl>
  <w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="decimal"/><w:lvlText w:val="%1.%2."/></w:lvl>
</w:abstractNum>
<w:abstractNum w:abstractNumId="2">
  <w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="bullet"/><w:lvlText w:val=""/></w:lvl>
  <w:lvl w:ilvl="1"><w:start w:val="1"/><w:numFmt w:val="none"/><w:lvlText w:val="%1.%2"/></w:lvl>
</w:abstractNum>
<w:abstractNum w:abstractNumId="3">
  <w:lvl w:ilvl="0"><w:start w:val="1"/><w:numFmt w:val="upperRoman"/><w:lvlText w:val="%1"/></w:lvl>
</w:abstractNum>
<w:num w:numId="1"><w:abstractNumId w:val="0"/></w:num>
<w:num w:numId="2"><w:abstractNumId w:val="1"/></w:num>
<w:num w:numId="3"><w:abstractNumId w:val="2"/></w:num>
<w:num w:numId="4"><w:abstractNumId w:val="3"/></w:num>
<w:num w:numId="5"><w:abstractNumId w:val="1"/>
  <w:lvlOverride w:ilvl="0"><w:startOverride w:val="10"/></w:lvlOverride>
</w:num>
<w:num w:numId="6"><w:abstractNumId w:val="1"/>
  <w:lvlOverride w:ilvl="1"><w:lvl w:ilvl="1"><w:start w:val="3"/><w:numFmt w:val="upperLetter"/><w:lvlText w:val="%1.%2)"/></w:lvl></w:lvlOverride>
</w:num>
</numbering>`

func testNumbering(t *testing.T) *Numbering {
	t.Helper()
	return parseNumbering([]byte(numberingXML))
}

// TestNumberingMarkers: multi-level template substitution, deeper reset, bullet/none, and all counter formats.
func TestNumberingMarkers(t *testing.T) {
	n := testNumbering(t)
	cases := []struct {
		numId, ilvl int
		want        string
	}{
		{1, 0, "1."},
		{1, 0, "2."},
		{1, 1, "a)"}, // deeper level restarts from start
		{1, 1, "b)"},
		{1, 0, "3."}, // return to shallow level
		{1, 1, "a)"}, // deeper level was reset
		{1, 2, "(i)"},
		{1, 2, "(ii)"},
		{2, 0, "5."}, // start=5
		{2, 1, "5.1."},
		{2, 1, "5.2."},
		{2, 0, "6."},
		{2, 1, "6.1."},
		{3, 0, ""},  // bullet: no label
		{3, 1, ""},  // none: no label
		{4, 0, "I"}, // upperRoman, literal template without dot
		{4, 0, "II"},
		{5, 0, "10."}, // startOverride=10
		{5, 0, "11."},
		{6, 1, "5.C)"}, // lvlOverride full-level replacement: upperLetter, template includes parent level
		{6, 1, "5.D)"}, // %1 takes its start value when parent level unused (abstract 1 start=5)
		{99, 0, ""},    // undefined numId
	}
	for _, c := range cases {
		if got := n.Marker(c.numId, c.ilvl); got != c.want {
			t.Errorf("Marker(%d,%d) = %q, want %q", c.numId, c.ilvl, got, c.want)
		}
	}
}

// TestFormatCounter: counter rendering for each numbering format.
func TestFormatCounter(t *testing.T) {
	cases := []struct {
		v    int
		kind string
		want string
	}{
		{27, "lowerLetter", "aa"},
		{28, "upperLetter", "BB"},
		{9, "decimalZero", "09"},
		{14, "lowerRoman", "xiv"},
		{4, "chineseCounting", "四"},
		{11, "chineseCounting", "十一"},
		{21, "chineseCountingThousand", "二十一"},
		{110, "chineseCountingThousand", "一百一十"},
		{101, "chineseCountingThousand", "一百〇一"},
		{100010, "chineseCountingThousand", "一十万〇一十"},
		{10, "chineseLegalSimplified", "壹拾"},
		{10001, "chineseLegalSimplified", "壹萬零壹"},
		{3, "ideographDigital", "三"},
		{12, "decimalFullWidth", "１２"},
		{2, "ideographTraditional", "乙"},
		{3, "japaneseCounting", "三"},
		{21, "japaneseCounting", "二十一"},
		{1, "decimalEnclosedCircle", "①"},
		{21, "decimalEnclosedCircle", "21"},      // beyond symbol table falls back to decimal
		{1000000, "chineseCountingThousand", ""}, // Word: empty from one million
		{3, "ordinal", "3"},
		{7, "custom", "7"},
	}
	for _, c := range cases {
		if got := formatCounter(c.v, c.kind); got != c.want {
			t.Errorf("formatCounter(%d,%q) = %q, want %q", c.v, c.kind, got, c.want)
		}
	}
}

// TestStyleNumbering: numbering inheritance along the style chain: numId and ilvl inherit independently, numId=0 clears explicitly.
func TestStyleNumbering(t *testing.T) {
	const xml = `<?xml version="1.0"?><styles xmlns:w="urn:test">
<w:style w:type="paragraph" w:styleId="Base" w:customStyle="1"><w:pPr><w:numPr><w:numId w:val="9"/></w:numPr></w:pPr></w:style>
<w:style w:type="paragraph" w:styleId="Mid" w:customStyle="1"><w:basedOn w:val="Base"/></w:style>
<w:style w:type="paragraph" w:styleId="Leaf" w:customStyle="1"><w:basedOn w:val="Mid"/><w:pPr><w:numPr><w:ilvl w:val="2"/></w:numPr></w:pPr></w:style>
<w:style w:type="paragraph" w:styleId="NoNum" w:customStyle="1"><w:basedOn w:val="Mid"/><w:pPr><w:numPr><w:numId w:val="0"/></w:numPr></w:pPr></w:style>
</styles>`
	s := &Styles{outline: map[string]int{}, defs: map[string]styleDef{}}
	s.parse([]byte(xml))
	if id, lvl := s.StyleNumbering("Mid"); id != 9 || lvl != 0 {
		t.Errorf("Mid = (%d,%d), want (9,0)", id, lvl)
	}
	if id, lvl := s.StyleNumbering("Leaf"); id != 9 || lvl != 2 {
		t.Errorf("Leaf = (%d,%d), want (9,2) (ilvl inherited independently)", id, lvl)
	}
	if id, _ := s.StyleNumbering("NoNum"); id != 0 {
		t.Errorf("NoNum should explicitly clear numbering, got %d", id)
	}
	if id, _ := s.StyleNumbering("UnknownStyle"); id != -1 {
		t.Errorf("unknown style should have no numbering, got %d", id)
	}
}
