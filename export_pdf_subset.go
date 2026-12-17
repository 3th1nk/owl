package owl

// TrueType 字体子集化（PDF 导出二期）：按用到的字形（含复合字形
// 递归依赖）重建稠密 GID 字体——重写 glyf/loca/hmtx/maxp/hhea/head，
// 按用到的 rune 重建 cmap（format 4 + 12），保留 name/OS/2 与少量
// hinting 表（cvt/fpgm/prep/gasp），post 压成 format 3.0。返回子集
// 字节与旧 GID→新 GID 映射（含 0→0）；字体无 glyf 表（CFF/OTF）或
// 结构异常时返回 false，由调用方回退整字体嵌入。
//
// 输出按 OpenType 规范：表按 tag 排序、4 字节对齐、逐表 checksum、
// head.checkSumAdjustment 按 0xB1B0AFBA − 全文校验和回填（计算时
// 该字段置 0）。

import (
	"encoding/binary"
	"sort"
)

// parseSfntTables 解析 sfnt 表目录并返回 tag→表数据切片（引用 raw）。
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

// ttGlyphIsComposite 判断 TrueType 字形数据是否为复合字形。
func ttGlyphIsComposite(g []byte) bool {
	return len(g) >= 2 && int16(binary.BigEndian.Uint16(g[:2])) < 0
}

// ttCompositeRefs 解析复合字形的组件字形号列表（到最后一个组件为止）。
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

// ttRemapComposite 把复合字形数据里的组件字形号按 oldToNew 改写（副本）。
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

// ttChecksum 计算 sfnt 表/文件校验和（大端 32 位累加，尾部补零）。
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

// cmapPair 为子集 cmap 的 rune→新 GID 条目。
type cmapPair struct {
	cp  rune
	gid int
}

// buildSubsetCmap 构造仅含用到的 rune→新 GID 的 cmap 表：format 4
// （BMP）与 format 12（全平面）各一份，platform 0/3 编码记录共用。
func buildSubsetCmap(pairs []cmapPair) []byte {
	// format 4（BMP）。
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
	// idRangeOffset 全 0 已由零值填充。

	// format 12（全平面，连续 cp/gid 分组）。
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

	// 表头：version 0 + 4 条编码记录（platform 0/3 × BMP/全平面）。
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

// subsetTrueTypeFont 生成稠密字形子集。usedRunes 为 rune→旧 GID
// （来自嵌入字体用量表，GID 0 的 miss 忽略）。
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

	// loca 偏移（短格式值 ×2）。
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

	// 保留集：用到的字形 + 递归复合组件 + .notdef（0）。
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

	// 重建 glyf/loca（4 字节对齐，长 loca）。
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

	// head：indexToLocFormat=1（长格式），checkSumAdjustment 置 0 待回填。
	newHead := append([]byte(nil), head...)
	binary.BigEndian.PutUint16(newHead[50:52], 1)
	binary.BigEndian.PutUint32(newHead[8:12], 0)

	// hmtx/hhea：重建为每字形 4 字节全度量（numberOfHMetrics = 字形数）。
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

	// maxp：numGlyphs。
	newMaxp := append([]byte(nil), maxp...)
	binary.BigEndian.PutUint16(newMaxp[4:6], uint16(len(order)))

	// cmap：按用到的 rune 重建（format 4 + format 12）。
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
	binary.BigEndian.PutUint32(newPost[0:4], 0x00030000) // format 3.0：无 glyph 名
	if p, ok := tables["post"]; ok && len(p) >= 32 {
		copy(newPost[4:32], p[4:32])
	}
	newTables["post"] = newPost

	// 组装 sfnt：表按 tag 排序、4 字节对齐、逐表 checksum。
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
