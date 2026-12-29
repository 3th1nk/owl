package docx

import (
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// CharProps holds effective character formatting of a run in raw OOXML values
// (the IR mapping to Style lives in the root projector). Undeclared fields
// keep their zero values; the boolean tri-state uses pointers so an explicit
// val="0" stays distinguishable from an absent element.
type CharProps struct {
	FontName  string  // w:rFonts ascii/hAnsi (theme fonts are not resolved)
	FontSize  float64 // w:sz half-points converted to pt (0 = undeclared)
	Bold      *bool   // w:b
	Italic    *bool   // w:i
	Strike    *bool   // w:strike or w:dstrike
	Underline string  // raw w:u val ("" undeclared, "none" explicit none)
	VertAlign string  // raw w:vertAlign val ("" undeclared)
	Color     string  // w:color hex RRGGBB without '#' ("auto" dropped)
	Highlight string  // w:highlight named color or w:shd fill, hex RRGGBB without '#'
}

// mergeFrom overlays declared fields of other onto p (later declarations win).
func (p CharProps) mergeFrom(other CharProps) CharProps {
	if other.FontName != "" {
		p.FontName = other.FontName
	}
	if other.FontSize != 0 {
		p.FontSize = other.FontSize
	}
	if other.Bold != nil {
		p.Bold = other.Bold
	}
	if other.Italic != nil {
		p.Italic = other.Italic
	}
	if other.Strike != nil {
		p.Strike = other.Strike
	}
	if other.Underline != "" {
		p.Underline = other.Underline
	}
	if other.VertAlign != "" {
		p.VertAlign = other.VertAlign
	}
	if other.Color != "" {
		p.Color = other.Color
	}
	if other.Highlight != "" {
		p.Highlight = other.Highlight
	}
	return p
}

// declared reports whether p declares any formatting at all.
func (p CharProps) declared() bool {
	return p != (CharProps{})
}

// equal reports whether p and q carry identical values on every field both
// declare, and neither declares a field the other leaves out (strict: a field
// declared on only one side is a mismatch, mirroring the cell Align rule).
func (p CharProps) equal(q CharProps) bool {
	if p.FontName != q.FontName || p.FontSize != q.FontSize ||
		p.Underline != q.Underline || p.VertAlign != q.VertAlign ||
		p.Color != q.Color || p.Highlight != q.Highlight {
		return false
	}
	return boolEq(p.Bold, q.Bold) && boolEq(p.Italic, q.Italic) && boolEq(p.Strike, q.Strike)
}

// boolEq compares tri-state booleans by value (nil == nil, *a == *b).
func boolEq(a, b *bool) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	return a == nil || *a == *b
}

// parseCharProps reads direct character formatting from an rPr element.
func parseCharProps(rPr *ooxml.TreeNode) CharProps {
	var p CharProps
	boolVal := func(el *ooxml.TreeNode) bool {
		v := el.Attr("val")
		return v == "" || !(v == "0" || v == "false" || v == "off")
	}
	for _, c := range rPr.Children {
		switch c.Name {
		case "rFonts":
			// Word renders ASCII with the ascii font (hAnsi covers the high
			// ANSI range); a single IR field cannot express per-script fonts.
			if v := c.Attr("ascii"); v != "" {
				p.FontName = v
			} else if v := c.Attr("hAnsi"); v != "" {
				p.FontName = v
			}
		case "b":
			v := boolVal(c)
			p.Bold = &v
		case "i":
			v := boolVal(c)
			p.Italic = &v
		case "strike", "dstrike":
			v := boolVal(c)
			p.Strike = &v
		case "u":
			if v := c.Attr("val"); v != "" {
				p.Underline = v
			}
		case "vertAlign":
			if v := c.Attr("val"); v != "" {
				p.VertAlign = v
			}
		case "color":
			if v := hexColor(c.Attr("val")); v != "" {
				p.Color = v
			}
		case "sz":
			// Half-points: w:sz val="28" renders 14pt.
			if v, err := strconv.ParseFloat(strings.TrimSpace(c.Attr("val")), 64); err == nil && v > 0 {
				p.FontSize = v / 2
			}
		case "highlight":
			if hex, ok := highlightHex[c.Attr("val")]; ok {
				p.Highlight = hex
			}
		case "shd":
			// Paragraph shading in rPr: the fill color only applies when the
			// pattern is clear (val="clear"/nil); w:highlight wins when both exist.
			if p.Highlight == "" {
				if pat := c.Attr("val"); pat == "" || pat == "clear" {
					if fill := c.Attr("fill"); fill != "" {
						p.Highlight = hexColor(fill)
					}
				}
			}
		}
	}
	return p
}

// hexColor validates a w:color / shd fill value (six hex digits; "auto" and
// themed references are dropped) and returns it unchanged.
func hexColor(v string) string {
	if len(v) != 6 {
		return ""
	}
	for _, c := range strings.ToLower(v) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return ""
		}
	}
	return v
}

// highlightHex maps the ST_HighlightColor names to their spec'd hex values;
// "none" is absent on purpose (it clears shading, not a color).
var highlightHex = map[string]string{
	"black":       "000000",
	"blue":        "0000FF",
	"cyan":        "00FFFF",
	"darkBlue":    "00008B",
	"darkCyan":    "008B8B",
	"darkGray":    "A9A9A9",
	"darkGreen":   "006400",
	"darkMagenta": "8B008B",
	"darkRed":     "8B0000",
	"darkYellow":  "808000",
	"green":       "008000",
	"lightGray":   "D3D3D3",
	"magenta":     "FF00FF",
	"red":         "FF0000",
	"white":       "FFFFFF",
	"yellow":      "FFFF00",
}

// uniformChar collapses per-run effective formatting into the paragraph's
// node-level props: a field survives only when every run declares it with the
// same value (a joined node cannot express run-level differences).
func uniformChar(props []CharProps) *CharProps {
	if len(props) == 0 {
		return nil
	}
	out := props[0]
	for _, p := range props[1:] {
		if !out.equal(p) {
			return nil
		}
	}
	if !out.declared() {
		return nil
	}
	out.Bold = boolPtr(out.Bold)
	out.Italic = boolPtr(out.Italic)
	out.Strike = boolPtr(out.Strike)
	return &out
}

// boolPtr copies the pointer so paragraph-level props never alias run values.
func boolPtr(b *bool) *bool {
	if b == nil {
		return nil
	}
	v := *b
	return &v
}
