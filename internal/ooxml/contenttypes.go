package ooxml

import (
	"encoding/xml"
	"strings"
)

// ContentTypes 为 [Content_Types].xml 的解析结果。
// 部件类型按 Override（精确部件名）优先、Default（扩展名）兜底。
type ContentTypes struct {
	overrides map[string]string // 规范化部件名 → 类型
	defaults  map[string]string // 扩展名（小写）→ 类型
}

// parseContentTypes 解析内容类型部件，损坏时返回空表。
func parseContentTypes(data []byte) *ContentTypes {
	ct := &ContentTypes{
		overrides: map[string]string{},
		defaults:  map[string]string{},
	}
	_ = decodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		se, ok := tok.(xml.StartElement)
		if !ok {
			return nil
		}
		switch se.Name.Local {
		case "Override":
			if name := attrOf(se, "PartName"); name != "" {
				ct.overrides[NormalizeName(name)] = attrOf(se, "ContentType")
			}
		case "Default":
			if ext := attrOf(se, "Extension"); ext != "" {
				ct.defaults[strings.ToLower(ext)] = attrOf(se, "ContentType")
			}
		}
		return nil
	})
	return ct
}

// Of 返回部件的内容类型，未声明返回空串。
func (ct *ContentTypes) Of(part string) string {
	key := NormalizeName(part)
	if v, ok := ct.overrides[key]; ok {
		return v
	}
	ext := PathBase(key)
	if i := strings.LastIndex(ext, "."); i >= 0 {
		return ct.defaults[ext[i+1:]]
	}
	return ct.defaults[ext]
}
