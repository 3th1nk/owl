package font

import "testing"

func TestSimpleEncodings(t *testing.T) {
	// WinAnsi：欧元符号 0x80 与 ASCII。
	f := &Font{Kind: KindSimple, Encoding: "WinAnsiEncoding"}
	if got := f.Decode([]byte{0x80}); got != "€" {
		t.Errorf("WinAnsi 0x80 = %q, 期望 €", got)
	}
	if got := f.Decode([]byte("Hi!")); got != "Hi!" {
		t.Errorf("ASCII = %q", got)
	}
	// Standard：0xA0 为空格（Latin-1 的 NBSP 在标准编码中是空格）。
	std := &Font{Kind: KindSimple, Encoding: "StandardEncoding"}
	if got := std.Decode([]byte{0x41, 0xA0, 0x42}); got != "A B" {
		t.Errorf("Standard 0xA0 = %q, 期望 A B", got)
	}
	// 控制字符（无 ToUnicode）：对齐 poppler 不产出。
	if got := std.Decode([]byte{0x01}); got != "" {
		t.Errorf("控制字符 = %q, 期望空串", got)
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
		t.Fatalf("bfchar 条目数 = %d", len(cmap.single))
	}
	if cmap.single[0x41] != "中" || cmap.single[0x42] != "文" {
		t.Errorf("bfchar 映射不符: %q %q", cmap.single[0x41], cmap.single[0x42])
	}
}

func TestToUnicodeBFRange(t *testing.T) {
	// 区间 <10>-<13> → U+3041 递增；列表形式逐项。
	cmap := ParseCMap(`beginbfrange
<0010> <0013> <3041>
<0020> <0021> [<4E00> <4E8C>]
endbfrange`)
	got := cmap.MapDouble([]byte{0x00, 0x10, 0x00, 0x12, 0x00, 0x20, 0x00, 0x21})
	if got != "ぁぃ一二" {
		t.Errorf("区间映射 = %q, 期望 ぁぃ一二", got)
	}
}

func TestType0Decode(t *testing.T) {
	cmap := ParseCMap(`beginbfchar
<4E2D> <4E2D>
<6587> <6587>
endbfchar`)
	f := &Font{Kind: KindType0, ToUnicode: cmap}
	if got := f.Decode([]byte{0x4E, 0x2D, 0x65, 0x87}); got != "中文" {
		t.Errorf("Type0 解码 = %q, 期望 中文", got)
	}
	// 无 ToUnicode：CID 恒等直通（含低码点，对齐 poppler——
	// ThuluthFeatures 的控制字节原样输出）。
	f2 := &Font{Kind: KindType0}
	if got := f2.Decode([]byte{0, 1, 0, 2}); got != "\u0001\u0002" {
		t.Errorf("无 CMap = %q", got)
	}
}

func TestDifferencesEncoding(t *testing.T) {
	// /Differences：字节 65 映射到 α（uni03B1 形式）与 β（内置名 beta 不存在时占位）。
	diffs := map[byte]rune{
		65: GlyphNameRune("uni03B1"),
		66: GlyphNameRune("beta"),
	}
	f := &Font{Kind: KindSimple, Encoding: "WinAnsiEncoding", Differences: diffs}
	if got := f.Decode([]byte{65, 66}); got != "α\uFFFD" {
		t.Errorf("Differences 解码 = %q, 期望 α+占位（beta 不在内置表）", got)
	}
	// 内置名：b 是 ASCII 字母映射。
	diffs2 := map[byte]rune{80: GlyphNameRune("P"), 81: GlyphNameRune("Q")}
	f2 := &Font{Kind: KindSimple, Encoding: "WinAnsiEncoding", Differences: diffs2}
	if got := f2.Decode([]byte{80, 81}); got != "PQ" {
		t.Errorf("内置名差异 = %q, 期望 PQ", got)
	}
}

func TestOverrideSingleWithRange(t *testing.T) {
	// Symbol 场景：单字节 bfrange（<01>-<06> → 希腊字母）参与覆盖。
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
		t.Errorf("bfrange 覆盖 = %q, 期望 Σεχονδ", got)
	}
}

func TestCIDFallbackIdentity(t *testing.T) {
	// Type0 无 ToUnicode：CID 码点恒等直通（对齐 poppler，控制字
	// 节也原样输出）。
	f := &Font{Kind: KindType0}
	got := f.Decode([]byte{0x03, 0x3D, 0x00, 0x03})
	if got != "\u033D\u0003" {
		t.Errorf("CID 回退 = %q, 期望 U+033D + U+0003", got)
	}
}

func TestWidthsSimple(t *testing.T) {
	// /Widths 从 FirstChar=65 起三个宽度；MissingWidth=300。
	w := ParseSimpleWidths(65, []float64{500, 600, 700}, 300)
	if got := w.GlyphWidth(65); got != 500 {
		t.Errorf("A 宽 = %v", got)
	}
	if got := w.GlyphWidth(67); got != 700 {
		t.Errorf("C 宽 = %v", got)
	}
	if got := w.GlyphWidth(90); got != 300 {
		t.Errorf("范围外应走 MissingWidth = %v", got)
	}
	// nil 兜底估值。
	if got := (*Widths)(nil).GlyphWidth(65); got != 500 {
		t.Errorf("nil 兜底 = %v", got)
	}
}

func TestWidthsCIDFormats(t *testing.T) {
	// 两种 /W 格式：列表 [c [w…]] 与区间 [c1 c2 w]。
	w := ParseCIDWidths(1000, []WidthEntry{
		ListWidthEntry(10, []float64{500, 600}),
		RangeWidthEntry(20, 30, 750),
	})
	if got := w.GlyphWidth(10); got != 500 || w.GlyphWidth(11) != 600 {
		t.Errorf("列表格式不符: %v %v", w.GlyphWidth(10), w.GlyphWidth(11))
	}
	if got := w.GlyphWidth(25); got != 750 {
		t.Errorf("区间格式不符: %v", got)
	}
	if got := w.GlyphWidth(99); got != 1000 {
		t.Errorf("缺省 /DW = %v", got)
	}
}

// cffIndex 组装一个 CFF INDEX 结构（offSize=1，条目须 ≤255 字节）。
func cffIndex(entries [][]byte) []byte {
	if len(entries) == 0 {
		return []byte{0, 0}
	}
	out := []byte{byte(len(entries) >> 8), byte(len(entries)), 1}
	pos := 1
	out = append(out, 1) // 首偏移恒为 1（INDEX 有 count+1 个偏移）
	for _, e := range entries {
		pos += len(e)
		out = append(out, byte(pos))
	}
	for _, e := range entries {
		out = append(out, e...)
	}
	return out
}

// buildCFF 组装最小 CFF 字体数据：头部 + Name/Top DICT/String/GSubr/
// CharStrings 五段 + 可选 charset 与 Encoding 数据。Top DICT 偏移用
// 32 位操作数（29 + 4 字节）写入；charsetData/encodingData 为 nil 时
// 对应偏移写 0（预定义）。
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

	// 布局偏移：header(4) + name + topDICT(23) + stringIndex + gsubr(2)。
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
	out = append(out, 0, 0) // GSubr INDEX：空
	out = append(out, charstrings...)
	out = append(out, charsetData...)
	out = append(out, encodingData...)
	return out
}

func TestCFFBuiltinEncodingFormat0(t *testing.T) {
	// charset format 0（无 count 字节，SID 数 = nGlyphs-1）：
	// GID1..3 → SID 391（String INDEX）/34（'A'）/1（空格）；
	// Encoding format 0：码位表项按 GID 顺序。
	charset := []byte{0, 0x01, 0x87, 0, 34, 0, 1}
	encoding := []byte{0, 3, 0xf1, 0x41, 0x20}
	f := FromDict("Type1", "", nil, nil, nil, buildCFF(charset, encoding, 3, []string{"uni0123"}))
	if f.Builtin == nil {
		t.Fatal("内建编码表未生成")
	}
	if got := f.Decode([]byte{0xf1, 0x41, 0x20}); got != "\u0123A " {
		t.Errorf("CFF 内建编码解码 = %q, 期望 %q", got, "\u0123A ")
	}
}

func TestCFFEncodingFormat1Supplement(t *testing.T) {
	// charset format 1：(34,3) → GID1..4 = 'A'.. 'D'；
	// Encoding format 1（0x80 位带 supplemental）：range 65-68 → GID1..4，
	// supplemental 直接给 SID：0xF1→34（'A'）、0xF2→35（'B'）。
	charset := []byte{1, 1, 0, 34, 3}
	encoding := []byte{0x81, 1, 65, 3, 2, 0xf1, 0, 34, 0xf2, 0, 35}
	f := FromDict("Type1", "", nil, nil, nil, buildCFF(charset, encoding, 4, nil))
	if got := f.Decode([]byte{65, 66, 67, 68, 0xf1, 0xf2}); got != "ABCDAB" {
		t.Errorf("format 1 + supplemental 解码 = %q, 期望 ABCDAB", got)
	}
}

func TestCFFCharsetFormat2(t *testing.T) {
	// charset format 2：(1, 0x0001)(34, 0) → GID1..3 = 空格/!/A。
	charset := []byte{2, 2, 0, 1, 0, 1, 0, 34, 0, 0}
	encoding := []byte{0, 3, 0xf1, 0xf2, 0xf3}
	f := FromDict("Type1", "", nil, nil, nil, buildCFF(charset, encoding, 4, nil))
	if got := f.Decode([]byte{0xf1, 0xf2, 0xf3}); got != " !A" {
		t.Errorf("charset format 2 解码 = %q, 期望 \" !A\"", got)
	}
}

func TestCFFFallbacks(t *testing.T) {
	// 预定义编码回退：Encoding 偏移 0（Standard，与内置表一致）。
	if got := cffBuiltinEncoding(buildCFF(nil, nil, 1, nil)); got != nil {
		t.Errorf("Encoding 偏移 0 应回退 nil")
	}
	// Expert Encoding 与预定义 Expert charset 未实现，放弃。
	data := buildCFF([]byte{0, 1, 0, 34}, []byte{0, 1, 0x41}, 1, nil)
	if composeCFFEncoding(data, 1, []int{0, 34}, nil) != nil {
		t.Errorf("Expert Encoding 应返回 nil")
	}
	if _, ok := parseCFFCharset(data, 1, 4); ok {
		t.Errorf("预定义 Expert charset 应失败")
	}
	if _, ok := parseCFFCharset(data, 2, 4); ok {
		t.Errorf("预定义 ExpertSubset charset 应失败")
	}
	// 坏数据容错：非 CFF 与截断输入。
	if got := cffBuiltinEncoding([]byte("not a cff at all")); got != nil {
		t.Errorf("垃圾输入应返回 nil")
	}
	if got := cffBuiltinEncoding(data[:8]); got != nil {
		t.Errorf("截断输入应返回 nil")
	}
	// 接线条件：Type0 与已声明 BaseEncoding 不启用内建表。
	if f := FromDict("Type0", "", nil, nil, nil, data); f.Builtin != nil {
		t.Errorf("Type0 不应启用内建表")
	}
	if f := FromDict("Type1", "WinAnsiEncoding", nil, nil, nil, data); f.Builtin != nil {
		t.Errorf("已声明 BaseEncoding 不应启用内建表")
	}
}

func TestDecodeWithBuiltinPriority(t *testing.T) {
	// 优先级链：Differences > 内建编码，ToUnicode 覆盖仍最末。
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
		t.Errorf("优先级链解码 = %q, 期望 ZX（ToUnicode 覆盖 /Differences）", got)
	}
}

func TestBase14Widths(t *testing.T) {
	// 别名与官方名匹配、rune 桥（含 WinAnsi 高位段）、未覆盖码位
	// 500 兜底、Differences 按 rune 直查、子集前缀与空格归一。
	w := Base14Widths("Helvetica-Bold", "WinAnsiEncoding", nil)
	if w == nil {
		t.Fatal("Helvetica-Bold 未匹配")
	}
	for code, want := range map[byte]float64{
		32:  278,  // space
		68:  722,  // 'D'
		97:  556,  // 'a'
		146: 238,  // WinAnsi quoteright：owl WinAnsi 表把弯引号归一为 U+0027（quotesingle），与 quoteright 差 40/1000，远低于词界阈值
		151: 1000, // WinAnsi emdash（0x97 → U+2014 保真）
		0:   500,  // 未覆盖码位
	} {
		if got := w.GlyphWidth(int(code)); got != want {
			t.Errorf("Helvetica-Bold code %d = %v, 期望 %v", code, got, want)
		}
	}
	if got := Base14Widths("ABCDEF+Times New Roman,Bold", "", nil); got == nil {
		t.Error("子集前缀 + 空格归一未命中 Times-Bold")
	} else if got.GlyphWidth(68) != 722 {
		t.Errorf("Times-Bold 'D' = %v, 期望 722", got.GlyphWidth(68))
	}
	if got := Base14Widths("CourierNew,Italic", "", nil); got == nil || got.GlyphWidth(65) != 600 {
		t.Errorf("CourierNew,Italic 未命中恒宽 600: %v", got)
	}
	if got := Base14Widths("FooBar", "", nil); got != nil {
		t.Errorf("非 base14 名应返回 nil, got %v", got)
	}
	diffs := map[byte]rune{68: '\u2014'} // 'D' 槽位换成 emdash
	if got := Base14Widths("Helvetica", "", diffs); got == nil || got.GlyphWidth(68) != 1000 {
		t.Errorf("Differences rune 直查失败: %v", got)
	}
	// uniform 表（Courier）全 600，含未覆盖码位。
	if got := Base14Widths("Courier", "", nil); got == nil || got.GlyphWidth(0) != 600 {
		t.Errorf("Courier 未覆盖码位应恒宽 600")
	}
}

func TestBase14SymbolDingbats(t *testing.T) {
	// 编码表：Symbol 码位 0x41→Alpha(U+0391)、0xB7→bullet(U+2022)；
	// ZapfDingbats 0x21→a1(U+2701)、0x6E→a83(U+25A0)。宽度码位直查。
	enc := Base14BuiltinEncoding("Symbol", "")
	if enc == nil {
		t.Fatal("Symbol 未命中编码表")
	}
	if enc[0x41] != 0x0391 || enc[0xB7] != 0x2022 {
		t.Errorf("Symbol 编码错: enc[0x41]=%q enc[0xB7]=%q", string(enc[0x41]), string(enc[0xB7]))
	}
	d := Base14BuiltinEncoding("ZapfDingbats", "")
	if d == nil || d[0x21] != 0x2701 || d[0x6E] != 0x25A0 {
		t.Errorf("ZapfDingbats 编码错")
	}
	if Base14BuiltinEncoding("Symbol", "WinAnsiEncoding") != nil {
		t.Error("有 /Encoding 声明时不应兜底内建编码")
	}
	if Base14BuiltinEncoding("Helvetica", "") != nil {
		t.Error("拉丁 base14 不应有符号编码表")
	}
	w := Base14Widths("ZapfDingbats", "", nil)
	if w == nil {
		t.Fatal("ZapfDingbats 宽度表未命中")
	}
	if got := w.GlyphWidth(0x21); got != 793 { // a1 官方 AFM 宽度
		t.Errorf("ZapfDingbats width(0x21) = %v, 期望 793", got)
	}
	if got := w.GlyphWidth(0x6E); got != 694 { // a83 官方 AFM 宽度
		t.Errorf("ZapfDingbats width(0x6E) = %v, 期望 694", got)
	}
	if got := Base14Widths("Symbol", "", nil); got == nil || got.GlyphWidth(0x41) != 722 {
		t.Errorf("Symbol width(0x41) = %v, 期望 722", got)
	}
	// 显式 /Encoding /Symbol 或 /ZapfDingbats 非规范预定义名解码。
	fs := &Font{Kind: KindSimple, Encoding: "Symbol"}
	if got := fs.Decode([]byte{0x41, 0x61}); got != "Αα" {
		t.Errorf("/Encoding /Symbol 解码 = %q, 期望 %q", got, "Αα")
	}
	fd := &Font{Kind: KindSimple, Encoding: "ZapfDingbats"}
	if got := fd.Decode([]byte{0x21, 0x6E}); got != "✁■" {
		t.Errorf("/Encoding /ZapfDingbats 解码 = %q, 期望 %q", got, "✁■")
	}
}
