package raster

import (
	"errors"
	"math"

	"github.com/3th1nk/owl/internal/pdf/font"
)

// cffFont holds embedded Type1C / CIDFontType0C (bare CFF) font data: it
// parses CharStrings, Global/Local Subrs, Charset (glyph names or CID
// mapping), and FDArray/FDSelect for the Type2 outline interpreter.
type cffFont struct {
	data        []byte
	charStrings [][]byte
	gsubrs      [][]byte
	fds         []cffFD
	fdSelect    []int // CID-keyed: FD index per GID; nil means a single FD
	isCID       bool
	gidToCID    []int
	cidToGID    map[int]int
	gidNames    []string
	nameToGID   map[string]int
	runeToGID   map[rune]int
}

type cffFD struct {
	localSubrs [][]byte
}

func be16(b []byte) int { return int(b[0])<<8 | int(b[1]) }

// cffReadIndex reads a CFF INDEX structure and returns its entries and the end position.
func cffReadIndex(data []byte, pos int) ([][]byte, int, bool) {
	if pos < 0 || pos+2 > len(data) {
		return nil, pos, false
	}
	count := be16(data[pos:])
	pos += 2
	if count == 0 {
		return nil, pos, true
	}
	if pos >= len(data) {
		return nil, pos, false
	}
	offSize := int(data[pos])
	pos++
	if offSize < 1 || offSize > 4 {
		return nil, pos, false
	}
	if pos+(count+1)*offSize > len(data) {
		return nil, pos, false
	}
	readOff := func(k int) int {
		base := pos + k*offSize
		v := 0
		for j := 0; j < offSize; j++ {
			v = v<<8 | int(data[base+j])
		}
		return v
	}
	offsets := make([]int, count+1)
	for i := range offsets {
		offsets[i] = readOff(i)
	}
	dataStart := pos + (count+1)*offSize
	items := make([][]byte, count)
	for i := 0; i < count; i++ {
		a := dataStart + offsets[i] - 1
		b := dataStart + offsets[i+1] - 1
		if a < dataStart-1 || b < a || b > len(data) {
			return nil, pos, false
		}
		if a < 0 {
			a = 0
		}
		items[i] = data[a:b]
	}
	end := dataStart + offsets[count] - 1
	if end < dataStart-1 {
		end = dataStart - 1
	}
	if end > len(data) {
		end = len(data)
	}
	return items, end, true
}

// cffParseDict parses a CFF DICT into op -> operand stack (escaped op 12 x is encoded as 1200+x).
func cffParseDict(b []byte) map[int][]float64 {
	out := map[int][]float64{}
	var ops []float64
	i := 0
	for i < len(b) {
		v := int(b[i])
		switch {
		case v <= 21:
			op := v
			i++
			if v == 12 {
				if i >= len(b) {
					return out
				}
				op = 1200 + int(b[i])
				i++
			}
			out[op] = append([]float64(nil), ops...)
			ops = ops[:0]
		case v == 28:
			if i+2 >= len(b) {
				return out
			}
			ops = append(ops, float64(int16(uint16(b[i+1])<<8|uint16(b[i+2]))))
			i += 3
		case v == 29:
			if i+4 >= len(b) {
				return out
			}
			u := uint32(b[i+1])<<24 | uint32(b[i+2])<<16 | uint32(b[i+3])<<8 | uint32(b[i+4])
			ops = append(ops, float64(int32(u)))
			i += 5
		case v == 30:
			i++
			var num []byte
			done := false
			for i < len(b) && !done {
				c := b[i]
				i++
				for _, nib := range []int{int(c >> 4), int(c & 0xf)} {
					switch {
					case nib <= 9:
						num = append(num, byte('0'+nib))
					case nib == 0xa:
						num = append(num, '.')
					case nib == 0xb:
						num = append(num, 'E')
					case nib == 0xc:
						num = append(num, 'E', '-')
					case nib == 0xe:
						num = append(num, '-')
					case nib == 0xf:
						done = true
					}
					if done {
						break
					}
				}
			}
			f, err := parseFloatBytes(num)
			if err != nil {
				f = 0
			}
			ops = append(ops, f)
		case v >= 32 && v <= 246:
			ops = append(ops, float64(v-139))
			i++
		case v >= 247 && v <= 250:
			if i+1 >= len(b) {
				return out
			}
			ops = append(ops, float64((v-247)*256+int(b[i+1])+108))
			i += 2
		case v >= 251 && v <= 254:
			if i+1 >= len(b) {
				return out
			}
			ops = append(ops, float64(-(v-251)*256-int(b[i+1])-108))
			i += 2
		case v == 255:
			if i+4 >= len(b) {
				return out
			}
			u := uint32(b[i+1])<<24 | uint32(b[i+2])<<16 | uint32(b[i+3])<<8 | uint32(b[i+4])
			ops = append(ops, float64(int32(u))/65536)
			i += 5
		default:
			i++
		}
	}
	return out
}

func parseFloatBytes(b []byte) (float64, error) {
	if len(b) == 0 {
		return 0, errors.New("empty")
	}
	s := string(b)
	neg := false
	if s[0] == '-' {
		neg = true
		s = s[1:]
	}
	v := 0.0
	frac := 0.1
	seenDot := false
	exp := 0
	expNeg := false
	i := 0
	for i < len(s) {
		c := s[i]
		if c == '.' && !seenDot {
			seenDot = true
			i++
			continue
		}
		if c == 'E' {
			i++
			if i < len(s) && s[i] == '-' {
				expNeg = true
				i++
			}
			for i < len(s) && s[i] >= '0' && s[i] <= '9' {
				exp = exp*10 + int(s[i]-'0')
				i++
			}
			break
		}
		if c < '0' || c > '9' {
			break
		}
		d := float64(c - '0')
		if seenDot {
			v += d * frac
			frac /= 10
		} else {
			v = v*10 + d
		}
		i++
	}
	if exp > 0 {
		p := math.Pow10(exp)
		if expNeg {
			v /= p
		} else {
			v *= p
		}
	}
	if neg {
		v = -v
	}
	return v, nil
}

func parseCFFCharset(data []byte, off, nGlyphs int) ([]int, bool) {
	out := make([]int, nGlyphs)
	if nGlyphs <= 0 {
		return out, true
	}
	if off <= 2 {
		// Predefined charset: ISOAdobe is GID<->SID identity; Expert approximated as identity.
		for i := 0; i < nGlyphs; i++ {
			out[i] = i
		}
		return out, true
	}
	if off >= len(data) {
		return nil, false
	}
	format := data[off]
	pos := off + 1
	switch format {
	case 0:
		for gid := 1; gid < nGlyphs; gid++ {
			if pos+2 > len(data) {
				return nil, false
			}
			out[gid] = be16(data[pos:])
			pos += 2
		}
	case 1:
		gid := 1
		for gid < nGlyphs {
			if pos+3 > len(data) {
				return nil, false
			}
			first := be16(data[pos:])
			nLeft := int(data[pos+2])
			pos += 3
			for k := 0; k <= nLeft && gid < nGlyphs; k++ {
				out[gid] = first + k
				gid++
			}
		}
	case 2:
		gid := 1
		for gid < nGlyphs {
			if pos+4 > len(data) {
				return nil, false
			}
			first := be16(data[pos:])
			nLeft := be16(data[pos+2:])
			pos += 4
			for k := 0; k <= nLeft && gid < nGlyphs; k++ {
				out[gid] = first + k
				gid++
			}
		}
	default:
		return nil, false
	}
	return out, true
}

func parseCFFFDSelect(data []byte, off, nGlyphs int) []int {
	out := make([]int, nGlyphs)
	if off <= 0 || off >= len(data) {
		return out
	}
	format := data[off]
	pos := off + 1
	switch format {
	case 0:
		for i := 0; i < nGlyphs && pos+i < len(data); i++ {
			out[i] = int(data[pos+i])
		}
	case 3:
		if pos+2 > len(data) {
			return out
		}
		nR := be16(data[pos:])
		pos += 2
		if nR <= 0 || nR > 100000 {
			return out
		}
		type rng struct{ first, fd int }
		ranges := make([]rng, 0, nR+1)
		for i := 0; i < nR; i++ {
			if pos+3 > len(data) {
				return out
			}
			ranges = append(ranges, rng{first: be16(data[pos:]), fd: int(data[pos+2])})
			pos += 3
		}
		if pos+2 > len(data) {
			return out
		}
		sentinel := be16(data[pos:])
		for i, r := range ranges {
			end := sentinel
			if i+1 < len(ranges) {
				end = ranges[i+1].first
			}
			for g := r.first; g < end && g < nGlyphs; g++ {
				if g >= 0 {
					out[g] = r.fd
				}
			}
		}
	}
	return out
}

// parseCFF parses bare CFF font data.
func parseCFF(data []byte) (*cffFont, error) {
	if len(data) < 4 || data[0] != 1 {
		return nil, errors.New("cff: invalid header")
	}
	hdrSize := int(data[2])
	if hdrSize < 4 || hdrSize > len(data) {
		return nil, errors.New("cff: invalid hdrSize")
	}
	pos := hdrSize
	_, pos, ok := cffReadIndex(data, pos) // Name INDEX
	if !ok {
		return nil, errors.New("cff: invalid Name INDEX")
	}
	tops, pos, ok := cffReadIndex(data, pos)
	if !ok || len(tops) == 0 {
		return nil, errors.New("cff: missing Top DICT")
	}
	strs, pos, ok := cffReadIndex(data, pos)
	if !ok {
		return nil, errors.New("cff: invalid String INDEX")
	}
	gsubrs, _, ok := cffReadIndex(data, pos)
	if !ok {
		return nil, errors.New("cff: invalid global subr INDEX")
	}
	top := cffParseDict(tops[0])
	cf := &cffFont{data: data, gsubrs: gsubrs}
	if len(top[1230]) > 0 {
		cf.isCID = true
	}
	csOff := 0
	if v := top[17]; len(v) > 0 {
		csOff = int(v[0])
	}
	if csOff <= 0 || csOff >= len(data) {
		return nil, errors.New("cff: invalid CharStrings offset")
	}
	charStrings, _, ok := cffReadIndex(data, csOff)
	if !ok || len(charStrings) == 0 {
		return nil, errors.New("cff: invalid CharStrings INDEX")
	}
	cf.charStrings = charStrings
	nGlyphs := len(charStrings)
	charsetOff := 0
	if v := top[15]; len(v) > 0 {
		charsetOff = int(v[0])
	}
	gidToSID, ok := parseCFFCharset(data, charsetOff, nGlyphs)
	if !ok {
		return nil, errors.New("cff: invalid charset")
	}
	// Private DICT and local subrs
	parsePrivate := func(size, off int) [][]byte {
		if off <= 0 || size <= 0 || off+size > len(data) {
			return nil
		}
		pd := cffParseDict(data[off : off+size])
		if v := pd[19]; len(v) > 0 {
			so := off + int(v[0])
			if so > 0 && so < len(data) {
				if subrs, _, ok := cffReadIndex(data, so); ok {
					return subrs
				}
			}
		}
		return nil
	}
	privSet := func(dict map[int][]float64) [][]byte {
		if v := dict[18]; len(v) >= 2 {
			return parsePrivate(int(v[0]), int(v[1]))
		}
		return nil
	}
	if cf.isCID {
		cf.gidToCID = gidToSID
		cf.cidToGID = make(map[int]int, nGlyphs)
		for gid, cid := range gidToSID {
			if _, dup := cf.cidToGID[cid]; !dup {
				cf.cidToGID[cid] = gid
			}
		}
		// FDArray
		fdOff := 0
		if v := top[1236]; len(v) > 0 {
			fdOff = int(v[0])
		}
		if fdOff > 0 && fdOff < len(data) {
			if fdDicts, _, ok := cffReadIndex(data, fdOff); ok {
				for _, fdRaw := range fdDicts {
					fd := cffParseDict(fdRaw)
					cf.fds = append(cf.fds, cffFD{localSubrs: privSet(fd)})
				}
			}
		}
		fdSelOff := 0
		if v := top[1237]; len(v) > 0 {
			fdSelOff = int(v[0])
		}
		if fdSelOff > 0 {
			cf.fdSelect = parseCFFFDSelect(data, fdSelOff, nGlyphs)
		}
		return cf, nil
	}
	// Simple CFF: build glyph names and mappings
	cf.fds = append(cf.fds, cffFD{localSubrs: privSet(top)})
	cf.gidNames = make([]string, nGlyphs)
	cf.nameToGID = make(map[string]int, nGlyphs)
	cf.runeToGID = make(map[rune]int, nGlyphs)
	for gid, sid := range gidToSID {
		var name string
		if sid < 391 {
			name = font.CFFStandardString(sid)
		} else if sid-391 >= 0 && sid-391 < len(strs) {
			name = string(strs[sid-391])
		}
		cf.gidNames[gid] = name
		if name == "" {
			continue
		}
		if _, dup := cf.nameToGID[name]; !dup {
			cf.nameToGID[name] = gid
		}
		if r := font.GlyphNameRune(name); r > 0 {
			if _, dup := cf.runeToGID[r]; !dup {
				cf.runeToGID[r] = gid
			}
		}
	}
	return cf, nil
}

func (c *cffFont) glyphByName(name string) int {
	if name == "" {
		return 0
	}
	return c.nameToGID[name]
}

func (c *cffFont) glyphForRune(r rune) int {
	if r <= 0 {
		return 0
	}
	return c.runeToGID[r]
}

func (c *cffFont) glyphByCID(cid int) int {
	if c.cidToGID != nil {
		if gid, ok := c.cidToGID[cid]; ok {
			return gid
		}
		return 0
	}
	return cid
}

func cffSubrBias(n int) int {
	switch {
	case n < 1240:
		return 107
	case n < 33900:
		return 1131
	default:
		return 32768
	}
}

// cffOutline interprets a Type2 charstring and appends its device-space outline
// to out. gtm is the glyph-space (1000 units/em) -> device transform.
func (c *cffFont) cffOutline(gid int, gtm matrix, out *path) {
	if gid < 0 || gid >= len(c.charStrings) {
		return
	}
	b := &cffBuilder{c: c, out: out, gtm: gtm}
	var local [][]byte
	if len(c.fds) > 0 {
		fdIdx := 0
		if c.fdSelect != nil && gid < len(c.fdSelect) {
			fdIdx = c.fdSelect[gid]
		}
		if fdIdx < 0 || fdIdx >= len(c.fds) {
			fdIdx = 0
		}
		local = c.fds[fdIdx].localSubrs
	}
	b.run(c.charStrings[gid], local, 0)
	b.finish()
}

type cffBuilder struct {
	c       *cffFont
	out     *path
	gtm     matrix
	x, y    float64
	stack   []float64
	stems   int
	subOpen bool
	ended   bool
}

func (b *cffBuilder) pop() float64 {
	if len(b.stack) == 0 {
		return 0
	}
	v := b.stack[len(b.stack)-1]
	b.stack = b.stack[:len(b.stack)-1]
	return v
}

func (b *cffBuilder) push(v float64) { b.stack = append(b.stack, v) }

func (b *cffBuilder) moveTo(x, y float64) {
	if b.subOpen && len(*b.out) > 0 {
		(*b.out)[len(*b.out)-1].closed = true
	}
	px, py := b.gtm.apply(x, y)
	b.out.moveTo(px, py)
	b.subOpen = true
}

func (b *cffBuilder) lineTo(x, y float64) {
	px, py := b.gtm.apply(x, y)
	if !b.subOpen {
		b.out.moveTo(px, py)
		b.subOpen = true
		return
	}
	b.out.lineTo(px, py)
}

func (b *cffBuilder) curveTo(x1, y1, x2, y2, x3, y3 float64) {
	p1x, p1y := b.gtm.apply(x1, y1)
	p2x, p2y := b.gtm.apply(x2, y2)
	p3x, p3y := b.gtm.apply(x3, y3)
	if !b.subOpen {
		b.out.moveTo(p1x, p1y)
		b.subOpen = true
	}
	b.out.curveTo(p1x, p1y, p2x, p2y, p3x, p3y)
}

func (b *cffBuilder) rCurve(dx1, dy1, dx2, dy2, dx3, dy3 float64) {
	x1 := b.x + dx1
	y1 := b.y + dy1
	x2 := x1 + dx2
	y2 := y1 + dy2
	x3 := x2 + dx3
	y3 := y2 + dy3
	b.curveTo(x1, y1, x2, y2, x3, y3)
	b.x, b.y = x3, y3
}

func standardEncName(code int) string {
	if code >= 0 && code < 256 {
		return standardEncodingNames[code]
	}
	return ""
}

// drawSeacComponent draws a Type 2 seac base/accent component (offset in glyph space).
func (b *cffBuilder) drawSeacComponent(name string, dx, dy float64) {
	if name == "" || b.c == nil || b.out == nil {
		return
	}
	gid := b.c.glyphByName(name)
	if gid <= 0 {
		return
	}
	gtm := b.gtm
	if dx != 0 || dy != 0 {
		gtm = mul(translate(dx, dy), b.gtm)
	}
	b.c.cffOutline(gid, gtm, b.out)
}

func (b *cffBuilder) finish() {
	if b.subOpen && len(*b.out) > 0 {
		(*b.out)[len(*b.out)-1].closed = true
		b.subOpen = false
	}
}

func (b *cffBuilder) run(code []byte, local [][]byte, depth int) {
	if depth > 16 || b.ended {
		return
	}
	i := 0
	for i < len(code) && !b.ended {
		v := int(code[i])
		i++
		switch v {
		case 1, 3, 18, 23: // hstem/vstem/hstemhm/vstemhm
			b.stems += len(b.stack) >> 1
			b.stack = b.stack[:0]
		case 19, 20: // hintmask/cntrmask
			b.stems += len(b.stack) >> 1
			b.stack = b.stack[:0]
			i += (b.stems + 7) >> 3
			if i > len(code) {
				return
			}
		case 21: // rmoveto
			b.y += b.pop()
			b.x += b.pop()
			b.moveTo(b.x, b.y)
			b.stack = b.stack[:0]
		case 22: // hmoveto
			b.x += b.pop()
			b.moveTo(b.x, b.y)
			b.stack = b.stack[:0]
		case 4: // vmoveto
			b.y += b.pop()
			b.moveTo(b.x, b.y)
			b.stack = b.stack[:0]
		case 5: // rlineto
			for len(b.stack) >= 2 {
				b.x += b.stack[0]
				b.y += b.stack[1]
				b.stack = b.stack[2:]
				b.lineTo(b.x, b.y)
			}
			b.stack = b.stack[:0]
		case 6: // hlineto
			horiz := true
			for len(b.stack) > 0 {
				d := b.stack[0]
				b.stack = b.stack[1:]
				if horiz {
					b.x += d
				} else {
					b.y += d
				}
				b.lineTo(b.x, b.y)
				horiz = !horiz
			}
		case 7: // vlineto
			horiz := false
			for len(b.stack) > 0 {
				d := b.stack[0]
				b.stack = b.stack[1:]
				if horiz {
					b.x += d
				} else {
					b.y += d
				}
				b.lineTo(b.x, b.y)
				horiz = !horiz
			}
		case 8: // rrcurveto
			for len(b.stack) >= 6 {
				dx1, dy1, dx2, dy2, dx3, dy3 := b.stack[0], b.stack[1], b.stack[2], b.stack[3], b.stack[4], b.stack[5]
				b.stack = b.stack[6:]
				b.rCurve(dx1, dy1, dx2, dy2, dx3, dy3)
			}
			b.stack = b.stack[:0]
		case 24: // rcurveline
			for len(b.stack) > 2+6-1 && len(b.stack) >= 8 {
				dx1, dy1, dx2, dy2, dx3, dy3 := b.stack[0], b.stack[1], b.stack[2], b.stack[3], b.stack[4], b.stack[5]
				b.stack = b.stack[6:]
				b.rCurve(dx1, dy1, dx2, dy2, dx3, dy3)
			}
			if len(b.stack) >= 2 {
				b.x += b.stack[0]
				b.y += b.stack[1]
				b.lineTo(b.x, b.y)
			}
			b.stack = b.stack[:0]
		case 25: // rlinecurve
			for len(b.stack) > 6 {
				b.x += b.stack[0]
				b.y += b.stack[1]
				b.stack = b.stack[2:]
				b.lineTo(b.x, b.y)
			}
			if len(b.stack) >= 6 {
				dx1, dy1, dx2, dy2, dx3, dy3 := b.stack[0], b.stack[1], b.stack[2], b.stack[3], b.stack[4], b.stack[5]
				b.rCurve(dx1, dy1, dx2, dy2, dx3, dy3)
			}
			b.stack = b.stack[:0]
		case 26: // vvcurveto
			dx1 := 0.0
			if len(b.stack)%2 == 1 {
				dx1 = b.stack[0]
				b.stack = b.stack[1:]
			}
			for len(b.stack) >= 4 {
				dya, dxb, dyb, dyc := b.stack[0], b.stack[1], b.stack[2], b.stack[3]
				b.stack = b.stack[4:]
				b.rCurve(dx1, dya, dxb, dyb, 0, dyc)
				dx1 = 0
			}
			b.stack = b.stack[:0]
		case 27: // hhcurveto
			dy1 := 0.0
			if len(b.stack)%2 == 1 {
				dy1 = b.stack[0]
				b.stack = b.stack[1:]
			}
			for len(b.stack) >= 4 {
				dxa, dxb, dyb, dxc := b.stack[0], b.stack[1], b.stack[2], b.stack[3]
				b.stack = b.stack[4:]
				b.rCurve(dxa, dy1, dxb, dyb, dxc, 0)
				dy1 = 0
			}
			b.stack = b.stack[:0]
		case 30: // vhcurveto
			args := b.stack
			b.stack = nil
			for len(args) > 0 {
				args = b.vcurve(args)
				if len(args) > 0 {
					args = b.hcurve(args)
				}
			}
		case 31: // hvcurveto
			args := b.stack
			b.stack = nil
			for len(args) > 0 {
				args = b.hcurve(args)
				if len(args) > 0 {
					args = b.vcurve(args)
				}
			}
		case 10: // callsubr
			n := int(b.pop())
			idx := n + cffSubrBias(len(local))
			if idx >= 0 && idx < len(local) {
				b.run(local[idx], local, depth+1)
			}
		case 29: // callgsubr
			n := int(b.pop())
			idx := n + cffSubrBias(len(b.c.gsubrs))
			if idx >= 0 && idx < len(b.c.gsubrs) {
				b.run(b.c.gsubrs[idx], local, depth+1)
			}
		case 11: // return
			return
		case 12:
			if i >= len(code) {
				return
			}
			v2 := int(code[i])
			i++
			b.op12(v2)
		case 14: // endchar
			if len(b.stack) >= 4 {
				// Type 2 legacy seac: adx ady bchar achar (an optional width may precede)
				achar := int(b.pop())
				bchar := int(b.pop())
				ady := b.pop()
				adx := b.pop()
				b.stack = b.stack[:0]
				b.drawSeacComponent(standardEncName(bchar), 0, 0)
				b.drawSeacComponent(standardEncName(achar), adx, ady)
			}
			b.stack = b.stack[:0]
			b.ended = true
			return
		case 28:
			if i+2 <= len(code) {
				val := int16(uint16(code[i])<<8 | uint16(code[i+1]))
				b.push(float64(val))
				i += 2
			}
		default:
			if v >= 32 {
				switch {
				case v <= 246:
					b.push(float64(v - 139))
				case v <= 250:
					if i < len(code) {
						b.push(float64((v-247)*256 + int(code[i]) + 108))
						i++
					}
				case v <= 254:
					if i < len(code) {
						b.push(float64(-(v-251)*256 - int(code[i]) - 108))
						i++
					}
				default:
					if i+4 <= len(code) {
						u := uint32(code[i])<<24 | uint32(code[i+1])<<16 | uint32(code[i+2])<<8 | uint32(code[i+3])
						b.push(float64(int32(u)) / 65536)
						i += 4
					}
				}
			}
		}
	}
}

// vcurve consumes one vhcurveto curve (see Type2 spec; matches fontTools).
func (b *cffBuilder) vcurve(args []float64) []float64 {
	if len(args) < 4 {
		return nil
	}
	dya, dxb, dyb, dxc := args[0], args[1], args[2], args[3]
	args = args[4:]
	dyc := 0.0
	if len(args) == 1 {
		dyc = args[0]
		args = nil
	}
	b.rCurve(0, dya, dxb, dyb, dxc, dyc)
	return args
}

func (b *cffBuilder) hcurve(args []float64) []float64 {
	if len(args) < 4 {
		return nil
	}
	dxa, dxb, dyb, dyc := args[0], args[1], args[2], args[3]
	args = args[4:]
	dxc := 0.0
	if len(args) == 1 {
		dxc = args[0]
		args = nil
	}
	b.rCurve(dxa, 0, dxb, dyb, dxc, dyc)
	return args
}

// op12 handles escaped operators (flex family and a few arithmetic operators).
func (b *cffBuilder) op12(op int) {
	switch op {
	case 34: // hflex
		dx1 := b.shiftStack()
		dx2 := b.shiftStack()
		dy2 := b.shiftStack()
		dx3 := b.shiftStack()
		dx4 := b.shiftStack()
		dx5 := b.shiftStack()
		dx6 := b.shiftStack()
		b.stack = b.stack[:0]
		b.rCurve(dx1, 0, dx2, dy2, dx3, 0)
		b.rCurve(dx4, 0, dx5, -dy2, dx6, 0)
	case 35: // flex
		if len(b.stack) < 13 {
			b.stack = b.stack[:0]
			return
		}
		a := append([]float64(nil), b.stack[:13]...)
		b.stack = b.stack[:0]
		b.rCurve(a[0], a[1], a[2], a[3], a[4], a[5])
		b.rCurve(a[6], a[7], a[8], a[9], a[10], a[11])
	case 36: // hflex1
		if len(b.stack) < 9 {
			b.stack = b.stack[:0]
			return
		}
		a := append([]float64(nil), b.stack[:9]...)
		b.stack = b.stack[:0]
		dy6 := -(a[1] + a[3] + a[7])
		b.rCurve(a[0], a[1], a[2], a[3], a[4], 0)
		b.rCurve(a[5], 0, a[6], a[7], a[8], dy6)
	case 37: // flex1
		if len(b.stack) < 11 {
			b.stack = b.stack[:0]
			return
		}
		a := append([]float64(nil), b.stack[:11]...)
		b.stack = b.stack[:0]
		dx := a[0] + a[2] + a[4] + a[6] + a[8]
		dy := a[1] + a[3] + a[5] + a[7] + a[9]
		var dx6, dy6 float64
		if math.Abs(dx) > math.Abs(dy) {
			dx6, dy6 = a[10], -dy
		} else {
			dx6, dy6 = -dx, a[10]
		}
		b.rCurve(a[0], a[1], a[2], a[3], a[4], a[5])
		b.rCurve(a[6], a[7], a[8], a[9], dx6, dy6)
	case 3: // and
		bb, aa := b.pop(), b.pop()
		if aa != 0 && bb != 0 {
			b.push(1)
		} else {
			b.push(0)
		}
	case 4: // or
		bb, aa := b.pop(), b.pop()
		if aa != 0 || bb != 0 {
			b.push(1)
		} else {
			b.push(0)
		}
	case 5: // not
		if b.pop() == 0 {
			b.push(1)
		} else {
			b.push(0)
		}
	case 9: // abs
		b.push(math.Abs(b.pop()))
	case 10: // add
		bb, aa := b.pop(), b.pop()
		b.push(aa + bb)
	case 11: // sub
		bb, aa := b.pop(), b.pop()
		b.push(aa - bb)
	case 12: // div
		bb, aa := b.pop(), b.pop()
		if bb != 0 {
			b.push(aa / bb)
		} else {
			b.push(0)
		}
	case 14: // neg
		b.push(-b.pop())
	case 15: // eq
		bb, aa := b.pop(), b.pop()
		if aa == bb {
			b.push(1)
		} else {
			b.push(0)
		}
	case 18: // drop
		b.pop()
	case 24: // mul
		bb, aa := b.pop(), b.pop()
		b.push(aa * bb)
	case 26: // sqrt
		b.push(math.Sqrt(math.Abs(b.pop())))
	case 27: // dup
		if len(b.stack) > 0 {
			b.push(b.stack[len(b.stack)-1])
		}
	case 28: // exch
		if len(b.stack) >= 2 {
			n := len(b.stack)
			b.stack[n-1], b.stack[n-2] = b.stack[n-2], b.stack[n-1]
		}
	case 29: // index
		n := int(b.pop())
		if n < 0 {
			n = 0
		}
		if n < len(b.stack) {
			b.push(b.stack[len(b.stack)-1-n])
		} else {
			b.push(0)
		}
	case 30: // roll
		if len(b.stack) >= 2 {
			j := int(b.pop())
			n := int(b.pop())
			if n > 0 && n <= len(b.stack) {
				j %= n
				if j < 0 {
					j += n
				}
				seg := b.stack[len(b.stack)-n:]
				tmp := append([]float64(nil), seg...)
				for k := 0; k < n; k++ {
					seg[(k+j)%n] = tmp[k]
				}
			}
		}
	default:
		// Other arithmetic/storage operators are rare: ignore
	}
}

func (b *cffBuilder) shiftStack() float64 {
	if len(b.stack) == 0 {
		return 0
	}
	v := b.stack[0]
	b.stack = b.stack[1:]
	return v
}
