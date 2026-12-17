package owl

import (
	"context"
	"fmt"
	"strconv"

	"github.com/3th1nk/owl/internal/cfb"
	"github.com/3th1nk/owl/internal/ppt"
)

// parsePPT 解析 PowerPoint 97-2003 二进制演示文稿：每页一个幻灯片容器，
// 文本原子按段落投影为标题或正文节点。
func parsePPT(ctx context.Context, doc *Document, data []byte) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	f, err := cfb.Open(data)
	if err != nil {
		return err
	}
	stream, err := f.Stream("PowerPoint Document")
	if err != nil {
		return fmt.Errorf("ppt: %w", err)
	}
	slides, err := ppt.Parse(stream)
	if err != nil {
		return err
	}
	for i, sl := range slides {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		groupID := doc.NewNode()
		g := doc.Node(groupID)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupSlide, Label: "slide-" + strconv.Itoa(i+1)}
		g.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "slide:" + strconv.Itoa(i+1)}}}}
		doc.AddChild(doc.Root, groupID)
		for _, b := range sl.Blocks {
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			if b.Title {
				n.Type = LabelTitle
				n.Level = 1
			} else {
				n.Type = LabelText
			}
			n.Text = b.Text
			doc.AddChild(groupID, id)
		}
		for _, note := range sl.Notes {
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerNotes
			n.Type = LabelText
			n.Text = note
			n.Attrs = Attrs{"ppt.notes": true}
			doc.AddChild(groupID, id)
		}
	}
	return nil
}
