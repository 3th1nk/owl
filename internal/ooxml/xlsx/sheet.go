package xlsx

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// maxCells 为单个工作表的单元格总数上限，防资源耗尽。
const maxCells = 4 << 20

// Cell 为单元格的解析结果。Text 为值的人类可读文本：
// 数值为整型或十进制、日期为 ISO、布尔为 true/false、错误原样。
type Cell struct {
	Col     int // 列号，1-based；r 属性缺失时按顺序推断
	Row     int // 行号，1-based
	Text    string
	Style   int    // s 属性的样式索引，无样式为 0
	Formula string // 公式原文，无公式为空

	typed      string // c 的 t 属性
	formulaBuf strings.Builder
}

// Sheet 为单个工作表的解析结果。按记录顺序存放，稀疏行不补齐。
type Sheet struct {
	Name   string
	Rows   []Row
	Merges []string // 合并区域，如 "A1:B2"
}

// Row 为一行单元格，按列序排列，稀疏列由投影层补齐。
type Row struct {
	Index int // 声明行号，1-based；缺失时按顺序递增
	Cells []Cell
}

// ReadSheet 读取工作表：流式解析 worksheet，行与单元格按声明序号。
func ReadSheet(p *ooxml.Package, entry *SheetEntry, shared []string, styles *Styles) (*Sheet, error) {
	data, err := p.Part(entry.Path)
	if err != nil {
		return nil, fmt.Errorf("xlsx: %w", err)
	}

	sh := &Sheet{Name: entry.Name}
	var row Row
	var cell Cell
	var text strings.Builder // 当前 v 或 is 的文本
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
		cell.Text = resolveCellText(cell, text.String(), shared, styles)
		cell.Formula = strings.TrimSpace(cell.formulaBuf.String())
		row.Cells = append(row.Cells, cell)
		cellCount++
		cell = Cell{typed: ""}
		text.Reset()
		depthV, depthF, depthIS = 0, 0, 0
	}
	finishRow := func() {
		if len(row.Cells) > 0 {
			if row.Index == 0 {
				if n := len(sh.Rows); n > 0 {
					row.Index = sh.Rows[n-1].Index + 1
				} else {
					row.Index = 1
				}
			}
			sh.Rows = append(sh.Rows, row)
		}
		row = Row{}
	}

	err = ooxml.DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				if n, err := strconv.Atoi(attrVal(t, "r")); err == nil && n > 0 {
					row.Index = n
				}
			case "c":
				if cellCount >= maxCells {
					return fmt.Errorf("xlsx: 工作表 %s 超过单元格上限 %d", entry.Name, maxCells)
				}
				if ref := attrVal(t, "r"); ref != "" {
					if col, rowNum, ok := parseRef(ref); ok {
						cell.Col, cell.Row = col, rowNum
						if row.Index == 0 {
							row.Index = rowNum
						}
					}
				}
				if s, err := strconv.Atoi(attrVal(t, "s")); err == nil {
					cell.Style = s
				}
				cell.typed = attrVal(t, "t")
			case "v":
				depthV++
			case "f":
				depthF++
			case "is":
				depthIS++
			case "mergeCell":
				if ref := attrVal(t, "ref"); ref != "" {
					sh.Merges = append(sh.Merges, ref)
				}
			}

		case xml.CharData:
			switch {
			case depthF > 0:
				cell.formulaBuf.Write(t)
			case depthV > 0 || depthIS > 0:
				text.Write(t)
			}

		case xml.EndElement:
			switch t.Name.Local {
			case "c":
				// 自闭合 <c/> 由解码器合成 EndElement，此处统一收口。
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
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("xlsx: worksheet 解析失败: %w", err)
	}
	return sh, nil
}

// parseRef 解析单元格引用 "B3" → (列 2, 行 3)。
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
