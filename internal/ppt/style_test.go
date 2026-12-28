package ppt

import (
	"encoding/binary"
	"testing"
	"unicode/utf16"
)

func putRec(ver, inst int, typ uint16, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.LittleEndian.PutUint16(out, uint16(ver&0xF)|uint16(inst<<4))
	binary.LittleEndian.PutUint16(out[2:], typ)
	binary.LittleEndian.PutUint32(out[4:], uint32(len(payload)))
	copy(out[8:], payload)
	return out
}

func catBytes(parts ...[]byte) []byte {
	var out []byte
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func u16Bytes(v uint16) []byte {
	b := make([]byte, 2)
	binary.LittleEndian.PutUint16(b, v)
	return b
}

func u32Bytes(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

func utf16Payload(s string) []byte {
	units := utf16.Encode([]rune(s))
	out := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(out[i*2:], u)
	}
	return out
}

// styleAtom builds a StyleTextPropAtom payload with one paragraph and one character run:
// bullet is given by the bullet argument, and character flags are controlled directly by charMask/charFlags.
func styleAtom(count int, depth int, bullet bool, charMask, charFlags uint32) []byte {
	var out []byte
	out = append(out, u32Bytes(uint32(count))...)
	out = append(out, u16Bytes(uint16(depth))...)
	out = append(out, u32Bytes(0x0001)...)
	flags := uint16(0)
	if bullet {
		flags = 1
	}
	out = append(out, u16Bytes(flags)...)
	out = append(out, u32Bytes(uint32(count))...)
	out = append(out, u32Bytes(charMask)...)
	if charMask&0xFFFF != 0 {
		out = append(out, u16Bytes(uint16(charFlags))...)
	}
	return out
}

// TestParseStyleText verifies paragraph depth/bullet and tri-state character properties in StyleTextPropAtom.
func TestParseStyleText(t *testing.T) {
	// Paragraph 1: count=6 depth=0 bullet=true; paragraph 2: count=4 depth=1 bullet=false.
	para1 := catBytes(
		u32Bytes(6), u16Bytes(0),
		u32Bytes(0x0001), u16Bytes(0x0001),
	)
	para2 := catBytes(
		u32Bytes(4), u16Bytes(1),
		u32Bytes(0x0001), u16Bytes(0x0000),
	)
	// Character run: bold+italic+underline+strike (mask 0x0107/flags 0x0107).
	charRun := catBytes(
		u32Bytes(10), u32Bytes(0x0107), u16Bytes(0x0107),
	)
	body := catBytes(para1, para2, charRun)
	runs := parseStyleText(body, 9)
	if len(runs.paragraphs) != 2 {
		t.Fatalf("paragraph runs = %d, want 2: %+v", len(runs.paragraphs), runs.paragraphs)
	}
	if runs.paragraphs[0].depth != 0 || runs.paragraphs[0].bullet == nil || !*runs.paragraphs[0].bullet {
		t.Errorf("paragraph 1 properties mismatch: %+v", runs.paragraphs[0])
	}
	if runs.paragraphs[1].depth != 1 || runs.paragraphs[1].bullet == nil || *runs.paragraphs[1].bullet {
		t.Errorf("paragraph 2 properties mismatch: %+v", runs.paragraphs[1])
	}
	if len(runs.characters) != 1 {
		t.Fatalf("character runs = %d, want 1", len(runs.characters))
	}
	cr := runs.characters[0]
	if cr.bold == nil || !*cr.bold || cr.italic == nil || !*cr.italic || cr.underline == nil || !*cr.underline || cr.strike == nil || !*cr.strike {
		t.Errorf("character properties mismatch: %+v", cr)
	}
}

// TestParseStyleTextBaseline verifies baseline offset (superscript/subscript) parsing.
func TestParseStyleTextBaseline(t *testing.T) {
	body := catBytes(
		u32Bytes(3), u16Bytes(0),
		u32Bytes(0x0000),
		u32Bytes(3), u32Bytes(0x00080000), u16Bytes(60000), // int16(-5536)
	)
	runs := parseStyleText(body, 2)
	if len(runs.characters) != 1 || runs.characters[0].baseline == nil || *runs.characters[0].baseline != -5536 {
		t.Fatalf("baseline parsing mismatch: %+v", runs.characters)
	}
}

// TestParseMasterStyle verifies per-level defaults in TextMasterStyleAtom.
func TestParseMasterStyle(t *testing.T) {
	body := catBytes(
		u16Bytes(1),                        // 1 level
		u32Bytes(0x0001), u16Bytes(0x0001), // bullet=true
		u32Bytes(0x0003), u16Bytes(0x0003), // bold+italic
	)
	levels := parseMasterStyle(body, 0)
	if len(levels) != 1 {
		t.Fatalf("master levels = %d, want 1", len(levels))
	}
	lv := levels[0]
	if lv.bullet == nil || !*lv.bullet || lv.bold == nil || !*lv.bold || lv.italic == nil || !*lv.italic {
		t.Errorf("master defaults mismatch: %+v", lv)
	}
}

// TestBuildParagraphBlocks verifies master bullet fallback, link underline and run merging.
func TestBuildParagraphBlocks(t *testing.T) {
	masters := []masterLevel{{bullet: boolPtr(true)}}
	styles := styleRuns{
		paragraphs: []paragraphRun{{count: 5, depth: 0, bullet: nil}},
		characters: []characterRun{{count: 5, bold: boolPtr(true)}},
	}
	blocks := buildParagraphBlocks(
		"Hello",
		styles,
		masters,
		[]linkSpan{{start: 0, end: 5, target: "https://example.com/x"}},
		nil,
	)
	if len(blocks) != 1 {
		t.Fatalf("paragraph blocks = %d, want 1: %+v", len(blocks), blocks)
	}
	b := blocks[0]
	if !b.Bold || !b.List || !b.Underline {
		t.Errorf("paragraph properties mismatch: %+v", b)
	}
	if len(b.Links) != 1 || b.Links[0] != "https://example.com/x" {
		t.Errorf("links mismatch: %+v", b.Links)
	}
}

// TestStyleText9Numbering verifies StyleTextProp9 auto-numbering slot parsing and PP9 tag extraction.
func TestStyleText9Numbering(t *testing.T) {
	payload := catBytes(
		u32Bytes(0x03800000), u16Bytes(0), // skip 2
		u16Bytes(1),              // enabled = true
		u16Bytes(0), u16Bytes(3), // scheme, start=3
		u32Bytes(0), u32Bytes(0), // CF/SI extensions empty
	)
	got := parseStyleText9Numbering(payload)
	st, ok := got[0]
	if !ok || st.enabled == nil || !*st.enabled || st.start == nil || *st.start != 3 {
		t.Fatalf("numbering slot parsing mismatch: %+v", got)
	}
	atom := putRec(0, 0, 0x0FAC, payload)
	blob := putRec(0, 0, 0x138B, atom)
	marker := putRec(0, 0, recCString, utf16Payload("___PPT9"))
	tag := putRec(0xF, 0, recPP9BinaryTagExt, catBytes(marker, blob))
	styles := shapeNumberingStyles(tag)
	if st2, ok := styles[0]; !ok || st2.enabled == nil || !*st2.enabled {
		t.Fatalf("PP9 tag extraction mismatch: %+v", styles)
	}
	// Numbering overrides paragraph properties: pp9rt=0 enables an ordered list.
	sr := styleRuns{
		paragraphs: []paragraphRun{{count: 5, depth: 1, bullet: boolPtr(false)}},
		characters: []characterRun{{count: 5, pp9rt: 0}},
	}
	blocks := buildParagraphBlocks("Item", sr, nil, nil, styles)
	if len(blocks) != 1 || !blocks[0].List || !blocks[0].Ordered || blocks[0].Depth != 1 {
		t.Fatalf("ordered list override mismatch: %+v", blocks)
	}
}

// buildPlaceholderSlide builds a minimal slide containing one placeholder shape:
// text type is given by textType, and the anchor top edge is at 100 master units (top of the page).
func buildPlaceholderSlide(text string, textType uint32, placeholder bool, style []byte) []byte {
	textbox := catBytes(
		putRec(0, 0, recTextHeaderAtom, u32Bytes(textType)),
		putRec(0, 0, recTextCharsAtom, utf16Payload(text)),
		putRec(0, 0, recStyleTextPropAtom, style),
	)
	anchor := make([]byte, 8)
	binary.LittleEndian.PutUint16(anchor[0:], 100)  // top
	binary.LittleEndian.PutUint16(anchor[2:], 100)  // left
	binary.LittleEndian.PutUint16(anchor[4:], 2000) // right
	binary.LittleEndian.PutUint16(anchor[6:], 500)  // bottom
	fsp := u32Bytes(2)                              // shape id
	fsp = append(fsp, 0, 0, 0, 0)
	children := [][]byte{
		putRec(2, 1, 0xF00A, fsp), // FSP shape type 1 (rectangle)
		putRec(3, 0, 0xF00B, nil), // empty FOPT
		putRec(0, 0, 0xF010, anchor),
		putRec(0xF, 0, 0xF00D, textbox),
	}
	if placeholder {
		clientData := putRec(0, 0, recOEPlaceholderAtom, make([]byte, 8))
		children = append(children, putRec(0xF, 0, 0xF011, clientData))
	}
	var shapePayload []byte
	for _, c := range children {
		shapePayload = append(shapePayload, c...)
	}
	shape := putRec(0xF, 0, 0xF004, shapePayload)
	groupPayload := catBytes(
		putRec(1, 0, 0xF009, make([]byte, 16)),
		putRec(2, 0, 0xF00A, make([]byte, 8)),
	)
	group := putRec(0xF, 0, 0xF004, groupPayload)
	spgr := putRec(0xF, 0, 0xF003, catBytes(group, shape))
	dg := putRec(0xF, 0, 0xF002, spgr)
	ppdrawing := putRec(0xF, 0, 0x040C, dg)
	slideAtom := putRec(0, 0, 0x03EF, make([]byte, 16))
	return catBytes(slideAtom, ppdrawing)
}

// TestSlideElementsPlaceholderTitle verifies the heuristic that promotes a placeholder's first
// short upper text to a title, and that non-placeholders do not trigger it.
func TestSlideElementsPlaceholderTitle(t *testing.T) {
	style := styleAtom(12, 0, false, 0x0003, 0x0003) // bold+italic
	text := "Doc Title"
	data := buildPlaceholderSlide(text, 4, true, style)
	elems := slideElements(data, nil, 5760, 4320, nil, nil, nil)
	if len(elems) != 1 || elems[0].Kind != ElementText {
		t.Fatalf("elements mismatch: %+v", elems)
	}
	b := elems[0].Block
	if !b.Title {
		t.Errorf("placeholder first text not recognized as title: %+v", b)
	}
	if !b.Bold || !b.Italic {
		t.Errorf("StyleTextPropAtom character style not applied to paragraph: %+v", b)
	}

	// Non-placeholder shapes must not be promoted to titles by the heuristic.
	data2 := buildPlaceholderSlide(text, 4, false, style)
	elems2 := slideElements(data2, nil, 5760, 4320, nil, nil, nil)
	if len(elems2) != 1 || elems2[0].Block.Title {
		t.Errorf("non-placeholder shape should not be promoted to title: %+v", elems2)
	}

	// Authoritative title text type (0) marks a title directly.
	data3 := buildPlaceholderSlide(text, 0, false, style)
	elems3 := slideElements(data3, nil, 5760, 4320, nil, nil, nil)
	if len(elems3) != 1 || !elems3[0].Block.Title {
		t.Errorf("textType=0 not marked as title: %+v", elems3)
	}
}

// TestParseStyleTextAlign verifies alignment (mask 0x0800) parsing in its
// slot after bullet.color and before linespacing.
func TestParseStyleTextAlign(t *testing.T) {
	// One paragraph run: count=5, depth=0, no bullet flag; paraMask carries
	// only the alignment bit with value center(1).
	body := catBytes(
		u32Bytes(5), u16Bytes(0),
		u32Bytes(0x0800), u16Bytes(1),
	)
	runs := parseStyleText(body, 4)
	if len(runs.paragraphs) != 1 {
		t.Fatalf("paragraph runs = %d, want 1: %+v", len(runs.paragraphs), runs.paragraphs)
	}
	if runs.paragraphs[0].align != 1 {
		t.Errorf("align = %d, want 1 (center)", runs.paragraphs[0].align)
	}

	// Alignment in a full run: bullet flag + bullet.char + alignment +
	// linespacing must each be read at their own offsets (mask 0x0001|0x0080|0x0800|0x1000).
	body = catBytes(
		u32Bytes(5), u16Bytes(0),
		u32Bytes(0x0001|0x0080|0x0800|0x1000),
		u16Bytes(0x0001), // paragraph flags: bullet
		u16Bytes(65),     // bullet.char 'A'
		u16Bytes(2),      // alignment: right
		u16Bytes(1000),   // linespacing
	)
	runs = parseStyleText(body, 4)
	if len(runs.paragraphs) != 1 {
		t.Fatalf("full-run paragraph runs = %d, want 1", len(runs.paragraphs))
	}
	if runs.paragraphs[0].align != 2 {
		t.Errorf("align = %d, want 2 (right)", runs.paragraphs[0].align)
	}

	// Unmapped values (4+ distributed/thai) parse but stay unmapped.
	body = catBytes(
		u32Bytes(5), u16Bytes(0),
		u32Bytes(0x0800), u16Bytes(4),
	)
	runs = parseStyleText(body, 4)
	if len(runs.paragraphs) != 1 || runs.paragraphs[0].align != -1 {
		t.Errorf("distributed align should map to -1: %+v", runs.paragraphs)
	}
}
