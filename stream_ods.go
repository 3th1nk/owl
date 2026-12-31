package owl

// Incremental ODS row streaming: walks content.xml token by token, projects
// one worksheet row at a time without building the IR table, and follows
// parseODF's cell/repeat/span/header semantics. Input bytes are still read in
// full (Source contract).

import (
	"context"
	"encoding/xml"
	"fmt"
	"path/filepath"
	"strconv"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/detect"
	"github.com/3th1nk/owl/internal/ooxml"
)

// ODSRow is one row emitted by StreamODS. Row is the 1-based dense row
// number within the sheet (matching the row order of Parse's TableData; empty
// rows are omitted and repeated rows are expanded). Cells are in column order
// without trailing empty-cell padding to the sheet-wide column count.
type ODSRow struct {
	Sheet string `json:"sheet"`
	Row   int    `json:"row"`
	Cells []Cell `json:"cells"`
}

// StreamODS reads an ODS spreadsheet row by row without building the IR,
// calling yield for each non-empty worksheet row in sheet order. Returning a
// non-nil error from yield stops the stream and is returned unchanged. Only
// ODS input is supported; other formats return ErrUnsupported. Hidden tables
// are skipped. Cell text/value fallbacks, column/row repeats (rows capped at
// 1024 repeats like Parse), spans, covered-cell placeholders, styles, links
// and the leading-header heuristic match Parse's TableData projection; rows
// are not padded with trailing empty cells. Charts and embedded images remain
// available through Parse.
func StreamODS(ctx context.Context, src *Source, yield func(ODSRow) error, opts ...Option) error {
	if src == nil {
		return ErrEmptySource
	}
	if yield == nil {
		return fmt.Errorf("owl: StreamODS: nil yield callback")
	}
	data, err := src.ReadAll()
	if err != nil {
		return err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if o.store == nil && o.mediaDir != "" {
		o.store = &DirStore{Dir: filepath.Join(o.mediaDir, mediaScope(src))}
	}
	if err := ctxErr(ctx); err != nil {
		return err
	}
	if Format(detect.Sniff(src.Name, data)) != FormatODS {
		return fmt.Errorf("%w: StreamODS supports ODS input only", ErrUnsupported)
	}
	z, err := archive.OpenPackage(data, 20000, 256<<20, 512<<20)
	if err != nil {
		return err
	}
	stylesTree, err := readODFStylesTree(ctx, z)
	if err != nil {
		return err
	}
	rc, err := openODFContentStream(z)
	if err != nil {
		return err
	}
	defer rc.Close()
	src.MIME = mimeOf(FormatODS)

	listStyles := map[string]bool{}
	styleParents := map[string]string{}
	styles := newODFStyles()
	dec := ooxml.NewXMLDecoder(rc)
	head := &ooxml.TreeNode{}
	bodyStart, err := streamODFHead(ctx, dec, head)
	if err != nil {
		return err
	}
	if bodyStart == nil {
		return fmt.Errorf("odf: content.xml has no office:body")
	}
	collectODFListStyles(head, listStyles)
	collectODFStyleParents(head, styleParents)
	collectODFStyles(head, styles)
	if stylesTree != nil {
		collectODFListStyles(stylesTree, listStyles)
		collectODFStyleParents(stylesTree, styleParents)
		collectODFStyles(stylesTree, styles)
	}
	op := &odfParse{
		ctx:         ctx,
		z:           z,
		store:       o.store,
		styles:      styles,
		listStyles:  listStyles,
		styleLevels: resolveODFStyleLevels(styleParents),
	}
	sheetStart, err := streamODFFindChild(ctx, dec, "spreadsheet")
	if err != nil {
		return err
	}
	if sheetStart == nil {
		return fmt.Errorf("ods: no office:spreadsheet body")
	}
	for {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		tok, err := dec.Token()
		if err != nil {
			if cerr := ctxErr(ctx); cerr != nil {
				return cerr
			}
			if isStreamSizeCapError(err) {
				return err
			}
			return nil // tolerate truncation like ParseTreeCtx
		}
		switch t := tok.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			if t.Name.Local != "table" {
				if err := skipXMLSubtreeCtx(ctx, dec); err != nil {
					if cerr := ctxErr(ctx); cerr != nil {
						return cerr
					}
					if isStreamSizeCapError(err) {
						return err
					}
					return nil // tolerate truncation
				}
				continue
			}
			if err := streamODSTable(ctx, dec, t, op, yield); err != nil {
				return err
			}
		}
	}
}

// streamODSTable streams the rows of one table:table element (the start token
// has already been consumed; the matching end token is consumed here).
func streamODSTable(ctx context.Context, dec *xml.Decoder, start xml.StartElement, op *odfParse, yield func(ODSRow) error) error {
	tbl := ooxml.NewTreeNode(start)
	if !op.tableVisible(tbl) {
		if err := skipXMLSubtreeCtx(ctx, dec); err != nil {
			if cerr := ctxErr(ctx); cerr != nil {
				return cerr
			}
			if isStreamSizeCapError(err) {
				return err
			}
			return nil // tolerate truncation
		}
		return nil
	}
	sheet := tbl.Attr("name")
	shownRows := 0
	var held []odfCellInfo
	emitHeld := func(markHeader bool) error {
		if held == nil {
			return nil
		}
		if markHeader {
			odsMarkFirstRowHeader(held)
		}
		shownRows++
		row := ODSRow{Sheet: sheet, Row: shownRows, Cells: odsRowCells(held)}
		held = nil
		if err := ctxErr(ctx); err != nil {
			return err
		}
		return yield(row)
	}
	push := func(cells []odfCellInfo) error {
		if len(cells) == 0 {
			return nil
		}
		if held != nil {
			if err := emitHeld(true); err != nil {
				return err
			}
		}
		if shownRows == 0 {
			held = cells
			return nil
		}
		if err := ctxErr(ctx); err != nil {
			return err
		}
		shownRows++
		return yield(ODSRow{Sheet: sheet, Row: shownRows, Cells: odsRowCells(cells)})
	}
	headers := []bool{false} // ancestor header-context stack; top = current
	for len(headers) > 0 {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		tok, err := dec.Token()
		if err != nil {
			if cerr := ctxErr(ctx); cerr != nil {
				return cerr
			}
			if isStreamSizeCapError(err) {
				return err
			}
			break // tolerate truncation
		}
		switch t := tok.(type) {
		case xml.EndElement:
			headers = headers[:len(headers)-1]
		case xml.StartElement:
			switch t.Name.Local {
			case "table-row":
				rowNode, readErr := ooxml.ReadSubtreeCtx(ctx, dec, t)
				if readErr != nil {
					if cerr := ctxErr(ctx); cerr != nil {
						return cerr
					}
					if isStreamSizeCapError(readErr) {
						return readErr
					}
				}
				cells := op.odfParseTableRow(rowNode, headers[len(headers)-1])
				if len(cells) > 0 {
					rep := 1
					if v, err := strconv.Atoi(rowNode.Attr("number-rows-repeated")); err == nil && v > 1 {
						rep = v
					}
					if rep > 1024 {
						rep = 1024
					}
					for i := 0; i < rep; i++ {
						cp := cells
						if i > 0 {
							cp = make([]odfCellInfo, len(cells))
							copy(cp, cells)
						}
						if err := push(cp); err != nil {
							return err
						}
					}
				}
				if readErr != nil {
					if err := emitHeld(false); err != nil {
						return err
					}
					return nil
				}
			case "table-header-rows":
				headers = append(headers, true)
			case "table-row-group", "table-rows", "table-header-columns":
				headers = append(headers, headers[len(headers)-1])
			default:
				if err := skipXMLSubtreeCtx(ctx, dec); err != nil {
					if cerr := ctxErr(ctx); cerr != nil {
						return cerr
					}
					if isStreamSizeCapError(err) {
						return err
					}
					return nil // tolerate truncation
				}
			}
		}
	}
	return emitHeld(false)
}

// odsMarkFirstRowHeader applies the ODS leading-header heuristic shared by
// Parse and Stream to the first row (text-only and non-empty; the caller
// guarantees that a second row exists).
func odsMarkFirstRowHeader(row []odfCellInfo) {
	hasText, hasValue := false, false
	for _, ci := range row {
		if ci.cell.Text != "" {
			hasText = true
		}
		if ci.isValue {
			hasValue = true
		}
	}
	if !hasText || hasValue {
		return
	}
	for i := range row {
		if row[i].cell.Text != "" {
			row[i].cell.Header = true
		}
	}
}

// odsRowCells copies one row's cells for emission.
func odsRowCells(row []odfCellInfo) []Cell {
	out := make([]Cell, len(row))
	for i := range row {
		out[i] = row[i].cell
	}
	return out
}

// skipXMLSubtreeCtx consumes tokens through the end element matching an
// already-consumed start element.
func skipXMLSubtreeCtx(ctx context.Context, dec *xml.Decoder) error {
	depth := 1
	ticks := 0
	for depth > 0 {
		if ctx != nil {
			if ticks++; ticks&1023 == 0 {
				if err := ctxErr(ctx); err != nil {
					return err
				}
			}
		}
		tok, err := dec.Token()
		if err != nil {
			if cerr := ctxErr(ctx); cerr != nil {
				return cerr
			}
			return err
		}
		switch tok.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
		}
	}
	return nil
}
