package owl

import (
	"bytes"
	"encoding/json"
)

// ContentList 把文档投影为 MinerU 兼容的 content_list JSON 数组（块级
// type+bbox 口径）：text（标题带 text_level）、table（table_body 为语义
// HTML）、image、equation（latex 原文，text_format=latex）、list
// （list_items 聚合）。bbox 取节点首个溯源矩形的 pt 绝对坐标（对齐
// MinerU 2.x 通行的 content_list 形态），page_idx 为 0 起页号；页面家具、
// 背景层、隐藏文本与备注层不输出。
func ContentList(doc *Document) ([]byte, error) {
	blocks := []map[string]any{}
	contentListWalk(doc, doc.Root, &blocks)
	// HTML 敏感字符原样输出（对齐 MinerU ensure_ascii=False 的文件形态，
	// table_body 里的标签不得转义成 \u003c）。
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(blocks); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// contentListWalk 递归收集块。列表容器聚合为一个 list 块后不再下钻。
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
			return // 列表项已消费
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
		// 容器内的项由容器聚合；游离项按正文块兜底。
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

// provBlock 补 bbox（pt 绝对坐标数组）与 page_idx（0 起页号），
// 取节点首个带该信息的溯源项。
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
