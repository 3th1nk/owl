package syntax

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"encoding/hex"
	"io"
	"strings"
)

// DecodeFilterData 对内存中的编码数据按字典的 /Filter 链与预测器解码
// （供内联图像等非间接流使用；resolve 可为 nil，默认原样解引用）。
func DecodeFilterData(raw []byte, dict *Dict, resolve func(Object) Object, limits Limits) []byte {
	if resolve == nil {
		resolve = func(v Object) Object { return v }
	}
	return decodeFiltersStream(raw, dict, resolve, limits, nil)
}

// decodeFilters 按 /Filter 链解码流数据（无外部流读取回调）。
func decodeFilters(raw []byte, dict *Dict, resolve func(Object) Object, limits Limits) []byte {
	return decodeFiltersStream(raw, dict, resolve, limits, nil)
}

// decodeFiltersStream 同 decodeFilters，readStream 用于读取
// /JBIG2Globals 等外部参照流的解码数据（nil 时此类滤镜跳过）。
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
			// JPEG 数据：文本路径不解码像素，原样保留供渲染层使用。
			return out
		default:
			// 未知滤镜：返回当前结果，消费方按内容自行降级。
			return out
		}
		if int64(len(out)) > maxOut {
			out = out[:maxOut] // 超限截断：滤波链后续步不再有意义
			return applyPredictor(out, dict, resolve)
		}
	}
	// 预测器作用于滤镜链之后（/DecodeParms）。
	return applyPredictor(out, dict, resolve)
}

// ascii85Decode 解码 ASCII85（'~>' 结束、'z' 简写零组）。
func ascii85Decode(raw []byte) []byte {
	var out []byte
	group := make([]byte, 0, 5)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c == '~': // 结束标记
			if len(group) > 0 {
				out = append(out, finalizeA85(group)...)
			}
			return out
		case c == 'z' && len(group) == 0: // 四个零字节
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

// finalizeA85 处理尾部不完整的组（补 'u' 后取前 n-1 字节）。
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

// runLengthDecode 解码 RunLength（257 长度值：0–127 字面、129–255 重复、
// 128 EOD）。maxOut 为输出上限，超限截断。
func runLengthDecode(raw []byte, maxOut int64) []byte {
	var out []byte
	for i := 0; i < len(raw); {
		l := int(raw[i])
		i++
		switch {
		case l < 128:
			if i+l > len(raw) {
				return out
			}
			out = append(out, raw[i:i+l]...)
			i += l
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

// filterNames 取 /Filter 为单一名字或数组的情况，按应用顺序。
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

// flateDecode 解压 zlib 流；损坏时返回已解出的前缀。zlib 失败时
// 回退裸 deflate（非规范生成器漏写 0x78 包装，poppler 同款容错；
// 全量语料 ArabicCIDTrueType/issue7101 实测——deflate 自终结特性
// 使 /Length 偏大的尾部垃圾被自然忽略）。maxOut 为解压输出上限
// （压缩炸弹防御，超限截断——解压输出 1000 倍膨胀很常见）。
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
	out, _ := copyCapped(zr, maxOut) // 截断容错：保留已解出部分
	return out
}

func inflateRaw(raw []byte, maxOut int64) []byte {
	fr := flate.NewReader(bytes.NewReader(raw))
	defer fr.Close()
	out, _ := copyCapped(fr, maxOut)
	return out
}

// copyCapped 拷贝至多 maxOut 字节；超限截断。
func copyCapped(r io.Reader, maxOut int64) ([]byte, bool) {
	var buf bytes.Buffer
	_, _ = io.CopyN(&buf, r, maxOut+1) // 多读一字节探测超限
	truncated := int64(buf.Len()) > maxOut
	if truncated {
		buf.Truncate(int(maxOut))
	}
	return buf.Bytes(), truncated
}

// asciiHexDecode 解码十六进制流（'>' 结束，空白忽略，尾半字节补 0）。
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

// filterParmDict 取滤镜链第 idx 个滤镜对应的 /DecodeParms 字典：单滤镜
// 可为单字典，多滤镜时数组按位置对齐。resolve 为 nil 时间接引用解不出，
// 返回 nil（消费方按缺省参数处理）。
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

// boolOf 宽容取布尔值。
func boolOf(v Object) bool {
	b, _ := v.(bool)
	return b
}

// applyPredictor 按 /DecodeParms 的 Predictor 字段对解压后的数据做
// 差分还原。支持 Predictor 2（TIFF）与 10–15（PNG 子集）。
func applyPredictor(data []byte, dict *Dict, resolve func(Object) Object) []byte {
	predictor := 1
	colors, bpc, columns := 1, 8, 1
	parms := filterParmDict(dict, resolve, 0)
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

// tiffPredictor 实现 Predictor 2（逐样本字节累加，BitsPerComponent=8）。
func tiffPredictor(data []byte, colors, bpc, columns int) []byte {
	if bpc != 8 {
		return data // 非字节对齐的 TIFF 预测不支持，原样返回
	}
	out := make([]byte, len(data))
	rowLen := columns * colors
	for row := 0; row*rowLen < len(data); row++ {
		base := row * rowLen
		end := base + rowLen
		if end > len(data) {
			end = len(data)
		}
		pred := byte(0)
		for i := base; i < end; i++ {
			if (i-base)%colors == 0 {
				pred = data[i]
			} else {
				pred = byte(data[i] + pred)
			}
			out[i] = pred
		}
	}
	return out
}

// pngPredictor 实现 Predictor 10–15（PNG 过滤，每行首字节为过滤类型）。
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

// paeth 计算 PNG Paeth 预测值。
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

// toInt 宽容取整数。
func toInt(v Object) int64 {
	switch t := v.(type) {
	case Int:
		return int64(t)
	case Real:
		return int64(t)
	}
	return 0
}

// intOrDefault 取整数属性，缺失返回缺省。
func intOrDefault(v Object, def int) int {
	if n := toInt(v); n != 0 {
		return int(n)
	}
	return def
}

// lzwDecode 解码 LZW（PDF 变体：12 位上限、码 256 ClearTable、
// 257 EOD、earlyChange 使每 4096 后提前 1 位换码长）。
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
			return out // 超限截断
		}
		if prev != "" && nextCode < 4096 {
			table[nextCode] = prev + entry[:1]
			nextCode++
			// earlyChange：条目数达到 4096-1 时提前扩位（PDF 变体）。
			if nextCode+early >= 1<<codeLen && codeLen < 12 {
				codeLen++
			}
		}
		prev = entry
	}
}
