package owl

import (
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// collectODFMasterAux extracts header/footer paragraphs from styles.xml's
// master-page and projects them as furniture-layer nodes (matching DocVortex
// master-page auxiliary blocks).
func collectODFMasterAux(doc *Document, stylesTree *ooxml.TreeNode) {
	if stylesTree == nil {
		return
	}
	seen := map[string]bool{}
	for _, mp := range stylesTree.Descendants("master-page") {
		for _, c := range mp.Children {
			var part string
			switch c.Name {
			case "header", "header-left":
				part = "header"
			case "footer", "footer-left":
				part = "footer"
			default:
				continue
			}
			var paras []string
			var walk func(*ooxml.TreeNode)
			walk = func(n *ooxml.TreeNode) {
				for _, ch := range n.Children {
					switch ch.Name {
					case "p", "h":
						if t := strings.TrimSpace(odfInlineText(ch)); t != "" {
							paras = append(paras, t)
						}
					case "table", "list":
						walk(ch)
					default:
						walk(ch)
					}
				}
			}
			walk(c)
			for _, text := range paras {
				key := part + "\x00" + text
				if seen[key] {
					continue
				}
				seen[key] = true
				id := doc.NewNode()
				n := doc.Node(id)
				n.Layer = LayerFurniture
				n.Type = LabelText
				n.Text = text
				n.Attrs = Attrs{"odf.part": part}
				doc.AddChild(doc.Root, id)
			}
		}
	}
}

// odfLenToPt converts an ODF length value ("21.001cm", "8.5in", "215.9mm",
// "700pt", "12pc", "100px") to points.
func odfLenToPt(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	i := 0
	for i < len(v) && (v[i] == '.' || v[i] == '-' || v[i] == '+' || (v[i] >= '0' && v[i] <= '9')) {
		i++
	}
	f, err := strconv.ParseFloat(v[:i], 64)
	if err != nil {
		return 0, false
	}
	switch strings.ToLower(strings.TrimSpace(v[i:])) {
	case "cm":
		return f * 72 / 2.54, true
	case "mm":
		return f * 72 / 25.4, true
	case "in":
		return f * 72, true
	case "pt":
		return f, true
	case "pc":
		return f * 12, true
	case "px":
		return f * 0.75, true
	}
	return 0, false
}

// collectODFPageLayouts collects style:page-layout geometry by name (page
// width/height in pt; landscape orientations keep the declared dimensions).
func collectODFPageLayouts(root *ooxml.TreeNode, out map[string]Page) {
	if root == nil {
		return
	}
	for _, pl := range root.Descendants("page-layout") {
		name := pl.Attr("name")
		if name == "" || out[name].Width > 0 {
			continue
		}
		pr := pl.Child("page-layout-properties")
		if pr == nil {
			continue
		}
		w, okW := odfLenToPt(pr.Attr("page-width"))
		h, okH := odfLenToPt(pr.Attr("page-height"))
		if !okW || !okH {
			continue
		}
		out[name] = Page{Width: w, Height: h}
	}
}

// odfMasterPage is one style:master-page entry with its resolved geometry.
type odfMasterPage struct {
	name string
	page Page
}

// collectODFMasterPages collects style:master-page entries in document order,
// resolving each to its page layout (zero-size page when the layout is
// missing, matching generators that reference undeclared layouts).
func collectODFMasterPages(root *ooxml.TreeNode, layouts map[string]Page, out *[]odfMasterPage) {
	if root == nil || out == nil {
		return
	}
	for _, mp := range root.Descendants("master-page") {
		name := mp.Attr("name")
		if name == "" {
			continue
		}
		*out = append(*out, odfMasterPage{name: name, page: layouts[mp.Attr("page-layout-name")]})
	}
}
