package ooxml

import (
	"encoding/xml"
	"strings"
)

// ContentTypes is the parsed [Content_Types].xml.
// Part content types prefer Override (exact part name), then fall back to Default (extension).
type ContentTypes struct {
	overrides map[string]string // normalized part name -> content type
	defaults  map[string]string // lowercase extension -> content type
}

// parseContentTypes parses the content-types part; returns an empty table if malformed.
func parseContentTypes(data []byte) *ContentTypes {
	ct := &ContentTypes{
		overrides: map[string]string{},
		defaults:  map[string]string{},
	}
	_ = DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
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

// Of returns the content type of a part, or an empty string if undeclared.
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
