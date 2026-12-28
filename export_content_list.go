package owl

import (
	"bytes"
	"encoding/json"
)

// ContentList projects the document to a MinerU-compatible content_list JSON
// array (block-level type+bbox convention): text (titles carry text_level),
// table (table_body is semantic HTML), image, equation (raw latex,
// text_format=latex), list (list_items aggregated). bbox uses the pt absolute
// coordinates of the node's first provenance rectangle (matching the common
// MinerU 2.x content_list shape); page_idx is 0-based. Page furniture,
// background layer, hidden text and notes layer are omitted.
func ContentList(doc *Document) ([]byte, error) {
	blocks := []map[string]any{}
	contentListWalk(doc, doc.Root, &blocks)
	// HTML-sensitive characters are emitted verbatim (matching MinerU
	// ensure_ascii=False output; tags in table_body must not be escaped to
	// \u003c).
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(blocks); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// contentListWalk recursively collects blocks. A list container is aggregated into one list block and not descended into.
func contentListWalk(doc *Document, id NodeID, out *[]map[string]any) {
	n := doc.Node(id)
	if n == nil {
		return
	}
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return
	}

	switch n.Type {
	case LabelGroup:
		if n.Group != nil && n.Group.Kind == GroupList {
			items := []string{}
			for _, c := range n.Children {
				if cn := doc.Node(c); cn != nil && cn.Text != "" {
					items = append(items, cn.Text)
				}
			}
			if len(items) > 0 {
				b := map[string]any{"type": "list", "list_items": items}
				if ordered, _ := n.Attrs["md.ordered"].(bool); ordered {
					b["sub_type"] = "decimal"
				}
				*out = append(*out, provBlock(n, b))
			}
			// Nested blocks inside items (tables, images, sub-lists) are not
			// part of list_items; emit them in document order after the list
			// block instead of dropping them.
			for _, c := range n.Children {
				if cn := doc.Node(c); cn != nil {
					for _, gc := range cn.Children {
						contentListWalk(doc, gc, out)
					}
				}
			}
			return // item texts already consumed
		}
	case LabelTitle, LabelSectionHeader:
		if n.Text != "" {
			lvl := n.Level
			if lvl < 1 {
				lvl = 1
			}
			*out = append(*out, provBlock(n, map[string]any{
				"type": "text", "text": n.Text, "text_level": lvl,
			}))
		}
	case LabelText, LabelUnknown:
		if n.Text != "" {
			*out = append(*out, provBlock(n, map[string]any{"type": "text", "text": n.Text}))
		}
	case LabelListItem:
		// Items in a container are aggregated by the container; stray items fall back to text blocks.
		if parent := doc.Node(n.Parent); parent == nil || parent.Group == nil || parent.Group.Kind != GroupList {
			if n.Text != "" {
				*out = append(*out, provBlock(n, map[string]any{"type": "text", "text": n.Text}))
			}
		}
	case LabelTable:
		caption, _ := n.Attrs["pdf.table_caption"].(string)
		tc := []string{}
		if caption != "" {
			tc = append(tc, caption)
		}
		*out = append(*out, provBlock(n, map[string]any{
			"type":           "table",
			"table_caption":  tc,
			"table_footnote": []string{},
			"table_body":     tableHTML(n.Table),
		}))
	case LabelPicture:
		caption, _ := n.Attrs["pdf.caption"].(string)
		ic := []string{}
		if caption != "" {
			ic = append(ic, caption)
		}
		*out = append(*out, provBlock(n, map[string]any{
			"type":           "image",
			"img_path":       mediaRefURL(doc, n.Media),
			"image_caption":  ic,
			"image_footnote": []string{},
		}))
	case LabelCode:
		*out = append(*out, provBlock(n, map[string]any{
			"type":          "code",
			"sub_type":      "code",
			"code_body":     n.Text,
			"code_caption":  []string{},
			"code_footnote": []string{},
		}))
	case LabelFormula:
		if n.Text != "" {
			*out = append(*out, provBlock(n, map[string]any{
				"type": "equation", "text": n.Text, "text_format": "latex",
			}))
		}
	}

	for _, c := range n.Children {
		contentListWalk(doc, c, out)
	}
}

// provBlock adds bbox (pt absolute coordinate array) and page_idx (0-based
// page number) from the node's first provenance entry carrying that information.
func provBlock(n *Node, b map[string]any) map[string]any {
	for _, p := range n.Prov {
		if p.BBox != nil {
			b["bbox"] = []float64{p.BBox.X0, p.BBox.Y0, p.BBox.X1, p.BBox.Y1}
			break
		}
	}
	for _, p := range n.Prov {
		if p.Page > 0 {
			b["page_idx"] = p.Page - 1
			break
		}
	}
	return b
}
