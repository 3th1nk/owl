package pptx

import (
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Placeholder geometry inheritance (ECMA-376): a slide shape whose ph
// placeholder carries no explicit xfrm takes its geometry from the same
// placeholder in the slide's layout, falling back to the slide master.
// Writers like pandoc omit per-shape xfrm for standard placeholders and rely
// entirely on this chain; without it those shapes carry no bounding box at
// all and downstream consumers cannot place them on the slide canvas.

// phKey builds the placeholder lookup key: "type/idx" with either half
// optional, so partial matches stay expressible ("title/", "/1").
func phKey(phType, idx string) string {
	return phType + "/" + idx
}

// placeholderGeoms collects the placeholder geometries declared by a layout
// or master part (sp elements with both ph and xfrm), keyed for lookup.
func placeholderGeoms(p *ooxml.Package, path string) map[string]Geom {
	out := map[string]Geom{}
	if path == "" {
		return out
	}
	data, err := p.Part(path)
	if err != nil {
		return out
	}
	root, _ := ooxml.ParseTree(data)
	for _, sp := range root.Descendants("sp") {
		phType, idx := "", ""
		if nv := sp.Child("nvSpPr"); nv != nil {
			if nvPr := nv.Child("nvPr"); nvPr != nil {
				if ph := nvPr.Child("ph"); ph != nil {
					phType = ph.Attr("type")
					idx = ph.Attr("idx")
				}
			}
		}
		if phType == "" && idx == "" {
			continue
		}
		xfrm := xfrmOf(sp)
		if xfrm == nil {
			continue
		}
		box := pointXfrm(xfrm)
		if box == nil {
			continue
		}
		if phType == "" {
			// A bare idx (layout body variants): index under both the generic
			// body type and the idx-only key.
			out[phKey("body", idx)] = *box
			out[phKey("", idx)] = *box
			continue
		}
		out[phKey(phType, idx)] = *box
		out[phKey(phType, "")] = *box // type match with any idx
	}
	return out
}

// lookupPlaceholder resolves a slide placeholder's geometry: layout first,
// then master. A shape with an explicit idx matches exact and idx-only keys
// per layer; the type-only key is a fallback for idx-less shapes and, as a
// last resort, the master's type-only body placeholder.
func lookupPlaceholder(phType, idx string, layout, master map[string]Geom) (Geom, bool) {
	layers := []map[string]Geom{layout, master}
	for _, defs := range layers {
		if len(defs) == 0 {
			continue
		}
		if g, ok := defs[phKey(phType, idx)]; ok {
			return g, true
		}
		if idx == "" {
			if g, ok := defs[phKey(phType, "")]; ok {
				return g, true
			}
		}
	}
	if idx != "" {
		// The layout has no variant for this idx: the master's idx-less
		// placeholder of the same type is the template for all body variants.
		if g, ok := master[phKey(phType, "")]; ok {
			return g, true
		}
	}
	return Geom{}, false
}

// slideInheritance resolves the layout/master inheritance context of a
// slide: placeholder geometries, placeholder sp nodes (for text styles),
// the master txStyles buckets and the theme colors.
type slideInheritance struct {
	layoutGeom, masterGeom map[string]Geom
	layoutSp, masterSp     map[string]*ooxml.TreeNode
	txStyles               map[string]map[int]ParaFmt
	theme                  map[string]string
	fonts                  map[string]string
}

func resolveSlideInheritance(p *ooxml.Package, slidePath string) slideInheritance {
	inh := slideInheritance{
		layoutGeom: map[string]Geom{}, masterGeom: map[string]Geom{},
		layoutSp: map[string]*ooxml.TreeNode{}, masterSp: map[string]*ooxml.TreeNode{},
		theme: map[string]string{},
	}
	rels := p.RelsOf(slidePath)
	layRel, ok := rels.First("slideLayout")
	if !ok || layRel.External {
		return inh
	}
	layoutPath := layRel.Target
	layRels := p.RelsOf(layoutPath)
	masterPath := ""
	if mRel, ok := layRels.First("slideMaster"); ok && !mRel.External {
		masterPath = mRel.Target
	}
	inh.layoutGeom = placeholderGeoms(p, layoutPath)
	inh.layoutSp = placeholderSps(p, layoutPath)
	if masterPath != "" {
		inh.masterGeom = placeholderGeoms(p, masterPath)
		inh.masterSp = placeholderSps(p, masterPath)
	}
	inh.theme = themeColors(p, masterPath)
	inh.fonts = themeFonts(p, masterPath)
	if masterPath != "" {
		if masterData, err := p.Part(masterPath); err == nil {
			if masterRoot, _ := ooxml.ParseTree(masterData); masterRoot != nil {
				inh.txStyles = parseTxStyles(masterRoot, inh.theme, inh.fonts)
			}
		}
	}
	return inh
}

// placeholderSps collects the placeholder sp elements of a layout or master
// part, keyed like placeholderGeoms (type/idx, type/, /idx aliases).
func placeholderSps(p *ooxml.Package, path string) map[string]*ooxml.TreeNode {
	out := map[string]*ooxml.TreeNode{}
	if path == "" {
		return out
	}
	data, err := p.Part(path)
	if err != nil {
		return out
	}
	root, _ := ooxml.ParseTree(data)
	for _, sp := range root.Descendants("sp") {
		a := parsePhAttr(sp)
		if a.phType == "" && a.idx == "" {
			continue
		}
		if a.phType == "" {
			out[phKey("body", a.idx)] = sp
			out[phKey("", a.idx)] = sp
			continue
		}
		out[phKey(a.phType, a.idx)] = sp
		out[phKey(a.phType, "")] = sp
		// Normalized alias: a slide's ctrTitle maps onto the master's title
		// placeholder (see normalizePhType).
		if nt := normalizePhType(a); nt != a.phType {
			out[phKey(nt, a.idx)] = sp
			out[phKey(nt, "")] = sp
		}
	}
	return out
}

// lookupPlaceholderSp finds the layout/master placeholder sp for a slide
// placeholder: exact type+idx, then the type-less idx alias.
func lookupPlaceholderSp(sps map[string]*ooxml.TreeNode, a phAttr) (*ooxml.TreeNode, bool) {
	for _, key := range []string{phKey(a.phType, a.idx), phKey("", a.idx)} {
		if sp, ok := sps[key]; ok && sp != nil {
			return sp, true
		}
	}
	return nil, false
}

// phAttr is a placeholder descriptor extracted from a slide shape.
type phAttr struct {
	phType string
	idx    string
}

// parsePhAttr reads the ph placeholder attributes of a shape element.
func parsePhAttr(sp *ooxml.TreeNode) phAttr {
	var a phAttr
	if nv := sp.Child("nvSpPr"); nv != nil {
		if nvPr := nv.Child("nvPr"); nvPr != nil {
			if ph := nvPr.Child("ph"); ph != nil {
				a.phType = ph.Attr("type")
				a.idx = ph.Attr("idx")
			}
		}
	}
	return a
}

// normalizePhType maps presentation placeholder types onto the master
// vocabulary for lookup: ctrTitle is rendered by the master's title
// placeholder, and bare idx placeholders (body variants) use the body type.
func normalizePhType(a phAttr) string {
	switch strings.ToLower(a.phType) {
	case "ctrtitle":
		return "title"
	case "":
		return "body"
	default:
		return a.phType
	}
}

// inheritAnchor resolves a shape's vertical text anchor: the shape's own
// bodyPr, then the matching layout placeholder's, then the master's. Only
// t/ctr/b are recognized (Office's remaining anchor values are rare).
func inheritAnchor(inh slideInheritance, a phAttr, sp *ooxml.TreeNode) string {
	read := func(spEl *ooxml.TreeNode) string {
		if txBody := spEl.Child("txBody"); txBody != nil {
			if bodyPr := txBody.Child("bodyPr"); bodyPr != nil {
				return bodyPr.Attr("anchor")
			}
		}
		return ""
	}
	na := phAttr{phType: normalizePhType(a), idx: a.idx}
	if v := read(sp); v != "" {
		if v == "t" || v == "ctr" || v == "b" {
			return v
		}
	}
	for _, sps := range []map[string]*ooxml.TreeNode{inh.layoutSp, inh.masterSp} {
		if phSp, ok := lookupPlaceholderSp(sps, na); ok {
			if v := read(phSp); v != "" {
				if v == "t" || v == "ctr" || v == "b" {
					return v
				}
				break // nearest declared anchor wins even if unrecognized
			}
		}
	}
	return ""
}
