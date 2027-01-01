package assemble

import (
	"fmt"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/interpret"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

func lineAt(y, size float64, pageH float64, text string, page int) Line {
	return Line{Text: text, Y: y, Size: size, Page: page, PageWidth: 612, PageHeight: pageH, X0: 72, X1: 72 + float64(len(text))*size*0.5}
}

func TestEdgeZoneAndRepeat(t *testing.T) {
	// 3 pages: pages 1/2 repeat "Company Report" at top, page 3 has unique top text.
	pages := [][]Line{
		{lineAt(760, 8, 792, "Company Report", 1), lineAt(650, 12, 792, "Body text one here", 1), lineAt(40, 10, 792, "1", 1)},
		{lineAt(760, 8, 792, "Company Report", 2), lineAt(650, 12, 792, "Body text two here", 2), lineAt(40, 10, 792, "2", 2)},
		{lineAt(760, 8, 792, "Unique top line", 3), lineAt(650, 12, 792, "Body text three", 3), lineAt(40, 10, 792, "3", 3)},
	}
	out := Classify(pages)

	if out[0][0].Kind != KindHeader {
		t.Errorf("repeated header kind = %v, want header", out[0][0].Kind)
	}
	if out[2][0].Kind != KindBody {
		t.Errorf("non-repeated top line kind = %v, want body", out[2][0].Kind)
	}
	if out[0][2].Kind != KindFooter || out[1][2].Kind != KindFooter {
		t.Errorf("page number lines kind = %v %v, want footer", out[0][2].Kind, out[1][2].Kind)
	}
	if out[0][1].Kind != KindBody {
		t.Errorf("body line kind = %v, want body", out[0][1].Kind)
	}
}

func TestTitleLevels(t *testing.T) {
	// Base size 12: titles at 24 (level 1) and 16 (level 2), body at 12.
	pages := [][]Line{
		{
			lineAt(700, 24, 792, "Annual Report", 1),
			lineAt(650, 12, 792, "The quick brown fox jumps over the lazy dog", 1),
		},
		{
			lineAt(700, 16, 792, "Chapter Two", 2),
			lineAt(650, 12, 792, "Body paragraph follows right here now", 2),
		},
	}
	out := Classify(pages)
	if out[0][0].Kind != KindTitle || !out[0][0].DocTitle || out[0][0].Level != 1 {
		t.Errorf("top tier = %+v, want document title", out[0][0])
	}
	if out[1][0].Kind != KindTitle || out[1][0].DocTitle || out[1][0].Level != 2 {
		t.Errorf("second tier = %+v, want level 2 title", out[1][0])
	}
	if out[0][1].Kind != KindBody {
		t.Errorf("base size line = %+v, want body", out[0][1])
	}
}

func TestNumberedNestingBelowDocTitle(t *testing.T) {
	// Numbered headings strictly below the document title band nest under it
	// (+1); a lone numbered heading (no title band) keeps the numbering depth.
	pages := [][]Line{
		{
			lineAt(700, 18, 792, "Design Document", 1), // title band
			lineAt(650, 12, 792, "1 Overview", 1),      // numbered below -> 2
			lineAt(650, 10, 792, "The quick brown fox jumps over", 1),
			lineAt(630, 10, 792, "Second body line for the base size", 1),
		},
		{
			lineAt(700, 14, 792, "2.1 Details", 2), // numbered below -> 3
			lineAt(650, 10, 792, "Body paragraph follows right here", 2),
		},
	}
	out := Classify(pages)
	if out[0][0].Kind != KindTitle || !out[0][0].DocTitle || out[0][0].Level != 1 {
		t.Errorf("title = %+v, want DocTitle level 1", out[0][0])
	}
	if out[0][1].Kind != KindTitle || out[0][1].Level != 2 {
		t.Errorf("numbered below title = %+v, want level 2", out[0][1])
	}
	if out[1][0].Kind != KindTitle || out[1][0].Level != 3 {
		t.Errorf("depth-2 numbered below title = %+v, want level 3", out[1][0])
	}

	// Peer case: no unnumbered title band, so the numbering depth stands.
	pages2 := [][]Line{
		{
			lineAt(700, 16, 792, "1 Overview", 1),
			lineAt(650, 10, 792, "Body text for the base font size", 1),
			lineAt(630, 10, 792, "More body text for the base size", 1),
		},
	}
	out2 := Classify(pages2)
	if out2[0][0].Kind != KindTitle || out2[0][0].Level != 1 {
		t.Errorf("lone numbered title = %+v, want level 1 (no title band)", out2[0][0])
	}
}

func TestListDetection(t *testing.T) {
	pages := [][]Line{
		{
			lineAt(650, 12, 792, "• Bullet item text here", 1),
			lineAt(630, 12, 792, "1. Numbered item text", 1),
			lineAt(610, 12, 792, "一、中文序号项目", 1),
			lineAt(590, 12, 792, "Plain paragraph without marker", 1),
		},
	}
	out := Classify(pages)
	want := []bool{true, true, true, false}
	for i, w := range want {
		if out[0][i].List != w {
			t.Errorf("line %d List = %v, want %v", i, out[0][i].List, w)
		}
	}
	if out[0][0].ListText != "Bullet item text here" {
		t.Errorf("bullet prefix stripped = %q", out[0][0].ListText)
	}
	if out[0][1].ListText != "Numbered item text" {
		t.Errorf("number prefix stripped = %q", out[0][1].ListText)
	}
	if out[0][2].ListText != "中文序号项目" {
		t.Errorf("Chinese number prefix stripped = %q", out[0][2].ListText)
	}
	orderedWants := []bool{false, true, true}
	for i, w := range orderedWants {
		if out[0][i].ListOrdered != w {
			t.Errorf("line %d ListOrdered = %v, want %v", i, out[0][i].ListOrdered, w)
		}
	}
}

func TestBaseFontSizeMode(t *testing.T) {
	pages := [][]Line{
		{lineAt(650, 12, 792, "Body line number one", 1), lineAt(620, 12, 792, "Body line number two", 1)},
		{lineAt(650, 12, 792, "Body line number three", 2), lineAt(620, 24, 792, "Big Title Here", 2)},
	}
	if got := BaseFontSize(pages); got != 12 {
		t.Errorf("base font size = %v, want 12 (mode)", got)
	}
}

func TestDisplayMathExcludedFromTitles(t *testing.T) {
	pages := [][]Line{
		{
			lineAt(695, 20, 792, "—————", 1),                          // pure decorative symbols must not claim DocTitle
			lineAt(680, 18, 792, "f(x) = ∑ a_i x^i (1.2)", 1),         // display math with equation number
			lineAt(665, 18, 792, "∀x ∈ R, g(x) ≥ 0", 1),               // pure formula line
			lineAt(650, 18, 792, "On α-Convex Functions", 1),          // real title with Greek letters
			lineAt(630, 14, 792, "2.1 Properties of L_p = Spaces", 1), // explicitly numbered title is exempt
			lineAt(610, 14, 792, "C++ Memory Model", 1),               // ordinary Chinese/English title
			lineAt(580, 10, 792, "Body text establishing base font size here.", 1),
			lineAt(560, 10, 792, "Second body line establishing base font size.", 1),
			lineAt(540, 10, 792, "Third body line establishing base font size.", 1),
			lineAt(520, 10, 792, "Fourth body line establishing base font size.", 1),
		},
	}
	out := Classify(pages)
	if out[0][0].Kind == KindTitle {
		t.Errorf("symbol-only line = %+v, want not title", out[0][0])
	}
	if out[0][1].Kind == KindTitle {
		t.Errorf("equation line with trailing number = %+v, want not title", out[0][1])
	}
	if out[0][2].Kind == KindTitle {
		t.Errorf("formula-only line = %+v, want not title", out[0][2])
	}
	if out[0][3].Kind != KindTitle || !out[0][3].DocTitle {
		t.Errorf("real title should be DocTitle: %+v", out[0][3])
	}
	if out[0][4].Kind != KindTitle || out[0][4].Level != 3 {
		// Numbering depth 2 nested under the 18pt document title band: 2 + 1.
		t.Errorf("explicitly numbered title should nest below the doc title: %+v", out[0][4])
	}
	if out[0][5].Kind != KindTitle {
		t.Errorf("ordinary title containing C++ should be kept: %+v", out[0][5])
	}
}

func TestOrderColumnsFourColsAndNested(t *testing.T) {
	// 4-column layout, glyph level: each column's lines must come out together
	// (block growth keeps columns separate, traversal orders left to right).
	mkGlyph := func(x, y float64, text string) interpret.Glyph {
		return interpret.Glyph{Text: text, X: x, X1: x + float64(len(text))*10*0.5, Y: y, Size: 10}
	}
	var glyphs []interpret.Glyph
	xs := []float64{20, 260, 500, 740}
	names := []string{"c1", "c2", "c3", "c4"}
	for r := 0; r < 3; r++ {
		y := 700.0 - float64(r)*12
		for ci, x := range xs {
			glyphs = append(glyphs, mkGlyph(x, y, names[ci]+"-"+string(rune('a'+r))))
		}
	}
	out := GroupLinesOrdered(glyphs, 1, 1000, 800)
	want := []string{
		"c1-a", "c1-b", "c1-c",
		"c2-a", "c2-b", "c2-c",
		"c3-a", "c3-b", "c3-c",
		"c4-a", "c4-b", "c4-c",
	}
	if len(out) != len(want) {
		t.Fatalf("line count = %d, want %d", len(out), len(want))
	}
	for i, w := range want {
		if out[i].Text != w {
			t.Errorf("4-column order[%d] = %q, want %q", i, out[i].Text, w)
		}
	}
}

// TestDotlessNumberedBodySize: dotless numbered headings at body size in
// regular font are candidates ("1 Introduction" is invisible to the size and
// style gates); the dotted form stays a list item, and numbered noise tails
// (sentence-final period, trailing digit) are rejected.
func TestDotlessNumberedBodySize(t *testing.T) {
	pages := [][]Line{
		{
			lineAt(700, 12, 792, "1 Introduction", 1),
			lineAt(650, 12, 792, "The quick brown fox jumps over the lazy dog", 1),
			lineAt(600, 12, 792, "2.1 Related work", 1),
		},
	}
	out := Classify(pages)
	if out[0][0].Kind != KindTitle || out[0][0].Level != 1 {
		t.Errorf("dotless numbered body-size line = %+v, want level-1 title", out[0][0])
	}
	if out[0][2].Kind != KindTitle || out[0][2].Level != 2 {
		t.Errorf("deep dotless numbered line = %+v, want level-2 title", out[0][2])
	}
	noise := [][]Line{
		{lineAt(700, 12, 792, "1 IARC. IARC monographs on the evaluation of carcinogenic risks.", 1)},
		{lineAt(700, 12, 792, "16 June 2010", 1)},
		{lineAt(700, 12, 792, "1. First procedural step", 1)},
	}
	on := Classify(noise)
	for i, lines := range on {
		if lines[0].Kind == KindTitle {
			t.Errorf("noise line %d (%q) became a title: %+v", i, noise[i][0].Text, lines[0])
		}
	}
}

// TestFontTieDeterministic: the per-line font share and the document-level
// mode computations break ties deterministically (map iteration order must
// not decide BaseFontSize, dominantBodyFont, or Line.FontName -- all three
// feed the heading style signal). A line mixing two fonts 5:5 keeps one
// attributed font across parses, and a size-mode tie keeps one base size.
func TestFontTieDeterministic(t *testing.T) {
	pages := [][]Line{
		{
			mixFontLine("Courier-Bold", "Times-Roman"),
			{Text: "body sentence one here", X0: 50, X1: 180, Y: 300, Size: 10, Page: 1, PageHeight: 792, FontName: "Times-Roman"},
			{Text: "body sentence two here", X0: 50, X1: 180, Y: 286, Size: 10, Page: 1, PageHeight: 792, FontName: "Times-Roman"},
		},
	}
	sig := func() string {
		s := ""
		for _, lines := range Classify(pages) {
			for _, cl := range lines {
				s += fmt.Sprintf("%d.%d.%q;", cl.Kind, cl.Level, cl.FontName)
			}
		}
		return s
	}
	first := sig()
	for i := 0; i < 8; i++ {
		if again := sig(); again != first {
			t.Errorf("classification flickered on tie input (iteration %d)", i)
		}
	}
	if bs := BaseFontSize(pages); bs != 10 {
		t.Errorf("base size = %v, want 10 (smaller key wins ties)", bs)
	}
	// The 5:5 tie line attributes Courier-Bold (lexicographically smallest
	// share winner) — the deterministic regression point.
	out := Classify(pages)
	if got := out[0][0].FontName; got != "Courier-Bold" {
		t.Errorf("tie line font = %q, want Courier-Bold", got)
	}
}

// mixFontLine builds one line whose characters split 5:5 across two fonts
// (the ZapfDingbats sample-row shape that exposed the map-order flicker).
func mixFontLine(fontA, fontB string) Line {
	text := "abcde.fghi"
	glyphs := make([]interpret.Glyph, 0, len([]rune(text)))
	for i, r := range []rune(text) {
		font := fontA
		if i >= 5 {
			font = fontB
		}
		glyphs = append(glyphs, interpret.Glyph{X: 50 + float64(i)*5, X1: 55 + float64(i)*5, Y: 400, Size: 10, Text: string(r), FontName: font})
	}
	return buildLine(glyphs, 1, 612, 792)
}

// TestStructListTieDeterministic: a body line whose marks split evenly
// between two /LI items keeps one dominant item across calls (map iteration
// order must not decide it; the smaller item identity wins ties).
func TestStructListTieDeterministic(t *testing.T) {
	lists := map[int64]syntax.ListMark{
		101: {Item: 7, Level: 0, Ordered: true},
		202: {Item: 3, Level: 0, Ordered: false},
	}
	for i := 0; i < 16; i++ {
		classified := [][]ClassifiedLine{{
			{Text: "item text", Kind: KindBody, Marks: map[int64]int{101: 2, 202: 2}},
		}}
		ApplyStructLists(classified, lists)
		cl := classified[0][0]
		if !cl.List || cl.ListOrdered {
			t.Fatalf("iteration %d: dominant list item listed=%v ordered=%v, want item 3 (unordered, smaller identity wins ties)", i, cl.List, cl.ListOrdered)
		}
	}
}
