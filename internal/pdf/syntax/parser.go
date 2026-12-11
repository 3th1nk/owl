// Package syntax 提供 PDF 对象层：词法、对象解析、交叉引用与滤镜。
// 格式语义按 ISO 32000 实现，容错语义参照 hayro-syntax
// （Apache-2.0，见 NOTICE），不复制代码。
package syntax

import (
	"fmt"
	"strconv"
	"strings"
)

// Object 为 PDF 对象的运行时表示，具体类型见各构造函数。
// nil 即 Null 对象。
type Object = any

// Ref 为间接引用 "N G R"。
type Ref struct {
	Num int
	Gen int
}

// TextString 把 PDF 文本字符串解码为 Go 字符串：FE FF 前缀按
// UTF-16BE（含代理对），其余按原始字节（PDFDocEncoding 近似）。
// 注释 /Contents、表单 /V 等文本值使用（freetext_no_appearance 的
// 阿拉伯文 /Contents 即 UTF-16BE）。
func TextString(s String) string {
	if len(s) >= 2 && s[0] == 0xFE && s[1] == 0xFF {
		var b strings.Builder
		for i := 2; i+1 < len(s); i += 2 {
			u := rune(s[i])<<8 | rune(s[i+1])
			if u >= 0xD800 && u < 0xDC00 && i+3 < len(s) {
				lo := rune(s[i+2])<<8 | rune(s[i+3])
				if lo >= 0xDC00 && lo < 0xE000 {
					b.WriteRune(0x10000 + (u-0xD800)<<10 + (lo - 0xDC00))
					i += 2
					continue
				}
			}
			b.WriteRune(u)
		}
		return b.String()
	}
	return string(s)
}

// Dict 为字典：名字 → 对象。
type Dict struct {
	entries map[string]Object
}

// NewDict 建空字典。
func NewDict() *Dict { return &Dict{entries: map[string]Object{}} }

// Set 写入键值。
func (d *Dict) Set(name string, v Object) { d.entries[name] = v }

// Get 取键值，缺失返回 nil。
func (d *Dict) Get(name string) Object { return d.entries[name] }

// Keys 返回全部键名（无序）。
func (d *Dict) Keys() []string {
	out := make([]string, 0, len(d.entries))
	for k := range d.entries {
		out = append(out, k)
	}
	return out
}

// Has 判断键是否存在。
func (d *Dict) Has(name string) bool {
	_, ok := d.entries[name]
	return ok
}

// Len 返回键数。
func (d *Dict) Len() int { return len(d.entries) }

// Stream 为流对象。Data 为滤镜解码后的内容；dataOffset 记录解析期
// 原始数据起点，供延迟读取。
type Stream struct {
	Dict       *Dict
	Data       []byte
	dataOffset int64
}

// Type 返回字典 /Type 的名字值。
func (s *Stream) Type() string { return nameOf(s.Dict.Get("Type")) }

// Subtype 返回字典 /Subtype 的名字值。
func (s *Stream) Subtype() string { return nameOf(s.Dict.Get("Subtype")) }

// nameOf 取对象的 Name 值，其他类型返回空串。
func nameOf(v Object) string {
	if n, ok := v.(Name); ok {
		return string(n)
	}
	return ""
}

// Name 为名字对象（#xx 转义已解码）。
type Name string

// Array 为数组对象。
type Array []Object

// String 为字符串对象（原始字节，解码由消费方决定）。
type String []byte

// Int 为整数对象。
type Int int64

// Real 为实数对象。
type Real float64

// Keyword 为词法保留字（obj/endobj/R/stream 等，供 xref 层识别）。
type Keyword string

func errf(format string, args ...any) error {
	return fmt.Errorf("pdf: "+format, args...)
}

// contextOf 取偏移附近的字节片段供错误定位。
func contextOf(data []byte, pos int) string {
	start := pos - 24
	if start < 0 {
		start = 0
	}
	end := pos + 24
	if end > len(data) {
		end = len(data)
	}
	return string(data[start:end])
}

// parser 为字节级扫描器。
type parser struct {
	data  []byte
	pos   int
	depth int // parseObject 嵌套深度（数组/字典递归）
}

// maxParseDepth 限制对象嵌套（`[[[[…`/`<<<<…`），超限报错——栈溢出
// 是 crash 不是挂起，ctx 无用，须独立上限。
const maxParseDepth = 128

// skipSpace 跳过空白与注释。
func (p *parser) skipSpace() {
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == 0 || c == 0xC:
			p.pos++
		case c == '%': // 注释到行尾
			for p.pos < len(p.data) && p.data[p.pos] != '\r' && p.data[p.pos] != '\n' {
				p.pos++
			}
		default:
			return
		}
	}
}

// isDelimiter 判断 PDF 定界符。
func isDelimiter(c byte) bool {
	return c == '(' || c == ')' || c == '<' || c == '>' || c == '[' || c == ']' ||
		c == '{' || c == '}' || c == '/' || c == '%'
}

// isRegular 判断常规字符（非空白非定界符）。
func isRegular(c byte) bool {
	return !isDelimiter(c) && c != ' ' && c != '\t' && c != '\r' && c != '\n' &&
		c != 0 && c != 0xC
}

// parseObject 解析当前位置的对象；skipSpace 后调用。
// keyword 为 true 时把裸关键词解析为 Keyword（xref 层需要识别 obj/R 等），
// 否则裸关键词按 Name 之外的容错处理。
func (p *parser) parseObject(allowKeyword bool) (Object, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxParseDepth {
		return nil, errf("对象嵌套超过 %d 层", maxParseDepth)
	}
	p.skipSpace()
	if p.pos >= len(p.data) {
		return nil, errf("意外到达输入末尾")
	}
	c := p.data[p.pos]
	switch {
	case c == '(':
		return p.parseLiteralString()
	case c == '<':
		if p.pos+1 < len(p.data) && p.data[p.pos+1] == '<' {
			return p.parseDict()
		}
		return p.parseHexString()
	case c == '[':
		p.pos++
		arr := Array{}
		for {
			p.skipSpace()
			if p.pos >= len(p.data) {
				return nil, errf("数组未闭合")
			}
			if p.data[p.pos] == ']' {
				p.pos++
				return arr, nil
			}
			v, err := p.parseObject(allowKeyword)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
	case c == '/':
		return p.parseName()
	case c == '+' || c == '-' || c == '.' || (c >= '0' && c <= '9'):
		v, err := p.parseNumber()
		if err != nil {
			return nil, err
		}
		// 间接引用前视："N G R" 三段构成 Ref。
		if n1, ok := v.(Int); ok {
			save := p.pos
			p.skipSpace()
			if n2V, err2 := p.parseNumber(); err2 == nil {
				if n2, ok2 := n2V.(Int); ok2 {
					p.skipSpace()
					if p.pos < len(p.data) && p.data[p.pos] == 'R' &&
						(p.pos+1 >= len(p.data) || !isRegular(p.data[p.pos+1])) {
						p.pos++
						return Ref{Num: int(n1), Gen: int(n2)}, nil
					}
				}
			}
			p.pos = save
		}
		return v, nil
	case c == 't' || c == 'f':
		kw := p.parseKeyword()
		switch kw {
		case "true":
			return true, nil
		case "false":
			return false, nil
		}
		if allowKeyword {
			return Keyword(kw), nil
		}
		return nil, errf("意外关键词 %q", kw)
	default:
		kw := p.parseKeyword()
		switch kw {
		case "null":
			return nil, nil
		}
		if allowKeyword {
			return Keyword(kw), nil
		}
		return nil, errf("无法解析的对象起始字符 %q", c)
	}
}

// parseNumber 解析整数或实数（容忍前导空白）。
func (p *parser) parseNumber() (Object, error) {
	p.skipSpace()
	if p.pos >= len(p.data) {
		return nil, errf("意外到达输入末尾")
	}
	start := p.pos
	if p.data[p.pos] == '+' || p.data[p.pos] == '-' {
		p.pos++
	}
	digits, dot := 0, false
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		if c >= '0' && c <= '9' {
			digits++
			p.pos++
		} else if c == '.' && !dot {
			dot = true
			p.pos++
		} else {
			break
		}
	}
	if digits == 0 {
		return nil, errf("无效数字")
	}
	s := string(p.data[start:p.pos])
	if dot {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, errf("实数解析失败: %w", err)
		}
		return Real(f), nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil, errf("整数解析失败: %w", err)
	}
	return Int(n), nil
}

// parseKeyword 消费一串常规字符作为关键词（容忍前导空白）。
func (p *parser) parseKeyword() string {
	p.skipSpace()
	start := p.pos
	for p.pos < len(p.data) && isRegular(p.data[p.pos]) {
		p.pos++
	}
	return string(p.data[start:p.pos])
}

// parseName 解析名字对象，#xx 转义解码。
func (p *parser) parseName() (Object, error) {
	p.pos++ // 跳过 '/'
	var b strings.Builder
	for p.pos < len(p.data) && isRegular(p.data[p.pos]) {
		c := p.data[p.pos]
		if c == '#' && p.pos+2 < len(p.data) {
			h1, h2 := hexVal(p.data[p.pos+1]), hexVal(p.data[p.pos+2])
			if h1 >= 0 && h2 >= 0 {
				b.WriteByte(byte(h1<<4 | h2))
				p.pos += 3
				continue
			}
		}
		b.WriteByte(c)
		p.pos++
	}
	return Name(b.String()), nil
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// parseLiteralString 解析字面字符串：括号嵌套与反斜杠转义。
func (p *parser) parseLiteralString() (Object, error) {
	p.pos++ // 跳过 '('
	var b strings.Builder
	depth := 1
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		switch c {
		case '\\':
			p.pos++
			if p.pos >= len(p.data) {
				return nil, errf("字符串转义截断")
			}
			e := p.data[p.pos]
			switch e {
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte(8)
			case 'f':
				b.WriteByte(0xC)
			case '(', ')', '\\':
				b.WriteByte(e)
			case '\r': // 行续接
				if p.pos+1 < len(p.data) && p.data[p.pos+1] == '\n' {
					p.pos++
				}
			case '\n':
				// 行续接
			default:
				if e >= '0' && e <= '7' {
					// 八进制转义，最多 3 位。
					v := int(e - '0')
					n := 1
					for n < 3 && p.pos+1 < len(p.data) && p.data[p.pos+1] >= '0' && p.data[p.pos+1] <= '7' {
						p.pos++
						v = v*8 + int(p.data[p.pos]-'0')
						n++
					}
					b.WriteByte(byte(v & 0xFF))
				} else {
					// 未知转义按字面。
					b.WriteByte(e)
				}
			}
			p.pos++
		case '(':
			depth++
			b.WriteByte(c)
			p.pos++
		case ')':
			depth--
			if depth == 0 {
				p.pos++
				return String(b.String()), nil
			}
			b.WriteByte(c)
			p.pos++
		default:
			b.WriteByte(c)
			p.pos++
		}
	}
	return String(b.String()), nil // 截断容错：返回已读部分
}

// parseHexString 解析十六进制字符串。
func (p *parser) parseHexString() (Object, error) {
	p.pos++ // 跳过 '<'
	var hi = -1
	var out []byte
	for p.pos < len(p.data) {
		c := p.data[p.pos]
		if c == '>' {
			p.pos++
			if hi >= 0 {
				out = append(out, byte(hi<<4))
			}
			return String(out), nil
		}
		if v := hexVal(c); v >= 0 {
			if hi < 0 {
				hi = v
			} else {
				out = append(out, byte(hi<<4|v))
				hi = -1
			}
		} else if !isDelimiter(c) && c != ' ' && c != '\t' && c != '\r' && c != '\n' && c != 0 && c != 0xC {
			return nil, errf("十六进制串含非法字符 %q", c)
		}
		p.pos++
	}
	return nil, errf("十六进制串未闭合")
}

// parseDict 解析字典与 << 之后的键值对，返回是否遇到 "stream"。
// 返回 stream=true 时 pos 停在 stream 关键词之后（含 EOL）。
func (p *parser) parseDict() (Object, error) {
	p.skipSpace()
	if p.pos+1 >= len(p.data) || p.data[p.pos] != '<' || p.data[p.pos+1] != '<' {
		return nil, errf("字典应以 << 开始（偏移 %d，上下文 %q）", p.pos, contextOf(p.data, p.pos))
	}
	p.pos += 2
	d := NewDict()
	for {
		p.skipSpace()
		if p.pos+1 < len(p.data) && p.data[p.pos] == '>' && p.data[p.pos+1] == '>' {
			p.pos += 2
			return d, nil
		}
		if p.pos >= len(p.data) {
			return nil, errf("字典未闭合")
		}
		if p.data[p.pos] != '/' {
			// 容错：裸关键词（如损坏文件的 stream 残留）跳过。
			if isRegular(p.data[p.pos]) {
				p.parseKeyword()
				continue
			}
			return nil, errf("字典键应为名字，得到 %q（偏移 %d，上下文 %q）", p.data[p.pos], p.pos, contextOf(p.data, p.pos))
		}
		key, err := p.parseName()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		// 值缺失容错：键后紧跟 '>>' 视为 null。
		if p.pos+1 < len(p.data) && p.data[p.pos] == '>' && p.data[p.pos+1] == '>' {
			d.Set(nameOf(key), nil)
			continue
		}
		v, err := p.parseObject(false)
		if err != nil {
			return nil, err
		}
		d.Set(nameOf(key), v)
	}
}
