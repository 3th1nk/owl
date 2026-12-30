package owl

// XLSX export tests: round-trip verification (owl's own XLSX reader parses the
// exported output and cross-checks the grid and merges), in-cell image
// anchoring (drawing parts + media bytes), determinism, and the no-tables
// error.

import (
	"archive/zip"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"strings"
	"testing"
)

// xlsxFixture builds a two-table document: table 1 exercises header/spans/
// multiline text and an in-cell image; table 2 is plain. Media bytes are
// served from the store map.
func xlsxFixture(t *testing.T) (*Document, func(ref string) ([]byte, error)) {
	t.Helper()
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.SetRGBA(1, 1, color.RGBA{200, 10, 10, 255})
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	store := &mapStore{files: map[string][]byte{"img-0.png": pngBuf.Bytes()}}

	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Media = []Media{{Ref: "stored/img-0.png", MIMEType: "image/png", Size: int64(pngBuf.Len())}}
	mkTable := func(td *TableData) {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type = LayerBody, LabelTable
		n.Table = td
		n.Prov = []Provenance{{Page: 1}}
		doc.AddChild(doc.Root, id)
	}
	mkTable(&TableData{Rows: 3, Cols: 3, Cells: [][]Cell{
		{{Text: "Name", Header: true, ColSpan: 2}, {}, {Text: "Value", Header: true}},
		{{Text: "张三\n委托代理人", RowSpan: 2}, {Text: "核验照片", Media: []int{0}}, {Text: "1"}},
		{{}, {Text: "签字照片"}, {Text: "2"}},
	}})
	mkTable(&TableData{Rows: 1, Cols: 2, Cells: [][]Cell{
		{{Text: "only"}, {Text: "table"}},
	}})
	return doc, store.mediaSource()
}

func TestXLSXRoundTrip(t *testing.T) {
	doc, src := xlsxFixture(t)
	var buf bytes.Buffer
	if err := XLSX(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("XLSX: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("out.xlsx", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("parse readback: %v", err)
	}
	if back.Format != FormatXLSX {
		t.Fatalf("readback format = %v, want xlsx", back.Format)
	}
	tables := Tables(back)
	if len(tables) != 2 {
		t.Fatalf("readback tables = %d, want 2 (one sheet per table)", len(tables))
	}
	// Grid text and merges survive the round trip.
	td := tables[0]
	want := [][]string{
		{"Name", "", "Value"},
		{"张三\n委托代理人", "核验照片", "1"},
		{"", "签字照片", "2"},
	}
	for r, row := range want {
		if len(td.Cells[r]) != len(row) {
			t.Fatalf("row %d width = %d, want %d", r, len(td.Cells[r]), len(row))
		}
		for c, text := range row {
			if got := td.Cells[r][c].Text; got != text {
				t.Errorf("cell (%d,%d) = %q, want %q", r, c, got, text)
			}
		}
	}
	if td.Cells[0][0].ColSpan != 2 {
		t.Errorf("header colspan = %d, want 2", td.Cells[0][0].ColSpan)
	}
	if td.Cells[1][0].RowSpan != 2 {
		t.Errorf("rowspan = %d, want 2", td.Cells[1][0].RowSpan)
	}
	if got := tables[1].Cells[0][1].Text; got != "table" {
		t.Errorf("second table cell = %q, want %q", got, "table")
	}

	// Drawing parts: the anchored image is embedded with its original bytes.
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	readPart := func(name string) []byte {
		t.Helper()
		for _, f := range zr.File {
			if f.Name == name {
				rc, err := f.Open()
				if err != nil {
					t.Fatalf("open %s: %v", name, err)
				}
				defer rc.Close()
				data, _ := io.ReadAll(rc)
				return data
			}
		}
		t.Fatalf("missing zip part %s", name)
		return nil
	}
	media := readPart("xl/media/image1.png")
	wantPNG, err := src("stored/img-0.png")
	if err != nil || len(wantPNG) == 0 {
		t.Fatalf("media source read: %v", err)
	}
	if !bytes.Equal(media, wantPNG) {
		t.Errorf("embedded media bytes differ from the source PNG")
	}
	drawing := string(readPart("xl/drawings/drawing1.xml"))
	for _, want := range []string{`<xdr:col>1</xdr:col>`, `<xdr:row>1</xdr:row>`, `r:embed="rId1"`, "<xdr:oneCellAnchor>"} {
		if !strings.Contains(drawing, want) {
			t.Errorf("drawing1.xml missing %q", want)
		}
	}
	readPart("xl/worksheets/_rels/sheet1.xml.rels")
	for _, f := range zr.File {
		if f.Name == "xl/worksheets/_rels/sheet2.xml.rels" {
			t.Errorf("sheet2 has a drawing relationship but anchors no image")
		}
	}
	if ws := string(readPart("xl/worksheets/sheet2.xml")); strings.Contains(ws, "<drawing") {
		t.Errorf("sheet2 references a drawing without anchors")
	}
}

func TestXLSXExportDeterministic(t *testing.T) {
	doc, src := xlsxFixture(t)
	var a, b bytes.Buffer
	if err := XLSX(doc, &a, WithMediaSource(src)); err != nil {
		t.Fatalf("XLSX: %v", err)
	}
	if err := XLSX(doc, &b, WithMediaSource(src)); err != nil {
		t.Fatalf("XLSX: %v", err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Errorf("XLSX export is not byte-deterministic")
	}
}

func TestXLSXExportNoTables(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	var buf bytes.Buffer
	if err := XLSX(doc, &buf); err == nil {
		t.Errorf("XLSX on a table-less document should error")
	}
}
