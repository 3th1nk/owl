package assemble

import (
	"testing"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

func mkGlyph(x, y float64, size float64, text string) interpret.Glyph {
	return interpret.Glyph{Text: text, X: x, X1: x + float64(len([]rune(text)))*size*0.5, Y: y, Size: size}
}

// A two-column page with the columns sharing baselines: the left column's
// lines must come out together, then the right column's (block growth keeps
// the columns separate because glyphs never x-overlap across the gutter; the
// traversal emits the left block first by rule 2).
func TestGroupLinesOrderedTwoColumns(t *testing.T) {
	var glyphs []interpret.Glyph
	for r, y := range []float64{700, 688, 676} {
		glyphs = append(glyphs, mkGlyph(100, y, 10, "left"+string(rune('a'+r))))
		glyphs = append(glyphs, mkGlyph(350, y, 10, "right"+string(rune('a'+r))))
	}
	out := GroupLinesOrdered(glyphs, 1, 612, 792)
	want := []string{"lefta", "leftb", "leftc", "righta", "rightb", "rightc"}
	if len(out) != len(want) {
		t.Fatalf("line count = %d, want %d", len(out), len(want))
	}
	for i, w := range want {
		if out[i].Text != w {
			t.Errorf("order[%d] = %q, want %q", i, out[i].Text, w)
		}
	}
}

// A two-column page with a narrow gutter (~11pt on 8pt text, the PMC
// geometry): columns must still separate -- the empty-band xy-cut this
// replaces needed a wider gutter than the page provides.
func TestGroupLinesOrderedNarrowGutter(t *testing.T) {
	var glyphs []interpret.Glyph
	for r := 0; r < 3; r++ {
		y := 700.0 - float64(r)*10
		glyphs = append(glyphs, mkGlyph(50, y, 8, "left-column-line"))
		glyphs = append(glyphs, mkGlyph(283, y, 8, "right-column-line"))
	}
	out := GroupLinesOrdered(glyphs, 1, 595, 842)
	want := []string{"left-column-line", "left-column-line", "left-column-line", "right-column-line", "right-column-line", "right-column-line"}
	if len(out) != len(want) {
		t.Fatalf("line count = %d, want %d", len(out), len(want))
	}
	for i, w := range want {
		if out[i].Text != w {
			t.Errorf("order[%d] = %q, want %q", i, out[i].Text, w)
		}
	}
}

// A large-font full-width title above a two-column body: title first, then
// left column, then right column (the title spans both columns so rule 1
// orders it before them; the font-size tolerance keeps it out of the body
// block).
func TestGroupLinesOrderedTitleAboveColumns(t *testing.T) {
	glyphs := []interpret.Glyph{mkGlyph(72, 720, 20, "Big Title")}
	for r, y := range []float64{680, 668, 656} {
		glyphs = append(glyphs, mkGlyph(60, y, 10, "L"+string(rune('0'+r))))
		glyphs = append(glyphs, mkGlyph(300, y, 10, "R"+string(rune('0'+r))))
	}
	out := GroupLinesOrdered(glyphs, 1, 612, 792)
	want := []string{"Big Title", "L0", "L1", "L2", "R0", "R1", "R2"}
	if len(out) != len(want) {
		t.Fatalf("line count = %d, want %d", len(out), len(want))
	}
	for i, w := range want {
		if out[i].Text != w {
			t.Errorf("order[%d] = %q, want %q", i, out[i].Text, w)
		}
	}
}

func TestGroupLinesOrderedTitleAboveColumnsNarrowTitle(t *testing.T) {
	// A narrow title that does not span the columns still reads first: the
	// below-starting extension phase widens its extended box over the columns
	// (poppler "extend in x without hitting neighbours"), so neither rule
	// places the columns ahead of it.
	glyphs := []interpret.Glyph{mkGlyph(100, 720, 20, "Big Title")}
	for r, y := range []float64{680, 668, 656} {
		glyphs = append(glyphs, mkGlyph(60, y, 10, "L"+string(rune('0'+r))))
		glyphs = append(glyphs, mkGlyph(300, y, 10, "R"+string(rune('0'+r))))
	}
	out := GroupLinesOrdered(glyphs, 1, 612, 792)
	want := []string{"Big Title", "L0", "L1", "L2", "R0", "R1", "R2"}
	if len(out) != len(want) {
		t.Fatalf("line count = %d, want %d", len(out), len(want))
	}
	for i, w := range want {
		if out[i].Text != w {
			t.Errorf("order[%d] = %q, want %q", i, out[i].Text, w)
		}
	}
}

// A table row of three cells on one baseline with wide gaps (the canvas
// geometry): each cell becomes its own line and rows read row-major --
// poppler's own output shape for such tables.
func TestGroupLinesOrderedTableCells(t *testing.T) {
	var glyphs []interpret.Glyph
	rows := []struct {
		y   float64
		cel []string
	}{
		{708, []string{"Name", "Type", "Default"}},
		{695, []string{"width", "unsigned", "300"}},
		{682, []string{"height", "unsigned", "150"}},
	}
	xs := []float64{50, 121, 199}
	for _, row := range rows {
		for ci, c := range row.cel {
			glyphs = append(glyphs, mkGlyph(xs[ci], row.y, 8.5, c))
		}
	}
	out := GroupLinesOrdered(glyphs, 1, 612, 792)
	want := []string{"Name", "Type", "Default", "width", "unsigned", "300", "height", "unsigned", "150"}
	if len(out) != len(want) {
		t.Fatalf("line count = %d, want %d", len(out), len(want))
	}
	for i, w := range want {
		if out[i].Text != w {
			t.Errorf("order[%d] = %q, want %q", i, out[i].Text, w)
		}
	}
}

// Two overlapping shows on one baseline (drawing labels): the overlap stop
// keeps them in separate lines instead of x-interleaving their characters.
func TestGroupLinesOrderedOverlappingLabels(t *testing.T) {
	a := interpret.Glyph{Text: "SEE SHEETS 4 AND 6", X: 100, X1: 220, Y: 400, Size: 8}
	b := interpret.Glyph{Text: "0.036 MAX.", X: 130, X1: 190, Y: 400, Size: 8}
	out := GroupLinesOrdered([]interpret.Glyph{a, b}, 1, 612, 792)
	got := map[string]bool{}
	for _, l := range out {
		got[l.Text] = true
	}
	if len(out) != 2 || !got["SEE SHEETS 4 AND 6"] || !got["0.036 MAX."] {
		t.Errorf("overlapping labels = %v, want two intact lines", out)
	}
}

// A zero-advance combining mark overlapping the previous show is absorbed
// into its line (poppler addCombining), not split off.
func TestGroupLinesAbsorbsCombiningMark(t *testing.T) {
	base := interpret.Glyph{Text: "e", X: 100, X1: 105, Y: 400, Size: 10}
	mark := interpret.Glyph{Text: "\u0301", X: 100, X1: 100, Y: 400, Size: 10}
	out := GroupLinesOrdered([]interpret.Glyph{base, mark}, 1, 612, 792)
	if len(out) != 1 || out[0].Text != "e\u0301" {
		t.Errorf("mark absorption = %+v, want one line \"e\\u0301\"", out)
	}
}

// TestOutlierBoundaryAbsorbs: a right-side outlier at EXACTLY minColSpacing2
// (one em -- the LaTeX section-number gap) joins the block; beyond it still
// separates. Measured on arXiv: numbered headings whose number and text sit
// exactly one em apart were split into two blocks, and the lone-number
// fragment failed outline re-leveling (133 exact-level misses).
func TestOutlierBoundaryAbsorbs(t *testing.T) {
	g := func(x, x1 float64, text string) interpret.Glyph {
		return interpret.Glyph{X: x, X1: x1, Y: 400, Size: 10, Text: text}
	}
	merged := GroupLinesOrdered([]interpret.Glyph{
		g(50, 60, "3.1"),
		g(70, 95, "Related work"), // gap = col2 exactly (10 = 1.0 x 10)
	}, 1, 612, 792)
	if len(merged) != 1 || merged[0].Text != "3.1 Related work" {
		t.Errorf("boundary outlier not absorbed: %d lines %v", len(merged), merged)
	}
	split := GroupLinesOrdered([]interpret.Glyph{
		g(50, 60, "3.1"),
		g(70.1, 95, "Related work"), // just beyond col2: column-distance
	}, 1, 612, 792)
	if len(split) != 2 {
		t.Errorf("beyond-boundary outlier absorbed: %d lines %v", len(split), split)
	}
}
