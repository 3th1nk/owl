// Package xlsx provides an XLSX workbook reader: workbook, sharedStrings,
// worksheet, cell values and formats, comments, hyperlinks and standalone table
// parts. Porting semantics reference craft-libs/craft-xlsx (MIT OR Apache-2.0);
// see NOTICE.
package xlsx

import (
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// SheetEntry is a sheet entry in the workbook.
type SheetEntry struct {
	Name  string // sheet name
	State string // "" or "visible" is visible; "hidden"/"veryHidden" is hidden
	Path  string // part path
}

// Workbook holds workbook-level info.
type Workbook struct {
	Sheets   []*SheetEntry
	Date1904 bool // dates use the 1904 epoch
}

// Read opens a workbook: parses workbook.xml and resolves each sheet's part
// path via relationships. The main part is located by the package root
// relationship's officeDocument kind, falling back to the default path when
// missing.
func Read(p *ooxml.Package) (*Workbook, error) {
	main := "xl/workbook.xml"
	if target, ok := p.ByKind(p.RootRels(), "officeDocument"); ok {
		main = target
	}
	data, err := p.Part(main)
	if err != nil {
		return nil, fmt.Errorf("xlsx: %w", err)
	}

	wb := &Workbook{}
	var sheetName, sheetRID, sheetState string
	inSheet := false
	err = ooxml.DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "workbookPr":
				wb.Date1904 = attrVal(t, "date1904") == "1" || attrVal(t, "date1904") == "true"
			case "sheet":
				sheetName = attrVal(t, "name")
				sheetRID = attrValNS(t, "id")
				sheetState = attrVal(t, "state")
				inSheet = true
			}
		case xml.EndElement:
			if t.Name.Local == "sheet" && inSheet {
				inSheet = false
				entry := &SheetEntry{Name: sheetName, State: sheetState}
				rels := p.RelsOf(main)
				if rel, ok := rels.ByID(sheetRID); ok && !rel.External {
					entry.Path = rel.Target
				}
				wb.Sheets = append(wb.Sheets, entry)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("xlsx: parse workbook: %w", err)
	}
	return wb, nil
}

// SharedStrings reads the sharedStrings part, concatenating each entry's plain
// text. Rich-text run font styles are ignored; returns nil when the part is
// missing.
func SharedStrings(p *ooxml.Package) []string {
	data, err := p.Part("xl/sharedStrings.xml")
	if err != nil {
		return nil
	}
	var out []string
	var cur strings.Builder
	inItem, inPhonetic := false, false
	err = ooxml.DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inItem = true
				cur.Reset()
			case "rPh": // phonetic text excluded
				inPhonetic = true
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				if inItem {
					inItem = false
					out = append(out, cur.String())
				}
			case "rPh":
				inPhonetic = false
			}
		case xml.CharData:
			if inItem && !inPhonetic {
				cur.Write(t)
			}
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return out
}
