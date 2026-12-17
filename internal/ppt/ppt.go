// Package ppt 解析 PowerPoint 97-2003 二进制演示文稿（[MS-PPT]）的
// PowerPoint Document 流：经持久化目录定位幻灯片，按演示顺序递归提取
// 形状/文本记录（TextCharsAtom/TextBytesAtom）。
package ppt

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"

	"golang.org/x/text/encoding/htmlindex"
	"golang.org/x/text/transform"
)

// 记录类型。
const (
	recDocument          = 0x03E8
	recSlide             = 0x03EE
	recSlidePersistAtom  = 0x03F3
	recSlideListWithText = 0x0FF0
	recUserEditAtom      = 0x0FF5
	recPersistPtrInc     = 0x1772
	recPersistPtrFull    = 0x0018
	recTextHeaderAtom    = 0x0F9F
	recTextCharsAtom     = 0x0FA0
	recTextBytesAtom     = 0x0FA8
)

// Block 为幻灯片内一段文本。
type Block struct {
	Text  string
	Title bool
}

// Slide 为一页幻灯片。
type Slide struct {
	Blocks []Block
}

type record struct {
	off    int
	ver    int
	inst   int
	typ    uint16
	length int
	data   []byte
}

// Parse 解析 PowerPoint Document 流，返回按演示顺序排列的幻灯片。
func Parse(stream []byte) ([]Slide, error) {
	if len(stream) < 8 {
		return nil, errors.New("ppt: 流过短")
	}
	var slides []Slide
	top, ok := parseTopLevel(stream)
	if !ok {
		return nil, errors.New("ppt: 无法解析顶层记录")
	}
	// 取最新的 UserEditAtom 并沿编辑链汇集持久化目录。
	var lastEdit *record
	for i := range top {
		if top[i].typ == recUserEditAtom {
			lastEdit = &top[i]
		}
	}
	persist := map[uint32]int{}
	docRef := uint32(1)
	if lastEdit != nil {
		persist, docRef = collectPersist(stream, lastEdit.off)
	}
	// 定位 Document 容器与其中的 SlideListWithText（instance 0 = 幻灯片顺序）。
	var docRec *record
	if off, ok := persist[docRef]; ok && off >= 0 && off+8 <= len(stream) {
		if r, ok := readRecordAt(stream, off); ok && r.typ == recDocument {
			docRec = &r
		}
	}
	if docRec == nil {
		for i := range top {
			if top[i].typ == recDocument {
				docRec = &top[i]
				break
			}
		}
	}
	type slideOrder struct {
		ref    uint32
		blocks []Block // SlideListWithText 内的文本（部分文件仅此处存文本）
	}
	var order []slideOrder
	if docRec != nil {
		var find func(off, end, depth int)
		find = func(off, end, depth int) {
			for off+8 <= end {
				r, ok := readRecordAt(stream, off)
				if !ok || off+8+r.length > end {
					return
				}
				if r.typ == recSlideListWithText && r.inst == 0 {
					// 收集直接子记录：SlidePersistAtom 的 refID 与
					// TextHeaderAtom/TextCharsAtom/TextBytesAtom 文本。
					coff := r.off + 8
					cend := coff + r.length
					cur := -1
					textType := uint32(1)
					for coff+8 <= cend {
						c, ok := readRecordAt(stream, coff)
						if !ok || coff+8+c.length > cend {
							break
						}
						switch c.typ {
						case recSlidePersistAtom:
							if c.length >= 4 {
								ref := binary.LittleEndian.Uint32(c.data)
								order = append(order, slideOrder{ref: ref})
								cur = len(order) - 1
								textType = 1
							}
						case recTextHeaderAtom:
							if len(c.data) >= 4 {
								textType = binary.LittleEndian.Uint32(c.data)
							}
						case recTextCharsAtom:
							if cur >= 0 {
								order[cur].blocks = append(order[cur].blocks, splitTextBlocks(decodeUTF16LE(c.data), textType == 0)...)
							}
						case recTextBytesAtom:
							if cur >= 0 {
								order[cur].blocks = append(order[cur].blocks, splitTextBlocks(decodeBytes(c.data), textType == 0)...)
							}
						}
						coff += 8 + c.length
					}
					return
				}
				if r.ver == 0xF && depth < 4 {
					find(r.off+8, r.off+8+r.length, depth+1)
				}
				off += 8 + r.length
			}
		}
		find(docRec.off+8, docRec.off+8+docRec.length, 0)
	}
	// 按持久化目录顺序解析幻灯片；失败则退回顶层 Slide 容器的流序。
	seen := map[int]bool{}
	if len(order) > 0 {
		for _, entry := range order {
			off, ok := persist[entry.ref]
			if !ok || seen[off] {
				continue
			}
			r, ok := readRecordAt(stream, off)
			if !ok || r.typ != recSlide {
				continue
			}
			seen[off] = true
			sl := parseSlide(stream, r)
			if len(sl.Blocks) == 0 && len(entry.blocks) > 0 {
				sl.Blocks = entry.blocks // 文本只在 SlideListWithText 中
			}
			slides = append(slides, sl)
		}
	}
	if len(slides) == 0 {
		for i := range top {
			if top[i].typ == recSlide {
				slides = append(slides, parseSlide(stream, top[i]))
			}
		}
	}
	if len(slides) == 0 {
		return nil, fmt.Errorf("ppt: 未找到幻灯片")
	}
	return slides, nil
}

// parseTopLevel 顺序解析顶层记录（不递归）。
func parseTopLevel(stream []byte) ([]record, bool) {
	var out []record
	off := 0
	for off+8 <= len(stream) {
		r, ok := readRecordAt(stream, off)
		if !ok {
			break
		}
		if off+8+r.length > len(stream) {
			break
		}
		out = append(out, r)
		off += 8 + r.length
	}
	return out, len(out) > 0
}

func readRecordAt(b []byte, off int) (record, bool) {
	if off < 0 || off+8 > len(b) {
		return record{}, false
	}
	vi := binary.LittleEndian.Uint16(b[off:])
	typ := binary.LittleEndian.Uint16(b[off+2:])
	ln := binary.LittleEndian.Uint32(b[off+4:])
	if int64(ln) > int64(len(b)-off-8) || int(ln) < 0 {
		return record{}, false
	}
	return record{
		off:    off,
		ver:    int(vi & 0xF),
		inst:   int(vi >> 4),
		typ:    typ,
		length: int(ln),
		data:   b[off+8 : off+8+int(ln)],
	}, true
}

// collectPersist 沿 UserEditAtom 链解析持久化目录（persistId → 流偏移）。
func collectPersist(stream []byte, editOff int) (map[uint32]int, uint32) {
	persist := map[uint32]int{}
	docRef := uint32(1)
	seen := map[int]bool{}
	cur := editOff
	for cur > 0 && cur+8 <= len(stream) && !seen[cur] {
		seen[cur] = true
		r, ok := readRecordAt(stream, cur)
		if !ok || r.typ != recUserEditAtom || len(r.data) < 28 {
			break
		}
		lastEdit := int(binary.LittleEndian.Uint32(r.data[8:]))
		persistOff := int(binary.LittleEndian.Uint32(r.data[12:]))
		docRef = binary.LittleEndian.Uint32(r.data[16:])
		if persistOff > 0 {
			parsePersistBlock(stream, persistOff, persist, seen)
		}
		if lastEdit <= 0 {
			break
		}
		cur = lastEdit
	}
	return persist, docRef
}

// parsePersistBlock 解析一个 PersistPtr 记录，并链式沿其后续块？增量块
// 自身为一条记录；信息字低 20 位为起始 persistId、高 12 位为偏移数。
func parsePersistBlock(stream []byte, off int, persist map[uint32]int, seen map[int]bool) {
	if off <= 0 || seen[off] || off+8 > len(stream) {
		return
	}
	seen[off] = true
	r, ok := readRecordAt(stream, off)
	if !ok || (r.typ != recPersistPtrInc && r.typ != recPersistPtrFull) {
		return
	}
	pos := 0
	for pos+4 <= len(r.data) {
		info := binary.LittleEndian.Uint32(r.data[pos:])
		pos += 4
		start := info & 0x000FFFFF
		count := int(info >> 20)
		for i := 0; i < count && pos+4 <= len(r.data); i++ {
			val := binary.LittleEndian.Uint32(r.data[pos:])
			pos += 4
			id := start + uint32(i)
			if _, exists := persist[id]; !exists {
				persist[id] = int(val)
			}
		}
	}
}

// parseSlide 递归提取一页幻灯片内全部文本原子。
func parseSlide(stream []byte, slide record) Slide {
	var out Slide
	textType := uint32(1) // 缺省按正文
	var walk func(off, end, depth int)
	walk = func(off, end, depth int) {
		if depth > 24 {
			return
		}
		for off+8 <= end {
			r, ok := readRecordAt(stream, off)
			if !ok || off+8+r.length > end {
				return
			}
			if r.ver == 0xF {
				walk(r.off+8, r.off+8+r.length, depth+1)
				off += 8 + r.length
				continue
			}
			switch r.typ {
			case recTextHeaderAtom:
				if len(r.data) >= 4 {
					textType = binary.LittleEndian.Uint32(r.data)
				}
			case recTextCharsAtom:
				text := decodeUTF16LE(r.data)
				out.Blocks = append(out.Blocks, splitTextBlocks(text, textType == 0)...)
			case recTextBytesAtom:
				text := decodeBytes(r.data)
				out.Blocks = append(out.Blocks, splitTextBlocks(text, textType == 0)...)
			}
			off += 8 + r.length
		}
	}
	walk(slide.off+8, slide.off+8+slide.length, 0)
	return out
}

// splitTextBlocks 把文本原子按段落结束符切分为块（\r 段落，\x0b 软换行）。
func splitTextBlocks(text string, title bool) []Block {
	text = strings.ReplaceAll(text, "\x0b", "\n")
	parts := strings.Split(text, "\r")
	var out []Block
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, Block{Text: p, Title: title})
	}
	// 若首个块是 Title，只有首块保留标题语义。
	if title && len(out) > 1 {
		for i := 1; i < len(out); i++ {
			out[i].Title = false
		}
	}
	return out
}

func decodeUTF16LE(b []byte) string {
	if len(b)%2 != 0 {
		b = b[:len(b)-1]
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u))
}

// decodeBytes 解码 TextBytesAtom（8 位字符；优先按 UTF-8，否则 Windows-1252）。
func decodeBytes(b []byte) string {
	// 简单判断合法 UTF-8。
	valid := true
	for i := 0; i < len(b); {
		c := b[i]
		if c < 0x80 {
			i++
			continue
		}
		if c >= 0xC2 && c <= 0xF4 {
			n := 2
			if c >= 0xE0 {
				n = 3
			}
			if c >= 0xF0 {
				n = 4
			}
			if i+n <= len(b) {
				i += n
				continue
			}
		}
		valid = false
		break
	}
	if valid {
		return string(b)
	}
	enc, err := htmlindex.Get("windows-1252")
	if err != nil {
		return string(b)
	}
	out, _, err := transform.Bytes(enc.NewDecoder(), b)
	if err != nil {
		return string(b)
	}
	return string(out)
}
