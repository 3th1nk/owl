// Package xlsx 提供 XLSX 工作簿的最小读取器：workbook、sharedStrings、
// worksheet 与值的解析。移植语义参照 craft-libs/craft-xlsx
// （MIT OR Apache-2.0），见 NOTICE；不含样式字体、批注、超链接与
// 独立表格部件（见仓库 AGENTS.md 的欠账记录）。
package xlsx

import (
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// SheetEntry 为工作簿中的一个表条目。
type SheetEntry struct {
	Name  string // 表名
	State string // 空或 "visible" 为可见，"hidden"/"veryHidden" 为隐藏
	Path  string // 部件路径
}

// Workbook 为工作簿级信息。
type Workbook struct {
	Sheets   []*SheetEntry
	Date1904 bool // 日期使用 1904 纪元
}

// Read 打开工作簿：解析 workbook.xml 并经关系解析各表部件路径。
// 主部件按包根关系的 officeDocument kind 定位，缺失时回退默认路径。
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

// SharedStrings 读取 sharedStrings 部件，每个条目拼接纯文本。
// 富文本 run 的字体样式忽略。部件缺失返回 nil。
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
			case "rPh": // 注音文本不计入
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
