package owl

// DOCX 导出（写方向第二件）：IR → WordprocessingML（OOXML）包。
// 一期为内容保真——标题（pStyle HeadingN + outlineLvl 双路，读方向
// 两种都认）、段落、列表（numbering.xml 真编号，每容器独立 numId，
// 嵌套组 ilvl+1）、表格（gridSpan/vMerge/tblHeader，跨度占用与
// tableHTML 同口径）、图片（inline drawing，宽高取 Prov 包围盒换
// EMU）、分页格式页边界插分页符；公式 latex 以文本段落占位（OMML
// 嵌入随 MathML 批次）。输出字节确定（固定时间戳、稳定 rId 分配）。
// 验证靠往返：owl 自身的 DOCX 读取器解析导出产物对拍。

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml/docx"
)

// docxEpoch 为固定时间戳（导出字节确定性，同 EPUB 口径）。
var docxEpoch = epubEpoch

// docxRel 为 document.xml.rels 的关系条目。
type docxRel struct {
	id     string // rIdN
	typ    string // 关系类型尾段（styles/numbering/image）
	target string
}

// DOCX 把文档投影为 DOCX 包写入 w。媒体经 WithMediaSource 读取
// （缺省磁盘路径），读取失败的图片降级为替代文本段落。
func DOCX(doc *Document, w io.Writer, opts ...Option) error {
	if doc == nil {
		return ErrEmptySource
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	readMedia := func(ref string) ([]byte, error) {
		if o.mediaSource != nil {
			return o.mediaSource(ref)
		}
		return os.ReadFile(ref)
	}

	c := &docxCtx{
		doc:       doc,
		readMedia: readMedia,
		imgRel:    map[int]int{}, // doc.Media 下标 → 图片序号（1 起）
		degraded:  map[int]bool{},
	}
	// 媒体预收集：读取并分配 rId（读失败不内嵌，标记降级）。
	var used []int
	seen := map[int]bool{}
	Walk(doc, func(n *Node) bool {
		switch n.Layer {
		case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
			return false
		}
		if n.Type == LabelPicture && n.Media != nil {
			mi := n.Media.Index
			if mi >= 0 && mi < len(doc.Media) && !seen[mi] {
				seen[mi] = true
				used = append(used, mi)
			}
		}
		return true
	})
	for _, mi := range used {
		m := doc.Media[mi]
		data, err := readMedia(m.Ref)
		if err != nil || len(data) == 0 {
			c.degraded[mi] = true
			continue
		}
		mime := m.MIMEType
		if mime == "" {
			mime = mimeByExt(m.Ref)
		}
		c.imgRel[mi] = len(c.media) + 1
		c.media = append(c.media, docxMedia{mi: mi, data: data, mime: mime})
	}

	// 正文 document.xml。
	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ` +
		`xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships" ` +
		`xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" ` +
		`xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" ` +
		`xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture" ` +
		`xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math">` + "\n<w:body>\n")
	docxBody(c, doc.Root, &b)
	b.WriteString(`</w:body>
</w:document>
`)
	document := b.String()

	// 图片关系条目（rId3 起，styles/numbering 占 1/2）。
	rels := []docxRel{
		{"rId1", "styles", "styles.xml"},
		{"rId2", "numbering", "numbering.xml"},
	}
	images := []docxRel{}
	for i, m := range c.media {
		ext := docxExt(m.mime)
		images = append(images, docxRel{
			id:     "rId" + strconv.Itoa(3+i),
			typ:    "image",
			target: "media/image" + strconv.Itoa(i+1) + "." + ext,
		})
	}
	rels = append(rels, images...)

	zw := zip.NewWriter(w)
	files := []struct{ name, data string }{
		{"[Content_Types].xml", docxContentTypes(images)},
		{"_rels/.rels", docxPackageRels()},
		{"word/document.xml", document},
		{"word/_rels/document.xml.rels", docxDocumentRels(rels)},
		{"word/styles.xml", docxStyles()},
		{"word/numbering.xml", docxNumbering(c.nums)},
	}
	for _, f := range files {
		if err := zipWrite(zw, f.name, f.data); err != nil {
			return err
		}
	}
	for i, m := range c.media {
		if err := zipWrite(zw, "word/media/image"+strconv.Itoa(i+1)+"."+docxExt(m.mime), string(m.data)); err != nil {
			return err
		}
	}
	return zw.Close()
}

func zipWrite(zw *zip.Writer, name, data string) error {
	fh := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: docxEpoch}
	fw, err := zw.CreateHeader(fh)
	if err != nil {
		return err
	}
	_, err = io.WriteString(fw, data)
	return err
}

const xmlDecl = `<?xml version="1.0" encoding="utf-8" standalone="yes"?>
`

// docxExt 由 MIME 推断媒体扩展名。
func docxExt(mime string) string {
	switch mime {
	case "image/jpeg":
		return "jpeg"
	case "image/png":
		return "png"
	case "image/gif":
		return "gif"
	case "image/bmp":
		return "bmp"
	case "image/webp":
		return "webp"
	}
	return "bin"
}

// docxContentTypes 构造 [Content_Types].xml（图片扩展名按需登记）。
func docxContentTypes(images []docxRel) string {
	exts := map[string]bool{}
	for _, r := range images {
		if i := strings.LastIndex(r.target, "."); i >= 0 {
			exts[strings.ToLower(r.target[i+1:])] = true
		}
	}
	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` + "\n")
	b.WriteString(`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` + "\n")
	b.WriteString(`<Default Extension="xml" ContentType="application/xml"/>` + "\n")
	for _, ext := range []string{"png", "jpeg", "jpg", "gif", "bmp", "webp", "bin"} {
		if exts[ext] {
			mime := "image/" + ext
			if ext == "jpg" {
				mime = "image/jpeg"
			}
			if ext == "bin" {
				mime = "application/octet-stream"
			}
			fmt.Fprintf(&b, `<Default Extension="%s" ContentType="%s"/>`+"\n", ext, mime)
		}
	}
	b.WriteString(`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` + "\n")
	b.WriteString(`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` + "\n")
	b.WriteString(`<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>` + "\n")
	b.WriteString(`</Types>` + "\n")
	return b.String()
}

// docxPackageRels 构造包根关系（officeDocument 主部件）。
func docxPackageRels() string {
	return xmlDecl + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + "\n" +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` + "\n" +
		`</Relationships>` + "\n"
}

// docxDocumentRels 构造 word/_rels/document.xml.rels。
func docxDocumentRels(rels []docxRel) string {
	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` + "\n")
	for _, r := range rels {
		fmt.Fprintf(&b, `<Relationship Id="%s" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/%s" Target="%s"/>`+"\n", r.id, r.typ, r.target)
	}
	b.WriteString(`</Relationships>` + "\n")
	return b.String()
}

// docxStyles 构造最小样式表：Normal + Heading1–6（styleId 与内置名
// 双路，outlineLvl 与读者判定对齐）+ TableGrid 边框。
func docxStyles() string {
	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` + "\n")
	fmt.Fprintf(&b, `<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/><w:qFormat/></w:style>`+"\n")
	sizes := []string{"32", "28", "26", "24", "22", "22"} // 半磅（16/14/13/12/11/11pt）
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&b, `<w:style w:type="paragraph" w:styleId="Heading%d"><w:name w:val="heading %d"/><w:basedOn w:val="Normal"/><w:qFormat/><w:pPr><w:keepNext/><w:outlineLvl w:val="%d"/></w:pPr><w:rPr><w:b/><w:sz w:val="%s"/></w:rPr></w:style>`+"\n",
			i, i, i-1, sizes[i-1])
	}
	b.WriteString(`<w:style w:type="table" w:styleId="TableGrid"><w:name w:val="Table Grid"/><w:tblPr><w:tblBorders>` +
		`<w:top w:val="single" w:sz="4" w:color="999999"/><w:left w:val="single" w:sz="4" w:color="999999"/>` +
		`<w:bottom w:val="single" w:sz="4" w:color="999999"/><w:right w:val="single" w:sz="4" w:color="999999"/>` +
		`<w:insideH w:val="single" w:sz="4" w:color="999999"/><w:insideV w:val="single" w:sz="4" w:color="999999"/>` +
		`</w:tblBorders></w:tblPr></w:style>` + "\n")
	b.WriteString(`</w:styles>` + "\n")
	return b.String()
}

// docxNumbering 构造编号定义：abstract 0 = 项目符号（• ），abstract 1 =
// 十进制（%1.），各 9 层；num 实例由正文按容器分配（写阶段生成）。
func docxNumbering(nums []docxNum) string {
	var b strings.Builder
	b.WriteString(xmlDecl)
	b.WriteString(`<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` + "\n")
	for id, fmtv := range []struct{ fmt, text string }{{"bullet", "•"}, {"decimal", "%1."}} {
		fmt.Fprintf(&b, `<w:abstractNum w:abstractNumId="%d">`+"\n", id)
		for lvl := 0; lvl < 9; lvl++ {
			fmt.Fprintf(&b, `<w:lvl w:ilvl="%d"><w:start w:val="1"/><w:numFmt w:val="%s"/><w:lvlText w:val="%s"/><w:lvlJc w:val="left"/><w:pPr><w:ind w:left="%d" w:hanging="360"/></w:pPr></w:lvl>`+"\n",
				lvl, fmtv.fmt, fmtv.text, 360*(lvl+1))
		}
		b.WriteString(`</w:abstractNum>` + "\n")
	}
	for _, n := range nums {
		fmt.Fprintf(&b, `<w:num w:numId="%d"><w:abstractNumId w:val="%d"/></w:num>`+"\n", n.numID, n.abstract)
	}
	b.WriteString(`</w:numbering>` + "\n")
	return b.String()
}

// docxNum 为一个列表容器的编号实例。
type docxNum struct {
	numID    int
	abstract int // 0 = bullet，1 = decimal
}

// docxMedia 为内嵌媒体条目。
type docxMedia struct {
	mi   int
	data []byte
	mime string
}

// docxCtx 为导出过程状态。
type docxCtx struct {
	doc       *Document
	readMedia func(string) ([]byte, error)
	imgRel    map[int]int // doc.Media 下标 → 图片序号（1 起，0 = 未内嵌）
	media     []docxMedia
	degraded  map[int]bool
	nums      []docxNum
	numID     int // 已分配 numId 计数（numId 从 1 起）
	curPage   int // 分页符跟踪（上一块所属页）
}

// docxRun 输出一个 w:r/w:t（保留空白）。
func docxRun(b *strings.Builder, text string) {
	b.WriteString(`<w:r><w:t xml:space="preserve">` + escapeHTML(text) + `</w:t></w:r>`)
}

// docxParagraph 输出普通段落（可选样式与字体）。
func docxParagraph(b *strings.Builder, style, font, text string) {
	ppr := ""
	if style != "" {
		ppr = `<w:pPr><w:pStyle w:val="` + style + `"/></w:pPr>`
	}
	rpr := ""
	if font != "" {
		rpr = `<w:rPr><w:rFonts w:ascii="` + font + `" w:hAnsi="` + font + `"/></w:rPr>`
	}
	b.WriteString("<w:p>" + ppr + "<w:r>" + rpr + `<w:t xml:space="preserve">` + escapeHTML(text) + `</w:t></w:r></w:p>` + "\n")
}

// docxBody 递归生成正文块。
func docxBody(c *docxCtx, id NodeID, b *strings.Builder) {
	c.body(c.doc.Node(id), b)
}

// body 为 docxBody 的方法形态（便于递归传状态）。
func (c *docxCtx) body(n *Node, b *strings.Builder) {
	if n == nil {
		return
	}
	switch n.Layer {
	case LayerFurniture, LayerBackground, LayerInvisible, LayerNotes:
		return
	}

	// 分页格式：块所属页变化时插入分页符（ Prov 首项页码）。
	if len(c.doc.Pages) > 0 && len(n.Prov) > 0 && n.Prov[0].Page > 0 {
		if c.curPage > 0 && n.Prov[0].Page != c.curPage {
			b.WriteString(`<w:p><w:r><w:br w:type="page"/></w:r></w:p>` + "\n")
		}
		c.curPage = n.Prov[0].Page
	}

	switch n.Type {
	case LabelTitle, LabelSectionHeader:
		lvl := n.Level
		if lvl < 1 {
			lvl = 1
		}
		if lvl > 6 {
			lvl = 6
		}
		fmt.Fprintf(b, `<w:p><w:pPr><w:pStyle w:val="Heading%d"/><w:outlineLvl w:val="%d"/></w:pPr>`, lvl, lvl-1)
		docxRun(b, n.Text)
		b.WriteString("</w:p>\n")
	case LabelText, LabelUnknown:
		if n.Text != "" {
			docxParagraph(b, "", "", n.Text)
		}
	case LabelListItem:
		if parent := c.doc.Node(n.Parent); parent == nil || parent.Group == nil || parent.Group.Kind != GroupList {
			if n.Text != "" {
				docxParagraph(b, "", "", n.Text)
			}
		}
	case LabelCode:
		// 代码块：等宽字体段落，行间 w:br。
		b.WriteString("<w:p><w:r><w:rPr><w:rFonts w:ascii=\"Consolas\" w:hAnsi=\"Consolas\"/></w:rPr>")
		lines := strings.Split(strings.TrimRight(n.Text, "\n"), "\n")
		for i, line := range lines {
			if i > 0 {
				b.WriteString(`<w:br/>`)
			}
			if line != "" {
				b.WriteString(`<w:t xml:space="preserve">` + escapeHTML(line) + `</w:t>`)
			}
		}
		b.WriteString("</w:r></w:p>\n")
	case LabelTable:
		c.table(n, b)
	case LabelPicture:
		c.picture(n, b)
	case LabelFormula:
		// 公式：latex→OMML 内嵌（读方向 omml.go 镜像）；解析失败降级
		// 为 latex 文本段落。
		if omml := docx.LatexToOMML(n.Text); omml != "" {
			// m:oMathPara 是与 w:p 平级的 body 块级元素（ECMA-376 §22.1.1.1，
			// Word 显示公式即此形态），不得嵌进 w:p——读方向只扫 body
			// 直接子级。
			b.WriteString(`<m:oMathPara xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math"><m:oMath>` +
				omml + `</m:oMath></m:oMathPara>` + "\n")
		} else if n.Text != "" {
			b.WriteString(`<w:p><w:pPr><w:jc w:val="center"/></w:pPr><w:r><w:rPr><w:i/></w:rPr><w:t xml:space="preserve">$$` + escapeHTML(n.Text) + `$$</w:t></w:r></w:p>` + "\n")
		}
	case LabelGroup:
		if n.Group != nil && n.Group.Kind == GroupList {
			ordered, _ := n.Attrs["md.ordered"].(bool)
			abstract := 0
			if ordered {
				abstract = 1
			}
			c.numID++
			c.nums = append(c.nums, docxNum{numID: c.numID, abstract: abstract})
			for _, item := range n.Children {
				c.listItem(c.doc.Node(item), n, c.numID, 0, b)
			}
			return // 列表项已消费
		}
	}

	for _, ch := range n.Children {
		c.body(c.doc.Node(ch), b)
	}
}

// listItem 输出列表项段落（numPr），嵌套子列表沿用深度+1。
func (c *docxCtx) listItem(n *Node, parent *Node, numID, ilvl int, b *strings.Builder) {
	if n == nil {
		return
	}
	fmt.Fprintf(b, `<w:p><w:pPr><w:numPr><w:ilvl w:val="%d"/><w:numId w:val="%d"/></w:numPr></w:pPr>`, ilvl, numID)
	if n.Text != "" {
		if marker, _ := n.Attrs["docx.marker"].(string); marker != "" {
			docxRun(b, marker+" "+n.Text)
		} else {
			docxRun(b, n.Text)
		}
	}
	b.WriteString("</w:p>\n")
	// 嵌套列表组：子级编号，深度 +1（封顶 8）。
	for _, ch := range n.Children {
		cn := c.doc.Node(ch)
		if cn == nil || cn.Type != LabelGroup || cn.Group == nil || cn.Group.Kind != GroupList {
			continue
		}
		ordered, _ := cn.Attrs["md.ordered"].(bool)
		abstract := 0
		if ordered {
			abstract = 1
		}
		c.numID++
		c.nums = append(c.nums, docxNum{numID: c.numID, abstract: abstract})
		next := ilvl + 1
		if next > 8 {
			next = 8
		}
		for _, item := range cn.Children {
			c.listItem(c.doc.Node(item), cn, c.numID, next, b)
		}
	}
}

// table 输出表格：w:tblGrid + 行；跨度占用与 tableHTML 同口径
// （holder 放左上、覆盖格零值；colspan 跳过覆盖格，rowspan 覆盖格
// 发 vMerge continue 的空格）。
func (c *docxCtx) table(n *Node, b *strings.Builder) {
	td := n.Table
	if td == nil || len(td.Cells) == 0 {
		return
	}
	cols := td.Cols
	if cols <= 0 {
		for _, row := range td.Cells {
			if len(row) > cols {
				cols = len(row)
			}
		}
	}
	if cols <= 0 {
		return
	}
	head := 0
	for head < len(td.Cells) && rowHasHeader(td.Cells[head]) {
		head++
	}
	occupied := map[[2]int]bool{}
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="0" w:type="auto"/></w:tblPr>` + "\n")
	b.WriteString("<w:tblGrid>")
	for i := 0; i < cols; i++ {
		b.WriteString(`<w:gridCol w:w="3000"/>`)
	}
	b.WriteString("</w:tblGrid>\n")

	emitRow := func(rows [][]Cell, firstRow int, header bool) {
		for r, row := range rows {
			rowIdx := firstRow + r
			trPr := ""
			if header {
				trPr = `<w:trPr><w:tblHeader/></w:trPr>`
			}
			b.WriteString("<w:tr>" + trPr)
			for ci := 0; ci < cols; ci++ {
				var cell Cell
				if ci < len(row) {
					cell = row[ci]
				}
				if occupied[[2]int{rowIdx, ci}] {
					// vMerge 覆盖格：补占位格（Word 要求行内每格位置都有 tc）。
					b.WriteString(`<w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p/></w:tc>`)
					continue
				}
				rs, cs := cell.RowSpan, cell.ColSpan
				if rs < 1 {
					rs = 1
				}
				if cs < 1 {
					cs = 1
				}
				for i := 0; i < rs; i++ {
					for j := 0; j < cs; j++ {
						if i+j > 0 {
							occupied[[2]int{rowIdx + i, ci + j}] = true
						}
					}
				}
				tcPr := ""
				if rs > 1 {
					tcPr += `<w:vMerge w:val="restart"/>`
				}
				if cs > 1 {
					tcPr += fmt.Sprintf(`<w:gridSpan w:val="%d"/>`, cs)
				}
				if tcPr != "" {
					tcPr = `<w:tcPr>` + tcPr + `</w:tcPr>`
				}
				b.WriteString("<w:tc>" + tcPr + "<w:p>")
				if cell.Text != "" {
					lines := strings.Split(cell.Text, "\n")
					for i, line := range lines {
						if i > 0 {
							b.WriteString(`<w:br/>`)
						}
						if line != "" {
							b.WriteString(`<w:r><w:t xml:space="preserve">` + escapeHTML(line) + `</w:t></w:r>`)
						}
					}
				}
				b.WriteString("</w:p>")
				for _, nt := range cell.NestedTables { // 真嵌套：格内子表（Word 原生形态）
					b.WriteString(docxNestedTableXML(nt))
				}
				b.WriteString("</w:tc>")
			}
			b.WriteString("</w:tr>\n")
		}
	}
	emitRow(td.Cells[:head], 0, head > 0)
	if head < len(td.Cells) {
		emitRow(td.Cells[head:], head, false)
	}
	b.WriteString("</w:tbl>\n")
	// 表后补空段（Word 相邻表格会粘连）。
	b.WriteString("<w:p/>\n")
}

// docxNestedTableXML 把嵌套 TableData 渲染为格内 w:tbl（递归含更深嵌套）。
func docxNestedTableXML(td *TableData) string {
	cols := td.Cols
	if cols <= 0 {
		for _, row := range td.Cells {
			if len(row) > cols {
				cols = len(row)
			}
		}
	}
	if cols <= 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/><w:tblW w:w="0" w:type="auto"/></w:tblPr>`)
	b.WriteString("<w:tblGrid>")
	for i := 0; i < cols; i++ {
		b.WriteString(`<w:gridCol w:w="3000"/>`)
	}
	b.WriteString("</w:tblGrid>")
	for _, row := range td.Cells {
		b.WriteString("<w:tr>")
		for ci := 0; ci < cols; ci++ {
			var cell Cell
			if ci < len(row) {
				cell = row[ci]
			}
			rs, cs := cell.RowSpan, cell.ColSpan
			if rs < 1 {
				rs = 1
			}
			if cs < 1 {
				cs = 1
			}
			tcPr := ""
			if rs > 1 {
				tcPr += fmt.Sprintf(`<w:vMerge w:val="restart"/>`)
			}
			if cs > 1 {
				tcPr += fmt.Sprintf(`<w:gridSpan w:val="%d"/>`, cs)
			}
			if tcPr != "" {
				tcPr = "<w:tcPr>" + tcPr + "</w:tcPr>"
			}
			b.WriteString("<w:tc>" + tcPr + "<w:p>")
			if cell.Text != "" {
				for i, line := range strings.Split(cell.Text, "\n") {
					if i > 0 {
						b.WriteString(`<w:br/>`)
					}
					if line != "" {
						b.WriteString(`<w:r><w:t xml:space="preserve">` + escapeHTML(line) + `</w:t></w:r>`)
					}
				}
			}
			b.WriteString("</w:p>")
			for _, nt := range cell.NestedTables {
				b.WriteString(docxNestedTableXML(nt))
			}
			b.WriteString("</w:tc>")
		}
		b.WriteString("</w:tr>\n")
	}
	b.WriteString("</w:tbl><w:p/>\n")
	return b.String()
}

// picture 输出内联图片（宽高取 Prov 包围盒 pt→EMU，缺省 320×240pt）；
// 未内嵌成功的降级为替代文本段落。
func (c *docxCtx) picture(n *Node, b *strings.Builder) {
	if n.Media == nil {
		return
	}
	mi := n.Media.Index
	if c.degraded[mi] || mi < 0 || mi >= len(c.doc.Media) {
		if n.Media.Desc != "" {
			docxParagraph(b, "", "", n.Media.Desc)
		}
		return
	}
	seq := c.imgRel[mi]
	if seq == 0 {
		return
	}
	wPt, hPt := 320.0, 240.0
	if len(n.Prov) > 0 && n.Prov[0].BBox != nil {
		if w := n.Prov[0].BBox.X1 - n.Prov[0].BBox.X0; w > 4 {
			wPt = w
		}
		if h := n.Prov[0].BBox.Y1 - n.Prov[0].BBox.Y0; h > 4 {
			hPt = h
		}
	}
	cx, cy := int(wPt*12700), int(hPt*12700)
	rid := "rId" + strconv.Itoa(2+seq) // rId1/2 为 styles/numbering
	fmt.Fprintf(b, `<w:p><w:r><w:drawing><wp:inline distT="0" distB="0" distL="0" distR="0">`+
		`<wp:extent cx="%d" cy="%d"/><wp:docPr id="%d" name="image %d"/>`+
		`<a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture">`+
		`<pic:pic><pic:nvPicPr><pic:cNvPr id="%d" name="image %d"/><pic:cNvPicPr/></pic:nvPicPr>`+
		`<pic:blipFill><a:blip r:embed="%s"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill>`+
		`<pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm>`+
		`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr>`+
		`</pic:pic></a:graphicData></a:graphic></wp:inline></w:drawing></w:r></w:p>`+"\n",
		cx, cy, seq, seq, seq, seq, rid, cx, cy)
}
