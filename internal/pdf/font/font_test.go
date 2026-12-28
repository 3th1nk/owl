package font

import "testing"

func TestSimpleEncodings(t *testing.T) {
	// WinAnsi: euro sign at 0x80 and ASCII.
	f := &Font{Kind: KindSimple, Encoding: "WinAnsiEncoding"}
	if got := f.Decode([]byte{0x80}); got != "€" {
		t.Errorf("WinAnsi 0x80 = %q, want €", got)
	}
	if got := f.Decode([]byte("Hi!")); got != "Hi!" {
		t.Errorf("ASCII = %q", got)
	}
	// Standard: 0xA0 is a space (Latin-1 NBSP maps to a space in StandardEncoding).
	std := &Font{Kind: KindSimple, Encoding: "StandardEncoding"}
	if got := std.Decode([]byte{0x41, 0xA0, 0x42}); got != "A B" {
		t.Errorf("Standard 0xA0 = %q, want A B", got)
	}
	// Control code (no ToUnicode): match poppler and emit nothing.
	if got := std.Decode([]byte{0x01}); got != "" {
		t.Errorf("control char = %q, want empty string", got)
	}
}

func TestToUnicodeBFChar(t *testing.T) {
	cmap := ParseCMap(`/CIDInit /ProcSet findresource begin
3 begin
1 begin
/cidrange <<
<41> <43> <4E2D6587>
>> beginbfchar
<41> <4E2D>
<42> <6587>
endbfchar
end
end`)
	if cmap == nil || len(cmap.single) != 2 {
		t.Fatalf("bfchar entry count = %d", len(cmap.single))
	}
	if cmap.single[0x41] != "中" || cmap.single[0x42] != "文" {
		t.Errorf("bfchar mapping = %q %q", cmap.single[0x41], cmap.single[0x42])
	}
}

func TestToUnicodeBFRange(t *testing.T) {
	// Range <10>-<13> increments from U+3041; list form maps item by item.
	cmap := ParseCMap(`beginbfrange
<0010> <0013> <3041>
<0020> <0021> [<4E00> <4E8C>]
endbfrange`)
	got := cmap.MapDouble([]byte{0x00, 0x10, 0x00, 0x12, 0x00, 0x20, 0x00, 0x21})
	if got != "ぁぃ一二" {
		t.Errorf("range mapping = %q, want U+3041 U+3043 U+4E00 U+4E8C", got)
	}
}

func TestType0Decode(t *testing.T) {
	cmap := ParseCMap(`beginbfchar
<4E2D> <4E2D>
<6587> <6587>
endbfchar`)
	f := &Font{Kind: KindType0, ToUnicode: cmap}
	if got := f.Decode([]byte{0x4E, 0x2D, 0x65, 0x87}); got != "中文" {
		t.Errorf("Type0 decode = %q, want U+4E2D U+6587", got)
	}
	// No ToUnicode: CIDs pass through identically (including low code points,
	// matching poppler -- ThuluthFeatures' control bytes are emitted verbatim).
	f2 := &Font{Kind: KindType0}
	if got := f2.Decode([]byte{0, 1, 0, 2}); got != "\u0001\u0002" {
		t.Errorf("no CMap = %q", got)
	}
}

func TestDifferencesEncoding(t *testing.T) {
	// /Differences: byte 65 maps to alpha (uni03B1 form) and beta (placeholder when built-in name beta is absent).
	diffs := map[byte]rune{
		65: GlyphNameRune("uni03B1"),
		66: GlyphNameRune("beta"),
	}
	f := &Font{Kind: KindSimple, Encoding: "WinAnsiEncoding", Differences: diffs}
	if got := f.Decode([]byte{65, 66}); got != "α\uFFFD" {
		t.Errorf("Differences decode = %q, want α plus placeholder (beta not in built-in table)", got)
	}
	// Built-in names: ASCII letter mapping.
	diffs2 := map[byte]rune{80: GlyphNameRune("P"), 81: GlyphNameRune("Q")}
	f2 := &Font{Kind: KindSimple, Encoding: "WinAnsiEncoding", Differences: diffs2}
	if got := f2.Decode([]byte{80, 81}); got != "PQ" {
		t.Errorf("built-in name Differences = %q, want PQ", got)
	}
}

func TestOverrideSingleWithRange(t *testing.T) {
	// Symbol case: single-byte bfrange (<01>-<06> -> Greek letters) participates in overrides.
	cmap := ParseCMap(`1 begincodespacerange <01> <06> end
6 beginbfrange
<01> <01> <03A3>
<02> <02> <03B5>
<03> <03> <03C7>
<04> <04> <03BF>
<05> <05> <03BD>
<06> <06> <03B4>
endbfrange`)
	f := &Font{Kind: KindSimple, Encoding: "StandardEncoding", ToUnicode: cmap}
	got := f.Decode([]byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06})
	if got != "Σεχονδ" {
		t.Errorf("bfrange override = %q, want Σεχονδ", got)
	}
}

func TestCIDFallbackIdentity(t *testing.T) {
	// Type0 without ToUnicode: CID code points pass through identically
	// (match poppler; control bytes are emitted verbatim too).
	f := &Font{Kind: KindType0}
	got := f.Decode([]byte{0x03, 0x3D, 0x00, 0x03})
	if got != "\u033D\u0003" {
		t.Errorf("CID fallback = %q, want U+033D + U+0003", got)
	}
}

func TestWidthsSimple(t *testing.T) {
	// /Widths has three widths from FirstChar=65; MissingWidth=300.
	w := ParseSimpleWidths(65, []float64{500, 600, 700}, 300)
	if got := w.GlyphWidth(65); got != 500 {
		t.Errorf("width of A = %v", got)
	}
	if got := w.GlyphWidth(67); got != 700 {
		t.Errorf("width of C = %v", got)
	}
	if got := w.GlyphWidth(90); got != 300 {
		t.Errorf("out-of-range should use MissingWidth = %v", got)
	}
	// Fallback estimate for nil.
	if got := (*Widths)(nil).GlyphWidth(65); got != 500 {
		t.Errorf("nil fallback = %v", got)
	}
}

func TestWidthsCIDFormats(t *testing.T) {
	// Two /W formats: list [c [w...]] and range [c1 c2 w].
	w := ParseCIDWidths(1000, []WidthEntry{
		ListWidthEntry(10, []float64{500, 600}),
		RangeWidthEntry(20, 30, 750),
	})
	if got := w.GlyphWidth(10); got != 500 || w.GlyphWidth(11) != 600 {
		t.Errorf("list format widths = %v %v", w.GlyphWidth(10), w.GlyphWidth(11))
	}
	if got := w.GlyphWidth(25); got != 750 {
		t.Errorf("range format width = %v", got)
	}
	if got := w.GlyphWidth(99); got != 1000 {
		t.Errorf("default /DW = %v", got)
	}
}

// cffIndex assembles a CFF INDEX structure (offSize=1, entries must be <= 255 bytes).
func cffIndex(entries [][]byte) []byte {
	if len(entries) == 0 {
		return []byte{0, 0}
	}
	out := []byte{byte(len(entries) >> 8), byte(len(entries)), 1}
	pos := 1
	out = append(out, 1) // First offset is always 1 (INDEX has count+1 offsets)
	for _, e := range entries {
		pos += len(e)
		out = append(out, byte(pos))
	}
	for _, e := range entries {
		out = append(out, e...)
	}
	return out
}

// buildCFF assembles minimal CFF font data: header + five sections
// (Name/Top DICT/String/GSubr/CharStrings) + optional charset and Encoding
// data. Top DICT offsets use 32-bit operands (29 + 4 bytes); when
// charsetData/encodingData is nil the corresponding offset is 0 (predefined).
func buildCFF(charsetData, encodingData []byte, nGlyphs int, strs []string) []byte {
	name := cffIndex([][]byte{[]byte("Test")})
	stringEntries := make([][]byte, len(strs))
	for i, s := range strs {
		stringEntries[i] = []byte(s)
	}
	stringIndex := cffIndex(stringEntries)
	charEntries := make([][]byte, nGlyphs)
	for i := range charEntries {
		charEntries[i] = []byte{0x0e} // endchar
	}
	charstrings := cffIndex(charEntries)

	// Layout offsets: header(4) + name + topDICT(23) + stringIndex + gsubr(2).
	csOff := 4 + len(name) + 23 + len(stringIndex) + 2
	charsetOff := csOff + len(charstrings)
	encOff := charsetOff + len(charsetData)
	if charsetData == nil {
		charsetOff = 0
	}
	if encodingData == nil {
		encOff = 0
	}
	var dict []byte
	for _, e := range []struct {
		val int
		op  byte
	}{{charsetOff, 15}, {encOff, 16}, {csOff, 17}} {
		dict = append(dict, 29, byte(e.val>>24), byte(e.val>>16), byte(e.val>>8), byte(e.val), e.op)
	}
	topIndex := append([]byte{0, 1, 1, 1, byte(len(dict) + 1)}, dict...)

	out := []byte{1, 0, 4, 1}
	out = append(out, name...)
	out = append(out, topIndex...)
	out = append(out, stringIndex...)
	out = append(out, 0, 0) // GSubr INDEX: empty
	out = append(out, charstrings...)
	out = append(out, charsetData...)
	out = append(out, encodingData...)
	return out
}

func TestCFFBuiltinEncodingFormat0(t *testing.T) {
	// charset format 0 (no count byte, SID count = nGlyphs-1):
	// GID1..3 -> SID 391 (String INDEX) / 34 ('A') / 1 (space);
	// Encoding format 0: code table entries follow GID order.
	charset := []byte{0, 0x01, 0x87, 0, 34, 0, 1}
	encoding := []byte{0, 3, 0xf1, 0x41, 0x20}
	f := FromDict("Type1", "", nil, nil, nil, buildCFF(charset, encoding, 3, []string{"uni0123"}))
	if f.Builtin == nil {
		t.Fatal("built-in encoding table not generated")
	}
	if got := f.Decode([]byte{0xf1, 0x41, 0x20}); got != "\u0123A " {
		t.Errorf("CFF built-in encoding decode = %q, want %q", got, "\u0123A ")
	}
}

func TestCFFEncodingFormat1Supplement(t *testing.T) {
	// charset format 1: (34,3) -> GID1..4 = 'A'..'D';
	// Encoding format 1 (0x80 bit has supplemental): range 65-68 -> GID1..4,
	// supplemental gives SIDs directly: 0xF1 -> 34 ('A'), 0xF2 -> 35 ('B').
	charset := []byte{1, 1, 0, 34, 3}
	encoding := []byte{0x81, 1, 65, 3, 2, 0xf1, 0, 34, 0xf2, 0, 35}
	f := FromDict("Type1", "", nil, nil, nil, buildCFF(charset, encoding, 4, nil))
	if got := f.Decode([]byte{65, 66, 67, 68, 0xf1, 0xf2}); got != "ABCDAB" {
		t.Errorf("format 1 + supplemental decode = %q, want ABCDAB", got)
	}
}

func TestCFFCharsetFormat2(t *testing.T) {
	// charset format 2: (1, 0x0001)(34, 0) -> GID1..3 = space/!/A.
	charset := []byte{2, 2, 0, 1, 0, 1, 0, 34, 0, 0}
	encoding := []byte{0, 3, 0xf1, 0xf2, 0xf3}
	f := FromDict("Type1", "", nil, nil, nil, buildCFF(charset, encoding, 4, nil))
	if got := f.Decode([]byte{0xf1, 0xf2, 0xf3}); got != " !A" {
		t.Errorf("charset format 2 decode = %q, want \" !A\"", got)
	}
}

func TestCFFFallbacks(t *testing.T) {
	// Predefined encoding fallback: Encoding offset 0 (Standard, matching built-in table).
	if got := cffBuiltinEncoding(buildCFF(nil, nil, 1, nil)); got != nil {
		t.Errorf("Encoding offset 0 should fall back to nil")
	}
	// Expert Encoding and predefined Expert/ExpertSubset charsets resolve
	// through the standard string table (Adobe Technical Note #5176).
	data := buildCFF([]byte{0, 1, 0, 34}, []byte{0, 1, 0x41}, 1, nil)
	sids, ok := parseCFFCharset(data, 1, 4)
	if !ok || len(sids) != 4 || sids[1] != 1 /* space */ {
		t.Errorf("predefined Expert charset = %v (ok=%v), want sids[1]=1", sids, ok)
	}
	if sids2, ok := parseCFFCharset(data, 2, 4); !ok || sids2[1] != 1 {
		t.Errorf("predefined ExpertSubset charset = %v (ok=%v), want sids[1]=1", sids2, ok)
	}
	if enc := composeCFFEncoding(data, 1, nil, nil); enc == nil || enc[32] != ' ' {
		t.Errorf("Expert Encoding code 32 (space) unresolved: %v", enc)
	}
	// Bad data tolerance: non-CFF and truncated input.
	if got := cffBuiltinEncoding([]byte("not a cff at all")); got != nil {
		t.Errorf("garbage input should return nil")
	}
	if got := cffBuiltinEncoding(data[:8]); got != nil {
		t.Errorf("truncated input should return nil")
	}
	// Wiring conditions: Type0 and declared BaseEncoding do not enable built-in tables.
	if f := FromDict("Type0", "", nil, nil, nil, data); f.Builtin != nil {
		t.Errorf("Type0 should not enable built-in table")
	}
	if f := FromDict("Type1", "WinAnsiEncoding", nil, nil, nil, data); f.Builtin != nil {
		t.Errorf("declared BaseEncoding should not enable built-in table")
	}
}

func TestDecodeWithBuiltinPriority(t *testing.T) {
	// Precedence chain: Differences > built-in encoding, with ToUnicode override last.
	charset := []byte{0, 0, 34, 0, 35}
	encoding := []byte{0, 2, 0x41, 0x42}
	diffs := map[byte]rune{0x42: 'X'}
	cmapData := []byte(`/CIDInit /ProcSet findresource begin
3 begin
1 begin
beginbfchar
<41> <005A>
endbfchar
end
end`)
	f := FromDict("Type1", "", diffs, nil, cmapData, buildCFF(charset, encoding, 2, nil))
	if got := f.Decode([]byte{0x41, 0x42}); got != "ZX" {
		t.Errorf("precedence chain decode = %q, want ZX (ToUnicode overrides /Differences)", got)
	}
}

func TestBase14Widths(t *testing.T) {
	// Alias and official name matching, rune bridge (including WinAnsi high
	// range), 500 fallback for uncovered codes, direct rune lookup for
	// Differences, subset prefix and space normalization.
	w := Base14Widths("Helvetica-Bold", "WinAnsiEncoding", nil)
	if w == nil {
		t.Fatal("Helvetica-Bold not matched")
	}
	for code, want := range map[byte]float64{
		32:  278,  // space
		68:  722,  // 'D'
		97:  556,  // 'a'
		146: 238,  // WinAnsi quoteright: owl's WinAnsi table normalizes curly quotes to U+0027 (quotesingle), differing from quoteright by 40/1000, well below the word-boundary threshold
		151: 1000, // WinAnsi emdash (0x97 -> U+2014, preserved)
		0:   500,  // uncovered code
	} {
		if got := w.GlyphWidth(int(code)); got != want {
			t.Errorf("Helvetica-Bold code %d = %v, want %v", code, got, want)
		}
	}
	if got := Base14Widths("ABCDEF+Times New Roman,Bold", "", nil); got == nil {
		t.Error("subset prefix + space normalization missed Times-Bold")
	} else if got.GlyphWidth(68) != 722 {
		t.Errorf("Times-Bold 'D' = %v, want 722", got.GlyphWidth(68))
	}
	if got := Base14Widths("CourierNew,Italic", "", nil); got == nil || got.GlyphWidth(65) != 600 {
		t.Errorf("CourierNew,Italic missed constant width 600: %v", got)
	}
	if got := Base14Widths("FooBar", "", nil); got != nil {
		t.Errorf("non-base14 name should return nil, got %v", got)
	}
	diffs := map[byte]rune{68: '\u2014'} // 'D' slot replaced with emdash
	if got := Base14Widths("Helvetica", "", diffs); got == nil || got.GlyphWidth(68) != 1000 {
		t.Errorf("Differences rune direct lookup failed: %v", got)
	}
	// Uniform table (Courier) is 600 everywhere, including uncovered codes.
	if got := Base14Widths("Courier", "", nil); got == nil || got.GlyphWidth(0) != 600 {
		t.Errorf("uncovered Courier code should have constant width 600")
	}
}

func TestBase14SymbolDingbats(t *testing.T) {
	// Encoding tables: Symbol 0x41 -> Alpha (U+0391), 0xB7 -> bullet (U+2022);
	// ZapfDingbats 0x21 -> a1 (U+2701), 0x6E -> a83 (U+25A0). Widths look up codes directly.
	enc := Base14BuiltinEncoding("Symbol", "")
	if enc == nil {
		t.Fatal("Symbol encoding table not matched")
	}
	if enc[0x41] != 0x0391 || enc[0xB7] != 0x2022 {
		t.Errorf("Symbol encoding wrong: enc[0x41]=%q enc[0xB7]=%q", string(enc[0x41]), string(enc[0xB7]))
	}
	d := Base14BuiltinEncoding("ZapfDingbats", "")
	if d == nil || d[0x21] != 0x2701 || d[0x6E] != 0x25A0 {
		t.Errorf("ZapfDingbats encoding wrong")
	}
	if Base14BuiltinEncoding("Symbol", "WinAnsiEncoding") != nil {
		t.Error("declared /Encoding should not fall back to built-in encoding")
	}
	if Base14BuiltinEncoding("Helvetica", "") != nil {
		t.Error("Latin base14 should have no symbol encoding table")
	}
	w := Base14Widths("ZapfDingbats", "", nil)
	if w == nil {
		t.Fatal("ZapfDingbats width table not matched")
	}
	if got := w.GlyphWidth(0x21); got != 793 { // a1 official AFM width
		t.Errorf("ZapfDingbats width(0x21) = %v, want 793", got)
	}
	if got := w.GlyphWidth(0x6E); got != 694 { // a83 official AFM width
		t.Errorf("ZapfDingbats width(0x6E) = %v, want 694", got)
	}
	if got := Base14Widths("Symbol", "", nil); got == nil || got.GlyphWidth(0x41) != 722 {
		t.Errorf("Symbol width(0x41) = %v, want 722", got)
	}
	// Decoding with explicit /Encoding /Symbol or /ZapfDingbats non-standard predefined names.
	fs := &Font{Kind: KindSimple, Encoding: "Symbol"}
	if got := fs.Decode([]byte{0x41, 0x61}); got != "Αα" {
		t.Errorf("/Encoding /Symbol decode = %q, want %q", got, "Αα")
	}
	fd := &Font{Kind: KindSimple, Encoding: "ZapfDingbats"}
	if got := fd.Decode([]byte{0x21, 0x6E}); got != "✁■" {
		t.Errorf("/Encoding /ZapfDingbats decode = %q, want %q", got, "✁■")
	}
}
