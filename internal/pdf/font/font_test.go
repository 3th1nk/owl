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
	// 控制字符替换。
	if got := std.Decode([]byte{0x01}); got != "\uFFFD" {
		t.Errorf("控制字符 = %q", got)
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
	// 无 ToUnicode 占位。
	f2 := &Font{Kind: KindType0}
	if got := f2.Decode([]byte{0, 1, 0, 2}); got != "\uFFFD\uFFFD" {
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
	// Type0 无 ToUnicode：CID 码点恒等（对齐 poppler），控制码占位。
	f := &Font{Kind: KindType0}
	got := f.Decode([]byte{0x03, 0x3D, 0x00, 0x03})
	// 0x033D 是有效码点，0x0003 是控制码占位 FFFD。
	if got != "\u033D\uFFFD" {
		t.Errorf("CID 回退 = %q, 期望 U+033D + 占位", got)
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
