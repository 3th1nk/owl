package pptx

import (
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

	// Direct shapes of the top-level spTree; groups (grpSp) are recursively flattened into sequential shapes.
	rels := p.RelsOf(path)
	for _, spTree := range root.Descendants("spTree") {
		var walk func(el *ooxml.TreeNode)
		walk = func(el *ooxml.TreeNode) {
			switch el.Name {
			case "sp":
				s.Shapes = append(s.Shapes, readShape(el, rels))
			case "pic":
				if sh := readPic(el, rels); sh != nil {
					s.Shapes = append(s.Shapes, *sh)
				}
			case "graphicFrame":
				if sh := readFrame(p, el, rels); sh != nil {
					s.Shapes = append(s.Shapes, *sh)
				}
			case "grpSp":
				// Group recursion: shapes inside are flattened in document order (nested groups likewise).
				for _, c := range el.Children {
					walk(c)
				}
			}
		}
		for _, el := range spTree.Children {
			walk(el)
		}
		break // take only the first spTree (under cSld)
	}

	s.Notes = readNotes(p, path)
	return s
}

// readShape parses a text box: placeholders and paragraphs.
func readShape(sp *ooxml.TreeNode, rels ooxml.Rels) Shape {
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
		sh.Paras = readParagraphs(txBody)
	}
	return sh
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
	graphic := frame.Child("graphic")
	if graphic == nil {
		return nil
	}
	data := graphic.Child("graphicData")
	if data == nil {
		return nil
	}
	if tbl := data.Child("tbl"); tbl != nil {
		return readTableFrame(tbl)
	}
	if chartRef := data.Child("chart"); chartRef != nil {
		if id := chartRef.Attr("id"); id != "" {
			if rel, ok := rels.ByID(id); ok && !rel.External {
				if ch := readChart(p, rel.Target); ch != nil {
					return &Shape{Chart: ch}
				}
			}
		}
		return nil
	}
	if relIds := data.Child("relIds"); relIds != nil {
		if id := relIds.Attr("dm"); id != "" {
			if rel, ok := rels.ByID(id); ok && !rel.External {
				if paras := readSmartArt(p, rel.Target); len(paras) > 0 {
					return &Shape{Paras: paras}
				}
			}
		}
		return nil
	}
	return nil
}

// readTableFrame parses an a:tbl element into Shape.Table.
func readTableFrame(tbl *ooxml.TreeNode) *Shape {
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
				for _, para := range readParagraphs(txBody) {
					lines = append(lines, para.Text)
				}
				cell.Text = strings.Join(lines, "\n")
			}
			row.Cells = append(row.Cells, cell)
		}
		sh.Table.Rows = append(sh.Table.Rows, row)
	}
	return sh
}

// readParagraphs parses txBody paragraphs: text, bullets, and indentation level.
// A paragraph is a list item when bullet is non-empty (a:buChar / a:buAutoNum);
// a:buNone explicitly disables it. Ordered records the a:buAutoNum form
// (auto-numbered bullet; a:buChar is a character bullet and unordered).
func readParagraphs(txBody *ooxml.TreeNode) []Para {
	var out []Para
	for _, ap := range txBody.ChildrenOf("p") {
		para := Para{}
		var text strings.Builder
		var charBullet, autoNum, none bool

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
			}
			for _, c := range el.Children {
				walk(c)
			}
		}
		walk(ap)

		para.Text = text.String()
		para.Bullet = (charBullet || autoNum) && !none
		para.Ordered = autoNum && !none
		out = append(out, para)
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
			for _, para := range readParagraphs(txBody) {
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
