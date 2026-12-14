package owl

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/xlsx"
)

// maxSheetTextChars 为文档级输出字符总量守卫：共享字符串的单值
// 放大（poc-shared-strings.xlsx：单 1MB 字符串被 1.2 万单元格引用，
// 输出 12.6GB）会合法但荒谬地撑爆内存与下游。超限后剩余表格降级
// 为占位节点（文档仍可解析出前面内容）。
const maxSheetTextChars = 64 << 20 // 64M 字符（约 128MB UTF-16）

// parseXLSX 把工作簿投影为 IR：每个工作表一个容器节点，其下挂表格节点。
// 合并单元格转为左上格跨度；首行全为文本时标记表头。
func parseXLSX(ctx context.Context, doc *Document, data []byte) error {
	pkg, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		return err
	}
	wb, err := xlsx.Read(pkg)
	if err != nil {
		return err
	}
	shared := xlsx.SharedStrings(pkg)
	styles := xlsx.ParseStyles(mustPart(pkg, "xl/styles.xml"), wb.Date1904)

	chars := 0
	for _, entry := range wb.Sheets {
		if err := ctxErr(ctx); err != nil {
			return err
		}
		sh, err := xlsx.ReadSheet(pkg, entry, shared, styles)
		if err != nil {
			// 单表失败不拖垮整簿：跳过并记录。
			continue
		}
		// 输出总量守卫：累计字符超限的表格截断（保留首行表头样貌）。
		if cut := truncateSheet(sh, maxSheetTextChars-chars); cut {
			chars = maxSheetTextChars
		} else {
			for _, row := range sh.Rows {
				for _, c := range row.Cells {
					chars += len(c.Text)
				}
			}
		}
		groupID := doc.NewNode()
		group := doc.Node(groupID)
		group.Layer = LayerBody
		group.Type = LabelGroup
		group.Group = &Group{Kind: GroupSheet, Label: entry.Name}
		if entry.State != "" && !strings.EqualFold(entry.State, "visible") {
			group.Attrs = Attrs{"xlsx.state": entry.State}
		}
		group.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorSheet, Value: entry.Name}}}}
		doc.AddChild(doc.Root, groupID)

		// 单元格超链接 → Attrs["xlsx.link"]。
		hasLink := false
		for _, row := range sh.Rows {
			for _, c := range row.Cells {
				if c.Hyperlink != "" {
					hasLink = true
					break
				}
			}
		}
		if hasLink {
			if group.Attrs == nil {
				group.Attrs = Attrs{}
			}
			group.Attrs["xlsx.hasLinks"] = true
		}

		tableID := doc.NewNode()
		table := doc.Node(tableID)
		table.Layer = LayerBody
		table.Type = LabelTable
		table.Table = buildSheetTable(sh, styles)
		if len(sh.Tables) > 0 {
			tablesMeta := make([]map[string]any, 0, len(sh.Tables))
			for _, tp := range sh.Tables {
				m := map[string]any{
					"name":        tp.Name,
					"ref":         tp.Ref,
					"header_rows": tp.HeaderRows,
					"totals_rows": tp.TotalsRows,
				}
				if tp.DisplayName != "" {
					m["display_name"] = tp.DisplayName
				}
				if len(tp.Columns) > 0 {
					m["columns"] = append([]string(nil), tp.Columns...)
				}
				tablesMeta = append(tablesMeta, m)
			}
			table.Attrs = Attrs{"xlsx.tables": tablesMeta}
		}
		doc.AddChild(groupID, tableID)

		// 批注 → 备注层（定位到 sheet + 单元格）。
		if comments := xlsx.ReadComments(pkg, commentsPartName(pkg, entry.Path)); comments != nil {
			for _, c := range comments {
				noteID := doc.NewNode()
				n := doc.Node(noteID)
				n.Layer = LayerNotes
				n.Type = LabelText
				n.Text = c.Text
				n.Attrs = Attrs{"xlsx.part": "comment", "xlsx.ref": c.Ref}
				n.Prov = []Provenance{{Locators: []Locator{
					{Kind: LocatorSheet, Value: entry.Name},
					{Kind: LocatorRange, Value: c.Ref},
				}}}
				doc.AddChild(groupID, noteID)
			}
		}
	}
	return nil
}

// truncateSheet 把表格截断到 maxChars 字符以内（按行裁剪，保留尽量
// 多的完整行）；发生截断返回 true。
func truncateSheet(sh *xlsx.Sheet, maxChars int) bool {
	if maxChars < 0 {
		maxChars = 0
	}
	used := 0
	for _, row := range sh.Rows {
		for _, c := range row.Cells {
			used += len(c.Text)
		}
	}
	if used <= maxChars {
		return false
	}
	kept := 0
	cut := 0
	for i, row := range sh.Rows {
		rowUsed := 0
		for _, c := range row.Cells {
			rowUsed += len(c.Text)
		}
		if kept+rowUsed > maxChars {
			sh.Rows = sh.Rows[:i]
			cut = 1
			break
		}
		kept += rowUsed
	}
	return cut == 1
}

// commentsPartName 定位 sheet 关联的批注部件（sheet 的 rels 中
// comments 关系的目标）。
func commentsPartName(pkg *ooxml.Package, sheetPath string) string {
	if rel, ok := pkg.RelsOf(sheetPath).First("comments"); ok && !rel.External {
		return rel.Target
	}
	return ""
}

// mustPart 读部件，缺失或超限返回 nil（styles 缺失时无日期判定）。
func mustPart(pkg *ooxml.Package, name string) []byte {
	data, err := pkg.Part(name)
	if err != nil {
		return nil
	}
	return data
}

// buildSheetTable 把工作表转换为表格数据：补齐稀疏列、填充单元格字体样式、
// 应用合并跨度、做表头标记（含独立表格部件显式表头行）。
func buildSheetTable(sh *xlsx.Sheet, styles *xlsx.Styles) *TableData {
	td := &TableData{}
	styleCache := map[*xlsx.FontStyle]*Style{}

	// 行按记录序放置，列补齐到全局最大列宽。
	for _, row := range sh.Rows {
		cells := make([]Cell, len(row.Cells))
		for i, c := range row.Cells {
			oc := Cell{Text: c.Text}
			if fs := styles.Font(c.Style); fs != nil {
				st, ok := styleCache[fs]
				if !ok {
					st = &Style{
						FontName: fs.Name,
						FontSize: fs.Size,
						Bold:     fs.Bold,
						Italic:   fs.Italic,
					}
					styleCache[fs] = st
				}
				oc.Style = st
			}
			if c.Formula != "" {
				oc.Attrs = Attrs{"xlsx.formula": c.Formula}
			}
			if c.Raw != "" {
				if oc.Attrs == nil {
					oc.Attrs = Attrs{}
				}
				oc.Attrs["xlsx.value"] = c.Raw // 显示文本经数字格式缩放或舍入，原始值留档
			}
			if c.Hyperlink != "" {
				if oc.Attrs == nil {
					oc.Attrs = Attrs{}
				}
				oc.Attrs["xlsx.link"] = c.Hyperlink
			}
			cells[i] = oc
		}
		td.Cells = append(td.Cells, cells)
	}
	td.Rows = len(td.Cells)
	for _, row := range td.Cells {
		if len(row) > td.Cols {
			td.Cols = len(row)
		}
	}
	for i := range td.Cells {
		for j := len(td.Cells[i]); j < td.Cols; j++ {
			td.Cells[i] = append(td.Cells[i], Cell{})
		}
	}

	// 先做表头启发式（基于原始数据），再应用独立表格部件显式表头行与合并补位。
	var firstRow []xlsx.Cell
	if len(sh.Rows) > 0 {
		firstRow = sh.Rows[0].Cells
	}
	// 数值与日期按单元格类型判定，不看文本形态：显示文本可能是
	// "6.2%"、"$1,234.50" 这类按数字格式渲染的结果。
	markHeaderRowUnless(td, func(j int) bool { return j < len(firstRow) && firstRow[j].IsValue() })
	applyTablePartHeaders(td, sh)
	applyMerges(td, sh.Merges)
	return td
}

// applyTablePartHeaders 按独立表格部件（ListObject）声明的 ref 与 headerRowCount
// 标记显式表头单元格（按真实行号/列号对齐，兼容稀疏行工作表）。
func applyTablePartHeaders(td *TableData, sh *xlsx.Sheet) {
	if len(sh.Tables) == 0 {
		return
	}
	rowIndexByNum := make(map[int]int, len(sh.Rows))
	for i, row := range sh.Rows {
		rowIndexByNum[row.Index] = i
	}
	for _, tp := range sh.Tables {
		if tp.HeaderRows <= 0 {
			continue
		}
		c0, r0, c1, r1, ok := parseRange(tp.Ref)
		if !ok {
			continue
		}
		hdrEnd := r0 + tp.HeaderRows - 1
		if hdrEnd > r1 {
			hdrEnd = r1
		}
		for r := r0; r <= hdrEnd; r++ {
			ri, ok := rowIndexByNum[r]
			if !ok || ri >= len(td.Cells) {
				continue
			}
			for j, xc := range sh.Rows[ri].Cells {
				if xc.Col >= c0 && xc.Col <= c1 && j < len(td.Cells[ri]) {
					td.Cells[ri][j].Header = true
				}
			}
		}
	}
}

// applyMerges 把合并区域转换为左上格跨度，覆盖格置空占位。
// 区域重叠或越界时忽略后到者。
func applyMerges(td *TableData, merges []string) {
	covered := map[[2]int]bool{}
	for _, ref := range merges {
		c0, r0, c1, r1, ok := parseRange(ref)
		if !ok {
			continue
		}
		// 转为 0 基下标并检查范围。
		top, left, bottom, right := r0-1, c0-1, r1-1, c1-1
		if top < 0 || left < 0 || top > bottom || left > right ||
			bottom >= td.Rows || right >= td.Cols || (top == bottom && left == right) {
			continue
		}
		conflict := false
		for r := top; r <= bottom && !conflict; r++ {
			for c := left; c <= right; c++ {
				if covered[[2]int{r, c}] {
					conflict = true
					break
				}
			}
		}
		if conflict {
			continue
		}
		td.Cells[top][left].RowSpan = bottom - top + 1
		td.Cells[top][left].ColSpan = right - left + 1
		for r := top; r <= bottom; r++ {
			for c := left; c <= right; c++ {
				if r != top || c != left {
					td.Cells[r][c] = Cell{}
				}
				covered[[2]int{r, c}] = true
			}
		}
	}
}

// markHeaderRow 做表头启发式：首行的非空格全部为文本（非数字、日期、
// 布尔）时，把这些格标记为表头。补齐的空格与较窄的表头行不受影响。
func markHeaderRow(td *TableData) {
	markHeaderRowUnless(td, nil)
}

// markHeaderRowUnless 同 markHeaderRow；isValue 非空时先问它：首行第 j 格
// 是否为数据值（XLSX 传入单元格类型判定）。
func markHeaderRowUnless(td *TableData, isValue func(j int) bool) {
	if td.Rows < 2 || td.Cols == 0 {
		return
	}
	any := false
	for j, c := range td.Cells[0] {
		if c.Text == "" {
			continue
		}
		any = true
		if isValue != nil && isValue(j) {
			return
		}
		if isNumericStr(c.Text) {
			return
		}
	}
	if !any {
		return
	}
	for j, c := range td.Cells[0] {
		if c.Text != "" {
			td.Cells[0][j].Header = true
		}
	}
}

// isNumericStr 判断文本是否形如数据值（数字、日期、布尔不作表头）。
func isNumericStr(s string) bool {
	s = strings.TrimSpace(s)
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return true
	}
	// 日期文本（解析层产出 "2006-01-02[ 15:04:05]"）与布尔视为数据。
	for _, layout := range []string{"2006-01-02", "2006-01-02 15:04:05"} {
		if _, err := time.Parse(layout, s); err == nil {
			return true
		}
	}
	return s == "true" || s == "false"
}

// parseRange 解析 "A1:D4" → (c0, r0, c1, r1)，1 基。
func parseRange(ref string) (c0, r0, c1, r1 int, ok bool) {
	i := strings.IndexByte(ref, ':')
	if i < 0 {
		return 0, 0, 0, 0, false
	}
	// 复用 xlsx 包的引用解析语义：字母段为列、数字段为行。
	if c0, r0, ok = parseA1(ref[:i]); !ok {
		return 0, 0, 0, 0, false
	}
	if c1, r1, ok = parseA1(ref[i+1:]); !ok {
		return 0, 0, 0, 0, false
	}
	return c0, r0, c1, r1, true
}

// parseA1 解析单个 A1 引用。
func parseA1(ref string) (col, row int, ok bool) {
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
