package docx

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Para is a paragraph block: text and properties are parsed as a minimal set.
type Para struct {
	Text    string
	StyleID string     // style ID referenced by pStyle
	NumID   int        // numbering definition ID; -1 means not a list item
	Level   int        // list level, default 0
	Marker  string     // numbering label ("1.", "a)", "1.1."); empty for bullets/unnumbered
	Align   string     // raw w:jc val ("" when undeclared; mapped to IR Align by the projector)
	Char    *CharProps // uniform character formatting across the paragraph's runs (nil when none or mixed)
	Formula bool       // whole paragraph is a standalone OMML formula (Text is LaTeX source without $$ delimiters)
	Images  []string
	Links   []string
}

// IsListItem reports whether the paragraph is a list item (any w:numPr makes it a list item).
func (p *Para) IsListItem() bool { return p.NumID >= 0 }

// TCell is a table cell. VMerge is "" (none), "restart", or "continue".
type TCell struct {
	Text       string
	Span       int // gridSpan, default 1
	VMerge     string
	Align      string     // raw w:jc value when every host paragraph declares the same one ("" when none or mixed)
	Char       *CharProps // uniform character formatting when every host paragraph agrees (nil when none or mixed)
	alignMixed bool       // internal: paragraphs declared conflicting alignments
	charMixed  bool       // internal: paragraphs declared conflicting character formatting
	Images     []string
	Links      []string
	Nested     []*Table // nested tables (w:tbl inside the cell, true nesting semantics; flattened text was removed)
}

// TRow is a table row.
type TRow struct {
	GridBefore int // trPr/gridBefore: grid columns skipped at the start of the row
	Cells      []TCell
}

// Table is a table block.
type Table struct {
	Rows     []TRow
	TblStyle string // w:tblStyle id referenced by tblPr (table style; its paragraph properties cascade into cells)
}

// Block is a body block: paragraph or table.
type Block struct {
	Para  *Para
	Table *Table
}

// docReader carries the numbering counter and style table for body reads. A
// nil pointer is valid: side reads such as headers/footers and comments do not
// participate in numbering counts.
type docReader struct {
	num    *Numbering
	styles *Styles
	ctx    context.Context // nil = no cancellation polling
	ticks  int
}

// Document is the parsed result of document.xml.
type Document struct {
	Blocks    []Block
	Headers   []string // header text
	Footers   []string // footer text
	Comments  []string // comment text
	Footnotes []string // footnote text
	Truncated bool     // true when malformed/truncated XML stopped the block walk early
}

// Read parses the DOCX main part: block-level elements (w:p/w:tbl, descending
// through sdt and ins) and header/footer part text referenced by sectPr. ctx
// may be nil; when set, the tree build and the block walk poll it
// periodically so cancellation stays responsive on large parts.
func Read(ctx context.Context, p *ooxml.Package) (*Document, *Styles, error) {
	var blocks []Block
	doc, styles, err := ReadStream(ctx, p, func(_ int, b Block, _ *Styles) error {
		blocks = append(blocks, b)
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	doc.Blocks = blocks
	return doc, styles, nil
}

// ReadStream parses the DOCX main part incrementally: it walks document.xml
// token by token, materializes one top-level body child (w:p, w:tbl, ...) at
// a time and calls yield with each body block, its 0-based block index
// (matching Document.Blocks produced by Read) and the parsed styles. The
// returned Document holds the auxiliary parts (Headers/Footers/Comments/
// Footnotes); Blocks stays nil. yield returning a non-nil error stops the read
// and is returned unchanged.
func ReadStream(ctx context.Context, p *ooxml.Package, yield func(index int, b Block, styles *Styles) error) (*Document, *Styles, error) {
	main := mainPartName(p)
	rc, err := p.OpenPart(main)
	if err != nil {
		return nil, nil, fmt.Errorf("docx: %w", err)
	}
	defer rc.Close()
	styles := ReadStyles(p, main)
	rels := p.RelsOf(main)
	r := &docReader{num: ReadNumbering(p, main), styles: styles, ctx: ctx}

	dec := ooxml.NewXMLDecoder(rc)
	bodyFound := false
	for !bodyFound {
		tok, err := dec.Token()
		if err != nil {
			if ctx != nil && ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if errors.Is(err, ooxml.ErrSizeCap) {
				return nil, nil, fmt.Errorf("docx: %w", err)
			}
			return nil, nil, fmt.Errorf("docx: missing w:body")
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "body" {
			bodyFound = true
		}
	}

	var sects []*ooxml.TreeNode
	index := 0
	stop := false
	truncated := false
	for !stop {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
		}
		tok, err := dec.Token()
		if err != nil {
			if ctx != nil && ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if errors.Is(err, ooxml.ErrSizeCap) {
				return nil, nil, fmt.Errorf("docx: %w", err)
			}
			truncated = true
			break // tolerate malformed/truncated XML: keep the blocks read so far
		}
		switch t := tok.(type) {
		case xml.EndElement:
			stop = true
		case xml.StartElement:
			node, subErr := ooxml.ReadSubtreeCtx(ctx, dec, t)
			if ctx != nil && ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if subErr != nil && errors.Is(subErr, ooxml.ErrSizeCap) {
				return nil, nil, fmt.Errorf("docx: %w", subErr)
			}
			if node.Name == "sectPr" {
				sects = append(sects, node)
			} else {
				sects = append(sects, node.Descendants("sectPr")...)
			}
			for _, b := range bodyChildBlocks(node, rels, r) {
				if err := yield(index, b, styles); err != nil {
					return nil, nil, err
				}
				index++
			}
			if subErr != nil {
				truncated = true
				stop = true
			}
		}
	}
	doc := readAuxiliaryParts(p, rels, sects)
	doc.Truncated = truncated
	return doc, styles, nil
}

// mainPartName resolves the main document part from the package root rels.
func mainPartName(p *ooxml.Package) string {
	main := "word/document.xml"
	if target, ok := p.ByKind(p.RootRels(), "officeDocument"); ok {
		main = target
	}
	return main
}

// bodyChildBlocks parses one top-level w:body child into blocks (mirroring the
// cases readBlocks handles).
func bodyChildBlocks(c *ooxml.TreeNode, rels ooxml.Rels, r *docReader) []Block {
	switch c.Name {
	case "p":
		return paraBlocks(c, rels, 0, r)
	case "oMathPara", "oMath":
		if latex := ommlToLatex(c); latex != "" {
			return []Block{{Para: &Para{Text: latex, NumID: -1, Formula: true}}}
		}
	case "tbl":
		if t := readTable(c, rels, 0, r); t != nil {
			return []Block{{Table: t}}
		}
	case "sdt":
		if content := c.Child("sdtContent"); content != nil {
			return readBlocks(content, rels, 0, r)
		}
	case "ins", "moveTo":
		return readBlocks(c, rels, 0, r)
	}
	return nil
}

// readAuxiliaryParts reads headers, footers, comments and footnotes referenced
// by the document body sections.
func readAuxiliaryParts(p *ooxml.Package, rels ooxml.Rels, sects []*ooxml.TreeNode) *Document {
	doc := &Document{}
	// Headers/footers: collect headerReference/footerReference from all
	// sectPr elements, deduplicate by part path, and read their text.
	seen := map[string]bool{}
	for _, sect := range sects {
		for _, ref := range sect.Children {
			kind := ""
			switch ref.Name {
			case "headerReference":
				kind = "header"
			case "footerReference":
				kind = "footer"
			default:
				continue
			}
			rel, ok := rels.ByID(ref.Attr("id"))
			if !ok || rel.External || seen[rel.Target] {
				continue
			}
			seen[rel.Target] = true
			if data, err := p.Part(rel.Target); err == nil {
				text := partText(data, rels)
				if strings.TrimSpace(text) != "" {
					if kind == "header" {
						doc.Headers = append(doc.Headers, text)
					} else {
						doc.Footers = append(doc.Footers, text)
					}
				}
			}
		}
	}

	// Comments and footnotes: locate parts by rel kind in the main part rels and build text lists.
	if rel, ok := rels.First("comments"); ok && !rel.External {
		if data, err := p.Part(rel.Target); err == nil {
			doc.Comments = collectNotes(data, "comment")
		}
	}
	if rel, ok := rels.First("footnotes"); ok && !rel.External {
		if data, err := p.Part(rel.Target); err == nil {
			doc.Footnotes = collectNotes(data, "footnote")
		}
	}
	return doc
}

// collectNotes extracts text from a comments/footnotes part (one entry per
// w:comment / w:footnote, skipping separator/continuationSeparator types).
func collectNotes(data []byte, elem string) []string {
	root, _ := ooxml.ParseTree(data)
	var out []string
	for _, el := range root.Descendants(elem) {
		if typ := el.Attr("type"); typ == "separator" || typ == "continuationSeparator" {
			continue
		}
		var paras []string
		for _, b := range readBlocks(el, ooxml.Rels{}, 0, nil) {
			if b.Para != nil && strings.TrimSpace(b.Para.Text) != "" {
				paras = append(paras, b.Para.Text)
			}
		}
		if text := strings.Join(paras, "\n"); text != "" {
			out = append(out, text)
		}
	}
	return out
}

// readBlocks parses block-level children. depth guards table nesting.
func readBlocks(n *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader) []Block {
	var blocks []Block
	for _, c := range n.Children {
		if r != nil && r.ctx != nil {
			if r.ticks++; r.ticks&1023 == 0 {
				if err := r.ctx.Err(); err != nil {
					return blocks
				}
			}
		}
		switch c.Name {
		case "p":
			blocks = append(blocks, paraBlocks(c, rels, depth, r)...)
		case "oMathPara", "oMath":
			if latex := ommlToLatex(c); latex != "" {
				blocks = append(blocks, Block{Para: &Para{Text: latex, NumID: -1, Formula: true}})
			}
		case "tbl":
			if t := readTable(c, rels, depth, r); t != nil {
				blocks = append(blocks, Block{Table: t})
			}
		case "sdt":
			// Content control: descend into sdtContent.
			if content := c.Child("sdtContent"); content != nil {
				blocks = append(blocks, readBlocks(content, rels, depth, r)...)
			}
		case "ins", "moveTo":
			// Tracked insertions and move targets: accepted revisions are body text; descend.
			blocks = append(blocks, readBlocks(c, rels, depth, r)...)
		case "del", "moveFrom":
			// Tracked deletions and move sources: not part of the final text after accepting revisions; skip.
		}
	}
	return blocks
}

// paraBlocks returns the paragraph and blocks for text boxes inside it: the
// host paragraph itself, followed by blocks from w:txbxContent. Text-box
// paragraphs are separate text blocks -- merging them into the host paragraph
// would glue their text into one paragraph (POI shapes-with-text.docx).
func paraBlocks(n *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader) []Block {
	var blocks []Block
	if b := readPara(n, rels, r); b != nil {
		blocks = append(blocks, Block{Para: b})
	}
	for _, box := range textBoxes(n) {
		blocks = append(blocks, readBlocks(box, rels, depth, r)...)
	}
	return blocks
}

// textBoxes collects all text boxes (w:txbxContent) in a paragraph, from both
// w:drawing (wps) and w:pict (VML) carriers. mc:AlternateContent Choice and
// Fallback are two carriers of the same text box; when Choice exists, only
// walk Choice to avoid collecting the same text twice.
func textBoxes(n *ooxml.TreeNode) []*ooxml.TreeNode {
	var out []*ooxml.TreeNode
	var walk func(*ooxml.TreeNode)
	walk = func(el *ooxml.TreeNode) {
		for _, c := range el.Children {
			switch c.Name {
			case "txbxContent":
				// Do not descend further: nested text boxes are collected recursively by paraBlocks of their paragraphs.
				out = append(out, c)
			case "del", "moveFrom", "pPr", "rPr":
				// Text boxes inside tracked deletions/move sources and property subtrees are not part of the final text.
			case "AlternateContent":
				if alt := c.Child("Choice"); alt != nil {
					walk(alt)
				} else if alt := c.Child("Fallback"); alt != nil {
					walk(alt)
				}
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// readPara parses a paragraph: minimal pPr and inline content (including OMML formulas).
func readPara(n *ooxml.TreeNode, rels ooxml.Rels, r *docReader) *Para {
	para := &Para{NumID: -1}
	var text strings.Builder
	var nonMathText bool
	var formulas []string
	var runProps []CharProps

	var walk func(*ooxml.TreeNode)
	walk = func(el *ooxml.TreeNode) {
		switch el.Name {
		case "pPr":
			readPPr(el, para)
			return // content inside properties is not body text
		case "rPr", "del", "moveFrom",
			"pPrChange", "rPrChange", "sectPrChange", "tblPrChange", "trPrChange", "tcPrChange":
			// Final view after accepting revisions: skip deleted/moved-from content (including images/links/breaks inside) and property revision history.
			return
		case "r":
			// Collect the effective formatting of text-bearing runs; the rPr
			// subtree itself stays skipped by the generic rPr case above.
			if runHasText(el) {
				runProps = append(runProps, effectiveChar(r, para, el))
			}
		case "oMathPara", "oMath":
			if latex := ommlToLatex(el); latex != "" {
				formulas = append(formulas, latex)
				text.WriteString("$" + latex + "$")
			}
			return
		case "t":
			s := cleanText(el.Text.String())
			if strings.TrimSpace(s) != "" {
				nonMathText = true
			}
			text.WriteString(s)
			return
		case "tab":
			text.WriteString("\t")
			return
		case "br", "cr":
			text.WriteString("\n")
			return
		case "drawing":
			// Images: blip r:embed resolves to an in-package path via relationships.
			for _, blip := range el.Descendants("blip") {
				if id := blip.Attr("embed"); id != "" {
					if rel, ok := rels.ByID(id); ok && !rel.External {
						para.Images = append(para.Images, rel.Target)
					}
				}
			}
			return
		case "txbxContent":
			return // text box content is collected as separate blocks by paraBlocks
		case "hyperlink":
			if anchor := el.Attr("anchor"); anchor != "" {
				para.Links = append(para.Links, "#"+anchor)
			} else if id := el.Attr("id"); id != "" {
				// w:hyperlink/@r:id resolves to a relationship whose Target is the
				// link destination: an absolute URL for TargetMode="External" (the
				// common web/email case) or an in-package path otherwise.
				if rel, ok := rels.ByID(id); ok {
					para.Links = append(para.Links, rel.Target)
				}
			}
			for _, c := range el.Children {
				walk(c)
			}
			return
		}
		for _, c := range el.Children {
			walk(c)
		}
	}
	walk(n)

	// The whole paragraph contains only OMML formulas (no other text/images/list):
	// mark as a standalone block formula; Text keeps bare LaTeX (projected as
	// LabelFormula, with $$ delimiters added by the export layer).
	if len(formulas) > 0 && !nonMathText && len(para.Images) == 0 && para.NumID < 0 {
		para.Formula = true
		para.Text = strings.Join(formulas, ` \\ `)
	} else {
		para.Text = text.String()
	}
	// Node-level character formatting: only when every text-bearing run agrees
	// on the effective value (style chain + rStyle + direct rPr).
	para.Char = uniformChar(runProps)
	// Apart from direct numPr, inherit numbering along the style chain (numId
	// and ilvl are independent, ilvl defaults to 0), then advance counters in
	// document order to get the label.
	if para.NumID < 0 && para.StyleID != "" && r != nil && r.styles != nil {
		if numID, ilvl := r.styles.StyleNumbering(para.StyleID); numID > 0 {
			para.NumID, para.Level = numID, ilvl
		}
	}
	if para.NumID > 0 && r != nil {
		para.Marker = r.num.Marker(para.NumID, para.Level)
	}
	return para
}

// runHasText reports whether the run carries any visible text (a w:t with
// content; tab/break/image-only runs do not participate in style uniformity).
func runHasText(run *ooxml.TreeNode) bool {
	for _, t := range run.Descendants("t") {
		if t.Text.String() != "" {
			return true
		}
	}
	return false
}

// effectiveChar resolves a run's effective character formatting: paragraph
// style chain, then the run's character style (w:rStyle), then direct rPr.
func effectiveChar(r *docReader, para *Para, run *ooxml.TreeNode) CharProps {
	var out CharProps
	if r != nil && r.styles != nil {
		out = r.styles.StyleChar(para.StyleID)
	}
	if rPr := run.Child("rPr"); rPr != nil {
		if r != nil && r.styles != nil {
			if rs := rPr.Child("rStyle"); rs != nil {
				out = out.mergeFrom(r.styles.RunChar(rs.Attr("val")))
			}
		}
		out = out.mergeFrom(parseCharProps(rPr))
	}
	return out
}

// readPPr parses the minimal paragraph properties: pStyle, numPr, and jc;
// outlineLvl is not handled here (headings are decided via styles), and
// numbering references record numId and ilvl.
func readPPr(ppr *ooxml.TreeNode, para *Para) {
	if style := ppr.Child("pStyle"); style != nil {
		para.StyleID = style.Attr("val")
	}
	if jc := ppr.Child("jc"); jc != nil {
		para.Align = jc.Attr("val")
	}
	if numPr := ppr.Child("numPr"); numPr != nil {
		numID := -1
		if el := numPr.Child("numId"); el != nil {
			if v, err := parseInt(el.Attr("val")); err == nil {
				numID = v
			}
		}
		para.Level = 0
		if el := numPr.Child("ilvl"); el != nil {
			if v, err := parseInt(el.Attr("val")); err == nil && v >= 0 && v <= 8 {
				para.Level = v
			}
		}
		// numId=0 clears inherited numbering and is not a list item.
		if numID > 0 {
			para.NumID = numID
		}
	}
}

// readTable parses a table: rows, cells and merge flags. When depth exceeds the limit it degrades to text.
func readTable(n *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader) *Table {
	t := &Table{}
	// w:tblPr/w:tblStyle: the referenced table style's paragraph properties
	// cascade into cells as the alignment fallback (see Styles.TableAlign).
	if tblPr := n.Child("tblPr"); tblPr != nil {
		if st := tblPr.Child("tblStyle"); st != nil {
			t.TblStyle = st.Attr("val")
		}
	}
	// sdt may wrap rows or cells at any level inside tbl (POI Bug66263
	// "SDT row test" and Bug54771: tbl-, tr- and tc-level wrapping forms);
	// collect them uniformly by recursive descent.
	collectRows(t, n, rels, depth, r)
	// Table style alignment cascades into cells whose paragraphs declared no
	// alignment of their own (direct or via the paragraph style chain).
	if t.TblStyle != "" && r != nil && r.styles != nil {
		if a := r.styles.TableAlign(t.TblStyle); a != "" {
			for ri := range t.Rows {
				for ci := range t.Rows[ri].Cells {
					c := &t.Rows[ri].Cells[ci]
					if c.Align == "" && !c.alignMixed {
						c.Align = a
					}
				}
			}
		}
	}
	if len(t.Rows) == 0 {
		return nil
	}
	return t
}

// collectRows collects rows in document order inside a container
// (tbl/sdtContent/ins/moveTo); skips rows deleted by revisions (trPr/del or
// del/moveFrom wrapping). Cells inside rows also descend through sdt and
// tracked insertions.
func collectRows(t *Table, n *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader) {
	for _, c := range n.Children {
		switch c.Name {
		case "tr":
			row := TRow{}
			if trPr := c.Child("trPr"); trPr != nil {
				if trPr.Child("del") != nil {
					continue // entire row deleted by revision
				}
				if gb := trPr.Child("gridBefore"); gb != nil {
					if v, err := parseInt(gb.Attr("val")); err == nil && v > 0 {
						if v > 63 {
							v = 63
						}
						row.GridBefore = v
					}
				}
			}
			collectCells(&row, c, rels, depth, r)
			if len(row.Cells) > 0 {
				t.Rows = append(t.Rows, row)
			}
		case "sdt":
			if content := c.Child("sdtContent"); content != nil {
				collectRows(t, content, rels, depth, r)
			}
		case "ins", "moveTo":
			collectRows(t, c, rels, depth, r)
		case "del", "moveFrom":
			// Skip rows deleted/moved-from by revisions.
		}
	}
}

// collectCells collects cells in document order inside a container
// (tr/sdtContent/ins/moveTo); skips cells deleted by revisions
// (tcPr/cellDel or del/moveFrom wrapping).
func collectCells(row *TRow, n *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader) {
	for _, c := range n.Children {
		switch c.Name {
		case "tc":
			cell := TCell{Span: 1}
			var text strings.Builder

			if tcPr := c.Child("tcPr"); tcPr != nil {
				if tcPr.Child("cellDel") != nil {
					continue // cell deleted by revision
				}
				if span := tcPr.Child("gridSpan"); span != nil {
					if v, err := parseInt(span.Attr("val")); err == nil && v > 1 {
						if v > 63 {
							v = 63
						}
						cell.Span = v
					}
				}
				if vm := tcPr.Child("vMerge"); vm != nil {
					if vm.Attr("val") == "restart" {
						cell.VMerge = "restart"
					} else {
						cell.VMerge = "continue" // omitted val means continue
					}
				}
			}
			collectCellContent(c, rels, depth, r, &text, &cell)
			cell.Text = text.String()
			row.Cells = append(row.Cells, cell)
		case "sdt":
			if content := c.Child("sdtContent"); content != nil {
				collectCells(row, content, rels, depth, r)
			}
		case "ins", "moveTo":
			collectCells(row, c, rels, depth, r)
		case "del", "moveFrom":
			// Skip cells deleted/moved-from by revisions.
		}
	}
}

// collectCellContent collects cell content: paragraphs and nested tables, descending through sdt and revisions.
func collectCellContent(tc *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader,
	text *strings.Builder, cell *TCell) {
	for _, c := range tc.Children {
		switch c.Name {
		case "p":
			// Host paragraphs and text-box paragraphs inside the cell (see paraBlocks)
			// are newline-separated; tables inside text boxes are treated as nested tables.
			for _, blk := range paraBlocks(c, rels, depth, r) {
				switch {
				case blk.Para != nil:
					if text.Len() > 0 {
						text.WriteString("\n")
					}
					if blk.Para.Formula {
						text.WriteString("$" + blk.Para.Text + "$")
					} else {
						text.WriteString(blk.Para.Text)
					}
					// Cell alignment: keep the common raw w:jc when all host
					// paragraphs agree (direct value or style chain); a mix of
					// declared and undeclared values also clears it.
					a := blk.Para.Align
					if a == "" && blk.Para.StyleID != "" && r != nil && r.styles != nil {
						a = r.styles.StyleAlign(blk.Para.StyleID)
					}
					switch {
					case a == "":
						if cell.Align != "" {
							cell.Align, cell.alignMixed = "", true
						}
					case cell.alignMixed:
						// stay cleared
					case cell.Align == "" || cell.Align == a:
						cell.Align = a
					default:
						cell.Align, cell.alignMixed = "", true
					}
					// Cell character formatting: the same agreement rule, over
					// the paragraphs' uniform run formatting.
					switch {
					case blk.Para.Char == nil:
						if cell.Char != nil {
							cell.Char, cell.charMixed = nil, true
						}
					case cell.charMixed:
						// stay cleared
					case cell.Char == nil:
						cell.Char = blk.Para.Char
					case cell.Char.equal(*blk.Para.Char):
						// keep
					default:
						cell.Char, cell.charMixed = nil, true
					}
					cell.Images = append(cell.Images, blk.Para.Images...)
					cell.Links = append(cell.Links, blk.Para.Links...)
				case blk.Table != nil && depth < 8:
					cell.Nested = append(cell.Nested, blk.Table) // tables inside text boxes also become structured nesting
				}
			}
		case "oMathPara", "oMath":
			if latex := ommlToLatex(c); latex != "" {
				if text.Len() > 0 {
					text.WriteString("\n")
				}
				text.WriteString("$" + latex + "$")
			}
		case "tbl":
			if depth < 8 {
				if nested_t := readTable(c, rels, depth+1, r); nested_t != nil {
					cell.Nested = append(cell.Nested, nested_t)
				}
			}
		case "sdt":
			if content := c.Child("sdtContent"); content != nil {
				collectCellContent(content, rels, depth, r, text, cell)
			}
		case "ins", "moveTo":
			collectCellContent(c, rels, depth, r, text, cell)
		case "del", "moveFrom":
			// Skip in-cell blocks deleted/moved-from by revisions.
		}
	}
}

// tableText flattens a table to text (one line per row, cells tab-separated).
func tableText(t *Table) string {
	var lines []string
	for _, row := range t.Rows {
		var cells []string
		for _, c := range row.Cells {
			cells = append(cells, strings.ReplaceAll(c.Text, "\n", " "))
		}
		lines = append(lines, strings.Join(cells, "\t"))
	}
	return strings.Join(lines, "\n")
}

// partText extracts paragraph text from a header/footer part (paragraphs newline-separated).
func partText(data []byte, rels ooxml.Rels) string {
	root, _ := ooxml.ParseTree(data)
	blocks := readBlocks(root, rels, 0, nil)
	var paras []string
	for _, b := range blocks {
		if b.Para != nil && strings.TrimSpace(b.Para.Text) != "" {
			paras = append(paras, b.Para.Text)
		}
	}
	return strings.Join(paras, "\n")
}

// cleanText matches craft's clean_text: newlines become spaces, control chars
// and the inline object placeholder U+FFFC are dropped, tabs are kept.
func cleanText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r':
			b.WriteByte(' ')
		case r == '\t':
			b.WriteRune(r)
		case r < 0x20 || r == 0xFFFC:
			// Drop control chars and inline object placeholders.
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// parseInt parses integer attributes leniently.
func parseInt(s string) (int, error) {
	s = strings.TrimSpace(s)
	neg := false
	if strings.HasPrefix(s, "-") {
		neg, s = true, s[1:]
	}
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	v := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("not a number")
		}
		v = v*10 + int(c-'0')
		if v > 1<<30 {
			return 0, fmt.Errorf("overflow")
		}
	}
	if neg {
		v = -v
	}
	return v, nil
}
