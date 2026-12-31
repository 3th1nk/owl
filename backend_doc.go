package owl

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/cfb"
	docbin "github.com/3th1nk/owl/internal/doc"
)

// parseDOC parses a Word 97-2003 binary document: FIB selects the table stream,
// the piece table reconstructs the body, paragraphs project as text/heading/list/table
// nodes, inline/floating images are decoded from the Data stream and projected as
// picture nodes, headers/footers go to the furniture layer and footnotes to the notes layer.
func parseDOC(ctx context.Context, doc *Document, data []byte, password string, store ResourceStore) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	f, err := cfb.Open(data)
	if err != nil {
		return err
	}
	wd, err := f.Stream("WordDocument")
	if err != nil {
		return fmt.Errorf("doc: %w", err)
	}
	tableName := "0Table"
	if len(wd) >= 0x0C {
		flags := binary.LittleEndian.Uint16(wd[0x0A:])
		if flags&0x0200 != 0 {
			tableName = "1Table"
		}
	}
	table, err := f.Stream(tableName)
	var res *docbin.Result
	if err != nil {
		other := "1Table"
		if tableName == "1Table" {
			other = "0Table"
		}
		if tb, err2 := f.Stream(other); err2 == nil {
			table = tb
		} else if len(wd) >= 2 && binary.LittleEndian.Uint16(wd) == 0xA5DC {
			// Word 6/95 has no table stream: the body lives directly at fcMin..fcMac in WordDocument.
			if len(wd) >= 0x0C && binary.LittleEndian.Uint16(wd[0x0A:])&0x0100 != 0 {
				return fmt.Errorf("%w: encrypted Word 6/95 documents are not supported", ErrPasswordRequired)
			}
			res, err = docbin.ParseSimple(wd)
			if err != nil {
				return err
			}
			table = nil
		} else {
			return fmt.Errorf("doc: %w", err)
		}
	}
	if table != nil {
		dataStream, _ := f.Stream("Data")
		// Password-protected Word 97-2003: decrypt the WordDocument, table and
		// Data streams before parsing (no-op for unencrypted documents).
		if len(wd) >= 12 && binary.LittleEndian.Uint16(wd) == 0xA5EC && binary.LittleEndian.Uint16(wd[0x0A:])&0x0100 != 0 {
			wd, table, dataStream, err = docbin.DecryptStreams(wd, table, dataStream, password)
			if err != nil {
				if errors.Is(err, docbin.ErrPasswordRequired) {
					return fmt.Errorf("%w: %v", ErrPasswordRequired, err)
				}
				return err
			}
		}
		res, err = docbin.ParseCtx(ctx, wd, table, dataStream)
		if err != nil {
			return err
		}
	}
	if res == nil {
		return nil
	}
	return projectDOCResult(ctx, doc, res, store)
}

// projectDOCResult projects internal parse results as IR nodes.
func projectDOCResult(ctx context.Context, doc *Document, res *docbin.Result, store ResourceStore) error {
	var curList NodeID
	blockSeq := 0
	docAnchor := func(n *Node) {
		blockSeq++
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "block:" + strconv.Itoa(blockSeq)}}}}
	}
	resetList := func() { curList = 0 }
	for _, b := range res.Blocks {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		if b.Table == nil && b.List == nil && b.Text == "" && len(b.Images) > 0 {
			resetList()
			if err := docProjectImages(ctx, doc, store, doc.Root, b.Images); err != nil {
				return err
			}
			continue
		}
		if b.Table != nil {
			resetList()
			td := docTableToData(b.Table)
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelTable
			n.Table = td
			docAnchor(n)
			doc.AddChild(doc.Root, id)
			if err := docProjectImages(ctx, doc, store, doc.Root, b.Images); err != nil {
				return err
			}
			continue
		}
		if b.List != nil {
			if curList != 0 {
				was, _ := doc.Node(curList).Attrs["md.ordered"].(bool)
				if was != b.List.Ordered {
					curList = 0
				}
			}
			if curList == 0 {
				id := doc.NewNode()
				g := doc.Node(id)
				g.Layer = LayerBody
				g.Type = LabelGroup
				g.Group = &Group{Kind: GroupList}
				g.Attrs = Attrs{"md.ordered": b.List.Ordered, "doc.ordered": b.List.Ordered}
				doc.AddChild(doc.Root, id)
				curList = id
			}
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelListItem
			n.Text = b.Text
			if n.Attrs == nil {
				n.Attrs = Attrs{}
			}
			n.Attrs["doc.level"] = b.List.Level
			if b.List.Marker != "" {
				n.Attrs["doc.marker"] = b.List.Marker
				n.Attrs["docx.marker"] = b.List.Marker
			}
			if len(b.Links) > 0 {
				n.Links = append([]string(nil), b.Links...)
			}
			if b.Bold || b.Italic {
				n.Style = &Style{Bold: b.Bold, Italic: b.Italic}
			}
			if a := alignStyle(b.Align); a != "" {
				if n.Style != nil {
					n.Style.Align = a
				} else {
					n.Style = &Style{Align: a}
				}
			}
			docAnchor(n)
			doc.AddChild(curList, id)
			if err := docProjectImages(ctx, doc, store, id, b.Images); err != nil {
				return err
			}
			continue
		}
		resetList()
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerBody
		switch {
		case b.Level == 1:
			n.Type = LabelTitle
			n.Level = 1
		case b.Level > 1:
			n.Type = LabelSectionHeader
			n.Level = b.Level
		default:
			n.Type = LabelText
		}
		n.Text = b.Text
		if len(b.Links) > 0 {
			n.Links = append([]string(nil), b.Links...)
		}
		if b.Bold || b.Italic {
			n.Style = &Style{Bold: b.Bold, Italic: b.Italic}
		}
		if a := alignStyle(b.Align); a != "" {
			if n.Style != nil {
				n.Style.Align = a
			} else {
				n.Style = &Style{Align: a}
			}
		}
		docAnchor(n)
		doc.AddChild(doc.Root, id)
		if err := docProjectImages(ctx, doc, store, id, b.Images); err != nil {
			return err
		}
	}
	for _, text := range res.Headers {
		docFurniture(doc, text, "header")
	}
	for _, text := range res.Footers {
		docFurniture(doc, text, "footer")
	}
	for _, text := range res.Footnotes {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = text
		n.Attrs = Attrs{"doc.part": "footnote"}
		docAnchor(n)
		doc.AddChild(doc.Root, id)
	}
	if len(res.Revisions) > 0 {
		authors := map[string]bool{}
		for _, r := range res.Revisions {
			if r.Author != "" {
				authors[r.Author] = true
			}
		}
		root := doc.Node(doc.Root)
		if root.Attrs == nil {
			root.Attrs = Attrs{}
		}
		names := make([]string, 0, len(authors))
		for a := range authors {
			names = append(names, a)
		}
		sort.Strings(names)
		root.Attrs["doc.revision.authors"] = strings.Join(names, ", ")
		root.Attrs["doc.revision.count"] = len(res.Revisions)
		for _, r := range res.Revisions {
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerNotes
			n.Type = LabelText
			// Deletion spans carry the removed text (it is skipped from the
			// body); insertion spans stay empty -- their text already lives in
			// the body stream.
			if r.Action == "delete" {
				n.Text = r.Text
			}
			attrs := Attrs{"doc.part": "revision", "doc.revision.action": r.Action, "doc.revision.author": r.Author}
			if r.Date != "" {
				attrs["doc.revision.date"] = r.Date
			}
			n.Attrs = attrs
			doc.AddChild(doc.Root, id)
		}
	}
	return nil
}

// docTableToData converts a DOC internal table (including nested tables) into an IR table grid.
func docTableToData(t *docbin.Table) *TableData {
	td := &TableData{Cells: make([][]Cell, len(t.Rows)), Rows: len(t.Rows)}
	for i, row := range t.Rows {
		cells := make([]Cell, len(row))
		for j, c := range row {
			oc := Cell{Text: c.Text, RowSpan: c.RowSpan, ColSpan: c.ColSpan, Header: c.Header}
			for k := range c.Nested {
				oc.NestedTables = append(oc.NestedTables, docTableToData(&c.Nested[k]))
			}
			cells[j] = oc
		}
		td.Cells[i] = cells
		if len(cells) > td.Cols {
			td.Cols = len(cells)
		}
	}
	return td
}

// docProjectImages projects DOC inline/floating images as Media + picture nodes
// (attached under parent; media is stored via ResourceStore).
func docProjectImages(ctx context.Context, doc *Document, store ResourceStore, parent NodeID, imgs []docbin.Image) error {
	for _, img := range imgs {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		idx := len(doc.Media)
		ext := img.Ext
		if ext == "" {
			ext = "bin"
		}
		ref := "doc-img-" + fmt.Sprintf("%d", idx) + "." + ext
		m := Media{Ref: ref, MIMEType: img.MIME}
		storeMedia(ctx, store, &m, ref, img.Data)
		doc.Media = append(doc.Media, m)
		pid := doc.NewNode()
		pn := doc.Node(pid)
		pn.Layer = LayerBody
		pn.Type = LabelPicture
		pn.Media = &MediaRef{Index: idx}
		if img.Box != nil {
			pn.Prov = []Provenance{{BBox: &Rect{
				X0: img.Box.X0, Y0: img.Box.Y0,
				X1: img.Box.X1, Y1: img.Box.Y1,
			}}}
		}
		doc.AddChild(parent, pid)
	}
	return nil
}

// docFurniture projects header/footer text into the page furniture layer.
func docFurniture(doc *Document, text, kind string) {
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer = LayerFurniture
	n.Type = LabelText
	n.Text = text
	n.Attrs = Attrs{"doc.part": kind}
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: kind + ":" + text}}}}
	doc.AddChild(doc.Root, id)
}
