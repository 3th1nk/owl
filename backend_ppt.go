package owl

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/3th1nk/owl/internal/cfb"
	"github.com/3th1nk/owl/internal/ppt"
)

// parsePPT parses PowerPoint 97-2003 binary presentations: one slide container
// per page; shape-level elements (table/text/picture) take priority, falling
// back to the text atom path when there is no shape text.
func parsePPT(ctx context.Context, doc *Document, data []byte, password string, store ResourceStore) error {
	if err := ctxErr(ctx); err != nil {
		return err
	}
	slides, err := parsePPTSlides(ctx, data, password)
	if err != nil {
		return err
	}
	pj := &pptProjector{doc: doc, ctx: ctx, store: store}
	for i, sl := range slides {
		if err := pj.projectSlide(i+1, sl); err != nil {
			return err
		}
	}
	return nil
}

// parsePPTSlides opens the CFB PowerPoint streams, decrypts when protected
// and parses the presentation into slides. Shared by parsePPT and StreamPPT.
func parsePPTSlides(ctx context.Context, data []byte, password string) ([]ppt.Slide, error) {
	f, err := cfb.Open(data)
	if err != nil {
		return nil, err
	}
	stream, err := f.Stream("PowerPoint Document")
	if err != nil {
		return nil, fmt.Errorf("ppt: %w", err)
	}
	// Password-protected PowerPoint 97-2003: decrypt the PowerPoint Document
	// and Current User streams before parsing (no-op for unencrypted files).
	if user, err2 := f.Stream("Current User"); err2 == nil {
		stream, user, err = ppt.DecryptStreams(stream, user, password)
		if err != nil {
			if errors.Is(err, ppt.ErrPasswordRequired) {
				return nil, fmt.Errorf("%w: %v", ErrPasswordRequired, err)
			}
			return nil, err
		}
	}
	pictures, _ := f.Stream("Pictures")
	return ppt.ParseCtx(ctx, stream, pictures)
}

func pptApplyBlockStyle(n *Node, b ppt.Block) {
	st := &Style{Bold: b.Bold, Italic: b.Italic, Strike: b.Strike}
	if b.FillColor != "" {
		st.Highlight = "#" + b.FillColor
	}
	if a := alignStyle(b.Align); a != "" {
		st.Align = a
	}
	if b.Underline {
		st.Underline = UnderlineSingle
	}
	if b.Baseline > 0 {
		st.VertAlign = VertAlignSuperscript
	} else if b.Baseline < 0 {
		st.VertAlign = VertAlignSubscript
	}
	if *st != (Style{}) {
		n.Style = st
	}
	if len(b.Links) > 0 {
		n.Links = append([]string(nil), b.Links...)
	}
}

type pptListFrame struct {
	id       NodeID
	ordered  bool
	lastItem NodeID
}

// pptProjector holds the state for projecting one or more slides into a
// document (parsePPT uses one projector for all slides; StreamPPT creates a
// fresh projector and document per slide).
type pptProjector struct {
	doc       *Document
	ctx       context.Context
	store     ResourceStore
	slideNo   int
	listStack []pptListFrame
}

func (pj *pptProjector) addBlock(groupID NodeID, b ppt.Block) {
	if b.List {
		depth := b.Depth
		if depth < 0 {
			depth = 0
		}
		for len(pj.listStack) > depth+1 {
			pj.listStack = pj.listStack[:len(pj.listStack)-1]
		}
		for len(pj.listStack) < depth+1 {
			parent := groupID
			if len(pj.listStack) > 0 {
				top := pj.listStack[len(pj.listStack)-1]
				if top.lastItem != 0 {
					parent = top.lastItem
				} else {
					parent = top.id
				}
			}
			gid := pj.doc.NewNode()
			gn := pj.doc.Node(gid)
			gn.Layer = LayerBody
			gn.Type = LabelGroup
			gn.Group = &Group{Kind: GroupList}
			gn.Attrs = Attrs{"ppt.ordered": b.Ordered, "md.ordered": b.Ordered}
			pj.doc.AddChild(parent, gid)
			pj.listStack = append(pj.listStack, pptListFrame{id: gid, ordered: b.Ordered})
		}
		if pj.listStack[depth].ordered != b.Ordered {
			pj.listStack = pj.listStack[:depth]
			pj.addBlock(groupID, b)
			return
		}
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelListItem
		n.Text = b.Text
		pptApplyBlockStyle(n, b)
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "slide:" + strconv.Itoa(pj.slideNo)}}}}
		pj.doc.AddChild(pj.listStack[depth].id, id)
		pj.listStack[depth].lastItem = id
		return
	}
	pj.listStack = pj.listStack[:0]
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	if b.Title {
		n.Type = LabelTitle
		n.Level = 1
	} else {
		n.Type = LabelText
	}
	n.Text = b.Text
	pptApplyBlockStyle(n, b)
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "slide:" + strconv.Itoa(pj.slideNo)}}}}
	pj.doc.AddChild(groupID, id)
}

func (pj *pptProjector) addPicture(groupID NodeID, img *ppt.Image) error {
	if err := ctxErr(pj.ctx); err != nil {
		return err
	}
	idx := len(pj.doc.Media)
	ext := img.Ext
	if ext == "" {
		ext = "bin"
	}
	ref := "ppt-img-" + strconv.Itoa(idx) + "." + ext
	m := Media{Ref: ref, MIMEType: img.MIME}
	storeMedia(pj.ctx, pj.store, &m, ref, img.Data)
	pj.doc.Media = append(pj.doc.Media, m)
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: idx}
	pj.doc.AddChild(groupID, id)
	return nil
}

// projectSlide projects one slide as a GroupSlide root child.
func (pj *pptProjector) projectSlide(slideNo int, sl ppt.Slide) error {
	if err := ctxErr(pj.ctx); err != nil {
		return err
	}
	pj.slideNo = slideNo
	pj.listStack = pj.listStack[:0]
	groupID := pj.doc.NewNode()
	g := pj.doc.Node(groupID)
	g.Layer = LayerBody
	g.Type = LabelGroup
	g.Group = &Group{Kind: GroupSlide, Label: "slide-" + strconv.Itoa(slideNo)}
	g.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "slide:" + strconv.Itoa(slideNo)}}}}
	pj.doc.AddChild(pj.doc.Root, groupID)
	if len(sl.Elements) > 0 {
		for _, el := range sl.Elements {
			if el.Kind != ppt.ElementText {
				pj.listStack = pj.listStack[:0]
			}
			switch el.Kind {
			case ppt.ElementText:
				pj.addBlock(groupID, el.Block)
			case ppt.ElementTable:
				if el.Table != nil {
					td := &TableData{Rows: el.Table.Rows, Cols: el.Table.Cols}
					td.Cells = make([][]Cell, el.Table.Rows)
					for r := range td.Cells {
						td.Cells[r] = make([]Cell, el.Table.Cols)
					}
					for _, c := range el.Table.Cells {
						if c.Row < 0 || c.Row >= td.Rows || c.Col < 0 || c.Col >= td.Cols {
							continue
						}
						cell := Cell{Text: c.Text}
						if c.RowSpan > 1 {
							cell.RowSpan = c.RowSpan
						}
						if c.ColSpan > 1 {
							cell.ColSpan = c.ColSpan
						}
						td.Cells[c.Row][c.Col] = cell
					}
					id := pj.doc.NewNode()
					n := pj.doc.Node(id)
					n.Layer = LayerBody
					n.Type = LabelTable
					n.Table = td
					pj.doc.AddChild(groupID, id)
				}
			case ppt.ElementChart:
				if el.Chart != nil && el.Chart.NumRows > 0 && el.Chart.NumCols > 0 {
					td := &TableData{Rows: el.Chart.NumRows, Cols: el.Chart.NumCols, Cells: make([][]Cell, len(el.Chart.Cells))}
					for i, row := range el.Chart.Cells {
						cells := make([]Cell, len(row))
						for j, c := range row {
							cells[j] = Cell{Text: c.Text}
						}
						td.Cells[i] = cells
					}
					id := pj.doc.NewNode()
					n := pj.doc.Node(id)
					n.Layer = LayerBody
					n.Type = LabelTable
					n.Table = td
					n.Attrs = Attrs{"ppt.part": "chart"}
					pj.doc.AddChild(groupID, id)
				}
			case ppt.ElementPicture:
				if el.Picture != nil {
					if err := pj.addPicture(groupID, el.Picture); err != nil {
						return err
					}
				}
			}
		}
	} else {
		for _, b := range sl.Blocks {
			pj.addBlock(groupID, b)
		}
	}
	for _, note := range sl.Notes {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = note
		n.Attrs = Attrs{"ppt.notes": true}
		n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: "slide:" + strconv.Itoa(slideNo) + ":notes"}}}}
		pj.doc.AddChild(groupID, id)
	}
	return nil
}
