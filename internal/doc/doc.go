// Package doc 解析 Word 97-2003 二进制文档（[MS-DOC]）的 WordDocument
// 流：FIB + 片段表（CLX/PlcPcd）还原主文档文本，处理字段代码与特殊字符。
package doc

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

// Parse 解析 WordDocument 与表流（0Table/1Table），返回正文段落文本。
func Parse(wordDoc, table []byte) ([]string, error) {
	if len(wordDoc) < 0x1AA {
		return nil, errors.New("doc: WordDocument 流过短")
	}
	if wIdent := binary.LittleEndian.Uint16(wordDoc); wIdent != 0xA5EC && wIdent != 0xA5DC {
		return nil, fmt.Errorf("doc: 非法 FIB 标识 0x%04X", wIdent)
	}
	if flags := binary.LittleEndian.Uint16(wordDoc[0x0A:]); flags&0x0100 != 0 {
		return nil, errors.New("doc: 加密文档暂不支持")
	}
	ccpText := int(binary.LittleEndian.Uint32(wordDoc[0x4C:]))
	fcClx := int(binary.LittleEndian.Uint32(wordDoc[0x1A2:]))
	lcbClx := int(binary.LittleEndian.Uint32(wordDoc[0x1A6:]))
	if lcbClx <= 0 || fcClx < 0 || fcClx+lcbClx > len(table) {
		return nil, fmt.Errorf("doc: 片段表越界 (fc=%d lcb=%d table=%d)", fcClx, lcbClx, len(table))
	}
	raw, err := pieceTableText(wordDoc, table[fcClx:fcClx+lcbClx], ccpText)
	if err != nil {
		return nil, err
	}
	return paragraphs(raw), nil
}

// ParseSimple 解析 Word 6/95 文档（无 0Table/1Table 流）：正文直接位于
// WordDocument 流的 fcMin..fcMac（单字节字符），按段落切分。
func ParseSimple(wordDoc []byte) ([]string, error) {
	if len(wordDoc) < 0x20 {
		return nil, errors.New("doc: WordDocument 流过短")
	}
	fcMin := int(binary.LittleEndian.Uint32(wordDoc[0x18:]))
	fcMac := int(binary.LittleEndian.Uint32(wordDoc[0x1C:]))
	if fcMin < 0 || fcMac < fcMin || fcMac > len(wordDoc) {
		return nil, fmt.Errorf("doc: Word 6 正文区间非法 (fcMin=%d fcMac=%d)", fcMin, fcMac)
	}
	var b strings.Builder
	for _, c := range wordDoc[fcMin:fcMac] {
		b.WriteRune(win1252Rune(c))
	}
	return paragraphs(b.String()), nil
}

// pieceTableText 解析 CLX 并拼接主文档 CP 范围内文本。
func pieceTableText(wordDoc, clx []byte, ccpText int) (string, error) {
	pos := 0
	for pos < len(clx) {
		switch clx[pos] {
		case 0x01: // Prc：跳过
			if pos+3 > len(clx) {
				return "", errors.New("doc: CLX 截断")
			}
			cb := int(binary.LittleEndian.Uint16(clx[pos+1:]))
			pos += 3 + cb
		case 0x02: // Pcdt
			if pos+5 > len(clx) {
				return "", errors.New("doc: Pcdt 截断")
			}
			lcb := int(binary.LittleEndian.Uint32(clx[pos+1:]))
			if lcb < 4 || pos+5+lcb > len(clx) {
				return "", errors.New("doc: PlcPcd 越界")
			}
			plc := clx[pos+5 : pos+5+lcb]
			n := (lcb - 4) / 12
			var b strings.Builder
			used := 0
			for i := 0; i < n; i++ {
				cpStart := int(binary.LittleEndian.Uint32(plc[i*4:]))
				cpEnd := int(binary.LittleEndian.Uint32(plc[(i+1)*4:]))
				count := cpEnd - cpStart
				if count <= 0 {
					continue
				}
				pcdOff := 4*(n+1) + i*8
				if pcdOff+8 > len(plc) {
					break
				}
				fcField := binary.LittleEndian.Uint32(plc[pcdOff+2:])
				compressed := fcField&0x40000000 != 0
				fc := int(fcField & 0x3FFFFFFF)
				if compressed {
					fc /= 2
				}
				if cpStart >= ccpText {
					break
				}
				if count > ccpText-cpStart {
					count = ccpText - cpStart
				}
				if compressed {
					if fc < 0 || fc+count > len(wordDoc) {
						return "", errors.New("doc: 文本片段越界")
					}
					for _, c := range wordDoc[fc : fc+count] {
						b.WriteRune(win1252Rune(c))
					}
				} else {
					if fc < 0 || fc+count*2 > len(wordDoc) {
						return "", errors.New("doc: 文本片段越界")
					}
					u := make([]uint16, count)
					for j := 0; j < count; j++ {
						u[j] = binary.LittleEndian.Uint16(wordDoc[fc+j*2:])
					}
					b.WriteString(string(utf16.Decode(u)))
				}
				used += count
				if used >= ccpText {
					break
				}
			}
			return b.String(), nil
		default:
			return "", fmt.Errorf("doc: 未知 CLX 项 0x%02X", clx[pos])
		}
	}
	return "", errors.New("doc: CLX 无片段表")
}

// paragraphs 把 Word 正文文本流转换为段落：处理域代码（跳过指令仅保留
// 结果）、段落/行/分页/单元格标记与特殊连字符。
func paragraphs(raw string) []string {
	var (
		out     []string
		cur     strings.Builder
		fieldSt []bool // true 表示处于域指令区（不产出文本）
	)
	skip := func() bool {
		return len(fieldSt) > 0 && fieldSt[len(fieldSt)-1]
	}
	flush := func() {
		s := strings.TrimSpace(cur.String())
		cur.Reset()
		if s != "" {
			out = append(out, s)
		}
	}
	for _, r := range raw {
		switch r {
		case 0x13: // 域开始
			fieldSt = append(fieldSt, true)
		case 0x14: // 域分隔符 → 进入域结果
			if len(fieldSt) > 0 {
				fieldSt[len(fieldSt)-1] = false
			}
		case 0x15: // 域结束
			if len(fieldSt) > 0 {
				fieldSt = fieldSt[:len(fieldSt)-1]
			}
		case 0x0D, 0x0C: // 段落 / 分页
			flush()
		case 0x0B: // 软换行
			if !skip() {
				cur.WriteByte('\n')
			}
		case 0x09: // 制表
			if !skip() {
				cur.WriteByte('\t')
			}
		case 0x07: // 单元格 / 行结束：投影为制表分隔
			if !skip() {
				cur.WriteByte('\t')
			}
		case 0x1E: // 不间断连字符
			if !skip() {
				cur.WriteByte('-')
			}
		case 0x1F, 0x02, 0x05, 0x08, 0x01: // 可选连字符/脚注引用/批注/图形
			// 丢弃
		default:
			if skip() {
				continue
			}
			if r < 0x20 && r != '\t' && r != '\n' {
				continue
			}
			cur.WriteRune(r)
		}
	}
	flush()
	return out
}

// win1252Rune 把 8 位压缩片段字节映射为 Unicode（Windows-1252）。
func win1252Rune(b byte) rune {
	if b < 0x80 {
		return rune(b)
	}
	if b >= 0xA0 {
		return rune(b)
	}
	table := [32]rune{
		0x20AC, 0x0081, 0x201A, 0x0192, 0x201E, 0x2026, 0x2020, 0x2021,
		0x02C6, 0x2030, 0x0160, 0x2039, 0x0152, 0x008D, 0x017D, 0x008F,
		0x0090, 0x2018, 0x2019, 0x201C, 0x201D, 0x2022, 0x2013, 0x2014,
		0x02DC, 0x2122, 0x0161, 0x203A, 0x0153, 0x009D, 0x017E, 0x0178,
	}
	return table[b-0x80]
}
