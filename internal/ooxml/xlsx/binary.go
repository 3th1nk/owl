package xlsx

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"unicode/utf16"

	"github.com/3th1nk/owl/internal/ooxml"
)

const (
	brtBeginList     = 0x157
	brtEndList       = 0x158
	brtBeginListCols = 0x159
	brtEndListCols   = 0x15a
	brtBeginListCol  = 0x15b
	brtEndListCol    = 0x15c
	brtListPart      = 0x295
)

// BIFF12 (MS-XLSB): record types use at most two 7-bit groups, lengths
// at most four. Never allocate based on a stream's declared item counts.
func records(ctx context.Context, data []byte, first, last int, visit func(int, []byte) error) error {
	seen := false
	for n := 0; len(data) > 0; n++ {
		if n%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		id, k := binary.Uvarint(data)
		if k <= 0 || k > 2 {
			return errors.New("invalid record type")
		}
		data = data[k:]
		size, k := binary.Uvarint(data)
		if k <= 0 || k > 4 || size > uint64(len(data)-k) {
			return io.ErrUnexpectedEOF
		}
		data = data[k:]
		if n == 0 && int(id) != first {
			return fmt.Errorf("expected opening record %#x, got %#x", first, id)
		}
		if seen {
			return errors.New("data after closing record")
		}
		if int(id) == last {
			seen = true
		}
		if err := visit(int(id), data[:size]); err != nil {
			return fmt.Errorf("record %#x: %w", id, err)
		}
		data = data[size:]
	}
	if !seen {
		return fmt.Errorf("missing closing record %#x", last)
	}
	return nil
}

func binaryPart(ctx context.Context, p *ooxml.Package, name string, first, last int, visit func(int, []byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := p.Part(name)
	if err == nil {
		err = records(ctx, data, first, last, visit)
	}
	if err != nil {
		return fmt.Errorf("xlsb: %s: %w", name, err)
	}
	return nil
}

// binaryPartStream is binaryPart over a streaming part reader (bounded by
// ooxml.Package.OpenPart): records are parsed one at a time, with each record
// payload copied into a reusable buffer.
func binaryPartStream(ctx context.Context, p *ooxml.Package, name string, first, last int, visit func(int, []byte) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	rc, err := p.OpenPart(name)
	if err != nil {
		return fmt.Errorf("xlsb: %s: %w", name, err)
	}
	defer rc.Close()
	if err := recordsStream(ctx, rc, first, last, visit); err != nil {
		return fmt.Errorf("xlsb: %s: %w", name, err)
	}
	return nil
}

// recordsStream is records over a streaming reader. It mirrors records'
// framing checks: first/closing record identities, no data after the closing
// record, and a reusable payload buffer (visit must not retain the slice).
func recordsStream(ctx context.Context, r io.Reader, first, last int, visit func(int, []byte) error) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var buf []byte
	seen := false
	for n := 0; ; n++ {
		if n%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		id, err := binary.ReadUvarint(br)
		if err == io.EOF {
			if !seen {
				return fmt.Errorf("missing closing record %#x", last)
			}
			return nil
		}
		if err != nil {
			return err
		}
		if id > 0x3fff {
			return errors.New("invalid record type")
		}
		size, err := binary.ReadUvarint(br)
		if err != nil {
			return io.ErrUnexpectedEOF
		}
		if size >= 1<<28 {
			return io.ErrUnexpectedEOF
		}
		if n == 0 && int(id) != first {
			return fmt.Errorf("expected opening record %#x, got %#x", first, id)
		}
		if seen {
			return errors.New("data after closing record")
		}
		if int(id) == last {
			seen = true
		}
		if cap(buf) < int(size) {
			buf = make([]byte, size)
		} else {
			buf = buf[:size]
		}
		if _, err := io.ReadFull(br, buf); err != nil {
			return io.ErrUnexpectedEOF
		}
		if err := visit(int(id), buf); err != nil {
			return fmt.Errorf("record %#x: %w", id, err)
		}
	}
}

// little aliases the binary package: BIFF12 stores every fixed-width field
// little-endian.
var little = binary.LittleEndian

// wide reads XLWideString or XLNullableWideString (4-byte character count,
// UTF-16LE text; 0xffffffff means null), counting UTF-16 units.
func wide(b []byte) (string, []byte, error) {
	if len(b) < 4 {
		return "", nil, io.ErrUnexpectedEOF
	}
	n := little.Uint32(b)
	b = b[4:]
	if n == 0xffffffff {
		return "", b, nil
	}
	if n > 32767 || int(n) > len(b)/2 {
		return "", nil, errors.New("invalid wide string length")
	}
	u := make([]uint16, n)
	for i := range u {
		u[i] = little.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u)), b[2*n:], nil
}

// biffRun is one StrRun of an XLSB RichStr ([MS-XLSB] 2.5.140): ich is the
// UTF-16 code unit offset of the run's first character, ifnt the font index.
type biffRun struct{ ich, ifnt int }

// rich reads an XLSB RichStr ([MS-XLSB] 2.5.121): a flags byte (bit 0 fRichStr,
// bit 1 fExtStr) precedes the text; formatting runs (dwSizeStrRun + StrRun
// entries) and phonetic data trail the string and are not part of the cell
// value. A truncated run array is clamped rather than failing the record.
func rich(b []byte) (string, []biffRun, error) {
	if len(b) == 0 {
		return "", nil, io.ErrUnexpectedEOF
	}
	flags := b[0]
	s, rest, err := wide(b[1:])
	if err != nil {
		return "", nil, err
	}
	var runs []biffRun
	if flags&0x01 != 0 && len(rest) >= 4 {
		n := int(little.Uint32(rest))
		rest = rest[4:]
		if n < 0 || n > len(rest)/4 {
			n = len(rest) / 4
		}
		runs = make([]biffRun, 0, n)
		for i := 0; i < n; i++ {
			runs = append(runs, biffRun{ich: int(little.Uint16(rest[i*4:])), ifnt: int(little.Uint16(rest[i*4+2:]))})
		}
	}
	return s, runs, nil
}

// resolveBiffRuns converts StrRun entries into Runs against the cell text and
// the style font table.
func resolveBiffRuns(text string, runs []biffRun, styles *Styles) []Run {
	if len(runs) == 0 {
		return nil
	}
	out := make([]Run, 0, len(runs))
	for _, r := range runs {
		out = append(out, Run{Start: utf16OffsetToRune(text, r.ich), Font: styles.FontByID(r.ifnt)})
	}
	return out
}

// ReadBinary resolves the workbook through OPC, retaining sheet order and
// using the same style and shared-string representation as the XML reader.
func ReadBinary(ctx context.Context, p *ooxml.Package) (*Workbook, []SharedString, *Styles, error) {
	main, ok := p.ByKind(p.RootRels(), "officeDocument")
	if !ok {
		main = "xl/workbook.bin"
	}
	rels := p.RelsOf(main)
	wb := &Workbook{}
	bundleOffset := 8
	byID := make(map[string]ooxml.Rel, len(rels))
	for _, rel := range rels {
		byID[rel.ID] = rel
	}
	err := binaryPart(ctx, p, main, 0x83, 0x84, func(id int, b []byte) error {
		switch id {
		case 0x80: // Excel 2007 Beta 2 uses a shorter BrtFileVersion and an extra field in BrtBundleSh.
			if len(b) == 20 && b[0] == 4 && b[1] == 4 {
				bundleOffset = 12
			}
		case 0x99: // BrtWbProp
			if len(b) < 4 {
				return io.ErrUnexpectedEOF
			}
			wb.Date1904 = b[0]&1 != 0
		case 0x9c: // BrtBundleSh
			if len(b) < bundleOffset {
				return io.ErrUnexpectedEOF
			}
			rid, rest, err := wide(b[bundleOffset:])
			if err != nil {
				return err
			}
			name, _, err := wide(rest)
			if err != nil {
				return err
			}
			rel, ok := byID[rid]
			if !ok || rel.External || rel.Kind() != "worksheet" {
				return nil
			}
			entry := &SheetEntry{Name: name, Path: rel.Target}
			switch little.Uint32(b) {
			case 1:
				entry.State = "hidden"
			case 2:
				entry.State = "veryHidden"
			}
			if len(wb.Sheets) >= 20000 {
				return errors.New("too many sheets")
			}
			wb.Sheets = append(wb.Sheets, entry)
		}
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	if len(wb.Sheets) == 0 {
		return nil, nil, nil, errors.New("xlsb: no worksheet relationships")
	}
	var sharedTexts []string
	var sharedRuns [][]biffRun
	// Default part names cover writers that omit the workbook relationships
	// for sharedStrings/styles (observed in the wild).
	part := func(kind string) string {
		if target, ok := p.ByKind(rels, kind); ok {
			return target
		}
		return "xl/" + kind + ".bin"
	}
	if name := part("sharedStrings"); p.Has(name) {
		err = binaryPart(ctx, p, name, 0x9f, 0xa0, func(id int, b []byte) error {
			if id != 0x13 {
				return nil
			}
			if len(sharedTexts) >= maxCells {
				return errors.New("too many shared strings")
			}
			text, runs, err := rich(b)
			if err == nil {
				sharedTexts = append(sharedTexts, text)
				sharedRuns = append(sharedRuns, runs)
			}
			return err
		})
		if err != nil {
			return nil, nil, nil, err
		}
	}
	styles := &Styles{Date1904: wb.Date1904, numFmts: map[uint64]string{}}
	if name := part("styles"); p.Has(name) {
		inCells := false
		err = binaryPart(ctx, p, name, 0x116, 0x117, func(id int, b []byte) error {
			switch id {
			case 0x269:
				inCells = true
			case 0x26a:
				inCells = false
			case 0x2f: // BrtXF: only cell XFs are indexed by cells.
				if !inCells {
					return nil
				}
				// XF layout ([MS-XLSB] 2.5.74): ixfeParent(2) iFmt(2) iFont(2)
				// iFill(2) ixBorder(2) trot(1) indent(1), then the alignment
				// byte whose low 3 bits hold alc (horizontal alignment).
				if len(b) < 6 {
					return io.ErrUnexpectedEOF
				}
				if len(styles.xfFmtIDs) >= 65536 {
					return errors.New("too many cell formats")
				}
				styles.xfFmtIDs = append(styles.xfFmtIDs, uint64(little.Uint16(b[2:])))
				styles.xfFontIDs = append(styles.xfFontIDs, int(little.Uint16(b[4:])))
				alc := ""
				if len(b) >= 13 {
					alc = xlsHorizAlign(int(b[12] & 0x07))
				}
				styles.xfAligns = append(styles.xfAligns, alc)
			case 0x2c: // BrtFmt
				if len(b) < 2 {
					return io.ErrUnexpectedEOF
				}
				code, _, err := wide(b[2:])
				if err != nil {
					return err
				}
				styles.numFmts[uint64(little.Uint16(b))] = code
			case 0x2b: // BrtFont
				if len(b) < 21 {
					return io.ErrUnexpectedEOF
				}
				if len(styles.fonts) >= 65536 {
					return errors.New("too many fonts")
				}
				name, _, err := wide(b[21:])
				if err != nil {
					return err
				}
				styles.fonts = append(styles.fonts, FontStyle{
					Name: name, Size: float64(little.Uint16(b)) / 20,
					Bold: little.Uint16(b[4:]) >= 700 || b[2]&1 != 0, Italic: b[2]&2 != 0,
				})
			}
			return nil
		})
		if err != nil {
			return nil, nil, nil, err
		}
	}
	styles.indexFormats()
	shared := make([]SharedString, len(sharedTexts))
	for i, text := range sharedTexts {
		shared[i] = SharedString{Text: text, Runs: resolveBiffRuns(text, sharedRuns[i], styles)}
	}
	return wb, shared, styles, nil
}
