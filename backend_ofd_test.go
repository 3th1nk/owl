package owl

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

func buildTestOFD(t *testing.T) []byte {
	t.Helper()
	entries := map[string]string{
		"OFD.xml":                        `<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`,
		"Doc_0/Document.xml":             `<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:TemplatePage ID="2" BaseLoc="Tpls/Tpl_0/Content.xml"/><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`,
		"Doc_0/Tpls/Tpl_0/Content.xml":   `<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content><ofd:Layer ID="1"><ofd:TextObject ID="2" Boundary="10 10 50 5"><ofd:TextCode X="0" Y="4">Header Label</ofd:TextCode></ofd:TextObject></ofd:Layer></ofd:Content></ofd:Page>`,
		"Doc_0/Pages/Page_0/Content.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Template TemplateID="2"/><ofd:Content><ofd:Layer ID="3"><ofd:TextObject ID="4" Boundary="70 10 50 5"><ofd:TextCode X="0" Y="4">Top Right</ofd:TextCode></ofd:TextObject><ofd:TextObject ID="5" Boundary="10 30 60 5"><ofd:TextCode X="0" Y="4">Body One</ofd:TextCode></ofd:TextObject></ofd:Layer></ofd:Content></ofd:Page>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip.Create: %v", err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func TestParseOFD(t *testing.T) {
	doc := parseSourceBytes(t, "sample.ofd", buildTestOFD(t))
	if doc.Format != FormatOFD {
		t.Fatalf("Format = %q, want ofd", doc.Format)
	}
	if doc.Source.MIME != "application/ofd" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	if len(doc.Pages) != 1 {
		t.Fatalf("Pages = %d, want 1", len(doc.Pages))
	}
	if doc.Pages[0].Width < 590 || doc.Pages[0].Width > 600 {
		t.Errorf("page width = %v pt, want about 595", doc.Pages[0].Width)
	}
	nodes := bodyNodes(t, doc)
	var texts []string
	for _, n := range nodes {
		if n.Text != "" {
			texts = append(texts, n.Text)
		}
	}
	if len(texts) != 3 {
		t.Fatalf("text lines = %d, want 3: %q", len(texts), texts)
	}
	// Within a line, sort by x: the template's left text precedes the page's
	// right text; segments with a gap > 0.8x the glyph height are not merged
	// (multi-column order preserved) and form separate lines.
	if texts[0] != "Header Label" || texts[1] != "Top Right" || texts[2] != "Body One" {
		t.Errorf("text line order mismatch: %q", texts)
	}
	if len(nodes[0].Prov) == 0 || nodes[0].Prov[0].Page != 1 || nodes[0].Prov[0].BBox == nil {
		t.Errorf("provenance mismatch: %+v", nodes[0].Prov)
	}
}

// TestParseOFDImage verifies OFD ImageObject + PublicRes MultiMedia resource
// parsing (media bytes written to ResourceStore, picture node, and Prov bbox).
func TestParseOFDImage(t *testing.T) {
	png := testPNG(t)
	entries := map[string][]byte{
		"OFD.xml":                        []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:OFD xmlns:ofd="http://www.ofdspec.org/2016" Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`),
		"Doc_0/Document.xml":             []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Document xmlns:ofd="http://www.ofdspec.org/2016"><ofd:CommonData><ofd:PublicRes>PublicRes.xml</ofd:PublicRes><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`),
		"Doc_0/PublicRes.xml":            []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Res xmlns:ofd="http://www.ofdspec.org/2016" BaseLoc="Res"><ofd:MultiMedia ID="7" Type="Image" Format="PNG"><ofd:MediaFile>img.png</ofd:MediaFile></ofd:MultiMedia></ofd:Res>`),
		"Doc_0/Res/img.png":              png,
		"Doc_0/Pages/Page_0/Content.xml": []byte(`<?xml version="1.0" encoding="UTF-8"?><ofd:Page xmlns:ofd="http://www.ofdspec.org/2016"><ofd:Content><ofd:Layer ID="1"><ofd:TextObject ID="2" Boundary="10 10 40 5"><ofd:TextCode X="0" Y="4">Page Text</ofd:TextCode></ofd:TextObject><ofd:ImageObject ID="3" Boundary="20 30 40 20" ResourceID="7"/></ofd:Layer></ofd:Content></ofd:Page>`),
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip: %v", err)
		}
		w.Write(body)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("img.ofd", bytes.NewReader(buf.Bytes())), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if txt := collectText(doc); !strings.Contains(txt, "Page Text") {
		t.Errorf("missing OFD text: %q", txt)
	}
	if len(doc.Media) != 1 {
		t.Fatalf("Media = %+v", doc.Media)
	}
	m := doc.Media[0]
	if m.Ref != "stored/img.png" || m.Name != "img.png" || m.MIMEType != "image/png" || m.SHA256 == "" {
		t.Errorf("OFD image media metadata mismatch: %+v", m)
	}
	if string(store.written["img.png"]) != string(png) {
		t.Errorf("OFD image bytes not written to store: %d bytes", len(store.written["img.png"]))
	}
	var pic *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pic = n
		}
		return true
	})
	if pic == nil || pic.Media == nil || pic.Media.Index != 0 {
		t.Fatalf("OFD picture node mismatch: %+v", pic)
	}
	if len(pic.Prov) == 0 || pic.Prov[0].Page != 1 || pic.Prov[0].BBox == nil {
		t.Fatalf("OFD picture provenance mismatch: %+v", pic.Prov)
	}
	bb := pic.Prov[0].BBox
	if bb.X0 < 56 || bb.X0 > 58 || bb.Y0 < 84 || bb.Y0 > 86 || bb.X1 < 169 || bb.X1 > 171 || bb.Y1 < 140 || bb.Y1 > 143 {
		t.Errorf("OFD picture BBox mismatch: %+v", bb)
	}
}

// buildOFDPageZip builds a single-page OFD package; pageContent is the Content
// XML for Page Content.xml (using the ofd namespace prefix).
func buildOFDPageZip(t *testing.T, pageContent string) []byte {
	t.Helper()
	const ns = `xmlns:ofd="http://www.ofdspec.org/2016"`
	entries := map[string]string{
		"OFD.xml":                        `<?xml version="1.0" encoding="UTF-8"?><ofd:OFD ` + ns + ` Version="1.0" DocType="OFD"><ofd:DocBody><ofd:DocRoot>Doc_0/Document.xml</ofd:DocRoot></ofd:DocBody></ofd:OFD>`,
		"Doc_0/Document.xml":             `<?xml version="1.0" encoding="UTF-8"?><ofd:Document ` + ns + `><ofd:CommonData><ofd:PageArea><ofd:PhysicalBox>0 0 210 297</ofd:PhysicalBox></ofd:PageArea></ofd:CommonData><ofd:Pages><ofd:Page ID="1" BaseLoc="Pages/Page_0/Content.xml"/></ofd:Pages></ofd:Document>`,
		"Doc_0/Pages/Page_0/Content.xml": `<?xml version="1.0" encoding="UTF-8"?><ofd:Page ` + ns + `><ofd:Content><ofd:Layer ID="1">` + pageContent + `</ofd:Layer></ofd:Content></ofd:Page>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip: %v", err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

// TestParseOFDTable verifies recovery of a bordered table from OFD PathObject
// axis-aligned segments plus text; text lines inside the table are consumed by
// cells and projected in XYCut reading order (title/table/footer).
func TestParseOFDTable(t *testing.T) {
	page := `
 <ofd:TextObject ID="2" Boundary="10 10 190 8"><ofd:TextCode X="0" Y="6">Report</ofd:TextCode></ofd:TextObject>
 <ofd:PathObject ID="3" Boundary="10 30 100 40" LineWidth="0.5" Stroke="true" Fill="false"><ofd:AbbreviatedData>M 0 0 L 100 0 M 0 20 L 100 20 M 0 40 L 100 40 M 0 0 L 0 40 M 50 0 L 50 40 M 100 0 L 100 40</ofd:AbbreviatedData></ofd:PathObject>
 <ofd:TextObject ID="4" Boundary="14 35 40 5"><ofd:TextCode X="0" Y="4">H1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="5" Boundary="64 35 40 5"><ofd:TextCode X="0" Y="4">H2</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="6" Boundary="14 55 40 5"><ofd:TextCode X="0" Y="4">A1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="7" Boundary="64 55 40 5"><ofd:TextCode X="0" Y="4">B1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="8" Boundary="10 90 60 5"><ofd:TextCode X="0" Y="4">Footer</ofd:TextCode></ofd:TextObject>`
	doc := parseSourceBytes(t, "table.ofd", buildOFDPageZip(t, page))
	root := doc.Node(doc.Root)
	if len(root.Children) != 3 {
		t.Fatalf("top-level nodes = %d, want 3 (title/table/footer): %s", len(root.Children), collectText(doc))
	}
	title := doc.Node(root.Children[0])
	if title.Type != LabelText || title.Text != "Report" {
		t.Errorf("first node should be title: %+v", title)
	}
	tbl := doc.Node(root.Children[1])
	if tbl.Type != LabelTable || tbl.Table == nil {
		t.Fatalf("second node should be table: %+v", tbl)
	}
	td := tbl.Table
	if td.Rows != 2 || td.Cols != 2 {
		t.Fatalf("table size = %dx%d, want 2x2: %+v", td.Rows, td.Cols, td.Cells)
	}
	want := [][]string{{"H1", "H2"}, {"A1", "B1"}}
	for r := 0; r < 2; r++ {
		for c := 0; c < 2; c++ {
			if got := td.Cells[r][c].Text; got != want[r][c] {
				t.Errorf("table[%d][%d] = %q, want %q", r, c, got, want[r][c])
			}
		}
	}
	if len(tbl.Prov) == 0 || tbl.Prov[0].BBox == nil || tbl.Prov[0].Page != 1 {
		t.Errorf("table provenance mismatch: %+v", tbl.Prov)
	}
	footer := doc.Node(root.Children[2])
	if footer.Type != LabelText || footer.Text != "Footer" {
		t.Errorf("last node should be footer: %+v", footer)
	}
}

// TestParseOFDMergedCellTable verifies that a cell missing an internal edge is
// recovered as a span (the bottom two cells merge into ColSpan=2).
func TestParseOFDMergedCellTable(t *testing.T) {
	page := `
 <ofd:PathObject ID="2" Boundary="10 30 100 40" LineWidth="0.5" Stroke="true" Fill="false"><ofd:AbbreviatedData>M 0 0 L 100 0 M 0 20 L 100 20 M 0 40 L 100 40 M 0 0 L 0 40 M 100 0 L 100 40 M 50 0 L 50 20</ofd:AbbreviatedData></ofd:PathObject>
 <ofd:TextObject ID="3" Boundary="14 35 30 5"><ofd:TextCode X="0" Y="4">A</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="4" Boundary="64 35 30 5"><ofd:TextCode X="0" Y="4">B</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="5" Boundary="54 55 30 5"><ofd:TextCode X="0" Y="4">C</ofd:TextCode></ofd:TextObject>`
	doc := parseSourceBytes(t, "merge.ofd", buildOFDPageZip(t, page))
	var tbl *TableData
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tbl = n.Table
			return false
		}
		return true
	})
	if tbl == nil || tbl.Rows != 2 || tbl.Cols != 2 {
		t.Fatalf("table not recovered: %+v", tbl)
	}
	if got := tbl.Cells[0][0].Text; got != "A" {
		t.Errorf("top-left cell = %q, want A", got)
	}
	if got := tbl.Cells[0][1].Text; got != "B" {
		t.Errorf("top-right cell = %q, want B", got)
	}
	c := tbl.Cells[1][0]
	if c.Text != "C" || c.ColSpan != 2 {
		t.Errorf("merged cell mismatch: %+v", c)
	}
	if tbl.Cells[1][1].Text != "" {
		t.Errorf("merged cell placeholder should be empty: %+v", tbl.Cells[1])
	}
}

// TestParseOFDReadOrderColumns verifies multi-column XYCut reading order:
// spanning title -> left column line by line -> right column line by line.
func TestParseOFDReadOrderColumns(t *testing.T) {
	page := `
 <ofd:TextObject ID="2" Boundary="10 10 190 8"><ofd:TextCode X="0" Y="6">Full Title</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="3" Boundary="10 30 80 5"><ofd:TextCode X="0" Y="4">L1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="4" Boundary="10 40 80 5"><ofd:TextCode X="0" Y="4">L2</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="5" Boundary="10 50 80 5"><ofd:TextCode X="0" Y="4">L3</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="6" Boundary="110 30 80 5"><ofd:TextCode X="0" Y="4">R1</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="7" Boundary="110 40 80 5"><ofd:TextCode X="0" Y="4">R2</ofd:TextCode></ofd:TextObject>
 <ofd:TextObject ID="8" Boundary="110 50 80 5"><ofd:TextCode X="0" Y="4">R3</ofd:TextCode></ofd:TextObject>`
	doc := parseSourceBytes(t, "cols.ofd", buildOFDPageZip(t, page))
	nodes := bodyNodes(t, doc)
	var got []string
	for _, n := range nodes {
		if n.Text != "" {
			got = append(got, n.Text)
		}
	}
	want := []string{"Full Title", "L1", "L2", "L3", "R1", "R2", "R3"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("multi-column reading order = %v, want %v", got, want)
	}
}
