package owl

// TrueType font subsetting (PDF export): rebuilds a dense GID font from
// used glyphs (including recursive composite glyph dependencies) -- rewrite
// glyf/loca/hmtx/maxp/hhea/head, rebuild cmap from used runes (format 4 +
// 12), keep name/OS/2 and a few hinting tables (cvt/fpgm/prep/gasp),
// compress post to format 3.0. Returns subset bytes and old GID -> new GID
// mapping (including 0 -> 0); returns false when the font has no glyf table
// (CFF/OTF) or is structurally malformed, letting the caller fall back to
// whole-font embedding.
//
// Output follows the OpenType spec: tables sorted by tag, 4-byte aligned,
// per-table checksum, head.checkSumAdjustment backfilled as
// 0xB1B0AFBA - whole-file checksum (with that field set to 0 during
// computation).

import (
	"encoding/binary"
	"sort"
)

// parseSfntTables parses the sfnt table directory and returns tag -> table
// data slices (referencing raw).
func parseSfntTables(raw []byte) map[string][]byte {
	if len(raw) < 12 || string(raw[:4]) == "ttcf" {
		return nil
	}
	num := int(binary.BigEndian.Uint16(raw[4:6]))
	if num <= 0 || 12+num*16 > len(raw) {
		return nil
	}
	out := make(map[string][]byte, num)
	for i := 0; i < num; i++ {
		rec := raw[12+i*16 : 12+i*16+16]
		tag := string(rec[0:4])
		off := int(binary.BigEndian.Uint32(rec[8:12]))
		ln := int(binary.BigEndian.Uint32(rec[12:16]))
		if off < 0 || ln < 0 || off > len(raw) || ln > len(raw)-off {
			return nil
		}
		out[tag] = raw[off : off+ln]
	}
	return out
}

// ttGlyphIsComposite reports whether TrueType glyph data is a composite glyph.
func ttGlyphIsComposite(g []byte) bool {
	return len(g) >= 2 && int16(binary.BigEndian.Uint16(g[:2])) < 0
}

// ttCompositeRefs parses the component glyph ID list of a composite glyph
// (up to the last component).
func ttCompositeRefs(g []byte) []int {
	if !ttGlyphIsComposite(g) {
		return nil
	}
	var refs []int
	p := 10
	for p+4 <= len(g) {
		flags := binary.BigEndian.Uint16(g[p : p+2])
		gid := int(binary.BigEndian.Uint16(g[p+2 : p+4]))
		refs = append(refs, gid)
		p += 4
		if flags&0x0001 != 0 {
			p += 4 // ARG_1_AND_2_ARE_WORDS
		} else {
			p += 2
		}
		switch {
		case flags&0x0008 != 0:
			p += 2 // WE_HAVE_A_SCALE
		case flags&0x0040 != 0:
			p += 4 // WE_HAVE_AN_X_AND_Y_SCALE
		case flags&0x0080 != 0:
			p += 8 // WE_HAVE_A_TWO_BY_TWO
		}
		if flags&0x0020 == 0 {
			break
		}
	}
	return refs
}

// ttRemapComposite rewrites component glyph IDs in composite glyph data
// according to oldToNew (copy).
func ttRemapComposite(g []byte, oldToNew map[int]int) []byte {
	cp := append([]byte(nil), g...)
	p := 10
	for p+4 <= len(cp) {
		flags := binary.BigEndian.Uint16(cp[p : p+2])
		old := int(binary.BigEndian.Uint16(cp[p+2 : p+4]))
		ng := 0
		if v, ok := oldToNew[old]; ok {
			ng = v
		}
		binary.BigEndian.PutUint16(cp[p+2:p+4], uint16(ng))
		p += 4
		if flags&0x0001 != 0 {
			p += 4
		} else {
			p += 2
		}
		switch {
		case flags&0x0008 != 0:
			p += 2
		case flags&0x0040 != 0:
			p += 4
		case flags&0x0080 != 0:
			p += 8
		}
		if flags&0x0020 == 0 {
			break
		}
	}
	return cp
}

// ttChecksum computes the sfnt table/file checksum (big-endian 32-bit
// accumulation, zero-padded tail).
func ttChecksum(data []byte) uint32 {
	var sum uint32
	n := len(data)
	for i := 0; i+4 <= n; i += 4 {
		sum += binary.BigEndian.Uint32(data[i:])
	}
	if rem := n % 4; rem != 0 {
		var tail [4]byte
		copy(tail[:], data[n-rem:])
		sum += binary.BigEndian.Uint32(tail[:])
	}
	return sum
}

// cmapPair is a subset cmap rune -> new GID entry.
type cmapPair struct {
	cp  rune
	gid int
}

// buildSubsetCmap builds a cmap table with only used rune -> new GID
// mappings: one format 4 (BMP) and one format 12 (all planes), shared by
// platform 0/3 encoding records.
func buildSubsetCmap(pairs []cmapPair) []byte {
	// format 4 (BMP).
	type seg struct {
		start, end, delta uint16
	}
	var segs []seg
	for _, p := range pairs {
		if p.cp < 0 || p.cp >= 0xFFFF {
			continue
		}
		cp := uint16(p.cp)
		gid := uint16(p.gid)
		if len(segs) > 0 {
			last := &segs[len(segs)-1]
			lastGID := uint16(int(last.start) + int(last.delta))
			if int(last.end)+1 == int(cp) && int(lastGID)+1 == int(gid) {
				last.end = cp
				continue
			}
		}
		segs = append(segs, seg{start: cp, end: cp, delta: uint16(int(gid) - int(cp))})
	}
	segs = append(segs, seg{start: 0xFFFF, end: 0xFFFF, delta: 1})
	segCount := len(segs)
	fmt4 := make([]byte, 16+segCount*8)
	binary.BigEndian.PutUint16(fmt4[0:], 4)
	binary.BigEndian.PutUint16(fmt4[2:], uint16(len(fmt4)))
	binary.BigEndian.PutUint16(fmt4[6:], uint16(segCount*2))
	pow := 1
	es := 0
	for pow*2 <= segCount {
		pow *= 2
		es++
	}
	binary.BigEndian.PutUint16(fmt4[8:], uint16(2*pow))
	binary.BigEndian.PutUint16(fmt4[10:], uint16(es))
	binary.BigEndian.PutUint16(fmt4[12:], uint16(2*segCount-2*pow))
	off := 14
	for _, s := range segs {
		binary.BigEndian.PutUint16(fmt4[off:], s.end)
		off += 2
	}
	off += 2 // reservedPad
	for _, s := range segs {
		binary.BigEndian.PutUint16(fmt4[off:], s.start)
		off += 2
	}
	for _, s := range segs {
		binary.BigEndian.PutUint16(fmt4[off:], s.delta)
		off += 2
	}
	// idRangeOffset is all 0 (already zero-filled).

	// format 12 (all planes, consecutive cp/gid grouped).
	type grp struct{ start, end, gid uint32 }
	var groups []grp
	for _, p := range pairs {
		cp := uint32(p.cp)
		gid := uint32(p.gid)
		if len(groups) > 0 {
			last := &groups[len(groups)-1]
			if last.end+1 == cp && last.gid+(cp-last.start) == gid {
				last.end = cp
				continue
			}
		}
		groups = append(groups, grp{cp, cp, gid})
	}
	fmt12 := make([]byte, 16+12*len(groups))
	binary.BigEndian.PutUint16(fmt12[0:], 12)
	binary.BigEndian.PutUint32(fmt12[4:], uint32(len(fmt12)))
	binary.BigEndian.PutUint32(fmt12[8:], 0)
	binary.BigEndian.PutUint32(fmt12[12:], uint32(len(groups)))
	off = 16
	for _, g := range groups {
		binary.BigEndian.PutUint32(fmt12[off:], g.start)
		binary.BigEndian.PutUint32(fmt12[off+4:], g.end)
		binary.BigEndian.PutUint32(fmt12[off+8:], g.gid)
		off += 12
	}

	// Header: version 0 + 4 encoding records (platform 0/3 x BMP/all planes).
	recs := [...][2]uint16{{0, 3}, {0, 4}, {3, 1}, {3, 10}}
	headLen := 4 + len(recs)*8
	out := make([]byte, headLen+len(fmt4)+len(fmt12))
	binary.BigEndian.PutUint16(out[2:4], uint16(len(recs)))
	off4 := headLen
	off12 := headLen + len(fmt4)
	for i, r := range recs {
		rec := out[4+i*8 : 4+i*8+8]
		binary.BigEndian.PutUint16(rec[0:2], r[0])
		binary.BigEndian.PutUint16(rec[2:4], r[1])
		off := off4
		if r[1] == 4 || r[1] == 10 {
			off = off12
		}
		binary.BigEndian.PutUint32(rec[4:8], uint32(off))
	}
	copy(out[off4:], fmt4)
	copy(out[off12:], fmt12)
	return out
}

// subsetTrueTypeFont generates a dense glyph subset. usedRunes maps
// rune -> old GID (from the embedded font usage table; GID 0 misses are
// ignored).
func subsetTrueTypeFont(raw []byte, usedRunes map[rune]int) ([]byte, map[int]int, bool) {
	tables := parseSfntTables(raw)
	if tables == nil {
		return nil, nil, false
	}
	glyf, okG := tables["glyf"]
	loca, okL := tables["loca"]
	head := tables["head"]
	hhea := tables["hhea"]
	maxp := tables["maxp"]
	hmtx := tables["hmtx"]
	if !okG || !okL || len(head) < 54 || len(hhea) < 36 || len(maxp) < 6 || len(hmtx) < 4 {
		return nil, nil, false
	}
	numGlyphs := int(binary.BigEndian.Uint16(maxp[4:6]))
	if numGlyphs <= 0 {
		return nil, nil, false
	}

	// loca offsets (short format values *2).
	locs := make([]int, numGlyphs+1)
	if binary.BigEndian.Uint16(head[50:52]) != 0 { // indexToLocFormat
		if len(loca) < (numGlyphs+1)*4 {
			return nil, nil, false
		}
		for i := range locs {
			locs[i] = int(binary.BigEndian.Uint32(loca[i*4:]))
		}
	} else {
		if len(loca) < (numGlyphs+1)*2 {
			return nil, nil, false
		}
		for i := range locs {
			locs[i] = int(binary.BigEndian.Uint16(loca[i*2:])) * 2
		}
	}
	for i := 0; i+1 < len(locs); i++ {
		if locs[i] < 0 || locs[i+1] < locs[i] || locs[i+1] > len(glyf) {
			return nil, nil, false
		}
	}
	glyphData := func(gid int) []byte {
		if gid < 0 || gid >= numGlyphs {
			return nil
		}
		return glyf[locs[gid]:locs[gid+1]]
	}

	// Keep set: used glyphs + recursive composite components + .notdef (0).
	keep := map[int]bool{0: true}
	var addGlyph func(gid int)
	addGlyph = func(gid int) {
		if gid < 0 || gid >= numGlyphs || keep[gid] {
			return
		}
		keep[gid] = true
		g := glyphData(gid)
		if ttGlyphIsComposite(g) {
			for _, c := range ttCompositeRefs(g) {
				addGlyph(c)
			}
		}
	}
	for _, gid := range usedRunes {
		if gid > 0 {
			addGlyph(gid)
		}
	}
	order := []int{0}
	for gid := range keep {
		if gid != 0 {
			order = append(order, gid)
		}
	}
	sort.Ints(order[1:])
	oldToNew := make(map[int]int, len(order))
	for i, old := range order {
		oldToNew[old] = i
	}

	// Rebuild glyf/loca (4-byte aligned, long loca).
	newGlyf := make([]byte, 0, len(glyf)/8+64)
	newOffsets := make([]int, len(order)+1)
	for i, old := range order {
		newOffsets[i] = len(newGlyf)
		g := glyphData(old)
		if len(g) == 0 {
			continue
		}
		if ttGlyphIsComposite(g) {
			g = ttRemapComposite(g, oldToNew)
		}
		newGlyf = append(newGlyf, g...)
		for len(newGlyf)%4 != 0 {
			newGlyf = append(newGlyf, 0)
		}
	}
	newOffsets[len(order)] = len(newGlyf)
	newLoca := make([]byte, (len(order)+1)*4)
	for i, off := range newOffsets {
		binary.BigEndian.PutUint32(newLoca[i*4:], uint32(off))
	}

	// head: indexToLocFormat=1 (long format), checkSumAdjustment set to 0 for later backfill.
	newHead := append([]byte(nil), head...)
	binary.BigEndian.PutUint16(newHead[50:52], 1)
	binary.BigEndian.PutUint32(newHead[8:12], 0)

	// hmtx/hhea: rebuilt as 4-byte full metrics per glyph (numberOfHMetrics = glyph count).
	nHM := int(binary.BigEndian.Uint16(hhea[34:36]))
	if nHM < 1 || nHM > numGlyphs || len(hmtx) < nHM*4 {
		return nil, nil, false
	}
	oldMetric := func(gid int) (uint16, int16) {
		if gid < nHM {
			adv := binary.BigEndian.Uint16(hmtx[gid*4:])
			lsb := int16(binary.BigEndian.Uint16(hmtx[gid*4+2:]))
			return adv, lsb
		}
		adv := binary.BigEndian.Uint16(hmtx[(nHM-1)*4:])
		var lsb int16
		if off := nHM*4 + (gid-nHM)*2; off+2 <= len(hmtx) {
			lsb = int16(binary.BigEndian.Uint16(hmtx[off:]))
		}
		return adv, lsb
	}
	newHmtx := make([]byte, len(order)*4)
	for i, old := range order {
		adv, lsb := oldMetric(old)
		binary.BigEndian.PutUint16(newHmtx[i*4:], adv)
		binary.BigEndian.PutUint16(newHmtx[i*4+2:], uint16(lsb))
	}
	newHhea := append([]byte(nil), hhea...)
	binary.BigEndian.PutUint16(newHhea[34:36], uint16(len(order)))

	// maxp: numGlyphs.
	newMaxp := append([]byte(nil), maxp...)
	binary.BigEndian.PutUint16(newMaxp[4:6], uint16(len(order)))

	// cmap: rebuilt from used runes (format 4 + format 12).
	var pairs []cmapPair
	for r, oldGID := range usedRunes {
		if oldGID <= 0 || r < 0 || r > 0x10FFFF || (r >= 0xD800 && r <= 0xDFFF) {
			continue
		}
		ng, ok := oldToNew[oldGID]
		if !ok || ng <= 0 {
			continue
		}
		pairs = append(pairs, cmapPair{cp: r, gid: ng})
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].cp < pairs[j].cp })
	newCmap := buildSubsetCmap(pairs)

	newTables := map[string][]byte{
		"head": newHead, "hhea": newHhea, "maxp": newMaxp, "hmtx": newHmtx,
		"loca": newLoca, "glyf": newGlyf, "cmap": newCmap,
	}
	for _, tag := range []string{"OS/2", "name", "cvt ", "fpgm", "prep", "gasp"} {
		if d, ok := tables[tag]; ok {
			newTables[tag] = append([]byte(nil), d...)
		}
	}
	newPost := make([]byte, 32)
	binary.BigEndian.PutUint32(newPost[0:4], 0x00030000) // format 3.0: no glyph names
	if p, ok := tables["post"]; ok && len(p) >= 32 {
		copy(newPost[4:32], p[4:32])
	}
	newTables["post"] = newPost

	// Assemble sfnt: tables sorted by tag, 4-byte aligned, per-table checksum.
	tags := make([]string, 0, len(newTables))
	for tag := range newTables {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	num := len(tags)
	headerLen := 12 + num*16
	total := headerLen
	for _, tag := range tags {
		total += (len(newTables[tag]) + 3) &^ 3
	}
	buf := make([]byte, total)
	binary.BigEndian.PutUint32(buf[0:4], 0x00010000)
	binary.BigEndian.PutUint16(buf[4:6], uint16(num))
	pow := 1
	es := 0
	for pow*2 <= num {
		pow *= 2
		es++
	}
	binary.BigEndian.PutUint16(buf[6:8], uint16(pow*16))
	binary.BigEndian.PutUint16(buf[8:10], uint16(es))
	binary.BigEndian.PutUint16(buf[10:12], uint16(num*16-pow*16))
	off := headerLen
	headOff := 0
	for i, tag := range tags {
		data := newTables[tag]
		rec := buf[12+i*16 : 12+i*16+16]
		copy(rec[0:4], tag)
		binary.BigEndian.PutUint32(rec[4:8], ttChecksum(data))
		binary.BigEndian.PutUint32(rec[8:12], uint32(off))
		binary.BigEndian.PutUint32(rec[12:16], uint32(len(data)))
		if tag == "head" {
			headOff = off
		}
		copy(buf[off:], data)
		off += (len(data) + 3) &^ 3
	}
	if headOff > 0 && headOff+12 <= len(buf) {
		adj := uint32(0xB1B0AFBA) - ttChecksum(buf)
		binary.BigEndian.PutUint32(buf[headOff+8:headOff+12], adj)
	}
	return buf, oldToNew, true
}
