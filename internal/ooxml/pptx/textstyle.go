package pptx

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Paragraph text formatting for PPTX, resolved through the OOXML inheritance
// chain (nearest wins): the shape's own lstStyle, the layout placeholder's
// lstStyle, the master placeholder's lstStyle, and finally the master's
// txStyles bucket for the placeholder class (titleStyle / bodyStyle /
// otherStyle). Values are raw OOXML tokens mapped to IR-ready units.

// ParaFmt is the resolved paragraph-level formatting of a text box paragraph.
// Zero values / nil pointers mean the property is undeclared anywhere on the
// chain and stays implicit downstream.
type ParaFmt struct {
	Align    string  // raw a:pPr/@algn from the chain ("" undeclared)
	FontSize float64 // defRPr sz converted to pt (0 undeclared)
	Bold     *bool
	Italic   *bool
	Color    string // hex RRGGBB without '#' ("auto"/theme-less dropped)
	FontName string // resolved latin/ea typeface (theme tokens resolved; "" undeclared)
}

// equal reports whether two formats declare identical values (a field
// declared on one side and not the other is a mismatch).
func (f ParaFmt) Equal(other ParaFmt) bool { return eqParaFmt(f, other) }

// has reports whether any formatting is declared.
func (f ParaFmt) Has() bool {
	return f.Align != "" || f.FontSize != 0 || f.Bold != nil || f.Italic != nil || f.Color != "" || f.FontName != ""
}

// mergeFrom overlays declared fields of other (the nearer source wins).
func (f ParaFmt) mergeFrom(other ParaFmt) ParaFmt {
	if other.Align != "" {
		f.Align = other.Align
	}
	if other.FontSize != 0 {
		f.FontSize = other.FontSize
	}
	if other.Bold != nil {
		f.Bold = other.Bold
	}
	if other.Italic != nil {
		f.Italic = other.Italic
	}
	if other.Color != "" {
		f.Color = other.Color
	}
	if other.FontName != "" {
		f.FontName = other.FontName
	}
	return f
}

// styleChain carries the per-lvl paragraph styles of one inheritance chain
// plus the theme colors for schemeClr resolution.
type styleChain struct {
	shape  map[int]ParaFmt // the shape's own txBody/lstStyle
	layout map[int]ParaFmt // the layout placeholder's lstStyle
	master map[int]ParaFmt // the master placeholder's lstStyle
	class  map[int]ParaFmt // master txStyles bucket for the placeholder class
	theme  map[string]string
	fonts  map[string]string
}

// paraFmtFor resolves the effective formatting of a paragraph at lvl
// (1-based): property-wise, each attribute comes from the nearest source
// that declares it, and within a source from lvl toward lvl1 (list levels
// inherit toward lvl1). PowerPoint's placeholder chain mixes properties
// this way — master bodyStyle supplies the size while the layout supplies
// alignment and color.
func (sc styleChain) paraFmtFor(lvl int) ParaFmt {
	return resolveFmt(lvl, sc.shape, sc.layout, sc.master, sc.class)
}

// themeColors parses the master's p:clrMap and the theme part's clrScheme
// into scheme-name → hex ("tx1" → "000000", ...). sysClr falls back to its
// lastClr.
func themeColors(p *ooxml.Package, masterPath string) map[string]string {
	out := map[string]string{}
	masterData, err := p.Part(masterPath)
	if err != nil {
		return out
	}
	masterRoot, _ := ooxml.ParseTree(masterData)

	// p:clrMap: scheme position ("tx1") → slot name ("dk1").
	overrides := map[string]string{}
	for _, el := range masterRoot.Descendants("clrMap") {
		for slot, name := range el.Attrs {
			overrides[slot] = name
		}
		break
	}

	// The theme part linked from the master.
	themeRels := p.RelsOf(masterPath)
	themeData := []byte(nil)
	if rel, ok := themeRels.First("theme"); ok && !rel.External {
		if data, err := p.Part(rel.Target); err == nil {
			themeData = data
		}
	}
	scheme := map[string]string{}
	if themeRoot, _ := ooxml.ParseTree(themeData); themeRoot != nil {
		for _, c := range themeRoot.Descendants("clrScheme") {
			for _, el := range c.Children {
				hex := el.Attr("lastClr")
				if hex == "" {
					if sub := el.Child("sysClr"); sub != nil {
						hex = sub.Attr("lastClr") // windowText → black etc.
					}
				}
				if hex == "" {
					if sub := el.Child("srgbClr"); sub != nil {
						hex = sub.Attr("val")
					}
				}
				if len(hex) == 6 {
					scheme[el.Name] = strings.ToUpper(hex)
				}
			}
			break
		}
	}
	for slot, name := range overrides {
		if hex, ok := scheme[name]; ok {
			out[slot] = hex
		}
	}
	for name, hex := range scheme {
		if _, ok := out[name]; !ok {
			out[name] = hex
		}
	}
	return out
}

// paraStyleCtx carries the resolved per-lvl style sources for one shape's
// paragraphs: its own lstStyle, the matched layout/master placeholder
// lstStyles, and the txStyles bucket for its placeholder class.
type paraStyleCtx struct {
	shape      map[int]ParaFmt
	layoutLvls map[int]ParaFmt
	masterLvls map[int]ParaFmt
	classLvls  map[int]ParaFmt
	theme      map[string]string
	fonts      map[string]string
}

// resolve computes the effective paragraph formatting at lvl (1-based):
// property-wise nearest-declaration-wins (see paraFmtFor).
func (c *paraStyleCtx) resolve(lvl int) ParaFmt {
	return resolveFmt(lvl, c.shape, c.layoutLvls, c.masterLvls, c.classLvls)
}

// resolveFmt merges per-lvl style maps from farthest to nearest source,
// filling each property from the first source that declares it. List levels
// inherit toward lvl1 within a source.
func resolveFmt(lvl int, sources ...map[int]ParaFmt) ParaFmt {
	if lvl < 1 {
		lvl = 1
	}
	var out ParaFmt
	for _, src := range sources {
		for l := lvl; l >= 1; l-- {
			if f, ok := src[l]; ok && f.Has() {
				if out.FontSize == 0 && f.FontSize != 0 {
					out.FontSize = f.FontSize
				}
				if out.Bold == nil && f.Bold != nil {
					b := *f.Bold
					out.Bold = &b
				}
				if out.Italic == nil && f.Italic != nil {
					i := *f.Italic
					out.Italic = &i
				}
				if out.Color == "" && f.Color != "" {
					out.Color = f.Color
				}
				if out.FontName == "" && f.FontName != "" {
					out.FontName = f.FontName
				}
				if out.Align == "" && f.Align != "" {
					out.Align = f.Align
				}
			}
		}
	}
	return out
}

// uniformRunFmt collapses per-run direct rPr formatting: a value survives
// only when every run that declares formatting declares the same one.
func uniformRunFmt(runs []ParaFmt) *ParaFmt {
	var out *ParaFmt
	for _, r := range runs {
		if !r.Has() {
			continue
		}
		if out == nil {
			cp := r
			out = &cp
			continue
		}
		if out.Equal(r) {
			continue
		}
		return nil
	}
	return out
}

// eqParaFmt compares by declared values (tri-state booleans by value).
func eqParaFmt(a, b ParaFmt) bool {
	if a.Align != b.Align || a.FontSize != b.FontSize || a.Color != b.Color {
		return false
	}
	return boolEq(a.Bold, b.Bold) && boolEq(a.Italic, b.Italic)
}

func boolEq(a, b *bool) bool {
	if (a == nil) != (b == nil) {
		return false
	}
	return a == nil || *a == *b
}

// resolveSchemeColor maps a schemeClr slot name through the theme colors;
// srgbClr values pass through unchanged.
func resolveSchemeColor(val string, theme map[string]string) string {
	if len(val) == 6 {
		return strings.ToUpper(val)
	}
	return theme[val]
}

// parseDefRPr reads character formatting from a defRPr/rPr element: sz
// (hundredths of a point → pt), b/i, fill color, and the typeface (theme
// tokens resolved through the theme fonts).
func parseDefRPr(rPr *ooxml.TreeNode, theme map[string]string, fonts map[string]string) ParaFmt {
	var f ParaFmt
	if v, err := strconv.ParseFloat(strings.TrimSpace(rPr.Attr("sz")), 64); err == nil && v > 0 {
		f.FontSize = v / 100
	}
	// b/i are attributes of defRPr/rPr in DrawingML text ("1"/"0"; presence
	// with empty val means on).
	if v := rPr.Attr("b"); v != "" {
		b := !(v == "0" || v == "false")
		f.Bold = &b
	}
	if v := rPr.Attr("i"); v != "" {
		b := !(v == "0" || v == "false")
		f.Italic = &b
	}
	if f.FontName == "" {
		f.FontName = parseTypeface(rPr, fonts)
	}
	if fill := rPr.Child("solidFill"); fill != nil {
		if c := fill.Child("srgbClr"); c != nil {
			if len(c.Attr("val")) == 6 {
				f.Color = strings.ToUpper(c.Attr("val"))
			}
		} else if c := fill.Child("schemeClr"); c != nil {
			if hex := resolveSchemeColor(c.Attr("val"), theme); hex != "" {
				f.Color = applyTint(hex, c.Child("tint"))
			}
		}
	}
	return f
}

// applyTint applies an a:tint modification (per-mille of 100000) to a base
// color: positive tints blend toward white (a 75% tint of black is the gray
// PowerPoint renders for dimmed body text), negative shades blend toward
// black.
func applyTint(hex string, tintEl *ooxml.TreeNode) string {
	if tintEl == nil {
		return hex
	}
	t, err := strconv.ParseFloat(strings.TrimSpace(tintEl.Attr("val")), 64)
	if err != nil || t == 0 {
		return hex
	}
	t /= 100000
	n, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return hex
	}
	mix := func(c float64) string {
		v := int(math.Round(c*t + 255*(1-t)))
		if v < 0 {
			v = 0
		}
		if v > 255 {
			v = 255
		}
		return fmt.Sprintf("%02X", v)
	}
	return mix(float64(n>>16&255)) + mix(float64(n>>8&255)) + mix(float64(n&255))
}

// parseLvlStyles parses a lstStyle element into per-lvl paragraph formats.
func parseLvlStyles(lst *ooxml.TreeNode, theme, fonts map[string]string) map[int]ParaFmt {
	out := map[int]ParaFmt{}
	if lst == nil {
		return out
	}
	for _, lvl := range lst.Children {
		name := lvl.Name // lvl1pPr … lvl9pPr
		if !strings.HasPrefix(name, "lvl") || !strings.HasSuffix(name, "pPr") {
			continue
		}
		n, err := strconv.Atoi(name[3 : len(name)-3])
		if err != nil || n < 1 || n > 9 {
			continue
		}
		f := ParaFmt{Align: lvl.Attr("algn")}
		if defRPr := lvl.Child("defRPr"); defRPr != nil {
			f = f.mergeFrom(parseDefRPr(defRPr, theme, fonts))
		}
		out[n] = f
	}
	return out
}

// parseTxStyles parses the master's p:txStyles element into the three
// placeholder class buckets.
func parseTxStyles(root *ooxml.TreeNode, theme, fonts map[string]string) map[string]map[int]ParaFmt {
	out := map[string]map[int]ParaFmt{}
	tx := root.Child("txStyles")
	if tx == nil {
		return out
	}
	for _, bucket := range tx.Children {
		switch bucket.Name {
		case "titleStyle":
			out["title"] = parseLvlStyles(bucket, theme, fonts)
		case "bodyStyle":
			out["body"] = parseLvlStyles(bucket, theme, fonts)
		case "otherStyle":
			out["other"] = parseLvlStyles(bucket, theme, fonts)
		}
	}
	return out
}

// placeholderClass maps a normalized placeholder type onto its txStyles
// bucket (craft semantics): titles use titleStyle, body-ish placeholders use
// bodyStyle, everything else otherStyle.
func placeholderClass(phType string) string {
	switch phType {
	case "title", "ctrTitle":
		return "title"
	case "body", "subTitle", "":
		return "body"
	default:
		return "other"
	}
}

// themeFonts parses the theme part's fontScheme into the four slot typefaces
// (major/minor × latin/ea). Empty when the theme part is missing.
func themeFonts(p *ooxml.Package, masterPath string) map[string]string {
	out := map[string]string{}
	rels := p.RelsOf(masterPath)
	rel, ok := rels.First("theme")
	if !ok || rel.External {
		return out
	}
	data, err := p.Part(rel.Target)
	if err != nil {
		return out
	}
	root, _ := ooxml.ParseTree(data)
	for _, scheme := range root.Descendants("fontScheme") {
		for _, seg := range scheme.Children {
			prefix := ""
			switch seg.Name {
			case "majorFont":
				prefix = "+mj-"
			case "minorFont":
				prefix = "+mn-"
			default:
				continue
			}
			for _, f := range seg.Children {
				switch f.Name {
				case "latin":
					out[prefix+"lt"] = f.Attr("typeface")
				case "ea":
					out[prefix+"ea"] = f.Attr("typeface")
				}
			}
			break // first majorFont/minorFont wins
		}
		break
	}
	return out
}

// resolveTypeface maps theme typeface tokens ("+mj-lt", "+mn-ea", ...) to
// real font names; direct names pass through. East-asian typefaces are
// preferred over latin ones when both are declared on the token (CJK decks
// render through the ea slot).
func resolveTypeface(v string, fonts map[string]string) string {
	switch v {
	case "+mj-lt":
		if f := fonts["+mj-ea"]; f != "" {
			return f
		}
		return fonts["+mj-lt"]
	case "+mn-lt":
		if f := fonts["+mn-ea"]; f != "" {
			return f
		}
		return fonts["+mn-lt"]
	case "+mj-ea":
		return fonts["+mj-ea"]
	case "+mn-ea":
		return fonts["+mn-ea"]
	default:
		if v != "" && !strings.HasPrefix(v, "+") {
			return v
		}
		return ""
	}
}

// parseTypeface reads the latin/ea typefaces of a defRPr/rPr, resolving
// theme tokens. Returns the FontName ("" undeclared) — the ea typeface wins
// over latin when both are declared (CJK decks render through ea).
func parseTypeface(el *ooxml.TreeNode, fonts map[string]string) string {
	latin, ea := "", ""
	if f := el.Child("latin"); f != nil {
		latin = f.Attr("typeface")
	}
	if f := el.Child("ea"); f != nil {
		ea = f.Attr("typeface")
	}
	// The ea slot is frequently empty (decks without a CJK theme font): an
	// empty ea resolution falls back to the latin typeface.
	if ea != "" {
		if name := resolveTypeface(ea, fonts); name != "" {
			return name
		}
	}
	return resolveTypeface(latin, fonts)
}
