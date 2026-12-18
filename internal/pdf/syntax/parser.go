// Package syntax provides the PDF object layer: lexing, object parsing,
// cross-reference resolution and filters. Format semantics follow ISO 32000;
// tolerant parsing semantics reference hayro-syntax (Apache-2.0, see NOTICE)
// without copying code.
package syntax

import (
	"fmt"
	"strconv"
	"strings"
)

// Object is the runtime representation of a PDF object; see the constructors
// for concrete types. nil is the Null object.
type Object = any

// Ref is an indirect reference "N G R".
type Ref struct {
	Num int
	Gen int
}

// TextString decodes a PDF text string to a Go string: an FE FF prefix is
// decoded as UTF-16BE (including surrogate pairs); otherwise raw bytes are
// kept (PDFDocEncoding approximation). Used for text values such as annotation
// /Contents and form /V (freetext_no_appearance's Arabic /Contents is UTF-16BE).
func TextString(s String) string {
	if len(s) >= 2 && s[0] == 0xFE && s[1] == 0xFF {
		var b strings.Builder
		for i := 2; i+1 < len(s); i += 2 {
			u := rune(s[i])<<8 | rune(s[i+1])
			if u >= 0xD800 && u < 0xDC00 && i+3 < len(s) {
				lo := rune(s[i+2])<<8 | rune(s[i+3])
				if lo >= 0xDC00 && lo < 0xE000 {
					b.WriteRune(0x10000 + (u-0xD800)<<10 + (lo - 0xDC00))
					i += 2
					continue
				}
			}
			b.WriteRune(u)
		}
		return b.String()
	}
	return string(s)
}

// Dict is a dictionary: name -> object.
type Dict struct {
	entries map[string]Object
}

// NewDict creates an empty dictionary.
func NewDict() *Dict { return &Dict{entries: map[string]Object{}} }

// Set writes a key-value pair.
func (d *Dict) Set(name string, v Object) { d.entries[name] = v }

// Get returns the value for a key, or nil if missing.
func (d *Dict) Get(name string) Object { return d.entries[name] }

// Keys returns all key names (unordered).
func (d *Dict) Keys() []string {
	out := make([]string, 0, len(d.entries))
	for k := range d.entries {
		out = append(out, k)
	}
	return out
}

// Has reports whether a key exists.
func (d *Dict) Has(name string) bool {
	_, ok := d.entries[name]
	return ok
}

// Len returns the number of keys.
func (d *Dict) Len() int { return len(d.entries) }

// Stream is a stream object. Data is the filter-decoded content; dataOffset
// records the start of raw data at parse time for lazy reads.
type Stream struct {
	Dict       *Dict
	Data       []byte
	dataOffset int64
}

// Type returns the dictionary's /Type name value.
func (s *Stream) Type() string { return nameOf(s.Dict.Get("Type")) }

// Subtype returns the dictionary's /Subtype name value.
func (s *Stream) Subtype() string { return nameOf(s.Dict.Get("Subtype")) }

// nameOf returns the Name value of an object, or "" for other types.
func nameOf(v Object) string {
	if n, ok := v.(Name); ok {
		return string(n)
	}
	return ""
}

// Name is a name object (#xx escapes already decoded).
type Name string

// Array is an array object.
type Array []Object

// String is a string object (raw bytes; decoding is up to the consumer).
type String []byte

// Int is an integer object.
type Int int64

// Real is a real number object.
type Real float64

// Keyword is a lexical reserved word (obj/endobj/R/stream, etc.) for the xref layer.
type Keyword string

func errf(format string, args ...any) error {
	return fmt.Errorf("pdf: "+format, args...)
}

// contextOf returns a byte snippet around an offset for error messages.
func contextOf(data []byte, pos int) string {
	start := pos - 24
	if start < 0 {
		start = 0
	}
	end := pos + 24
	if end > len(data) {
		end = len(data)
	}
	return string(data[start:end])
}

// parser is a byte-level scanner.
type parser struct {
	data  []byte
	pos   int
	depth int // parseObject nesting depth (array/dict recursion)
}

// maxParseDepth caps object nesting (`[[[[...`/`<<<<...`); exceeding it
// returns an error -- stack overflow is a crash, not a hang, so ctx is
// useless and a dedicated limit is required.
const maxParseDepth = 128

// skipSpace skips whitespace and comments.
func (p *parser) skipSpace() {
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == 0 || c == 0xC:
			p.pos++
		case c == '%': // comment to end of line
			for p.pos < len(p.data) && p.data[p.pos] != '\r' && p.data[p.pos] != '\n' {
				p.pos++
			}
		default:
			return
		}
	}
}

// isDelimiter reports whether c is a PDF delimiter.
func isDelimiter(c byte) bool {
	return c == '(' || c == ')' || c == '<' || c == '>' || c == '[' || c == ']' ||
		c == '{' || c == '}' || c == '/' || c == '%'
}

// isRegular reports whether c is a regular character (neither whitespace nor delimiter).
func isRegular(c byte) bool {
	return !isDelimiter(c) && c != ' ' && c != '\t' && c != '\r' && c != '\n' &&
		c != 0 && c != 0xC
}

// parseObject parses the object at the current position; call after skipSpace.
// When allowKeyword is true, bare keywords parse as Keyword (the xref layer
// needs to recognize obj/R etc.); otherwise they take the non-Name fallback path.
func (p *parser) parseObject(allowKeyword bool) (Object, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxParseDepth {
		return nil, errf("object nesting exceeds %d levels", maxParseDepth)
	}
	p.skipSpace()
	if p.pos >= len(p.data) {
		return nil, errf("unexpected end of input")
	}
	c := p.data[p.pos]
	switch {
	case c == '(':
		return p.parseLiteralString()
	case c == '<':
		if p.pos+1 < len(p.data) && p.data[p.pos+1] == '<' {
			return p.parseDict()
		}
		return p.parseHexString()
	case c == '[':
		p.pos++
		arr := Array{}
		for {
			p.skipSpace()
			if p.pos >= len(p.data) {
				return nil, errf("unclosed array")
			}
			if p.data[p.pos] == ']' {
				p.pos++
				return arr, nil
			}
			v, err := p.parseObject(allowKeyword)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
	case c == '/':
		return p.parseName()
	case c == '+' || c == '-' || c == '.' || (c >= '0' && c <= '9'):
		v, err := p.parseNumber()
		if err != nil {
			return nil, err
		}
		// Indirect-reference lookahead: three tokens "N G R" form a Ref.
		if n1, ok := v.(Int); ok {
			save := p.pos
			p.skipSpace()
			if n2V, err2 := p.parseNumber(); err2 == nil {
				if n2, ok2 := n2V.(Int); ok2 {
					p.skipSpace()
					if p.pos < len(p.data) && p.data[p.pos] == 'R' &&
						(p.pos+1 >= len(p.data) || !isRegular(p.data[p.pos+1])) {
						p.pos++
						return Ref{Num: int(n1), Gen: int(n2)}, nil
					}
				}
			}
			p.pos = save
		}
		return v, nil
	case c == 't' || c == 'f':
		kw := p.parseKeyword()
		switch kw {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		if allowKeyword {
			return Keyword(kw), nil
		}
		return nil, errf("unexpected keyword %q", kw)
	default:
		kw := p.parseKeyword()
		switch kw {
		case "null":
			return nil, nil
		}
		if allowKeyword {
			return Keyword(kw), nil
		}
		return nil, errf("unexpected object start character %q", c)
	}
}

// parseNumber parses an integer or real (tolerates leading whitespace).
func (p *parser) parseNumber() (Object, error) {
	p.skipSpace()
	if p.pos >= len(p.data) {
		return nil, errf("unexpected end of input")
	}
	start := p.pos
	if p.data[p.pos] == '+' || p.data[p.pos] == '-' {
		p.pos++
	}
	digits, dot := 0, false
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		if c >= '0' && c <= '9' {
			digits++
			p.pos++
		} else if c == '.' && !dot {
			dot = true
			p.pos++
		} else {
			break
		}
	}
	if digits == 0 {
		return nil, errf("invalid number")
	}
	s := string(p.data[start:p.pos])
	if dot {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, errf("failed to parse real: %w", err)
		}
		return Real(f), nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil, errf("failed to parse integer: %w", err)
	}
	return Int(n), nil
}

// parseKeyword consumes a run of regular characters as a keyword (tolerates leading whitespace).
func (p *parser) parseKeyword() string {
	p.skipSpace()
	start := p.pos
	for p.pos < len(p.data) && isRegular(p.data[p.pos]) {
		p.pos++
	}
	return string(p.data[start:p.pos])
}

// parseName parses a name object, decoding #xx escapes.
func (p *parser) parseName() (Object, error) {
	p.pos++
	var b strings.Builder
	for p.pos < len(p.data) && isRegular(p.data[p.pos]) {
		c := p.data[p.pos]
		if c == '#' && p.pos+2 < len(p.data) {
			h1, h2 := hexVal(p.data[p.pos+1]), hexVal(p.data[p.pos+2])
			if h1 >= 0 && h2 >= 0 {
				b.WriteByte(byte(h1<<4 | h2))
				p.pos += 3
				continue
			}
		}
		b.WriteByte(c)
		p.pos++
	}
	return Name(b.String()), nil
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// parseLiteralString parses a literal string with nested parens and backslash escapes.
func (p *parser) parseLiteralString() (Object, error) {
	p.pos++
	var b strings.Builder
	depth := 1
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		switch c {
		case '\\':
			p.pos++
			if p.pos >= len(p.data) {
				return nil, errf("truncated string escape")
			}
			e := p.data[p.pos]
			switch e {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte(8)
			case 'f':
				b.WriteByte(0xC)
			case '(', ')', '\\':
				b.WriteByte(e)
			case '\r': // line continuation
				if p.pos+1 < len(p.data) && p.data[p.pos+1] == '\n' {
					p.pos++
				}
			case '\n':
				// line continuation
			default:
				if e >= '0' && e <= '7' {
					// Octal escape, up to 3 digits.
					v := int(e - '0')
					n := 1
					for n < 3 && p.pos+1 < len(p.data) && p.data[p.pos+1] >= '0' && p.data[p.pos+1] <= '7' {
						p.pos++
						v = v*8 + int(p.data[p.pos]-'0')
						n++
					}
					b.WriteByte(byte(v & 0xFF))
				} else {
					// Unknown escape is literal.
					b.WriteByte(e)
				}
			}
			p.pos++
		case '(':
			depth++
			b.WriteByte(c)
			p.pos++
		case ')':
			depth--
			if depth == 0 {
				p.pos++
				return String(b.String()), nil
			}
			b.WriteByte(c)
			p.pos++
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	return String(b.String()), nil // tolerant of truncation: return what was read
}

// parseHexString parses a hex string.
func (p *parser) parseHexString() (Object, error) {
	p.pos++
	var hi = -1
	var out []byte
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		if c == '>' {
			p.pos++
			if hi >= 0 {
				out = append(out, byte(hi<<4))
			}
			return String(out), nil
		}
		if v := hexVal(c); v >= 0 {
			if hi < 0 {
				hi = v
			} else {
				out = append(out, byte(hi<<4|v))
				hi = -1
			}
		} else if !isDelimiter(c) && c != ' ' && c != '\t' && c != '\r' && c != '\n' && c != 0 && c != 0xC {
			return nil, errf("invalid character %q in hex string", c)
		}
		p.pos++
	}
	return nil, errf("unclosed hex string")
}

// parseDict parses a dictionary and its key-value pairs after <<.
func (p *parser) parseDict() (Object, error) {
	p.skipSpace()
	if p.pos+1 >= len(p.data) || p.data[p.pos] != '<' || p.data[p.pos+1] != '<' {
		return nil, errf("dictionary must start with << (offset %d, context %q)", p.pos, contextOf(p.data, p.pos))
	}
	p.pos += 2
	d := NewDict()
	for {
		p.skipSpace()
		if p.pos+1 < len(p.data) && p.data[p.pos] == '>' && p.data[p.pos+1] == '>' {
			p.pos += 2
			return d, nil
		}
		if p.pos >= len(p.data) {
			return nil, errf("unclosed dictionary")
		}
		if p.data[p.pos] != '/' {
			// Tolerance: skip bare keywords (e.g. stray stream from corrupt files).
			if isRegular(p.data[p.pos]) {
				p.parseKeyword()
				continue
			}
			return nil, errf("dictionary key must be a name, got %q (offset %d, context %q)", p.data[p.pos], p.pos, contextOf(p.data, p.pos))
		}
		key, err := p.parseName()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		// Tolerance for missing values: '>>' right after a key means null.
		if p.pos+1 < len(p.data) && p.data[p.pos] == '>' && p.data[p.pos+1] == '>' {
			d.Set(nameOf(key), nil)
			continue
		}
		v, err := p.parseObject(false)
		if err != nil {
			return nil, err
		}
		d.Set(nameOf(key), v)
	}
}
