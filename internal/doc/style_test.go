package doc

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

// buildSTSH 构造最小 STSH（Stshi 头 + cstd 个 STD），用于验证 UPX 解析。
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

// buildSTD 构造单个段落样式 STD（名称 + 可选 UPX 段落 grpprl）。
func buildSTD(sti, base int, name string, grpprl []byte) []byte {
	std := make([]byte, 10)
	// info1: sti；info2: stk=1（段落样式）| istdBase<<4；info3: upxCount
	binary.LittleEndian.PutUint16(std[0:], uint16(sti))
	binary.LittleEndian.PutUint16(std[2:], uint16(1|(base<<4)))
	upxCount := 0
	if grpprl != nil {
		upxCount = 1
	}
	binary.LittleEndian.PutUint16(std[4:], uint16(upxCount))
	// xstz 名称（cch u16 + UTF-16 + 2 字节尾部）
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
	// 样式 0：Normal，UPX 设大纲级别 1（sprmPOutLvl=1 → IR 2 级）。
	outlineSprm := []byte{0x40, 0x26, 0x01}
	std0 := buildSTD(0, 0x0FFF, "Normal Style", outlineSprm)
	// 样式 1：基于 Normal，UPX 设 ilfo=2 / ilvl=0（继承大纲级别）。
	listSprm := []byte{0x0B, 0x46, 0x02, 0x00, 0x0A, 0x26, 0x00}
	std1 := buildSTD(0, 0, "My List", listSprm)
	// 样式 2：按名称识别 Heading 3。
	std2 := buildSTD(0, 0x0FFF, "Heading 3", nil)
	st := buildSTSH(10, std0, std1, std2)

	wordDoc := make([]byte, 0xAA)
	binary.LittleEndian.PutUint32(wordDoc[0xA2:], 0)
	binary.LittleEndian.PutUint32(wordDoc[0xA6:], uint32(len(st)))
	defs := parseStyleDefs(wordDoc, st)
	if len(defs) != 3 {
		t.Fatalf("样式数 = %d, 期望 3", len(defs))
	}
	if defs[0].name != "Normal Style" {
		t.Errorf("名称解析不符: %q", defs[0].name)
	}
	props := resolveStyleRuns(defs)
	if props[0].outline != 1 || !props[0].outlineSet {
		t.Errorf("样式 0 大纲属性不符: %+v", props[0])
	}
	if props[1].outline != 1 || props[1].ilfo != 2 || props[1].ilvl != 0 {
		t.Errorf("样式 1 继承/列表属性不符: %+v", props[1])
	}
	levels := resolveStyleLevels(defs)
	if levels[2] != 3 {
		t.Errorf("Heading 3 样式层级 = %d, 期望 3", levels[2])
	}
}

func TestParseCharProps(t *testing.T) {
	// sprmCFBold=1, sprmCFItalic=1, sprmCFRMarkDel=1, sprmCFVanish=1
	g := []byte{0x35, 0x08, 0x01, 0x36, 0x08, 0x01, 0x00, 0x08, 0x01, 0x3C, 0x08, 0x01}
	p := parseCharProps(g)
	if !p.bold || !p.italic || !p.hidden || !p.deleted {
		t.Errorf("parseCharProps = %+v", p)
	}
	// 关闭全部开关
	g = []byte{0x35, 0x08, 0x00, 0x36, 0x08, 0x00}
	p = parseCharProps(g)
	if p.bold || p.italic {
		t.Errorf("parseCharProps 关闭 = %+v", p)
	}
}
