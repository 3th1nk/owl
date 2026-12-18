package ooxml

import (
	"encoding/xml"
	"strings"
)

// RelsPackagePath is the relationship part path for the package root.
const RelsPackagePath = "_rels/.rels"

// Rel is a relationship (ECMA-376 Part 2 §15).
type Rel struct {
	ID       string // Id attribute
	Type     string // Type attribute, full URI
	Target   string // resolved part name for internal targets, raw URI for external targets
	External bool   // TargetMode="External"
}

// Kind returns the tail segment of the type URI (e.g. ".../relationships/worksheet" -> "worksheet"), compatible with strict and transitional namespaces.
func (r Rel) Kind() string {
	if i := strings.LastIndex(r.Type, "/"); i >= 0 {
		return r.Type[i+1:]
	}
	return r.Type
}

// Rels is a part's relationship list in document order.
type Rels []Rel

// ByID looks up by Id; duplicate Ids take the first.
func (r Rels) ByID(id string) (Rel, bool) {
	for _, rel := range r {
		if rel.ID == id {
			return rel, true
		}
	}
	return Rel{}, false
}

// First returns the first relationship with the given kind.
func (r Rels) First(kind string) (Rel, bool) {
	for _, rel := range r {
		if rel.Kind() == kind {
			return rel, true
		}
	}
	return Rel{}, false
}

// RelsPathFor returns the relationship part path for a part:
// "xl/workbook.xml" -> "xl/_rels/workbook.xml.rels"; package root -> "_rels/.rels".
func RelsPathFor(part string) string {
	dir := pathDir(part)
	return PathJoin(JoinRels(dir), PathBase(part)+".rels")
}

// JoinRels converts a directory to its rels directory: "xl" -> "xl/_rels"; package root -> "_rels".
func JoinRels(dir string) string {
	if dir == "" {
		return "_rels"
	}
	return dir + "/_rels"
}

// resolveTarget resolves a relationship target to a part name: drops the
// fragment, treats `\` as `/`, resolves absolute targets from the package
// root and relative targets against the source part's directory; `..` does not
// escape the package root.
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

// percentDecode decodes %hh escapes; invalid sequences are kept as-is.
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

// parseRels parses a relationships part. Internal targets first look up the
// package part by the resolved name, then fall back to the %hh-decoded name
// (matching craft-opc's fallback order). part is the owning part (base
// direction for resolving targets); empty means the package root.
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

// attrOf returns the attribute value of a StartElement, or empty string if missing.
func attrOf(se xml.StartElement, name string) string {
	for _, a := range se.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}
