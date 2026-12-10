package ooxml

import (
	"encoding/xml"
	"strings"
)

// RelsPackagePath 为包根的关系部件路径。
const RelsPackagePath = "_rels/.rels"

// Rel 为一条关系（ECMA-376 Part 2 §15）。
type Rel struct {
	ID       string // Id 属性
	Type     string // Type 属性，完整 URI
	Target   string // 内部目标为解析后的部件名，外部目标为原样 URI
	External bool   // TargetMode="External"
}

// Kind 返回类型 URI 的尾段（如 ".../relationships/worksheet" → "worksheet"），
// 兼容 strict 与 transitional 命名空间。
func (r Rel) Kind() string {
	if i := strings.LastIndex(r.Type, "/"); i >= 0 {
		return r.Type[i+1:]
	}
	return r.Type
}

// Rels 为一个部件的关系列表，按文档顺序。
type Rels []Rel

// ByID 按 Id 查找，重复 Id 取第一个。
func (r Rels) ByID(id string) (Rel, bool) {
	for _, rel := range r {
		if rel.ID == id {
			return rel, true
		}
	}
	return Rel{}, false
}

// First 返回第一个指定 kind 的关系。
func (r Rels) First(kind string) (Rel, bool) {
	for _, rel := range r {
		if rel.Kind() == kind {
			return rel, true
		}
	}
	return Rel{}, false
}

// RelsPathFor 返回部件的关系部分路径：
// "xl/workbook.xml" → "xl/_rels/workbook.xml.rels"，包根 → "_rels/.rels"。
func RelsPathFor(part string) string {
	dir := pathDir(part)
	return PathJoin(JoinRels(dir), PathBase(part)+".rels")
}

// JoinRels 把目录转为其关系目录："xl" → "xl/_rels"，包根 → "_rels"。
func JoinRels(dir string) string {
	if dir == "" {
		return "_rels"
	}
	return dir + "/_rels"
}

// resolveTarget 把关系目标解析为部件名：丢弃 fragment、`\` 视作 `/`、
// 绝对目标从包根起算、相对目标基于源部件目录、`..` 不越出包根。
func resolveTarget(dir, target string) string {
	if i := strings.IndexByte(target, '#'); i >= 0 {
		target = target[:i]
	}
	target = strings.ReplaceAll(target, "\\", "/")
	var segs []string
	if strings.HasPrefix(target, "/") {
		target = target[1:]
	} else {
		for _, s := range strings.Split(dir, "/") {
			if s != "" {
				segs = append(segs, s)
			}
		}
	}
	for _, s := range strings.Split(target, "/") {
		switch s {
		case "", ".":
		case "..":
			if len(segs) > 0 {
				segs = segs[:len(segs)-1]
			}
		default:
			segs = append(segs, s)
		}
	}
	return strings.Join(segs, "/")
}

// percentDecode 解码 %hh 转义；非法序列原样保留。
func percentDecode(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+3 <= len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
			b.WriteByte(byte(hexVal(s[i+1])<<4 | hexVal(s[i+2])))
			i += 2
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	default:
		return int(c-'A') + 10
	}
}

// parseRels 解析关系部件。内部目标先按解析后的名字查找包内部件，
// 找不到再尝试 %hh 解码后的名字（对齐 craft-opc 的回退次序）。
// part 为关系所属部件（解析目标的方向基准），空表示包根。
func parseRels(data []byte, part string, stored func(string) bool) Rels {
	dir := pathDir(part)
	var rels Rels
	_ = DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "Relationship" {
			return nil
		}
		id := attrOf(se, "Id")
		target := attrOf(se, "Target")
		if id == "" || target == "" {
			return nil
		}
		external := strings.EqualFold(attrOf(se, "TargetMode"), "External")
		rel := Rel{ID: id, Type: attrOf(se, "Type"), External: external}
		if external {
			rel.Target = target
		} else {
			resolved := resolveTarget(dir, target)
			if !stored(resolved) {
				if decoded := percentDecode(resolved); stored(decoded) {
					resolved = decoded
				}
			}
			rel.Target = resolved
		}
		rels = append(rels, rel)
		return nil
	})
	return rels
}

// attrOf 取 StartElement 的属性值，缺失返回空串。
func attrOf(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}
