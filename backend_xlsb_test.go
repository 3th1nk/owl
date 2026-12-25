package owl

import (
	"os"
	"strings"
	"testing"
)

// sales.xlsb was written with SheetJS CE 0.18.5 (bookSST and compression).
// Reading it requires neither a JS engine nor a native spreadsheet library.
func TestParseXLSB(t *testing.T) {
	data, err := os.ReadFile("testdata/sales.xlsb")
	if err != nil {
		t.Fatal(err)
	}
	doc := parseSourceBytes(t, "no-extension", data)
	if doc.Format != FormatXLSB || doc.Source.MIME != "application/vnd.ms-excel.sheet.binary.macroEnabled.12" {
		t.Fatalf("wrong format: %s (%s)", doc.Format, doc.Source.MIME)
	}
	sheets := doc.Node(doc.Root).Children
	if len(sheets) != 2 {
		t.Fatalf("expected two sheets, got %d", len(sheets))
	}
	sales, datos := doc.Node(sheets[0]), doc.Node(sheets[1])
	if sales.Group.Label != "Sales" || datos.Group.Label != "Datos" || datos.Attrs["xlsx.state"] != "veryHidden" {
		t.Fatalf("unexpected sheet metadata: %+v %+v", sales, datos)
	}
	if len(sales.Children) != 2 || doc.Node(sales.Children[1]).Text != "Tax rate" {
		t.Fatal("missing comment")
	}
	table := doc.Node(sales.Children[0]).Table
	if table.Rows != 4 || table.Cols != 4 {
		t.Fatalf("unexpected shape %dx%d", table.Rows, table.Cols)
	}
	row := table.Cells[1]
	for j, want := range []string{"Mango 🥭", "12.5%", "2024-01-01", "true"} {
		if row[j].Text != want {
			t.Errorf("column %d: %q, want %q", j, row[j].Text, want)
		}
		if row[j].Row != 2 || row[j].Column != j+1 {
			t.Errorf("cell %d coordinates = %d,%d, want 2,%d", j, row[j].Row, row[j].Column, j+1)
		}
	}
	if row[1].Value != "0.125" || len(row[0].Links) != 1 || row[0].Links[0] != "https://example.org/" {
		t.Errorf("missing raw value or link: %+v", row)
	}
	if table.Cells[2][0].Text != "" || table.Cells[3][0].ColSpan != 3 || table.Cells[3][3].Text != "-7" {
		t.Error("sparse coordinates or merge lost")
	}
	if table.Cells[2][0].Row != 3 || table.Cells[2][0].Column != 1 ||
		table.Cells[3][0].Row != 4 || table.Cells[3][0].Column != 1 ||
		table.Cells[3][3].Row != 4 || table.Cells[3][3].Column != 4 {
		t.Errorf("sparse/merged coordinates lost: row 3 col 1=%+v, row 4=%+v", table.Cells[2][0], table.Cells[3])
	}
	out := Text(doc)
	for _, want := range []string{"Mango 🥭", "Hola", "1.2345", "-55"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
}
