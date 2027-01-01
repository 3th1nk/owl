package owl

import (
	"net/url"
	"strings"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/ooxml"
)

// collectODFImages recursively collects xlink:href of draw:image inside the
// element (skipping footnotes/comments and thumbnails).
func (op *odfParse) collectODFImages(n *ooxml.TreeNode) []string {
	var out []string
	var walk func(*ooxml.TreeNode)
	walk = func(p *ooxml.TreeNode) {
		for _, c := range p.Children {
			switch c.Name {
			case "image":
				if href := strings.TrimSpace(c.Attr("href")); href != "" {
					out = append(out, href)
				}
			case "note", "annotation", "page-thumbnail":
				// skip images inside footnotes/comments and thumbnails
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// addPicture registers a draw:image reference as a media resource and creates a
// picture node: reads bytes from the package path into ResourceStore (when no
// store is injected, Media.Ref keeps the package path).
func (op *odfParse) addPicture(parent NodeID, rawHref string) {
	href := strings.TrimSpace(rawHref)
	if href == "" {
		return
	}
	if i := strings.IndexAny(href, "#?"); i >= 0 {
		href = href[:i]
	}
	if u, err := url.PathUnescape(href); err == nil {
		href = u
	}
	ref := archive.NormalizeName(href)
	if ref == "" {
		ref = href
	}
	idx, ok := op.media[ref]
	if !ok {
		idx = len(op.doc.Media)
		m := Media{Ref: ref}
		if data, err := op.z.Read(ref); err == nil {
			storeMedia(op.ctx, op.store, &m, ref, data)
		}
		op.media[ref] = idx
		op.doc.Media = append(op.doc.Media, m)
	}
	id := op.doc.NewNode()
	n := op.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: idx}
	op.doc.AddChild(parent, id)
}
