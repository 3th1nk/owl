// Package ppt parses the PowerPoint Document stream of PowerPoint 97-2003 binary presentations
// ([MS-PPT]): it locates slides via the persist directory and recursively extracts shape/text
// records (TextCharsAtom/TextBytesAtom) in presentation order.
package ppt

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/3th1nk/owl/internal/xls"
)

// Record types.
const (
	recDocument          = 0x03E8
	recSlide             = 0x03EE
	recNotes             = 0x03F0
	recNotesAtom         = 0x03F1
	recSlidePersistAtom  = 0x03F3
	recSlideListWithText = 0x0FF0
	recUserEditAtom      = 0x0FF5
	recPersistPtrInc     = 0x1772
	recPersistPtrFull    = 0x0018
	recTextHeaderAtom    = 0x0F9F
	recTextCharsAtom     = 0x0FA0
	recTextBytesAtom     = 0x0FA8
)

// Block is a text block within a slide, carrying paragraph-level style and list/link semantics.
type Block struct {
	Text      string
	Title     bool
	Bold      bool
	Italic    bool
	Underline bool
	Strike    bool
	Baseline  int // >0 superscript, <0 subscript
	Depth     int // list indent level (0-based)
	List      bool
	Ordered   bool
	Align     string // raw a:pPr algn token from StyleTextPropAtom ("" when undeclared)
	Links     []string
	FillColor string // shape fill color hex RRGGBB ("" undeclared); applies to all blocks of the shape
}

// Slide is a single slide.
type Slide struct {
	Blocks []Block
	// Fill is the slide background fill color hex RRGGBB ("" undeclared).
	Fill string
	// Elements are mixed elements (table/text/picture) in shape traversal order; when non-empty they take
	// precedence over Blocks (Blocks remain the legacy atom fallback when no shape text is found).
	Elements []Element
	// Notes are speaker notes paragraphs (bound via NotesAtom.slideIdRef).
	Notes []string
}

type record struct {
	off    int
	ver    int
	inst   int
	typ    uint16
	length int
	data   []byte
}

// Parse parses the PowerPoint Document stream and optional Pictures stream
// and returns slides in presentation order.
// Parse parses the PowerPoint Document stream without cancellation polling.
func Parse(stream, pictures []byte) ([]Slide, error) {
	return ParseCtx(nil, stream, pictures)
}

// ParseCtx parses the PowerPoint Document stream, polling ctx per record in
// the container walk and per slide in the slide loops. ctx may be nil.
func ParseCtx(ctx context.Context, stream, pictures []byte) ([]Slide, error) {
	if len(stream) < 8 {
		return nil, errors.New("ppt: stream too short")
	}
	poll := func() error {
		if ctx == nil {
			return nil
		}
		return ctx.Err()
	}
	var slides []Slide
	top, ok := parseTopLevel(stream)
	if !ok {
		return nil, errors.New("ppt: cannot parse top-level record")
	}
	// Take the newest UserEditAtom and gather the persist directory along the edit chain.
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
	// Locate the Document container and its SlideListWithText (instance 0 = slide order).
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
		ref     uint32
		slideID int
		blocks  []Block // text inside SlideListWithText (some files store text only here)
	}
	var order []slideOrder
	var noteRefs []uint32
	var masterOrder []masterEntry
	if docRec != nil {
		var find func(off, end, depth int)
		find = func(off, end, depth int) {
			for off+8 <= end {
				if err := poll(); err != nil {
					return
				}
				r, ok := readRecordAt(stream, off)
				if !ok || off+8+r.length > end {
					return
				}
				if r.typ == recSlideListWithText && r.inst == 0 {
					// Collect direct child records: SlidePersistAtom refID/slideId and
					// TextHeaderAtom/TextCharsAtom/TextBytesAtom text.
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
								sid := 0
								if c.length >= 16 {
									sid = int(binary.LittleEndian.Uint32(c.data[12:]))
								}
								order = append(order, slideOrder{ref: ref, slideID: sid})
								cur = len(order) - 1
								textType = 1
							}
						case recTextHeaderAtom:
							if len(c.data) >= 4 {
								textType = binary.LittleEndian.Uint32(c.data)
							}
						case recTextCharsAtom:
							if cur >= 0 {
								order[cur].blocks = append(order[cur].blocks, splitTextBlocks(decodeUTF16LE(c.data), textType == 0 || textType == 6)...)
							}
						case recTextBytesAtom:
							if cur >= 0 {
								order[cur].blocks = append(order[cur].blocks, splitTextBlocks(decodeBytes(c.data), textType == 0 || textType == 6)...)
							}
						}
						coff += 8 + c.length
					}
					off += 8 + r.length
					continue
				}
				if r.typ == recSlideListWithText && r.inst == 1 {
					// MasterListWithText: main master persist ref and master id.
					coff := r.off + 8
					cend := coff + r.length
					for coff+8 <= cend {
						c, ok := readRecordAt(stream, coff)
						if !ok || coff+8+c.length > cend {
							break
						}
						if c.typ == recSlidePersistAtom && c.length >= 16 {
							ref := binary.LittleEndian.Uint32(c.data)
							mid := int(binary.LittleEndian.Uint32(c.data[12:]))
							if ref != 0 && mid != 0 {
								masterOrder = append(masterOrder, masterEntry{ref: ref, id: mid})
							}
						}
						coff += 8 + c.length
					}
					off += 8 + r.length
					continue
				}
				if r.typ == recSlideListWithText && r.inst == 2 {
					// NotesListWithText: collect notes persist refs.
					coff := r.off + 8
					cend := coff + r.length
					for coff+8 <= cend {
						c, ok := readRecordAt(stream, coff)
						if !ok || coff+8+c.length > cend {
							break
						}
						if c.typ == recSlidePersistAtom && c.length >= 4 {
							if ref := binary.LittleEndian.Uint32(c.data); ref != 0 {
								noteRefs = append(noteRefs, ref)
							}
						}
						coff += 8 + c.length
					}
					off += 8 + r.length
					continue
				}
				if r.ver == 0xF && depth < 4 {
					find(r.off+8, r.off+8+r.length, depth+1)
				}
				off += 8 + r.length
			}
		}
		find(docRec.off+8, docRec.off+8+docRec.length, 0)
		// The walk exits early on cancellation; report it instead of using a
		// partial slide order.
		if err := poll(); err != nil {
			return nil, err
		}
	}
	// Bind notes to slides via NotesAtom.slideIdRef; unbound notes fall back in order.
	notesBySlide := map[int][]string{}
	var unboundNotes [][]string
	for _, ref := range noteRefs {
		off, ok := persist[ref]
		if !ok {
			continue
		}
		nr, ok := readRecordAt(stream, off)
		if !ok || nr.typ != recNotes {
			continue
		}
		sid := notesSlideID(stream, nr)
		nsl := parseSlide(stream, nr)
		var texts []string
		for _, b := range nsl.Blocks {
			t := strings.TrimSpace(b.Text)
			if t == "" || t == "*" {
				continue
			}
			texts = append(texts, t)
		}
		if len(texts) == 0 {
			continue
		}
		if sid != 0 {
			notesBySlide[sid] = texts
		} else {
			unboundNotes = append(unboundNotes, texts)
		}
	}
	var slideW, slideH float64 = 5760, 4320
	var docData []byte
	if docRec != nil {
		docData = docRec.data
		slideW, slideH = slideSize(docData)
	}
	images := pictureMap(docData, pictures)
	hyperlinks := hyperlinkTargets(docData)
	masters, fallbackMaster := collectMasterStyles(stream, persist, masterOrder)
	charts := pptChartMap(stream, persist, docData)
	// Parse slides in persist directory order; on failure fall back to the stream order of top-level Slide containers.
	seen := map[int]bool{}
	unboundIdx := 0
	if len(order) > 0 {
		for _, entry := range order {
			if err := poll(); err != nil {
				return nil, err
			}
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
				sl.Blocks = entry.blocks // text only exists in SlideListWithText
			}
			ms := fallbackMaster
			if st, ok := masters[slideMasterID(r.data)]; ok {
				ms = st
			}
			setSlideElements(&sl, r.data, images, slideW, slideH, ms, hyperlinks, charts)
			if notes, ok := notesBySlide[entry.slideID]; ok {
				sl.Notes = notes
			} else if unboundIdx < len(unboundNotes) {
				sl.Notes = unboundNotes[unboundIdx]
				unboundIdx++
			}
			slides = append(slides, sl)
		}
	}
	if len(slides) == 0 {
		for i := range top {
			if err := poll(); err != nil {
				return nil, err
			}
			if top[i].typ == recSlide {
				sl := parseSlide(stream, top[i])
				setSlideElements(&sl, top[i].data, images, slideW, slideH, fallbackMaster, hyperlinks, charts)
				slides = append(slides, sl)
			}
		}
	}
	if len(slides) == 0 {
		return nil, fmt.Errorf("ppt: no slides found")
	}
	return slides, nil
}

// setSlideElements computes shape-level elements; if shape elements have no text but the legacy path
// has external text (SlideListWithText / global text atoms), prepend the text blocks so no text is lost.
func setSlideElements(sl *Slide, slideData []byte, images map[int]Image, slideW, slideH float64, masters map[int][]masterLevel, hyperlinks map[uint32]string, charts map[uint32]*xls.ChartTable) {
	elems := slideElements(slideData, images, slideW, slideH, masters, hyperlinks, charts)
	if len(elems) > 0 && len(sl.Blocks) > 0 {
		hasText := false
		for _, el := range elems {
			if el.Kind == ElementText {
				hasText = true
				break
			}
		}
		if !hasText {
			merged := make([]Element, 0, len(sl.Blocks)+len(elems))
			for _, b := range sl.Blocks {
				merged = append(merged, Element{Kind: ElementText, Block: b})
			}
			elems = append(merged, elems...)
		}
	}
	sl.Elements = elems
}

// parseTopLevel parses top-level records sequentially (non-recursive).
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

// collectPersist resolves the persist directory (persistId -> stream offset) along the UserEditAtom chain.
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

// parsePersistBlock parses a PersistPtr record (incremental blocks are each one record);
// low 20 bits of the info word are the starting persistId, high 12 bits are the offset count.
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

// notesSlideID finds NotesAtom.slideIdRef within a Notes container.
func notesSlideID(stream []byte, note record) int {
	var walk func(off, end, depth int) int
	walk = func(off, end, depth int) int {
		for off+8 <= end {
			r, ok := readRecordAt(stream, off)
			if !ok || off+8+r.length > end {
				return 0
			}
			if r.typ == recNotesAtom && len(r.data) >= 4 {
				return int(binary.LittleEndian.Uint32(r.data))
			}
			if r.ver == 0xF && depth < 12 {
				if v := walk(r.off+8, r.off+8+r.length, depth+1); v != 0 {
					return v
				}
			}
			off += 8 + r.length
		}
		return 0
	}
	return walk(note.off+8, note.off+8+note.length, 0)
}

// parseSlide recursively extracts all text atoms within a slide.
func parseSlide(stream []byte, slide record) Slide {
	var out Slide
	textType := uint32(1) // default to body text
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
				out.Blocks = append(out.Blocks, splitTextBlocks(text, textType == 0 || textType == 6)...)
			case recTextBytesAtom:
				text := decodeBytes(r.data)
				out.Blocks = append(out.Blocks, splitTextBlocks(text, textType == 0 || textType == 6)...)
			}
			off += 8 + r.length
		}
	}
	walk(slide.off+8, slide.off+8+slide.length, 0)
	return out
}

// splitTextBlocks splits text atoms into blocks on paragraph terminators (\r paragraph, \x0b soft line break).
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
	// If the first block is a title, only the first block keeps title semantics.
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

// decodeBytes decodes TextBytesAtom: each byte is the low byte of a UTF-16 code unit
// (code points U+0000-U+00FF), converted directly by byte value to a Unicode code point.
func decodeBytes(b []byte) string {
	var sb strings.Builder
	sb.Grow(len(b))
	for _, c := range b {
		sb.WriteRune(rune(c))
	}
	return sb.String()
}
