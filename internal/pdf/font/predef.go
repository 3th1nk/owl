package font

// 预定义 CMap 支持：/Encoding 为预定义 CMap 名（GBK-EUC-H、
// 90ms-RKSJ-H 等）的 Type0 字体，无 ToUnicode 时按规范 9.10.2 两级
// 映射提取文本——code →(编码 CMap)→ CID →(Adobe-{Ordering}-UCS2)
// → Unicode。数据源 adobe-type-tools/cmap-resources（BSD-3-Clause，
// Adobe 版权声明见 NOTICE），经 tools/gen-cmaps.py 离线转换为压缩
// 内嵌表（bcmap 的 Brotli+varint 链路不进运行时）。

import (
	"bytes"
	"compress/zlib"
	_ "embed"
	"encoding/binary"
	"io"
	"sort"
)

//go:embed cmaps.bin
var cmapsBin []byte

type predefRange struct {
	lo, hi, dst uint32
}

// predefTable 为一张映射表：code→CID（width 为默认码宽，0=混合码宽，
// 由 spaces 决定 1/2 字节切分）或 CID→Unicode（dst 为起始 Unicode，
// 区间内线性偏移；width 无意义恒 0）。
type predefTable struct {
	width  int
	spaces [][2]uint32
	ranges []predefRange
}

var (
	predefCodeTables map[string]*predefTable // /Encoding 名 → code→CID
	predefUniTables  map[string]*predefTable // Ordering（GB1/Japan1/CNS1/Korea1）→ CID→Unicode
)

func init() {
	raw, err := zlib.NewReader(bytes.NewReader(cmapsBin))
	if err != nil {
		return
	}
	data, err := io.ReadAll(raw)
	if err != nil {
		return
	}
	_ = data
	parsePredef(data)
}

func parsePredef(data []byte) {
	predefCodeTables = map[string]*predefTable{}
	predefUniTables = map[string]*predefTable{}
	be := binary.LittleEndian
	if len(data) < 4 {
		return
	}
	n := int(be.Uint32(data))
	pos := 4
	for i := 0; i < n && pos+9 <= len(data); i++ {
		nameLen := int(data[pos])
		pos++
		if pos+nameLen+10 > len(data) {
			return
		}
		name := string(data[pos : pos+nameLen])
		pos += nameLen
		kind := int(data[pos])
		width := int(int8(data[pos+1]))
		pos += 2
		nSpaces := int(be.Uint32(data[pos:]))
		pos += 4
		if pos+8*nSpaces+4 > len(data) {
			return
		}
		t := &predefTable{width: width}
		for s := 0; s < nSpaces; s++ {
			lo := be.Uint32(data[pos:])
			hi := be.Uint32(data[pos+4:])
			pos += 8
			t.spaces = append(t.spaces, [2]uint32{lo, hi})
		}
		nRanges := int(be.Uint32(data[pos:]))
		pos += 4
		if pos+12*nRanges > len(data) {
			return
		}
		for r := 0; r < nRanges; r++ {
			t.ranges = append(t.ranges, predefRange{
				lo:  be.Uint32(data[pos:]),
				hi:  be.Uint32(data[pos+4:]),
				dst: be.Uint32(data[pos+8:]),
			})
			pos += 12
		}
		sort.Slice(t.ranges, func(a, b int) bool { return t.ranges[a].lo < t.ranges[b].lo })
		if kind == 0 {
			predefCodeTables[name] = t
		} else {
			predefUniTables[name] = t
		}
	}
}

// PredefEncodingNames 返回内置的预定义 /Encoding 名（诊断用）。
func PredefEncodingNames() []string {
	names := make([]string, 0, len(predefCodeTables))
	for n := range predefCodeTables {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// PredefOrderings 返回内置的 CID→Unicode Ordering 名（诊断用）。
func PredefOrderings() []string {
	names := make([]string, 0, len(predefUniTables))
	for n := range predefUniTables {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// predefCodeTable 取 /Encoding 名对应的 code→CID 表。
func predefCodeTable(name string) *predefTable {
	return predefCodeTables[name]
}

// predefUniTable 取 Ordering 对应的 CID→Unicode 表。
func predefUniTable(ordering string) *predefTable {
	return predefUniTables[ordering]
}

// codeWidthAt 判定字节流 pos 处的码宽：2 字节 codespace 命中优先，
// 否则 1 字节。t.width 非 0（单码宽表）恒返回 width。
func (t *predefTable) codeWidthAt(data []byte, pos int) int {
	if t.width != 0 {
		return t.width
	}
	if pos < len(data) {
		b0 := uint32(data[pos])
		b1 := uint32(0)
		hasB1 := pos+1 < len(data)
		if hasB1 {
			b1 = uint32(data[pos+1])
		}
		for _, sp := range t.spaces {
			span := sp[1] - sp[0]
			if span == 0 {
				continue
			}
			if hasB1 && sp[0] <= b0<<8|b1 && b0<<8|b1 <= sp[1] {
				return 2
			}
		}
	}
	return 1
}

// codeToCID 按表把码映射为 CID（二分）。
func (t *predefTable) codeToCID(code uint32) (uint32, bool) {
	i := sort.Search(len(t.ranges), func(i int) bool { return t.ranges[i].hi >= code })
	if i < len(t.ranges) && t.ranges[i].lo <= code && code <= t.ranges[i].hi {
		return t.ranges[i].dst + (code - t.ranges[i].lo), true
	}
	return 0, false
}

// cidToUnicode 按 Ordering 表把 CID 映射为 Unicode。
func (t *predefTable) cidToUnicode(cid uint32) (rune, bool) {
	i := sort.Search(len(t.ranges), func(i int) bool { return t.ranges[i].hi >= cid })
	if i < len(t.ranges) && t.ranges[i].lo <= cid && cid <= t.ranges[i].hi {
		return rune(t.ranges[i].dst + (cid - t.ranges[i].lo)), true
	}
	return 0, false
}

// decodeCodes 按 codespace 切码：混合码宽流逐字节贪心匹配
// （2 字节 codespace 命中优先）。
func (t *predefTable) decodeCodes(data []byte) []uint32 {
	var out []uint32
	for pos := 0; pos < len(data); {
		w := t.codeWidthAt(data, pos)
		if pos+w > len(data) {
			w = 1
		}
		var code uint32
		for i := 0; i < w; i++ {
			code = code<<8 | uint32(data[pos+i])
		}
		out = append(out, code)
		pos += w
	}
	return out
}
