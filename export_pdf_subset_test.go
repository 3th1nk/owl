package owl

// PDF 字体子集化测试：用系统 TrueType 字体验证子集可被 sfnt 解析、
// 用到的 rune 经重建 cmap 映射到新 GID、字宽/字形边界与原字体一致、
// 复合字形的组件被递归保留并重映射，以及输出字节确定性。

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"

	xfont "golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

const pdfTestFontPath = "/System/Library/Fonts/Supplemental/Arial Unicode.ttf"

// loadPDFTestFont 读取并解析测试字体（不可用则跳过）。
func loadPDFTestFont(t *testing.T) ([]byte, *sfnt.Font) {
	t.Helper()
	if _, err := os.Stat(pdfTestFontPath); err != nil {
		t.Skipf("系统字体不可用: %v", err)
	}
	raw, err := os.ReadFile(pdfTestFontPath)
	if err != nil {
		t.Fatalf("读字体: %v", err)
	}
	f, err := sfnt.Parse(raw)
	if err != nil {
		t.Fatalf("解析字体: %v", err)
	}
	return raw, f
}

// testGlyphData 取某字形的原始 glyf 数据（测试辅助）。
func testGlyphData(t *testing.T, raw []byte, gid int) []byte {
	t.Helper()
	tables := parseSfntTables(raw)
	head, glyf, loca, maxp := tables["head"], tables["glyf"], tables["loca"], tables["maxp"]
	if head == nil || glyf == nil || loca == nil || maxp == nil {
		t.Fatalf("字体缺表")
	}
	n := int(binary.BigEndian.Uint16(maxp[4:6]))
	if gid < 0 || gid >= n {
		return nil
	}
	off := func(i int) int {
		if binary.BigEndian.Uint16(head[50:52]) != 0 {
			return int(binary.BigEndian.Uint32(loca[i*4:]))
		}
		return int(binary.BigEndian.Uint16(loca[i*2:])) * 2
	}
	return glyf[off(gid):off(gid+1)]
}

func TestSubsetTrueTypeFont(t *testing.T) {
	raw, orig := loadPDFTestFont(t)
	used := map[rune]int{}
	var buf sfnt.Buffer
	for _, r := range "中文段落测试ABCé" {
		g, err := orig.GlyphIndex(&buf, r)
		if err != nil || g == 0 {
			t.Fatalf("GlyphIndex(%q) = %d, %v", r, g, err)
		}
		used[r] = int(g)
	}
	sub, oldToNew, ok := subsetTrueTypeFont(raw, used)
	if !ok {
		t.Fatalf("子集化失败")
	}
	if len(sub) >= len(raw)/10 {
		t.Fatalf("子集体积 %d 未显著小于原字体 %d", len(sub), len(raw))
	}
	sub2, oldToNew2, ok2 := subsetTrueTypeFont(raw, used)
	if !ok2 || !bytes.Equal(sub, sub2) || len(oldToNew) != len(oldToNew2) {
		t.Fatalf("子集化输出不确定")
	}
	subf, err := sfnt.Parse(sub)
	if err != nil {
		t.Fatalf("子集字体不可解析: %v", err)
	}
	if subf.NumGlyphs() != len(oldToNew) {
		t.Errorf("numGlyphs = %d, 期望 %d", subf.NumGlyphs(), len(oldToNew))
	}
	if subf.UnitsPerEm() != orig.UnitsPerEm() {
		t.Errorf("unitsPerEm = %d, 期望 %d", subf.UnitsPerEm(), orig.UnitsPerEm())
	}
	ppem := fixed.Int26_6(orig.UnitsPerEm() * 64)
	for r, oldGID := range used {
		ng, ok := oldToNew[oldGID]
		if !ok {
			t.Fatalf("rune %q 旧 GID %d 未保留", r, oldGID)
		}
		got, err := subf.GlyphIndex(&buf, r)
		if err != nil || int(got) != ng {
			t.Errorf("子集 cmap %q = %d, 期望 %d (%v)", r, got, ng, err)
		}
		oa, err1 := orig.GlyphAdvance(&buf, sfnt.GlyphIndex(oldGID), ppem, xfont.HintingNone)
		na, err2 := subf.GlyphAdvance(&buf, sfnt.GlyphIndex(ng), ppem, xfont.HintingNone)
		if err1 != nil || err2 != nil || oa != na {
			t.Errorf("%q advance 原 %v (%v) vs 子集 %v (%v)", r, oa, err1, na, err2)
		}
		ob, _, err1 := orig.GlyphBounds(&buf, sfnt.GlyphIndex(oldGID), ppem, xfont.HintingNone)
		nb, _, err2 := subf.GlyphBounds(&buf, sfnt.GlyphIndex(ng), ppem, xfont.HintingNone)
		if err1 != nil || err2 != nil || ob != nb {
			t.Errorf("%q 字形边界 原 %v (%v) vs 子集 %v (%v)", r, ob, err1, nb, err2)
		}
	}
}

func TestSubsetTrueTypeComposite(t *testing.T) {
	raw, orig := loadPDFTestFont(t)
	var buf sfnt.Buffer
	found := rune(0)
	oldGID := 0
	candidates := "ǺǼǿḀḂḄḆḈḊḌḎḐḒḔḖḘḚḜḞḠḢḤḦḨḪḬḮḰḲḴḶḸḺḼḾṀṂṄṆṈṊṌṎṐṒṔṖṘṚṜṞṠṢṤṦṨṪṬṮṰṲṴṶṸṺṼṾẀẂẄẆẈẊẌẎẐẒẔ"
	for _, r := range candidates {
		g, err := orig.GlyphIndex(&buf, r)
		if err != nil || g == 0 {
			continue
		}
		if ttGlyphIsComposite(testGlyphData(t, raw, int(g))) {
			found, oldGID = r, int(g)
			break
		}
	}
	if found == 0 {
		t.Skip("测试字体中未找到候选复合字形")
	}
	comps := ttCompositeRefs(testGlyphData(t, raw, oldGID))
	if len(comps) == 0 {
		t.Fatalf("复合字形 %q 无组件", found)
	}
	sub, oldToNew, ok := subsetTrueTypeFont(raw, map[rune]int{found: oldGID})
	if !ok {
		t.Fatalf("子集化失败")
	}
	for _, c := range comps {
		if _, ok := oldToNew[c]; !ok {
			t.Errorf("复合字形组件 GID %d 未保留", c)
		}
	}
	if _, ok := oldToNew[oldGID]; !ok {
		t.Fatalf("复合字形自身 %d 未保留", oldGID)
	}
	subf, err := sfnt.Parse(sub)
	if err != nil {
		t.Fatalf("子集字体不可解析: %v", err)
	}
	ppem := fixed.Int26_6(orig.UnitsPerEm() * 64)
	ob, _, err1 := orig.GlyphBounds(&buf, sfnt.GlyphIndex(oldGID), ppem, xfont.HintingNone)
	ng := oldToNew[oldGID]
	nb, _, err2 := subf.GlyphBounds(&buf, sfnt.GlyphIndex(ng), ppem, xfont.HintingNone)
	if err1 != nil || err2 != nil || ob != nb {
		t.Errorf("复合字形边界 原 %v (%v) vs 子集 %v (%v)", ob, err1, nb, err2)
	}
}
