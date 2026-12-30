package assemble

import (
	"testing"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// segAt builds a horizontal/vertical segment.
func segAt(x0, y0, x1, y1 float64) interpret.Seg {
	return interpret.Seg{X0: x0, Y0: y0, X1: x1, Y1: y1}
}

// glyphAt builds a glyph (center (X+X1)/2 is used for cell assignment).
func glyphAt(text string, x0, y, size float64) interpret.Glyph {
	return interpret.Glyph{Text: text, X: x0, X1: x0 + float64(len([]rune(text)))*size*0.6, Y: y, Size: size}
}

func TestDetectTableGrid(t *testing.T) {
	// 2x3 grid: 3 horizontal lines (y=600,550,500) + 4 vertical lines
	// (x=72,255,438,620). Three horizontal lines suffice for 2 rows.
	var segs []interpret.Seg
	for _, y := range []float64{600, 550, 500} {
		segs = append(segs, segAt(72, y, 620, y))
	}
	for _, x := range []float64{72, 255, 438, 620} {
		segs = append(segs, segAt(x, 500, x, 600))
	}
	glyphs := []interpret.Glyph{
		glyphAt("Name", 100, 570, 12),
		glyphAt("Value", 300, 570, 12),
		glyphAt("A", 100, 520, 12),
		glyphAt("Body text outside the table is long enough", 72, 300, 12),
	}
	lines := []Line{
		{Text: "Name", X0: 100, X1: 140, Y: 570, Size: 12, PageHeight: 792},
		{Text: "Value", X0: 300, X1: 330, Y: 570, Size: 12, PageHeight: 792},
		{Text: "A", X0: 100, X1: 120, Y: 520, Size: 12, PageHeight: 792},
		{Text: "Body text outside the table is long enough", X0: 72, X1: 400, Y: 300, Size: 12, PageHeight: 792},
	}

	tables, consumed := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("table count = %d, want 1", len(tables))
	}
	tb := tables[0]
	if len(tb.Cells) != 2 || len(tb.Cells[0]) != 3 {
		t.Fatalf("grid size = %dx%d, want 2x3", len(tb.Cells), len(tb.Cells[0]))
	}
	if tb.Cells[0][0].Text != "Name" || tb.Cells[1][0].Text != "A" {
		t.Errorf("cell association = %+v", tb.Cells)
	}
	if tb.Cells[0][0].RowSpan != 1 || tb.Cells[0][0].ColSpan != 1 {
		t.Errorf("plain cell span should be 1: %+v", tb.Cells[0][0])
	}
	if !consumed[0] || !consumed[2] {
		t.Error("text lines inside the table should be consumed")
	}
	if consumed[3] {
		t.Error("text lines outside the table should not be consumed")
	}
}

func TestDetectTableColSpan(t *testing.T) {
	// 2-row 3-column grid; an internal vertical divider is missing in the first row -> colspan 2.
	var segs []interpret.Seg
	for _, y := range []float64{600, 550, 500} {
		segs = append(segs, segAt(72, y, 620, y))
	}
	// Column lines at 72/255/438/620, but x=255 is missing in the first row (550..600)
	segs = append(segs, segAt(72, 500, 72, 600), segAt(620, 500, 620, 600))
	segs = append(segs, segAt(255, 500, 255, 550), segAt(438, 500, 438, 600))
	glyphs := []interpret.Glyph{
		glyphAt("Spans two columns", 100, 570, 12),
		glyphAt("Right", 460, 570, 12),
	}
	lines := []Line{
		{Text: "Spans two columns", X0: 100, X1: 240, Y: 570, Size: 12, PageHeight: 792},
		{Text: "Right", X0: 460, X1: 500, Y: 570, Size: 12, PageHeight: 792},
	}
	tables, _ := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("table count = %d, want 1", len(tables))
	}
	tb := tables[0]
	if tb.Cells[0][0].ColSpan != 2 || tb.Cells[0][0].Text != "Spans two columns" {
		t.Errorf("first cell should have colspan=2 and hold text: %+v", tb.Cells[0][0])
	}
	if tb.Cells[0][1].RowSpan != 0 || tb.Cells[0][1].ColSpan != 0 {
		t.Errorf("placeholder cell should be zero value: %+v", tb.Cells[0][1])
	}
	if tb.Cells[0][2].ColSpan != 1 || tb.Cells[0][2].Text != "Right" {
		t.Errorf("third column cell = %+v", tb.Cells[0][2])
	}
}

func TestDetectTableRowSpan(t *testing.T) {
	// 3-row 2-column grid; a horizontal segment is missing in the left column's first row -> rowspan 2.
	var segs []interpret.Seg
	// Horizontal lines: full lines at 600/525/500; 550 only in the right segment (no horizontal line between r0 and r1 in the left column)
	for _, y := range []float64{600, 525, 500} {
		segs = append(segs, segAt(72, y, 620, y))
	}
	segs = append(segs, segAt(346, 550, 620, 550))
	for _, x := range []float64{72, 346, 620} {
		segs = append(segs, segAt(x, 500, x, 600))
	}
	glyphs := []interpret.Glyph{
		glyphAt("Spans two rows", 100, 565, 12),
		glyphAt("Top right", 460, 565, 12),
	}
	lines := []Line{
		{Text: "Spans two rows", X0: 100, X1: 160, Y: 565, Size: 12, PageHeight: 792},
		{Text: "Top right", X0: 460, X1: 500, Y: 565, Size: 12, PageHeight: 792},
	}
	tables, _ := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("table count = %d, want 1", len(tables))
	}
	tb := tables[0]
	if tb.Cells[0][0].RowSpan != 2 || tb.Cells[0][0].Text != "Spans two rows" {
		t.Errorf("first cell should have rowspan=2 and hold text: %+v", tb.Cells[0][0])
	}
	if tb.Cells[1][0].RowSpan != 0 || tb.Cells[1][0].ColSpan != 0 {
		t.Errorf("r1c0 should be a placeholder cell covered by rowspan: %+v", tb.Cells[1][0])
	}
	if tb.Cells[2][0].RowSpan != 1 || tb.Cells[2][0].ColSpan != 1 {
		t.Errorf("r2c0 should be an independent holder cell: %+v", tb.Cells[2][0])
	}
}

func TestDetectSmallTable(t *testing.T) {
	// Small table: vertical lines are 40pt long (far below the old threshold 612x0.08=49pt) and should still be detected.
	var segs []interpret.Seg
	for _, y := range []float64{600, 580, 560} {
		segs = append(segs, segAt(72, y, 250, y))
	}
	for _, x := range []float64{72, 160, 250} {
		segs = append(segs, segAt(x, 560, x, 600))
	}
	glyphs := []interpret.Glyph{
		glyphAt("A", 80, 592, 8),
		glyphAt("B", 170, 592, 8),
	}
	lines := []Line{
		{Text: "A", X0: 80, X1: 100, Y: 592, Size: 8, PageHeight: 792},
		{Text: "B", X0: 170, X1: 190, Y: 592, Size: 8, PageHeight: 792},
	}
	tables, _ := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("small table should be detected, got %d", len(tables))
	}
	if len(tables[0].Cells) != 2 || len(tables[0].Cells[0]) != 2 {
		t.Errorf("unexpected grid size: %+v", tables[0].Cells)
	}
}

func TestDetectIsolatedVerticalRule(t *testing.T) {
	// An isolated vertical rule (decorative divider) next to a real table: the
	// rule forms a vertical-only connected component, which must be rejected
	// without disturbing the table (and without panicking on the component
	// sort, the regression this test pins).
	segs := []interpret.Seg{
		segAt(72, 600, 620, 600), segAt(72, 550, 620, 550), segAt(72, 500, 620, 500),
		segAt(72, 500, 72, 600), segAt(300, 500, 300, 600), segAt(620, 500, 620, 600),
		segAt(400, 100, 400, 300), // isolated vertical divider, touches no table rule
	}
	glyphs := []interpret.Glyph{
		glyphAt("Name", 100, 570, 12),
		glyphAt("A", 100, 520, 12),
	}
	lines := []Line{
		{Text: "Name", X0: 100, X1: 140, Y: 570, Size: 12, PageHeight: 792},
		{Text: "A", X0: 100, X1: 120, Y: 520, Size: 12, PageHeight: 792},
	}
	tables, _ := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("table should be detected despite the isolated rule, got %d", len(tables))
	}
	if len(tables[0].Cells) != 2 || len(tables[0].Cells[0]) != 2 {
		t.Errorf("unexpected grid: %+v", tables[0].Cells)
	}
}

func TestDetectTableRejectsDecorativeLines(t *testing.T) {
	// Single decorative horizontal line + arbitrary text: not a table.
	segs := []interpret.Seg{segAt(72, 300, 620, 300)}
	lines := []Line{
		{Text: "Ordinary body text is long enough", X0: 72, X1: 400, Y: 299, Size: 12, PageHeight: 792},
		{Text: "Another body line is also long enough", X0: 72, X1: 400, Y: 280, Size: 12, PageHeight: 792},
	}
	tables, consumed := DetectTables(segs, nil, lines, 612, 792)
	if len(tables) != 0 {
		t.Errorf("decorative line should not form a table: %d", len(tables))
	}
	if len(consumed) != 0 {
		t.Error("should not consume any text lines")
	}
}

func TestDetectTwoStackedTables(t *testing.T) {
	// Two stacked 2x2 tables sharing x range but with separated borders (the
	// dig2 shape): they must come out as two tables, each with its own clean
	// grid -- a shared-border merge previously fused them and swallowed the
	// caption between as a colspan row.
	var segs []interpret.Seg
	// Upper table: horizontal lines at 600/570/540, columns 72/300/528.
	for _, y := range []float64{600, 570, 540} {
		segs = append(segs, segAt(72, y, 528, y))
	}
	for _, x := range []float64{72, 300, 528} {
		segs = append(segs, segAt(x, 540, x, 600))
	}
	// Lower table: horizontal lines at 500/470/440, same columns; borders
	// offset by half a point so the merge tolerance is exercised at the gap.
	for _, y := range []float64{500, 470, 440} {
		segs = append(segs, segAt(72, y, 528, y))
	}
	for _, x := range []float64{72, 300, 528} {
		segs = append(segs, segAt(x, 440, x, 500))
	}
	glyphs := []interpret.Glyph{
		glyphAt("H1", 100, 585, 10), glyphAt("H2", 320, 585, 10),
		glyphAt("a", 100, 555, 10), glyphAt("b", 320, 555, 10),
		glyphAt("K1", 100, 485, 10), glyphAt("K2", 320, 485, 10),
		glyphAt("c", 100, 455, 10), glyphAt("d", 320, 455, 10),
	}
	lines := []Line{
		{Text: "H1 H2", X0: 100, X1: 360, Y: 585, Size: 10, PageHeight: 792},
		{Text: "a b", X0: 100, X1: 340, Y: 555, Size: 10, PageHeight: 792},
		{Text: "K1 K2", X0: 100, X1: 360, Y: 485, Size: 10, PageHeight: 792},
		{Text: "c d", X0: 100, X1: 340, Y: 455, Size: 10, PageHeight: 792},
	}
	tables, _ := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 2 {
		t.Fatalf("stacked tables should be separate, got %d", len(tables))
	}
	top, bot := tables[0], tables[1]
	if top.Cells[0][0].Text != "H1" || bot.Cells[0][0].Text != "K1" {
		t.Errorf("tables should be ordered top-down with own cells: %q / %q", top.Cells[0][0].Text, bot.Cells[0][0].Text)
	}
	for _, tb := range tables {
		if len(tb.Cells) != 2 || len(tb.Cells[0]) != 2 {
			t.Errorf("each table should be 2x2 without colspan inflation: %+v", tb.Cells)
		}
		for _, row := range tb.Cells {
			for _, c := range row {
				if c.ColSpan != 1 || c.RowSpan != 1 {
					t.Errorf("clean grid must have unit spans: %+v", c)
				}
			}
		}
	}
}

func TestShortSegmentsFiltered(t *testing.T) {
	// Short horizontal segments (below minimum length) are filtered out: no table.
	var segs []interpret.Seg
	for _, y := range []float64{600, 550, 500} {
		segs = append(segs, segAt(72, y, 120, y)) // 48pt < 612x0.12
	}
	for _, x := range []float64{72, 255, 438, 620} {
		segs = append(segs, segAt(x, 500, x, 600))
	}
	tables, _ := DetectTables(segs, nil, nil, 612, 792)
	if len(tables) != 0 {
		t.Errorf("short segments should not form a table: %d", len(tables))
	}
}

// glyphSeg builds a text segment (the input granularity of stream detection).
func glyphSeg(text string, x0, y, size float64) interpret.Glyph {
	w := float64(len([]rune(text))) * size * 0.55
	return interpret.Glyph{Text: text, X: x0, X1: x0 + w, Y: y, Size: size}
}

// TestDetectStreamTable checks a borderless table: a 3-row x 2-column
// column-aligned group (no ruling lines) with a corridor between 90 and 130;
// half-side lines of a two-column page and full-width body lines outside the
// group must not be misclassified.
func TestDetectStreamTable(t *testing.T) {
	var lines []Line
	var glyphs []interpret.Glyph
	// Table rows (descending Y): 3 rows, corridor [90,130].
	rows := []struct {
		left, right string
		y           float64
	}{
		{"Name", "Value", 600},
		{"A", "1", 570},
		{"B", "2", 540},
	}
	for _, r := range rows {
		l := glyphSeg(r.left, 40, r.y, 12)
		rr := glyphSeg(r.right, 140, r.y, 12)
		lines = append(lines, Line{Text: r.left + "  " + r.right, X0: 40, X1: 140 + float64(len([]rune(r.right)))*12*0.55, Y: r.y, Size: 12, PageHeight: 792})
		glyphs = append(glyphs, l, rr)
	}
	// Distractor 1: a half-side line of a two-column page (Y falls between table rows -- left column has only left-side content).
	lines = append(lines, Line{Text: "Left column has no right side", X0: 40, X1: 200, Y: 585, Size: 12, PageHeight: 792})
	glyphs = append(glyphs, glyphSeg("Left column has no right side", 40, 585, 12))
	// Distractor 2: full-width body line (lower Y, not contiguous with table rows).
	lines = append(lines, Line{Text: "This is ordinary body paragraph text long enough", X0: 40, X1: 400, Y: 480, Size: 12, PageHeight: 792})
	glyphs = append(glyphs, glyphSeg("This is ordinary body paragraph text long enough", 40, 480, 12))

	tables, consumed := DetectStreamTables(lines, glyphs, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("stream table count = %d, want 1", len(tables))
	}
	tb := tables[0]
	cols := len(tb.Cells[0])
	if cols != 2 {
		t.Fatalf("column count = %d, want 2", cols)
	}
	if len(tb.Cells) < 3 {
		t.Fatalf("row count = %d, want >= 3", len(tb.Cells))
	}
	if tb.Cells[0][0].Text != "Name" || tb.Cells[0][1].Text != "Value" {
		t.Errorf("header cells = %q / %q", tb.Cells[0][0].Text, tb.Cells[0][1].Text)
	}
	if tb.Cells[2][1].Text != "2" {
		t.Errorf("data cell = %q", tb.Cells[2][1].Text)
	}
	// Consumed lines: the 3 table rows are consumed, distractor lines are not.
	consumedCount := 0
	for _, c := range consumed {
		if c {
			consumedCount++
		}
	}
	if consumedCount != 3 {
		t.Errorf("consumed lines = %d, want 3", consumedCount)
	}
}

// TestDetectStreamRejectsParagraph checks that indented paragraphs and
// scattered lines do not form tables: it must return empty without persistent
// corridors (the core guard against multi-column/indent misdetection).
func TestDetectStreamRejectsParagraph(t *testing.T) {
	var lines []Line
	var glyphs []interpret.Glyph
	// Full-width body lines: ragged right edge, no consistent internal corridor.
	for i, y := range []float64{600, 570, 540} {
		text := []string{"This is a long first body text line", "Second line has a different length", "Third differs"}[i]
		l := glyphSeg(text, 40, y, 12)
		lines = append(lines, Line{Text: text, X0: 40, X1: 40 + float64(len([]rune(text)))*12*0.55, Y: y, Size: 12, PageHeight: 792})
		glyphs = append(glyphs, l)
	}
	tables, _ := DetectStreamTables(lines, glyphs, 612, 792)
	if len(tables) != 0 {
		t.Fatalf("paragraph misclassified as stream table: %d, want 0", len(tables))
	}
}

// TestHeaderRowsBoldLeading: leading rows whose characters are majority-bold
// become header rows (multi-level = consecutive bold rows); a whole-bold
// table carries no header signal.
func TestHeaderRowsBoldLeading(t *testing.T) {
	grid := func(headerFont string) ([]interpret.Seg, []interpret.Glyph, []Line) {
		var segs []interpret.Seg
		for _, y := range []float64{600, 550, 500} {
			segs = append(segs, segAt(72, y, 620, y))
		}
		for _, x := range []float64{72, 255, 620} {
			segs = append(segs, segAt(x, 500, x, 600))
		}
		glyphs := []interpret.Glyph{
			glyphAtFont("Name", 100, 570, 12, headerFont),
			glyphAtFont("Value", 300, 570, 12, headerFont),
			glyphAtFont("A", 100, 520, 12, "Times-Roman"),
			glyphAtFont("B", 300, 520, 12, "Times-Roman"),
		}
		lines := []Line{
			{Text: "Name", X0: 100, X1: 140, Y: 570, Size: 12, PageHeight: 792},
			{Text: "Value", X0: 300, X1: 330, Y: 570, Size: 12, PageHeight: 792},
			{Text: "A", X0: 100, X1: 120, Y: 520, Size: 12, PageHeight: 792},
			{Text: "B", X0: 300, X1: 320, Y: 520, Size: 12, PageHeight: 792},
		}
		return segs, glyphs, lines
	}

	segs, glyphs, lines := grid("Times-Bold")
	tables, _ := DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("table count = %d", len(tables))
	}
	if !tables[0].Cells[0][0].Header || !tables[0].Cells[0][1].Header {
		t.Errorf("bold header row not flagged: %+v", tables[0].Cells[0])
	}
	if tables[0].Cells[1][0].Header {
		t.Errorf("regular row flagged as header: %+v", tables[0].Cells[1])
	}

	// Whole-bold table: no confident header signal.
	segs, glyphs, lines = grid("Times-Bold")
	for i := range glyphs {
		glyphs[i].FontName = "Times-Bold"
	}
	for i := range lines {
		lines[i].FontName = "Times-Bold"
	}
	tables, _ = DetectTables(segs, glyphs, lines, 612, 792)
	if len(tables) != 1 {
		t.Fatalf("all-bold table count = %d", len(tables))
	}
	for r, row := range tables[0].Cells {
		for c, cell := range row {
			if cell.Header {
				t.Errorf("all-bold table flagged header at %d,%d", r, c)
			}
		}
	}
}

func glyphAtFont(text string, x0, y, size float64, font string) interpret.Glyph {
	g := glyphAt(text, x0, y, size)
	g.FontName = font
	return g
}
