package font

import "bytes"

// Built-in encoding parsing for Type 1 font programs (/FontFile, PFB or raw
// PS): text extraction only needs the plaintext /Encoding array (code ->
// glyph name -> rune). The encrypted section (eexec, /Private and
// /CharStrings) is not involved. The plaintext section ends at "eexec"
// (TeX CMR10/CMMI10 subsets in issue6231_1: /Encoding is a `256 array` +
// `dup N /name put` sequence listing only the codes actually used).

// type1BuiltinEncoding parses the Type 1 plaintext section's /Encoding and
// returns code -> rune (unmapped is 0). Returns nil when /Encoding refers
// to StandardEncoding (the caller's Standard default is already correct),
// and nil on parse failure.
func type1BuiltinEncoding(data []byte) *[256]rune {
	end := bytes.Index(data, []byte("eexec"))
	if end < 0 {
		return nil
	}
	plain := data[:end]
	enc := bytes.Index(plain, []byte("/Encoding"))
	if enc < 0 {
		return nil
	}
	rest := plain[enc+len("/Encoding"):]

	// /Encoding StandardEncoding def: references the standard encoding
	// (covered by the Standard default); return nil so the caller uses it.
	std := bytes.Index(rest, []byte("StandardEncoding"))
	arr := bytes.Index(rest, []byte("array"))
	if arr < 0 {
		return nil
	}
	if std >= 0 && std < arr {
		return nil
	}
	body := rest[arr+len("array"):]

	out := &[256]rune{}
	// One `dup N /name put` per entry. Other tokens such as the init for
	// loop (/.notdef put) and readonly def are skipped naturally.
	i := 0
	for i+4 < len(body) {
		d := bytes.Index(body[i:], []byte("dup"))
		if d < 0 {
			break
		}
		i += d + 3
		n, adv := scanInt(body[i:])
		if adv == 0 {
			break
		}
		i += adv
		name, m := scanName(body[i:])
		if m <= 0 {
			break
		}
		i += m
		if n >= 0 && n < 256 {
			if r := GlyphNameRune(name); r > 0 {
				out[n] = r
			}
		}
	}
	return out
}

// scanInt reads a decimal integer literal from pos, returning its value and consumed length.
func scanInt(b []byte) (int, int) {
	i := 0
	for i < len(b) && b[i] == ' ' {
		i++
	}
	start := i
	n := 0
	for i < len(b) && b[i] >= '0' && b[i] <= '9' {
		n = n*10 + int(b[i]-'0')
		i++
	}
	if i == start {
		return 0, 0
	}
	return n, i
}

// scanName reads a /Name (PostScript literal name) from pos, returning the
// name and consumed length.
func scanName(b []byte) (string, int) {
	i := 0
	for i < len(b) && b[i] == ' ' {
		i++
	}
	if i >= len(b) || b[i] != '/' {
		return "", 0
	}
	i++
	start := i
	for i < len(b) {
		c := b[i]
		if c == ' ' || c == '\n' || c == '\r' || c == '/' || c == '{' ||
			c == '}' || c == '[' || c == ']' || c == '(' || c == ')' {
			break
		}
		i++
	}
	if i == start {
		return "", 0
	}
	return string(b[start:i]), i
}
