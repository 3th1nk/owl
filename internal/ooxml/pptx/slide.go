package pptx

import (
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// ReadSlide parses a single slide: text boxes, images, tables, and speaker
// notes from spTree. Returns partial results on corrupt parts (callers tolerate
// and skip).
func ReadSlide(p *ooxml.Package, path string) *Slide {
	s := &Slide{Path: path}
	data, err := p.Part(path)
	if err != nil {
		return s
	}
	root, _ := ooxml.ParseTree(data)

	// Direct shapes of the top-level spTree; groups (grpSp) are recursively
	// flattened into sequential shapes, with child coordinates mapped through
	// each group's child-space transform (chOff/chExt) into slide space.
	rels := p.RelsOf(path)
	inh := resolveSlideInheritance(p, path)
	layout, master := inh.layoutGeom, inh.masterGeom
	for _, spTree := range root.Descendants("spTree") {
		var walk func(el *ooxml.TreeNode, xf geomXform)
		walk = func(el *ooxml.TreeNode, xf geomXform) {
			switch el.Name {
			case "sp":
				sh := readShape(el, rels, &inh)
				sh.Box = mapGeom(pointXfrm(xfrmOf(el)), xf)
				a := parsePhAttr(el)
				if sh.Box == nil {
					// No explicit xfrm: inherit the placeholder geometry from
					// the layout/master chain. The inherited box is already in
					// slide space, so no group transform applies.
					if a.phType != "" || a.idx != "" {
						if g, ok := lookupPlaceholder(normalizePhType(a), a.idx, layout, master); ok {
							g := g
							sh.Box = &g
						}
					}
				}
				// Vertical text anchor: the shape's bodyPr, inherited from the
				// matching layout/master placeholder when undeclared.
				if sh.Anchor == "" {
					sh.Anchor = inheritAnchor(inh, a, el)
				}
				s.Shapes = append(s.Shapes, sh)
			case "pic":
				if sh := readPic(el, rels); sh != nil {
					sh.Box = mapGeom(pointXfrm(xfrmOf(el)), xf)
					s.Shapes = append(s.Shapes, *sh)
				}
			case "graphicFrame":
				if sh := readFrame(p, el, rels); sh != nil {
					sh.Box = mapGeom(pointXfrm(el.Child("xfrm")), xf)
					s.Shapes = append(s.Shapes, *sh)
				}
			case "grpSp":
				// Group recursion: shapes inside are flattened in document order
				// (nested groups likewise), composed with the group's mapping.
				for _, c := range el.Children {
					walk(c, composeGroup(xf, el.Child("grpSpPr")))
				}
			}
		}
		for _, el := range spTree.Children {
			walk(el, identityXform())
		}
		break // take only the first spTree (under cSld)
	}

	s.Notes = readNotes(p, path)
	return s
}

// emuPt converts an EMU coordinate to pt (12700 EMU per pt).
func emuPt(v string) float64 {
	n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
	if err != nil {
		return 0
	}
	return n / 12700
}

// geomXform maps child-space coordinates to slide pt: x' = ax*x + bx,
// y' = ay*y + by (extents scale by ax/ay).
type geomXform struct{ ax, bx, ay, by float64 }

func identityXform() geomXform { return geomXform{1, 0, 1, 0} }

// xfrmOf returns a shape's xfrm element: the direct child for graphicFrame,
// the one under spPr for sp/pic; nil when absent.
func xfrmOf(el *ooxml.TreeNode) *ooxml.TreeNode {
	if el == nil {
		return nil
	}
	if x := el.Child("xfrm"); x != nil {
		return x
	}
	if spPr := el.Child("spPr"); spPr != nil {
		return spPr.Child("xfrm")
	}
	return nil
}

// pointXfrm reads an xfrm element (off + ext) into a Geom in pt; nil when the
// element or its geometry is absent or implausible.
func pointXfrm(xfrm *ooxml.TreeNode) *Geom {
	if xfrm == nil {
		return nil
	}
	off := xfrm.Child("off")
	ext := xfrm.Child("ext")
	if off == nil || ext == nil {
		return nil
	}
	x, y := emuPt(off.Attr("x")), emuPt(off.Attr("y"))
	w, h := emuPt(ext.Attr("cx")), emuPt(ext.Attr("cy"))
	if w <= 0 || h <= 0 {
		return nil
	}
	return &Geom{X: x, Y: y, W: w, H: h}
}

// mapGeom maps a shape-local box through the accumulated transform; nil boxes
// stay nil.
func mapGeom(g *Geom, xf geomXform) *Geom {
	if g == nil {
		return nil
	}
	return &Geom{
		X: xf.ax*g.X + xf.bx,
		Y: xf.ay*g.Y + xf.by,
		W: xf.ax * g.W,
		H: xf.ay * g.H,
	}
}

// composeGroup returns the transform of a group's child space: a child point p
// maps to off + (p - chOff) * (ext/chExt) in the parent space, composed with
// the outer transform. Missing chOff/chExt default to off/ext (identity
// scale); a group without a usable xfrm is pass-through.
func composeGroup(outer geomXform, grpSpPr *ooxml.TreeNode) geomXform {
	if grpSpPr == nil {
		return outer
	}
	x := grpSpPr.Child("xfrm")
	if x == nil {
		return outer
	}
	off, ext := x.Child("off"), x.Child("ext")
	if off == nil || ext == nil {
		return outer
	}
	ox, oy := emuPt(off.Attr("x")), emuPt(off.Attr("y"))
	ex, ey := emuPt(ext.Attr("cx")), emuPt(ext.Attr("cy"))
	// Defaults per ECMA-376: chOff = off, chExt = ext (identity scale).
	chX, chY := ox, oy
	kx, ky := 1.0, 1.0
	if chOff := x.Child("chOff"); chOff != nil {
		chX, chY = emuPt(chOff.Attr("x")), emuPt(chOff.Attr("y"))
	}
	if chExt := x.Child("chExt"); chExt != nil {
		if cw, ch := emuPt(chExt.Attr("cx")), emuPt(chExt.Attr("cy")); cw > 0 && ch > 0 {
			kx, ky = ex/cw, ey/ch
		}
	}
	return geomXform{
		ax: outer.ax * kx,
		bx: outer.ax*(ox-kx*chX) + outer.bx,
		ay: outer.ay * ky,
		by: outer.ay*(oy-ky*chY) + outer.by,
	}
}

// readShape parses a text box: placeholders, paragraphs and their resolved
// text formatting (through the layout/master inheritance chain).
func readShape(sp *ooxml.TreeNode, rels ooxml.Rels, inh *slideInheritance) Shape {
	sh := Shape{Paras: nil}
	if nv := sp.Child("nvSpPr"); nv != nil {
		if cNvPr := nv.Child("cNvPr"); cNvPr != nil {
			sh.Name = cNvPr.Attr("name")
		}
		if nvPr := nv.Child("nvPr"); nvPr != nil {
			if ph := nvPr.Child("ph"); ph != nil {
				sh.PhType = ph.Attr("type")
				sh.Idx = ph.Attr("idx")
			}
		}
	}
	if txBody := sp.Child("txBody"); txBody != nil {
		sh.Paras = readParagraphs(txBody, rels, shapeStyleCtx(sp, txBody, inh))
		if bodyPr := txBody.Child("bodyPr"); bodyPr != nil {
			sh.Anchor = bodyPr.Attr("anchor") // "t"/"ctr"/"b"; "" when undeclared
		}
	}
	return sh
}

// shapeStyleCtx builds the paragraph style context of one shape: its own
// lstStyle, the matched layout/master placeholder lstStyles, and the
// txStyles bucket for its placeholder class.
func shapeStyleCtx(sp, txBody *ooxml.TreeNode, inh *slideInheritance) *paraStyleCtx {
	if inh == nil {
		return nil
	}
	a := parsePhAttr(sp)
	na := phAttr{phType: normalizePhType(a), idx: a.idx}
	c := &paraStyleCtx{theme: inh.theme, fonts: inh.fonts}
	if lst := txBody.Child("lstStyle"); lst != nil {
		c.shape = parseLvlStyles(lst, inh.theme, inh.fonts)
	}
	if a.phType == "" && a.idx == "" {
		c.classLvls = inh.txStyles["other"]
		return c
	}
	class := placeholderClass(na.phType)
	c.classLvls = inh.txStyles[class]
	if lsp, ok := lookupPlaceholderSp(inh.layoutSp, na); ok {
		if body := lsp.Child("txBody"); body != nil {
			c.layoutLvls = parseLvlStyles(body.Child("lstStyle"), inh.theme, inh.fonts)
		}
	}
	if msp, ok := lookupPlaceholderSp(inh.masterSp, na); ok {
		if body := msp.Child("txBody"); body != nil {
			c.masterLvls = parseLvlStyles(body.Child("lstStyle"), inh.theme, inh.fonts)
		}
	}
	return c
}

// readPic parses an image: resolves blipFill's r:embed through relationships to a package path.
func readPic(pic *ooxml.TreeNode, rels ooxml.Rels) *Shape {
	var target string
	for _, blip := range pic.Descendants("blip") {
		if id := blip.Attr("embed"); id != "" {
			if rel, ok := rels.ByID(id); ok && !rel.External {
				target = rel.Target
			}
		}
	}
	if target == "" {
		return nil
	}
	sh := &Shape{Image: target}
	if nv := pic.Child("nvPicPr"); nv != nil {
		if cNvPr := nv.Child("cNvPr"); cNvPr != nil {
			sh.Name = cNvPr.Attr("name")
		}
	}
	return sh
}

// readFrame parses a graphic frame (p:graphicFrame): table (a:tbl), chart
// (c:chart), and SmartArt (dgm:relIds).
func readFrame(p *ooxml.Package, frame *ooxml.TreeNode, rels ooxml.Rels) *Shape {
	name := ""
	if nv := frame.Child("nvGraphicFramePr"); nv != nil {
		if cNvPr := nv.Child("cNvPr"); cNvPr != nil {
			name = cNvPr.Attr("name")
		}
	}
	mk := func() *Shape { return &Shape{Name: name} }
	graphic := frame.Child("graphic")
	if graphic == nil {
		return nil
	}
	data := graphic.Child("graphicData")
	if data == nil {
		return nil
	}
	if tbl := data.Child("tbl"); tbl != nil {
		sh := readTableFrame(tbl, rels)
		sh.Name = name
		return sh
	}
	if chartRef := data.Child("chart"); chartRef != nil {
		if id := chartRef.Attr("id"); id != "" {
			if rel, ok := rels.ByID(id); ok && !rel.External {
				if ch := readChart(p, rel.Target); ch != nil {
					sh := mk()
					sh.Chart = ch
					return sh
				}
			}
		}
		return nil
	}
	if relIds := data.Child("relIds"); relIds != nil {
		if id := relIds.Attr("dm"); id != "" {
			if rel, ok := rels.ByID(id); ok && !rel.External {
				if paras := readSmartArt(p, rel.Target); len(paras) > 0 {
					sh := mk()
					sh.Paras = paras
					return sh
				}
			}
		}
		return nil
	}
	return nil
}

// readTableFrame parses an a:tbl element into Shape.Table.
func readTableFrame(tbl *ooxml.TreeNode, rels ooxml.Rels) *Shape {
	sh := &Shape{Table: &Table{}}
	for _, tr := range tbl.ChildrenOf("tr") {
		row := TRow{}
		for _, tc := range tr.ChildrenOf("tc") {
			cell := TCell{Span: 1}
			if v := tc.Attr("gridSpan"); v != "" && v != "1" {
				if n := parseIntSafe(v); n > 1 {
					cell.Span = n
				}
			}
			cell.HMerge = tc.Attr("hMerge") == "1"
			cell.VMerge = tc.Attr("vMerge") == "1"
			if txBody := tc.Child("txBody"); txBody != nil {
				var lines []string
				var links []string
				for _, para := range readParagraphs(txBody, rels, nil) {
					lines = append(lines, para.Text)
					links = append(links, para.Links...)
				}
				cell.Text = strings.Join(lines, "\n")
				cell.Links = dedupeLinks(links)
			}
			row.Cells = append(row.Cells, cell)
		}
		sh.Table.Rows = append(sh.Table.Rows, row)
	}
	return sh
}

// readParagraphs parses txBody paragraphs: text, bullets, indentation level,
// and hyperlink targets (a:hlinkClick r:id resolved through the slide part's
// relationships; TargetMode="External" holds the URL, internal targets hold an
// in-package path). A paragraph is a list item when bullet is non-empty
// (a:buChar / a:buAutoNum); a:buNone explicitly disables it. Ordered records
// the a:buAutoNum form (auto-numbered bullet; a:buChar is a character bullet
// and unordered).
func readParagraphs(txBody *ooxml.TreeNode, rels ooxml.Rels, psc *paraStyleCtx) []Para {
	var out []Para
	for _, ap := range txBody.ChildrenOf("p") {
		para := Para{}
		var text strings.Builder
		var charBullet, autoNum, none bool
		var links []string
		var runFmts []ParaFmt

		var walk func(*ooxml.TreeNode)
		walk = func(el *ooxml.TreeNode) {
			switch el.Name {
			case "pPr":
				if lvl := el.Attr("lvl"); lvl != "" {
					para.Level = parseIntSafe(lvl)
					if para.Level < 0 || para.Level > 8 {
						para.Level = 0
					}
				}
				if algn := el.Attr("algn"); algn != "" {
					para.Align = algn
				}
				for _, c := range el.Children {
					switch c.Name {
					case "buChar":
						charBullet = true
					case "buAutoNum":
						autoNum = true
					case "buNone":
						none = true
					}
				}
				return
			case "t":
				text.WriteString(el.Text.String())
				return
			case "br":
				text.WriteString("\n")
				return
			case "r":
				// Direct run formatting: collected per run and lifted into the
				// paragraph style when every run agrees (rPr itself stays
				// skipped by the generic rPr case).
				if rPr := el.Child("rPr"); rPr != nil {
					if psc != nil {
						runFmts = append(runFmts, parseDefRPr(rPr, psc.theme, psc.fonts))
					}
				}
			case "hlinkClick":
				// Run-level hyperlink: r:id resolves through the slide rels.
				// Action-only links (internal slide jumps without r:id) have no
				// target to record.
				if id := el.Attr("id"); id != "" {
					if rel, ok := rels.ByID(id); ok {
						links = append(links, rel.Target)
					}
				}
				return
			}
			for _, c := range el.Children {
				walk(c)
			}
		}
		walk(ap)

		para.Text = text.String()
		para.Bullet = (charBullet || autoNum) && !none
		para.Ordered = autoNum && !none
		para.Links = dedupeLinks(links)
		if psc != nil {
			f := psc.resolve(para.Level + 1)
			if para.Align != "" {
				f.Align = para.Align // direct paragraph algn overrides the chain
			}
			if uf := uniformRunFmt(runFmts); uf != nil {
				f = f.mergeFrom(*uf)
			}
			if f.Has() {
				style := f
				para.Style = &style
			}
		}
		out = append(out, para)
	}
	return out
}

// dedupeLinks removes duplicate targets, preserving document order.
func dedupeLinks(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := in[:0]
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// readNotes reads speaker notes: the first notesSlide part in slide
// relationships, taking text from shapes with type body or no type (excluding
// sldImg, craft semantics). When multiple slides reference the same notesSlide,
// the caller deduplicates by first occurrence.
func readNotes(p *ooxml.Package, slidePath string) string {
	rels := p.RelsOf(slidePath)
	rel, ok := rels.First("notesSlide")
	if !ok || rel.External {
		return ""
	}
	data, err := p.Part(rel.Target)
	if err != nil {
		return ""
	}
	root, _ := ooxml.ParseTree(data)

	var lines []string
	for _, sp := range root.Descendants("sp") {
		var phType string
		if nv := sp.Child("nvSpPr"); nv != nil {
			if nvPr := nv.Child("nvPr"); nvPr != nil {
				if ph := nvPr.Child("ph"); ph != nil {
					phType = ph.Attr("type")
				}
			}
		}
		// Exclude the thumbnail placeholder; include body and no-placeholder shapes.
		if phType == "sldImg" {
			continue
		}
		if phType != "" && phType != "body" {
			continue
		}
		if txBody := sp.Child("txBody"); txBody != nil {
			for _, para := range readParagraphs(txBody, rels, nil) {
				if strings.TrimSpace(para.Text) != "" {
					lines = append(lines, para.Text)
				}
			}
		}
	}
	return strings.Join(lines, "\n")
}

// parseIntSafe tolerantly parses an integer, returning 0 on failure.
func parseIntSafe(s string) int {
	if s == "" {
		return 0
	}
	v := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		v = v*10 + int(c-'0')
		if v > 1<<20 {
			return v
		}
	}
	return v
}
