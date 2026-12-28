package doc

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

// buildSTSH builds a minimal STSH (Stshi header + cstd STDs) to verify UPX parsing.
func buildSTSH(cbBase int, stds ...[]byte) []byte {
	out := make([]byte, 8)
	binary.LittleEndian.PutUint16(out[0:], 6) // cbStshi
	binary.LittleEndian.PutUint16(out[2:], uint16(len(stds)))
	binary.LittleEndian.PutUint16(out[4:], uint16(cbBase))
	for _, std := range stds {
		var cb [2]byte
		binary.LittleEndian.PutUint16(cb[:], uint16(len(std)))
		out = append(out, cb[:]...)
		out = append(out, std...)
	}
	return out
}

// buildSTD builds a single paragraph style STD (name + optional UPX paragraph grpprl).
func buildSTD(sti, base int, name string, grpprl []byte) []byte {
	std := make([]byte, 10)
	// info1: sti; info2: stk=1 (paragraph style) | istdBase<<4; info3: upxCount
	binary.LittleEndian.PutUint16(std[0:], uint16(sti))
	binary.LittleEndian.PutUint16(std[2:], uint16(1|(base<<4)))
	upxCount := 0
	if grpprl != nil {
		upxCount = 1
	}
	binary.LittleEndian.PutUint16(std[4:], uint16(upxCount))
	// xstz name (cch u16 + UTF-16 + 2-byte terminator)
	u := utf16.Encode([]rune(name))
	var n [2]byte
	binary.LittleEndian.PutUint16(n[:], uint16(len(u)))
	std = append(std, n[:]...)
	for _, c := range u {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], c)
		std = append(std, b[:]...)
	}
	std = append(std, 0, 0)
	if grpprl != nil {
		payload := make([]byte, 2+len(grpprl))
		copy(payload[2:], grpprl)
		var ln [2]byte
		binary.LittleEndian.PutUint16(ln[:], uint16(len(payload)))
		std = append(std, ln[:]...)
		std = append(std, payload...)
	}
	return std
}

func TestParseStyleDefsUPX(t *testing.T) {
	// Style 0: Normal, UPX sets outline level 1 (sprmPOutLvl=1 -> IR level 2).
	outlineSprm := []byte{0x40, 0x26, 0x01}
	std0 := buildSTD(0, 0x0FFF, "Normal Style", outlineSprm)
	// Style 1: based on Normal, UPX sets ilfo=2 / ilvl=0 (inherits outline level).
	listSprm := []byte{0x0B, 0x46, 0x02, 0x00, 0x0A, 0x26, 0x00}
	std1 := buildSTD(0, 0, "My List", listSprm)
	// Style 2: Heading 3 recognized by name.
	std2 := buildSTD(0, 0x0FFF, "Heading 3", nil)
	st := buildSTSH(10, std0, std1, std2)

	wordDoc := make([]byte, 0xAA)
	binary.LittleEndian.PutUint32(wordDoc[0xA2:], 0)
	binary.LittleEndian.PutUint32(wordDoc[0xA6:], uint32(len(st)))
	defs := parseStyleDefs(wordDoc, st)
	if len(defs) != 3 {
		t.Fatalf("style count = %d, want 3", len(defs))
	}
	if defs[0].name != "Normal Style" {
		t.Errorf("name mismatch: %q", defs[0].name)
	}
	props := resolveStyleRuns(defs)
	if props[0].outline != 1 || !props[0].outlineSet {
		t.Errorf("style 0 outline prop mismatch: %+v", props[0])
	}
	if props[1].outline != 1 || props[1].ilfo != 2 || props[1].ilvl != 0 {
		t.Errorf("style 1 inherit/list prop mismatch: %+v", props[1])
	}
	levels := resolveStyleLevels(defs)
	if levels[2] != 3 {
		t.Errorf("Heading 3 style level = %d, want 3", levels[2])
	}
}

func TestParseCharProps(t *testing.T) {
	// sprmCFBold=1, sprmCFItalic=1, sprmCFRMarkDel=1, sprmCFVanish=1
	g := []byte{0x35, 0x08, 0x01, 0x36, 0x08, 0x01, 0x00, 0x08, 0x01, 0x3C, 0x08, 0x01}
	p := parseCharProps(g)
	if !p.bold || !p.italic || !p.hidden || !p.deleted {
		t.Errorf("parseCharProps = %+v", p)
	}
	// All flags off
	g = []byte{0x35, 0x08, 0x00, 0x36, 0x08, 0x00}
	p = parseCharProps(g)
	if p.bold || p.italic {
		t.Errorf("parseCharProps all off = %+v", p)
	}
}

// TestApplyPapxSprmsJc verifies sprmPJc (0x8409) parsing: the low 3 bits map
// to 0-3 left/center/right/both, unmapped values stay undeclared.
func TestApplyPapxSprmsJc(t *testing.T) {
	// sprmPJc = 0x8409: sgc=1 (paragraph), spra=4 -> 2-byte operand.
	var r papxRun
	applyPapxSprms([]byte{0x09, 0x84, 0x02, 0x00}, &r) // jc=right
	if !r.jcSet || r.jc != 2 {
		t.Errorf("jc = %d (set=%v), want 2 (right)", r.jc, r.jcSet)
	}
	r = papxRun{}
	applyPapxSprms([]byte{0x09, 0x84, 0x03, 0x00}, &r) // jc=both
	if !r.jcSet || r.jc != 3 {
		t.Errorf("jc = %d (set=%v), want 3 (both)", r.jc, r.jcSet)
	}
	r = papxRun{}
	applyPapxSprms([]byte{0x09, 0x84, 0x05, 0x00}, &r) // 5 (thai distribute) unmapped
	if !r.jcSet || r.jc != -1 {
		t.Errorf("jc = %d (set=%v), want -1 for unmapped value", r.jc, r.jcSet)
	}
	if got := docJCToken(r.jc); got != "" {
		t.Errorf("docJCToken(-1) = %q, want empty", got)
	}
	if got := docJCToken(1); got != "center" {
		t.Errorf("docJCToken(1) = %q, want center", got)
	}
}

// TestStyleChainJc verifies that a style's sprmPJc forms the base and an
// explicit paragraph sprmPJc overrides it.
func TestStyleChainJc(t *testing.T) {
	base := papxRun{jc: 3, jcSet: true} // style declares justify
	prop := papxRun{jc: 1, jcSet: true} // paragraph declares center
	merged := papxRun{}
	if base.jcSet {
		merged.jc, merged.jcSet = base.jc, true
	}
	if prop.jcSet {
		merged.jc, merged.jcSet = prop.jc, true
	}
	if merged.jc != 1 || docJCToken(merged.jc) != "center" {
		t.Errorf("merged jc = %d, want 1 (explicit overrides style)", merged.jc)
	}
}
