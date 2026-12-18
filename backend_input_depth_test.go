package owl

// Input-side depth batch 2 tests: DOC inline/floating images, RTF nested tables,
// ODF charts (draw:object subdocument -> data table), PPT images and tables.

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

// TestSampleDOCImages DOC inline (Data/PICF) and floating (PlcfSpaMom/DggInfo)
// images: each emits 1 PNG media entry and a picture node.
func TestSampleDOCImages(t *testing.T) {
	for _, tc := range []struct{ name, kind string }{
		{"sample-doc-image-inline.doc", "inline"},
		{"sample-doc-image-float.doc", "float"},
	} {
		data, err := os.ReadFile("testdata/doc/" + tc.name)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		store := newMemStore()
		doc, err := Parse(t.Context(), NewSource(tc.name, bytes.NewReader(data)), WithResourceStore(store))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		pics := 0
		var gotBox *Rect
		Walk(doc, func(n *Node) bool {
			if n.Type == LabelPicture {
				pics++
				if len(n.Prov) > 0 {
					gotBox = n.Prov[0].BBox
				}
			}
			return true
		})
		if pics != 1 {
			t.Errorf("%s (%s) picture nodes = %d, want 1", tc.name, tc.kind, pics)
		}
		if tc.kind == "float" {
			// SPA rca (4502,283,5701,1002) twips + section margin (bx/by column
			// start/paragraph top: left 1134, top 567 twips approximate) -> pt:
			// x=281.8, y=42.5.
			if gotBox == nil {
				t.Errorf("%s: floating image missing Prov.BBox", tc.name)
			} else {
				want := Rect{X0: 281.8, Y0: 42.5, X1: 341.75, Y1: 78.45}
				near := func(a, b float64) bool {
					d := a - b
					return d > -1e-6 && d < 1e-6
				}
				if !near(gotBox.X0, want.X0) || !near(gotBox.Y0, want.Y0) ||
					!near(gotBox.X1, want.X1) || !near(gotBox.Y1, want.Y1) {
					t.Errorf("%s: floating image BBox = %+v, want %+v", tc.name, *gotBox, want)
				}
			}
		} else if gotBox != nil {
			t.Errorf("%s (%s) should not have Prov.BBox: %+v", tc.name, tc.kind, *gotBox)
		}
		if len(doc.Media) != 1 || doc.Media[0].MIMEType != "image/png" {
			t.Fatalf("%s (%s) Media = %+v", tc.name, tc.kind, doc.Media)
		}
		img := store.written["doc-img-0.png"]
		if !bytes.HasPrefix(img, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
			t.Errorf("%s (%s) image bytes not PNG: % x", tc.name, tc.kind, img)
		}
		txt := collectText(doc)
		for _, want := range []string{"before", "after", "outer1"} {
			if !strings.Contains(txt, want) {
				t.Errorf("%s (%s) text missing %q:\n%s", tc.name, tc.kind, want, txt)
			}
		}
	}
}

// TestSampleDOCNestedTable verifies DOC tableDepth recursively assembles nested tables inside cells.
func TestSampleDOCNestedTable(t *testing.T) {
	doc := parseFile(t, "testdata/doc/sample-doc-image-inline.doc")
	var outer, nested *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type != LabelTable || n.Table == nil {
			return true
		}
		for _, row := range n.Table.Cells {
			for _, c := range row {
				if len(c.NestedTables) > 0 {
					outer, nested = n.Table, c.NestedTables[0]
				}
			}
		}
		return true
	})
	if outer == nil || nested == nil {
		t.Fatalf("DOC nested table not found:\n%s", collectText(doc))
	}
	if nested.Rows != 2 || nested.Cols != 2 {
		t.Errorf("nested table grid = %dx%d, want 2x2", nested.Rows, nested.Cols)
	}
	var inner []string
	for _, row := range nested.Cells {
		for _, c := range row {
			inner = append(inner, c.Text)
		}
	}
	joined := strings.Join(inner, "|")
	for _, want := range []string{"inner A", "inner B", "inner C", "inner D"} {
		if !strings.Contains(joined, want) {
			t.Errorf("nested table missing %q: %q", want, joined)
		}
	}
	if outer.Rows != 2 || outer.Cols != 2 {
		t.Errorf("outer grid = %dx%d, want 2x2", outer.Rows, outer.Cols)
	}
	txt := collectText(doc)
	for _, want := range []string{"outer1", "r2c1", "r2c2"} {
		if !strings.Contains(txt, want) {
			t.Errorf("outer table text missing %q:\n%s", want, txt)
		}
	}
}

// TestSampleXLSBIFF5 verifies BIFF5 (Excel 5.0/95) version detection, code-page
// byte strings, FORMAT/FONT/XF, and LABEL/RK/NUMBER cell parsing.
func TestSampleXLSBIFF5(t *testing.T) {
	doc := parseFile(t, "testdata/xls/sample-xls-biff5.xls")
	if doc.Format != FormatXLS {
		t.Fatalf("Format = %q", doc.Format)
	}
	var tbl *TableData
	var sheetName string
	Walk(doc, func(n *Node) bool {
		if n.Group != nil && n.Group.Kind == GroupSheet {
			sheetName = n.Group.Label
		}
		if n.Type == LabelTable {
			tbl = n.Table
		}
		return true
	})
	if sheetName != "Sheet" {
		t.Errorf("sheet name = %q, want Sheet", sheetName)
	}
	if tbl == nil || tbl.Rows != 3 || tbl.Cols != 2 {
		t.Fatalf("grid = %+v", tbl)
	}
	want := [][]string{{"Title", ""}, {"café", "1234.5"}, {"42", "ok"}}
	for r := 0; r < 3; r++ {
		for c := 0; c < 2; c++ {
			if got := tbl.Cells[r][c].Text; got != want[r][c] {
				t.Errorf("BIFF5 cell[%d][%d] = %q, want %q", r, c, got, want[r][c])
			}
		}
	}
	if st := tbl.Cells[1][0].Style; st == nil || st.FontName != "Arial" {
		t.Errorf("BIFF5 font style = %+v, want Arial", st)
	}
}

// TestSampleRTFNestedTable verifies \itap deep nested tables land in the outer
// cell's Cell.NestedTables (2x2 inner table) with the outer grid and text intact.
func TestSampleRTFNestedTable(t *testing.T) {
	doc := parseFile(t, "testdata/rtf/sample-rtf-nested.rtf")
	var outer, nested *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type != LabelTable || n.Table == nil {
			return true
		}
		for _, row := range n.Table.Cells {
			for _, c := range row {
				if len(c.NestedTables) > 0 {
					outer, nested = n.Table, c.NestedTables[0]
				}
			}
		}
		return true
	})
	if outer == nil || nested == nil {
		t.Fatalf("nested table not found (outer or inner empty):\n%s", collectText(doc))
	}
	if nested.Rows != 2 || nested.Cols != 2 {
		t.Errorf("nested table grid = %dx%d, want 2x2", nested.Rows, nested.Cols)
	}
	var nestedText []string
	for _, row := range nested.Cells {
		for _, c := range row {
			nestedText = append(nestedText, c.Text)
		}
	}
	joined := strings.Join(nestedText, "|")
	for _, want := range []string{"inner A", "inner B", "inner C", "inner D"} {
		if !strings.Contains(joined, want) {
			t.Errorf("nested table missing %q: %q", want, joined)
		}
	}
	if outer.Rows != 2 || outer.Cols != 2 {
		t.Errorf("outer grid = %dx%d, want 2x2", outer.Rows, outer.Cols)
	}
	txt := collectText(doc)
	for _, want := range []string{"outer1", "r2c1", "r2c2"} {
		if !strings.Contains(txt, want) {
			t.Errorf("outer table text missing %q:\n%s", want, txt)
		}
	}
}

// TestParseODFChart verifies a draw:object chart subdocument crops a data table by the referenced range.
func TestParseODFChart(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink">
 <office:body><office:text>
  <text:p>Before</text:p>
  <draw:frame draw:name="Chart1"><draw:object xlink:href="Object 1/"/></draw:frame>
  <text:p>After</text:p>
 </office:text></office:body>
</office:document-content>`
	obj := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:chart="urn:oasis:names:tc:opendocument:xmlns:chart:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0">
 <office:body><office:chart><chart:chart chart:class="chart:bar">
  <chart:plot-area>
   <chart:series chart:values-cell-range-address="local-table.$B$2:$C$3" chart:label-cell-address="local-table.$A$2:$A$3"/>
  </chart:plot-area>
  <table:table table:name="local-table">
   <table:table-row><table:table-cell><text:p>Header</text:p></table:table-cell><table:table-cell><text:p>S1</text:p></table:table-cell><table:table-cell><text:p>S2</text:p></table:table-cell><table:table-cell><text:p>Extra</text:p></table:table-cell></table:table-row>
   <table:table-row><table:table-cell><text:p>Row1</text:p></table:table-cell><table:table-cell><text:p>1</text:p></table:table-cell><table:table-cell><text:p>2</text:p></table:table-cell><table:table-cell><text:p>X</text:p></table:table-cell></table:table-row>
   <table:table-row><table:table-cell><text:p>Row2</text:p></table:table-cell><table:table-cell><text:p>3</text:p></table:table-cell><table:table-cell><text:p>4</text:p></table:table-cell><table:table-cell><text:p>Y</text:p></table:table-cell></table:table-row>
  </table:table>
 </chart:chart></office:chart></office:body>
</office:document-content>`
	data := buildODFZipFiles(t, "application/vnd.oasis.opendocument.text", content, map[string][]byte{
		"Object 1/content.xml": []byte(obj),
	})
	doc, err := Parse(t.Context(), NewSource("chart.odt", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var chart *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && n.Attrs != nil && n.Attrs["odf.part"] == "chart" {
			chart = n
		}
		return true
	})
	if chart == nil || chart.Table == nil {
		t.Fatalf("no chart table node produced:\n%s", collectText(doc))
	}
	td := chart.Table
	if td.Rows != 2 || td.Cols != 3 {
		t.Fatalf("chart cropped grid = %dx%d, want 2x3", td.Rows, td.Cols)
	}
	var cells []string
	for _, row := range td.Cells {
		for _, c := range row {
			cells = append(cells, c.Text)
		}
	}
	joined := strings.Join(cells, "|")
	for _, want := range []string{"Row1", "Row2", "1", "2", "3", "4"} {
		if !strings.Contains(joined, want) {
			t.Errorf("chart table missing %q: %q", want, joined)
		}
	}
	for _, unwanted := range []string{"Header", "Extra", "X", "Y"} {
		if strings.Contains(joined, unwanted) {
			t.Errorf("chart table not cropped to referenced range, leftover %q: %q", unwanted, joined)
		}
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "Before") || !strings.Contains(txt, "After") {
		t.Errorf("text before/after chart lost:\n%s", txt)
	}
}

// TestSamplePPTTableImage verifies PPT shape-level images and fIsTable table recovery.
func TestSamplePPTTableImage(t *testing.T) {
	data, err := os.ReadFile("testdata/ppt/sample-ppt-table-image.ppt")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("sample.ppt", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var tbl *TableData
	pics := 0
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tbl = n.Table
		}
		if n.Type == LabelPicture {
			pics++
		}
		return true
	})
	if tbl == nil || tbl.Rows != 2 || tbl.Cols != 2 {
		t.Fatalf("PPT table = %+v", tbl)
	}
	want := [][]string{{"A1", "B1"}, {"A2", "B2"}}
	for r := 0; r < 2; r++ {
		for c := 0; c < 2; c++ {
			if got := tbl.Cells[r][c].Text; got != want[r][c] {
				t.Errorf("PPT table[%d][%d] = %q, want %q", r, c, got, want[r][c])
			}
		}
	}
	if pics != 1 || len(doc.Media) != 1 || doc.Media[0].MIMEType != "image/png" {
		t.Fatalf("PPT image: pics=%d media=%+v", pics, doc.Media)
	}
	if img := store.written["ppt-img-0.png"]; !bytes.HasPrefix(img, []byte{0x89, 'P', 'N', 'G'}) {
		t.Errorf("PPT image bytes not PNG: % x", img)
	}
	if !strings.Contains(collectText(doc), "Slide Title") {
		t.Errorf("PPT title text lost:\n%s", collectText(doc))
	}
}

// TestParseODSCellChart verifies a draw:object chart object inside an ODS cell
// is projected as a data table node (attached inside the sheet container).
func TestParseODSCellChart(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink">
 <office:body><office:spreadsheet>
  <table:table table:name="Sheet1">
   <table:table-row>
    <table:table-cell><text:p>A1</text:p><draw:frame draw:name="Chart1"><draw:object xlink:href="Object 1/"/></draw:frame></table:table-cell>
    <table:table-cell><text:p>B1</text:p></table:table-cell>
   </table:table-row>
  </table:table>
 </office:spreadsheet></office:body>
</office:document-content>`
	obj := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:chart="urn:oasis:names:tc:opendocument:xmlns:chart:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0">
 <office:body><office:chart><chart:chart chart:class="chart:bar">
  <chart:plot-area>
   <chart:series chart:values-cell-range-address="local-table.$B$2:$B$3" chart:label-cell-address="local-table.$A$2:$A$3"/>
  </chart:plot-area>
  <table:table table:name="local-table">
   <table:table-row><table:table-cell><text:p>Name</text:p></table:table-cell><table:table-cell><text:p>Value</text:p></table:table-cell></table:table-row>
   <table:table-row><table:table-cell><text:p>A</text:p></table:table-cell><table:table-cell><text:p>1</text:p></table:table-cell></table:table-row>
   <table:table-row><table:table-cell><text:p>B</text:p></table:table-cell><table:table-cell><text:p>2</text:p></table:table-cell></table:table-row>
  </table:table>
 </chart:chart></office:chart></office:body>
</office:document-content>`
	data := buildODFZipFiles(t, "application/vnd.oasis.opendocument.spreadsheet", content, map[string][]byte{
		"Object 1/content.xml": []byte(obj),
	})
	doc, err := Parse(t.Context(), NewSource("cellchart.ods", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var chart, sheet *TableData
	var chartNode *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && n.Table != nil {
			if n.Attrs != nil && n.Attrs["odf.part"] == "chart" {
				chart = n.Table
				chartNode = n
			} else if sheet == nil {
				sheet = n.Table
			}
		}
		return true
	})
	if sheet == nil || sheet.Rows != 1 || len(sheet.Cells[0]) < 2 || sheet.Cells[0][0].Text != "A1" || sheet.Cells[0][1].Text != "B1" {
		t.Fatalf("sheet grid mismatch: %+v", sheet)
	}
	if chart == nil || chartNode == nil {
		t.Fatalf("ODS cell chart produced no data table node:\n%s", collectText(doc))
	}
	if chart.Rows != 2 || chart.Cols != 2 {
		t.Fatalf("chart grid = %dx%d, want 2x2: %+v", chart.Rows, chart.Cols, chart.Cells)
	}
	joined := chart.Cells[0][0].Text + "|" + chart.Cells[0][1].Text + "|" + chart.Cells[1][0].Text + "|" + chart.Cells[1][1].Text
	if joined != "A|1|B|2" {
		t.Errorf("chart crop content mismatch: %q", joined)
	}
	if parent := doc.Node(chartNode.Parent); parent == nil || parent.Group == nil || parent.Group.Kind != GroupSheet {
		t.Errorf("ODS chart node not attached under sheet container: %+v", doc.Node(chartNode.Parent))
	}
}

// TestSamplePPTStyleListLinks verifies PPT StyleTextPropAtom list levels and
// hyperlinks (LO-exported fixture): nested list structure, links, and underline property.
func TestSamplePPTStyleListLinks(t *testing.T) {
	doc := parseFile(t, "testdata/ppt/sample-ppt-style-list.ppt")
	var (
		lists    []*Node
		items    []*Node
		linkItem *Node
	)
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupList {
			lists = append(lists, n)
		}
		if n.Type == LabelListItem {
			items = append(items, n)
			if n.Text == "链接" {
				linkItem = n
			}
		}
		return true
	})
	if len(lists) != 2 {
		t.Fatalf("list containers = %d, want 2 (outer + nested): %s", len(lists), collectText(doc))
	}
	if len(items) != 3 {
		t.Fatalf("list items = %d, want 3", len(items))
	}
	// Nested list hangs under the first (bold) item; the sub-item is inside it.
	var parentItem *Node
	for _, it := range items {
		if it.Text == "第一项 加粗" {
			parentItem = it
		}
	}
	if parentItem == nil || len(parentItem.Children) != 1 {
		t.Fatalf("nested list not attached under first item: %+v", parentItem)
	}
	nested := doc.Node(parentItem.Children[0])
	if nested == nil || nested.Type != LabelGroup || nested.Group == nil || nested.Group.Kind != GroupList {
		t.Fatalf("nested list node mismatch: %+v", nested)
	}
	if len(nested.Children) != 1 || doc.Node(nested.Children[0]).Text != "子项一" {
		t.Errorf("nested list item mismatch: %+v", nested.Children)
	}
	if linkItem == nil {
		t.Fatal("link list item not found")
	}
	links := linkItem.Links
	if len(links) != 1 || links[0] != "https://example.com/x" {
		t.Errorf("PPT hyperlink mismatch: %v", links)
	}
	if linkItem.Style == nil || linkItem.Style.Underline != UnderlineSingle {
		t.Errorf("hyperlink underline not applied to Style.Underline: %+v", linkItem.Style)
	}
}

// TestSampleXLSImage verifies XLS embedded images (MSODRAWINGGROUP BStore +
// MSODRAWING shape anchor + OBJ binding): image media and anchor attributes.
func TestSampleXLSImage(t *testing.T) {
	data, err := os.ReadFile("testdata/xls/sample-xls-image.xls")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("sample.xls", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var pic *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pic = n
		}
		return true
	})
	if pic == nil {
		t.Fatalf("XLS picture node missing:\n%s", collectText(doc))
	}
	if len(doc.Media) != 1 || doc.Media[0].MIMEType != "image/png" {
		t.Fatalf("XLS image media mismatch: %+v", doc.Media)
	}
	if img := store.written["xls-img-0.png"]; !bytes.HasPrefix(img, []byte{0x89, 'P', 'N', 'G'}) {
		t.Errorf("XLS image bytes not PNG: % x", img)
	}
	if row, _ := pic.Attrs["xls.row"].(int); row != 2 {
		t.Errorf("XLS image anchor row = %v, want 2: %v", pic.Attrs["xls.row"], pic.Attrs)
	}
	if !strings.Contains(collectText(doc), "带图") {
		t.Errorf("XLS table text lost:\n%s", collectText(doc))
	}
}

// TestSampleXLSChartAndComment verifies XLS embedded charts (BRAI source range ->
// chart data table node) and cell comments (NOTE + OBJ/TXO).
func TestSampleXLSChartAndComment(t *testing.T) {
	doc := parseFile(t, "testdata/xls/sample-xls-chart.xls")
	var chart *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable && n.Attrs != nil && n.Attrs["xls.part"] == "chart" {
			chart = n
		}
		return true
	})
	if chart == nil || chart.Table == nil {
		t.Fatalf("XLS chart data table missing:\n%s", collectText(doc))
	}
	ct := chart.Table
	if ct.Rows != 3 || ct.Cols != 2 {
		t.Fatalf("chart data table = %dx%d, want 3x2", ct.Rows, ct.Cols)
	}
	want := [][]string{{"Name", "Value"}, {"A", "10"}, {"B", "20"}}
	for r := 0; r < 3; r++ {
		for c := 0; c < 2; c++ {
			if got := ct.Cells[r][c].Text; got != want[r][c] {
				t.Errorf("chart data[%d][%d] = %q, want %q", r, c, got, want[r][c])
			}
		}
	}
	if row, _ := chart.Attrs["xls.row"].(int); row != 1 {
		t.Errorf("XLS chart anchor row = %v, want 1: %v", chart.Attrs["xls.row"], chart.Attrs)
	}
	if col, _ := chart.Attrs["xls.col"].(int); col != 3 {
		t.Errorf("XLS chart anchor col = %v, want 3: %v", chart.Attrs["xls.col"], chart.Attrs)
	}

	doc2 := parseFile(t, "testdata/xls/sample-xls-comment.xls")
	var commentOK bool
	Walk(doc2, func(n *Node) bool {
		if n.Table == nil {
			return true
		}
		for _, row := range n.Table.Cells {
			for _, c := range row {
				if c.Text == "Hello" && c.Comment == "这是批注" && c.CommentAuthor == "Alice" {
					commentOK = true
				}
			}
		}
		return true
	})
	if !commentOK {
		t.Errorf("XLS comment not applied to Cell.Comment/CommentAuthor:\n%s", collectText(doc2))
	}
}
