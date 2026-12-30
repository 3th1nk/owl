package owl

import (
	"context"
	"strconv"
	"strings"
	"unicode"

	"github.com/3th1nk/owl/internal/rtf"
)

// parseRTF parses RTF into IR: paragraphs (title/list/body), tables and \pict images.
func parseRTF(ctx context.Context, doc *Document, data []byte, store ResourceStore) error {
	blocks, meta, err := rtf.Parse(data)
	if err != nil {
		return err
	}
	if len(meta) > 0 {
		root := doc.Node(doc.Root)
		if root.Attrs == nil {
			root.Attrs = Attrs{}
		}
		for k, v := range meta {
			root.Attrs[k] = v
		}
	}
	var list NodeID
	blockSeq := 0
	rtfAnchor := func(n *Node) {
		blockSeq++
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "block:" + strconv.Itoa(blockSeq)}}}}
	}
	for _, b := range blocks {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		switch b.Kind {
		case rtf.Table:
			list = 0
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTable
			n.Table = rtfRowsTableData(b.Rows)
			rtfAnchor(n)
			doc.AddChild(doc.Root, id)

		case rtf.Formula:
			list = 0
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelFormula
			n.Text = strings.TrimSpace(b.Text)
			rtfAnchor(n)
			doc.AddChild(doc.Root, id)

		case rtf.Paragraph:
			text := strings.TrimSpace(b.Text)
			if text == "" && len(b.Images) == 0 {
				continue
			}
			style := &Style{FontName: b.FontName, FontSize: b.FontSize, Bold: b.Bold, Italic: b.Italic}
			if b.Layer != "" {
				list = 0
				id := doc.NewNode()
				n := doc.Node(id)
				switch b.Layer {
				case "notes":
					n.Layer = LayerNotes
				case "furniture":
					n.Layer = LayerFurniture
				default:
					n.Layer = LayerBody
				}
				n.Type = LabelText
				n.Text = text
				rtfAnchor(n)
				doc.AddChild(doc.Root, id)
				continue
			}
			if b.Level > 0 {
				list = 0
				id := doc.NewNode()
				n := doc.Node(id)
				n.Layer = LayerBody
				if b.Level == 1 {
					n.Type = LabelTitle
				} else {
					n.Type = LabelSectionHeader
				}
				n.Level = b.Level
				n.Text = text
				n.Style = style
				rtfAnchor(n)
				doc.AddChild(doc.Root, id)
				attachRTFExtras(doc, ctx, store, id, b)
				continue
			}
			if b.List {
				ordered := !isBulletMarker(b.Marker)
				if list == 0 {
					id := doc.NewNode()
					g := doc.Node(id)
					g.Layer = LayerBody
					g.Type = LabelGroup
					g.Group = &Group{Kind: GroupList}
					g.Attrs = Attrs{"rtf.ordered": ordered, "md.ordered": ordered}
					doc.AddChild(doc.Root, id)
					list = id
				}
				id := doc.NewNode()
				n := doc.Node(id)
				n.Layer = LayerBody
				n.Type = LabelListItem
				n.Text = text
				n.Style = style
				if b.Marker != "" {
					n.Attrs = Attrs{"rtf.marker": b.Marker}
				}
				rtfAnchor(n)
				doc.AddChild(list, id)
				attachRTFExtras(doc, ctx, store, id, b)
				continue
			}
			list = 0
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelText
			n.Text = text
			n.Style = style
			rtfAnchor(n)
			doc.AddChild(doc.Root, id)
			attachRTFExtras(doc, ctx, store, id, b)
		}
	}
	return nil
}

// rtfRowsTableData converts RTF table rows (including nested tables in cells)
// into an IR table grid.
func rtfRowsTableData(rows [][]rtf.Cell) *TableData {
	td := &TableData{}
	for _, row := range rows {
		cells := make([]Cell, len(row))
		for i, c := range row {
			oc := Cell{Text: c.Text, RowSpan: c.RowSpan, ColSpan: c.ColSpan, Header: c.Header}
			for _, nt := range c.Nested {
				oc.NestedTables = append(oc.NestedTables, rtfRowsTableData(nt.Rows))
			}
			cells[i] = oc
		}
		td.Cells = append(td.Cells, cells)
	}
	td.Rows = len(td.Cells)
	for _, row := range td.Cells {
		// Rows are already padded with span placeholder cells on the grid, so
		// column count is the row's cell count.
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
	}
	return td
}

// attachRTFExtras attaches link targets and \pict image child nodes to a paragraph node.
func attachRTFExtras(doc *Document, ctx context.Context, store ResourceStore, id NodeID, b rtf.Block) {
	if len(b.Links) > 0 {
		if n := doc.Node(id); n != nil {
			n.Links = append([]string(nil), b.Links...)
		}
	}
	for _, img := range b.Images {
		idx := len(doc.Media)
		ext := img.Ext
		if ext == "" {
			ext = "bin"
		}
		ref := "pict-" + strconv.Itoa(idx) + "." + ext
		m := Media{Ref: ref, MIMEType: img.MIME}
		storeMedia(ctx, store, &m, ref, img.Data)
		doc.Media = append(doc.Media, m)
		pid := doc.NewNode()
		pn := doc.Node(pid)
		pn.Layer = LayerBody
		pn.Type = LabelPicture
		pn.Media = &MediaRef{Index: idx}
		doc.AddChild(id, pid)
	}
}

// isBulletMarker reports whether a list marker is a bullet (not numbering).
func isBulletMarker(marker string) bool {
	marker = strings.TrimSpace(marker)
	if marker == "" {
		return true
	}
	r, _ := utf8FirstRune(marker)
	switch r {
	case '•', '·', '◦', '▪', '▫', '■', '□', '●', '○', '◆', '◇', '►', '▶', '➢', '➤', '-', '*', '–', '—':
		return true
	}
	return !unicode.IsDigit(r) && !unicode.IsLetter(r)
}

func utf8FirstRune(s string) (rune, int) {
	for _, r := range s {
		return r, len(string(r))
	}
	return 0, 0
}
