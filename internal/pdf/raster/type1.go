package raster

import (
	"bytes"
	"errors"

	"github.com/3th1nk/owl/internal/pdf/font"
)

// type1Font is the parse result of an embedded Type 1 font program (/FontFile, PFB/PFA):
// eexec-decrypted CharStrings (indexed by glyph name) and Subrs, used by the
// Type 1 charstring interpreter to draw outlines. Semantics reference fontTools
// psCharStrings and the Type 1 specification (Adobe TN 5015).
type type1Font struct {
	glyphs   map[string][]byte
	subrs    [][]byte
	runeN    map[rune]string
	encoding []string // built-in Type1 Encoding (`dup N /name put`), used by CID Type1
}

// type1Decrypt reverses Type 1 encryption (cipher -> plain).
func type1Decrypt(cipher []byte, key uint16) []byte {
	out := make([]byte, len(cipher))
	r := key
	for i, c := range cipher {
		out[i] = c ^ byte(r>>8)
		r = (uint16(c)+r)*52845 + 22719
	}
	return out
}

// parseType1 parses a Type 1 font program.
func parseType1(data []byte) (*type1Font, error) {
	clearPart, encPart, err := type1Split(data)
	if err != nil {
		return nil, err
	}
	_ = clearPart
	plain := type1Decrypt(encPart, 55665)
	if len(plain) < 4 {
		return nil, errors.New("type1: eexec data too short")
	}
	body := plain[4:]
	lenIV := 4
	if idx := bytes.Index(body, []byte("/lenIV")); idx >= 0 {
		pos := idx + len("/lenIV")
		skipType1Space(body, &pos)
		n, ok := readType1Int(body, &pos)
		if ok {
			lenIV = n
		}
	}
	f := &type1Font{glyphs: map[string][]byte{}, runeN: map[rune]string{}, encoding: parseType1Encoding(clearPart)}
	// Subrs: find dup entries after /Subrs until /CharStrings or a non-dup token.
	if idx := bytes.Index(body, []byte("/Subrs")); idx >= 0 {
		pos := idx + len("/Subrs")
		for pos < len(body) {
			skipType1Space(body, &pos)
			if pos >= len(body) {
				break
			}
			if bytes.HasPrefix(body[pos:], []byte("dup")) {
				pos += 3
				skipType1Space(body, &pos)
				subIdx, ok1 := readType1Int(body, &pos)
				skipType1Space(body, &pos)
				n, ok2 := readType1Int(body, &pos)
				if !ok1 || !ok2 || n < 0 || n > 1<<24 {
					break
				}
				raw, ok := readType1RD(body, &pos, n)
				if !ok {
					break
				}
				dec := type1Decrypt(raw, 4330)
				if lenIV > 0 {
					if lenIV >= len(dec) {
						dec = nil
					} else {
						dec = dec[lenIV:]
					}
				}
				for len(f.subrs) <= subIdx {
					f.subrs = append(f.subrs, nil)
				}
				f.subrs[subIdx] = dec
				// skip NP
				skipType1Space(body, &pos)
				if bytes.HasPrefix(body[pos:], []byte("NP")) {
					pos += 2
				}
				continue
			}
			if bytes.HasPrefix(body[pos:], []byte("/CharStrings")) {
				break
			}
			// skip unexpected tokens
			pos++
		}
	}
	// CharStrings: /name <len> RD <bytes> ND sequence after /CharStrings
	if idx := bytes.Index(body, []byte("/CharStrings")); idx >= 0 {
		pos := idx + len("/CharStrings")
		for pos < len(body) {
			skipType1Space(body, &pos)
			if pos >= len(body) {
				break
			}
			if body[pos] != '/' {
				// skip dict/dup/begin/number tokens; end terminates the dictionary
				start := pos
				for pos < len(body) && !isType1Delim(body[pos]) {
					pos++
				}
				if pos == start {
					pos++
					continue
				}
				if string(body[start:pos]) == "end" && len(f.glyphs) > 0 {
					break
				}
				continue
			}
			pos++
			start := pos
			for pos < len(body) && !isType1Delim(body[pos]) {
				pos++
			}
			name := string(body[start:pos])
			skipType1Space(body, &pos)
			n, ok := readType1Int(body, &pos)
			if !ok || n < 0 || n > 1<<24 {
				break
			}
			raw, ok := readType1RD(body, &pos, n)
			if !ok {
				break
			}
			dec := type1Decrypt(raw, 4330)
			if lenIV > 0 {
				if lenIV >= len(dec) {
					dec = nil
				} else {
					dec = dec[lenIV:]
				}
			}
			if name != "" && name != ".notdef" {
				f.glyphs[name] = dec
			}
			skipType1Space(body, &pos)
			if bytes.HasPrefix(body[pos:], []byte("ND")) {
				pos += 2
			}
		}
	}
	if len(f.glyphs) == 0 {
		return nil, errors.New("type1: no CharStrings")
	}
	for name := range f.glyphs {
		if r := font.GlyphNameRune(name); r > 0 {
			if _, dup := f.runeN[r]; !dup {
				f.runeN[r] = name
			}
		}
	}
	return f, nil
}

// type1Split splits a PFB or PFA/raw PS font program into clear-text and eexec-encrypted parts.
func type1Split(data []byte) (clearPart, encPart []byte, err error) {
	if len(data) >= 2 && data[0] == 0x80 && data[1] == 0x01 {
		// PFB segment format
		pos := 0
		for pos+6 <= len(data) {
			if data[pos] != 0x80 {
				break
			}
			typ := data[pos+1]
			n := int(uint32(data[pos+2]) | uint32(data[pos+3])<<8 | uint32(data[pos+4])<<16 | uint32(data[pos+5])<<24)
			pos += 6
			if n < 0 || pos+n > len(data) {
				n = len(data) - pos
			}
			seg := data[pos : pos+n]
			switch typ {
			case 1:
				clearPart = append(clearPart, seg...)
			case 2:
				encPart = append(encPart, seg...)
			}
			pos += n
			if typ == 3 {
				break
			}
		}
		if len(encPart) == 0 {
			return nil, nil, errors.New("type1: PFB has no encrypted segment")
		}
		return clearPart, encPart, nil
	}
	idx := bytes.Index(data, []byte("eexec"))
	if idx < 0 {
		return nil, nil, errors.New("type1: eexec not found")
	}
	clearPart = data[:idx]
	rest := data[idx+len("eexec"):]
	i := 0
	for i < len(rest) && (rest[i] == ' ' || rest[i] == '\t' || rest[i] == '\r' || rest[i] == '\n') {
		i++
	}
	rest = rest[i:]
	// Detect ASCII hex (first non-space byte is a hex digit and many hex digits follow)
	if len(rest) >= 2 {
		if _, ok := hexVal(rest[0]); ok {
			if _, ok2 := hexVal(rest[1]); ok2 {
				var out []byte
				hi := -1
				for _, c := range rest {
					if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
						continue
					}
					v, ok := hexVal(c)
					if !ok {
						break
					}
					if hi < 0 {
						hi = v
					} else {
						out = append(out, byte(hi<<4|v))
						hi = -1
					}
				}
				if len(out) > 0 {
					return clearPart, out, nil
				}
			}
		}
	}
	// Binary eexec: truncate before cleartomark (if present)
	end := bytes.Index(rest, []byte("cleartomark"))
	if end < 0 {
		end = len(rest)
	}
	return clearPart, rest[:end], nil
}

func skipType1Space(b []byte, pos *int) {
	for *pos < len(b) {
		c := b[*pos]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == 0 {
			*pos++
			continue
		}
		return
	}
}

func isType1Delim(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == '/' || c == '(' || c == ')' || c == '<' || c == '>' || c == '[' || c == ']' || c == '{' || c == '}'
}

func readType1Int(b []byte, pos *int) (int, bool) {
	start := *pos
	neg := false
	if *pos < len(b) && b[*pos] == '-' {
		neg = true
		*pos++
	}
	v := 0
	digits := 0
	for *pos < len(b) && b[*pos] >= '0' && b[*pos] <= '9' {
		v = v*10 + int(b[*pos]-'0')
		*pos++
		digits++
	}
	if digits == 0 {
		*pos = start
		return 0, false
	}
	if neg {
		v = -v
	}
	return v, true
}

// readType1RD parses "RD"/"-|"/"|-" and the binary data that follows.
func readType1RD(b []byte, pos *int, n int) ([]byte, bool) {
	skipType1Space(b, pos)
	if *pos+2 > len(b) {
		return nil, false
	}
	kw := string(b[*pos : *pos+2])
	if kw != "RD" && kw != "-|" && kw != "|-" {
		return nil, false
	}
	*pos += 2
	// One whitespace byte after the keyword (spec: one space after RD; data starts at the next byte)
	if *pos < len(b) && (b[*pos] == ' ' || b[*pos] == '\t' || b[*pos] == '\r' || b[*pos] == '\n') {
		*pos++
	}
	if *pos+n > len(b) {
		n = len(b) - *pos
	}
	if n < 0 {
		return nil, false
	}
	data := b[*pos : *pos+n]
	*pos += n
	return data, true
}

// parseType1Encoding parses the built-in Encoding array from the Type1 clear text
// (`dup <code> /<name> put`); returns nil if there is no explicit array.
func parseType1Encoding(clear []byte) []string {
	idx := bytes.Index(clear, []byte("/Encoding"))
	if idx < 0 {
		return nil
	}
	rest := clear[idx+len("/Encoding"):]
	var enc []string
	for pos := 0; pos < len(rest); {
		i := bytes.Index(rest[pos:], []byte("dup"))
		if i < 0 {
			break
		}
		pos += i + 3
		// Ensure a token boundary (preceded by whitespace or start of line)
		skipType1Space(rest, &pos)
		code, ok := readType1Int(rest, &pos)
		if !ok {
			continue
		}
		skipType1Space(rest, &pos)
		if pos >= len(rest) || rest[pos] != '/' {
			continue
		}
		pos++
		start := pos
		for pos < len(rest) && !isType1Delim(rest[pos]) {
			pos++
		}
		if pos == start || code < 0 || code >= 256 {
			continue
		}
		if enc == nil {
			enc = make([]string, 256)
		}
		enc[code] = string(rest[start:pos])
	}
	return enc
}

// glyphForCID returns the glyph name for the CID's built-in Type1 encoding slot.
func (t *type1Font) glyphForCID(cid int) string {
	if t.encoding != nil && cid >= 0 && cid < len(t.encoding) {
		return t.encoding[cid]
	}
	return ""
}

// type1GlyphForCode chooses a glyph name from the PDF encoding (Differences name or Unicode).
func (t *type1Font) glyphForCode(diffName string, r rune) string {
	if diffName != "" {
		if _, ok := t.glyphs[diffName]; ok {
			return diffName
		}
	}
	if r > 0 {
		if name, ok := t.runeN[r]; ok {
			return name
		}
		// Use the character itself as the glyph name (most simple fonts: A/B/a, etc.)
		s := string(r)
		if _, ok := t.glyphs[s]; ok {
			return s
		}
	}
	return ""
}

// outline interprets a Type 1 charstring and appends outlines to out.
func (t *type1Font) outline(name string, gtm matrix, out *path) {
	code, ok := t.glyphs[name]
	if !ok || len(code) == 0 {
		return
	}
	b := &t1Builder{t: t, out: out, gtm: gtm}
	b.run(code, 0)
	b.finish()
}

type t1Builder struct {
	t              *type1Font
	out            *path
	gtm            matrix
	x, y           float64
	sbx            float64
	startX, startY float64
	stack          []float64
	subOpen        bool
	started        bool
	ended          bool
	flexing        bool
}

func (b *t1Builder) push(v float64) { b.stack = append(b.stack, v) }

func (b *t1Builder) pop() float64 {
	if len(b.stack) == 0 {
		return 0
	}
	v := b.stack[len(b.stack)-1]
	b.stack = b.stack[:len(b.stack)-1]
	return v
}

func (b *t1Builder) moveTo(x, y float64) {
	if b.subOpen && len(*b.out) > 0 {
		(*b.out)[len(*b.out)-1].closed = true
	}
	px, py := b.gtm.apply(x, y)
	b.out.moveTo(px, py)
	b.subOpen = true
	b.started = true
	b.startX, b.startY = x, y
}

func (b *t1Builder) ensureStart() {
	if !b.subOpen {
		b.moveTo(b.x, b.y)
	}
}

func (b *t1Builder) lineTo(x, y float64) {
	b.ensureStart()
	px, py := b.gtm.apply(x, y)
	b.out.lineTo(px, py)
}

func (b *t1Builder) curveTo(x1, y1, x2, y2, x3, y3 float64) {
	b.ensureStart()
	p1x, p1y := b.gtm.apply(x1, y1)
	p2x, p2y := b.gtm.apply(x2, y2)
	p3x, p3y := b.gtm.apply(x3, y3)
	b.out.curveTo(p1x, p1y, p2x, p2y, p3x, p3y)
}

func (b *t1Builder) rCurve(dx1, dy1, dx2, dy2, dx3, dy3 float64) {
	x1 := b.x + dx1
	y1 := b.y + dy1
	x2 := x1 + dx2
	y2 := y1 + dy2
	x3 := x2 + dx3
	y3 := y2 + dy3
	b.curveTo(x1, y1, x2, y2, x3, y3)
	b.x, b.y = x3, y3
}

func (b *t1Builder) close() {
	if b.subOpen && len(*b.out) > 0 {
		(*b.out)[len(*b.out)-1].closed = true
	}
	b.subOpen = false
}

func (b *t1Builder) finish() {
	b.close()
}

func (b *t1Builder) run(code []byte, depth int) {
	if depth > 16 || b.ended {
		return
	}
	i := 0
	for i < len(code) && !b.ended {
		v := int(code[i])
		i++
		switch v {
		case 1, 3: // hstem/vstem
			b.stack = b.stack[:0]
		case 4: // vmoveto
			if b.flexing {
				b.push(0)
				break
			}
			b.y += b.pop()
			b.moveTo(b.x, b.y)
			b.stack = b.stack[:0]
		case 21: // rmoveto
			if b.flexing {
				break
			}
			dy := b.pop()
			dx := b.pop()
			b.x += dx
			b.y += dy
			b.moveTo(b.x, b.y)
			b.stack = b.stack[:0]
		case 22: // hmoveto
			if b.flexing {
				b.push(0)
				break
			}
			b.x += b.pop()
			b.moveTo(b.x, b.y)
			b.stack = b.stack[:0]
		case 5: // rlineto
			for len(b.stack) >= 2 {
				dx, dy := b.stack[0], b.stack[1]
				b.stack = b.stack[2:]
				b.x += dx
				b.y += dy
				b.lineTo(b.x, b.y)
			}
			b.stack = b.stack[:0]
		case 6: // hlineto
			for len(b.stack) > 0 {
				dx := b.stack[0]
				b.stack = b.stack[1:]
				b.x += dx
				b.lineTo(b.x, b.y)
			}
		case 7: // vlineto
			for len(b.stack) > 0 {
				dy := b.stack[0]
				b.stack = b.stack[1:]
				b.y += dy
				b.lineTo(b.x, b.y)
			}
		case 8: // rrcurveto
			for len(b.stack) >= 6 {
				dx1, dy1, dx2, dy2, dx3, dy3 := b.stack[0], b.stack[1], b.stack[2], b.stack[3], b.stack[4], b.stack[5]
				b.stack = b.stack[6:]
				b.rCurve(dx1, dy1, dx2, dy2, dx3, dy3)
			}
			b.stack = b.stack[:0]
		case 9: // closepath
			b.close()
			b.x, b.y = b.startX, b.startY
		case 10: // callsubr
			idx := int(b.pop())
			if idx >= 0 && idx < len(b.t.subrs) {
				b.run(b.t.subrs[idx], depth+1)
			}
		case 11: // return
			return
		case 13: // hsbw
			wx := b.pop()
			sbx := b.pop()
			_ = wx
			b.sbx = sbx
			b.x = sbx
			b.y = 0
			b.startX, b.startY = b.x, b.y
			b.subOpen = false
			b.started = false
			b.stack = b.stack[:0]
		case 14: // endchar
			b.stack = b.stack[:0]
			b.ended = true
			return
		case 30: // vhcurveto
			args := b.stack
			b.stack = nil
			for len(args) >= 4 {
				// Same curve expansion as Type2 (Type1 uses fixed 4 args/group)
				dya, dxb, dyb, dxc := args[0], args[1], args[2], args[3]
				args = args[4:]
				b.rCurve(0, dya, dxb, dyb, dxc, 0)
				if len(args) >= 4 {
					dxa, dxb2, dyb2, dyc := args[0], args[1], args[2], args[3]
					args = args[4:]
					b.rCurve(dxa, 0, dxb2, dyb2, 0, dyc)
				}
			}
		case 31: // hvcurveto
			args := b.stack
			b.stack = nil
			for len(args) >= 4 {
				dxa, dxb, dyb, dyc := args[0], args[1], args[2], args[3]
				args = args[4:]
				b.rCurve(dxa, 0, dxb, dyb, 0, dyc)
				if len(args) >= 4 {
					dya, dxb2, dyb2, dxc := args[0], args[1], args[2], args[3]
					args = args[4:]
					b.rCurve(0, dya, dxb2, dyb2, dxc, 0)
				}
			}
		case 12:
			if i >= len(code) {
				return
			}
			op := int(code[i])
			i++
			b.op12(op, depth)
		case 28:
			// Type2 short integer: should not occur in Type1; parsed tolerantly
			if i+2 <= len(code) {
				b.push(float64(int16(uint16(code[i])<<8 | uint16(code[i+1]))))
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
						b.push(float64(int32(u)))
						i += 4
					}
				}
			} else {
				b.stack = b.stack[:0]
			}
		}
	}
}

func (b *t1Builder) op12(op int, depth int) {
	switch op {
	case 0, 1, 2: // dotsection / vstem3 / hstem3
		b.stack = b.stack[:0]
	case 6: // seac: base + accent composition (StandardEncoding component names)
		achar := int(b.pop())
		bchar := int(b.pop())
		ady := b.pop()
		adx := b.pop()
		asb := b.pop()
		b.stack = b.stack[:0]
		if depth > 8 || b.t == nil || b.out == nil {
			return
		}
		sub := func(name string, gtm matrix, sbx float64) {
			if name == "" {
				return
			}
			code, ok := b.t.glyphs[name]
			if !ok || len(code) == 0 {
				return
			}
			cb := &t1Builder{t: b.t, out: b.out, gtm: gtm, sbx: sbx}
			cb.run(code, depth+1)
			cb.finish()
		}
		baseName := ""
		if bchar >= 0 && bchar < 256 {
			baseName = standardEncodingNames[bchar]
		}
		if baseName != "" {
			sub(baseName, b.gtm, 0)
		}
		accName := ""
		if achar >= 0 && achar < 256 {
			accName = standardEncodingNames[achar]
		}
		if accName != "" {
			dx := adx + b.sbx - asb
			sub(accName, mul(translate(dx, ady), b.gtm), 0)
		}
	case 7: // sbw
		b.stack = b.stack[:0]
	case 12: // div
		bb, aa := b.pop(), b.pop()
		if bb != 0 {
			b.push(aa / bb)
		} else {
			b.push(0)
		}
	case 16: // callothersubr
		subrIdx := int(b.pop())
		nArgs := int(b.pop())
		if subrIdx == 0 && nArgs == 3 {
			// Type1 flex: two rrcurveto
			finaly := b.pop()
			finalx := b.pop()
			_ = b.pop() // flex height
			p3y, p3x := b.pop(), b.pop()
			bcp4y, bcp4x := b.pop(), b.pop()
			bcp3y, bcp3x := b.pop(), b.pop()
			p2y, p2x := b.pop(), b.pop()
			bcp2y, bcp2x := b.pop(), b.pop()
			bcp1y, bcp1x := b.pop(), b.pop()
			rpy, rpx := b.pop(), b.pop()
			b.rCurve(bcp1x+rpx, bcp1y+rpy, bcp2x, bcp2y, p2x, p2y)
			b.rCurve(bcp3x, bcp3y, bcp4x, bcp4y, p3x, p3y)
			b.push(finalx)
			b.push(finaly)
		} else if subrIdx == 1 && nArgs == 0 {
			b.flexing = true
		}
	case 17: // pop: flex results remain on the stack for setcurrentpoint to consume
	case 33: // setcurrentpoint
		y := b.pop()
		x := b.pop()
		b.x, b.y = x, y
		b.stack = b.stack[:0]
	default:
		// Unknown escape operator: clear the stack (tolerant)
		b.stack = b.stack[:0]
	}
}
