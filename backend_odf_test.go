package owl

import (
	"archive/zip"
	"bytes"
	"os"
	"strings"
	"testing"
)

// buildODFZip builds a minimal ODF package (plain-text mimetype first entry + content.xml).
func buildODFZip(t *testing.T, mimetype, content string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	w.Write([]byte(mimetype))
	w, err = zw.Create("content.xml")
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	w.Write([]byte(content))
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

// buildODFZipFiles builds a minimal ODF package with extra entries (such as image parts).
func buildODFZipFiles(t *testing.T, mimetype, content string, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	hdr := &zip.FileHeader{Name: "mimetype", Method: zip.Store}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	w.Write([]byte(mimetype))
	w, err = zw.Create("content.xml")
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	w.Write([]byte(content))
	for name, data := range files {
		w, err = zw.Create(name)
		if err != nil {
			t.Fatalf("zip %s: %v", name, err)
		}
		w.Write(data)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func TestParseODT(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0">
<office:automatic-styles>
 <text:list-style style:name="L1"><text:list-level-style-bullet text:level="1" text:bullet-char="•"/></text:list-style>
 <text:list-style style:name="L2"><text:list-level-style-number text:level="1"/></text:list-style>
</office:automatic-styles>
<office:body><office:text>
 <text:h text:outline-level="1">Heading One</text:h>
 <text:p>Body<text:s text:c="2"/>Paragraph<text:tab/>End</text:p>
 <text:list text:style-name="L1">
  <text:list-item><text:p>Item A</text:p></text:list-item>
  <text:list-item><text:p>Item B</text:p><text:list text:style-name="L2"><text:list-item><text:p>Subitem</text:p></text:list-item></text:list></text:list-item>
 </text:list>
 <table:table>
  <table:table-header-rows><table:table-row>
   <table:table-cell><text:p>Col A</text:p></table:table-cell>
   <table:table-cell><text:p>Col B</text:p></table:table-cell>
  </table:table-row></table:table-header-rows>
  <table:table-row>
   <table:table-cell table:number-columns-spanned="2"><text:p>Wide Cell</text:p></table:table-cell>
   <table:covered-table-cell/>
  </table:table-row>
 </table:table>
</office:text></office:body></office:document-content>`
	doc := parseSourceBytes(t, "a.odt", buildODFZip(t, "application/vnd.oasis.opendocument.text", content))
	if doc.Format != FormatODT {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) < 4 {
		t.Fatalf("top-level nodes = %d: %+v", len(root.Children), root.Children)
	}
	h := doc.Node(root.Children[0])
	if h.Type != LabelTitle || h.Level != 1 || h.Text != "Heading One" {
		t.Errorf("title mismatch: %+v", h)
	}
	p := doc.Node(root.Children[1])
	if p.Type != LabelText || p.Text != "Body  Paragraph\tEnd" {
		t.Errorf("paragraph inline elements mismatch: %q", p.Text)
	}
	g := doc.Node(root.Children[2])
	if g.Type != LabelGroup || g.Group.Kind != GroupList || g.Attrs["odf.ordered"] != false {
		t.Fatalf("list container mismatch: %+v", g)
	}
	if len(g.Children) != 2 {
		t.Fatalf("list items = %d, want 2", len(g.Children))
	}
	item := doc.Node(g.Children[0])
	if item.Type != LabelListItem || item.Text != "Item A" {
		t.Errorf("list item mismatch: %+v", item)
	}
	// The second item has a nested ordered sublist
	item2 := doc.Node(g.Children[1])
	if len(item2.Children) != 1 {
		t.Fatalf("list item should have nested sublist: %+v", item2.Children)
	}
	nested := doc.Node(item2.Children[0])
	if nested.Type != LabelGroup || nested.Group.Kind != GroupList || nested.Attrs["odf.ordered"] != true {
		t.Errorf("nested list ordering mismatch: %+v", nested)
	}
	tbl := doc.Node(root.Children[3])
	if tbl.Type != LabelTable || tbl.Table == nil {
		t.Fatalf("table node mismatch: %+v", tbl)
	}
	td := tbl.Table
	if td.Rows != 2 || td.Cols != 2 {
		t.Fatalf("table size = %dx%d: %+v", td.Rows, td.Cols, td.Cells)
	}
	if !td.Cells[0][0].Header || td.Cells[0][0].Text != "Col A" {
		t.Errorf("header mismatch: %+v", td.Cells[0])
	}
	if td.Cells[1][0].ColSpan != 2 || td.Cells[1][0].Text != "Wide Cell" || td.Cells[1][1].Text != "" {
		t.Errorf("column span and covered placeholder mismatch: %+v", td.Cells[1])
	}
}

func TestParseODS(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0">
<office:body><office:spreadsheet>
 <table:table table:name="Sales">
  <table:table-row>
   <table:table-cell office:value-type="string"><text:p>Name</text:p></table:table-cell>
   <table:table-cell office:value-type="string"><text:p>Qty</text:p></table:table-cell>
   <table:table-cell table:number-columns-repeated="1000"/>
  </table:table-row>
  <table:table-row>
   <table:table-cell office:value-type="string"><text:p>Apple</text:p></table:table-cell>
   <table:table-cell office:value-type="float" office:value="12"><text:p>12</text:p></table:table-cell>
   <table:table-cell table:number-columns-repeated="1000"/>
  </table:table-row>
  <table:table-row>
   <table:table-cell table:number-columns-spanned="2" office:value-type="string"><text:p>Merged</text:p></table:table-cell>
   <table:covered-table-cell/>
  </table:table-row>
 </table:table>
</office:spreadsheet></office:body></office:document-content>`
	doc := parseSourceBytes(t, "a.ods", buildODFZip(t, "application/vnd.oasis.opendocument.spreadsheet", content))
	if doc.Format != FormatODS {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("sheets = %d", len(root.Children))
	}
	g := doc.Node(root.Children[0])
	if g.Type != LabelGroup || g.Group.Kind != GroupSheet || g.Group.Label != "Sales" {
		t.Fatalf("sheet container mismatch: %+v", g)
	}
	tbl := doc.Node(g.Children[0])
	if tbl.Type != LabelTable || tbl.Table == nil {
		t.Fatalf("table node mismatch: %+v", tbl)
	}
	td := tbl.Table
	if td.Rows != 3 || td.Cols != 2 {
		t.Fatalf("table size = %dx%d: %+v", td.Rows, td.Cols, td.Cells)
	}
	if !td.Cells[0][0].Header || !td.Cells[0][1].Header {
		t.Errorf("first row should be header: %+v", td.Cells[0])
	}
	if td.Cells[1][0].Text != "Apple" || td.Cells[1][1].Text != "12" {
		t.Errorf("data row mismatch: %+v", td.Cells[1])
	}
	if td.Cells[2][0].ColSpan != 2 || td.Cells[2][0].Text != "Merged" || td.Cells[2][1].Text != "" {
		t.Errorf("span row mismatch: %+v", td.Cells[2])
	}
}

func TestParseODP(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:presentation="urn:oasis:names:tc:opendocument:xmlns:presentation:1.0">
<office:body><office:presentation>
 <draw:page draw:name="Page One">
  <draw:frame presentation:class="title"><draw:text-box><text:p>Presentation Title</text:p></draw:text-box></draw:frame>
  <draw:frame presentation:class="outline"><draw:text-box><text:p>Point One</text:p><text:p>Point Two</text:p></draw:text-box></draw:frame>
  <presentation:notes>
   <draw:frame presentation:class="notes"><draw:text-box><text:p>Speaker Notes</text:p></draw:text-box></draw:frame>
   <draw:frame presentation:class="page-number"><draw:text-box><text:p>1</text:p></draw:text-box></draw:frame>
  </presentation:notes>
 </draw:page>
</office:presentation></office:body></office:document-content>`
	doc := parseSourceBytes(t, "a.odp", buildODFZip(t, "application/vnd.oasis.opendocument.presentation", content))
	if doc.Format != FormatODP {
		t.Fatalf("Format = %q", doc.Format)
	}
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("slides = %d", len(root.Children))
	}
	g := doc.Node(root.Children[0])
	if g.Type != LabelGroup || g.Group.Kind != GroupSlide || g.Group.Label != "Page One" {
		t.Fatalf("slide container mismatch: %+v", g)
	}
	var title, notes string
	var items int
	for _, id := range g.Children {
		n := doc.Node(id)
		switch {
		case n.Type == LabelTitle && n.Text != "":
			title = n.Text
		case n.Type == LabelGroup && n.Group.Kind == GroupList:
			items = len(n.Children)
		case n.Layer == LayerNotes:
			notes = n.Text
		}
	}
	if title != "Presentation Title" || items != 2 || notes != "Speaker Notes" {
		t.Errorf("slide projection mismatch: title=%q items=%d notes=%q", title, items, notes)
	}
	if strings.Contains(Text(doc), "1\n") && strings.Contains(Text(doc), "page-number") {
		t.Errorf("page-number placeholder should not be output")
	}
}

// TestSampleODTRich verifies the rich ODT sample: archived images (media
// extraction and ResourceStore), paragraph-level rich-text styles, footnotes
// (notes layer), ordered/unordered lists, table headers, and merged spans.
func TestSampleODTRich(t *testing.T) {
	data, err := os.ReadFile("testdata/odt/sample-odt-rich.odt")
	if err != nil {
		t.Fatalf("read sample: %v", err)
	}
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("rich.odt", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Format != FormatODT {
		t.Fatalf("Format = %q", doc.Format)
	}
	// Image: Media metadata backfill + bytes written + picture node.
	if len(doc.Media) != 1 {
		t.Fatalf("Media = %+v", doc.Media)
	}
	m := doc.Media[0]
	if m.Ref != "stored/logo.png" || m.Name != "logo.png" || m.MIMEType != "image/png" || m.SHA256 == "" || m.Size == 0 {
		t.Errorf("Media metadata mismatch: %+v", m)
	}
	if img := store.written["logo.png"]; len(img) < 8 || string(img[:4]) != "\x89PNG" {
		t.Errorf("logo.png bytes mismatch: %d bytes", len(img))
	}
	var (
		styleOK      bool
		picOK        bool
		footnoteOK   bool
		furnHeaderOK bool
		furnFooterOK bool
		ordered      = map[bool]int{}
		tableCount   int
		mergedOK     bool
		headerOK     bool
	)
	Walk(doc, func(n *Node) bool {
		if n.Text == "粗斜正文加粗片段结束" && n.Style != nil {
			if n.Style.Bold && n.Style.Italic && n.Style.FontSize == 14 && n.Style.FontName == "Liberation Serif" {
				styleOK = true
			}
		}
		if n.Type == LabelPicture && n.Media != nil && n.Media.Index == 0 {
			picOK = true
		}
		if n.Layer == LayerNotes && n.Text == "脚注文字" && n.Attrs["odf.part"] == "footnote" {
			footnoteOK = true
		}
		if n.Layer == LayerFurniture && n.Attrs["odf.part"] == "header" && n.Text == "页眉文字" {
			furnHeaderOK = true
		}
		if n.Layer == LayerFurniture && n.Attrs["odf.part"] == "footer" && n.Text == "页脚文字" {
			furnFooterOK = true
		}
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupList {
			ordered[n.Attrs["odf.ordered"] == true] += len(n.Children)
		}
		if n.Table != nil {
			tableCount++
			td := n.Table
			if td.Rows == 3 && td.Cols == 3 && td.Cells[0][0].Text == "列A" && td.Cells[0][0].Header && td.Cells[1][0].Text == "甲1" && !td.Cells[1][0].Header {
				headerOK = true
			}
			if td.Rows == 3 && td.Cols == 3 && td.Cells[0][0].Text == "横跨两列" && td.Cells[0][0].ColSpan == 2 &&
				td.Cells[0][1].Text == "" && td.Cells[0][2].Text == "右" &&
				td.Cells[1][0].Text == "纵跨两行" && td.Cells[1][0].RowSpan == 2 && td.Cells[2][0].Text == "" {
				mergedOK = true
			}
		}
		return true
	})
	if !styleOK {
		t.Error("rich text paragraph style not applied to Node.Style (bold/italic/14pt/font name)")
	}
	if !picOK {
		t.Error("missing picture node referencing Media[0]")
	}
	if !footnoteOK {
		t.Error("footnote not in notes layer (odf.part=footnote)")
	}
	if !furnHeaderOK || !furnFooterOK {
		t.Errorf("master-page header/footer not in furniture layer: header=%v footer=%v", furnHeaderOK, furnFooterOK)
	}
	if ordered[true] != 2 || ordered[false] != 2 {
		t.Errorf("ordered/unordered list item counts mismatch: %+v", ordered)
	}
	if tableCount != 2 {
		t.Errorf("tables = %d, want 2", tableCount)
	}
	if !headerOK {
		t.Error("table header row not marked Header")
	}
	if !mergedOK {
		t.Error("merged cell span/placeholder mismatch")
	}
}

// TestParseODTSpanStyle verifies inline span character styles land on node-level Style and cell styles.
func TestParseODTSpanStyle(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"
 xmlns:fo="urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0">
<office:automatic-styles>
 <style:style style:name="T1" style:family="text"><style:text-properties fo:font-weight="bold"/></style:style>
 <style:style style:name="P1" style:family="paragraph"><style:text-properties fo:font-style="italic" fo:font-size="12pt"/></style:style>
</office:automatic-styles>
<office:body><office:text>
 <text:p>Plain<span text:style-name="T1">Bold</span></text:p>
 <text:p text:style-name="P1">Italic Paragraph</text:p>
 <table:table><table:table-row><table:table-cell><text:p text:style-name="P1">Cell</text:p></table:table-cell></table:table-row></table:table>
</office:text></office:body></office:document-content>`
	doc := parseSourceBytes(t, "style.odt", buildODFZip(t, "application/vnd.oasis.opendocument.text", content))
	var spanOK, paraOK, cellOK bool
	Walk(doc, func(n *Node) bool {
		switch n.Text {
		case "PlainBold":
			spanOK = n.Style != nil && n.Style.Bold
		case "Italic Paragraph":
			paraOK = n.Style != nil && n.Style.Italic && n.Style.FontSize == 12
		}
		if n.Table != nil && n.Table.Rows == 1 && n.Table.Cells[0][0].Text == "Cell" {
			cellOK = n.Table.Cells[0][0].Style != nil && n.Table.Cells[0][0].Style.Italic
		}
		return true
	})
	if !spanOK {
		t.Error("span character style (bold) not applied to node Style")
	}
	if !paraOK {
		t.Error("paragraph style (italic/12pt) not applied to node Style")
	}
	if !cellOK {
		t.Error("table cell style not applied to Cell.Style")
	}
}

// TestParseODPImage verifies archive resolution of draw:image inside an ODP slide.
func TestParseODPImage(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:presentation="urn:oasis:names:tc:opendocument:xmlns:presentation:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink">
<office:body><office:presentation>
 <draw:page draw:name="Page One">
  <draw:frame presentation:class="title"><draw:text-box><text:p>Title</text:p></draw:text-box></draw:frame>
  <draw:frame draw:name="Picture"><draw:image xlink:href="Pictures/p.png"/></draw:frame>
  <presentation:notes><draw:frame><draw:image xlink:href="Pictures/note.png"/></draw:frame></presentation:notes>
 </draw:page>
</office:presentation></office:body></office:document-content>`
	png := testPNG(t)
	data := buildODFZipFiles(t, "application/vnd.oasis.opendocument.presentation", content, map[string][]byte{
		"Pictures/p.png":    png,
		"Pictures/note.png": []byte("note-image"),
	})
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("p.odp", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Media) != 1 {
		t.Fatalf("Media count = %d (notes image should not be extracted): %+v", len(doc.Media), doc.Media)
	}
	if doc.Media[0].Ref != "stored/p.png" || !bytes.Equal(store.written["p.png"], png) {
		t.Errorf("ODP image media mismatch: %+v", doc.Media[0])
	}
	var pics int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture && n.Media != nil && n.Media.Index == 0 {
			pics++
		}
		return true
	})
	if pics != 1 {
		t.Errorf("picture nodes = %d, want 1", pics)
	}
}

// TestParseODSHiddenTable verifies hidden worksheet filtering: table:display
// attribute and table style display=false (including style inheritance) are both omitted.
func TestParseODSHiddenTable(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0">
<office:automatic-styles>
 <style:style style:name="taHid" style:family="table"><style:table-properties table:display="false"/></style:style>
 <style:style style:name="taHidChild" style:family="table" style:parent-style-name="taHid"/>
</office:automatic-styles>
<office:body><office:spreadsheet>
 <table:table table:name="Visible">
  <table:table-row><table:table-cell><text:p>Data</text:p></table:table-cell></table:table-row>
 </table:table>
 <table:table table:name="Hidden 1" table:display="false">
  <table:table-row><table:table-cell><text:p>Attr Hidden</text:p></table:table-cell></table:table-row>
 </table:table>
 <table:table table:name="Hidden 2" table:style-name="taHid">
  <table:table-row><table:table-cell><text:p>Style Hidden</text:p></table:table-cell></table:table-row>
 </table:table>
 <table:table table:name="Hidden 3" table:style-name="taHidChild">
  <table:table-row><table:table-cell><text:p>Inherited Hidden</text:p></table:table-cell></table:table-row>
 </table:table>
</office:spreadsheet></office:body></office:document-content>`
	doc := parseSourceBytes(t, "hidden.ods", buildODFZip(t, "application/vnd.oasis.opendocument.spreadsheet", content))
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("visible worksheets = %d, want 1", len(root.Children))
	}
	g := doc.Node(root.Children[0])
	if g.Group == nil || g.Group.Label != "Visible" {
		t.Errorf("worksheet name = %+v", g.Group)
	}
	if txt := collectText(doc); strings.Contains(txt, "Hidden") {
		t.Errorf("hidden sheet content should not be output: %q", txt)
	}
}

// TestParseODPHiddenAndLinks verifies ODP hidden page filtering (direct
// attribute and drawing-page style), paragraph-level styles, and text:a link attributes.
func TestParseODPHiddenAndLinks(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"
 xmlns:fo="urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:presentation="urn:oasis:names:tc:opendocument:xmlns:presentation:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink">
<office:automatic-styles>
 <style:style style:name="P1" style:family="paragraph"><style:text-properties fo:font-weight="bold" fo:font-style="italic"/></style:style>
 <style:style style:name="dpHid" style:family="drawing-page"><style:drawing-page-properties presentation:visibility="hidden"/></style:style>
</office:automatic-styles>
<office:body><office:presentation>
 <draw:page draw:name="Visible Page">
  <draw:frame presentation:class="title"><draw:text-box><text:p text:style-name="P1">Visible Title</text:p></draw:text-box></draw:frame>
  <draw:frame><draw:text-box><text:p>Visit<text:a xlink:href="https://example.com/odp">Link Text</text:a></text:p></draw:text-box></draw:frame>
 </draw:page>
 <draw:page draw:name="Hidden Page 1" presentation:visibility="hidden">
  <draw:frame presentation:class="title"><draw:text-box><text:p>Direct Hidden Page Text</text:p></draw:text-box></draw:frame>
 </draw:page>
 <draw:page draw:name="Hidden Page 2" draw:style-name="dpHid">
  <draw:frame presentation:class="title"><draw:text-box><text:p>Style Hidden Page Text</text:p></draw:text-box></draw:frame>
 </draw:page>
</office:presentation></office:body></office:document-content>`
	doc := parseSourceBytes(t, "hidden.odp", buildODFZip(t, "application/vnd.oasis.opendocument.presentation", content))
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("visible slides = %d, want 1", len(root.Children))
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "Visible Title") || !strings.Contains(txt, "Link Text") {
		t.Errorf("missing visible page text: %q", txt)
	}
	if strings.Contains(txt, "Hidden") {
		t.Errorf("hidden page content should not be output: %q", txt)
	}
	var styleOK, linkOK bool
	Walk(doc, func(n *Node) bool {
		if n.Text == "Visible Title" && n.Style != nil && n.Style.Bold && n.Style.Italic {
			styleOK = true
		}
		if n.Text != "" && strings.Contains(n.Text, "Link Text") {
			for _, l := range n.Links {
				if l == "https://example.com/odp" {
					linkOK = true
				}
			}
		}
		return true
	})
	if !styleOK {
		t.Error("ODP paragraph style not applied to node Style")
	}
	if !linkOK {
		t.Error("ODP text:a link not applied to Node.Links")
	}
}

// TestParseODTMathAnnotation verifies ODT MathML (inline/pure formula/embedded
// object) -> LaTeX, office:annotation comments into the notes layer, and
// preservation of images inside table cells.
func TestParseODTMathAnnotation(t *testing.T) {
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:math="http://www.w3.org/1998/Math/MathML"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink"
 xmlns:dc="http://purl.org/dc/elements/1.1/">
<office:body><office:text>
 <text:p>Before<math:math><math:mi>x</math:mi><math:mo>+</math:mo><math:mn>1</math:mn></math:math>After</text:p>
 <text:p><math:math><math:mfrac><math:mn>1</math:mn><math:mn>2</math:mn></math:mfrac></math:math></text:p>
 <text:p><draw:frame><draw:object xlink:href="./Object 1"/></draw:frame></text:p>
 <text:p>Body<office:annotation><dc:creator>Author</dc:creator><text:p>Comment</text:p></office:annotation></text:p>
 <table:table><table:table-row><table:table-cell><text:p>Cell<draw:frame><draw:image xlink:href="Pictures/t.png"/></draw:frame></text:p></table:table-cell></table:table-row></table:table>
</office:text></office:body></office:document-content>`
	png := testPNG(t)
	objMath := `<?xml version="1.0" encoding="UTF-8"?><math xmlns="http://www.w3.org/1998/Math/MathML"><msqrt><mi>a</mi></msqrt></math>`
	data := buildODFZipFiles(t, "application/vnd.oasis.opendocument.text", content, map[string][]byte{
		"Object 1/content.xml": []byte(objMath),
		"Pictures/t.png":       png,
	})
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("math.odt", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "Before$x+1$After") {
		t.Errorf("inline formula not in text: %q", txt)
	}
	var formulas []string
	var annotOK, cellOK bool
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelFormula {
			formulas = append(formulas, n.Text)
		}
		if n.Layer == LayerNotes && n.Text == "Comment" && n.Attrs["odf.part"] == "annotation" {
			annotOK = true
		}
		if n.Layer != LayerNotes && strings.Contains(n.Text, "Comment") {
			t.Errorf("annotation should not remain in body: %q", n.Text)
		}
		if n.Table != nil && n.Table.Rows == 1 && n.Table.Cells[0][0].Text == "Cell" {
			cellOK = true
		}
		return true
	})
	joined := strings.Join(formulas, "|")
	if !strings.Contains(joined, `\frac{1}{2}`) || !strings.Contains(joined, `\sqrt{a}`) {
		t.Errorf("formula block not converted to LaTeX: %q", joined)
	}
	if !annotOK {
		t.Error("office:annotation not in notes layer (odf.part=annotation)")
	}
	if !cellOK {
		t.Error("table cell text missing or disturbed by image")
	}
	if len(doc.Media) != 1 || doc.Media[0].Ref != "stored/t.png" || !bytes.Equal(store.written["t.png"], png) {
		t.Errorf("image inside table not preserved: %+v", doc.Media)
	}
}

func TestSampleODTPageLayout(t *testing.T) {
	// Handwritten ODT with a master page layout (21.001cm x 29.7cm) and an
	// explicit fo:break-before="page" paragraph: the geometry surfaces as
	// doc.Pages[0] and the break paragraph carries odf.page_break.
	doc := parseFile(t, "testdata/odt/sample-odt-pagelayout.odt")
	if doc.Format != FormatODT {
		t.Fatalf("Format = %q", doc.Format)
	}
	if len(doc.Pages) != 1 {
		t.Fatalf("Pages = %d, want 1", len(doc.Pages))
	}
	if abs := doc.Pages[0].Width - 595.3039; abs > 0.01 {
		t.Errorf("page width = %.4f, want ~595.3039", doc.Pages[0].Width)
	}
	if abs := doc.Pages[0].Height - 841.8898; abs > 0.01 {
		t.Errorf("page height = %.4f, want ~841.8898", doc.Pages[0].Height)
	}
	var breakNode *Node
	Walk(doc, func(n *Node) bool {
		if n.Attrs != nil && n.Attrs["odf.page_break"] == true {
			breakNode = n
		}
		return true
	})
	if breakNode == nil || !strings.Contains(breakNode.Text, "after an explicit page break") {
		t.Errorf("page-break node missing or wrong: %+v", breakNode)
	}

	// LibreOffice-converted ODT (Letter geometry from the DOC import): the
	// page layout resolves without a handwritten styles.xml fixture.
	doc2 := parseFile(t, "testdata/odt/sample-odt-lo-pagelayout.odt")
	if len(doc2.Pages) != 1 {
		t.Fatalf("LO ODT Pages = %d, want 1", len(doc2.Pages))
	}
	if abs := doc2.Pages[0].Width - 611.98; abs > 0.05 {
		t.Errorf("LO page width = %.4f, want ~611.98 (21.59cm)", doc2.Pages[0].Width)
	}
}

func TestSampleODPPages(t *testing.T) {
	// ODP slides resolve their master page geometry per slide.
	doc := parseFile(t, "testdata/odp/sample-odp.odp")
	if len(doc.Pages) != 1 {
		t.Fatalf("Pages = %d, want 1 (one visible slide)", len(doc.Pages))
	}
	// The fixture declares a widescreen svg:width on the draw:page; that value
	// is authoritative over the master page layout.
	if abs := doc.Pages[0].Width - 1023.9874; abs > 0.05 {
		t.Errorf("slide width = %.4f, want ~1023.99 (declared svg:width)", doc.Pages[0].Width)
	}
	if doc.Pages[0].Height <= 0 {
		t.Errorf("slide height = %.4f", doc.Pages[0].Height)
	}
}
