package owl

import (
	"context"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/docx"
)

// parseDOCX projects DOCX into IR: body blocks (headings/text/lists/tables/images),
// headers/footers into the page furniture layer.
func parseDOCX(ctx context.Context, doc *Document, data []byte, opts parseOptions) error {
	pkg, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		return err
	}
	dx, styles, err := docx.Read(ctx, pkg)
	if err != nil {
		return err
	}
	if dx.Truncated {
		opts.diags.add("docx.truncated", SeverityWarning, 0,
			"word/document.xml truncated; blocks after the break were skipped")
	}

	proj := &docxProjector{doc: doc, styles: styles, ctx: ctx, store: opts.store, pkg: pkg, media: map[string]int{}}
	for i, b := range dx.Blocks {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		switch {
		case b.Para != nil:
			proj.para(b.Para, i)
		case b.Table != nil:
			proj.table(b.Table, i)
		}
	}

	// Headers/footers -> page furniture layer.
	proj.furniture(dx.Headers, "header")
	proj.furniture(dx.Footers, "footer")
	// Comments and footnotes -> notes layer.
	proj.notes(dx.Comments, "comment")
	proj.notes(dx.Footnotes, "footnote")
	if opts.recursion != nil {
		if err := projectOOXMLAttachments(ctx, doc, pkg, "docx", opts); err != nil {
			return err
		}
	}
	return nil
}

// notes projects comment/footnote text into the notes layer.
func (pj *docxProjector) notes(texts []string, kind string) {
	for _, text := range texts {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerNotes
		n.Type = LabelText
		n.Text = text
		n.Attrs = Attrs{"docx.part": kind}
		pj.doc.AddChild(pj.doc.Root, id)
	}
}

// docxProjector holds the state for a single DOCX projection.
type docxProjector struct {
	doc         *Document
	styles      *docx.Styles
	currentList NodeID // current consecutive list container; 0 means none
	ctx         context.Context
	store       ResourceStore
	pkg         *ooxml.Package
	media       map[string]int // package path -> Media index (shared entry for repeated image refs)
}

// para projects a paragraph: heading, list item, or body text.
func (pj *docxProjector) para(p *docx.Para, index int) {
	text := strings.TrimSpace(p.Text)
	if text == "" && len(p.Images) == 0 {
		return
	}

	// Paragraph alignment: direct w:jc first, then the basedOn style chain.
	align := alignStyle(p.Align)
	if align == "" {
		align = alignStyle(pj.styles.StyleAlign(p.StyleID))
	}

	// Heading detection: style outline level (0-based) -> IR Level + 1. Numbered
	// headings merge the label into the heading text (docling semantics: the
	// number is part of the heading itself).
	if level := pj.styles.OutlineLevel(p.StyleID); level >= 0 {
		if p.Marker != "" {
			text = p.Marker + " " + text
		}
		pj.heading(text, level+1, index, blockStyle(align, p.Char))
		return
	}
	if p.Formula && !p.IsListItem() {
		pj.formulaBlock(text, index)
		return
	}
	if p.IsListItem() {
		pj.listItem(text, p.Level, p.Marker, index, blockStyle(align, p.Char))
		return
	}
	if p.Marker != "" {
		text = p.Marker + " " + text
	}
	pj.textBlock(text, p, index, blockStyle(align, p.Char))
}

// charStyle maps uniform run formatting to the IR typography fields (unknown
// vocabulary is dropped rather than guessed; colors are hex-validated at read
// time). Returns nil when nothing is declared.
func charStyle(c *docx.CharProps) *Style {
	if c == nil {
		return nil
	}
	st := &Style{
		FontName: c.FontName,
		FontSize: c.FontSize,
	}
	if c.Bold != nil {
		st.Bold = *c.Bold
	}
	if c.Italic != nil {
		st.Italic = *c.Italic
	}
	if c.Strike != nil {
		st.Strike = *c.Strike
	}
	switch c.Underline {
	case UnderlineNone, UnderlineSingle, UnderlineDouble, UnderlineDotted, UnderlineDashed, UnderlineWave:
		st.Underline = c.Underline
	}
	switch c.VertAlign {
	case VertAlignSuperscript, VertAlignSubscript:
		st.VertAlign = c.VertAlign
	}
	if c.Color != "" {
		st.Color = "#" + c.Color
	}
	if c.Highlight != "" {
		st.Highlight = "#" + c.Highlight
	}
	if *st == (Style{}) {
		return nil
	}
	return st
}

// blockStyle combines paragraph alignment with uniform character formatting
// into one node-level Style (nil when neither is declared).
func blockStyle(align string, c *docx.CharProps) *Style {
	st := charStyle(c)
	if a := alignStyle(align); a != "" {
		if st == nil {
			st = &Style{}
		}
		st.Align = a
	}
	return st
}

// heading projects a heading node.
func (pj *docxProjector) heading(text string, level, index int, style *Style) {
	pj.currentList = 0
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	if level == 1 {
		n.Type = LabelTitle
	} else {
		n.Type = LabelSectionHeader
	}
	n.Level = level
	n.Text = text
	n.Style = style
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: anchorAt(index)}}}}
	pj.doc.AddChild(pj.doc.Root, id)
}

// listItem projects a list item: consecutive items share one container; when
// ordered (real numbering) vs unordered (bullet) changes, start a new container --
// under Word semantics they are distinct lists.
func (pj *docxProjector) listItem(text string, level int, marker string, index int, style *Style) {
	ordered := marker != ""
	if pj.currentList != 0 {
		if was, _ := pj.doc.Node(pj.currentList).Attrs["md.ordered"].(bool); was != ordered {
			pj.currentList = 0
		}
	}
	if pj.currentList == 0 {
		id := pj.doc.NewNode()
		g := pj.doc.Node(id)
		g.Layer = LayerBody
		g.Type = LabelGroup
		g.Group = &Group{Kind: GroupList}
		if ordered {
			g.Attrs = Attrs{"md.ordered": true}
		}
		pj.doc.AddChild(pj.doc.Root, id)
		pj.currentList = id
	}
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelListItem
	n.Text = text
	if level > 0 || marker != "" {
		n.Attrs = Attrs{}
	}
	if level > 0 {
		n.Attrs["docx.level"] = level
	}
	if marker != "" {
		n.Attrs["docx.marker"] = marker
	}
	n.Style = style
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: anchorAt(index)}}}}
	pj.doc.AddChild(pj.currentList, id)
}

// formulaBlock projects a standalone OMML formula paragraph as a LabelFormula node.
func (pj *docxProjector) formulaBlock(latex string, index int) {
	pj.currentList = 0
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelFormula
	n.Text = latex
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: anchorAt(index)}}}}
	pj.doc.AddChild(pj.doc.Root, id)
}

// textBlock projects a body text paragraph (including images).
func (pj *docxProjector) textBlock(text string, p *docx.Para, index int, style *Style) {
	pj.currentList = 0
	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelText
	n.Text = text
	n.Style = style
	if len(p.Links) > 0 {
		n.Links = append([]string(nil), p.Links...)
	}
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: anchorAt(index)}}}}
	pj.doc.AddChild(pj.doc.Root, id)

	for _, ref := range p.Images {
		pj.picture(ref, id)
	}
}

// picture registers media and creates a picture node.
func (pj *docxProjector) picture(ref string, parent NodeID) {
	if idx, ok := pj.media[ref]; ok {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerBody
		n.Type = LabelPicture
		n.Media = &MediaRef{Index: idx}
		pj.doc.AddChild(parent, id)
		return
	}
	idx := len(pj.doc.Media)
	m := Media{Ref: ref}
	if data, err := pj.pkg.Part(ref); err == nil {
		storeMedia(pj.ctx, pj.store, &m, ref, data)
	}
	pj.media[ref] = idx
	pj.doc.Media = append(pj.doc.Media, m)

	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelPicture
	n.Media = &MediaRef{Index: idx}
	pj.doc.AddChild(parent, id)
}

// table projects a table: spans, gridBefore leading gaps, vMerge computed on
// logical columns; nested content is already in cell text.
func (pj *docxProjector) table(t *docx.Table, index int) {
	pj.currentList = 0
	td := projectNested(t)
	applyVMerges(td, t)
	markHeaderRow(td)

	id := pj.doc.NewNode()
	n := pj.doc.Node(id)
	n.Layer = LayerBody
	n.Type = LabelTable
	n.Table = td
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: anchorAt(index)}}}}
	pj.doc.AddChild(pj.doc.Root, id)
}

// projectNested projects docx.Table into TableData (grid/spans/nested recursion).
// The caller applies applyVMerges and markHeaderRow to the result.
func projectNested(t *docx.Table) *TableData {
	td := &TableData{}
	for _, row := range t.Rows {
		cells := make([]Cell, row.GridBefore+len(row.Cells))
		for i, c := range row.Cells {
			oc := Cell{Text: c.Text, Links: c.Links}
			if c.Span > 1 {
				oc.ColSpan = c.Span
			}
			if st := cellStyle(c); st != nil {
				oc.Style = st
			}
			for _, nt := range c.Nested {
				nc := projectNested(nt)
				applyVMerges(nc, nt)
				markHeaderRow(nc)
				oc.NestedTables = append(oc.NestedTables, nc)
			}
			cells[row.GridBefore+i] = oc
		}
		td.Cells = append(td.Cells, cells)
	}
	td.Rows = len(td.Cells)
	for _, row := range td.Cells {
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
	}
	return td
}

// cellStyle maps a cell's common alignment and uniform character formatting
// into one Cell.Style (nil when neither is declared).
func cellStyle(c docx.TCell) *Style {
	st := charStyle(c.Char)
	if a := alignStyle(c.Align); a != "" {
		if st == nil {
			st = &Style{}
		}
		st.Align = a
	}
	return st
}

// applyVMerges computes vertical merge spans from restart/continue markers;
// continue cells become empty placeholders. Row matching aligns on logical grid
// columns (gridBefore + preceding cell gridSpan sums), correctly handling slice
// index offsets caused by leading gridBefore and preceding horizontal gridSpan.
func applyVMerges(td *TableData, t *docx.Table) {
	type cellRef struct {
		cellIdx int // index into t.Rows[r].Cells
		tdIdx   int // index into td.Cells[r]
	}
	rowByCol := make([]map[int]cellRef, len(t.Rows))
	for r, row := range t.Rows {
		m := make(map[int]cellRef, len(row.Cells))
		col := row.GridBefore
		for i, c := range row.Cells {
			m[col] = cellRef{cellIdx: i, tdIdx: row.GridBefore + i}
			span := c.Span
			if span < 1 {
				span = 1
			}
			col += span
		}
		rowByCol[r] = m
	}

	for r0, row := range t.Rows {
		col := row.GridBefore
		for i0, c := range row.Cells {
			startCol := col
			spanW := c.Span
			if spanW < 1 {
				spanW = 1
			}
			col += spanW

			if c.VMerge != "restart" {
				continue
			}
			tdIdx0 := row.GridBefore + i0
			if r0 >= len(td.Cells) || tdIdx0 >= len(td.Cells[r0]) {
				continue
			}
			span := 1
			for r := r0 + 1; r < len(t.Rows); r++ {
				ref, ok := rowByCol[r][startCol]
				if !ok || t.Rows[r].Cells[ref.cellIdx].VMerge != "continue" {
					break
				}
				span++
				if r < len(td.Cells) && ref.tdIdx < len(td.Cells[r]) {
					td.Cells[r][ref.tdIdx] = Cell{}
				}
			}
			if span > 1 {
				td.Cells[r0][tdIdx0].RowSpan = span
			}
		}
	}
}

// furniture projects header/footer text into the page furniture layer.
func (pj *docxProjector) furniture(texts []string, kind string) {
	for _, text := range texts {
		id := pj.doc.NewNode()
		n := pj.doc.Node(id)
		n.Layer = LayerFurniture
		n.Type = LabelText
		n.Text = text
		n.Attrs = Attrs{"docx.part": kind}
		pj.doc.AddChild(pj.doc.Root, id)
	}
}

// anchorAt builds the block ordinal anchor "p:N".
func anchorAt(index int) string { return "p:" + strconv.Itoa(index) }
