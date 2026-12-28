// Package xlsx provides an XLSX workbook reader: workbook, sharedStrings,
// worksheet, cell values and formats, comments, hyperlinks and standalone table
// parts. Porting semantics reference craft-libs/craft-xlsx (MIT OR Apache-2.0);
// see NOTICE.
package xlsx

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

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

// SharedString is one sharedStrings entry: the concatenated plain text and its
// rich-text formatting runs (nil for a plain string).
type SharedString struct {
	Text string
	Runs []Run
}

// richRuns tracks the <r>/<rPr> formatting runs of one string element (si or
// is) while a tokenizer walks it; the caller feeds it element boundaries and
// character data.
type richRuns struct {
	runes   int // rune count of the text seen so far
	runs    []Run
	inRun   bool
	inRPr   bool
	start   int
	font    FontStyle
	hasFont bool
}

func (rr *richRuns) reset() { *rr = richRuns{} }

func (rr *richRuns) startRun() {
	rr.inRun = true
	rr.start = rr.runes
	rr.font = FontStyle{}
	rr.hasFont = false
}

func (rr *richRuns) startProps() { rr.inRPr = rr.inRun }

func (rr *richRuns) endProps() { rr.inRPr = false }

// prop records one rPr child (rFont/sz/b/i); other properties are ignored.
func (rr *richRuns) prop(name string, t xml.StartElement) {
	if !rr.inRPr {
		return
	}
	switch name {
	case "rFont":
		rr.font.Name = attrVal(t, "val")
		rr.hasFont = true
	case "sz":
		if v, err := strconv.ParseFloat(attrVal(t, "val"), 64); err == nil {
			rr.font.Size = v
			rr.hasFont = true
		}
	case "b":
		rr.font.Bold = parseXMLBoolDefaultTrue(attrVal(t, "val"))
		rr.hasFont = true
	case "i":
		rr.font.Italic = parseXMLBoolDefaultTrue(attrVal(t, "val"))
		rr.hasFont = true
	}
}

func (rr *richRuns) endRun() {
	if !rr.inRun {
		return
	}
	rr.inRun = false
	r := Run{Start: rr.start}
	if rr.hasFont {
		f := rr.font
		r.Font = &f
	}
	rr.runs = append(rr.runs, r)
}

func (rr *richRuns) text(t xml.CharData) { rr.runes += utf8.RuneCount(t) }

// SharedStrings reads the sharedStrings part, concatenating each entry's plain
// text (phonetic runs excluded) and keeping each rich-text run's start offset
// and font (rPr rFont/sz/b/i); returns nil when the part is missing.
func SharedStrings(p *ooxml.Package) []SharedString {
	data, err := p.Part("xl/sharedStrings.xml")
	if err != nil {
		return nil
	}
	var out []SharedString
	var cur strings.Builder
	var rr richRuns
	inItem, inPhonetic := false, false
	err = ooxml.DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				inItem = true
				cur.Reset()
				rr.reset()
			case "rPh": // phonetic text excluded
				inPhonetic = true
			case "r":
				if inItem && !inPhonetic {
					rr.startRun()
				}
			case "rPr":
				rr.startProps()
			case "rFont", "sz", "b", "i":
				rr.prop(t.Name.Local, t)
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "si":
				if inItem {
					inItem = false
					out = append(out, SharedString{Text: cur.String(), Runs: rr.runs})
				}
			case "rPh":
				inPhonetic = false
			case "rPr":
				rr.endProps()
			case "r":
				rr.endRun()
			}
		case xml.CharData:
			if inItem && !inPhonetic {
				cur.Write(t)
				rr.text(t)
			}
		}
		return nil
	})
	if err != nil {
		return nil
	}
	return out
}
