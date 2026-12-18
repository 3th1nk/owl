package raster

import (
	"encoding/binary"
	"errors"

	"github.com/3th1nk/owl/internal/pdf/font"
)

// ttFont is a lightweight TrueType outline reader: when x/image/font/sfnt
// cannot parse a font (typically a CID subset font missing /cmap or with a
// malformed cmap table), it reads glyph outlines directly from glyf/loca/head/
// maxp -- CIDFontType2 GIDs come from CIDToGIDMap, so cmap is not needed.
// Simple fonts without cmap fall back to GID = code point at the caller.
type ttFont struct {
	data       []byte
	unitsPerEm float64
	numGlyphs  int
	loca       []uint32
	glyfOff    uint32
	glyfLen    uint32
	postOff    uint32
	cmapOff    uint32

	cmapParsed bool
	cmapMap    map[rune]int
	macMap     map[int]int // (1,0) MacRoman raw code -> GID
	symMap     map[int]int // (3,0) Symbol raw code (including 0xF000+code) -> GID
	postParsed bool
	gidNames   []string
	nameToGID  map[string]int
	runeToGID  map[rune]int
}

func parseTT(data []byte) (*ttFont, error) {
	if len(data) < 12 {
		return nil, errors.New("ttf: data too short")
	}
	dirStart := 0
	switch string(data[:4]) {
	case "ttcf":
		if len(data) < 16 {
			return nil, errors.New("ttf: TTC header too short")
		}
		dirStart = int(binary.BigEndian.Uint32(data[12:16]))
		if dirStart < 0 || dirStart+12 > len(data) {
			return nil, errors.New("ttf: invalid TTC font offset")
		}
		if v := binary.BigEndian.Uint32(data[dirStart : dirStart+4]); v != 0x00010000 && v != 0x74727565 {
			return nil, errors.New("ttf: TTC font is not TrueType")
		}
	default:
		ver := binary.BigEndian.Uint32(data[:4])
		if ver != 0x00010000 && ver != 0x74727565 { // 'true'
			return nil, errors.New("ttf: not a TrueType SFNT")
		}
	}
	numTables := int(binary.BigEndian.Uint16(data[dirStart+4 : dirStart+6]))
	if numTables <= 0 || numTables > 256 {
		return nil, errors.New("ttf: invalid table count")
	}
	if len(data) < dirStart+12+numTables*16 {
		return nil, errors.New("ttf: truncated table directory")
	}
	var headOff, maxpOff, locaOff, glyfOff, glyfLen, postOff, cmapOff uint32
	for i := 0; i < numTables; i++ {
		rec := data[dirStart+12+i*16 : dirStart+12+i*16+16]
		tag := string(rec[:4])
		off := binary.BigEndian.Uint32(rec[8:12])
		length := binary.BigEndian.Uint32(rec[12:16])
		switch tag {
		case "head":
			headOff = off
		case "maxp":
			maxpOff = off
		case "loca":
			locaOff = off
		case "glyf":
			glyfOff, glyfLen = off, length
		case "post":
			postOff = off
		case "cmap":
			cmapOff = off
		}
	}
	if headOff == 0 || maxpOff == 0 || locaOff == 0 || glyfOff == 0 {
		return nil, errors.New("ttf: missing required table")
	}
	if int(headOff)+54 > len(data) || int(maxpOff)+6 > len(data) {
		return nil, errors.New("ttf: table out of range")
	}
	upem := binary.BigEndian.Uint16(data[headOff+18 : headOff+20])
	if upem == 0 {
		upem = 1000
	}
	indexToLoc := int16(binary.BigEndian.Uint16(data[headOff+50 : headOff+52]))
	numGlyphs := int(binary.BigEndian.Uint16(data[maxpOff+4 : maxpOff+6]))
	if numGlyphs <= 0 || numGlyphs > 70000 {
		return nil, errors.New("ttf: invalid glyph count")
	}
	loca := make([]uint32, numGlyphs+1)
	need := numGlyphs + 1
	entrySize := 2
	if indexToLoc != 0 {
		entrySize = 4
	}
	avail := 0
	if int(locaOff) < len(data) {
		avail = (len(data) - int(locaOff)) / entrySize
	}
	if avail > need {
		avail = need
	}
	for i := 0; i < avail; i++ {
		if entrySize == 2 {
			loca[i] = uint32(binary.BigEndian.Uint16(data[int(locaOff)+2*i:int(locaOff)+2*i+2])) * 2
		} else {
			loca[i] = binary.BigEndian.Uint32(data[int(locaOff)+4*i : int(locaOff)+4*i+4])
		}
	}
	// Tolerate truncated loca (common in PDF samples): missing entries stay 0 -> empty glyph.
	return &ttFont{
		data:       data,
		unitsPerEm: float64(upem),
		numGlyphs:  numGlyphs,
		loca:       loca,
		glyfOff:    glyfOff,
		glyfLen:    glyfLen,
		postOff:    postOff,
		cmapOff:    cmapOff,
	}, nil
}

// parseCmap parses cmap (formats 4/12/6/0): Unicode subtables build rune -> GID;
// (1,0) MacRoman and (3,0) Symbol subtables store raw code -> GID separately
// (subset TrueType simple fonts without glyph names look up these two tables
// directly by PDF encoding code).
func (t *ttFont) parseCmap() {
	if t.cmapParsed {
		return
	}
	t.cmapParsed = true
	t.cmapMap = map[rune]int{}
	t.macMap = map[int]int{}
	t.symMap = map[int]int{}
	if t.cmapOff == 0 || int(t.cmapOff)+4 > len(t.data) {
		return
	}
	d := t.data
	base := int(t.cmapOff)
	nt := be16(d[base+2:])
	for i := 0; i < nt; i++ {
		p := base + 4 + i*8
		if p+8 > len(d) {
			break
		}
		pid := be16(d[p:])
		eid := be16(d[p+2:])
		rel := int(uint32(d[p+4])<<24 | uint32(d[p+5])<<16 | uint32(d[p+6])<<8 | uint32(d[p+7]))
		off := base + rel
		if off+2 > len(d) {
			continue
		}
		target := -1 // 0=Unicode, 1=MacRoman(1,0), 2=Symbol(3,0)
		switch {
		case pid == 0 || (pid == 3 && (eid == 1 || eid == 10)):
			target = 0
		case pid == 1 && eid == 0:
			target = 1
		case pid == 3 && eid == 0:
			target = 2
		}
		if target < 0 {
			continue
		}
		add := func(code, gid int) {
			switch target {
			case 0:
				if gid == 0 {
					return
				}
				if _, dup := t.cmapMap[rune(code)]; !dup {
					t.cmapMap[rune(code)] = gid
				}
			case 1, 2:
				// Keep GID0 entries in MacRoman/Symbol tables: issue8234-type
				// subset fonts hide a glyph with contours at the .notdef slot
				// (the space code); an explicit cmap mapping must be distinguished
				// from a missing key, and glyphForPDFCode draws accordingly.
				if target == 2 {
					if _, dup := t.symMap[code]; !dup {
						t.symMap[code] = gid
					}
					// Common 0xF000+code convention for symbol fonts: also record the low-byte code
					if code >= 0xF000 && code <= 0xF0FF {
						if _, dup := t.symMap[code&0xFF]; !dup {
							t.symMap[code&0xFF] = gid
						}
					}
				} else {
					if _, dup := t.macMap[code]; !dup {
						t.macMap[code] = gid
					}
				}
			}
		}
		switch be16(d[off:]) {
		case 4:
			t.parseCmap4(d, off, add)
		case 12:
			t.parseCmap12(d, off, add)
		case 6:
			if off+10 > len(d) {
				continue
			}
			first := be16(d[off+6:])
			count := be16(d[off+8:])
			for k := 0; k < count && off+10+2*k+2 <= len(d); k++ {
				add(first+k, be16(d[off+10+2*k:]))
			}
		case 0:
			if off+262 <= len(d) {
				for k := 0; k < 256; k++ {
					add(k, int(d[off+6+k]))
				}
			}
		}
	}
}

func (t *ttFont) parseCmap4(d []byte, off int, add func(code, gid int)) {
	if off+14 > len(d) {
		return
	}
	segX2 := be16(d[off+6:])
	if segX2 < 2 || segX2%2 != 0 {
		return
	}
	seg := segX2 / 2
	endP := off + 14
	startP := endP + 2*seg + 2
	deltaP := startP + 2*seg
	rangeP := deltaP + 2*seg
	if rangeP+2*seg > len(d) {
		return
	}
	for i := 0; i < seg; i++ {
		end := be16(d[endP+2*i:])
		start := be16(d[startP+2*i:])
		delta := int(int16(be16(d[deltaP+2*i:])))
		ro := be16(d[rangeP+2*i:])
		if start > end {
			continue
		}
		if ro == 0 {
			for c := start; c <= end && c != 0xFFFF; c++ {
				add(c, (c+delta)&0xFFFF)
			}
			continue
		}
		base := rangeP + 2*i + ro
		for c := start; c <= end && c != 0xFFFF; c++ {
			p := base + 2*(c-start)
			if p+2 > len(d) {
				break
			}
			gid := be16(d[p:])
			if gid != 0 {
				add(c, (gid+delta)&0xFFFF)
			}
		}
	}
}

func (t *ttFont) parseCmap12(d []byte, off int, add func(code, gid int)) {
	if off+16 > len(d) {
		return
	}
	nGroups := int(uint32(d[off+12])<<24 | uint32(d[off+13])<<16 | uint32(d[off+14])<<8 | uint32(d[off+15]))
	if nGroups < 0 || nGroups > 200000 {
		return
	}
	p := off + 16
	for i := 0; i < nGroups; i++ {
		if p+12 > len(d) {
			return
		}
		start := int(uint32(d[p])<<24 | uint32(d[p+1])<<16 | uint32(d[p+2])<<8 | uint32(d[p+3]))
		end := int(uint32(d[p+4])<<24 | uint32(d[p+5])<<16 | uint32(d[p+6])<<8 | uint32(d[p+7]))
		gid0 := int(uint32(d[p+8])<<24 | uint32(d[p+9])<<16 | uint32(d[p+10])<<8 | uint32(d[p+11]))
		p += 12
		if end < start || end-start > 200000 {
			continue
		}
		for c := start; c <= end; c++ {
			add(c, gid0+(c-start))
		}
	}
}

// parsePost lazily parses the post table (format 1/2) into GID -> name and name/rune -> GID.
func (t *ttFont) parsePost() {
	if t.postParsed {
		return
	}
	t.postParsed = true
	if t.postOff == 0 || int(t.postOff)+32 > len(t.data) {
		return
	}
	g := t.data[t.postOff:]
	switch binary.BigEndian.Uint32(g[:4]) {
	case 0x00010000:
		n := t.numGlyphs
		if n > len(macGlyphNames) {
			n = len(macGlyphNames)
		}
		t.gidNames = make([]string, t.numGlyphs)
		for i := 0; i < n; i++ {
			t.gidNames[i] = macGlyphNames[i]
		}
	case 0x00020000:
		if len(g) < 34 {
			return
		}
		n := int(binary.BigEndian.Uint16(g[32:34]))
		if n <= 0 || 34+2*n > len(g) {
			return
		}
		idxs := make([]uint16, n)
		for i := 0; i < n; i++ {
			idxs[i] = binary.BigEndian.Uint16(g[34+2*i : 34+2*i+2])
		}
		pos := 34 + 2*n
		var custom []string
		for pos < len(g) {
			l := int(g[pos])
			pos++
			if l == 0 {
				custom = append(custom, "")
				continue
			}
			if pos+l > len(g) {
				break
			}
			custom = append(custom, string(g[pos:pos+l]))
			pos += l
		}
		names := make([]string, n)
		for i, ix := range idxs {
			if int(ix) < len(macGlyphNames) {
				names[i] = macGlyphNames[ix]
			} else if k := int(ix) - len(macGlyphNames); k >= 0 && k < len(custom) {
				names[i] = custom[k]
			}
		}
		t.gidNames = names
	default:
		return
	}
	t.nameToGID = make(map[string]int, len(t.gidNames))
	t.runeToGID = make(map[rune]int, len(t.gidNames))
	for gid, name := range t.gidNames {
		if name == "" {
			continue
		}
		if _, dup := t.nameToGID[name]; !dup {
			t.nameToGID[name] = gid
		}
		if r := font.GlyphNameRune(name); r > 0 {
			if _, dup := t.runeToGID[r]; !dup {
				t.runeToGID[r] = gid
			}
		}
	}
}

func (t *ttFont) glyphForRune(r rune) int {
	if r <= 0 {
		return 0
	}
	t.parseCmap()
	if gid, ok := t.cmapMap[r]; ok {
		return gid
	}
	t.parsePost()
	if gid, ok := t.runeToGID[r]; ok {
		return gid
	}
	return 0
}

// glyphForPDFCode looks up a PDF character code directly in MacRoman(1,0) / Symbol(3,0) cmap.
// The second return value reports an explicit cmap hit (including glyphs mapped to
// GID0: issue8234-type subset fonts map the space code to a glyph with contours),
// distinguishing it from "not found, return 0".
func (t *ttFont) glyphForPDFCode(code int) (int, bool) {
	if code <= 0 {
		// Code 0 is not drawn (same convention as text-path control codes producing
		// no output; cmap often ends with a 0 -> GID0 segment, not an explicit hit).
		return 0, false
	}
	t.parseCmap()
	if gid, ok := t.symMap[code]; ok {
		return gid, true
	}
	if code <= 0xFF {
		if gid, ok := t.symMap[0xF000|code]; ok {
			return gid, true
		}
	}
	if gid, ok := t.macMap[code]; ok {
		return gid, true
	}
	return 0, false
}

func (t *ttFont) glyphByName(name string) int {
	if name == "" {
		return 0
	}
	t.parsePost()
	if gid, ok := t.nameToGID[name]; ok {
		return gid
	}
	return 0
}

type ttPoint struct {
	x, y float64
	on   bool
}

// glyphContours returns glyph contours (font units, Y up).
func (t *ttFont) glyphContours(gid int) [][]ttPoint {
	if gid < 0 || gid >= t.numGlyphs {
		return nil
	}
	return t.glyphAt(gid, identity, 0, map[int]bool{})
}

func (t *ttFont) glyphAt(gid int, xf matrix, depth int, active map[int]bool) [][]ttPoint {
	if gid < 0 || gid >= t.numGlyphs || depth > 8 || active[gid] {
		return nil
	}
	active[gid] = true
	defer delete(active, gid)
	off0, off1 := t.loca[gid], t.loca[gid+1]
	if off1 <= off0 || off0 >= t.glyfLen {
		return nil
	}
	start := int(t.glyfOff + off0)
	end := int(t.glyfOff + off1)
	if start+10 > len(t.data) {
		return nil
	}
	if end > len(t.data) {
		end = len(t.data)
	}
	g := t.data[start:end]
	numContours := int16(binary.BigEndian.Uint16(g[0:2]))
	if numContours >= 0 {
		return t.simpleGlyph(g, int(numContours), xf)
	}
	if numContours == -1 {
		return t.compositeGlyph(g, xf, depth, active)
	}
	return nil
}

func (t *ttFont) simpleGlyph(g []byte, nContours int, xf matrix) [][]ttPoint {
	if nContours == 0 || len(g) < 10+2*nContours+2 {
		return nil
	}
	pos := 10
	endPts := make([]int, nContours)
	for i := 0; i < nContours; i++ {
		endPts[i] = int(binary.BigEndian.Uint16(g[pos : pos+2]))
		pos += 2
		if endPts[i] < 0 || endPts[i] > 100000 {
			return nil
		}
	}
	numPoints := endPts[nContours-1] + 1
	if numPoints <= 0 || numPoints > 100000 {
		return nil
	}
	if pos+2 > len(g) {
		return nil
	}
	instrLen := int(binary.BigEndian.Uint16(g[pos : pos+2]))
	pos += 2 + instrLen
	if pos > len(g) {
		return nil
	}
	flags := make([]byte, 0, numPoints)
	for len(flags) < numPoints {
		if pos >= len(g) {
			return nil
		}
		f := g[pos]
		pos++
		flags = append(flags, f)
		if f&0x08 != 0 {
			if pos >= len(g) {
				return nil
			}
			rep := int(g[pos])
			pos++
			for r := 0; r < rep && len(flags) < numPoints; r++ {
				flags = append(flags, f)
			}
		}
	}
	xs := make([]float64, numPoints)
	x := 0
	for i := 0; i < numPoints; i++ {
		f := flags[i]
		if f&0x02 != 0 { // X_SHORT_VECTOR
			if pos >= len(g) {
				return nil
			}
			d := int(g[pos])
			pos++
			if f&0x10 == 0 {
				d = -d
			}
			x += d
		} else if f&0x10 != 0 { // X_IS_SAME_OR_POSITIVE
			// zero delta
		} else {
			if pos+2 > len(g) {
				return nil
			}
			d := int(int16(binary.BigEndian.Uint16(g[pos : pos+2])))
			pos += 2
			x += d
		}
		xs[i] = float64(x)
	}
	ys := make([]float64, numPoints)
	y := 0
	for i := 0; i < numPoints; i++ {
		f := flags[i]
		if f&0x04 != 0 { // Y_SHORT_VECTOR
			if pos >= len(g) {
				return nil
			}
			d := int(g[pos])
			pos++
			if f&0x20 == 0 {
				d = -d
			}
			y += d
		} else if f&0x20 != 0 {
		} else {
			if pos+2 > len(g) {
				return nil
			}
			d := int(int16(binary.BigEndian.Uint16(g[pos : pos+2])))
			pos += 2
			y += d
		}
		ys[i] = float64(y)
	}
	out := make([][]ttPoint, 0, nContours)
	startPt := 0
	for _, endPt := range endPts {
		if endPt < startPt || endPt >= numPoints {
			return nil
		}
		pts := make([]ttPoint, 0, endPt-startPt+1)
		for i := startPt; i <= endPt; i++ {
			px, py := xf.apply(xs[i], ys[i])
			pts = append(pts, ttPoint{x: px, y: py, on: flags[i]&0x01 != 0})
		}
		out = append(out, pts)
		startPt = endPt + 1
	}
	return out
}

func (t *ttFont) compositeGlyph(g []byte, xf matrix, depth int, active map[int]bool) [][]ttPoint {
	const (
		flagArgWords    = 0x0001
		flagArgsAreXY   = 0x0002
		flagWeHaveScale = 0x0008
		flagMoreComps   = 0x0020
		flagXYScale     = 0x0040
		flagTwoByTwo    = 0x0080
	)
	pos := 10
	var out [][]ttPoint
	for comp := 0; comp < 64; comp++ {
		if pos+4 > len(g) {
			break
		}
		flags := binary.BigEndian.Uint16(g[pos : pos+2])
		pos += 2
		subGID := int(binary.BigEndian.Uint16(g[pos : pos+2]))
		pos += 2
		var arg1, arg2 float64
		if flags&flagArgWords != 0 {
			if pos+4 > len(g) {
				break
			}
			if flags&flagArgsAreXY != 0 {
				arg1 = float64(int16(binary.BigEndian.Uint16(g[pos : pos+2])))
				arg2 = float64(int16(binary.BigEndian.Uint16(g[pos+2 : pos+4])))
			}
			pos += 4
		} else {
			if pos+2 > len(g) {
				break
			}
			if flags&flagArgsAreXY != 0 {
				arg1 = float64(int8(g[pos]))
				arg2 = float64(int8(g[pos+1]))
			}
			pos += 2
		}
		a, b, c, d := 1.0, 0.0, 0.0, 1.0
		if flags&flagWeHaveScale != 0 {
			if pos+2 > len(g) {
				break
			}
			s := float64(int16(binary.BigEndian.Uint16(g[pos:pos+2]))) / 16384
			a, d = s, s
			pos += 2
		} else if flags&flagXYScale != 0 {
			if pos+4 > len(g) {
				break
			}
			a = float64(int16(binary.BigEndian.Uint16(g[pos:pos+2]))) / 16384
			d = float64(int16(binary.BigEndian.Uint16(g[pos+2:pos+4]))) / 16384
			pos += 4
		} else if flags&flagTwoByTwo != 0 {
			if pos+8 > len(g) {
				break
			}
			a = float64(int16(binary.BigEndian.Uint16(g[pos:pos+2]))) / 16384
			b = float64(int16(binary.BigEndian.Uint16(g[pos+2:pos+4]))) / 16384
			c = float64(int16(binary.BigEndian.Uint16(g[pos+4:pos+6]))) / 16384
			d = float64(int16(binary.BigEndian.Uint16(g[pos+6:pos+8]))) / 16384
			pos += 8
		}
		dx, dy := arg1, arg2
		if flags&flagArgsAreXY == 0 {
			dx, dy = 0, 0 // point-matching args: approximate as origin offset
		}
		compM := matrix{a, b, c, d, dx, dy}
		child := mul(compM, xf)
		out = append(out, t.glyphAt(subGID, child, depth+1, active)...)
		if flags&flagMoreComps == 0 {
			break
		}
	}
	return out
}

// appendTTContours converts contours via Trm (em coordinates, Y up -> device)
// into closed device-path subpaths.
func appendTTContours(p *path, contours [][]ttPoint, trm matrix, upem float64) {
	if upem <= 0 {
		upem = 1000
	}
	xform := func(pt ttPoint) point {
		x, y := trm.apply(pt.x/upem, pt.y/upem)
		return point{x, y}
	}
	for _, c := range contours {
		if len(c) == 0 {
			continue
		}
		// Find a start point: prefer the first on-curve point; if all are off-curve,
		// use the midpoint of the last and first points.
		startIdx := -1
		for i, pt := range c {
			if pt.on {
				startIdx = i
				break
			}
		}
		var start ttPoint
		var seq []ttPoint
		if startIdx >= 0 {
			start = c[startIdx]
			seq = append(seq, c[startIdx+1:]...)
			seq = append(seq, c[:startIdx]...)
		} else {
			last := c[len(c)-1]
			first := c[0]
			start = ttPoint{x: (last.x + first.x) / 2, y: (last.y + first.y) / 2, on: true}
			seq = c
		}
		sp := xform(start)
		p.moveTo(sp.x, sp.y)
		var ctrls []ttPoint
		emitTo := func(end ttPoint) {
			if len(ctrls) == 0 {
				e := xform(end)
				p.lineTo(e.x, e.y)
				return
			}
			for i, ctrl := range ctrls {
				var endPt point
				if i == len(ctrls)-1 {
					endPt = xform(end)
				} else {
					mx := (ctrl.x + ctrls[i+1].x) / 2
					my := (ctrl.y + ctrls[i+1].y) / 2
					endPt = xform(ttPoint{x: mx, y: my})
				}
				cp := xform(ctrl)
				p.quadTo(cp.x, cp.y, endPt.x, endPt.y)
			}
			ctrls = ctrls[:0]
		}
		for _, pt := range seq {
			if pt.on {
				emitTo(pt)
			} else {
				ctrls = append(ctrls, pt)
			}
		}
		emitTo(start)
		p.close()
	}
}
