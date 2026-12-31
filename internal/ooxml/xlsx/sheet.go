package xlsx

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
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

// StreamMeta is worksheet metadata available before streaming rows: merges,
// standalone table parts, and (when merges exist) the dense row index of each
// non-empty worksheet row plus the maximum column number.
type StreamMeta struct {
	Name        string
	Merges      []string
	Tables      []TablePart
	PresentRows map[int]int // sheet row number -> dense 0-based row index; set when Merges exist
	MaxCol      int         // maximum worksheet column number; set when Merges exist
}

// StreamSheet streams worksheet XML in record order. onMeta (optional) is
// called before the first row with merged ranges, table parts and merge
// support metadata; onRow (optional) receives each non-empty row and may stop
// the stream by returning a non-nil error. The worksheet part is streamed
// twice (a metadata/hyperlink pre-pass and the row pass) instead of being
// buffered in memory. ctx may be nil; when set, both passes poll it
// periodically.
func StreamSheet(ctx context.Context, p *ooxml.Package, entry *SheetEntry, shared []SharedString, styles *Styles, cellLimit int, onMeta func(*StreamMeta) error, onRow func(Row) error) error {
	pre, err := scanSheetStream(ctx, p, entry.Path)
	if err != nil {
		return fmt.Errorf("xlsx: scan worksheet metadata: %w", err)
	}
	meta := &StreamMeta{Name: entry.Name, Merges: pre.merges}
	if len(pre.merges) > 0 {
		meta.PresentRows, meta.MaxCol = pre.present, pre.maxCol
	}
	if len(pre.tablePartIDs) > 0 {
		rels := p.RelsOf(entry.Path)
		for _, rid := range pre.tablePartIDs {
			if rel, ok := rels.ByID(rid); ok && !rel.External {
				if tp := readTablePart(p, rel.Target); tp != nil {
					meta.Tables = append(meta.Tables, *tp)
				}
			}
		}
	}
	if onMeta != nil {
		if err := onMeta(meta); err != nil {
			return err
		}
	}
	hyper := pre.hyperlinks

	var row Row
	var cell Cell
	var text strings.Builder       // text of the current v or is element
	var rr richRuns                // formatting runs of the current is element
	var formulaBuf strings.Builder // text of the current f element (see Cell note: must not be embedded)
	depthV, depthF, depthIS := 0, 0, 0
	cellCount := 0
	lastRowIndex := 0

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
	finishRow := func() error {
		prevWidth := 0
		if len(row.Cells) > 0 {
			if row.Index == 0 {
				row.Index = lastRowIndex + 1
			}
			lastRowIndex = row.Index
			prevWidth = len(row.Cells)
			if onRow != nil {
				if err := onRow(row); err != nil {
					return err
				}
			}
		}
		row = Row{}
		// Rows in a sheet are usually uniform width: preallocate the next
		// row's cells from the previous width so append does not grow through
		// 1→2→4→8 on every row (the dominant allocation on million-row
		// sheets). Very wide sparse rows keep the natural growth path.
		if prevWidth > 0 && prevWidth <= 1024 {
			row.Cells = make([]Cell, 0, prevWidth)
		}
		return nil
	}

	rc, err := p.OpenPart(entry.Path)
	if err != nil {
		return fmt.Errorf("xlsx: %w", err)
	}
	defer rc.Close()
	tokens := 0
	err = ooxml.DecodeXMLTokenizeReader(rc, func(_ *xml.Decoder, tok xml.Token) error {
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
				if cellLimit > 0 && cellCount >= cellLimit {
					return fmt.Errorf("xlsx: sheet %s exceeds cell cap %d", entry.Name, cellLimit)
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
				if err := finishRow(); err != nil {
					return err
				}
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
		return fmt.Errorf("xlsx: parse worksheet: %w", err)
	}
	return nil
}

// sheetPrepass is the streaming metadata pre-pass result: merges, table part
// ids, dense row indexes, maximum column and hyperlink targets.
type sheetPrepass struct {
	merges       []string
	tablePartIDs []string
	present      map[int]int
	maxCol       int
	hyperlinks   map[string]string
	hyperRefs    []sheetHyperRef
}

type sheetHyperRef struct {
	ref string
	id  string
}

// sheetMetaMarkers are the element names whose presence requires a full
// metadata pre-pass (merges, standalone table parts, hyperlinks).
var sheetMetaMarkers = [][]byte{
	[]byte("<mergeCell"),
	[]byte("<tablePart"),
	[]byte("<hyperlink"),
}

// sheetMarkers scans the worksheet part once with a plain byte scan to check
// whether any metadata marker element is present, without XML tokenization.
func sheetMarkers(ctx context.Context, p *ooxml.Package, path string) (bool, error) {
	rc, err := p.OpenPart(path)
	if err != nil {
		return false, err
	}
	defer rc.Close()
	buf := make([]byte, 64<<10)
	window := make([]byte, 0, len(buf)+16)
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return false, err
			}
		}
		n, rerr := rc.Read(buf)
		if n > 0 {
			window = append(window, buf[:n]...)
			for _, needle := range sheetMetaMarkers {
				if bytes.Contains(window, needle) {
					return true, nil
				}
			}
			keep := 16
			if keep > len(window) {
				keep = len(window)
			}
			copy(window, window[len(window)-keep:])
			window = window[:keep]
		}
		if rerr != nil {
			if rerr == io.EOF {
				return false, nil
			}
			return false, rerr
		}
	}
}

// scanSheetStream collects worksheet metadata and hyperlink references
// without buffering the part: a fast marker scan skips XML tokenization for
// plain sheets; marker-bearing sheets get a full metadata token pass.
func scanSheetStream(ctx context.Context, p *ooxml.Package, path string) (*sheetPrepass, error) {
	has, err := sheetMarkers(ctx, p, path)
	if err != nil {
		return nil, err
	}
	if !has {
		return &sheetPrepass{}, nil
	}
	rc, err := p.OpenPart(path)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	pre := &sheetPrepass{present: map[int]int{}}
	rowNum := 0
	hasCell := false
	lastRow := 0
	dense := 0
	tokens := 0
	err = ooxml.DecodeXMLTokenizeReader(rc, func(_ *xml.Decoder, tok xml.Token) error {
		if ctx != nil {
			if tokens++; tokens&8191 == 0 {
				if cerr := ctx.Err(); cerr != nil {
					return cerr
				}
			}
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				rowNum = 0
				if rv := attrVal(t, "r"); rv != "" {
					if n, cerr := strconv.Atoi(rv); cerr == nil && n > 0 {
						rowNum = n
					}
				}
				hasCell = false
			case "c":
				hasCell = true
				if ref := attrVal(t, "r"); ref != "" {
					if col, _, ok := parseRef(ref); ok && col > pre.maxCol {
						pre.maxCol = col
					}
				}
			case "mergeCell":
				if ref := attrVal(t, "ref"); ref != "" {
					pre.merges = append(pre.merges, ref)
				}
			case "tablePart":
				if rid := attrVal(t, "id"); rid != "" {
					pre.tablePartIDs = append(pre.tablePartIDs, rid)
				}
			case "hyperlink":
				if ref := attrVal(t, "ref"); ref != "" {
					if rid := attrVal(t, "id"); rid != "" {
						pre.hyperRefs = append(pre.hyperRefs, sheetHyperRef{ref: ref, id: rid})
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "row" {
				if hasCell {
					rn := rowNum
					if rn == 0 {
						rn = lastRow + 1
					}
					pre.present[rn] = dense
					dense++
					lastRow = rn
				}
				rowNum = 0
				hasCell = false
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(pre.hyperRefs) > 0 {
		rels := p.RelsOf(path)
		pre.hyperlinks = map[string]string{}
		for _, hr := range pre.hyperRefs {
			rel, ok := rels.ByID(hr.id)
			if !ok || !rel.External {
				continue
			}
			if col, row, ok := parseRef(hr.ref); ok {
				pre.hyperlinks[refKey(col, row)] = rel.Target
			}
		}
	}
	return pre, nil
}

// ReadSheet reads a worksheet: streams worksheet XML, keeping declared row and
// cell indices. ctx may be nil; when set, both streaming passes poll it
// periodically so cancellation stays responsive on million-row sheets.
func ReadSheet(ctx context.Context, p *ooxml.Package, entry *SheetEntry, shared []SharedString, styles *Styles) (*Sheet, error) {
	sh := &Sheet{Name: entry.Name}
	err := StreamSheet(ctx, p, entry, shared, styles, maxCells,
		func(meta *StreamMeta) error {
			sh.Merges, sh.Tables = meta.Merges, meta.Tables
			return nil
		},
		func(row Row) error {
			sh.Rows = append(sh.Rows, row)
			return nil
		})
	if err != nil {
		return nil, err
	}
	return sh, nil
}

// refKey builds a cell reference key (column, row).
func refKey(col, row int) string {
	return strconv.Itoa(row) + ":" + strconv.Itoa(col)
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
