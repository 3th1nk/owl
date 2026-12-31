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

// buildXlsx builds a minimal XLSX package byte stream.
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

// Base package: two sheets + sharedStrings + styles (custom date format 164 and built-in 14).
const mainSheetXML = `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
<row r="2"><c r="A2"><v>42</v></c><c r="B2" s="1"><v>45292</v></c><c r="C2"><f>A1*2</f><v>84</v></c></row>
<row r="4"><c r="A4" t="b"><v>1</v></c><c r="C4" t="e"><v>#DIV/0!</v></c></row>
</sheetData><mergeCells count="1"><mergeCell ref="A5:A6"/></mergeCells></worksheet>`

const secondSheetXML = `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row r="1"><c t="inlineStr"><is><t>Inline text</t></is></c><c t="str"><v>Formula text</v></c></row>
<row><c><v>1.5</v></c><c><v>-3</v></c></row>
</sheetData></worksheet>`

func testWorkbook(t *testing.T, workbookExtra string) (*ooxml.Package, *Workbook) {
	t.Helper()
	data := buildXlsx(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml": `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" ` + workbookExtra + `><sheets>
<sheet name="Sales" sheetId="1" r:id="rS1" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"/>
<sheet name="Notes" sheetId="2" r:id="rS2" state="hidden" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"/>
</sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rS2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/></Relationships>`,
		"xl/sharedStrings.xml":       `<?xml version="1.0"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Product</t></si><si><r><rPr><rFont val="Arial"/><sz val="12"/><b/></rPr><t>Rich</t></r><r><t>Text</t></r><rPh t="pīn"/></si></sst>`,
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
		t.Fatalf("sheet count = %d, want 2", len(wb.Sheets))
	}
	if wb.Sheets[0].Name != "Sales" || wb.Sheets[0].Path != "xl/worksheets/sheet1.xml" {
		t.Errorf("sheet1 mismatch: %+v", wb.Sheets[0])
	}
	if wb.Sheets[1].State != "hidden" {
		t.Errorf("sheet2 state mismatch: %+v", wb.Sheets[1])
	}
	if wb.Date1904 {
		t.Error("default epoch should be 1900")
	}
}

func TestSharedStringsRichText(t *testing.T) {
	p, _ := testWorkbook(t, `xmlns=""`)
	shared := SharedStrings(p)
	if len(shared) != 2 {
		t.Fatalf("sharedStrings entries = %d, want 2", len(shared))
	}
	if shared[0].Text != "Product" || shared[0].Runs != nil {
		t.Errorf("plain entry = %+v", shared[0])
	}
	if shared[1].Text != "RichText" {
		t.Errorf("rich text concatenation = %q, want \"RichText\" (phonetic run excluded)", shared[1].Text)
	}
	runs := shared[1].Runs
	if len(runs) != 2 {
		t.Fatalf("rich runs = %+v, want 2", runs)
	}
	if runs[0].Start != 0 || runs[0].Font == nil || runs[0].Font.Name != "Arial" || runs[0].Font.Size != 12 || !runs[0].Font.Bold {
		t.Errorf("run[0] = %+v", runs[0])
	}
	if runs[1].Start != 4 || runs[1].Font != nil {
		t.Errorf("run[1] = %+v, want start 4 and no font", runs[1])
	}
}

func TestReadSheetCells(t *testing.T) {
	p, wb := testWorkbook(t, `xmlns=""`)
	shared := SharedStrings(p)
	styles := ParseStyles(mustPartForTest(p, "xl/styles.xml"), wb.Date1904)

	sh, err := ReadSheet(nil, p, wb.Sheets[0], shared, styles)
	if err != nil {
		t.Fatalf("ReadSheet: %v", err)
	}
	if len(sh.Rows) != 3 {
		t.Fatalf("row count = %d, want 3 (sparse rows not padded)", len(sh.Rows))
	}
	// Row 1: shared strings.
	if sh.Rows[0].Cells[0].Text != "Product" || sh.Rows[0].Cells[1].Text != "RichText" {
		t.Errorf("header row mismatch: %+v", sh.Rows[0].Cells)
	}
	// Row 2: integer, built-in date format 14 (style s=1 -> cellXfs[1] -> custom date 164), formula cache.
	if sh.Rows[1].Cells[0].Text != "42" {
		t.Errorf("number = %q", sh.Rows[1].Cells[0].Text)
	}
	if sh.Rows[1].Cells[1].Text != "2024-01-01" {
		t.Errorf("date = %q, want 2024-01-01 (serial 45292, custom format 164)", sh.Rows[1].Cells[1].Text)
	}
	c := sh.Rows[1].Cells[2]
	if c.Formula != "A1*2" || c.Text != "84" {
		t.Errorf("formula cache mismatch: %+v", c)
	}
	// Row 4: boolean, error; B4 is missing, sparse columns are filled in by the projection layer.
	if sh.Rows[2].Cells[0].Text != "true" || sh.Rows[2].Cells[1].Text != "#DIV/0!" {
		t.Errorf("boolean/error mismatch: %+v", sh.Rows[2].Cells)
	}
	if sh.Merges == nil || sh.Merges[0] != "A5:A6" {
		t.Errorf("merge range mismatch: %v", sh.Merges)
	}
}

func TestReadSheetNumberFormats(t *testing.T) {
	p, wb := testWorkbook(t, `xmlns=""`)
	shared := SharedStrings(p)
	styles := ParseStyles(mustPartForTest(p, "xl/styles.xml"), wb.Date1904)

	sh, err := ReadSheet(nil, p, wb.Sheets[1], shared, styles)
	if err != nil {
		t.Fatalf("ReadSheet: %v", err)
	}
	// Row 1: inline and formula string results; row 2 has no r attribute so columns are inferred sequentially and the row number increments by default.
	if sh.Rows[0].Cells[0].Text != "Inline text" || sh.Rows[0].Cells[1].Text != "Formula text" {
		t.Errorf("inline/str mismatch: %+v", sh.Rows[0].Cells)
	}
	if len(sh.Rows[1].Cells) != 2 || sh.Rows[1].Cells[0].Text != "1.5" || sh.Rows[1].Cells[1].Text != "-3" {
		t.Errorf("numeric row mismatch: %+v", sh.Rows[1].Cells)
	}
	if sh.Rows[1].Index != 2 {
		t.Errorf("default row index should be 2, got %d", sh.Rows[1].Index)
	}
}

func TestDate1904AndBuiltinFmt(t *testing.T) {
	// date1904 workbook: serial 0 = 1904-01-01, so 44927 days later is 2027-01-02.
	if got := serialToText(44927, true); got != "2027-01-02" {
		t.Errorf("1904 epoch serial 44927 = %q, want 2027-01-02", got)
	}
	if got := serialToText(0, true); got != "1904-01-01" {
		t.Errorf("1904 epoch serial 0 = %q, want 1904-01-01", got)
	}
	if got := serialToText(45292, false); got != "2024-01-01" {
		t.Errorf("1900 epoch serial 45292 = %q, want 2024-01-01", got)
	}
	if got := serialToText(60, false); got != "1900-02-28" {
		t.Errorf("fictitious day serial 60 should map to 1900-02-28, got %q", got)
	}
	if got := serialToText(45292.5, false); got != "2024-01-01 12:00:00" {
		t.Errorf("serial with time = %q", got)
	}
	if !builtinDateFmt(14) || !builtinDateFmt(47) || builtinDateFmt(13) || builtinDateFmt(49) {
		t.Error("built-in date ID detection mismatch")
	}
}

// Correctness with many formula cells (locks Formula/Text/column after the
// formula buffer became a ReadSheet local).
//
// Background: Cell used to embed strings.Builder by value (the formula buffer).
// Copying cell into the row slice put a copy with a self-pointer into the heap
// pointing at a stack variable; after GC shrinks the goroutine stack the old
// stack is freed, those pointers become bad pointers, and the next GC mark
// hits an unrecoverable fatal error. POI's 51710 /
// StructuredRefs-lots-with-lookups / dataValidationTableRange crash reliably
// in the CLI process under go1.27. **This test cannot reproduce that crash**
// (verified: lowering the GC threshold, GOGC=1, disabling inlining and
// optimization all fail to trigger it -- it depends on the relative timing of
// stack growth and GC shrinking, unreachable from an in-process test); the
// real guard is tools/ooxml-baseline.py running the CLI over corpora, and
// vet's copylocks does not report this.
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

	sh, err := ReadSheet(nil, p, wb.Sheets[0], nil, nil)
	if err != nil {
		t.Fatalf("ReadSheet: %v", err)
	}
	if len(sh.Rows) != rows {
		t.Fatalf("row count = %d, want %d", len(sh.Rows), rows)
	}
	first := sh.Rows[0].Cells[0]
	if first.Col != 1 || first.Formula != "SUM(A1:B1)" || first.Text != "1" {
		t.Errorf("first cell mismatch: %+v", first)
	}
	last := sh.Rows[rows-1].Cells[cols-1]
	if last.Col != cols || last.Formula != fmt.Sprintf("SUM(A%d:B%d)", rows, rows) || last.Text != strconv.Itoa(rows*cols) {
		t.Errorf("last cell mismatch: %+v", last)
	}
}

// mustPartForTest reads a part for tests.
func mustPartForTest(p *ooxml.Package, name string) []byte {
	data, err := p.Part(name)
	if err != nil {
		return nil
	}
	return data
}

// TestReadSheetInlineRichRuns verifies that an inline string (t="inlineStr")
// carries its formatting runs with rune offsets into the cell text.
func TestReadSheetInlineRichRuns(t *testing.T) {
	const ns = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	sheet := `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1">` +
		`<c r="A1" t="inlineStr"><is><r><rPr><i/><sz val="9"/></rPr><t>Inline</t></r><r><t> rich</t></r></is></c>` +
		`</row></sheetData></worksheet>`
	p, err := ooxml.Open(buildXlsx(t, map[string]string{
		"_rels/.rels":                `<?xml version="1.0"?><Relationships xmlns="` + ns + `"><Relationship Id="r1" Type="` + ns + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml":        `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml":            `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheets><sheet name="S" sheetId="1" r:id="rS1" xmlns:r="` + ns + `"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="` + ns + `"><Relationship Id="rS1" Type="` + ns + `/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml":   sheet,
	}), ooxml.DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	wb, err := Read(p)
	if err != nil {
		t.Fatalf("Read workbook: %v", err)
	}
	sh, err := ReadSheet(nil, p, wb.Sheets[0], nil, nil)
	if err != nil {
		t.Fatalf("ReadSheet: %v", err)
	}
	c := sh.Rows[0].Cells[0]
	if c.Text != "Inline rich" {
		t.Errorf("inline text = %q", c.Text)
	}
	if len(c.Runs) != 2 {
		t.Fatalf("inline runs = %+v, want 2", c.Runs)
	}
	if c.Runs[0].Start != 0 || c.Runs[0].Font == nil || !c.Runs[0].Font.Italic || c.Runs[0].Font.Size != 9 {
		t.Errorf("run[0] = %+v", c.Runs[0])
	}
	if c.Runs[1].Start != 6 || c.Runs[1].Font != nil {
		t.Errorf("run[1] = %+v, want start 6 and no font", c.Runs[1])
	}
}

// TestReadCommentsAuthor: the comment author attribute lands in Comment.Author.
func TestReadCommentsAuthor(t *testing.T) {
	const ns = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	p, err := ooxml.Open(buildXlsx(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="` + ns + `"><Relationship Id="r1" Type="` + ns + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml":     `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"/>`,
		"xl/comments1.xml":    `<?xml version="1.0"?><comments xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><commentList><comment ref="B2" author="Alice"><r><t>Note text</t></r></comment><comment ref="C3"><r><t>No author</t></r></comment></commentList></comments>`,
	}), ooxml.DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	comments := ReadComments(p, "xl/comments1.xml")
	if len(comments) != 2 {
		t.Fatalf("comments = %+v, want 2", comments)
	}
	if comments[0].Ref != "B2" || comments[0].Text != "Note text" || comments[0].Author != "Alice" {
		t.Errorf("comment[0] = %+v", comments[0])
	}
	if comments[1].Author != "" {
		t.Errorf("comment[1] author = %q, want empty", comments[1].Author)
	}
}
