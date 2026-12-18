package owl

import (
	"bytes"
	"reflect"
	"testing"
)

// TestDocumentJSONRoundTrip verifies lossless JSON round-trip of the IR.
func TestDocumentJSONRoundTrip(t *testing.T) {
	doc := &Document{
		Schema: SchemaVersion,
		Source: Source{Name: "sample.md", MIME: "text/markdown", Size: 42, SHA256: "abc"},
		Format: FormatMarkdown,
		Root:   0,
		Nodes: []*Node{
			{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}, Parent: 0},
			{ID: 1, Type: LabelTitle, Layer: LayerBody, Parent: 0, Text: "Title", Level: 1,
				Links: []string{"https://example.com/title"},
				Style: &Style{
					FontName: "Arial", FontSize: 12, Bold: true, Italic: true,
					Underline: UnderlineSingle, Strike: true, VertAlign: VertAlignSuperscript,
					Color: "#FF0000", Highlight: "#FFFF00", Align: AlignCenter,
				},
				Prov: []Provenance{{Locators: []Locator{{Kind: LocatorLine, Value: "1"}}}}},
			{ID: 2, Type: LabelTable, Parent: 0,
				Table: &TableData{Rows: 2, Cols: 2, Cells: [][]Cell{
					{{
						Text: "Col 1", Header: true,
						Style:  &Style{FontName: "Arial", FontSize: 10, Align: AlignRight},
						VAlign: VAlignMiddle, Wrap: true, Background: "#EEEEEE",
						Borders: &CellBorders{
							Top:    &Border{Style: "single", Width: 0.5, Color: "#000000"},
							Bottom: &Border{Style: "double", Width: 1, Color: "#000000"},
						},
						Formula: "=A1+B1", Value: "3", NumberFormat: "0.00",
						Links: []string{"https://example.com/cell"}, Comment: "comment", CommentAuthor: "author",
					}, {Text: "Col 2", Header: true}},
					{{Text: "A"}, {Text: "B"}},
				}}},
			{ID: 3, Type: LabelPicture, Parent: 0, Media: &MediaRef{Index: 0, Desc: "alt text"},
				Attrs: Attrs{"md.link": "https://example.com"}},
		},
		Pages: []Page{{Width: 612, Height: 792, Rotation: 90}},
		Media: []Media{{Ref: "https://example.com/a.png", Name: "a.png", MIMEType: "image/png"}},
		Ext:   Ext{Workbook: &WorkbookExt{}},
	}

	data, err := MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	got, err := UnmarshalJSON(data)
	if err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	if !reflect.DeepEqual(doc, got) {
		t.Errorf("round-trip mismatch:\noriginal: %+v\ngot: %+v", doc, got)
	}

	// Matches standard library output with no extra wrapper.
	if !bytes.Contains(data, []byte(`"schema":1`)) {
		t.Errorf("missing schema field: %s", data)
	}
}

// TestUnmarshalJSONSchemaMismatch verifies schema version validation.
func TestUnmarshalJSONSchemaMismatch(t *testing.T) {
	if _, err := UnmarshalJSON([]byte(`{"schema":99}`)); err == nil {
		t.Error("expected error on schema mismatch")
	}
}
