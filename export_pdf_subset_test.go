package owl

// PDF font subsetting tests: with a system TrueType font, verify the subset
// parses via sfnt, used runes map to new GIDs through the rebuilt cmap,
// advance/glyph bounds match the original font, composite glyph components
// are retained recursively and remapped, and output bytes are deterministic.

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

// loadPDFTestFont reads and parses the test font (skips if unavailable).
func loadPDFTestFont(t *testing.T) ([]byte, *sfnt.Font) {
	t.Helper()
	if _, err := os.Stat(pdfTestFontPath); err != nil {
		t.Skipf("system font unavailable: %v", err)
	}
	raw, err := os.ReadFile(pdfTestFontPath)
	if err != nil {
		t.Fatalf("read font: %v", err)
	}
	f, err := sfnt.Parse(raw)
	if err != nil {
		t.Fatalf("parse font: %v", err)
	}
	return raw, f
}

// testGlyphData returns the raw glyf data for a glyph (test helper).
func testGlyphData(t *testing.T, raw []byte, gid int) []byte {
	t.Helper()
	tables := parseSfntTables(raw)
	head, glyf, loca, maxp := tables["head"], tables["glyf"], tables["loca"], tables["maxp"]
	if head == nil || glyf == nil || loca == nil || maxp == nil {
		t.Fatalf("font missing required table")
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
		t.Fatalf("subsetting failed")
	}
	if len(sub) >= len(raw)/10 {
		t.Fatalf("subset size %d not significantly smaller than original font %d", len(sub), len(raw))
	}
	sub2, oldToNew2, ok2 := subsetTrueTypeFont(raw, used)
	if !ok2 || !bytes.Equal(sub, sub2) || len(oldToNew) != len(oldToNew2) {
		t.Fatalf("subset output not deterministic")
	}
	subf, err := sfnt.Parse(sub)
	if err != nil {
		t.Fatalf("subset font cannot be parsed: %v", err)
	}
	if subf.NumGlyphs() != len(oldToNew) {
		t.Errorf("numGlyphs = %d, want %d", subf.NumGlyphs(), len(oldToNew))
	}
	if subf.UnitsPerEm() != orig.UnitsPerEm() {
		t.Errorf("unitsPerEm = %d, want %d", subf.UnitsPerEm(), orig.UnitsPerEm())
	}
	ppem := fixed.Int26_6(orig.UnitsPerEm() * 64)
	for r, oldGID := range used {
		ng, ok := oldToNew[oldGID]
		if !ok {
			t.Fatalf("rune %q old GID %d not retained", r, oldGID)
		}
		got, err := subf.GlyphIndex(&buf, r)
		if err != nil || int(got) != ng {
			t.Errorf("subset cmap %q = %d, want %d (%v)", r, got, ng, err)
		}
		oa, err1 := orig.GlyphAdvance(&buf, sfnt.GlyphIndex(oldGID), ppem, xfont.HintingNone)
		na, err2 := subf.GlyphAdvance(&buf, sfnt.GlyphIndex(ng), ppem, xfont.HintingNone)
		if err1 != nil || err2 != nil || oa != na {
			t.Errorf("%q advance original %v (%v) vs subset %v (%v)", r, oa, err1, na, err2)
		}
		ob, _, err1 := orig.GlyphBounds(&buf, sfnt.GlyphIndex(oldGID), ppem, xfont.HintingNone)
		nb, _, err2 := subf.GlyphBounds(&buf, sfnt.GlyphIndex(ng), ppem, xfont.HintingNone)
		if err1 != nil || err2 != nil || ob != nb {
			t.Errorf("%q glyph bounds original %v (%v) vs subset %v (%v)", r, ob, err1, nb, err2)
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
		t.Skip("no candidate composite glyph found in test font")
	}
	comps := ttCompositeRefs(testGlyphData(t, raw, oldGID))
	if len(comps) == 0 {
		t.Fatalf("composite glyph %q has no components", found)
	}
	sub, oldToNew, ok := subsetTrueTypeFont(raw, map[rune]int{found: oldGID})
	if !ok {
		t.Fatalf("subsetting failed")
	}
	for _, c := range comps {
		if _, ok := oldToNew[c]; !ok {
			t.Errorf("composite glyph component GID %d not retained", c)
		}
	}
	if _, ok := oldToNew[oldGID]; !ok {
		t.Fatalf("composite glyph itself %d not retained", oldGID)
	}
	subf, err := sfnt.Parse(sub)
	if err != nil {
		t.Fatalf("subset font cannot be parsed: %v", err)
	}
	ppem := fixed.Int26_6(orig.UnitsPerEm() * 64)
	ob, _, err1 := orig.GlyphBounds(&buf, sfnt.GlyphIndex(oldGID), ppem, xfont.HintingNone)
	ng := oldToNew[oldGID]
	nb, _, err2 := subf.GlyphBounds(&buf, sfnt.GlyphIndex(ng), ppem, xfont.HintingNone)
	if err1 != nil || err2 != nil || ob != nb {
		t.Errorf("composite glyph bounds original %v (%v) vs subset %v (%v)", ob, err1, nb, err2)
	}
}
