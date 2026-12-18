package xlsx

// Standalone table part parsing (ListObject / xl/tables/tableN.xml, ECMA-376 §18.5.1).

import (
	"encoding/xml"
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
