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
