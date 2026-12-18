package owl

import "testing"

func TestParseCSV(t *testing.T) {
	doc := parseSource(t, "data.csv", "name,age\nAlice,30\nBob,25\n")
	root := doc.Node(doc.Root)
	if len(root.Children) != 1 {
		t.Fatalf("child count = %d, want 1", len(root.Children))
	}
	n := doc.Node(root.Children[0])
	if n.Type != LabelTable {
		t.Fatalf("node type = %q, want %q", n.Type, LabelTable)
	}
	td := n.Table
	if td == nil {
		t.Fatal("Table is nil")
	}
	if td.Rows != 3 || td.Cols != 2 {
		t.Errorf("table size = %dx%d, want 3x2", td.Rows, td.Cols)
	}
	if !td.Cells[0][0].Header || !td.Cells[0][1].Header {
		t.Error("all first-row cells should be headers")
	}
	if td.Cells[1][0].Header {
		t.Error("data row cells should not be headers")
	}
	if td.Cells[1][0].Text != "Alice" || td.Cells[1][1].Text != "30" {
		t.Errorf("data row cells = %+v", td.Cells[1])
	}
}

func TestParseCSVQuoting(t *testing.T) {
	// Commas and newlines inside quotes must not split cells; short rows are padded.
	doc := parseSource(t, "quoted.csv", "a,b\n\"comma,inside\",\"line\nbreak\"\nshort\n")
	td := doc.Node(doc.Node(doc.Root).Children[0]).Table
	if td.Cols != 2 {
		t.Fatalf("cols = %d, want 2", td.Cols)
	}
	if td.Cells[1][0].Text != "comma,inside" {
		t.Errorf("comma inside quotes = %q", td.Cells[1][0].Text)
	}
	if td.Cells[1][1].Text != "line\nbreak" {
		t.Errorf("newline inside quotes = %q", td.Cells[1][1].Text)
	}
	if td.Cells[2][0].Text != "short" || td.Cells[2][1].Text != "" {
		t.Errorf("short row should be padded: %+v", td.Cells[2])
	}
}

func TestParseTSV(t *testing.T) {
	doc := parseSource(t, "data.tsv", "name\tage\nAlice\t30\nBob\t25\n")
	if doc.Format != FormatTSV {
		t.Fatalf("format = %q, want tsv", doc.Format)
	}
	if doc.Source.MIME != "text/tab-separated-values" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	n := doc.Node(doc.Node(doc.Root).Children[0])
	if n.Type != LabelTable || n.Table == nil {
		t.Fatalf("want table node: %+v", n)
	}
	td := n.Table
	if td.Rows != 3 || td.Cols != 2 {
		t.Errorf("table size = %dx%d, want 3x2", td.Rows, td.Cols)
	}
	if td.Cells[0][0].Text != "name" || td.Cells[0][1].Text != "age" || !td.Cells[0][0].Header {
		t.Errorf("header cells = %+v", td.Cells[0])
	}
	if td.Cells[1][0].Text != "Alice" || td.Cells[1][1].Text != "30" {
		t.Errorf("data row cells = %+v", td.Cells[1])
	}
}
