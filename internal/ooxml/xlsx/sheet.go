package xlsx

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// maxCells caps the cell count of a single worksheet to prevent resource exhaustion.
const maxCells = 4 << 20

// Cell is the parsed result for a cell. Text is the human-readable value:
// numbers are rendered with the style's number format (General yields the raw
// number), dates/times use ISO, booleans are true/false, errors are kept as-is.
type Cell struct {
	Col     int // 1-based column number; inferred sequentially when the r attribute is missing
	Row     int // 1-based row number
	Text    string
	Raw     string // raw numeric value text; set only when formatting scaled or rounded the displayed text away from the original value
	Style   int    // style index from the s attribute; 0 when absent
	Formula string // raw formula text; empty when absent

	Hyperlink string // hyperlink URL (from /hyperlinks); empty when absent
	Runs      []Run  // rich-text formatting runs (shared strings, inline rich strings); nil for plain text

	// Do not embed strings.Builder in this struct: Cell is copied by value into
	// the row slice, and a Builder must not be copied after first use -- its
	// self-pointer addr points at the original variable, invisible to escape
	// analysis; the original stays on the stack while the copy carries a stack
	// pointer into the heap, so GC reports "found bad pointer in Go heap" (three
	// POI workbooks with formulas crash reliably under go1.27). Formula buffers
	// are local to ReadSheet; vet does not catch this.
	typed string // t attribute of <c>
}

// IsValue reports whether the cell is a number, date or boolean (text, formula
// string results and errors return false).
func (c Cell) IsValue() bool {
	switch c.typed {
	case "", "n", "b", "d":
		return true
	}
	return false
}

// Sheet is the parsed result of a single worksheet. Stored in record order;
// sparse rows are not padded.
type Sheet struct {
	Name   string
	Rows   []Row
	Merges []string    // merged ranges, e.g. "A1:B2"
	Tables []TablePart // standalone table parts (tableParts)
}

// Row is a line of cells in column order; sparse columns are filled in by the
// projection layer.
type Row struct {
	Index int // declared row number, 1-based; increments sequentially when missing
	Cells []Cell
}

// ReadSheet reads a worksheet: streams worksheet XML, keeping declared row and
// cell indices. ctx may be nil; when set, the hyperlink pre-pass and the main
// token loop poll it periodically so cancellation stays responsive on
// million-row sheets.
func ReadSheet(ctx context.Context, p *ooxml.Package, entry *SheetEntry, shared []SharedString, styles *Styles) (*Sheet, error) {
	data, err := p.Part(entry.Path)
	if err != nil {
		return nil, fmt.Errorf("xlsx: %w", err)
	}

	sh := &Sheet{Name: entry.Name}
	var row Row
	var cell Cell
	var text strings.Builder       // text of the current v or is element
	var rr richRuns                // formatting runs of the current is element
	var formulaBuf strings.Builder // text of the current f element (see Cell note: must not be embedded)
	depthV, depthF, depthIS := 0, 0, 0
	cellCount := 0

	finishCell := func() {
		if cell.Col <= 0 {
			if n := len(row.Cells); n > 0 && row.Cells[n-1].Col < 1<<14 {
				cell.Col = row.Cells[n-1].Col + 1
			} else {
				cell.Col = 1
			}
		}
		cell.Row = row.Index
		cell.Text = resolveCellText(&cell, text.String(), shared, styles)
		cell.Formula = strings.TrimSpace(formulaBuf.String())
		row.Cells = append(row.Cells, cell)
		cellCount++
		cell = Cell{}
		text.Reset()
		formulaBuf.Reset()
		depthV, depthF, depthIS = 0, 0, 0
	}
	finishRow := func() {
		prevWidth := 0
		if len(row.Cells) > 0 {
			if row.Index == 0 {
				if n := len(sh.Rows); n > 0 {
					row.Index = sh.Rows[n-1].Index + 1
				} else {
					row.Index = 1
				}
			}
			sh.Rows = append(sh.Rows, row)
			prevWidth = len(row.Cells)
		}
		row = Row{}
		// Rows in a sheet are usually uniform width: preallocate the next
		// row's cells from the previous width so append does not grow through
		// 1→2→4→8 on every row (the dominant allocation on million-row
		// sheets). Very wide sparse rows keep the natural growth path.
		if prevWidth > 0 && prevWidth <= 1024 {
			row.Cells = make([]Cell, 0, prevWidth)
		}
	}

	hyper := hyperlinks(ctx, data, p, entry.Path)
	var tablePartIDs []string
	tokens := 0
	err = ooxml.DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		if ctx != nil {
			if tokens++; tokens&8191 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				if rv := attrVal(t, "r"); rv != "" {
					if n, err := strconv.Atoi(rv); err == nil && n > 0 {
						row.Index = n
					}
				}
			case "c":
				if cellCount >= maxCells {
					return fmt.Errorf("xlsx: sheet %s exceeds cell cap %d", entry.Name, maxCells)
				}
				if ref := attrVal(t, "r"); ref != "" {
					if col, rowNum, ok := parseRef(ref); ok {
						cell.Col, cell.Row = col, rowNum
						if row.Index == 0 {
							row.Index = rowNum
						}
					}
				}
				if sv := attrVal(t, "s"); sv != "" {
					if s, err := strconv.Atoi(sv); err == nil {
						cell.Style = s
					}
				}
				cell.typed = attrVal(t, "t")
			case "v":
				depthV++
			case "f":
				depthF++
			case "is":
				depthIS++
				rr.reset()
			case "r":
				if depthIS > 0 {
					rr.startRun()
				}
			case "rPr":
				if depthIS > 0 {
					rr.startProps()
				}
			case "rFont", "sz", "b", "i":
				if depthIS > 0 {
					rr.prop(t.Name.Local, t)
				}
			case "mergeCell":
				if ref := attrVal(t, "ref"); ref != "" {
					sh.Merges = append(sh.Merges, ref)
				}
			case "tablePart":
				if rid := attrVal(t, "id"); rid != "" {
					tablePartIDs = append(tablePartIDs, rid)
				}
			}

		case xml.CharData:
			switch {
			case depthF > 0:
				formulaBuf.Write(t)
			case depthV > 0 || depthIS > 0:
				text.Write(t)
				if depthIS > 0 {
					rr.text(t)
				}
			}

		case xml.EndElement:
			switch t.Name.Local {
			case "c":
				// Self-closing <c/> gets a synthesized EndElement from the decoder; finalize uniformly here.
				if cell.Col > 0 {
					if link, ok := hyper[refKey(cell.Col, cell.Row)]; ok {
						cell.Hyperlink = link
					}
				}
				finishCell()
			case "row":
				finishRow()
			case "v":
				if depthV > 0 {
					depthV--
				}
			case "f":
				if depthF > 0 {
					depthF--
				}
			case "is":
				if depthIS > 0 {
					depthIS--
					cell.Runs = rr.runs
				}
			case "r":
				if depthIS > 0 {
					rr.endRun()
				}
			case "rPr":
				if depthIS > 0 {
					rr.endProps()
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("xlsx: parse worksheet: %w", err)
	}
	if len(tablePartIDs) > 0 {
		rels := p.RelsOf(entry.Path)
		for _, rid := range tablePartIDs {
			if rel, ok := rels.ByID(rid); ok && !rel.External {
				if tp := readTablePart(p, rel.Target); tp != nil {
					sh.Tables = append(sh.Tables, *tp)
				}
			}
		}
	}
	return sh, nil
}

// refKey builds a cell reference key (column, row).
func refKey(col, row int) string {
	return strconv.Itoa(row) + ":" + strconv.Itoa(col)
}

// hyperlinks parses the worksheet's /hyperlinks (ref -> URL); r:id is resolved
// to an external target via the sheet's own rels. ctx may be nil; when set it
// is polled periodically (the pre-pass scans the full sheet bytes).
func hyperlinks(ctx context.Context, data []byte, p *ooxml.Package, sheetPath string) map[string]string {
	if !bytes.Contains(data, []byte("<hyperlink")) {
		return nil
	}
	rels := p.RelsOf(sheetPath)
	out := map[string]string{}
	tokens := 0
	_ = ooxml.DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		if ctx != nil {
			if tokens++; tokens&8191 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
		}
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "hyperlink" {
			return nil
		}
		ref := ""
		target := ""
		for _, a := range se.Attr {
			switch a.Name.Local {
			case "ref":
				ref = a.Value
			case "id":
				if rel, ok := rels.ByID(a.Value); ok && rel.External {
					target = rel.Target
				}
			}
		}
		if ref == "" || target == "" {
			return nil
		}
		if col, row, ok := parseRef(ref); ok {
			out[refKey(col, row)] = target
		}
		return nil
	})
	return out
}

// parseRef parses a cell reference: "B3" -> (column 2, row 3).
func parseRef(ref string) (col, row int, ok bool) {
	i := 0
	for ; i < len(ref); i++ {
		c := ref[i]
		switch {
		case c >= 'A' && c <= 'Z':
			col = col*26 + int(c-'A') + 1
		case c >= 'a' && c <= 'z':
			col = col*26 + int(c-'a') + 1
		default:
			goto digits
		}
		if col > 1<<20 {
			return 0, 0, false
		}
	}
digits:
	if col == 0 || i >= len(ref) {
		return 0, 0, false
	}
	row, err := strconv.Atoi(ref[i:])
	if err != nil || row <= 0 {
		return 0, 0, false
	}
	return col, row, true
}
