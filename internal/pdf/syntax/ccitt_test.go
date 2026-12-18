package syntax

import (
	"bytes"
	"math/rand"
	"testing"
)

// ccittRunCodes 从码表反查 run→(码长, 码字) 的编码映射（测试专用编码器）。
// 终止码 0..63 与 makeup 64..2560 同表混存，按值区分。
func ccittRunCodes(m map[int][2]int, tables [][2]int, idx2cw func(idx, bits int) int) {
	for i, p := range tables {
		if p[0] <= 0 || p[1] < 0 {
			continue
		}
		cw := [2]int{p[0], idx2cw(i, p[0])}
		if old, ok := m[p[1]]; ok && old != cw {
			panic("ccitt 码表自检失败：同值不同码")
		}
		m[p[1]] = cw
	}
}

// ccittCodes 汇总白/黑全部码字（含 makeup）。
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

// ccittBitWriter 为测试用 MSB 在前的位流写入器。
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

// ccittEncRun 编码一个游程：makeup 与终止码组合。
func ccittEncRun(w *ccittBitWriter, r int, term, makeup map[int][2]int) {
	for r > 64 {
		m := (r / 64) * 64
		if m == r {
			m -= 64
		}
		w.code(makeup[m][0], makeup[m][1])
		r -= m
	}
	if r == 64 { // 整 64 以 makeup(64)+终止(0) 收口（终止码最大 63）
		w.code(makeup[64][0], makeup[64][1])
		w.code(term[0][0], term[0][1])
		return
	}
	w.code(term[r][0], term[r][1])
}

// ccittEnc1D 按白黑交替游程编码一行（G3 一维）。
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

// ccittExpected 由游程序列构造期望位图行字节（1=白，MSB 在前）。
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
		t.Fatalf("%s: 解码不一致\n got %x\nwant %x", name, got, want)
	}
}

// ccittEOLCode 为行结束码 000000000001 的 (位数, 码值)。
var ccittEOLCode = [2]int{12, 0b000000000001}

// 2D 模式码（T.6）：P=0001、H=001、V0=1、VR1=011、VL1=010、VR2=000011、VL2=000010。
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

// TestCCITTG3ID G3 一维回路：多行、行字节补齐、宽游程 makeup。
func TestCCITTG3ID(t *testing.T) {
	white, black := ccittCodes()
	const columns = 144 // 行游程和恒等于列数；≥64 的游程触发 makeup
	rows := [][]int{
		{4, 6, 134},
		{144},
		{2, 21, 1, 120},
		{70, 64, 10}, // 白 70 = makeup 64 + 终止 6；黑 64 = makeup 64 + 终止 0
	}
	var bw ccittBitWriter
	for _, runs := range rows {
		ccittEnc1D(&bw, runs, white, black)
	}
	p := ccittParms{columns: columns, endOfBlock: true}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "G3-1D", got, ccittExpected(columns, rows))
}

// TestCCITTG42D G4 二维回路：H/V0 逐段构造两行同形位图。
func TestCCITTG42D(t *testing.T) {
	// 行 1（虚白参考线）：H + 白4 + 黑4，余段 V0 对齐参考线（白 8）。
	// 行 2：三个 V0 复制参考行。
	var bw ccittBitWriter
	h := ccitt2DCodes["H"]
	v0 := ccitt2DCodes["V0"]
	bw.code(h[0], h[1])
	bw.code(4, 0b1011) // 白 4
	bw.code(3, 0b011)  // 黑 4
	bw.code(v0[0], v0[1])
	bw.code(v0[0], v0[1])
	bw.code(v0[0], v0[1])
	p := ccittParms{k: -1, columns: 16, endOfBlock: true}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "G4-2D", got, []byte{0xF0, 0xFF, 0xF0, 0xFF})
}

// TestCCITTG4Modes G4 全模式回路：H/V0/VL2 混合行序列。
func TestCCITTG4Modes(t *testing.T) {
	white, black := ccittCodes()
	const columns = 32
	var bw ccittBitWriter
	encH := func(wr, br int) { // H 模式的一段（白 wr 黑 br）
		h := ccitt2DCodes["H"]
		bw.code(h[0], h[1])
		ccittEncRun(&bw, wr, white, white)
		ccittEncRun(&bw, br, black, black)
	}
	v := func(name string) {
		c := ccitt2DCodes[name]
		bw.code(c[0], c[1])
	}
	encH(8, 4)  // 行 1：白8 黑4，V0 收尾到 32（用 1 个 V0）
	v("V0")     // 行 2 V0×3 复制（连同上行收尾共 4 个 V0）
	v("V0")     //
	v("V0")     //
	v("V0")     //
	encH(12, 4) // 行 3：白12 黑4（黑右移 4），V0 收尾
	v("V0")     // 行 3 = [12,4,16]
	v("V0")     // 行 4：白12（V0）+ VL2（黑 2）+ H 白2 黑4 + V0 收尾
	v("VL2")    //   黑游程左移 2
	encH(2, 4)  //
	v("V0")     //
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

// TestCCITTBlackIs1 极性：BlackIs1 输出整体取反。
func TestCCITTBlackIs1(t *testing.T) {
	white, black := ccittCodes()
	var bw ccittBitWriter
	ccittEnc1D(&bw, []int{4, 4, 8}, white, black)
	p := ccittParms{columns: 16, endOfBlock: true, blackIs1: true}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "BlackIs1", got, []byte{0x0F, 0x00})
}

// TestCCITTEOL EOL 终止的 G3 一维：EndOfLine 严格模式。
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

// TestCCITTK2DTag K>0 混合模式：EOL 后标记位区分一维/二维行。
func TestCCITTK2DTag(t *testing.T) {
	white, black := ccittCodes()
	const columns = 24
	var bw ccittBitWriter
	// 行 1：EOL + '1'（一维）+ 游程。
	bw.code(ccittEOLCode[0], ccittEOLCode[1])
	bw.bit(1)
	ccittEnc1D(&bw, []int{4, 6, 14}, white, black)
	// 行 2：EOL + '0'（二维）+ V0×3（复制行 1）。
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

// TestCCITTByteAlign EncodedByteAlign：行起始对齐字节边界。
func TestCCITTByteAlign(t *testing.T) {
	white, black := ccittCodes()
	const columns = 24
	var bw ccittBitWriter
	for i := 0; i < 3; i++ {
		ccittEnc1D(&bw, []int{4, 6, 14}, white, black)
		for bw.n != 0 { // 行间补零到字节边界
			bw.bit(0)
		}
	}
	p := ccittParms{columns: columns, encodedByteAlign: true, endOfBlock: true}
	rows := [][]int{{4, 6, 14}, {4, 6, 14}, {4, 6, 14}}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "ByteAlign", got, ccittExpected(columns, rows))
}

// TestCCITTNoEndOfBlock EndOfBlock=false：前缀搜索路径（findTableCode）。
func TestCCITTNoEndOfBlock(t *testing.T) {
	white, black := ccittCodes()
	const columns = 24
	var bw ccittBitWriter
	ccittEnc1D(&bw, []int{4, 6, 14}, white, black)
	p := ccittParms{columns: columns, endOfBlock: false, rows: 1}
	got := ccittFaxDecode(bw.bytes(), p, 1<<30)
	ccittWant(t, "NoEOFB", got, ccittExpected(columns, [][]int{{4, 6, 14}}))
}

// TestCCITTGarbageNoPanic 垃圾流不 panic 且输出有界。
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
			t.Fatalf("输出超限")
		}
	}
}

// TestCCITTRowsLimit Rows 声明封顶输出行数。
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

// TestDecodeFiltersCCITT 经 decodeFilters 端到端：单滤镜与滤镜数组按位
// 对齐的 /DecodeParms。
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

	// 单滤镜 + 单字典参数。
	dict := NewDict()
	dict.Set("Filter", Name("CCITTFaxDecode"))
	dict.Set("DecodeParms", parms(nil))
	got := decodeFilters(raw, dict, nil, Limits{MaxStream: 1 << 20})
	ccittWant(t, "单滤镜", got, want)

	// 滤镜数组 + 参数数组按位对齐：先 RunLength 再 CCITT（首项参数 null）。
	rl := append([]byte{byte(len(raw) - 1)}, raw...) // 字面量长度字节=字节数-1
	rl = append(rl, 128)                             // EOD
	dict2 := NewDict()
	dict2.Set("Filter", Array{Name("RunLengthDecode"), Name("CCITTFaxDecode")})
	dict2.Set("DecodeParms", Array{nil, parms(nil)})
	got = decodeFilters(rl, dict2, nil, Limits{MaxStream: 1 << 20})
	ccittWant(t, "参数数组", got, want)

	// BlackIs1 参数贯穿 + 缩写名 CCF。
	dict3 := NewDict()
	dict3.Set("Filter", Name("CCF"))
	dict3.Set("DecodeParms", parms(map[string]Object{"BlackIs1": true}))
	got = decodeFilters(raw, dict3, nil, Limits{MaxStream: 1 << 20})
	ccittWant(t, "BlackIs1", got, []byte{0x0F, 0x00})

	// BlackIs1 导出助手（owl 1bpp 展开用）。
	if !BlackIs1(dict3, nil) {
		t.Fatalf("BlackIs1 助手应报告 true")
	}
	if BlackIs1(dict, nil) {
		t.Fatalf("无 BlackIs1 声明应报告 false")
	}
}
