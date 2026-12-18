package ocr

// Unit tests for the table geometry fallback (wire-less tables): synthetic
// OCR box sequences verifying row clustering (by y overlap), column boundaries
// (in-row gap midpoint voting) and grid reconstruction.

import "testing"

// mkLine builds an axis-aligned OCR text box (four-point polygon).
func mkLine(x0, y0, x1, y1 float64, text string) Line {
	return Line{
		Poly: [4][2]float64{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}},
		Text: text,
	}
}

func TestGeoFallbackWirelessTable(t *testing.T) {
	// 5-row x 2-column wire-less table: each row is split by the detector into left (name) and right (value) boxes
	var lines []Line
	for i := 0; i < 5; i++ {
		y := float64(i * 20)
		lines = append(lines,
			mkLine(0, y, 100, y+12, "name"+string(rune('A'+i))),
			mkLine(150, y, 200, y+12, "42"),
		)
	}
	res := geoFallback(lines)
	if res == nil {
		t.Fatal("geoFallback returned nil, expected a grid")
	}
	if res.Rows != 5 || res.Cols != 2 {
		t.Fatalf("grid = %dx%d, want 5x2", res.Rows, res.Cols)
	}
	// Cell texts in row 0
	var r0 []string
	for _, c := range res.Cells {
		if c.Row == 0 {
			r0 = append(r0, c.Text)
		}
	}
	if len(r0) != 2 || r0[0] != "nameA" || r0[1] != "42" {
		t.Fatalf("row 0 cell texts = %v, want [nameA 42]", r0)
	}
	// Row 4
	var r4 []string
	for _, c := range res.Cells {
		if c.Row == 4 {
			r4 = append(r4, c.Text)
		}
	}
	if len(r4) != 2 || r4[0] != "nameE" || r4[1] != "42" {
		t.Fatalf("row 4 cell texts = %v, want [nameE 42]", r4)
	}
}

func TestGeoFallbackGuards(t *testing.T) {
	// Single box per line (plain text block): no in-row gaps -> no columns -> no grid
	var single []Line
	for i := 0; i < 6; i++ {
		y := float64(i * 20)
		single = append(single, mkLine(0, y, 200, y+12, "one line of text"))
	}
	if res := geoFallback(single); res != nil {
		t.Fatalf("single-column text block should not produce a grid, got %dx%d", res.Rows, res.Cols)
	}

	// Fewer than 4 rows: no grid
	var few []Line
	for i := 0; i < 3; i++ {
		y := float64(i * 20)
		few = append(few, mkLine(0, y, 100, y+12, "a"), mkLine(150, y, 200, y+12, "b"))
	}
	if res := geoFallback(few); res != nil {
		t.Fatalf("too few rows should not produce a grid, got %dx%d", res.Rows, res.Cols)
	}

	// One box per row (table merged into full-line text row by row): rows but no columns -> no grid
	var merged []Line
	for i := 0; i < 6; i++ {
		y := float64(i * 20)
		merged = append(merged, mkLine(0, y, 200, y+12, "full-line text"))
	}
	if res := geoFallback(merged); res != nil {
		t.Fatalf("full-line text should not produce a grid, got %dx%d", res.Rows, res.Cols)
	}

	// Juxtaposed text list (no grid lines, both columns text): GT annotates
	// "1 row + in-cell line breaks"; the geometric grid would wrongly split
	// in-cell line breaks into rows -> no grid without a numeric column
	var prose []Line
	for i := 0; i < 6; i++ {
		y := float64(i * 20)
		prose = append(prose, mkLine(0, y, 100, y+12, "Old English"), mkLine(150, y, 220, y+12, "Modern French"))
	}
	if res := geoFallback(prose); res != nil {
		t.Fatalf("juxtaposed text list should not produce a grid, got %dx%d", res.Rows, res.Cols)
	}
}

func TestGeoRowClusters(t *testing.T) {
	// Two boxes on the same line (y overlap) cluster into one row; different rows stay separate
	lines := []Line{
		mkLine(0, 0, 50, 12, "a"),
		mkLine(150, 1, 200, 13, "b"),
		mkLine(0, 30, 50, 42, "c"),
		mkLine(150, 31, 200, 43, "d"),
	}
	boxes := geoBoxesOf(lines)
	rows := geoRowClusters(boxes)
	if len(rows) != 2 {
		t.Fatalf("row clusters = %d, want 2", len(rows))
	}
	if len(rows[0]) != 2 || len(rows[1]) != 2 {
		t.Fatalf("boxes per row = %d/%d, want 2/2", len(rows[0]), len(rows[1]))
	}
}
