package xlsx

// 独立表格部件（ListObject / xl/tables/tableN.xml，ECMA-376 §18.5.1）解析。

import (
	"encoding/xml"
	"strconv"

	"github.com/3th1nk/owl/internal/ooxml"
)

// TablePart 为工作表中通过 tableParts 引用的结构化表格元数据。
type TablePart struct {
	Name        string
	DisplayName string
	Ref         string   // 如 "A1:C5"
	HeaderRows  int      // headerRowCount，规范缺省为 1
	TotalsRows  int      // totalsRowCount，规范缺省为 0
	Columns     []string // 列名序列
}

// readTablePart 解析单个 tableN.xml 部件；部件缺失或无有效 ref 返回 nil。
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
				HeaderRows:  1, // ECMA-376 §18.5.1.2 缺省为 1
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
