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

// styleAtom 构造一个单段落、单字符 run 的 StyleTextPropAtom 载荷：
// bullet 与否由 bullet 指定，字符属性由 charMask/charFlags 直接控制。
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

// TestParseStyleText 验证 StyleTextPropAtom 的段落深度/bullet 与字符三态属性。
func TestParseStyleText(t *testing.T) {
	// 段 1：count=6 depth=0 bullet=true；段 2：count=4 depth=1 bullet=false。
	para1 := catBytes(
		u32Bytes(6), u16Bytes(0),
		u32Bytes(0x0001), u16Bytes(0x0001),
	)
	para2 := catBytes(
		u32Bytes(4), u16Bytes(1),
		u32Bytes(0x0001), u16Bytes(0x0000),
	)
	// 字符 run：bold+italic+underline+strike（mask 0x0107/flags 0x0107）。
	charRun := catBytes(
		u32Bytes(10), u32Bytes(0x0107), u16Bytes(0x0107),
	)
	body := catBytes(para1, para2, charRun)
	runs := parseStyleText(body, 9)
	if len(runs.paragraphs) != 2 {
		t.Fatalf("段落 run 数 = %d, 期望 2: %+v", len(runs.paragraphs), runs.paragraphs)
	}
	if runs.paragraphs[0].depth != 0 || runs.paragraphs[0].bullet == nil || !*runs.paragraphs[0].bullet {
		t.Errorf("段 1 属性不符: %+v", runs.paragraphs[0])
	}
	if runs.paragraphs[1].depth != 1 || runs.paragraphs[1].bullet == nil || *runs.paragraphs[1].bullet {
		t.Errorf("段 2 属性不符: %+v", runs.paragraphs[1])
	}
	if len(runs.characters) != 1 {
		t.Fatalf("字符 run 数 = %d, 期望 1", len(runs.characters))
	}
	cr := runs.characters[0]
	if cr.bold == nil || !*cr.bold || cr.italic == nil || !*cr.italic || cr.underline == nil || !*cr.underline || cr.strike == nil || !*cr.strike {
		t.Errorf("字符属性不符: %+v", cr)
	}
}

// TestParseStyleTextBaseline 验证基线偏移（上标/下标）解析。
func TestParseStyleTextBaseline(t *testing.T) {
	body := catBytes(
		u32Bytes(3), u16Bytes(0),
		u32Bytes(0x0000),
		u32Bytes(3), u32Bytes(0x00080000), u16Bytes(60000), // int16(-5536)
	)
	runs := parseStyleText(body, 2)
	if len(runs.characters) != 1 || runs.characters[0].baseline == nil || *runs.characters[0].baseline != -5536 {
		t.Fatalf("基线解析不符: %+v", runs.characters)
	}
}

// TestParseMasterStyle 验证 TextMasterStyleAtom 逐层默认值。
func TestParseMasterStyle(t *testing.T) {
	body := catBytes(
		u16Bytes(1),                        // 1 层
		u32Bytes(0x0001), u16Bytes(0x0001), // bullet=true
		u32Bytes(0x0003), u16Bytes(0x0003), // bold+italic
	)
	levels := parseMasterStyle(body, 0)
	if len(levels) != 1 {
		t.Fatalf("母版层数 = %d, 期望 1", len(levels))
	}
	lv := levels[0]
	if lv.bullet == nil || !*lv.bullet || lv.bold == nil || !*lv.bold || lv.italic == nil || !*lv.italic {
		t.Errorf("母版默认值不符: %+v", lv)
	}
}

// TestBuildParagraphBlocks 验证母版 bullet 回退、链接下划线与 run 合并。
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
		t.Fatalf("段落块数 = %d, 期望 1: %+v", len(blocks), blocks)
	}
	b := blocks[0]
	if !b.Bold || !b.List || !b.Underline {
		t.Errorf("段落属性不符: %+v", b)
	}
	if len(b.Links) != 1 || b.Links[0] != "https://example.com/x" {
		t.Errorf("链接不符: %+v", b.Links)
	}
}

// TestStyleText9Numbering 验证 StyleTextProp9 自动编号槽位解析与 PP9 标签提取。
func TestStyleText9Numbering(t *testing.T) {
	payload := catBytes(
		u32Bytes(0x03800000), u16Bytes(0), // skip 2
		u16Bytes(1),              // enabled = true
		u16Bytes(0), u16Bytes(3), // scheme, start=3
		u32Bytes(0), u32Bytes(0), // CF/SI 扩展为空
	)
	got := parseStyleText9Numbering(payload)
	st, ok := got[0]
	if !ok || st.enabled == nil || !*st.enabled || st.start == nil || *st.start != 3 {
		t.Fatalf("编号槽位解析不符: %+v", got)
	}
	atom := putRec(0, 0, 0x0FAC, payload)
	blob := putRec(0, 0, 0x138B, atom)
	marker := putRec(0, 0, recCString, utf16Payload("___PPT9"))
	tag := putRec(0xF, 0, recPP9BinaryTagExt, catBytes(marker, blob))
	styles := shapeNumberingStyles(tag)
	if st2, ok := styles[0]; !ok || st2.enabled == nil || !*st2.enabled {
		t.Fatalf("PP9 标签提取不符: %+v", styles)
	}
	// 编号覆盖段落属性：pp9rt=0 启用有序列表。
	sr := styleRuns{
		paragraphs: []paragraphRun{{count: 5, depth: 1, bullet: boolPtr(false)}},
		characters: []characterRun{{count: 5, pp9rt: 0}},
	}
	blocks := buildParagraphBlocks("Item", sr, nil, nil, styles)
	if len(blocks) != 1 || !blocks[0].List || !blocks[0].Ordered || blocks[0].Depth != 1 {
		t.Fatalf("有序列表覆盖不符: %+v", blocks)
	}
}

// buildPlaceholderSlide 构造只含一个占位符形状的 simplest slide 数据：
// 文本类型由 textType 给出，锚点顶边在 100 master units（页面顶部）。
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
		putRec(2, 1, 0xF00A, fsp), // FSP 形状类型 1（矩形）
		putRec(3, 0, 0xF00B, nil), // 空 FOPT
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

// TestSlideElementsPlaceholderTitle 验证占位符首文本的上方短文本标题启发式，
// 以及非占位符不触发。
func TestSlideElementsPlaceholderTitle(t *testing.T) {
	style := styleAtom(12, 0, false, 0x0003, 0x0003) // bold+italic
	text := "Doc Title"
	data := buildPlaceholderSlide(text, 4, true, style)
	elems := slideElements(data, nil, 5760, 4320, nil, nil, nil)
	if len(elems) != 1 || elems[0].Kind != ElementText {
		t.Fatalf("元素不符: %+v", elems)
	}
	b := elems[0].Block
	if !b.Title {
		t.Errorf("占位符首文本未被识别为标题: %+v", b)
	}
	if !b.Bold || !b.Italic {
		t.Errorf("StyleTextPropAtom 字符样式未落到段落: %+v", b)
	}

	// 非占位符形状不应按启发式提升为标题。
	data2 := buildPlaceholderSlide(text, 4, false, style)
	elems2 := slideElements(data2, nil, 5760, 4320, nil, nil, nil)
	if len(elems2) != 1 || elems2[0].Block.Title {
		t.Errorf("非占位符形状不应提升为标题: %+v", elems2)
	}

	// 权威标题文本类型（0）直接标记标题。
	data3 := buildPlaceholderSlide(text, 0, false, style)
	elems3 := slideElements(data3, nil, 5760, 4320, nil, nil, nil)
	if len(elems3) != 1 || !elems3[0].Block.Title {
		t.Errorf("textType=0 未标记标题: %+v", elems3)
	}
}
