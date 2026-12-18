package font

// 预定义 CMap 支持：/Encoding 为预定义 CMap 名（GBK-EUC-H、
// 90ms-RKSJ-H、UniGB-UCS2-H 等）的 Type0 字体，无 ToUnicode 时按
// 规范 9.10.2 两级映射提取文本——code →(编码 CMap)→ CID →
// (Adobe-{Ordering}) → Unicode。数据源 adobe-type-tools/
// cmap-resources（BSD-3-Clause，Adobe 版权声明见 NOTICE）：编码表
// 取各 CMap 文件，Ordering 全表取各 collection 的 cid2code.txt
// （UniXX-UCS2 反转口径废弃——不含 supplement 拉丁区），经
// tools/gen-cmaps.py 离线转换为 varint 增量压缩表（bcmap 的
// Brotli+varint 链路不进运行时）。目录常驻，表 blob 按需解析。

import (
	"bytes"
	"compress/zlib"
	_ "embed"
	"encoding/binary"
	"fmt"
	"io"
	"sort"
	"sync"
)

//go:embed cmaps.bin
var cmapsBin []byte

type predefRange struct {
	lo, hi, dst uint32
}

// predefTable 为一张映射表：code→CID（width 默认码宽，0=混合码宽，
// 按 spaces 最长匹配切分）或 CID→Unicode（dst 为起始 Unicode，区间
// 内线性偏移；width 无意义恒 0）。
type predefTable struct {
	kind    int // 0=code→CID，1=CID→Unicode
	width   int
	spaces1 [][2]uint32 // 1 字节 codespace
	spaces2 [][2]uint32 // 2 字节
	spaces3 [][2]uint32
	spaces4 [][2]uint32
	ranges  []predefRange
}

// codeWidthAt 判定 data[pos] 处的码宽：4→3→2→1 最长 codespace 匹配。
func (t *predefTable) codeWidthAt(data []byte, pos int) int {
	at := func(w int) (uint32, bool) {
		if pos+w > len(data) {
			return 0, false
		}
		var v uint32
		for i := 0; i < w; i++ {
			v = v<<8 | uint32(data[pos+i])
		}
		return v, true
	}
	inSpaces := func(sp [][2]uint32, v uint32) bool {
		for _, sp := range sp {
			if v >= sp[0] && v <= sp[1] {
				return true
			}
		}
		return false
	}
	for _, w := range []int{4, 3, 2, 1} {
		var sp [][2]uint32
		switch w {
		case 4:
			sp = t.spaces4
		case 3:
			sp = t.spaces3
		case 2:
			sp = t.spaces2
		default:
			sp = t.spaces1
		}
		if len(sp) == 0 {
			continue
		}
		if v, ok := at(w); ok && inSpaces(sp, v) {
			return w
		}
	}
	return 1
}

// decodeCodes 按 codespace 最长匹配切码。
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

var (
	predefOnce sync.Once
	predefErr  error
	predefMu   sync.Mutex
	predefDir  map[string]predefEntry // 名 → blob 位置与 kind
	predefRaw  []byte                 // 解压后的全量（惰性解压一次）
	predefTab  map[string]*predefTable
)

type predefEntry struct {
	kind   int
	offset int
	length int
}

func predefInit() {
	predefOnce.Do(func() {
		zr, err := zlib.NewReader(bytes.NewReader(cmapsBin))
		if err != nil {
			predefErr = err
			return
		}
		defer zr.Close()
		raw, err := io.ReadAll(zr)
		if err != nil {
			predefErr = err
			return
		}
		predefRaw = raw
		predefDir = map[string]predefEntry{}
		predefTab = map[string]*predefTable{}
		be := binary.LittleEndian
		if len(raw) < 4 {
			predefErr = fmt.Errorf("cmaps.bin truncated")
			return
		}
		n := int(be.Uint32(raw))
		pos := 4
		for i := 0; i < n && pos+1 <= len(raw); i++ {
			nameLen := int(raw[pos])
			pos++
			if pos+nameLen+8 > len(raw) {
				predefErr = fmt.Errorf("cmaps.bin directory truncated")
				return
			}
			name := string(raw[pos : pos+nameLen])
			pos += nameLen
			off := int(be.Uint32(raw[pos:]))
			length := int(be.Uint32(raw[pos+4:]))
			pos += 8
			kind := 0
			if off+1 < len(raw) {
				kind = int(raw[off]) // blob 首字节为 kind
			}
			predefDir[name] = predefEntry{kind: kind, offset: off, length: length}
		}
	})
}

// predefTableByName 按名取表（首次访问时解析 blob 并缓存）。
func predefTableByName(name string) *predefTable {
	predefInit()
	if predefErr != nil {
		return nil
	}
	predefMu.Lock()
	defer predefMu.Unlock()
	if t, ok := predefTab[name]; ok {
		return t
	}
	e, ok := predefDir[name]
	if !ok {
		return nil
	}
	if e.offset+e.length > len(predefRaw) {
		return nil
	}
	if e.length < 10 || e.offset+e.length > len(predefRaw) {
		return nil
	}
	blob := predefRaw[e.offset : e.offset+e.length]
	t := &predefTable{kind: int(blob[0]), width: int(int8(blob[1]))}
	be := binary.LittleEndian
	pos := 2
	if pos+4 > len(blob) {
		return t
	}
	nSpaces := int(be.Uint32(blob[pos:]))
	pos += 4
	for s := 0; s < nSpaces && pos+8 <= len(blob); s++ {
		lo := be.Uint32(blob[pos:])
		hi := be.Uint32(blob[pos+4:])
		pos += 8
		sp := [2]uint32{lo, hi}
		w := byteWidth(sp)
		switch w {
		case 1:
			t.spaces1 = append(t.spaces1, sp)
		case 2:
			t.spaces2 = append(t.spaces2, sp)
		case 3:
			t.spaces3 = append(t.spaces3, sp)
		default:
			t.spaces4 = append(t.spaces4, sp)
		}
	}
	nRanges := int(be.Uint32(blob[pos:]))
	pos += 4
	prevLo, prevDst := uint32(0), int64(0)
	for r := 0; r < nRanges && pos < len(blob); r++ {
		lo64, n1 := uvarint(blob[pos:])
		span64, n2 := uvarint(blob[pos+n1:])
		dDelta, n3 := svarint(blob[pos+n1+n2:])
		if n1 == 0 || n2 == 0 || n3 == 0 {
			break
		}
		pos += n1 + n2 + n3
		lo := prevLo + uint32(lo64)
		prevLo = lo
		dst := prevDst + dDelta
		prevDst = dst
		t.ranges = append(t.ranges, predefRange{lo: lo, hi: lo + uint32(span64), dst: uint32(dst)})
	}
	predefTab[name] = t
	return t
}

// PredefDecodeCID 用预定义编码 CMap 名把字节串按 codespace 最长匹配
// 切码并映射为 CID 序列（用于渲染层字形定位；名字未内置或非编码表
// 返回 ok=false）。未被 cidrange 覆盖的码按恒等回退为 CID。
func PredefDecodeCID(encoding string, data []byte) (cids []uint32, ok bool) {
	t := predefTableByName(encoding)
	if t == nil || t.kind != 0 {
		return nil, false
	}
	codes := t.decodeCodes(data)
	cids = make([]uint32, 0, len(codes))
	for _, code := range codes {
		if cid, hit := t.codeToCID(code); hit {
			cids = append(cids, cid)
		} else {
			cids = append(cids, code)
		}
	}
	return cids, true
}

func byteWidth(sp [2]uint32) int {
	w := 1
	for v := sp[1]; v >= 0x100; v >>= 8 {
		w++
	}
	return w
}

func uvarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 5; i++ {
		v |= uint64(b[i]&0x7F) << (7 * i)
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

func svarint(b []byte) (int64, int) {
	v, n := uvarint(b)
	if n == 0 {
		return 0, 0
	}
	if v&1 == 1 {
		return -int64((v + 1) / 2), n
	}
	return int64(v / 2), n
}

// PredefEncodingNames 返回内置的预定义 /Encoding 名（诊断用）。
func PredefEncodingNames() []string {
	predefInit()
	names := make([]string, 0, len(predefDir))
	for n, e := range predefDir {
		if e.kind == 0 {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

// PredefOrderings 返回内置的 CID→Unicode Ordering 名（诊断用）。
func PredefOrderings() []string {
	predefInit()
	names := make([]string, 0, len(predefDir))
	for n, e := range predefDir {
		if e.kind == 1 {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

// predefCodeTable 取 /Encoding 名对应的 code→CID 表。
func predefCodeTable(name string) *predefTable {
	t := predefTableByName(name)
	if t != nil && t.kind == 0 {
		return t
	}
	return nil
}

// predefUniTable 取 Ordering 对应的 CID→Unicode 表。
func predefUniTable(ordering string) *predefTable {
	t := predefTableByName(ordering)
	if t != nil && t.kind == 1 {
		return t
	}
	return nil
}
