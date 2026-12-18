package syntax

import (
	"bytes"
	"math/rand"
	"testing"
)

// ccittRunCodes reverse-looks up run -> (code length, codeword) from a code table (test-only encoder).
// Terminating codes 0..63 and makeup codes 64..2560 share the table and are distinguished by value.
func ccittRunCodes(m map[int][2]int, tables [][2]int, idx2cw func(idx, bits int) int) {
	for i, p := range tables {
		if p[0] <= 0 || p[1] < 0 {
			continue
		}
		cw := [2]int{p[0], idx2cw(i, p[0])}
		if old, ok := m[p[1]]; ok && old != cw {
			panic("ccitt code table self-check failed: same value with different codewords")
		}
		m[p[1]] = cw
	}
}

// ccittCodes collects all white/black codewords (including makeup).
func ccittCodes() (white, black map[int][2]int) {
	white = map[int][2]int{}
	ccittRunCodes(white, ccittWhiteTable1[:], func(i, bits int) int { return i >> (12 - bits) })
	ccittRunCodes(white, ccittWhiteTable2[:], func(i, bits int) int { return (i << 3) >> (12 - bits) })
	black = map[int][2]int{}
	ccittRunCodes(black, ccittBlackTable1[:], func(i, bits int) int { return i >> (13 - bits) })
	ccittRunCodes(black, ccittBlackTable2[:], func(i, bits int) int { return ((i + 64) << 1) >> (13 - bits) })
	ccittRunCodes(black, ccittBlackTable3[:], func(i, bits int) int { return (i << 7) >> (13 - bits) })
	return white, black
}

// ccittBitWriter is a test-only MSB-first bitstream writer.
type ccittBitWriter struct {
	buf []byte
	cur byte
	n   int
}

func (w *ccittBitWriter) code(bits, cw int) {
	for i := bits - 1; i >= 0; i-- {
		w.cur = w.cur<<1 | byte((cw>>uint(i))&1)
		w.n++
		if w.n == 8 {
			w.buf = append(w.buf, w.cur)
			w.cur, w.n = 0, 0
		}
	}
}

func (w *ccittBitWriter) bit(b byte) { w.code(1, int(b)) }

func (w *ccittBitWriter) bytes() []byte {
	out := w.buf
	if w.n > 0 {
		out = append(out, w.cur<<(8-uint(w.n)))
	}
	return out
}

// ccittEncRun encodes one run: makeup and terminating code combination.
func ccittEncRun(w *ccittBitWriter, r int, term, makeup map[int][2]int) {
	for r > 64 {
		m := (r / 64) * 64
		if m == r {
			m -= 64
		}
		w.code(makeup[m][0], makeup[m][1])
		r -= m
	}
	if r == 64 { // exact 64 is closed with makeup(64) + term(0) (max terminating code is 63)
		w.code(makeup[64][0], makeup[64][1])
		w.code(term[0][0], term[0][1])
		return
	}
	w.code(term[r][0], term[r][1])
}

// ccittEnc1D encodes one row from alternating white/black runs (G3 1D).
func ccittEnc1D(w *ccittBitWriter, runs []int, white, black map[int][2]int) {
	isWhite := true
	for _, r := range runs {
		if isWhite {
			ccittEncRun(w, r, white, white)
		} else {
			ccittEncRun(w, r, black, black)
		}
		isWhite = !isWhite
	}
}

// ccittExpected builds expected bitmap row bytes from runs (1=white, MSB first).
func ccittExpected(columns int, rows [][]int) []byte {
	rowBytes := (columns + 7) / 8
	out := make([]byte, 0, rowBytes*len(rows))
	for _, runs := range rows {
		row := make([]byte, rowBytes)
		x := 0
		white := true
		for _, r := range runs {
			for i := 0; i < r; i++ {
				if white && x < columns {
					row[x/8] |= 1 << (7 - uint(x%8))
				}
				x++
			}
			white = !white
		}
		out = append(out, row...)
	}
	return out
}

func ccittWant(t *testing.T, name string, got, want []byte) {
	t.Helper()
	if !bytes.Equal(got, want) {
		t.Fatalf("%s: decode mismatch\n got %x\nwant %x", name, got, want)
	}
}

// ccittEOLCode is the (bit count, code value) of the end-of-line code 000000000001.
var ccittEOLCode = [2]int{12, 0b000000000001}

// 2D mode codes (T.6): P=0001, H=001, V0=1, VR1=011, VL1=010, VR2=000011, VL2=000010.
var ccitt2DCodes = map[string][2]int{
	"P":   {4, 0b0001},
	"H":   {3, 0b001},
	"V0":  {1, 0b1},
	"VR1": {3, 0b011},
	"VL1": {3, 0b010},
	"VR2": {6, 0b000011},
	"VL2": {6, 0b000010},
	"VR3": {7, 0b0000011},
	"VL3": {7, 0b0000010},
}

// TestCCITTG3ID exercises G3 1D: multiple rows, row byte padding, wide-run makeup.
func TestCCITTG3ID(t *testing.T) {
	white, black := ccittCodes()
	const columns = 144 // row run sum equals columns; runs >= 64 trigger makeup
	rows := [][]int{
		{4, 6, 134},
		{144},
		{2, 21, 1, 120},
		{70, 64, 10}, // white 70 = makeup 64 + term 6; black 64 = makeup 64 + term 0
	}
	var bw ccittBitWriter
	for _, runs := range rows {
		ccittEnc1D(&bw, runs, white, black)
	}
	p := ccittParms{columns: columns, endOfBlock: true}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "G3-1D", got, ccittExpected(columns, rows))
}

// TestCCITTG42D exercises G4 2D: H/V0 segment-by-segment construction of two identical bitmap rows.
func TestCCITTG42D(t *testing.T) {
	// Row 1 (imaginary white reference line): H + white 4 + black 4, remaining runs V0 aligned to reference (white 8).
	// Row 2: three V0s copy the reference row.
	var bw ccittBitWriter
	h := ccitt2DCodes["H"]
	v0 := ccitt2DCodes["V0"]
	bw.code(h[0], h[1])
	bw.code(4, 0b1011) // white 4
	bw.code(3, 0b011)  // black 4
	bw.code(v0[0], v0[1])
	bw.code(v0[0], v0[1])
	bw.code(v0[0], v0[1])
	p := ccittParms{k: -1, columns: 16, endOfBlock: true}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "G4-2D", got, []byte{0xF0, 0xFF, 0xF0, 0xFF})
}

// TestCCITTG4Modes exercises all G4 modes: mixed H/V0/VL2 row sequence.
func TestCCITTG4Modes(t *testing.T) {
	white, black := ccittCodes()
	const columns = 32
	var bw ccittBitWriter
	encH := func(wr, br int) { // one H-mode segment (white wr, black br)
		h := ccitt2DCodes["H"]
		bw.code(h[0], h[1])
		ccittEncRun(&bw, wr, white, white)
		ccittEncRun(&bw, br, black, black)
	}
	v := func(name string) {
		c := ccitt2DCodes[name]
		bw.code(c[0], c[1])
	}
	encH(8, 4) // row 1: white 8 black 4, V0 closes to 32 (1 V0)
	v("V0")    // row 2: 3 V0s copy (4 V0s total including row 1's closing V0)
	v("V0")
	v("V0")
	v("V0")
	encH(12, 4) // row 3: white 12 black 4 (black right by 4), V0 closes
	v("V0")     // row 3 = [12,4,16]
	v("V0")     // row 4: white 12 (V0) + VL2 (black 2) + H white 2 black 4 + V0 closes
	v("VL2")    // black run shifts left by 2
	encH(2, 4)
	v("V0")
	rows := [][]int{
		{8, 4, 20},
		{8, 4, 20},
		{12, 4, 16},
		{12, 2, 2, 4, 12},
	}
	p := ccittParms{k: -1, columns: columns, endOfBlock: true}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "G4-Modes", got, ccittExpected(columns, rows))
}

// TestCCITTBlackIs1 polarity: BlackIs1 inverts the whole output.
func TestCCITTBlackIs1(t *testing.T) {
	white, black := ccittCodes()
	var bw ccittBitWriter
	ccittEnc1D(&bw, []int{4, 4, 8}, white, black)
	p := ccittParms{columns: 16, endOfBlock: true, blackIs1: true}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "BlackIs1", got, []byte{0x0F, 0x00})
}

// TestCCITTEOL G3 1D with EOL termination: EndOfLine strict mode.
func TestCCITTEOL(t *testing.T) {
	white, black := ccittCodes()
	const columns = 24
	rows := [][]int{{4, 6, 14}, {24}}
	var bw ccittBitWriter
	for _, runs := range rows {
		bw.code(ccittEOLCode[0], ccittEOLCode[1])
		ccittEnc1D(&bw, runs, white, black)
	}
	p := ccittParms{columns: columns, endOfLine: true, endOfBlock: true}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "EOL", got, ccittExpected(columns, rows))
}

// TestCCITTK2DTag K>0 mixed mode: tag bit after EOL distinguishes 1D/2D rows.
func TestCCITTK2DTag(t *testing.T) {
	white, black := ccittCodes()
	const columns = 24
	var bw ccittBitWriter
	// Row 1: EOL + '1' (1D) + runs.
	bw.code(ccittEOLCode[0], ccittEOLCode[1])
	bw.bit(1)
	ccittEnc1D(&bw, []int{4, 6, 14}, white, black)
	// Row 2: EOL + '0' (2D) + 3 V0s (copy row 1).
	bw.code(ccittEOLCode[0], ccittEOLCode[1])
	bw.bit(0)
	for i := 0; i < 3; i++ {
		bw.code(1, 1)
	}
	p := ccittParms{k: 1, columns: columns, endOfLine: true, endOfBlock: true}
	rows := [][]int{{4, 6, 14}, {4, 6, 14}}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "K2D-Tag", got, ccittExpected(columns, rows))
}

// TestCCITTByteAlign EncodedByteAlign: each row starts on a byte boundary.
func TestCCITTByteAlign(t *testing.T) {
	white, black := ccittCodes()
	const columns = 24
	var bw ccittBitWriter
	for i := 0; i < 3; i++ {
		ccittEnc1D(&bw, []int{4, 6, 14}, white, black)
		for bw.n != 0 { // pad zeros to byte boundary between rows
			bw.bit(0)
		}
	}
	p := ccittParms{columns: columns, encodedByteAlign: true, endOfBlock: true}
	rows := [][]int{{4, 6, 14}, {4, 6, 14}, {4, 6, 14}}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "ByteAlign", got, ccittExpected(columns, rows))
}

// TestCCITTNoEndOfBlock EndOfBlock=false: prefix search path (findTableCode).
func TestCCITTNoEndOfBlock(t *testing.T) {
	white, black := ccittCodes()
	const columns = 24
	var bw ccittBitWriter
	ccittEnc1D(&bw, []int{4, 6, 14}, white, black)
	p := ccittParms{columns: columns, endOfBlock: false, rows: 1}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "NoEOFB", got, ccittExpected(columns, [][]int{{4, 6, 14}}))
}

// TestCCITTGarbageNoPanic garbage streams do not panic and output is bounded.
func TestCCITTGarbageNoPanic(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	params := []ccittParms{
		{columns: 1728},
		{k: -1, columns: 1728},
		{k: 2, columns: 100, endOfLine: true, encodedByteAlign: true},
		{columns: 40, endOfBlock: false, rows: 5},
		{columns: 1},
	}
	for i := 0; i < 300; i++ {
		raw := make([]byte, rng.Intn(64))
		rng.Read(raw)
		p := params[i%len(params)]
		if out := ccittFaxDecode(raw, p, 1<<16); int64(len(out)) > 1<<16 {
			t.Fatalf("output exceeds limit")
		}
	}
}

// TestCCITTRowsLimit declared Rows caps output row count.
func TestCCITTRowsLimit(t *testing.T) {
	white, black := ccittCodes()
	var bw ccittBitWriter
	for i := 0; i < 5; i++ {
		ccittEnc1D(&bw, []int{4, 4, 8}, white, black)
	}
	p := ccittParms{columns: 16, rows: 2}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "RowsLimit", got, bytes.Repeat([]byte{0xF0, 0xFF}, 2))
}

// TestDecodeFiltersCCITT end-to-end via decodeFilters: single filter and filter array
// with positionally aligned /DecodeParms.
func TestDecodeFiltersCCITT(t *testing.T) {
	white, black := ccittCodes()
	var bw ccittBitWriter
	ccittEnc1D(&bw, []int{4, 4, 8}, white, black)
	raw := bw.bytes()
	want := []byte{0xF0, 0xFF}

	parms := func(extra map[string]Object) *Dict {
		d := NewDict()
		d.Set("K", Int(0))
		d.Set("Columns", Int(16))
		for k, v := range extra {
			d.Set(k, v)
		}
		return d
	}

	// Single filter + single dict parameter.
	dict := NewDict()
	dict.Set("Filter", Name("CCITTFaxDecode"))
	dict.Set("DecodeParms", parms(nil))
	got := decodeFilters(raw, dict, nil, Limits{MaxStream: 1 << 20})
	ccittWant(t, "single filter", got, want)

	// Filter array + positionally aligned parameter array: RunLength then CCITT (first param null).
	rl := append([]byte{byte(len(raw) - 1)}, raw...) // literal length byte = byte count - 1
	rl = append(rl, 128)                             // EOD
	dict2 := NewDict()
	dict2.Set("Filter", Array{Name("RunLengthDecode"), Name("CCITTFaxDecode")})
	dict2.Set("DecodeParms", Array{nil, parms(nil)})
	got = decodeFilters(rl, dict2, nil, Limits{MaxStream: 1 << 20})
	ccittWant(t, "parm array", got, want)

	// BlackIs1 parameter passes through + abbreviated name CCF.
	dict3 := NewDict()
	dict3.Set("Filter", Name("CCF"))
	dict3.Set("DecodeParms", parms(map[string]Object{"BlackIs1": true}))
	got = decodeFilters(raw, dict3, nil, Limits{MaxStream: 1 << 20})
	ccittWant(t, "BlackIs1", got, []byte{0x0F, 0x00})

	// BlackIs1 exported helper (used by owl 1bpp expansion).
	if !BlackIs1(dict3, nil) {
		t.Fatalf("BlackIs1 helper should report true")
	}
	if BlackIs1(dict, nil) {
		t.Fatalf("missing BlackIs1 entry should report false")
	}
}
