package raster

import (
	"math"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// contentLexer is the content stream lexer for rendering: supports numbers,
// names, strings, arrays, dictionaries and inline images (BI...ID...EI).
type contentLexer struct {
	src []byte
	pos int
}

func isPDFSpace(c byte) bool {
	return c == 0 || c == 9 || c == 10 || c == 12 || c == 13 || c == 32
}

func isPDFDelim(c byte) bool {
	switch c {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}

func isRegular(c byte) bool { return !isPDFSpace(c) && !isPDFDelim(c) }

func (l *contentLexer) skipSpace() {
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		if isPDFSpace(c) {
			l.pos++
			continue
		}
		if c == '%' {
			for l.pos < len(l.src) && l.src[l.pos] != '\n' && l.src[l.pos] != '\r' {
				l.pos++
			}
			continue
		}
		return
	}
}

func (l *contentLexer) readRegular() string {
	start := l.pos
	for l.pos < len(l.src) && isRegular(l.src[l.pos]) {
		l.pos++
	}
	return string(l.src[start:l.pos])
}

// parseNumberToken parses one operand or keyword token.
func (l *contentLexer) parseNumberToken() (syntax.Object, bool, bool) {
	start := l.pos
	tok := l.readRegular()
	if tok == "" {
		return nil, false, false
	}
	switch tok {
	case "true":
		return true, true, true
	case "false":
		return false, true, true
	case "null":
		return nil, true, true
	}
	if f, err := strconv.ParseFloat(tok, 64); err == nil && startedNumeric(l.src[start]) {
		if f == math.Trunc(f) && !strings.ContainsAny(tok, ".eE") {
			return syntax.Int(int64(f)), true, true
		}
		return syntax.Real(f), true, true
	}
	return nil, false, true // keyword (non-numeric)
}

func startedNumeric(c byte) bool {
	return c == '+' || c == '-' || c == '.' || (c >= '0' && c <= '9')
}

// parseObject parses one operand (name/string/array/dictionary/number/boolean).
func (l *contentLexer) parseObject() (syntax.Object, bool) {
	l.skipSpace()
	if l.pos >= len(l.src) {
		return nil, false
	}
	switch c := l.src[l.pos]; c {
	case '/':
		l.pos++
		var b strings.Builder
		for l.pos < len(l.src) && isRegular(l.src[l.pos]) {
			ch := l.src[l.pos]
			if ch == '#' && l.pos+2 < len(l.src) {
				if hi, ok1 := hexVal(l.src[l.pos+1]); ok1 {
					if lo, ok2 := hexVal(l.src[l.pos+2]); ok2 {
						b.WriteByte(byte(hi<<4 | lo))
						l.pos += 3
						continue
					}
				}
			}
			b.WriteByte(ch)
			l.pos++
		}
		return syntax.Name(b.String()), true
	case '(':
		return l.parseLiteralString(), true
	case '<':
		if l.pos+1 < len(l.src) && l.src[l.pos+1] == '<' {
			return l.parseDict(), true
		}
		return l.parseHexString(), true
	case '[':
		return l.parseArray(), true
	default:
		obj, ok, _ := l.parseNumberToken()
		return obj, ok
	}
}

func (l *contentLexer) parseLiteralString() syntax.String {
	l.pos++ // '('
	depth := 1
	var buf []byte
	for l.pos < len(l.src) {
		ch := l.src[l.pos]
		if ch == '\\' {
			l.pos++
			if l.pos >= len(l.src) {
				break
			}
			e := l.src[l.pos]
			switch e {
			case 'n':
				buf = append(buf, '\n')
			case 'r':
				buf = append(buf, '\r')
			case 't':
				buf = append(buf, '\t')
			case 'b':
				buf = append(buf, 8)
			case 'f':
				buf = append(buf, 12)
			case '(', ')', '\\':
				buf = append(buf, e)
			case '\r':
				if l.pos+1 < len(l.src) && l.src[l.pos+1] == '\n' {
					l.pos++
				}
			case '\n':
			default:
				if e >= '0' && e <= '7' {
					v := int(e - '0')
					n := 1
					for n < 3 && l.pos+1 < len(l.src) && l.src[l.pos+1] >= '0' && l.src[l.pos+1] <= '7' {
						l.pos++
						v = v*8 + int(l.src[l.pos]-'0')
						n++
					}
					buf = append(buf, byte(v&0xFF))
				} else {
					buf = append(buf, e)
				}
			}
			l.pos++
			continue
		}
		if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth == 0 {
				l.pos++
				return syntax.String(buf)
			}
		}
		buf = append(buf, ch)
		l.pos++
	}
	return syntax.String(buf)
}

func (l *contentLexer) parseHexString() syntax.String {
	l.pos++ // '<'
	var out []byte
	hi := -1
	for l.pos < len(l.src) {
		c := l.src[l.pos]
		l.pos++
		if c == '>' {
			break
		}
		v, ok := hexVal(c)
		if !ok {
			continue
		}
		if hi < 0 {
			hi = v
		} else {
			out = append(out, byte(hi<<4|v))
			hi = -1
		}
	}
	if hi >= 0 {
		out = append(out, byte(hi<<4))
	}
	return syntax.String(out)
}

func hexVal(c byte) (int, bool) {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0'), true
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10, true
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10, true
	}
	return 0, false
}

func (l *contentLexer) parseArray() syntax.Object {
	l.pos++ // '['
	arr := syntax.Array{}
	for {
		l.skipSpace()
		if l.pos >= len(l.src) {
			return arr
		}
		if l.src[l.pos] == ']' {
			l.pos++
			return arr
		}
		start := l.pos
		v, ok := l.parseObject()
		if ok {
			arr = append(arr, v)
			continue
		}
		// Non-numeric tokens (keywords) are not array operands: skip to advance
		if l.pos == start {
			l.pos++
		}
	}
}

func (l *contentLexer) parseDict() *syntax.Dict {
	l.pos += 2 // '<<'
	dict := syntax.NewDict()
	for {
		l.skipSpace()
		if l.pos >= len(l.src) {
			return dict
		}
		if l.src[l.pos] == '>' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '>' {
			l.pos += 2
			return dict
		}
		start := l.pos
		keyObj, ok := l.parseObject()
		if !ok {
			if l.pos == start {
				l.pos++
			}
			continue
		}
		key := nameOf(keyObj)
		l.skipSpace()
		if l.pos >= len(l.src) || (l.src[l.pos] == '>' && l.pos+1 < len(l.src) && l.src[l.pos+1] == '>') {
			continue
		}
		iterStart := l.pos
		val, ok := l.parseObject()
		if !ok {
			l.skipSpace()
			if l.pos < len(l.src) {
				if isRegular(l.src[l.pos]) {
					l.readRegular()
				} else {
					l.pos++
				}
			}
			if l.pos == iterStart {
				l.pos++
			}
			continue
		}
		if key != "" {
			dict.Set(key, val)
		}
	}
}

// runContent interprets the content stream and draws onto the canvas.
func (r *renderer) runContent(content []byte, res *resources) error {
	l := &contentLexer{src: content}
	var operands []syntax.Object
	for {
		if r.ctx != nil && r.ctx.Err() != nil {
			return r.ctx.Err()
		}
		l.skipSpace()
		if l.pos >= len(l.src) {
			return nil
		}
		c := l.src[l.pos]
		isOp := false
		op := ""
		var obj syntax.Object
		okObj := false
		switch {
		case c == '/' || c == '(' || c == '[' || c == '<':
			obj, okObj = l.parseObject()
		case startedNumeric(c):
			// Numbers may start with +/-/.; if what follows is not numeric (e.g. a lone '+'), skip
			obj, okObj, _ = l.parseNumberToken()
		case isRegular(c):
			start := l.pos
			tok := l.readRegular()
			if tok == "" {
				// Should not happen (isRegular is non-empty)
				l.pos = start + 1
				continue
			}
			if f, err := strconv.ParseFloat(tok, 64); err == nil && startedNumeric(tok[0]) {
				if f == math.Trunc(f) && !strings.ContainsAny(tok, ".eE") {
					obj, okObj = syntax.Int(int64(f)), true
				} else {
					obj, okObj = syntax.Real(f), true
				}
			} else if tok == "true" || tok == "false" {
				obj, okObj = tok == "true", true
			} else if tok == "null" {
				obj, okObj = nil, true
			} else {
				isOp, op = true, tok
			}
		default:
			l.pos++
			continue
		}
		if isOp {
			r.ops++
			if r.ops > 2_000_000 {
				return errTooManyOps
			}
			if op == "BI" {
				dict, data, ok := l.parseInlineImage()
				if ok {
					r.execInlineImage(dict, data)
				}
				operands = operands[:0]
				continue
			}
			r.exec(op, operands, res)
			operands = operands[:0]
			continue
		}
		if okObj {
			if len(operands) < 100000 {
				operands = append(operands, obj)
			}
		} else if l.pos < len(l.src) && isPDFDelim(l.src[l.pos]) {
			l.pos++
		}
	}
}

// parseInlineImage parses BI ... ID <binary> EI.
func (l *contentLexer) parseInlineImage() (*syntax.Dict, []byte, bool) {
	dict := syntax.NewDict()
	for {
		l.skipSpace()
		if l.pos >= len(l.src) {
			return nil, nil, false
		}
		if l.src[l.pos] == '/' {
			keyObj, ok := l.parseObject()
			if !ok {
				return nil, nil, false
			}
			key := nameOf(keyObj)
			l.skipSpace()
			val, ok := l.parseInlineValue()
			if !ok {
				// Missing value: try to continue (stop at the ID keyword)
				if l.pos < len(l.src) && isRegular(l.src[l.pos]) {
					start := l.pos
					tok := l.readRegular()
					if tok == "ID" {
						l.consumeID()
						goto found
					}
					if l.pos == start {
						l.pos++
					}
					continue
				}
				continue
			}
			dict.Set(canonicalInlineKey(key), val)
			continue
		}
		if isRegular(l.src[l.pos]) {
			tok := l.readRegular()
			if tok == "ID" {
				l.consumeID()
				goto found
			}
			if tok == "" {
				l.pos++
			}
			continue
		}
		l.pos++
	}
found:
	dataStart := l.pos
	pos, dataEnd := l.findInlineImageEnd(dict, dataStart)
	l.pos = pos
	if dataEnd < dataStart {
		dataEnd = dataStart
	}
	if dataEnd > len(l.src) {
		dataEnd = len(l.src)
	}
	return dict, l.src[dataStart:dataEnd], true
}

func (l *contentLexer) consumeID() {
	if l.pos < len(l.src) && isPDFSpace(l.src[l.pos]) {
		c := l.src[l.pos]
		l.pos++
		if c == '\r' && l.pos < len(l.src) && l.src[l.pos] == '\n' {
			l.pos++
		}
	}
}

func (l *contentLexer) parseInlineValue() (syntax.Object, bool) {
	l.skipSpace()
	if l.pos >= len(l.src) {
		return nil, false
	}
	c := l.src[l.pos]
	if c == '/' || c == '(' || c == '[' || c == '<' {
		return l.parseObject()
	}
	if startedNumeric(c) {
		v, ok, _ := l.parseNumberToken()
		return v, ok
	}
	if isRegular(c) {
		start := l.pos
		tok := l.readRegular()
		switch tok {
		case "true":
			return true, true
		case "false":
			return false, true
		case "null":
			return nil, true
		}
		l.pos = start
		return nil, false
	}
	return nil, false
}

func canonicalInlineKey(k string) string {
	switch k {
	case "W", "Width":
		return "Width"
	case "H", "Height":
		return "Height"
	case "BPC", "BitsPerComponent":
		return "BitsPerComponent"
	case "CS", "ColorSpace":
		return "ColorSpace"
	case "F", "Filter":
		return "Filter"
	case "DP", "DecodeParms":
		return "DecodeParms"
	case "IM", "ImageMask":
		return "ImageMask"
	case "D", "Decode":
		return "Decode"
	case "I", "Interpolate":
		return "Interpolate"
	case "L", "Length":
		return "Length"
	}
	return k
}

// findInlineImageEnd computes the data end position and the position after EI from the image dictionary.
func (l *contentLexer) findInlineImageEnd(dict *syntax.Dict, start int) (pos, dataEnd int) {
	w := int(intOf(dict.Get("Width")))
	h := int(intOf(dict.Get("Height")))
	bpc := int(intOf(dict.Get("BitsPerComponent")))
	if bpc == 0 {
		bpc = 8
	}
	isMask := false
	if truthy(dict.Get("ImageMask")) {
		isMask = true
	}
	filters := inlineFilters(dict)
	hasFilter := len(filters) > 0
	// No filter: the length can be computed exactly.
	if !hasFilter && w > 0 && h > 0 {
		comps := 1
		if !isMask {
			if csObj := dict.Get("ColorSpace"); csObj != nil {
				// Parsing the color space needs a renderer; use a lightweight check here: array Indexed=1, name RGB=3/CMYK=4
				comps = inlineComps(csObj)
			}
			if comps <= 0 {
				comps = 1
			}
		} else {
			bpc = 1
		}
		rowBytes := (w*comps*bpc + 7) / 8
		end := start + rowBytes*h
		if end > len(l.src) {
			end = len(l.src)
		}
		p := end
		for p < len(l.src) && isPDFSpace(l.src[p]) {
			p++
		}
		if p+1 < len(l.src) && l.src[p] == 'E' && l.src[p+1] == 'I' {
			return p + 2, end
		}
		return end, end
	}
	// DCT: find JPEG EOI (FF D9).
	if len(filters) > 0 && (filters[0] == "DCTDecode" || filters[0] == "DCT") {
		for i := start; i+1 < len(l.src); i++ {
			if l.src[i] == 0xFF && l.src[i+1] == 0xD9 {
				dataEnd = i + 2
				p := dataEnd
				for p < len(l.src) && isPDFSpace(l.src[p]) {
					p++
				}
				if p+1 < len(l.src) && l.src[p] == 'E' && l.src[p+1] == 'I' {
					return p + 2, dataEnd
				}
				// Without EI, truncate at EOI as well
				return dataEnd, dataEnd
			}
		}
	}
	// Generic: scan whitespace-delimited EI candidates and validate each by attempting to decode.
	lastE, lastEnd := -1, -1
	attempts := 0
	for i := start + 1; i+1 < len(l.src); i++ {
		if l.src[i] != 'E' || l.src[i+1] != 'I' {
			continue
		}
		if !isPDFSpace(l.src[i-1]) {
			continue
		}
		if i+2 < len(l.src) && !isPDFSpace(l.src[i+2]) && !isRegular(l.src[i+2]) {
			continue
		}
		candEnd := i
		for candEnd > start && isPDFSpace(l.src[candEnd-1]) {
			candEnd--
		}
		lastE, lastEnd = i, candEnd
		if attempts < 4 {
			attempts++
			dec := syntax.DecodeFilterData(l.src[start:candEnd], dict, nil, syntax.DefaultLimits())
			if len(dec) > 0 {
				return i + 2, candEnd
			}
		}
	}
	if lastE >= 0 {
		return lastE + 2, lastEnd
	}
	return len(l.src), len(l.src)
}

func inlineFilters(dict *syntax.Dict) []string {
	switch f := dict.Get("Filter").(type) {
	case syntax.Name:
		return []string{string(f)}
	case syntax.Array:
		var out []string
		for _, item := range f {
			if n, ok := item.(syntax.Name); ok {
				out = append(out, string(n))
			}
		}
		return out
	}
	return nil
}

func inlineComps(csObj syntax.Object) int {
	switch t := csObj.(type) {
	case syntax.Name:
		switch string(t) {
		case "RGB", "DeviceRGB":
			return 3
		case "CMYK", "DeviceCMYK":
			return 4
		}
		return 1
	case syntax.Array:
		if len(t) > 0 {
			switch nameOf(t[0]) {
			case "I", "Indexed":
				return 1
			case "ICCBased":
				return 1
			case "RGB", "CalRGB", "Lab":
				return 3
			case "CMYK":
				return 4
			}
		}
		return 1
	}
	return 1
}

// operandNums extracts numbers from operands (skipping non-numeric items).
func operandNums(ops []syntax.Object) []float64 {
	out := make([]float64, 0, len(ops))
	for _, o := range ops {
		switch t := o.(type) {
		case syntax.Int:
			out = append(out, float64(t))
		case syntax.Real:
			out = append(out, float64(t))
		}
	}
	return out
}

func lastNum(ops []syntax.Object, back int) (float64, bool) {
	idx := len(ops) + back
	if idx < 0 || idx >= len(ops) {
		return 0, false
	}
	switch t := ops[idx].(type) {
	case syntax.Int:
		return float64(t), true
	case syntax.Real:
		return float64(t), true
	}
	return 0, false
}

func lastString(ops []syntax.Object, back int) ([]byte, bool) {
	idx := len(ops) + back
	if idx < 0 || idx >= len(ops) {
		return nil, false
	}
	if s, ok := ops[idx].(syntax.String); ok {
		return []byte(s), true
	}
	return nil, false
}

func lastName(ops []syntax.Object, back int) (string, bool) {
	idx := len(ops) + back
	if idx < 0 || idx >= len(ops) {
		return "", false
	}
	if n, ok := ops[idx].(syntax.Name); ok {
		return string(n), true
	}
	return "", false
}

func truthy(v syntax.Object) bool {
	switch t := v.(type) {
	case bool:
		return t
	case syntax.Name:
		return string(t) == "true"
	case syntax.Int:
		return t != 0
	case syntax.Real:
		return t != 0
	}
	return false
}

// exec executes a single non-BI operator.
func (r *renderer) exec(op string, ops []syntax.Object, res *resources) {
	if r.t3Glyph > 0 && t3ColorOps[op] {
		// Ignore color operators inside Type3 glyph streams: glyphs are
		// painted with the fill/stroke color at call time (same convention
		// as poppler/GS, see t3ColorOps comment).
		return
	}
	switch op {
	// Graphics state.
	case "q":
		r.pushState()
	case "Q":
		r.flushTextClip()
		r.popState()
	case "cm":
		if m := operandNums(ops); len(m) >= 6 {
			r.gs.ctm = mul(matrix{m[0], m[1], m[2], m[3], m[4], m[5]}, r.gs.ctm)
		}
	case "w":
		if v, ok := lastNum(ops, -1); ok && v >= 0 {
			r.gs.lineWidth = v
		}
	case "J":
		if v, ok := lastNum(ops, -1); ok {
			r.gs.lineCap = int(v)
		}
	case "j":
		if v, ok := lastNum(ops, -1); ok {
			r.gs.lineJoin = int(v)
		}
	case "M":
		if v, ok := lastNum(ops, -1); ok && v > 0 {
			r.gs.miterLimit = v
		}
	case "d":
		if len(ops) >= 2 {
			if arr, ok := ops[len(ops)-2].(syntax.Array); ok {
				var dash []float64
				for _, item := range arr {
					switch t := item.(type) {
					case syntax.Int:
						dash = append(dash, float64(t))
					case syntax.Real:
						dash = append(dash, float64(t))
					}
				}
				r.gs.dash = dash
			}
			if ph, ok := lastNum(ops, -1); ok {
				r.gs.dashPhase = ph
			}
		}
	case "gs":
		if name, ok := lastName(ops, -1); ok {
			if d, ok := r.resolve(res.lookup("ExtGState", name)).(*syntax.Dict); ok {
				r.applyExtGState(d)
			}
		}
	case "i":
		// Tiling pattern smoothing parameter: ignore
	case "ri":
		// Rendering intent: ignore

	// Color.
	case "g", "G":
		if v, ok := lastNum(ops, -1); ok {
			g := uint8(clamp01(v)*255 + 0.5)
			if op == "g" {
				r.gs.fill = rgbColor{g, g, g}
				r.gs.fillPattern = nil
			} else {
				r.gs.stroke = rgbColor{g, g, g}
				r.gs.strokePattern = nil
			}
		}
	case "rg", "RG":
		if m := operandNums(ops); len(m) >= 3 {
			c := rgbColor{uint8(clamp01(m[0]) * 255), uint8(clamp01(m[1]) * 255), uint8(clamp01(m[2]) * 255)}
			if op == "rg" {
				r.gs.fill = c
				r.gs.fillPattern = nil
			} else {
				r.gs.stroke = c
				r.gs.strokePattern = nil
			}
		}
	case "k", "K":
		if m := operandNums(ops); len(m) >= 4 {
			cr, cg, cb := cmykToRGB(uint8(clamp01(m[0])*255), uint8(clamp01(m[1])*255), uint8(clamp01(m[2])*255), uint8(clamp01(m[3])*255))
			if op == "k" {
				r.gs.fill = rgbColor{cr, cg, cb}
				r.gs.fillPattern = nil
			} else {
				r.gs.stroke = rgbColor{cr, cg, cb}
				r.gs.strokePattern = nil
			}
		}
	case "cs", "CS":
		if name, ok := lastName(ops, -1); ok {
			var csObj syntax.Object = syntax.Name(name)
			if v := res.lookup("ColorSpace", name); v != nil {
				csObj = v
			}
			cs := r.parseColorSpace(csObj)
			if op == "cs" {
				r.gs.fillCS = cs
				r.gs.fill = black
				r.gs.fillPattern = nil
			} else {
				r.gs.strokeCS = cs
				r.gs.stroke = black
				r.gs.strokePattern = nil
			}
		}
	case "sc", "scn", "SC", "SCN":
		// Pattern color: the last operand is the /Pattern resource name
		if patName, ok := lastName(ops, -1); ok {
			pat := r.parsePattern(res.lookup("Pattern", patName))
			if pat != nil && pat.kind == 1 && pat.paintType == 2 {
				// Uncolored tiling pattern: the base color comes from the numeric components of sc/scn
				nums := operandNums(ops)
				cs := r.gs.fillCS
				if op != "sc" && op != "scn" {
					cs = r.gs.strokeCS
				}
				if cs.kind == csPattern && cs.sub != nil {
					cs = *cs.sub
				}
				if len(nums) > 0 {
					pat.baseColor = colorFromComponents(cs, nums)
				} else {
					pat.baseColor = black
				}
			}
			if op == "sc" || op == "scn" {
				r.gs.fillPattern = pat
			} else {
				r.gs.strokePattern = pat
			}
			if pat != nil {
				return
			}
		}
		nums := operandNums(ops)
		if len(nums) == 0 {
			return
		}
		if op == "sc" || op == "scn" {
			r.gs.fill = colorFromComponents(r.gs.fillCS, nums)
			r.gs.fillPattern = nil
		} else {
			r.gs.stroke = colorFromComponents(r.gs.strokeCS, nums)
			r.gs.strokePattern = nil
		}

	// Path construction.
	case "m":
		if m := operandNums(ops); len(m) >= 2 && finite(m[0]) && finite(m[1]) {
			x, y := r.gs.ctm.apply(m[0], m[1])
			r.path.moveTo(x, y)
			r.cur = point{x, y}
			r.subStart = r.cur
			r.hasCur = true
		}
	case "l":
		if m := operandNums(ops); len(m) >= 2 && finite(m[0]) && finite(m[1]) {
			x, y := r.gs.ctm.apply(m[0], m[1])
			if !r.hasCur {
				r.path.moveTo(r.cur.x, r.cur.y)
				r.subStart = r.cur
			}
			r.path.lineTo(x, y)
			r.cur = point{x, y}
			r.hasCur = true
		}
	case "c":
		if m := operandNums(ops); len(m) >= 6 && finite(m[4]) && finite(m[5]) {
			x1, y1 := r.gs.ctm.apply(m[0], m[1])
			x2, y2 := r.gs.ctm.apply(m[2], m[3])
			x3, y3 := r.gs.ctm.apply(m[4], m[5])
			if !r.hasCur {
				r.cur = point{x1, y1}
				r.path.moveTo(x1, y1)
				r.hasCur = true
			}
			r.path.curveTo(x1, y1, x2, y2, x3, y3)
			r.cur = point{x3, y3}
		}
	case "v":
		if m := operandNums(ops); len(m) >= 4 && finite(m[2]) && finite(m[3]) {
			x2, y2 := r.gs.ctm.apply(m[0], m[1])
			x3, y3 := r.gs.ctm.apply(m[2], m[3])
			if !r.hasCur {
				r.cur = point{x2, y2}
				r.path.moveTo(x2, y2)
				r.hasCur = true
			}
			r.path.curveTo(r.cur.x, r.cur.y, x2, y2, x3, y3)
			r.cur = point{x3, y3}
		}
	case "y":
		if m := operandNums(ops); len(m) >= 4 && finite(m[2]) && finite(m[3]) {
			x1, y1 := r.gs.ctm.apply(m[0], m[1])
			x3, y3 := r.gs.ctm.apply(m[2], m[3])
			if !r.hasCur {
				r.cur = point{x1, y1}
				r.path.moveTo(x1, y1)
				r.hasCur = true
			}
			r.path.curveTo(x1, y1, x3, y3, x3, y3)
			r.cur = point{x3, y3}
		}
	case "h":
		if r.hasCur {
			r.path.close()
			r.cur = r.subStart
			r.hasCur = false
		}
	case "re":
		if m := operandNums(ops); len(m) >= 4 {
			x, y, w, h := m[0], m[1], m[2], m[3]
			if finite(x) && finite(y) && finite(w) && finite(h) {
				p0 := applyPt(r.gs.ctm, x, y)
				p1 := applyPt(r.gs.ctm, x+w, y)
				p2 := applyPt(r.gs.ctm, x+w, y+h)
				p3 := applyPt(r.gs.ctm, x, y+h)
				r.path = append(r.path, subpath{pts: []point{p0, p1, p2, p3}, closed: true})
				r.cur = p0
				r.subStart = p0
				r.hasCur = true
			}
		}

	// Path painting.
	case "S":
		r.paintPath(false, false, fillNonZero, true)
	case "s":
		if r.hasCur || len(r.path) > 0 {
			r.path.close()
		}
		r.paintPath(false, false, fillNonZero, true)
	case "f", "F":
		r.paintPath(true, false, fillNonZero, false)
	case "f*":
		r.paintPath(true, false, fillEvenOdd, false)
	case "B":
		r.paintPath(true, true, fillNonZero, false)
	case "B*":
		r.paintPath(true, true, fillEvenOdd, false)
	case "b":
		if r.hasCur || len(r.path) > 0 {
			r.path.close()
		}
		r.paintPath(true, true, fillNonZero, false)
	case "b*":
		if r.hasCur || len(r.path) > 0 {
			r.path.close()
		}
		r.paintPath(true, true, fillEvenOdd, false)
	case "n":
		r.applyPendingClip()
		r.clearPath()
	case "W":
		r.clipPending = true
		r.clipRule = fillNonZero
	case "W*":
		r.clipPending = true
		r.clipRule = fillEvenOdd

	// Text.
	case "BT":
		r.flushTextClip()
		r.tm = identity
		r.tlm = identity
	case "ET":
		r.flushTextClip()
	case "Tc":
		if v, ok := lastNum(ops, -1); ok {
			r.gs.charSpace = v
		}
	case "Tw":
		if v, ok := lastNum(ops, -1); ok {
			r.gs.wordSpace = v
		}
	case "Tz":
		if v, ok := lastNum(ops, -1); ok {
			r.gs.hScale = v / 100
		}
	case "TL":
		if v, ok := lastNum(ops, -1); ok {
			r.gs.leading = v
		}
	case "Tf":
		if name, ok := lastName(ops, -2); ok {
			if size, ok2 := lastNum(ops, -1); ok2 {
				r.gs.fontSize = size
				r.gs.font = r.loadFont(name, res)
				if r.gs.font == nil {
					r.warn("font missing or failed to load")
				}
			}
		}
	case "Tr":
		if v, ok := lastNum(ops, -1); ok {
			r.gs.renderMode = int(v)
		}
	case "Ts":
		if v, ok := lastNum(ops, -1); ok {
			r.gs.rise = v
		}
	case "Td":
		if m := operandNums(ops); len(m) >= 2 {
			r.tlm = mul(translate(m[0], m[1]), r.tlm)
			r.tm = r.tlm
		}
	case "TD":
		if m := operandNums(ops); len(m) >= 2 {
			r.gs.leading = -m[1]
			r.tlm = mul(translate(m[0], m[1]), r.tlm)
			r.tm = r.tlm
		}
	case "Tm":
		if m := operandNums(ops); len(m) >= 6 {
			r.tm = matrix{m[0], m[1], m[2], m[3], m[4], m[5]}
			r.tlm = r.tm
		}
	case "T*":
		r.tlm = mul(translate(0, -r.gs.leading), r.tlm)
		r.tm = r.tlm
	case "Tj":
		if s, ok := lastString(ops, -1); ok {
			r.showText(s)
		}
	case "'":
		r.tlm = mul(translate(0, -r.gs.leading), r.tlm)
		r.tm = r.tlm
		if s, ok := lastString(ops, -1); ok {
			r.showText(s)
		}
	case "\"":
		if m := operandNums(ops); len(m) >= 2 {
			r.gs.wordSpace = m[0]
			r.gs.charSpace = m[1]
		}
		r.tlm = mul(translate(0, -r.gs.leading), r.tlm)
		r.tm = r.tlm
		if s, ok := lastString(ops, -1); ok {
			r.showText(s)
		}
	case "TJ":
		if len(ops) >= 1 {
			if arr, ok := ops[len(ops)-1].(syntax.Array); ok {
				for _, item := range arr {
					switch it := item.(type) {
					case syntax.String:
						r.showText([]byte(it))
					case syntax.Int:
						r.shiftText(float64(it))
					case syntax.Real:
						r.shiftText(float64(it))
					}
				}
			}
		}

	// XObject / annotation content / misc.
	case "Do":
		if name, ok := lastName(ops, -1); ok {
			r.execDo(name, res)
		}
	case "sh":
		r.flushTextClip()
		if name, ok := lastName(ops, -1); ok {
			sh, err := r.parseShading(res.lookup("Shading", name))
			if err != nil || sh == nil {
				r.warn("shading (sh) skipped")
			} else {
				r.paintShading(sh, shadingToDevice(sh, identity, r.gs.ctm), r.gs.clip, r.gs.fillAlpha, r.gs.blend)
			}
		}
	case "d0", "d1":
		// Type3 glyph width declaration: width comes from /Widths, ignore
	case "BMC", "BDC", "EMC", "MP", "DP", "BX", "EX":
		// Marked content/compatibility wrappers: do not affect rendering
	}
}

// t3ColorOps are color operators ignored inside Type3 glyph streams: glyphs
// are painted with the fill/stroke color at call time (same convention as
// poppler/GS; the glyph stream in issue12705 paints white with rg over the
// page's black, making the glyph invisible).
var t3ColorOps = map[string]bool{
	"g": true, "G": true, "rg": true, "RG": true, "k": true, "K": true,
	"cs": true, "CS": true, "sc": true, "scn": true, "SC": true, "SCN": true,
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func applyPt(m matrix, x, y float64) point {
	px, py := m.apply(x, y)
	return point{px, py}
}

func (r *renderer) clearPath() {
	r.path = r.path[:0]
	r.hasCur = false
	r.clipPending = false
}

// flushTextClip merges the glyph outlines accumulated for Tr 4-7 into the clip
// mask (union: intersect the whole glyph path at once, avoiding per-glyph
// intersections cropping different letters to an empty set).
func (r *renderer) flushTextClip() {
	if !r.textClipActive {
		return
	}
	if len(r.textClip) > 0 {
		r.gs.clip = intersectClip(r.textClipBase, r.textClip, fillNonZero, r.cw, r.ch)
	}
	r.textClipActive = false
	r.textClip = nil
	r.textClipBase = nil
}

func (r *renderer) applyPendingClip() {
	if !r.clipPending || len(r.path) == 0 {
		r.clipPending = false
		return
	}
	r.gs.clip = intersectClip(r.gs.clip, r.path, r.clipRule, r.cw, r.ch)
	r.clipPending = false
}

// paintPath performs path painting per operator semantics (fill/stroke flags and fill rule).
func (r *renderer) paintPath(fill, stroke bool, rule fillRule, strokeOnly bool) {
	if r.analyze {
		r.stats.PathPaints++
		r.clearPath()
		return
	}
	r.flushTextClip()
	r.applyPendingClip()
	if len(r.path) > 0 {
		if fill {
			if r.gs.fillPattern != nil {
				r.fillPathWithPattern(r.path, rule, r.gs.fillPattern, r.gs.fillAlpha, r.gs.clip, r.gs.blend)
			} else {
				r.canvas.fillPath(r.path, rule, r.gs.fill, r.gs.fillAlpha, r.gs.clip, r.gs.blend)
			}
		}
		if stroke || strokeOnly {
			scale := r.gs.ctm.scaleFactor()
			width := r.gs.lineWidth * scale
			if width <= 0 {
				width = 1
			}
			var dash []float64
			if len(r.gs.dash) > 0 {
				dash = make([]float64, len(r.gs.dash))
				for i, d := range r.gs.dash {
					dash[i] = d * scale
				}
			}
			phase := r.gs.dashPhase * scale
			if r.gs.strokePattern != nil {
				outline := strokeOutline(r.path, width, r.gs.miterLimit, r.gs.lineCap, r.gs.lineJoin, dash, phase)
				if len(outline) > 0 {
					r.fillPathWithPattern(outline, fillNonZero, r.gs.strokePattern, r.gs.strokeAlpha, r.gs.clip, r.gs.blend)
				}
			} else {
				r.canvas.strokePath(r.path, width, r.gs.miterLimit, r.gs.lineCap, r.gs.lineJoin, dash, phase, r.gs.stroke, r.gs.strokeAlpha, r.gs.clip, r.gs.blend)
			}
		}
	}
	r.clearPath()
}

func (r *renderer) shiftText(v float64) {
	tx := -v / 1000 * r.gs.fontSize * r.gs.hScale
	r.tm = mul(translate(tx, 0), r.tm)
}

func (r *renderer) execDo(name string, res *resources) {
	r.flushTextClip()
	obj := res.lookup("XObject", name)
	stm, ok := r.resolve(obj).(*syntax.Stream)
	if !ok {
		return
	}
	sub := stm.Subtype()
	switch {
	case sub == "Image" || (sub == "" && stm.Dict.Get("Width") != nil):
		if r.analyze {
			r.recordImage()
			return
		}
		data := r.pdf.ReadStreamData(stm)
		img, err := r.decodeImage(stm.Dict, data, false)
		if err != nil {
			r.warn("image decode failed")
			return
		}
		r.drawImage(img, r.gs.ctm, r.gs.fill, r.gs.fillAlpha, r.gs.clip, r.gs.blend)
	case sub == "Form":
		r.runForm(stm, res)
	default:
		// Unknown XObject skipped
	}
}

// execInlineImage decodes and draws an inline image (BI...ID...EI).
func (r *renderer) execInlineImage(dict *syntax.Dict, data []byte) {
	r.flushTextClip()
	if r.analyze {
		r.recordImage()
		return
	}
	img, err := r.decodeImage(dict, data, true)
	if err != nil {
		r.warn("inline image decode failed")
		return
	}
	r.drawImage(img, r.gs.ctm, r.gs.fill, r.gs.fillAlpha, r.gs.clip, r.gs.blend)
}

// runForm recursively executes a Form XObject: recursion/cycle protection;
// transparency groups use separate layer compositing.
func (r *renderer) runForm(stm *syntax.Stream, parent *resources) {
	if r.depth >= 24 || r.active[stm] {
		r.warn("Form recursion too deep or cyclic reference; skipped")
		return
	}
	r.active[stm] = true
	defer delete(r.active, stm)
	r.depth++
	defer func() { r.depth-- }()
	if g := r.transparencyGroup(stm); g != nil && !r.analyze && r.groupNeedsLayer(g) {
		r.runFormLayer(stm, parent, g)
		return
	}
	r.runFormContent(stm, parent)
}

// runFormContent executes Form XObject content: applies /Matrix, /BBox clipping and local resources.
func (r *renderer) runFormContent(stm *syntax.Stream, parent *resources) {
	savedGS := r.gs.clone()
	stackBase := len(r.stack)
	defer func() {
		r.gs = savedGS
		if len(r.stack) > stackBase {
			r.stack = r.stack[:stackBase]
		}
	}()
	fm := formMatrix(r, stm)
	r.gs.ctm = mul(fm, r.gs.ctm)
	savedBase := r.baseCTM
	r.baseCTM = r.gs.ctm
	defer func() { r.baseCTM = savedBase }()
	child := parent
	if rd, ok := r.resolve(stm.Dict.Get("Resources")).(*syntax.Dict); ok {
		child = &resources{r: r, dict: rd, parent: parent}
	}
	oldRes := r.res
	r.res = child
	defer func() { r.res = oldRes }()
	// /BBox clipping (form space transformed to device via the new CTM)
	if bb, ok := r.resolve(stm.Dict.Get("BBox")).(syntax.Array); ok && len(bb) == 4 {
		x0, _ := numOf(r.resolve(bb[0]))
		y0, _ := numOf(r.resolve(bb[1]))
		x1, _ := numOf(r.resolve(bb[2]))
		y1, _ := numOf(r.resolve(bb[3]))
		if x1 < x0 {
			x0, x1 = x1, x0
		}
		if y1 < y0 {
			y0, y1 = y1, y0
		}
		p0 := applyPt(r.gs.ctm, x0, y0)
		p1 := applyPt(r.gs.ctm, x1, y0)
		p2 := applyPt(r.gs.ctm, x1, y1)
		p3 := applyPt(r.gs.ctm, x0, y1)
		clipPath := path{{pts: []point{p0, p1, p2, p3}, closed: true}}
		r.gs.clip = intersectClip(r.gs.clip, clipPath, fillNonZero, r.cw, r.ch)
	}
	savedTm, savedTlm := r.tm, r.tlm
	r.tm, r.tlm = identity, identity
	content := r.pdf.ReadStreamData(stm)
	_ = r.runContent(content, child)
	r.tm, r.tlm = savedTm, savedTlm
}
