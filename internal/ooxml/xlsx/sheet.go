package xlsx

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// maxCells 为单个工作表的单元格总数上限，防资源耗尽。
const maxCells = 4 << 20

// Cell 为单元格的解析结果。Text 为值的人类可读文本：数值按样式的数字
// 格式渲染（General 为原始数值）、日期时间为 ISO、布尔为 true/false、
// 错误原样。
type Cell struct {
	Col     int // 列号，1-based；r 属性缺失时按顺序推断
	Row     int // 行号，1-based
	Text    string
	Raw     string // 数值的原始值文本；仅当显示文本经格式缩放或舍入而偏离原值时非空
	Style   int    // s 属性的样式索引，无样式为 0
	Formula string // 公式原文，无公式为空

	Hyperlink string // 超链接 URL（来自 /hyperlinks），无链接为空

	// 不要在本结构体内嵌 strings.Builder：Cell 会被整体拷入行切片，而
	// Builder 首次写入后不得拷贝——其自指针 addr 指向原变量，逃逸分析
	// 看不见它，原变量留在栈上、副本带着指向栈的指针进堆，GC 即报
	// "found bad pointer in Go heap"（POI 的三个带公式的表格在 go1.27
	// 下稳定崩溃）。公式缓冲用 ReadSheet 的局部变量，vet 拦不住这类问题。
	typed string // c 的 t 属性
}

// IsValue 判断单元格是否为数值、日期或布尔值（文本、公式文本结果与
// 错误值返回 false）。
func (c Cell) IsValue() bool {
	switch c.typed {
	case "", "n", "b", "d":
		return true
	}
	return false
}

// Sheet 为单个工作表的解析结果。按记录顺序存放，稀疏行不补齐。
type Sheet struct {
	Name   string
	Rows   []Row
	Merges []string    // 合并区域，如 "A1:B2"
	Tables []TablePart // 独立表格部件（tableParts）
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
	var text strings.Builder       // 当前 v 或 is 的文本
	var formulaBuf strings.Builder // 当前 f 的文本（见 Cell 的说明：不能内嵌）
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
		cell.Text = resolveCellText(&cell, text.String(), shared, styles)
		cell.Formula = strings.TrimSpace(formulaBuf.String())
		row.Cells = append(row.Cells, cell)
		cellCount++
		cell = Cell{}
		text.Reset()
		formulaBuf.Reset()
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

	hyper := hyperlinks(data, p, entry.Path)
	var tablePartIDs []string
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
					return fmt.Errorf("xlsx: sheet %s exceeds cell cap %d", entry.Name, maxCells)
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
			case "tablePart":
				if rid := attrVal(t, "id"); rid != "" {
					tablePartIDs = append(tablePartIDs, rid)
				}
			}

		case xml.CharData:
			switch {
			case depthF > 0:
				formulaBuf.Write(t)
			case depthV > 0 || depthIS > 0:
				text.Write(t)
			}

		case xml.EndElement:
			switch t.Name.Local {
			case "c":
				// 自闭合 <c/> 由解码器合成 EndElement，此处统一收口。
				if cell.Col > 0 {
					if link, ok := hyper[refKey(cell.Col, cell.Row)]; ok {
						cell.Hyperlink = link
					}
				}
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
		return nil, fmt.Errorf("xlsx: parse worksheet: %w", err)
	}
	if len(tablePartIDs) > 0 {
		rels := p.RelsOf(entry.Path)
		for _, rid := range tablePartIDs {
			if rel, ok := rels.ByID(rid); ok && !rel.External {
				if tp := readTablePart(p, rel.Target); tp != nil {
					sh.Tables = append(sh.Tables, *tp)
				}
			}
		}
	}
	return sh, nil
}

// refKey 构造单元格引用键（列、行）。
func refKey(col, row int) string {
	return strconv.Itoa(row) + ":" + strconv.Itoa(col)
}

// hyperlinks 解析 worksheet 的 /hyperlinks（ref → URL），r:id 经
// sheet 自己的 rels 解析为外部目标。
func hyperlinks(data []byte, p *ooxml.Package, sheetPath string) map[string]string {
	if !bytes.Contains(data, []byte("<hyperlink")) {
		return nil
	}
	rels := p.RelsOf(sheetPath)
	out := map[string]string{}
	_ = ooxml.DecodeXMLTokenize(data, func(_ *xml.Decoder, tok xml.Token) error {
		se, ok := tok.(xml.StartElement)
		if !ok || se.Name.Local != "hyperlink" {
			return nil
		}
		ref := ""
		target := ""
		for _, a := range se.Attr {
			switch a.Name.Local {
			case "ref":
				ref = a.Value
			case "id":
				if rel, ok := rels.ByID(a.Value); ok && rel.External {
					target = rel.Target
				}
			}
		}
		if ref == "" || target == "" {
			return nil
		}
		if col, row, ok := parseRef(ref); ok {
			out[refKey(col, row)] = target
		}
		return nil
	})
	return out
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
