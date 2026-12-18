package syntax

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/hex"
	"io"
	"strings"
)

// DecodeFilterData decodes in-memory encoded data through the dictionary's
// /Filter chain and predictors (for inline images and other non-indirect
// streams; resolve may be nil for identity dereference).
func DecodeFilterData(raw []byte, dict *Dict, resolve func(Object) Object, limits Limits) []byte {
	if resolve == nil {
		resolve = func(v Object) Object { return v }
	}
	return decodeFiltersStream(raw, dict, resolve, limits, nil)
}

// decodeFilters decodes stream data through the /Filter chain with no
// external stream reader callback.
func decodeFilters(raw []byte, dict *Dict, resolve func(Object) Object, limits Limits) []byte {
	return decodeFiltersStream(raw, dict, resolve, limits, nil)
}

// decodeFiltersStream is like decodeFilters, with readStream reading decoded
// data of externally referenced streams such as /JBIG2Globals (such filters
// are skipped when nil).
func decodeFiltersStream(raw []byte, dict *Dict, resolve func(Object) Object, limits Limits, readStream func(Object) []byte) []byte {
	maxOut := limits.MaxStream
	if maxOut <= 0 {
		maxOut = 1 << 30
	}
	filters := filterNames(dict, resolve)
	out := raw
	for i, f := range filters {
		switch f {
		case "Crypt":
		case "FlateDecode", "Fl":
			out = flateDecode(out, maxOut)
		case "ASCIIHexDecode", "AHx":
			out = asciiHexDecode(out)
		case "ASCII85Decode", "A85":
			out = ascii85Decode(out)
		case "RunLengthDecode", "RL":
			out = runLengthDecode(out, maxOut)
		case "LZWDecode", "LZW":
			out = lzwDecode(out, true, maxOut)
		case "CCITTFaxDecode", "CCF":
			out = ccittFaxDecode(out, ccittParmsOf(dict, resolve, i), maxOut)
		case "JBIG2Decode", "JB2":
			var globals []byte
			if readStream != nil {
				if gv := jbig2Globals(dict, resolve, i); gv != nil {
					globals = readStream(gv)
				}
			}
			out = jbig2Decode(out, globals, maxOut)
		case "DCTDecode", "DCT":
			// JPEG data: the text path does not decode pixels; keep as-is for rendering.
			return out
		default:
			// Unknown filter: return the current result; callers fall back by content.
			return out
		}
		out = applyPredictor(out, dict, resolve, i)
		if int64(len(out)) > maxOut {
			return out[:maxOut] // truncated at limit; later chain steps are moot
		}
	}
	return out
}

// ascii85Decode decodes ASCII85 ('~>' terminator, 'z' shorthand for a zero group).
func ascii85Decode(raw []byte) []byte {
	var out []byte
	group := make([]byte, 0, 5)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c == '~': // end marker
			if len(group) > 0 {
				out = append(out, finalizeA85(group)...)
			}
			return out
		case c == 'z' && len(group) == 0: // four zero bytes
			out = append(out, 0, 0, 0, 0)
		case c >= '!' && c <= 'u':
			group = append(group, c-'!')
			if len(group) == 5 {
				v := uint32(0)
				for _, d := range group {
					v = v*85 + uint32(d)
				}
				out = append(out, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
				group = group[:0]
			}
		}
	}
	if len(group) > 0 {
		out = append(out, finalizeA85(group)...)
	}
	return out
}

// finalizeA85 handles a trailing partial group (pad with 'u', keep first n-1 bytes).
func finalizeA85(group []byte) []byte {
	n := len(group)
	if n == 1 {
		return nil
	}
	padded := append(append([]byte{}, group...), make([]byte, 5-n)...)
	v := uint32(0)
	for _, d := range padded {
		v = v*85 + uint32(d)
	}
	return []byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)}[:n-1]
}

// runLengthDecode decodes RunLength (length byte: 0-127 literal, 129-255
// repeat, 128 EOD). maxOut caps the output; excess is truncated.
func runLengthDecode(raw []byte, maxOut int64) []byte {
	var out []byte
	for i := 0; i < len(raw); {
		l := int(raw[i])
		i++
		switch {
		case l < 128:
			if i+l+1 > len(raw) {
				return out
			}
			out = append(out, raw[i:i+l+1]...)
			i += l + 1
		case l == 128:
			return out // EOD
		default:
			if i >= len(raw) {
				return out
			}
			count := 257 - l
			for j := 0; j < count; j++ {
				out = append(out, raw[i])
				if int64(len(out)) >= maxOut {
					return out
				}
			}
			i++
		}
	}
	return out
}

// filterNames returns /Filter, either a single name or an array, in application order.
func filterNames(dict *Dict, resolve func(Object) Object) []string {
	v := dict.Get("Filter")
	if resolve != nil {
		v = resolve(v)
	}
	switch t := v.(type) {
	case Name:
		return []string{string(t)}
	case Array:
		var out []string
		for _, item := range t {
			if n, ok := item.(Name); ok {
				out = append(out, string(n))
			}
		}
		return out
	}
	return nil
}

// flateDecode inflates zlib streams, returning the decoded prefix when
// corrupt. When zlib fails it falls back to raw deflate (non-conforming
// generators omit the 0x78 wrapper; same tolerance as poppler; verified on
// ArabicCIDTrueType/issue7101 in the full corpus -- deflate's self-terminating
// property naturally ignores trailing garbage from an oversized /Length).
// maxOut caps decompressed output (decompression-bomb defense, truncating at
// the limit; 1000x expansion is common).
func flateDecode(raw []byte, maxOut int64) []byte {
	if out := inflateZlib(raw, maxOut); len(out) > 0 {
		return out
	}
	return inflateRaw(raw, maxOut)
}

func inflateZlib(raw []byte, maxOut int64) []byte {
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	defer zr.Close()
	out, _ := copyCapped(zr, maxOut) // tolerant of truncation: keep decoded prefix
	return out
}

func inflateRaw(raw []byte, maxOut int64) []byte {
	fr := flate.NewReader(bytes.NewReader(raw))
	defer fr.Close()
	out, _ := copyCapped(fr, maxOut)
	return out
}

// copyCapped copies at most maxOut bytes, truncating excess.
func copyCapped(r io.Reader, maxOut int64) ([]byte, bool) {
	var buf bytes.Buffer
	_, _ = io.CopyN(&buf, r, maxOut+1) // read one extra byte to detect overflow
	truncated := int64(buf.Len()) > maxOut
	if truncated {
		buf.Truncate(int(maxOut))
	}
	return buf.Bytes(), truncated
}

// asciiHexDecode decodes hex streams ('>' terminates, whitespace ignored, trailing odd nibble padded with 0).
func asciiHexDecode(raw []byte) []byte {
	end := bytes.IndexByte(raw, '>')
	if end >= 0 {
		raw = raw[:end]
	}
	clean := make([]byte, 0, len(raw))
	for _, c := range raw {
		if !strings.ContainsRune(" \t\r\n\f\x00", rune(c)) {
			clean = append(clean, c)
		}
	}
	if len(clean)%2 == 1 {
		clean = append(clean, '0')
	}
	out := make([]byte, hex.DecodedLen(len(clean)))
	if _, err := hex.Decode(out, clean); err != nil {
		return nil
	}
	return out
}

// filterParmDict returns the /DecodeParms dict for the idx-th filter in the
// chain: a lone filter may use a single dict, and multiple filters use an array
// aligned by position. With a nil resolve, indirect references cannot be
// resolved and nil is returned (callers use default parameters).
func filterParmDict(dict *Dict, resolve func(Object) Object, idx int) *Dict {
	v := dict.Get("DecodeParms")
	if resolve != nil {
		v = resolve(v)
	}
	switch p := v.(type) {
	case *Dict:
		if idx == 0 {
			return p
		}
	case Array:
		if idx < len(p) {
			item := p[idx]
			if resolve != nil {
				item = resolve(item)
			}
			d, _ := item.(*Dict)
			return d
		}
	}
	return nil
}

// boolOf tolerantly reads a boolean.
func boolOf(v Object) bool {
	b, _ := v.(bool)
	return b
}

// applyPredictor applies inverse differencing to decompressed data per the
// /DecodeParms Predictor field. Supports Predictor 2 (TIFF) and 10-15 (PNG subset).
func applyPredictor(data []byte, dict *Dict, resolve func(Object) Object, idx int) []byte {
	predictor := 1
	colors, bpc, columns := 1, 8, 1
	parms := filterParmDict(dict, resolve, idx)
	if parms != nil {
		predictor = int(toInt(parms.Get("Predictor")))
		colors = intOrDefault(parms.Get("Colors"), 1)
		bpc = intOrDefault(parms.Get("BitsPerComponent"), 8)
		columns = intOrDefault(parms.Get("Columns"), 1)
	}
	if predictor <= 1 || data == nil {
		return data
	}
	switch {
	case predictor == 2:
		return tiffPredictor(data, colors, bpc, columns)
	case predictor >= 10 && predictor <= 15:
		return pngPredictor(data, colors, bpc, columns)
	}
	return data
}

// tiffPredictor implements Predictor 2 (per-component accumulation, BitsPerComponent=8).
func tiffPredictor(data []byte, colors, bpc, columns int) []byte {
	if bpc != 8 {
		return data // non-byte-aligned TIFF prediction unsupported; return as-is
	}
	if colors <= 0 || columns <= 0 {
		return data
	}
	out := make([]byte, len(data))
	rowLen := columns * colors
	for base := 0; base < len(data); base += rowLen {
		end := base + rowLen
		if end > len(data) {
			end = len(data)
		}
		for i := base; i < end; i++ {
			if i-base < colors {
				out[i] = data[i]
			} else {
				out[i] = data[i] + out[i-colors]
			}
		}
	}
	return out
}

// pngPredictor implements Predictor 10-15 (PNG filtering, each row prefixed by its filter type byte).
func pngPredictor(data []byte, colors, bpc, columns int) []byte {
	if bpc != 8 {
		return data
	}
	rowLen := columns * colors
	if rowLen == 0 {
		return nil
	}
	rows := len(data) / (rowLen + 1)
	if rows == 0 {
		return nil
	}
	out := make([]byte, rows*rowLen)
	prev := make([]byte, rowLen)
	for r := 0; r < rows; r++ {
		base := r * (rowLen + 1)
		ft := data[base]
		row := data[base+1 : base+1+rowLen]
		cur := out[r*rowLen : (r+1)*rowLen]
		for i := 0; i < rowLen; i++ {
			left := byte(0)
			if i >= colors {
				left = cur[i-colors]
			}
			up := prev[i]
			ul := byte(0)
			if i >= colors {
				ul = prev[i-colors]
			}
			switch ft {
			case 0: // None
				cur[i] = row[i]
			case 1: // Sub
				cur[i] = row[i] + left
			case 2: // Up
				cur[i] = row[i] + up
			case 3: // Average
				cur[i] = row[i] + byte((int(left)+int(up))/2)
			case 4: // Paeth
				cur[i] = row[i] + paeth(left, up, ul)
			default:
				cur[i] = row[i]
			}
		}
		copy(prev, cur)
	}
	return out
}

// paeth computes the PNG Paeth predictor.
func paeth(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa, pb, pc := abs(p-int(a)), abs(p-int(b)), abs(p-int(c))
	if pa <= pb && pa <= pc {
		return a
	}
	if pb <= pc {
		return b
	}
	return c
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// toInt tolerantly reads an integer.
func toInt(v Object) int64 {
	switch t := v.(type) {
	case Int:
		return int64(t)
	case Real:
		return int64(t)
	}
	return 0
}

// intOrDefault reads an integer attribute, returning def if missing.
func intOrDefault(v Object, def int) int {
	if n := toInt(v); n != 0 {
		return int(n)
	}
	return def
}

// lzwDecode decodes LZW (PDF variant: 12-bit max, code 256 ClearTable,
// 257 EOD, earlyChange advances the code width one code early around 4096).
func lzwDecode(raw []byte, earlyChange bool, maxOut int64) []byte {
	const (
		clearCode = 256
		eodCode   = 257
	)
	table := make(map[int]string, 4096)
	for i := 0; i < 256; i++ {
		table[i] = string([]byte{byte(i)})
	}
	var out []byte
	bitPos, codeLen := 0, 9
	prev := ""
	early := 1
	if !earlyChange {
		early = 0
	}
	nextCode := 258
	readCode := func() (int, bool) {
		if (bitPos+codeLen-early)/8 > len(raw) && bitPos+codeLen > len(raw)*8 {
			return 0, false
		}
		var v int
		for i := 0; i < codeLen; i++ {
			bit := bitPos + i
			if bit/8 >= len(raw) {
				return 0, false
			}
			if raw[bit/8]&(0x80>>byte(bit%8)) != 0 {
				v |= 1 << (codeLen - 1 - i)
			}
		}
		bitPos += codeLen
		return v, true
	}
	for {
		code, ok := readCode()
		if !ok {
			return out
		}
		if code == eodCode {
			return out
		}
		if code == clearCode {
			table = make(map[int]string, 4096)
			for i := 0; i < 256; i++ {
				table[i] = string([]byte{byte(i)})
			}
			codeLen, nextCode, prev = 9, 258, ""
			continue
		}
		entry, inTable := table[code]
		if !inTable {
			if prev == "" {
				return out
			}
			entry = prev + prev[:1]
		}
		out = append(out, entry...)
		if int64(len(out)) >= maxOut {
			return out // truncated at limit
		}
		if prev != "" && nextCode < 4096 {
			table[nextCode] = prev + entry[:1]
			nextCode++
			// earlyChange: widen the code one step early at 4096-1 entries (PDF variant).
			if nextCode+early >= 1<<codeLen && codeLen < 12 {
				codeLen++
			}
		}
		prev = entry
	}
}
