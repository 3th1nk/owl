package docx

import (
	"fmt"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Para 为段落块：文本与属性已按最小集解析。
type Para struct {
	Text    string
	StyleID string // pStyle 引用的样式 ID
	NumID   int    // 编号定义 ID，-1 表示非列表项
	Level   int    // 列表层级，缺省 0
	Marker  string // 编号标签（"1."、"a)"、"1.1."），项目符号/无编号为空
	Formula bool   // 整段为独立 OMML 公式（Text 为 LaTeX 源码，不含 $$ 定界符）
	Images  []string
	Links   []string
}

// IsListItem 判断段落是否为列表项（w:numPr 存在即列表项）。
func (p *Para) IsListItem() bool { return p.NumID >= 0 }

// TCell 为表格单元格。VMerge 为 ""（无）、"restart" 或 "continue"。
type TCell struct {
	Text   string
	Span   int // gridSpan，缺省 1
	VMerge string
	Images []string
	Links  []string
}

// TRow 为表格行。
type TRow struct {
	GridBefore int // trPr/gridBefore：行首跳过的网格列数
	Cells      []TCell
}

// Table 为表格块。
type Table struct {
	Rows []TRow
}

// Block 为正文块：段落或表格。
type Block struct {
	Para  *Para
	Table *Table
}

// docReader 携带正文读取的编号计数器与样式表。nil 指针合法：页眉页脚、
// 批注等旁路读取不参与编号计数。
type docReader struct {
	num    *Numbering
	styles *Styles
}

// Document 为 document.xml 的解析结果。
type Document struct {
	Blocks    []Block
	Headers   []string // 页眉文本
	Footers   []string // 页脚文本
	Comments  []string // 批注文本
	Footnotes []string // 脚注文本
}

// Read 解析 DOCX 主部件：块级元素（w:p/w:tbl，sdt 与 ins 穿透）、
// sectPr 引用的页眉页脚部件文本。
func Read(p *ooxml.Package) (*Document, *Styles, error) {
	main := "word/document.xml"
	if target, ok := p.ByKind(p.RootRels(), "officeDocument"); ok {
		main = target
	}
	data, err := p.Part(main)
	if err != nil {
		return nil, nil, fmt.Errorf("docx: %w", err)
	}
	root, _ := ooxml.ParseTree(data)
	body := root.Child("body")
	if body == nil {
		return nil, nil, fmt.Errorf("docx: 缺少 w:body")
	}

	styles := ReadStyles(p, main)
	rels := p.RelsOf(main)

	doc := &Document{}
	r := &docReader{num: ReadNumbering(p, main), styles: styles}
	doc.Blocks = readBlocks(body, rels, 0, r)

	// 页眉页脚：收集全部 sectPr 的 headerReference/footerReference，
	// 按部件路径去重后读取文本。
	seen := map[string]bool{}
	for _, sect := range body.Descendants("sectPr") {
		for _, ref := range sect.Children {
			kind := ""
			switch ref.Name {
			case "headerReference":
				kind = "header"
			case "footerReference":
				kind = "footer"
			default:
				continue
			}
			rel, ok := rels.ByID(ref.Attr("id"))
			if !ok || rel.External || seen[rel.Target] {
				continue
			}
			seen[rel.Target] = true
			if data, err := p.Part(rel.Target); err == nil {
				text := partText(data, rels)
				if strings.TrimSpace(text) != "" {
					if kind == "header" {
						doc.Headers = append(doc.Headers, text)
					} else {
						doc.Footers = append(doc.Footers, text)
					}
				}
			}
		}
	}

	// 批注与脚注：主部件 rels 按 kind 定位部件，建文本表。
	if rel, ok := rels.First("comments"); ok && !rel.External {
		if data, err := p.Part(rel.Target); err == nil {
			doc.Comments = collectNotes(data, "comment")
		}
	}
	if rel, ok := rels.First("footnotes"); ok && !rel.External {
		if data, err := p.Part(rel.Target); err == nil {
			doc.Footnotes = collectNotes(data, "footnote")
		}
	}
	return doc, styles, nil
}

// collectNotes 提取批注/脚注部件的文本（每个 w:comment / w:footnote
// 一条，跳过 separator/continuationSeparator 类型）。
func collectNotes(data []byte, elem string) []string {
	root, _ := ooxml.ParseTree(data)
	var out []string
	for _, el := range root.Descendants(elem) {
		if typ := el.Attr("type"); typ == "separator" || typ == "continuationSeparator" {
			continue
		}
		var paras []string
		for _, b := range readBlocks(el, ooxml.Rels{}, 0, nil) {
			if b.Para != nil && strings.TrimSpace(b.Para.Text) != "" {
				paras = append(paras, b.Para.Text)
			}
		}
		if text := strings.Join(paras, "\n"); text != "" {
			out = append(out, text)
		}
	}
	return out
}

// readBlocks 解析块级子元素。depth 用于表格嵌套守卫。
func readBlocks(n *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader) []Block {
	var blocks []Block
	for _, c := range n.Children {
		switch c.Name {
		case "p":
			blocks = append(blocks, paraBlocks(c, rels, depth, r)...)
		case "oMathPara", "oMath":
			if latex := ommlToLatex(c); latex != "" {
				blocks = append(blocks, Block{Para: &Para{Text: latex, NumID: -1, Formula: true}})
			}
		case "tbl":
			if t := readTable(c, rels, depth, r); t != nil {
				blocks = append(blocks, Block{Table: t})
			}
		case "sdt":
			// 内容控件：穿透到 sdtContent。
			if content := c.Child("sdtContent"); content != nil {
				blocks = append(blocks, readBlocks(content, rels, depth, r)...)
			}
		case "ins", "moveTo":
			// 修订插入与移动目标：接受修订视为正文，穿透。
			blocks = append(blocks, readBlocks(c, rels, depth, r)...)
		case "del", "moveFrom":
			// 修订删除与移动来源：接受修订后不再属于最终正文，跳过。
		}
	}
	return blocks
}

// paraBlocks 返回段落及其内文本框的块：宿主段落本身，其后紧跟文本框
// （w:txbxContent）内容的块。文本框段落是独立文本块——并入宿主段落
// 会把各段文字粘连成一段（POI shapes-with-text.docx）。
func paraBlocks(n *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader) []Block {
	var blocks []Block
	if b := readPara(n, rels, r); b != nil {
		blocks = append(blocks, Block{Para: b})
	}
	for _, box := range textBoxes(n) {
		blocks = append(blocks, readBlocks(box, rels, depth, r)...)
	}
	return blocks
}

// textBoxes 收集段内全部文本框（w:txbxContent），w:drawing（wps）与
// w:pict（VML）两种载体都收。mc:AlternateContent 的 Choice 与 Fallback
// 是同一文本框的两种载体，有 Choice 只走 Choice，防止同一段文字收两遍。
func textBoxes(n *ooxml.TreeNode) []*ooxml.TreeNode {
	var out []*ooxml.TreeNode
	var walk func(*ooxml.TreeNode)
	walk = func(el *ooxml.TreeNode) {
		for _, c := range el.Children {
			switch c.Name {
			case "txbxContent":
				// 不再下钻：嵌套文本框由其段落的 paraBlocks 递归收集。
				out = append(out, c)
			case "del", "moveFrom", "pPr", "rPr":
				// 修订删除/移动来源及属性子树内的文本框不进入最终正文。
			case "AlternateContent":
				if alt := c.Child("Choice"); alt != nil {
					walk(alt)
				} else if alt := c.Child("Fallback"); alt != nil {
					walk(alt)
				}
			default:
				walk(c)
			}
		}
	}
	walk(n)
	return out
}

// readPara 解析段落：pPr 最小集与行内内容（含 OMML 公式）收集。
func readPara(n *ooxml.TreeNode, rels ooxml.Rels, r *docReader) *Para {
	para := &Para{NumID: -1}
	var text strings.Builder
	var nonMathText bool
	var formulas []string

	var walk func(*ooxml.TreeNode)
	walk = func(el *ooxml.TreeNode) {
		switch el.Name {
		case "pPr":
			readPPr(el, para)
			return // 属性内的内容不进正文
		case "rPr", "del", "moveFrom",
			"pPrChange", "rPrChange", "sectPrChange", "tblPrChange", "trPrChange", "tcPrChange":
			// 接受修订的最终视图：跳过删除/移动来源内容（含其内图片/链接/换行）与属性修订历史。
			return
		case "oMathPara", "oMath":
			if latex := ommlToLatex(el); latex != "" {
				formulas = append(formulas, latex)
				text.WriteString("$" + latex + "$")
			}
			return
		case "t":
			s := cleanText(el.Text.String())
			if strings.TrimSpace(s) != "" {
				nonMathText = true
			}
			text.WriteString(s)
			return
		case "tab":
			text.WriteString("\t")
			return
		case "br", "cr":
			text.WriteString("\n")
			return
		case "drawing":
			// 图片：blip 的 r:embed 经关系解析为包内路径。
			for _, blip := range el.Descendants("blip") {
				if id := blip.Attr("embed"); id != "" {
					if rel, ok := rels.ByID(id); ok && !rel.External {
						para.Images = append(para.Images, rel.Target)
					}
				}
			}
			return
		case "txbxContent":
			return // 文本框内容由 paraBlocks 作为独立块收集
		case "hyperlink":
			if id := el.Attr("id"); id != "" {
				if rel, ok := rels.ByID(id); ok && !rel.External {
					para.Links = append(para.Links, rel.Target)
				}
			}
			// 锚点链接无 rel，文本照常收集。
			for _, c := range el.Children {
				walk(c)
			}
			return
		}
		for _, c := range el.Children {
			walk(c)
		}
	}
	walk(n)

	// 整段仅含 OMML 公式（无其它正文/图片/列表）：标记为独立块级公式，
	// Text 保留裸 LaTeX（投影为 LabelFormula，由导出层加 $$ 定界符）。
	if len(formulas) > 0 && !nonMathText && len(para.Images) == 0 && para.NumID < 0 {
		para.Formula = true
		para.Text = strings.Join(formulas, ` \\ `)
	} else {
		para.Text = text.String()
	}
	// 直接 numPr 之外沿样式链继承编号（numId 与 ilvl 独立，ilvl 缺省 0），
	// 再按文档序推进计数器得到标签。
	if para.NumID < 0 && para.StyleID != "" && r != nil && r.styles != nil {
		if numID, ilvl := r.styles.StyleNumbering(para.StyleID); numID > 0 {
			para.NumID, para.Level = numID, ilvl
		}
	}
	if para.NumID > 0 && r != nil {
		para.Marker = r.num.Marker(para.NumID, para.Level)
	}
	return para
}

// readPPr 解析段落属性最小集：pStyle、numPr、outlineLvl 本身不在此处理
// （标题判定经 styles），编号引用记录 numId 与 ilvl。
func readPPr(ppr *ooxml.TreeNode, para *Para) {
	if style := ppr.Child("pStyle"); style != nil {
		para.StyleID = style.Attr("val")
	}
	if numPr := ppr.Child("numPr"); numPr != nil {
		numID := -1
		if el := numPr.Child("numId"); el != nil {
			if v, err := parseInt(el.Attr("val")); err == nil {
				numID = v
			}
		}
		para.Level = 0
		if el := numPr.Child("ilvl"); el != nil {
			if v, err := parseInt(el.Attr("val")); err == nil && v >= 0 && v <= 8 {
				para.Level = v
			}
		}
		// numId=0 表示清除继承的编号，不算列表项。
		if numID > 0 {
			para.NumID = numID
		}
	}
}

// readTable 解析表格：行、单元格与合并标记。depth 超限退化为文本。
func readTable(n *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader) *Table {
	t := &Table{}
	// tbl 内任意层级都可能有 sdt 包裹行或单元格（POI Bug66263
	// "SDT row test" 与 Bug54771：tbl 级、tr 级、tc 级三种包裹形态），
	// 统一递归穿透收集。
	collectRows(t, n, rels, depth, r)
	if len(t.Rows) == 0 {
		return nil
	}
	return t
}

// collectRows 按文档顺序收集容器（tbl/sdtContent/ins/moveTo）内的行；
// 跳过修订删除的行（trPr/del 或 del/moveFrom 包裹），行内 tc 同样穿透
// sdt 与修订插入。
func collectRows(t *Table, n *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader) {
	for _, c := range n.Children {
		switch c.Name {
		case "tr":
			row := TRow{}
			if trPr := c.Child("trPr"); trPr != nil {
				if trPr.Child("del") != nil {
					continue // 整行修订删除
				}
				if gb := trPr.Child("gridBefore"); gb != nil {
					if v, err := parseInt(gb.Attr("val")); err == nil && v > 0 {
						if v > 63 {
							v = 63
						}
						row.GridBefore = v
					}
				}
			}
			collectCells(&row, c, rels, depth, r)
			if len(row.Cells) > 0 {
				t.Rows = append(t.Rows, row)
			}
		case "sdt":
			if content := c.Child("sdtContent"); content != nil {
				collectRows(t, content, rels, depth, r)
			}
		case "ins", "moveTo":
			collectRows(t, c, rels, depth, r)
		case "del", "moveFrom":
			// 跳过修订删除/移动来源的行。
		}
	}
}

// collectCells 按文档顺序收集容器（tr/sdtContent/ins/moveTo）内的单元格；
// 跳过修订删除的单元格（tcPr/cellDel 或 del/moveFrom 包裹）。
func collectCells(row *TRow, n *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader) {
	for _, c := range n.Children {
		switch c.Name {
		case "tc":
			cell := TCell{Span: 1}
			var text strings.Builder
			var nested []string

			if tcPr := c.Child("tcPr"); tcPr != nil {
				if tcPr.Child("cellDel") != nil {
					continue // 单元格修订删除
				}
				if span := tcPr.Child("gridSpan"); span != nil {
					if v, err := parseInt(span.Attr("val")); err == nil && v > 1 {
						if v > 63 {
							v = 63
						}
						cell.Span = v
					}
				}
				if vm := tcPr.Child("vMerge"); vm != nil {
					if vm.Attr("val") == "restart" {
						cell.VMerge = "restart"
					} else {
						cell.VMerge = "continue" // 缺省 val 即 continue
					}
				}
			}
			collectCellContent(c, rels, depth, r, &text, &cell, &nested)
			cell.Text = text.String()
			if len(nested) > 0 {
				if cell.Text != "" {
					cell.Text += "\n"
				}
				cell.Text += strings.Join(nested, "\n")
			}
			row.Cells = append(row.Cells, cell)
		case "sdt":
			if content := c.Child("sdtContent"); content != nil {
				collectCells(row, content, rels, depth, r)
			}
		case "ins", "moveTo":
			collectCells(row, c, rels, depth, r)
		case "del", "moveFrom":
			// 跳过修订删除/移动来源的单元格。
		}
	}
}

// collectCellContent 收集单元格内容：段落、嵌套表格、sdt 与修订穿透。
func collectCellContent(tc *ooxml.TreeNode, rels ooxml.Rels, depth int, r *docReader,
	text *strings.Builder, cell *TCell, nested *[]string) {
	for _, c := range tc.Children {
		switch c.Name {
		case "p":
			// 宿主段落与格内文本框的段落（见 paraBlocks）逐段以换行分隔；
			// 文本框内的表格按嵌套表格处理。
			for _, blk := range paraBlocks(c, rels, depth, r) {
				switch {
				case blk.Para != nil:
					if text.Len() > 0 {
						text.WriteString("\n")
					}
					if blk.Para.Formula {
						text.WriteString("$" + blk.Para.Text + "$")
					} else {
						text.WriteString(blk.Para.Text)
					}
					cell.Images = append(cell.Images, blk.Para.Images...)
					cell.Links = append(cell.Links, blk.Para.Links...)
				case blk.Table != nil && depth < 8:
					*nested = append(*nested, tableText(blk.Table))
				}
			}
		case "oMathPara", "oMath":
			if latex := ommlToLatex(c); latex != "" {
				if text.Len() > 0 {
					text.WriteString("\n")
				}
				text.WriteString("$" + latex + "$")
			}
		case "tbl":
			if depth < 8 {
				if nested_t := readTable(c, rels, depth+1, r); nested_t != nil {
					*nested = append(*nested, tableText(nested_t))
				}
			}
		case "sdt":
			if content := c.Child("sdtContent"); content != nil {
				collectCellContent(content, rels, depth, r, text, cell, nested)
			}
		case "ins", "moveTo":
			collectCellContent(c, rels, depth, r, text, cell, nested)
		case "del", "moveFrom":
			// 跳过修订删除/移动来源的格内块。
		}
	}
}

// tableText 把表格拍平为文本（每行一行、单元格以制表符分隔）。
func tableText(t *Table) string {
	var lines []string
	for _, row := range t.Rows {
		var cells []string
		for _, c := range row.Cells {
			cells = append(cells, strings.ReplaceAll(c.Text, "\n", " "))
		}
		lines = append(lines, strings.Join(cells, "\t"))
	}
	return strings.Join(lines, "\n")
}

// partText 提取页眉页脚部件的段落文本（段落间换行）。
func partText(data []byte, rels ooxml.Rels) string {
	root, _ := ooxml.ParseTree(data)
	blocks := readBlocks(root, rels, 0, nil)
	var paras []string
	for _, b := range blocks {
		if b.Para != nil && strings.TrimSpace(b.Para.Text) != "" {
			paras = append(paras, b.Para.Text)
		}
	}
	return strings.Join(paras, "\n")
}

// cleanText 对齐 craft 的 clean_text：换行归空格、控制符剔除、
// 制表符与 U+FFFC 之后的对象占位符剔除。
func cleanText(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r':
			b.WriteByte(' ')
		case r == '\t':
			b.WriteRune(r)
		case r < 0x20 || r == 0xFFFC:
			// 控制符与内联对象占位符丢弃。
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// parseInt 宽容解析整型属性。
func parseInt(s string) (int, error) {
	s = strings.TrimSpace(s)
	neg := false
	if strings.HasPrefix(s, "-") {
		neg, s = true, s[1:]
	}
	if s == "" {
		return 0, fmt.Errorf("empty")
	}
	v := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("not a number")
		}
		v = v*10 + int(c-'0')
		if v > 1<<30 {
			return 0, fmt.Errorf("overflow")
		}
	}
	if neg {
		v = -v
	}
	return v, nil
}
