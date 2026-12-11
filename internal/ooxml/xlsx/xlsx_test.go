package xlsx

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/ooxml"
)

// buildXlsx 构造一个最小 XLSX 包字节流。
func buildXlsx(t *testing.T, entries map[string]string) []byte {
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
	return buf.Bytes()
}

// 基础包：双 sheet + sharedStrings + styles（含自定义日期格式 164 与内置 14）。
const mainSheetXML = `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
<row r="2"><c r="A2"><v>42</v></c><c r="B2" s="1"><v>45292</v></c><c r="C2"><f>A1*2</f><v>84</v></c></row>
<row r="4"><c r="A4" t="b"><v>1</v></c><c r="C4" t="e"><v>#DIV/0!</v></c></row>
</sheetData><mergeCells count="1"><mergeCell ref="A5:A6"/></mergeCells></worksheet>`

const secondSheetXML = `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row r="1"><c t="inlineStr"><is><t>直接文本</t></is></c><c t="str"><v>公式文本</v></c></row>
<row><c><v>1.5</v></c><c><v>-3</v></c></row>
</sheetData></worksheet>`

func testWorkbook(t *testing.T, workbookExtra string) (*ooxml.Package, *Workbook) {
	t.Helper()
	data := buildXlsx(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml": `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` + workbookExtra + `><sheets>
<sheet name="销售" sheetId="1" r:id="rS1" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"/>
<sheet name="备注" sheetId="2" r:id="rS2" state="hidden" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"/>
</sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rS2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<?xml version="1.0"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>品名</t></si><si><r><t>富文</t></r><r><t>本串</t></r><rPh t="pīn"/></si></sst>`,
		"xl/styles.xml":              `<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><numFmts><numFmt numFmtId="164" formatCode="yyyy-mm-dd"/></numFmts><cellStyleXfs><xf numFmtId="0"/></cellStyleXfs><cellXfs><xf numFmtId="0"/><xf numFmtId="164"/><xf numFmtId="14"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml":   mainSheetXML,
		"xl/worksheets/sheet2.xml":   secondSheetXML,
	})
	p, err := ooxml.Open(data, ooxml.DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	wb, err := Read(p)
	if err != nil {
		t.Fatalf("Read workbook: %v", err)
	}
	return p, wb
}

func TestReadWorkbook(t *testing.T) {
	_, wb := testWorkbook(t, `xmlns=""`)
	if len(wb.Sheets) != 2 {
		t.Fatalf("sheet 数 = %d, 期望 2", len(wb.Sheets))
	}
	if wb.Sheets[0].Name != "销售" || wb.Sheets[0].Path != "xl/worksheets/sheet1.xml" {
		t.Errorf("sheet1 不符: %+v", wb.Sheets[0])
	}
	if wb.Sheets[1].State != "hidden" {
		t.Errorf("sheet2 状态不符: %+v", wb.Sheets[1])
	}
	if wb.Date1904 {
		t.Error("默认应为 1900 纪元")
	}
}

func TestSharedStringsRichText(t *testing.T) {
	p, _ := testWorkbook(t, `xmlns=""`)
	shared := SharedStrings(p)
	if len(shared) != 2 {
		t.Fatalf("sharedStrings 条目数 = %d, 期望 2", len(shared))
	}
	if shared[0] != "品名" {
		t.Errorf("简单条目 = %q", shared[0])
	}
	if shared[1] != "富文本串" {
		t.Errorf("富文本拼接 = %q, 期望 \"富文本串\"（注音不混入）", shared[1])
	}
}

func TestReadSheetCells(t *testing.T) {
	p, wb := testWorkbook(t, `xmlns=""`)
	shared := SharedStrings(p)
	styles := ParseStyles(mustPartForTest(p, "xl/styles.xml"), wb.Date1904)

	sh, err := ReadSheet(p, wb.Sheets[0], shared, styles)
	if err != nil {
		t.Fatalf("ReadSheet: %v", err)
	}
	if len(sh.Rows) != 3 {
		t.Fatalf("行数 = %d, 期望 3（稀疏行不补齐）", len(sh.Rows))
	}
	// 行 1：shared 文本。
	if sh.Rows[0].Cells[0].Text != "品名" || sh.Rows[0].Cells[1].Text != "富文本串" {
		t.Errorf("表头行不符: %+v", sh.Rows[0].Cells)
	}
	// 行 2：整数、内置日期格式 14（样式 s=1 → cellXfs[1] → 164 自定义日期）、公式缓存。
	if sh.Rows[1].Cells[0].Text != "42" {
		t.Errorf("数字 = %q", sh.Rows[1].Cells[0].Text)
	}
	if sh.Rows[1].Cells[1].Text != "2024-01-01" {
		t.Errorf("日期 = %q, 期望 2024-01-01（序列 45292、自定义格式 164）", sh.Rows[1].Cells[1].Text)
	}
	c := sh.Rows[1].Cells[2]
	if c.Formula != "A1*2" || c.Text != "84" {
		t.Errorf("公式缓存不符: %+v", c)
	}
	// 行 4：布尔、错误；B4 缺失，稀疏列在投影层补齐。
	if sh.Rows[2].Cells[0].Text != "true" || sh.Rows[2].Cells[1].Text != "#DIV/0!" {
		t.Errorf("布尔/错误不符: %+v", sh.Rows[2].Cells)
	}
	if sh.Merges == nil || sh.Merges[0] != "A5:A6" {
		t.Errorf("合并区域不符: %v", sh.Merges)
	}
}

func TestReadSheetNumberFormats(t *testing.T) {
	p, wb := testWorkbook(t, `xmlns=""`)
	shared := SharedStrings(p)
	styles := ParseStyles(mustPartForTest(p, "xl/styles.xml"), wb.Date1904)

	sh, err := ReadSheet(p, wb.Sheets[1], shared, styles)
	if err != nil {
		t.Fatalf("ReadSheet: %v", err)
	}
	// 行 1：inline 与公式文本结果；行 2 无 r 属性按顺序推断，行号缺省递增。
	if sh.Rows[0].Cells[0].Text != "直接文本" || sh.Rows[0].Cells[1].Text != "公式文本" {
		t.Errorf("inline/str 不符: %+v", sh.Rows[0].Cells)
	}
	if len(sh.Rows[1].Cells) != 2 || sh.Rows[1].Cells[0].Text != "1.5" || sh.Rows[1].Cells[1].Text != "-3" {
		t.Errorf("数值行不符: %+v", sh.Rows[1].Cells)
	}
	if sh.Rows[1].Index != 2 {
		t.Errorf("缺省行号应为 2, 得到 %d", sh.Rows[1].Index)
	}
}

func TestDate1904AndBuiltinFmt(t *testing.T) {
	// date1904 工作簿：序列 0 = 1904-01-01，故 44927 天后为 2027-01-02。
	if got := serialToText(44927, true); got != "2027-01-02" {
		t.Errorf("1904 纪元序列 44927 = %q, 期望 2027-01-02", got)
	}
	if got := serialToText(0, true); got != "1904-01-01" {
		t.Errorf("1904 纪元序列 0 = %q, 期望 1904-01-01", got)
	}
	if got := serialToText(45292, false); got != "2024-01-01" {
		t.Errorf("1900 纪元序列 45292 = %q, 期望 2024-01-01", got)
	}
	if got := serialToText(60, false); got != "1900-02-28" {
		t.Errorf("虚构日序列 60 应映射 1900-02-28, 得到 %q", got)
	}
	if got := serialToText(45292.5, false); got != "2024-01-01 12:00:00" {
		t.Errorf("含时间序列 = %q", got)
	}
	if !builtinDateFmt(14) || !builtinDateFmt(47) || builtinDateFmt(13) || builtinDateFmt(49) {
		t.Error("内置日期编号判定不符")
	}
	if !customDateFmt(`yyyy"年"m"月"`) || customDateFmt(`#,##0.00`) || customDateFmt(`0.00%`) {
		t.Error("自定义格式判定不符")
	}
}

// 大量公式单元格的解析正确性（公式缓冲改为 ReadSheet 局部变量后锁定
// Formula/Text/列号）。
//
// 背景：Cell 曾按值内嵌 strings.Builder（公式缓冲），cell 整体拷入行切片
// 后，副本带着指向栈上原变量的自指针进堆；GC 收缩 goroutine 栈后旧栈
// 被释放，这些指针即成坏指针，下一轮 GC 标记 fatal error（不可恢复）。POI
// 的 51710 / StructuredRefs-lots-with-lookups / dataValidationTableRange 在
// go1.27 的 CLI 进程里稳定崩溃。**本测试复现不了那个崩溃**（已验证：压
// GC 阈值、GOGC=1、关闭内联、禁优化均不触发——它依赖栈增长与 GC 收缩的
// 相对时机，进程内测试摸不到）；真正的拦截面是经真实 CLI 跑语料的
// tools/ooxml-baseline.py，vet 的 copylocks 对此不报。
func TestReadSheetManyFormulaCells(t *testing.T) {
	const rows, cols = 400, 24
	var sheet strings.Builder
	sheet.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for r := 1; r <= rows; r++ {
		fmt.Fprintf(&sheet, `<row r="%d">`, r)
		for c := 0; c < cols; c++ {
			fmt.Fprintf(&sheet, `<c r="%c%d"><f>SUM(A%d:B%d)</f><v>%d</v></c>`, 'A'+c, r, r, r, r*(c+1))
		}
		sheet.WriteString(`</row>`)
	}
	sheet.WriteString(`</sheetData></worksheet>`)

	const ns = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	p, err := ooxml.Open(buildXlsx(t, map[string]string{
		"_rels/.rels":                `<?xml version="1.0"?><Relationships xmlns="` + ns + `"><Relationship Id="r1" Type="` + ns + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml":        `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml":            `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheets><sheet name="S" sheetId="1" r:id="rS1" xmlns:r="` + ns + `"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="` + ns + `"><Relationship Id="rS1" Type="` + ns + `/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml":   sheet.String(),
	}), ooxml.DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	wb, err := Read(p)
	if err != nil {
		t.Fatalf("Read workbook: %v", err)
	}

	sh, err := ReadSheet(p, wb.Sheets[0], nil, nil)
	if err != nil {
		t.Fatalf("ReadSheet: %v", err)
	}
	if len(sh.Rows) != rows {
		t.Fatalf("行数 = %d, 期望 %d", len(sh.Rows), rows)
	}
	first := sh.Rows[0].Cells[0]
	if first.Col != 1 || first.Formula != "SUM(A1:B1)" || first.Text != "1" {
		t.Errorf("首格不符: %+v", first)
	}
	last := sh.Rows[rows-1].Cells[cols-1]
	if last.Col != cols || last.Formula != fmt.Sprintf("SUM(A%d:B%d)", rows, rows) || last.Text != strconv.Itoa(rows*cols) {
		t.Errorf("末格不符: %+v", last)
	}
}

// mustPartForTest 供测试读取部件。
func mustPartForTest(p *ooxml.Package, name string) []byte {
	data, err := p.Part(name)
	if err != nil {
		return nil
	}
	return data
}
