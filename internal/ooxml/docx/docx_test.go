package docx

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/ooxml"
)

// buildDocx 构造最小 DOCX 包。
func buildDocx(t *testing.T, entries map[string]string) *ooxml.Package {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create: %v", err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	p, err := ooxml.Open(buf.Bytes(), ooxml.DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return p
}

const relsXML = `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`

const stylesXML = `<?xml version="1.0"?><styles xmlns:w="urn:test">
<w:style w:type="paragraph" w:styleId="T1"><w:name w:val="heading 1"/><w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style>
<w:style w:type="paragraph" w:styleId="T2"><w:name w:val="heading 2"/></w:style>
<w:style w:type="paragraph" w:styleId="H9"><w:name w:val="heading 9"/></w:style>
<w:style w:type="paragraph" w:styleId="Body" w:customStyle="1"><w:name w:val="heading 5"/></w:style>
</styles>`

const documentXML = `<?xml version="1.0"?><doc xmlns:w="urn:test"><w:body>
<w:p><w:pPr><w:pStyle w:val="T1"/></w:pPr><w:r><w:t>文档标题</w:t></w:r></w:p>
<w:p><w:r><w:t>正文段落</w:t></w:r><w:r><w:t>带 结尾</w:t></w:r><w:r><w:tab/><w:t>制表</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:ilvl w:val="1"/><w:numId w:val="7"/></w:numPr></w:pPr><w:r><w:t>列表甲</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="7"/></w:numPr></w:pPr><w:r><w:t>列表乙</w:t></w:r></w:p>
<w:p><w:r><w:drawing><a:blip r:embed="rImg1"/></w:drawing></w:r></w:p>
<w:tbl><w:tr>
<w:tc><w:tcPr><w:gridSpan w:val="2"/></w:tcPr><w:p><w:r><w:t>横跨格</w:t></w:r></w:p></w:tc>
<w:tc><w:tcPr><w:vMerge w:val="restart"/></w:tcPr><w:p><w:r><w:t>纵起</w:t></w:r></w:p></w:tc>
</w:tr><w:tr>
<w:tc><w:p><w:r><w:t>普通格</w:t></w:r></w:p></w:tc>
<w:tc><w:tcPr><w:vMerge/></w:tcPr><w:p><w:r><w:t>续格</w:t></w:r></w:p></w:tc>
</w:tr></w:tbl>
<w:sdt><w:sdtContent><w:p><w:r><w:t>控件内文本</w:t></w:r></w:p></w:sdtContent></w:sdt>
<w:sectPr><w:headerReference w:type="default" r:id="rH1"/></w:sectPr>
</body></doc>`

// 修订（接受修订的最终视图）：w:ins/w:moveTo 为正文，w:del/w:moveFrom 剔除；
// 表格行/单元格级 del 同样剔除；行首 gridBefore 记入 TRow.GridBefore。
const revisionXML = `<?xml version="1.0"?><doc xmlns:w="urn:test"><w:body>
<w:p><w:ins><w:r><w:t>插入文本</w:t></w:r><w:del><w:r><w:delText>段内已删</w:delText></w:r></w:del><w:moveFrom><w:r><w:t>移走来</w:t></w:r></w:moveFrom><w:moveTo><w:r><w:t>移到此</w:t></w:r></w:moveTo></w:p>
<w:p><w:r><w:t>保留段</w:t></w:r></w:p>
<w:del><w:p><w:r><w:t>整段已删</w:t></w:r></w:p></w:del>
<w:p><w:r><w:drawing><wps:txbx><w:txbxContent><w:p><w:del><w:r><w:t>框内已删</w:t></w:r></w:del></w:p><w:p><w:r><w:t>框内保留</w:t></w:r></w:p></w:txbxContent></wps:txbx></w:drawing></w:r></w:p>
<w:tbl><w:tr><w:trPr><w:del/></w:trPr><w:tc><w:p><w:r><w:t>整行已删</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:trPr><w:gridBefore w:val="2"/></w:trPr><w:tc><w:p><w:r><w:t>缩进格</w:t></w:r></w:p></w:tc></w:tr>
<w:tr><w:tc><w:tcPr><w:cellDel/></w:tcPr><w:p><w:r><w:t>格已删</w:t></w:r></w:p></w:tc><w:tc><w:del><w:p><w:r><w:t>格内已删</w:t></w:r></w:p></w:del><w:p><w:r><w:t>格内保留</w:t></w:r></w:p></w:tc></w:tr></w:tbl>
</body></doc>`

func testPackage(t *testing.T) *ooxml.Package {
	return buildDocx(t, map[string]string{
		"_rels/.rels":                  relsXML,
		"[Content_Types].xml":          `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml":            documentXML,
		"word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rImg1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/><Relationship Id="rH1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/header" Target="header1.xml"/><Relationship Id="rC1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments" Target="comments.xml"/><Relationship Id="rFn1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/footnotes" Target="footnotes.xml"/></Relationships>`,
		"word/styles.xml":              stylesXML,
		"word/header1.xml":             `<?xml version="1.0"?><hdr xmlns:w="urn:test"><w:p><w:r><w:t>页眉文字</w:t></w:r></w:p></hdr>`,
		"word/comments.xml":            `<?xml version="1.0"?><comments xmlns:w="urn:test"><w:comment w:id="1"><w:p><w:r><w:t>批注内容</w:t></w:r></w:p></w:comment></comments>`,
		"word/footnotes.xml":           `<?xml version="1.0"?><footnotes xmlns:w="urn:test"><w:footnote w:type="separator" w:id="-1"><w:p/></w:footnote><w:footnote w:id="1"><w:p><w:r><w:t>脚注文字</w:t></w:r></w:p></w:footnote></footnotes>`,
	})
}

func TestStylesHeadingLevels(t *testing.T) {
	p := testPackage(t)
	s := ReadStyles(p, "word/document.xml")
	cases := map[string]int{"T1": 0, "T2": 1, "H9": 8, "Body": -1, "不存在": -1}
	for id, want := range cases {
		if got := s.OutlineLevel(id); got != want {
			t.Errorf("OutlineLevel(%q) = %d, 期望 %d", id, got, want)
		}
	}
	// styleId 兜底：styles.xml 无 "Heading3" 样式，构造直接测匹配函数。
	if got := styleIDHeadingLevel("Heading3"); got != 2 {
		t.Errorf("styleIDHeadingLevel(Heading3) = %d", got)
	}
	if got := builtinHeadingLevel("  HEADING 2 "); got != 1 {
		t.Errorf("builtinHeadingLevel 大小写与空白 = %d", got)
	}
	if got := builtinHeadingLevel("heading 12"); got != -1 {
		t.Errorf("多位数字应拒绝 = %d", got)
	}
}

func TestReadDocumentBlocks(t *testing.T) {
	p := testPackage(t)
	dx, styles, err := Read(p)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(dx.Blocks) != 7 {
		t.Fatalf("块数 = %d, 期望 7（含 sdt 穿透段）", len(dx.Blocks))
	}
	b0 := dx.Blocks[0].Para
	if styles.OutlineLevel(b0.StyleID) != 0 || b0.Text != "文档标题" {
		t.Errorf("标题段不符: %+v", b0)
	}
	// 文本清洗：tab 保留。
	if got := dx.Blocks[1].Para.Text; got != "正文段落带 结尾\t制表" {
		t.Errorf("正文文本 = %q", got)
	}
	// 列表项：连续 numPr。
	l1, l2 := dx.Blocks[2].Para, dx.Blocks[3].Para
	if !l1.IsListItem() || l1.NumID != 7 || l1.Level != 1 {
		t.Errorf("列表甲不符: %+v", l1)
	}
	if !l2.IsListItem() || l2.Level != 0 {
		t.Errorf("列表乙不符: %+v", l2)
	}
	// 图片引用经关系解析。
	if got := dx.Blocks[4].Para.Images; len(got) != 1 || got[0] != "word/media/image1.png" {
		t.Errorf("图片引用 = %v", got)
	}
	// 表格：横跨与纵向合并标记。
	tb := dx.Blocks[5].Table
	if tb.Rows[0].Cells[0].Span != 2 || tb.Rows[0].Cells[1].VMerge != "restart" {
		t.Errorf("表格合并标记不符: %+v", tb.Rows[0].Cells)
	}
	if tb.Rows[1].Cells[1].VMerge != "continue" {
		t.Errorf("续格缺省 val 应为 continue: %+v", tb.Rows[1].Cells[1])
	}
	// sdt 穿透。
	if got := dx.Blocks[5]; got.Table == nil {
		t.Errorf("末块应为表格")
	}
	// 页眉文本。
	if len(dx.Headers) != 1 || dx.Headers[0] != "页眉文字" {
		t.Errorf("页眉不符: %v", dx.Headers)
	}
	// 批注与脚注（separator 已跳过）。
	if len(dx.Comments) != 1 || dx.Comments[0] != "批注内容" {
		t.Errorf("批注不符: %v", dx.Comments)
	}
	if len(dx.Footnotes) != 1 || dx.Footnotes[0] != "脚注文字" {
		t.Errorf("脚注不符: %v", dx.Footnotes)
	}
}

func TestReadDocumentRevisions(t *testing.T) {
	dx, _, err := Read(buildDocx(t, map[string]string{
		"_rels/.rels":       relsXML,
		"word/document.xml": revisionXML,
	}))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	var texts []string
	for _, b := range dx.Blocks {
		if b.Para != nil {
			texts = append(texts, b.Para.Text)
		}
	}
	want := []string{
		"插入文本移到此", // del/moveFrom 剔除，ins/moveTo 穿透
		"保留段",
		"", // 文本框宿主段落无文字
		"", // 框内整段删除仅余空段（投影层跳过）
		"框内保留",
	}
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Errorf("修订段落 = %q, 期望 %q", texts, want)
	}
	// 表格：删除行剔除；gridBefore 行前导 2 列；cellDel 格剔除。
	var tbl *Table
	for _, b := range dx.Blocks {
		if b.Table != nil {
			tbl = b.Table
		}
	}
	if tbl == nil {
		t.Fatal("表格缺失")
	}
	if len(tbl.Rows) != 2 {
		t.Fatalf("表格行数 = %d, 期望 2（删除行剔除）", len(tbl.Rows))
	}
	if tbl.Rows[0].GridBefore != 2 || len(tbl.Rows[0].Cells) != 1 || tbl.Rows[0].Cells[0].Text != "缩进格" {
		t.Errorf("gridBefore 行不符: %+v", tbl.Rows[0])
	}
	if len(tbl.Rows[1].Cells) != 1 || tbl.Rows[1].Cells[0].Text != "格内保留" {
		t.Errorf("cellDel 格应剔除: %+v", tbl.Rows[1].Cells)
	}
}

// 文本框（w:txbxContent）的段落是独立文本块，不并入宿主段落（并入会
// 把各段文字粘连，POI shapes-with-text.docx）；mc:AlternateContent 的
// Choice 与 Fallback 是同一文本框的两种载体，只收一份；只有 w:drawing
// 而无 Fallback 的文本框同样要收到；格内文本框并入单元格文本。
func TestTextBoxParagraphs(t *testing.T) {
	const body = `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
<w:p><w:r><w:t>宿主段落</w:t></w:r><w:r><mc:AlternateContent><mc:Choice Requires="wps"><w:drawing><wps:txbx><w:txbxContent>
<w:p><w:r><w:t>文本框一</w:t></w:r></w:p><w:p><w:r><w:t>文本框二</w:t></w:r></w:p>
</w:txbxContent></wps:txbx></w:drawing></mc:Choice><mc:Fallback><w:pict><v:textbox><w:txbxContent>
<w:p><w:r><w:t>文本框一</w:t></w:r></w:p><w:p><w:r><w:t>文本框二</w:t></w:r></w:p>
</w:txbxContent></v:textbox></w:pict></mc:Fallback></mc:AlternateContent></w:r></w:p>
<w:p><w:r><w:drawing><wps:txbx><w:txbxContent><w:p><w:r><w:t>仅 drawing 的文本框</w:t></w:r></w:p></w:txbxContent></wps:txbx></w:drawing></w:r></w:p>
<w:tbl><w:tr><w:tc><w:p><w:r><w:t>格内</w:t></w:r><w:pict><v:textbox><w:txbxContent><w:p><w:r><w:t>格内文本框</w:t></w:r></w:p></w:txbxContent></v:textbox></w:pict></w:r></w:p></w:tc></w:tr></w:tbl>
</w:body></w:document>`
	dx, _, err := Read(buildDocx(t, map[string]string{
		"_rels/.rels":       relsXML,
		"word/document.xml": body,
	}))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	var texts []string
	var cell string
	for _, b := range dx.Blocks {
		switch {
		case b.Para != nil:
			texts = append(texts, b.Para.Text)
		case b.Table != nil:
			cell = b.Table.Rows[0].Cells[0].Text
		}
	}
	// 第三个宿主段落自身无文字，是空块（与仅含图片的段落同，后端跳过）。
	want := []string{"宿主段落", "文本框一", "文本框二", "", "仅 drawing 的文本框"}
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Errorf("段落块 = %q, 期望 %q", texts, want)
	}
	if cell != "格内\n格内文本框" {
		t.Errorf("格内文本框 = %q, 期望宿主段落与文本框段落换行分隔", cell)
	}
}
