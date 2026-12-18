package syntax

import (
	"bytes"
	"compress/zlib"
	"testing"
)

// TestDecompressionBomb verifies the decompression cap: small high-expansion
// streams are truncated rather than exhausting memory (design chapter 12
// requirement; matches Limits.MaxStream docs, and this test locks filter-layer enforcement).
func TestDecompressionBomb(t *testing.T) {
	var raw bytes.Buffer
	zw := zlib.NewWriter(&raw)
	if _, err := zw.Write(make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	zw.Close()
	const cap = 64 << 10
	dict := NewDict()
	dict.Set("Filter", Name("FlateDecode"))
	got := decodeFilters(raw.Bytes(), dict, nil, Limits{MaxStream: cap})
	if int64(len(got)) != cap {
		t.Errorf("bomb output should be truncated to cap %d, got %d", cap, len(got))
	}
	for _, b := range got {
		if b != 0 {
			t.Fatal("truncated output should be the zero-byte prefix of the compressed data")
		}
	}

	// RunLength: 0xFE repeats the following byte 3 times; two pairs give 6
	// bytes (under the cap); four pairs give 12 bytes, truncated at cap 10.
	// A literal length byte is followed by length+1 bytes.
	if got := runLengthDecode([]byte{0xFE, 0x00, 0xFE, 0x00}, 10); len(got) != 6 {
		t.Errorf("RunLength below cap should not truncate: %d", len(got))
	}
	if got := runLengthDecode([]byte{0xFE, 0x00, 0xFE, 0x00, 0xFE, 0x00, 0xFE, 0x00}, 10); len(got) != 10 {
		t.Errorf("RunLength above cap should truncate: %d", len(got))
	}
	if got := runLengthDecode([]byte{2, 'a', 'b', 'c'}, 100); string(got) != "abc" {
		t.Errorf("RunLength literal length+1 = %q", got)
	}

	// LZW branch: decodeFilters decodes LZWDecode streams under MaxStream.
	lzwDict := NewDict()
	lzwDict.Set("Filter", Name("LZWDecode"))
	if got := decodeFilters(lzwBomb(), lzwDict, nil, Limits{MaxStream: 16}); len(got) > 16 {
		t.Errorf("decodeFilters LZW branch above cap should truncate: %d", len(got))
	}
	if got := lzwDecode([]byte{0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80}, true, 16); len(got) > 16 {
		t.Errorf("LZW above cap should truncate: %d", len(got))
	}
}

// lzwBomb builds a high-expansion LZW stream by repeating the same code.
func lzwBomb() []byte {
	// 9-bit LZW code stream of repeated literal 'a' (0x61), expanding hundreds of times.
	out := make([]byte, 64)
	for i := range out {
		out[i] = 0x86
	}
	return out
}
