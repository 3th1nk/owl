package xlsx

// Standalone table part parsing (ListObject / xl/tables/tableN.xml or tableN.bin).

import (
	"context"
	"encoding/xml"
	"errors"
	"io"
	"strconv"

	"github.com/3th1nk/owl/internal/ooxml"
)

// TablePart is structured-table metadata referenced via tableParts in a worksheet.
type TablePart struct {
	Name        string
	DisplayName string
	Ref         string   // e.g. "A1:C5"
	HeaderRows  int      // headerRowCount; spec default is 1
	TotalsRows  int      // totalsRowCount; spec default is 0
	Columns     []string // column names
}

// readTablePart parses a single tableN.xml part; returns nil if the part is
// missing or has no valid ref.
func readTablePart(p *ooxml.Package, target string) *TablePart {
	data, err := p.Part(target)
	if err != nil {
		return nil
	}
	var tp *TablePart
	_ = ooxml.DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		se, ok := tok.(xml.StartElement)
		if !ok {
			return nil
		}
		switch se.Name.Local {
		case "table":
			tp = &TablePart{
				Name:        attrVal(se, "name"),
				DisplayName: attrVal(se, "displayName"),
				Ref:         attrVal(se, "ref"),
				HeaderRows:  1, // ECMA-376 §18.5.1.2 default is 1
			}
			if v := attrVal(se, "headerRowCount"); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n >= 0 {
					tp.HeaderRows = n
				}
			}
			if v := attrVal(se, "totalsRowCount"); v != "" {
				if n, err := strconv.Atoi(v); err == nil && n >= 0 {
					tp.TotalsRows = n
				}
			}
		case "tableColumn":
			if tp != nil {
				tp.Columns = append(tp.Columns, attrVal(se, "name"))
			}
		}
		return nil
	})
	if tp == nil || tp.Ref == "" {
		return nil
	}
	return tp
}

// readBinaryTablePart reads a BIFF12 table part (MS-XLSB BrtBeginList records).
func readBinaryTablePart(ctx context.Context, p *ooxml.Package, name string) (*TablePart, error) {
	data, err := p.Part(name)
	if err != nil {
		return nil, err
	}
	var tp *TablePart
	wantColumns := -1
	tableWidth := 0
	err = records(ctx, data, brtBeginList, brtEndList, func(id int, b []byte) error {
		switch id {
		case brtBeginList:
			if tp != nil {
				return errors.New("xlsb: duplicate table record")
			}
			if len(b) < 64 {
				return io.ErrUnexpectedEOF
			}
			r, err := readRange(b[:16])
			if err != nil {
				return err
			}
			tp = &TablePart{
				Ref:        address(r.top, r.left) + ":" + address(r.bottom, r.right),
				HeaderRows: int(little.Uint32(b[24:])),
				TotalsRows: int(little.Uint32(b[28:])),
			}
			tableWidth = r.right - r.left + 1
			var rest []byte
			tp.Name, rest, err = wide(b[64:])
			if err != nil {
				return err
			}
			tp.DisplayName, rest, err = wide(rest)
			if err != nil {
				return err
			}
			// Header/totals row counts must be 0 or 1 (MS-XLSB BrtBeginList).
			if little.Uint32(b[24:]) > 1 || little.Uint32(b[28:]) > 1 {
				return errors.New("xlsb: invalid table row flags")
			}
			// Skip the four optional strings after the display name (comment,
			// style, ...); none carry value semantics.
			for range 4 {
				_, rest, err = wide(rest)
				if err != nil {
					return err
				}
			}
			if tp.Name == "" {
				tp.Name = tp.DisplayName
			}
		case brtBeginListCols:
			if tp == nil || len(b) < 4 {
				return io.ErrUnexpectedEOF
			}
			if wantColumns >= 0 {
				return errors.New("xlsb: duplicate table column list")
			}
			count := little.Uint32(b)
			if count > 1<<14 {
				return errors.New("xlsb: too many table columns")
			}
			wantColumns = int(count)
		case brtBeginListCol:
			if tp == nil || wantColumns < 0 || len(b) < 24 {
				return io.ErrUnexpectedEOF
			}
			if len(tp.Columns) >= wantColumns || len(tp.Columns) >= 1<<14 {
				return errors.New("xlsb: too many table column records")
			}
			name, rest, err := wide(b[24:])
			if err != nil {
				return err
			}
			caption, _, err := wide(rest)
			if err != nil {
				return err
			}
			if caption == "" {
				caption = name
			}
			tp.Columns = append(tp.Columns, caption)
		case brtEndListCols:
			if tp == nil || wantColumns < 0 || len(tp.Columns) != wantColumns {
				return errors.New("xlsb: table column count mismatch")
			}
		case brtEndList:
			if tp == nil || wantColumns < 0 || len(tp.Columns) != wantColumns {
				return errors.New("xlsb: table column count mismatch")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if tp == nil || tp.Ref == "" {
		return nil, errors.New("xlsb: table part has no table record")
	}
	if len(tp.Columns) != tableWidth {
		return nil, errors.New("xlsb: table columns do not match its range")
	}
	return tp, nil
}
