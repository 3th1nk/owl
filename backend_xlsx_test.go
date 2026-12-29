package owl

import (
	"archive/zip"
	"bytes"
	"os"
	"strings"
	"testing"
)

// buildTestXlsx builds an XLSX byte stream for end-to-end tests.
func buildTestXlsx(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml": `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheets>
<sheet name="Sheet1" sheetId="1" r:id="rS1" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"/>
<sheet name="HiddenSheet" sheetId="2" r:id="rS2" state="hidden" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"/>
</sheets></workbook>`,
		"xl/sharedStrings.xml": `<?xml version="1.0"?><sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><si><t>Name</t></si><si><t>Quantity</t></si><si><t>Apple</t></si></sst>`,
		"xl/styles.xml":        `<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cellStyleXfs><xf numFmtId="0"/></cellStyleXfs><cellXfs><xf numFmtId="0"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="urn:r"><sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c></row>
<row r="2"><c r="A2" t="s"><v>2</v></c><c r="B2"><v>12</v></c><c r="C2"><f>B2*2</f><v>24</v></c></row>
<row r="3"><c r="A3" t="s"><v>2</v></c><c r="B3"><v>8</v></c></row>
</sheetData><mergeCells><mergeCell ref="A2:C2"/></mergeCells><hyperlinks><hyperlink ref="B1" r:id="rL1"/></hyperlinks></worksheet>`,
		"xl/worksheets/_rels/sheet1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rL1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com" TargetMode="External"/><Relationship Id="rCm1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments" Target="../comments1.xml"/></Relationships>`,
		"xl/comments1.xml":                    `<?xml version="1.0"?><comments xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><authors><author>Tester</author></authors><commentList><comment ref="A1" authorId="0"><text><r><t>Note this cell</t></r></text></comment></commentList></comments>`,
		"xl/_rels/workbook.xml.rels":          `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rS2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/><Relationship Id="rCm" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments" Target="comments1.xml"/></Relationships>`,
		"xl/worksheets/sheet2.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row r="1"><c r="A1" t="inlineStr"><is><t>Note text</t></is></c></row>
</sheetData></worksheet>`,
	}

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

func TestParseXLSXSheets(t *testing.T) {
	doc := parseSourceBytes(t, "sales.xlsx", buildTestXlsx(t))
	if doc.Format != FormatXLSX {
		t.Fatalf("format = %q, want xlsx", doc.Format)
	}

	root := doc.Node(doc.Root)
	if len(root.Children) != 2 {
		t.Fatalf("sheet count = %d, want 2", len(root.Children))
	}
	g1 := doc.Node(root.Children[0])
	if g1.Type != LabelGroup || g1.Group.Kind != GroupSheet || g1.Group.Label != "Sheet1" {
		t.Errorf("sheet container mismatch: %+v", g1.Group)
	}
	g2 := doc.Node(root.Children[1])
	if g2.Attrs["xlsx.state"] != "hidden" {
		t.Errorf("hidden sheet not marked: %+v", g2.Attrs)
	}

	// Sheet 1: data, merge and header.
	var table *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && doc.Node(n.Parent).Group.Label == "Sheet1" {
			table = n.Table
			return false
		}
		return true
	})
	if table == nil {
		t.Fatal("table for Sheet1 not found")
	}
	if table.Rows != 3 {
		t.Errorf("row count = %d, want 3", table.Rows)
	}
	if table.Cols != 3 {
		t.Errorf("column count = %d, want 3", table.Cols)
	}
	if table.Cells[0][0].Text != "Name" || !table.Cells[0][0].Header {
		t.Errorf("header mismatch: %+v", table.Cells[0])
	}
	// Merge A2:C2: A2 holds the value and span, B2/C2 are zeroed.
	if table.Cells[1][0].Text != "Apple" || table.Cells[1][0].ColSpan != 3 {
		t.Errorf("merged top-left cell mismatch: %+v", table.Cells[1][0])
	}
	if table.Cells[1][1].Text != "" || table.Cells[1][2].Text != "" {
		t.Errorf("merged covered cells should be empty: %+v", table.Cells[1])
	}
	if table.Cells[1][0].Header {
		t.Error("data row should not be a header")
	}
	// Formula cached value in C2? C2 is covered and zeroed by merge A2:C2, so the formula info is discarded with the coverage; top-left priority in a merged region is expected behavior.
	if table.Cells[2][1].Text != "8" {
		t.Errorf("data row mismatch: %+v", table.Cells[2])
	}
}

func TestParseXLSXSparseCellCoordinates(t *testing.T) {
	const ns = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	doc := parseSourceBytes(t, "sparse.xlsx", zipEntries(t, map[string]string{
		"_rels/.rels":                `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="` + ns + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml":        `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml":            `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="` + ns + `"><sheets><sheet name="Sparse" sheetId="1" r:id="rS1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="` + ns + `/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/styles.xml":              `<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cellXfs><xf numFmtId="0"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml":   `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="2"><c r="B2" t="inlineStr"><is><t>second-column</t></is></c><c r="E2" t="inlineStr"><is><t>fifth-column</t></is></c></row><row r="5"><c r="D5" t="inlineStr"><is><t>fourth-column</t></is></c></row></sheetData></worksheet>`,
	}))

	var table *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			table = n.Table
			return false
		}
		return true
	})
	// Cells sit at their worksheet column (leading gaps become empty cells),
	// with the source position kept explicit when the row deviates from the
	// dense projection.
	if table == nil || len(table.Cells) != 2 || len(table.Cells[0]) < 5 || len(table.Cells[1]) < 4 {
		t.Fatalf("table = %#v, want two sparse source rows", table)
	}
	want := []struct {
		text   string
		row    int
		column int
		slot   int
	}{
		{text: "second-column", row: 2, column: 2, slot: 1},
		{text: "fifth-column", row: 2, column: 5, slot: 4},
		{text: "fourth-column", row: 5, column: 4, slot: 3},
	}
	got := []Cell{table.Cells[0][1], table.Cells[0][4], table.Cells[1][3]}
	for i, expected := range want {
		cell := got[i]
		if cell.Text != expected.text || cell.Row != expected.row || cell.Column != expected.column {
			t.Errorf("cell %d at slot %d = %+v, want text %q at %d,%d", i, expected.slot, cell, expected.text, expected.row, expected.column)
		}
	}
}

func TestParseXLSXHyperlinkAndComments(t *testing.T) {
	doc := parseSourceBytes(t, "sales.xlsx", buildTestXlsx(t))
	// Hyperlink: B1's link (merge A2:C2 does not affect B1).
	var linkCell *Cell
	var notes int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && doc.Node(n.Parent).Group.Label == "Sheet1" {
			for _, row := range n.Table.Cells {
				for _, c := range row {
					if len(c.Links) == 1 && c.Links[0] == "https://example.com" {
						linkCell = &c
					}
				}
			}
		}
		if n.Layer == LayerNotes && n.Attrs["xlsx.part"] == "comment" {
			notes++
		}
		return true
	})
	if linkCell == nil {
		t.Error("hyperlink not recorded in cell Attrs")
	}
	if notes != 1 {
		t.Errorf("comment count = %d, want 1", notes)
	}
	// The comment author (authorId 0 -> "Tester") lands on the note node.
	var author any
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerNotes && n.Attrs["xlsx.part"] == "comment" {
			author = n.Attrs["xlsx.author"]
			return false
		}
		return true
	})
	if author != "Tester" {
		t.Errorf("comment author attr = %v, want Tester", author)
	}
}

func TestParseXLSXTextExport(t *testing.T) {
	doc := parseSourceBytes(t, "sales.xlsx", buildTestXlsx(t))
	out := Text(doc)
	for _, want := range []string{"Name", "Quantity", "Apple", "Note text"} {
		if !strings.Contains(out, want) {
			t.Errorf("plain text export missing %q:\n%s", want, out)
		}
	}
}

func TestXLSXJSONRoundTrip(t *testing.T) {
	doc := parseSourceBytes(t, "sales.xlsx", buildTestXlsx(t))
	data, err := MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	got, err := UnmarshalJSON(data)
	if err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if len(got.Nodes) != len(doc.Nodes) {
		t.Errorf("round-trip node count mismatch: %d vs %d", len(got.Nodes), len(doc.Nodes))
	}
}

// TestParseXLSXFontStyleAndTableParts end-to-end tests cell font styles
// (Cell.Style) and standalone table parts (tableParts / ListObject).
func TestParseXLSXFontStyleAndTableParts(t *testing.T) {
	data := buildZipGeneric(t, map[string]string{
		"_rels/.rels":                `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml":        `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml":            `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="urn:r"><sheets><sheet name="Details" sheetId="1" r:id="rS1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/styles.xml": `<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">
<fonts count="3">
  <font><sz val="11"/><name val="Calibri"/></font>
  <font><b/><sz val="14"/><name val="Arial"/></font>
  <font><b val="0"/><i/><sz val="10"/><name val="Times New Roman"/></font>
</fonts>
<cellStyleXfs><xf numFmtId="0" fontId="0"/></cellStyleXfs>
<cellXfs>
  <xf numFmtId="0" fontId="0"/>
  <xf numFmtId="0" fontId="1"/>
  <xf numFmtId="0" fontId="2"/>
</cellXfs>
</styleSheet>`,
		"xl/worksheets/sheet1.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="urn:r"><sheetData>
<row r="1"><c r="A1" s="1" t="inlineStr"><is><t>Quarterly Report</t></is></c></row>
<row r="3"><c r="A3" s="1" t="inlineStr"><is><t>Item</t></is></c><c r="B3" s="1" t="inlineStr"><is><t>Amount</t></is></c></row>
<row r="4"><c r="A4" s="2" t="inlineStr"><is><t>Service Fee</t></is></c><c r="B4" s="0"><v>500</v></c></row>
</sheetData><tableParts count="1"><tablePart r:id="rT1"/></tableParts></worksheet>`,
		"xl/worksheets/_rels/sheet1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rT1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/table" Target="../tables/table1.xml"/></Relationships>`,
		"xl/tables/table1.xml": `<?xml version="1.0"?><table xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" id="1" name="Table1" displayName="SalesTable" ref="A3:B4" headerRowCount="1" totalsRowCount="0">
<tableColumns count="2"><tableColumn id="1" name="Item"/><tableColumn id="2" name="Amount"/></tableColumns>
</table>`,
	})

	doc := parseSourceBytes(t, "styles.xlsx", data)
	var tblNode *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tblNode = n
			return false
		}
		return true
	})
	if tblNode == nil || tblNode.Table == nil {
		t.Fatal("table node missing")
	}
	td := tblNode.Table
	// A1 (s=1): Arial 14pt Bold
	s0 := td.Cells[0][0].Style
	if s0 == nil || s0.FontName != "Arial" || s0.FontSize != 14 || !s0.Bold || s0.Italic {
		t.Errorf("A1 style mismatch: %+v", s0)
	}
	// A4 (s=2, sparse row at td.Cells[2][0]): Times New Roman 10pt Italic (b val="0" is false)
	s2 := td.Cells[2][0].Style
	if s2 == nil || s2.FontName != "Times New Roman" || s2.FontSize != 10 || s2.Bold || !s2.Italic {
		t.Errorf("A4 style mismatch: %+v", s2)
	}
	// B4 (s=0): Calibri 11pt Normal
	s3 := td.Cells[2][1].Style
	if s3 == nil || s3.FontName != "Calibri" || s3.FontSize != 11 || s3.Bold || s3.Italic {
		t.Errorf("B4 style mismatch: %+v", s3)
	}
	// Standalone table part: row 3 (td.Cells[1]) is marked as a header row due to A3:B4 headerRowCount=1.
	if !td.Cells[1][0].Header || !td.Cells[1][1].Header {
		t.Errorf("standalone table part header row not marked: %+v", td.Cells[1])
	}
	if td.Cells[2][0].Header {
		t.Errorf("data row should not be marked as header: %+v", td.Cells[2])
	}
	// Metadata attachment + JSON round-trip.
	rawTables, ok := tblNode.Attrs["xlsx.tables"].([]map[string]any)
	if !ok || len(rawTables) != 1 || rawTables[0]["name"] != "Table1" || rawTables[0]["ref"] != "A3:B4" {
		t.Fatalf("xlsx.tables metadata mismatch: %#v", tblNode.Attrs["xlsx.tables"])
	}
	if _, err := MarshalJSON(doc); err != nil {
		t.Fatalf("MarshalJSON failed: %v", err)
	}
}

// TestXLSXNumberFormats renders numbers per the style number format (display-text
// convention); scaled or rounded raw values remain in Cell.Value; dates/times
// stay ISO; a first row of data is not misclassified as a header due to display
// text such as "6.2%".
func TestXLSXNumberFormats(t *testing.T) {
	const ns = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	doc := parseSourceBytes(t, "budget.xlsx", zipEntries(t, map[string]string{
		"_rels/.rels":                `<?xml version="1.0"?><Relationships xmlns="` + ns + `"><Relationship Id="r1" Type="` + ns + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml":        `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml":            `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheets><sheet name="S" sheetId="1" r:id="rS1" xmlns:r="` + ns + `"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="` + ns + `"><Relationship Id="rS1" Type="` + ns + `/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/styles.xml": `<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><numFmts><numFmt numFmtId="164" formatCode="0.0%"/><numFmt numFmtId="165" formatCode="&quot;$&quot;#,##0.00"/></numFmts><cellXfs>` +
			`<xf numFmtId="0"/><xf numFmtId="164"/><xf numFmtId="165"/><xf numFmtId="2"/><xf numFmtId="22"/><xf numFmtId="20"/></cellXfs></styleSheet>`,
		"xl/worksheets/sheet1.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
			`<row r="1"><c r="A1" s="1"><v>0.0617</v></c><c r="B1" s="2"><v>1234.5</v></c><c r="C1"><v>7</v></c></row>` +
			`<row r="2"><c r="A2" s="3"><v>12.344</v></c><c r="B2" s="4"><v>45292.520833333</v></c><c r="C2" s="5"><v>0.5625</v></c><c r="D2"><v>2.5</v></c></row>` +
			`</sheetData></worksheet>`,
	}))

	var table *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			table = n.Table
			return false
		}
		return true
	})
	if table == nil || table.Rows != 2 {
		t.Fatalf("table mismatch: %+v", table)
	}
	wantText := [][]string{
		{"6.2%", "$1,234.50", "7"},
		{"12.344", "2024-01-01 12:30:00", "13:30:00", "2.5"},
	}
	wantRaw := [][]string{
		{"0.0617", "1234.5", ""},
		{"", "", "", ""},
	}
	for r := range wantText {
		for c := range wantText[r] {
			cell := table.Cells[r][c]
			if cell.Text != wantText[r][c] {
				t.Errorf("cell (%d,%d) = %q, want %q", r, c, cell.Text, wantText[r][c])
			}
			if cell.Value != wantRaw[r][c] {
				t.Errorf("cell (%d,%d) Value = %q, want %q", r, c, cell.Value, wantRaw[r][c])
			}
			if cell.Header {
				t.Errorf("first row is data; cell (%d,%d) should not be marked as header", r, c)
			}
		}
	}
	if out := Text(doc); !strings.Contains(out, "6.2%") || !strings.Contains(out, "$1,234.50") {
		t.Errorf("plain text export missing formatted values:\n%s", out)
	}
}

// zipEntries packs the part-name-to-content map into a zip byte stream.
func zipEntries(t *testing.T, entries map[string]string) []byte {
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

// TestSampleXLSAlign: a LibreOffice-written XLS with centered/right/justified
// cells projects the horizontal alignment into Cell.Style.Align (the XF
// alignment field sits in byte 6 of the BIFF8 XF record).
func TestSampleXLSAlign(t *testing.T) {
	raw, err := os.ReadFile("testdata/xls/sample-xls-align.xls")
	if err != nil {
		t.Skipf("sample unavailable: %v", err)
	}
	doc, err := Parse(t.Context(), NewSource("sample-xls-align.xls", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var tbl *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && tbl == nil {
			tbl = n
		}
		return true
	})
	if tbl == nil || tbl.Table == nil || len(tbl.Table.Cells) == 0 || len(tbl.Table.Cells[0]) < 3 {
		t.Fatalf("sheet table not projected")
	}
	want := []string{AlignCenter, AlignRight, AlignJustify}
	for i, w := range want {
		c := tbl.Table.Cells[0][i]
		if c.Style == nil || c.Style.Align != w {
			t.Errorf("cell %d align = %+v, want %s", i, c.Style, w)
		}
	}
}

// TestSampleXLSRichText: a LibreOffice-written XLS whose A1 holds rich text
// ("Bold" bold, " plain " regular, "Italic" italic) projects the formatting
// runs into the cell attr xls.rich_runs (SST FormatRun entries; BIFF8 font
// indices skip index 4, so run fonts resolve one record earlier).
func TestSampleXLSRichText(t *testing.T) {
	raw, err := os.ReadFile("testdata/xls/sample-xls-richtext.xls")
	if err != nil {
		t.Skipf("sample unavailable: %v", err)
	}
	doc, err := Parse(t.Context(), NewSource("sample-xls-richtext.xls", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var tbl *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && tbl == nil {
			tbl = n
		}
		return true
	})
	if tbl == nil || tbl.Table == nil || len(tbl.Table.Cells) == 0 || len(tbl.Table.Cells[0]) < 2 {
		t.Fatalf("sheet table not projected")
	}
	rich, plain := tbl.Table.Cells[0][0], tbl.Table.Cells[0][1]
	if rich.Text != "Bold plain Italic" {
		t.Errorf("cell A1 text = %q", rich.Text)
	}
	runs, _ := rich.Attrs["xls.rich_runs"].([]map[string]any)
	if len(runs) != 3 {
		t.Fatalf("rich runs = %+v (attrs %+v)", runs, rich.Attrs)
	}
	want := []struct {
		start  int
		bold   bool
		italic bool
	}{{0, true, false}, {4, false, false}, {11, false, true}}
	for i, w := range want {
		r := runs[i]
		bold, _ := r["bold"].(bool)
		italic, _ := r["italic"].(bool)
		if r["start"] != w.start || bold != w.bold || italic != w.italic || r["font_name"] != "Arial" || r["font_size"] != float64(10) {
			t.Errorf("run %d = %+v, want start %d bold %v italic %v Arial 10", i, r, w.start, w.bold, w.italic)
		}
	}
	if plain.Text != "Plain cell" || plain.Attrs != nil {
		t.Errorf("cell B1 = %+v", plain)
	}
	if plain.Style == nil || plain.Style.Bold || plain.Style.Italic || plain.Style.FontName != "Arial" {
		t.Errorf("cell B1 style = %+v, want regular Arial", plain.Style)
	}
}

// TestSampleXLSXRichText: the same rich-text workbook as TestSampleXLSRichText
// in XLSX form projects the sharedStrings formatting runs into the cell attr
// xlsx.rich_runs (rPr rFont/sz/b/i), matching the XLS projection.
func TestSampleXLSXRichText(t *testing.T) {
	raw, err := os.ReadFile("testdata/xlsx/sample-xlsx-richtext.xlsx")
	if err != nil {
		t.Skipf("sample unavailable: %v", err)
	}
	doc, err := Parse(t.Context(), NewSource("sample-xlsx-richtext.xlsx", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	var tbl *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && tbl == nil {
			tbl = n
		}
		return true
	})
	if tbl == nil || tbl.Table == nil || len(tbl.Table.Cells) == 0 || len(tbl.Table.Cells[0]) < 2 {
		t.Fatalf("sheet table not projected")
	}
	rich, plain := tbl.Table.Cells[0][0], tbl.Table.Cells[0][1]
	if rich.Text != "Bold plain Italic" {
		t.Errorf("cell A1 text = %q", rich.Text)
	}
	runs, _ := rich.Attrs["xlsx.rich_runs"].([]map[string]any)
	if len(runs) != 3 {
		t.Fatalf("rich runs = %+v (attrs %+v)", runs, rich.Attrs)
	}
	want := []struct {
		start  int
		bold   bool
		italic bool
	}{{0, true, false}, {4, false, false}, {11, false, true}}
	for i, w := range want {
		r := runs[i]
		bold, _ := r["bold"].(bool)
		italic, _ := r["italic"].(bool)
		if r["start"] != w.start || bold != w.bold || italic != w.italic || r["font_name"] != "Arial" || r["font_size"] != float64(10) {
			t.Errorf("run %d = %+v, want start %d bold %v italic %v Arial 10", i, r, w.start, w.bold, w.italic)
		}
	}
	if plain.Text != "Plain cell" || plain.Attrs != nil {
		t.Errorf("cell B1 = %+v", plain)
	}
}

// TestParseXLSXMergesAfterEmptyRows: merged regions are worksheet coordinates
// while the dense table drops empty rows; merges must translate through the
// row mapping, and rows missing their leading (merged-over) cells keep column
// alignment instead of shifting left into the merge footprint.
func TestParseXLSXMergesAfterEmptyRows(t *testing.T) {
	const ns = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	doc := parseSourceBytes(t, "merged.xlsx", zipEntries(t, map[string]string{
		"_rels/.rels":                `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="` + ns + `/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml":        `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml":            `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="` + ns + `"><sheets><sheet name="M" sheetId="1" r:id="rS1"/></sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="` + ns + `/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`,
		"xl/styles.xml":              `<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cellXfs><xf numFmtId="0"/></cellXfs></styleSheet>`,
		// Row 2 is empty (dropped by the reader); A4:A5 merges the month cell,
		// and the writer omits A5 entirely.
		"xl/worksheets/sheet1.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>` +
			`<row r="1"><c r="A1" t="inlineStr"><is><t>Title</t></is></c><c r="B1" t="inlineStr"><is><t>Sub</t></is></c></row>` +
			`<row r="3"><c r="A3" t="inlineStr"><is><t>month</t></is></c><c r="B3" t="inlineStr"><is><t>channel</t></is></c></row>` +
			`<row r="4"><c r="A4" t="inlineStr"><is><t>2026-10</t></is></c><c r="B4" t="inlineStr"><is><t>natural</t></is></c></row>` +
			`<row r="5"><c r="B5" t="inlineStr"><is><t>campaign</t></is></c></row>` +
			`</sheetData><mergeCells count="2"><mergeCell ref="A1:B1"/><mergeCell ref="A4:A5"/></mergeCells></worksheet>`,
	}))

	var table *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			table = n.Table
			return false
		}
		return true
	})
	if table == nil || len(table.Cells) != 4 {
		t.Fatalf("table = %#v, want four table rows (title, header, two data rows)", table)
	}
	if got := table.Cells[0][0]; got.Text != "Title" || got.ColSpan != 2 {
		t.Errorf("title cell = %+v, want Title with colspan 2", got)
	}
	month := table.Cells[2][0]
	if month.Text != "2026-10" || month.RowSpan != 2 {
		t.Errorf("month cell = %+v, want 2026-10 with rowspan 2", month)
	}
	if got := table.Cells[3][1]; got.Text != "campaign" {
		t.Errorf("row-5 cell = %+v, want campaign at column B (not zeroed by the merge)", got)
	}
}
