// Package font implements PDF font decoding and metrics: built-in encoding
// tables, Base-14 AFM widths, predefined CMaps, ToUnicode, and byte-to-Unicode
// and glyph-width mapping for simple and composite (Type0 + CMap) fonts.
// Semantics follow ISO 32000 chapter 9; fault tolerance follows hayro-font
// (Apache-2.0, see NOTICE).
package font

import (
	"strings"
	"unicode/utf8"
)

// Kind is the font kind.
type Kind int

const (
	// KindSimple is a simple font (single-byte encoding).
	KindSimple Kind = iota
	// KindType0 is a composite font (/Subtype /Type0, 2-byte CIDs).
	KindType0
)

// Font holds parsed font information.
type Font struct {
	Kind        Kind
	Name        string        // /BaseFont base font name (subset prefix kept), used by assembly for bold detection; may be empty
	Encoding    string        // Simple font /Encoding: "" (built-in), "StandardEncoding", "WinAnsiEncoding"
	Differences map[byte]rune // /Differences byte -> rune map, may be nil
	Builtin     *[256]rune    // Built-in encoding of an embedded CFF font: code -> rune, unmapped is 0; nil if absent
	ToUnicode   *CMap         // CID or byte code -> Unicode, may be nil
	Widths      *Widths       // Width metrics, may be nil (caller falls back to estimates)
	cidWidth    int           // Type0 code width in bytes; 0 means 2, 1 = OneByteIdentityH, -1 = UTF-8 variable-length codes (Uni-Utf8 CMaps)

	predefCode *predefTable // Predefined /Encoding CMap: code -> CID
	predefUni  *predefTable // Ordering table: CID -> Unicode (level-2 fallback per 9.10.2 without ToUnicode)

	encCMap *EncodingCMap // Embedded Encoding CMap: mixed-width splitting + code -> CID (PerfSans-like)

	advanceScale float64 // Width -> text space scale; 0 = default 1/1000 (FontMatrix[0] for Type3)
	DstLogical   bool    // RTL ligature dst emitted in logical order (explicitly set by caller; default reverses visual order)
}

// SetAdvanceScale sets the width scale factor (Type 3 Widths are in glyph
// space units and must be multiplied by FontMatrix[0]; normal fonts use the
// per-mille convention and need not call this).
func (f *Font) SetAdvanceScale(s float64) {
	if f != nil && s > 0 {
		f.advanceScale = s
	}
}

// AdvanceScale returns the width -> text space scale (0 means the per-mille default).
func (f *Font) AdvanceScale() float64 {
	if f == nil || f.advanceScale == 0 {
		return 1.0 / 1000
	}
	return f.advanceScale
}

// SetEncodingCMap attaches the generic decoding structure for an embedded
// Encoding CMap (longest-match codespace splitting + code -> CID mapping);
// called only after backend parsing succeeds.
func (f *Font) SetEncodingCMap(cm *EncodingCMap) {
	if f != nil && cm != nil {
		f.encCMap = cm
	}
}

// GlyphWidth returns the width of a code (simple font) or CID (Type0) in
// 1/1000 text space units. Returns an estimate when no metrics are available.
func (f *Font) GlyphWidth(code int) float64 {
	return f.Widths.GlyphWidth(code)
}

func min2(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Decode converts encoded bytes to Unicode text.
func (f *Font) Decode(data []byte) string {
	t, _ := f.DecodeEx(data)
	return t
}

// DecodeEx decodes and reports text order: logical true means a single code
// contributed multiple characters through its ToUnicode dst (e.g. a ligature
// glyph dst, logical order per ISO 32000 9.10.3), so line assembly RTL
// reversal must not reverse characters within the run; false means a
// visual-order byte string (emitted code by code), where RTL lines need
// in-run reversal.
func (f *Font) DecodeEx(data []byte) (string, bool) {
	t, logical, _ := f.DecodeExState(data)
	return t, logical
}

// DecodeExState is DecodeEx with a decode-reliability report: untrusted is
// true when the text was produced without positive mapping evidence -- a
// Unicode source (ToUnicode/Ordering) that missed, or identity CID passthrough
// with no Unicode source at all (poppler-compatible output, but the mapping is
// unproven). It drives the selective OCR fallback for spans whose text-layer
// Unicode mapping is unreliable; it does not change the decoded text.
func (f *Font) DecodeExState(data []byte) (string, bool, bool) {
	if f == nil {
		return string(data), false, true
	}
	if f.Kind == KindType0 {
		return f.decodeCID(data)
	}
	return f.decodeSimple(data)
}

// decodeSimple maps single-byte codes (/Differences first), then overrides
// with ToUnicode. Without a declared BaseEncoding, the embedded CFF font's
// built-in encoding is the base table (ISO 32000 9.6.6).
func (f *Font) decodeSimple(data []byte) (string, bool, bool) {
	// A declared encoding table or an embedded font program's built-in encoding
	// (or ToUnicode) is positive mapping evidence; decoding a table-less font
	// off the default StandardEncoding guess is speculative.
	untrusted := f.ToUnicode == nil && f.Builtin == nil && f.Encoding == ""
	var b strings.Builder
	for _, c := range data {
		if r, ok := f.Differences[c]; ok {
			// Explicit /.notdef in /Differences (GlyphNameRune returns 0) produces
			// nothing; poppler likewise skips .notdef with no glyph (the
			// wide-spaced Type3 in french_diacritics once emitted NULs).
			if r != 0 {
				b.WriteRune(r)
			}
			continue
		}
		if f.Builtin != nil {
			if r := f.Builtin[c]; r != 0 {
				b.WriteRune(r)
				continue
			}
		}
		// Control codes have no glyph mapping (.notdef/missing glyph): match
		// poppler and emit nothing. Do not skip when ToUnicode is present --
		// OverrideSingle aligns the fallback string by byte position, so
		// skipping would shift it.
		if f.ToUnicode == nil && (c < 0x20 || c == 0x7F) {
			continue
		}
		b.WriteRune(simpleRune(f.Encoding, c))
	}
	if f.ToUnicode != nil {
		return f.ToUnicode.OverrideSingle(data, b.String()), false, untrusted
	}
	return b.String(), false, untrusted
}

// AttachPredef wires predefined CMap tables by /Encoding name and the
// DescendantFont CIDSystemInfo Ordering (Type0 only; no-op if not built in).
func AttachPredef(f *Font, encoding, ordering string) {
	if f == nil || f.Kind != KindType0 {
		return
	}
	// UniXX-UCS2/UTF16/UTF32 family: codes are already Unicode, so identity
	// is correct (poppler behaves the same); attach neither code -> CID nor
	// CID -> Unicode -- for fonts where CID equals the code point, querying
	// the full Ordering table decodes Latin CIDs with Japan1 values (issue6286
	// UniJIS-UCS2-H non-embedded font, "Example" -> garbage).
	if !strings.HasPrefix(encoding, "Uni") {
		if t := predefCodeTable(encoding); t != nil {
			f.predefCode = t
		}
		if t := predefUniTable(ordering); t != nil {
			f.predefUni = t
		}
	}
}

// decodePredefCID is the predefined CMap path: code ->(encoding table)-> CID
// -> ToUnicode first -> Ordering table. When neither lookup hits there are
// two fallbacks: if the encoding table hit but produced no Unicode (real CID
// lacks a mapping), emit U+FFFD; if the encoding table also missed (fonts
// whose codes are Unicode such as UniXX-UCS2-H, or Ordering=Identity), fall
// back to identity -- the earlier identity passthrough was the correct
// decoding for these samples and must not be poisoned by the predef path
// (verified by full regression).
func (f *Font) decodePredefCID(data []byte) (string, bool, bool) {
	var codes []uint32
	var mapped []bool
	if f.predefCode != nil {
		codes = f.predefCode.decodeCodes(data)
		mapped = make([]bool, len(codes))
		for i := range codes {
			mapped[i] = true
		}
	} else {
		// Ordering table only (Identity-H + Adobe-XX): CID is the 2-byte code.
		for i := 0; i+1 < len(data); i += 2 {
			codes = append(codes, uint32(data[i])<<8|uint32(data[i+1]))
		}
	}
	s, untrusted := f.mapCIDsToText(codes, codes, mapped)
	return s, false, untrusted
}

// mapCIDsToText is the shared CID -> Unicode mapping: ToUnicode first, then
// the Ordering table, then fallback. Two fallbacks: when a Unicode source
// (ToUnicode/Ordering) exists but misses, an encoding-table hit that is a
// real missing glyph emits FFFD and an unmatched code passes through its
// value (>= 0x20); with no Unicode source at all (Identity Ordering etc.)
// the CID passes through identically -- poppler emits identity for CID
// TrueType without ToUnicode (ThuluthFeatures' GID=Unicode synthetic font,
// and PerfSansCMap likewise).
func (f *Font) mapCIDsToText(cids, codes []uint32, mapped []bool) (string, bool) {
	var b strings.Builder
	untrusted := false
	for k, code := range codes {
		cidMapped := mapped != nil && mapped[k]
		cid := cids[k]
		if cidMapped && f.predefCode != nil {
			// On the predefCode path codes are raw codes; cid needs the table transform.
			if v, ok := f.predefCode.codeToCID(code); ok {
				cid = v
			}
		}
		if cid <= 0xFFFF && f.ToUnicode != nil {
			if s, ok := f.ToUnicode.lookup(uint16(cid)); ok {
				b.WriteString(s)
				continue
			}
			// Tolerate non-canonical files whose ToUnicode keys are raw codes
			// (the code -> CID transform would misalign); retry by code.
			if s, ok := f.ToUnicode.lookup(uint16(code & 0xFFFF)); ok {
				b.WriteString(s)
				continue
			}
		}
		if f.predefUni != nil {
			if r, ok := f.predefUni.cidToUnicode(cid); ok {
				b.WriteRune(r)
				continue
			}
		}
		if f.ToUnicode != nil || f.predefUni != nil {
			// Mapping source exists but missed.
			untrusted = true
			if cidMapped {
				b.WriteRune('\uFFFD')
			} else if code >= 0x20 {
				b.WriteRune(rune(code))
			} else {
				b.WriteRune('\uFFFD')
			}
			continue
		}
		// No Unicode mapping source: CID passes through identically.
		untrusted = true
		if cidMapped {
			if cid >= 0x20 {
				b.WriteRune(rune(cid))
			} else {
				b.WriteRune('\uFFFD')
			}
		} else if code >= 0x20 {
			b.WriteRune(rune(code))
		} else {
			b.WriteRune('\uFFFD')
		}
	}
	return b.String(), untrusted
}

// CIDToRune maps a single CID to Unicode using the same ToUnicode first,
// Ordering table, fallback semantics as Decode, so the renderer can pick
// substitute glyphs for non-embedded Type0 fonts. With no Unicode source
// the CID passes through identically (poppler emits identity for CID fonts
// without ToUnicode); with a source that misses, returns 0 (missing glyph).
func (f *Font) CIDToRune(cid uint32) rune {
	if cid <= 0xFFFF && f.ToUnicode != nil {
		if s, ok := f.ToUnicode.lookup(uint16(cid)); ok && s != "" {
			for _, r := range s {
				return r
			}
		}
	}
	if f.predefUni != nil {
		if r, ok := f.predefUni.cidToUnicode(cid); ok {
			return r
		}
	}
	if f.ToUnicode == nil && f.predefUni == nil && cid >= 0x20 {
		return rune(cid)
	}
	return 0
}

// decodeCID maps 2-byte CIDs: predefined CMap path first; without ToUnicode
// the CID value is used as the code point (matches poppler's fallback and
// preserves glyph order information).
func (f *Font) decodeCID(data []byte) (string, bool, bool) {
	if f.encCMap != nil {
		cids, codes, mapped := f.encCMap.Decode(data)
		s, untrusted := f.mapCIDsToText(cids, codes, mapped)
		return s, false, untrusted
	}
	if f.cidWidth < 0 {
		// UTF-8 variable-length codes (Uni-Utf8-like embedded CMap): the byte
		// stream is UTF-8, CID = decoded code point (same path as poppler);
		// invalid bytes yield FFFD. Handled before predefUni because this
		// form often carries legacy Ordering values like CNS, and 2-byte
		// predefined tables misdecode variable-length codes entirely.
		var b strings.Builder
		untrusted := false
		for i := 0; i < len(data); {
			r, n := utf8.DecodeRune(data[i:])
			if r == utf8.RuneError && n <= 1 {
				i++
				b.WriteRune('\uFFFD')
				untrusted = true
				continue
			}
			b.WriteRune(r)
			i += n
		}
		return b.String(), false, untrusted
	}
	if f.predefCode != nil || f.predefUni != nil {
		return f.decodePredefCID(data)
	}
	if f.cidWidth == 1 {
		// Embedded OneByteIdentityH CMap: 1-byte code -> CID (identity).
		var b strings.Builder
		untrusted := f.ToUnicode == nil
		for _, c := range data {
			if f.ToUnicode != nil {
				b.WriteString(f.ToUnicode.OverrideSingle([]byte{c}, string(rune(c))))
				continue
			}
			if c < 0x20 {
				b.WriteRune('\uFFFD')
			} else {
				b.WriteRune(rune(c))
			}
		}
		return b.String(), false, untrusted
	}
	if f.ToUnicode != nil {
		s, logical, uncovered := f.ToUnicode.DecodeDoubleState(data, f.DstLogical)
		return s, logical, uncovered
	}
	// Identity passthrough includes low code points: poppler emits control
	// bytes verbatim for CID fonts without ToUnicode (ThuluthFeatures'
	// \x03; owl previously emitted FFFD and was off by 420 characters).
	// No Unicode source: the mapping is unproven (CID assumed to be Unicode).
	var b strings.Builder
	for i := 0; i+1 < len(data); i += 2 {
		b.WriteRune(rune(data[i])<<8 | rune(data[i+1]))
	}
	return b.String(), false, true
}

// simpleRune returns the rune for a single byte according to the encoding.
func simpleRune(encoding string, c byte) rune {
	switch encoding {
	case "WinAnsiEncoding":
		return winAnsiRune(c)
	case "MacRomanEncoding":
		return macRomanRune(c)
	case "Symbol", "SymbolEncoding":
		if r := symbolEncoding[c]; r != 0 {
			return r
		}
		return standardRune(c)
	case "ZapfDingbats", "ZapfDingbatsEncoding":
		if r := zapfDingbatsEncoding[c]; r != 0 {
			return r
		}
		return standardRune(c)
	default: // StandardEncoding or undeclared
		return standardRune(c)
	}
}

// FontFromDict builds a Font from a font dictionary (minimal set of
// /Subtype, /Encoding, /ToUnicode). dict is a syntax-layer dictionary whose
// values are dereferenced via resolve.
type DictGetter interface {
	Get(name string) any
}

// FromDict constructs a Font from font dictionary fields. cmapData is the
// ToUnicode CMap text (read from its stream by the caller); differences is
// the /Encoding dictionary's /Differences map (parsed by the caller, may be
// nil); embedded is the embedded font program stream (/FontFile3, only
// Type1C is used, may be nil).
func FromDict(subtype, encoding string, differences map[byte]rune, widths *Widths, cmapData []byte, embedded []byte) *Font {
	f := &Font{Encoding: encoding, Differences: differences, Widths: widths}
	if subtype == "Type0" {
		f.Kind = KindType0
	}
	if len(cmapData) > 0 {
		cm := ParseCMap(string(cmapData))
		if !cm.Empty() {
			f.ToUnicode = cm
		}
		// Leave an empty CMap nil (corrupt data such as a compressed stream
		// with missing /Filter): participating in overrides would poison the
		// otherwise correct identity fallback with FFFD (issue19802).
	}
	if f.Kind == KindType0 && strings.HasSuffix(encoding, "OneByteIdentityH") {
		f.cidWidth = 1
	}
	if f.Kind == KindType0 && encoding == "UniUtf8" {
		f.cidWidth = -1 // The byte stream is UTF-8 bytes (Uni-Utf8-H in issue18117)
	}
	// For a simple font without declared /Encoding (or a default BaseEncoding),
	// the embedded font program's built-in encoding is the base table (ISO
	// 32000 9.6.6): FontFile3/Type1C uses the CFF built-in encoding, while
	// FontFile (raw PS/PFB) uses the Type 1 plaintext /Encoding section
	// (TeX subset in issue6231_1).
	if f.Kind == KindSimple && encoding == "" && len(embedded) > 0 {
		if len(embedded) > 1 && embedded[0] == '%' && embedded[1] == '!' {
			f.Builtin = type1BuiltinEncoding(embedded)
		} else {
			f.Builtin = cffBuiltinEncoding(embedded)
		}
	}
	return f
}
