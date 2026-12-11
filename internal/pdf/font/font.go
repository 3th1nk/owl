// Package font 提供 PDF 字体的最小解码层：内置编码表、ToUnicode CMap
// 与简单字体/复合字体（Type0 + Identity-H）的字节到 Unicode 映射。
// 语义按 ISO 32000 第 9 章实现，容错参照 hayro-font（Apache-2.0，
// 见 NOTICE）；不含字宽度量与 Type3 字形（见仓库 AGENTS.md 欠账）。
package font

import (
	"strings"
)

// Kind 为字体类别。
type Kind int

const (
	// KindSimple 为简单字体（单字节编码）。
	KindSimple Kind = iota
	// KindType0 为复合字体（/Subtype /Type0，2 字节 CID）。
	KindType0
)

// Font 为解析后的字体信息。
type Font struct {
	Kind        Kind
	Encoding    string        // 简单字体的 /Encoding：""（内置）、"StandardEncoding"、"WinAnsiEncoding"
	Differences map[byte]rune // /Differences 差异编码的字节 → Rune 映射，可为 nil
	Builtin     *[256]rune    // 嵌入 CFF 字体的内建编码：码位 → Rune，未映射为 0；nil 为无内建表
	ToUnicode   *CMap         // CID 或字节码 → Unicode，可为 nil
	Widths      *Widths       // 宽度度量，可为 nil（调用方估值兜底）
	cidWidth    int           // Type0 码宽（字节）；0 视为 2。嵌入 OneByteIdentityH CMap 时为 1

	predefCode *predefTable // 预定义 /Encoding CMap：code → CID
	predefUni  *predefTable // Ordering 表：CID → Unicode（无 ToUnicode 时的 9.10.2 二级）
}

// GlyphWidth 返回码位（简单字体）或 CID（Type0）的宽度，单位
// 1/1000 字号。无度量时返回估值。
func (f *Font) GlyphWidth(code int) float64 {
	return f.Widths.GlyphWidth(code)
}

func min2(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// Decode 把编码字节串转为 Unicode 文本。
func (f *Font) Decode(data []byte) string {
	if f == nil {
		return string(data)
	}
	if f.Kind == KindType0 {
		return f.decodeCID(data)
	}
	return f.decodeSimple(data)
}

// decodeSimple 按单字节编码映射（/Differences 优先），再走 ToUnicode 覆盖。
// 未声明 BaseEncoding 时以嵌入 CFF 字体的内建编码为基准（ISO 32000 9.6.6）。
func (f *Font) decodeSimple(data []byte) string {
	var b strings.Builder
	for _, c := range data {
		if r, ok := f.Differences[c]; ok {
			b.WriteRune(r)
			continue
		}
		if f.Builtin != nil {
			if r := f.Builtin[c]; r != 0 {
				b.WriteRune(r)
				continue
			}
		}
		// 控制码无字形映射（.notdef/缺字形）：对齐 poppler 不产出。
		// 有 ToUnicode 时不跳——OverrideSingle 按字节位置对齐回退串，
		// 跳过会错位。
		if f.ToUnicode == nil && (c < 0x20 || c == 0x7F) {
			continue
		}
		b.WriteRune(simpleRune(f.Encoding, c))
	}
	if f.ToUnicode != nil {
		return f.ToUnicode.OverrideSingle(data, b.String())
	}
	return b.String()
}

// AttachPredef 按 /Encoding 名与 DescendantFont 的 CIDSystemInfo
// Ordering 接线预定义 CMap 表（Type0 专用；名字未内置时不做任何事）。
func AttachPredef(f *Font, encoding, ordering string) {
	if f == nil || f.Kind != KindType0 {
		return
	}
	// UniXX-UCS2/UTF16/UTF32 系：码本身就是 Unicode，恒等直取即正确
	//（poppler 同行为），code→CID 与 CID→Unicode 两级都不接——CID=码
	// 点的字体查 Ordering 全表会把 Latin 区 CID 解成 Japan1 表值
	//（issue6286 的 UniJIS-UCS2-H 未嵌入字体，"Example"→乱码）。
	if !strings.HasPrefix(encoding, "Uni") {
		if t := predefCodeTable(encoding); t != nil {
			f.predefCode = t
		}
		if t := predefUniTable(ordering); t != nil {
			f.predefUni = t
		}
	}
}

// decodePredefCID 预定义 CMap 路径：code →(编码表)→ CID →
// ToUnicode 优先 → Ordering 表。两级都查不到时的回退分两种：
// 编码表命中但无 Unicode（真实 CID 缺映射）输出 U+FFFD；编码表也
// 未命中（UniXX-UCS2-H 等码即 Unicode 的字体，或 Ordering=Identity）
// 按恒等回退——此前 identity 直通正是这些样本的正确解码，不能被
// predef 路径毒化（全量回归实测）。
func (f *Font) decodePredefCID(data []byte) string {
	var b strings.Builder
	var codes []uint32
	if f.predefCode != nil {
		codes = f.predefCode.decodeCodes(data)
	} else {
		// 仅 Ordering 表（Identity-H + Adobe-XX）：CID 即 2 字节码。
		for i := 0; i+1 < len(data); i += 2 {
			codes = append(codes, uint32(data[i])<<8|uint32(data[i+1]))
		}
	}
	for _, code := range codes {
		cidMapped := false
		cid := code
		if f.predefCode != nil {
			if v, ok := f.predefCode.codeToCID(code); ok {
				cid = v
				cidMapped = true
			}
		}
		if cid <= 0xFFFF && f.ToUnicode != nil {
			if s, ok := f.ToUnicode.lookup(uint16(cid)); ok {
				b.WriteString(s)
				continue
			}
			// 非规范写法容错：ToUnicode 按原始码做键的文件（code→CID
			// 变换会错位），回退按码查。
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
		if cidMapped {
			b.WriteRune('\uFFFD')
		} else if code >= 0x20 {
			b.WriteRune(rune(code))
		} else {
			b.WriteRune('\uFFFD')
		}
	}
	return b.String()
}

// decodeCID 按双字节 CID 映射：预定义 CMap 路径优先，无 ToUnicode
// 时以 CID 值恒等作为码点（对齐 poppler 的回退行为，保留字符顺序信息）。
func (f *Font) decodeCID(data []byte) string {
	if f.predefCode != nil || f.predefUni != nil {
		return f.decodePredefCID(data)
	}
	if f.cidWidth == 1 {
		// 嵌入 OneByteIdentityH CMap：1 字节码 → CID（恒等）。
		var b strings.Builder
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
		return b.String()
	}
	if f.ToUnicode != nil {
		return f.ToUnicode.MapDouble(data)
	}
	var b strings.Builder
	for i := 0; i+1 < len(data); i += 2 {
		cid := rune(data[i])<<8 | rune(data[i+1])
		if cid < 0x20 {
			cid = 0xFFFD
		}
		b.WriteRune(cid)
	}
	return b.String()
}

// simpleRune 按编码表返回单字节的 Rune。
func simpleRune(encoding string, c byte) rune {
	switch encoding {
	case "WinAnsiEncoding":
		return winAnsiRune(c)
	case "MacRomanEncoding":
		return macRomanRune(c)
	default: // StandardEncoding 或未声明
		return standardRune(c)
	}
}

// FontFromDict 从字体字典构造 Font（/Subtype、/Encoding、
// /ToUnicode 的最小集）。dict 为语法层字典，取值经 resolve 解引用。
type DictGetter interface {
	Get(name string) any
}

// FromDict 依据字体字典字段构造。cmapData 为 ToUnicode CMap 的文本
// 内容（由调用方读取流后传入）；differences 为 /Encoding 字典的
// /Differences 差异映射（由调用方解析，可为 nil）；embedded 为嵌入
// 字体程序流数据（/FontFile3，仅 Type1C 参与，可为 nil）。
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
		// 空 CMap（/Filter 缺失但数据是压缩流等损坏）置 nil：
		// 参与覆盖会用 FFFD 毒化本会正确的恒等回退（issue19802）。
	}
	if f.Kind == KindType0 && strings.HasSuffix(encoding, "OneByteIdentityH") {
		f.cidWidth = 1
	}
	// 简单字体未声明 /Encoding（或 BaseEncoding 缺省）时，嵌入 CFF
	// 字体的内建编码作为基准表。
	if f.Kind == KindSimple && encoding == "" && len(embedded) > 0 {
		f.Builtin = cffBuiltinEncoding(embedded)
	}
	return f
}
