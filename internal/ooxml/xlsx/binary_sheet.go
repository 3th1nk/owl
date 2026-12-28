package xlsx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"

	"github.com/3th1nk/owl/internal/ooxml"
)

// BinaryCellLimit bounds the dense IR across the workbook, not merely the
// number of encoded cells. A single distant cell can imply a huge rectangle.
const BinaryCellLimit = 1 << 20

func binaryRK(v uint32) float64 {
	var x float64
	if v&2 != 0 {
		x = float64(int32(v) >> 2)
	} else {
		x = math.Float64frombits(uint64(v&^3) << 32)
	}
	if v&1 != 0 {
		x /= 100
	}
	return x
}

var binaryErrors = map[byte]string{0: "#NULL!", 7: "#DIV/0!", 15: "#VALUE!", 23: "#REF!", 29: "#NAME?", 36: "#NUM!", 42: "#N/A", 43: "#GETTING_DATA"}

// Formula records start with the cached value. The following flags and
// token stream are not an expression string; never execute workbook code.
func binaryValue(c *Cell, id int, b []byte, shared []SharedString, styles *Styles) error {
	// Cell value records 1-11 carry a 4-byte style index before the value;
	// 12-18 are the same records without it (id -= 11 maps them back), 0x3e
	// is the inline-string variant. Unknown ids are skipped.
	var num float64
	switch id {
	case 1:
		return nil
	case 2:
		if len(b) < 4 {
			return io.ErrUnexpectedEOF
		}
		num = binaryRK(little.Uint32(b))
	case 3, 11:
		if len(b) < 1 {
			return io.ErrUnexpectedEOF
		}
		c.typed = "e"
		c.Text = binaryErrors[b[0]]
		if c.Text == "" {
			c.Text = fmt.Sprintf("#ERROR(%d)", b[0])
		}
		return nil
	case 4, 10:
		if len(b) < 1 {
			return io.ErrUnexpectedEOF
		}
		c.typed = "b"
		c.Text = strconv.FormatBool(b[0] != 0)
		return nil
	case 5, 9:
		if len(b) < 8 {
			return io.ErrUnexpectedEOF
		}
		num = math.Float64frombits(little.Uint64(b))
	case 6, 8:
		text, _, err := wide(b)
		c.typed = "str"
		c.Text = text
		return err
	case 7:
		if len(b) < 4 {
			return io.ErrUnexpectedEOF
		}
		i := little.Uint32(b)
		if i >= uint32(len(shared)) {
			return errors.New("invalid shared string index")
		}
		c.typed = "s"
		c.Text = shared[i].Text
		c.Runs = shared[i].Runs
		return nil
	case 0x3e:
		text, runs, err := rich(b)
		c.typed = "inlineStr"
		c.Text = text
		c.Runs = resolveBiffRuns(text, runs, styles)
		return err
	default:
		return errors.New("unknown cell type")
	}
	if math.IsNaN(num) || math.IsInf(num, 0) {
		return errors.New("invalid number")
	}
	c.typed = "n"
	c.Text = resolveCellText(c, formatNumber(num), nil, styles)
	return nil
}

type binaryRange struct{ top, bottom, left, right int }

func readRange(b []byte) (binaryRange, error) {
	if len(b) < 16 {
		return binaryRange{}, io.ErrUnexpectedEOF
	}
	r := binaryRange{int(little.Uint32(b)), int(little.Uint32(b[4:])), int(little.Uint32(b[8:])), int(little.Uint32(b[12:]))}
	if r.top < 0 || r.left < 0 || r.top > r.bottom || r.left > r.right || r.bottom >= 1<<20 || r.right >= 1<<14 {
		return r, errors.New("invalid cell range")
	}
	return r, nil
}
func address(row, col int) string {
	var letters [3]byte
	i := len(letters)
	for col >= 0 {
		i--
		letters[i] = 'A' + byte(col%26)
		col = col/26 - 1
	}
	return string(letters[i:]) + strconv.Itoa(row+1)
}

// ReadBinarySheet populates only observed rows and cells, then fills gaps
// needed by Owl's positional table projection. Ignore stale BrtWsDim bounds.
func ReadBinarySheet(ctx context.Context, p *ooxml.Package, entry *SheetEntry, shared []SharedString, styles *Styles, remaining *int) (*Sheet, error) {
	sh := &Sheet{Name: entry.Name}
	row, col := -1, -1
	height, width := 0, 0
	// The dense grid is materialized per sheet, so a workbook-wide budget
	// counts rectangles: height*width of every observed sheet must fit in
	// what earlier sheets left of BinaryCellLimit.
	reserve := func(r, c int) error {
		height = max(height, r+1)
		width = max(width, c+1)
		if height > *remaining/width {
			return errors.New("worksheet exceeds dense cell budget")
		}
		return nil
	}
	inData := false
	links := make(map[binaryRange]string)
	tableRels := make(map[string]struct{})
	rels := p.RelsOf(entry.Path)
	work := BinaryCellLimit
	err := binaryPart(ctx, p, entry.Path, 0x81, 0x82, func(id int, b []byte) error {
		switch id {
		case brtListPart:
			relID, _, err := wide(b)
			if err != nil {
				return err
			}
			if relID == "" {
				return errors.New("empty table relationship")
			}
			if _, ok := tableRels[relID]; !ok && len(tableRels) >= 65536 {
				return errors.New("too many table relationships")
			}
			tableRels[relID] = struct{}{}
		case 0x91:
			inData = true
		case 0x92:
			inData = false
		case 0:
			if !inData || len(b) < 4 {
				return errors.New("invalid row header")
			}
			next := int(little.Uint32(b))
			if next <= row || next >= 1<<20 {
				return errors.New("invalid row index")
			}
			row, col = next, -1
		case 0xb0, 0x1ee:
			r, err := readRange(b)
			if err != nil {
				return err
			}
			area := int64(r.bottom-r.top+1) * int64(r.right-r.left+1)
			if area > int64(work) {
				return errors.New("excessive range expansion")
			}
			work -= int(area)
			if id == 0xb0 {
				if err := reserve(r.bottom, r.right); err != nil {
					return err
				}
				sh.Merges = append(sh.Merges, address(r.top, r.left)+":"+address(r.bottom, r.right))
				return nil
			}
			rid, rest, err := wide(b[16:])
			if err != nil {
				return err
			}
			loc, _, err := wide(rest)
			if err != nil {
				return err
			}
			target := ""
			if rel, ok := rels.ByID(rid); ok && rel.Kind() == "hyperlink" {
				target = rel.Target
			}
			if loc != "" {
				target += "#" + loc
			}
			if target != "" {
				links[r] = target
			}
		default:
			if id > 18 && id != 0x3e {
				return nil
			}
			if !inData || row < 0 {
				return errors.New("cell outside row")
			}
			next := col + 1
			if id >= 12 && id <= 18 {
				id -= 11
			} else {
				if len(b) < 4 {
					return io.ErrUnexpectedEOF
				}
				next = int(little.Uint32(b))
				b = b[4:]
			}
			if next <= col || next >= 1<<14 || len(b) < 4 {
				return errors.New("invalid cell header")
			}
			col = next
			if err := reserve(row, col); err != nil {
				return err
			}
			cell := Cell{Row: row + 1, Col: col + 1, Style: int(little.Uint32(b) & 0xffffff)}
			if err := binaryValue(&cell, id, b[4:], shared, styles); err != nil {
				return err
			}
			for len(sh.Rows) <= row {
				sh.Rows = append(sh.Rows, Row{Index: len(sh.Rows) + 1})
			}
			cells := sh.Rows[row].Cells
			for len(cells) < col {
				cells = append(cells, Cell{Row: row + 1, Col: len(cells) + 1})
			}
			sh.Rows[row].Cells = append(cells, cell)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, rel := range rels {
		if _, ok := tableRels[rel.ID]; !ok || rel.External || rel.Kind() != "table" {
			continue
		}
		tp, err := readBinaryTablePart(ctx, p, rel.Target)
		if err != nil {
			return nil, err
		}
		sh.Tables = append(sh.Tables, *tp)
	}
	// Fill gaps (unwritten rows/cells) so owl's positional table projection
	// sees a full grid: Cell.Row/Column stay true to the source even when
	// this collapses sparse sheets.
	*remaining -= width * height
	for len(sh.Rows) < height {
		sh.Rows = append(sh.Rows, Row{Index: len(sh.Rows) + 1})
	}
	for i := range sh.Rows {
		if i%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		row := &sh.Rows[i]
		for len(row.Cells) < width {
			row.Cells = append(row.Cells, Cell{Row: i + 1, Col: len(row.Cells) + 1})
		}
	}
	for r, url := range links {
		for i := r.top; i <= r.bottom && i < height; i++ {
			for j := r.left; j <= r.right && j < width; j++ {
				sh.Rows[i].Cells[j].Hyperlink = url
			}
		}
	}
	return sh, nil
}

// BinaryComments reads the binary comments part: the author table
// (BrtCommentAuthor, wide strings) precedes the comments; each comment is
// BrtBeginComment (author index u32 + cell range), BrtCommentText (RichStr)
// and BrtEndComment, the layout POI's XSSFBCommentsTable follows. Formatting
// runs in comment text are not part of the value.
func BinaryComments(ctx context.Context, p *ooxml.Package, name string) []Comment {
	if name == "" {
		return nil
	}
	var out []Comment
	var authors []string
	ref := ""
	authorIdx := -1
	err := binaryPart(ctx, p, name, 0x274, 0x275, func(id int, b []byte) error {
		switch id {
		case 0x278: // BrtCommentAuthor
			a, _, err := wide(b)
			if err != nil {
				return err
			}
			authors = append(authors, a)
		case 0x27b: // BrtBeginComment: author index + cell range
			if len(b) < 4 {
				return io.ErrUnexpectedEOF
			}
			authorIdx = int(little.Uint32(b))
			r, err := readRange(b[4:])
			if err != nil {
				return err
			}
			ref = address(r.top, r.left)
		case 0x27d: // BrtCommentText
			text, _, err := rich(b)
			if err != nil {
				return err
			}
			if ref != "" && text != "" {
				if len(out) >= 65536 {
					return errors.New("too many comments")
				}
				c := Comment{Ref: ref, Text: text}
				if authorIdx >= 0 && authorIdx < len(authors) {
					c.Author = authors[authorIdx]
				}
				out = append(out, c)
			}
		case 0x27c: // BrtEndComment
			ref = ""
			authorIdx = -1
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return out
}
