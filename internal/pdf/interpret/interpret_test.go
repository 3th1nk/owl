package interpret

import (
	"context"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/font"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// ToUnicode: byte codes -> Chinese characters.
const testCMap = `beginbfchar
<4142> <4E2D>
<4243> <6587>
endbfchar`

func testFont(name string) *font.Font {
	if name == "F1" {
		// CID 0x4142 -> width 500, 0x4243 -> width 600, for advance assertions.
		widths := font.ParseCIDWidths(1000, []font.WidthEntry{
			{First: 0x4142, Last: 0x4142, Single: 500},
			{First: 0x4243, Last: 0x4243, Single: 600},
		})
		return font.FromDict("Type0", "", nil, widths, []byte(testCMap), nil)
	}
	return nil
}

func TestTdTjText(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, testFont, 1000)
	content := "BT /F1 12 Tf 100 700 Td <41424243> Tj ET"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 1 {
		t.Fatalf("glyph count = %d, want 1", len(glyphs))
	}
	g := glyphs[0]
	if g.Text != "中文" || g.X != 100 || g.Y != 700 {
		t.Errorf("glyph = %+v", g)
	}
	if g.Size != 12 {
		t.Errorf("font size = %v, want 12", g.Size)
	}
	if g.FontRef != "F1" {
		t.Errorf("font name = %q", g.FontRef)
	}
}

func TestTJArray(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, testFont, 1000)
	content := "BT /F1 10 Tf 0 0 Td [<4142> -100 <41424243>] TJ ET"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 2 {
		t.Fatalf("glyph count = %d, want 2 (one per TJ segment)", len(glyphs))
	}
	if glyphs[0].Text != "中" || glyphs[1].Text != "中文" {
		t.Errorf("TJ segment text = %q %q", glyphs[0].Text, glyphs[1].Text)
	}
	// First run has one CID: 500/1000 x 10pt = 5pt.
	if got := glyphs[0].X1 - glyphs[0].X; got < 4.99 || got > 5.01 {
		t.Errorf("advance width = %v, want 5pt", got)
	}
	// TJ offset -100: 100/1000 x 10pt = 1pt positive gap.
	if got := glyphs[1].X - glyphs[0].X1; got < 0.99 || got > 1.01 {
		t.Errorf("TJ offset = %v, want 1pt gap between segments", got)
	}
}

func TestLineBreakWithQuote(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, testFont, 1000)
	content := "BT /F1 10 Tf 20 30 Td 15 TL <4142> Tj ' <4243> Tj ET"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 2 {
		t.Fatalf("glyph count = %d, want 2", len(glyphs))
	}
	// ' moves Tm down one line (-TL = -15).
	if glyphs[0].Y != 30 || glyphs[1].Y != 15 {
		t.Errorf("line Y = %v %v, want 30 15", glyphs[0].Y, glyphs[1].Y)
	}
}

func TestGraphicsStateStack(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, testFont, 1000)
	content := "q 2 0 0 2 0 0 cm BT /F1 5 Tf 10 10 Td <41424243> Tj ET Q BT /F1 5 Tf 10 10 Td <41424243> Tj ET"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 2 {
		t.Fatalf("glyph count = %d", len(glyphs))
	}
	// cm doubles coordinates; Q restores the original coordinates.
	if glyphs[0].X != 20 || glyphs[1].X != 10 {
		t.Errorf("transformed X = %v %v, want 20 10", glyphs[0].X, glyphs[1].X)
	}
}

func TestPathStrokeCollect(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	// Stroked line segment + stroked rectangle.
	content := "100 500 m 300 500 l S\n" +
		"100 400 200 20 re S\n" +
		"50 50 m 60 60 l n\n" // n produces no segments
	in.Run([]byte(content), nil)
	segs := in.Paths()
	if len(segs) != 5 { // 1 line + 4 rectangle edges
		t.Fatalf("segment count = %d, want 5", len(segs))
	}
	if segs[0].X0 != 100 || segs[0].Y0 != 500 || segs[0].X1 != 300 || segs[0].Y1 != 500 {
		t.Errorf("line segment = %+v", segs[0])
	}
	// Thin filled rectangles also produce segments.
	in2 := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in2.Run([]byte("100 200 200 2 re f\n"), nil)
	if len(in2.Paths()) != 4 {
		t.Errorf("thin filled rect should produce 4 edges, got %d", len(in2.Paths()))
	}
	// Thick filled rectangles produce no segments (background blocks).
	in3 := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in3.Run([]byte("100 200 200 100 re f\n"), nil)
	if len(in3.Paths()) != 0 {
		t.Errorf("thick filled rect should produce no segments, got %d", len(in3.Paths()))
	}
}

func TestPathCTMTransform(t *testing.T) {
	in := New([6]float64{2, 0, 0, 2, 10, 10}, nil, 100)
	in.Run([]byte("100 100 m 200 100 l S\n"), nil)
	segs := in.Paths()
	if len(segs) != 1 {
		t.Fatalf("segment count = %d", len(segs))
	}
	// CTM translate/scale: (100,100) -> (210,210), (200,100) -> (410,210).
	if segs[0].X0 != 210 || segs[0].Y0 != 210 || segs[0].X1 != 410 {
		t.Errorf("CTM transform = %+v", segs[0])
	}
}

func TestFormXObjectRecursion(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, testFont, 1000)
	// Form font: direct WinAnsi mapping.
	localFonts := func(name string) *font.Font {
		if name == "Fx1" {
			return &font.Font{Kind: font.KindSimple, Encoding: "WinAnsiEncoding"}
		}
		return nil
	}
	// Form content: local font draws "FORM" at (50, 80); /Matrix translates (10, 5).
	in.forms = func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		if name == "Form1" {
			return []byte("BT /Fx1 8 Tf 50 80 Td (FORM) Tj ET"), [6]float64{1, 0, 0, 1, 10, 5}, localFonts, nil, nil, "Form1", true
		}
		return nil, [6]float64{}, nil, nil, nil, nil, false
	}
	// Page stream references Form; missing reference (Missing) is skipped.
	in.Run([]byte("BT /F1 10 Tf 0 0 Td <41424243> Tj ET /Form1 Do /Missing Do ET"), nil)

	glyphs := in.Glyphs()
	if len(glyphs) != 2 {
		t.Fatalf("glyph count = %d, want 2 (page + Form)", len(glyphs))
	}
	form := glyphs[1]
	if form.Text != "FORM" {
		t.Errorf("Form text = %+v", form)
	}
	// Form coordinates = local (50,80) + /Matrix (10,5).
	if form.X != 60 || form.Y != 85 {
		t.Errorf("Form coordinates = %v %v, want 60 85", form.X, form.Y)
	}
}

func TestNilFontResolver(t *testing.T) {
	// New(nil) when page resources are missing: decoding falls back to Latin-1 instead of calling a nil func and panicking.
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.Run([]byte("BT /F1 12 Tf 72 700 Td (Hi) Tj ET"), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 1 || glyphs[0].Text != "Hi" {
		t.Errorf("nil font resolver decode = %+v", glyphs)
	}
}

func TestRunOrphanDelimiter(t *testing.T) {
	// Orphan `]` in operator position (excluded by isRegularContent): it once
	// caused a zero-advance infinite loop; now it forces advancement to finish.
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.Run([]byte("BT 1 0 0 1 0 0 Tm ]] ]] (Hi) Tj ET"), nil)
	if len(in.Glyphs()) != 1 || in.Glyphs()[0].Text != "Hi" {
		t.Errorf("decode after stray ] = %+v", in.Glyphs())
	}
}

func TestParseOperandStrayDelimiter(t *testing.T) {
	// Stray `)` inside an array: an empty token from parseOperand once did not
	// advance, looping the array parser in place (root cause of the full-corpus
	// images_1bit_grayscale hang).
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.Run([]byte("BT [ 1 2 ) 3 ] TJ ET"), nil)
}

func TestFormCycle(t *testing.T) {
	// Form cycle A -> B -> A: depth limits do not bound breadth; it once
	// expanded glyphs exponentially and hung; activeForms cycle pruning
	// terminates it in bounded time.
	forms := func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		switch name {
		case "A":
			return []byte("/B Do"), [6]float64{1, 0, 0, 1, 0, 0}, nil, nil, nil, "A", true
		case "B":
			return []byte("/A Do (X) Tj"), [6]float64{1, 0, 0, 1, 0, 0}, nil, nil, nil, "B", true
		}
		return nil, [6]float64{}, nil, nil, nil, nil, false
	}
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.SetForms(forms)
	in.Run([]byte("/A Do"), nil)
	// A is pruned at A -> B; B's Tj emits once.
	if len(in.Glyphs()) != 1 || in.Glyphs()[0].Text != "X" {
		t.Errorf("output after Form cycle pruning = %+v", in.Glyphs())
	}
}

func TestRunContextCancel(t *testing.T) {
	// Cancelled ctx: Run exits early and records the reason; collected Glyphs are kept.
	ctx, cancel := context.WithCancel(context.Background())
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.SetContext(ctx)
	in.Run([]byte("(A) Tj"), nil)
	cancel()
	in.Run([]byte("(B) Tj"), nil)
	if in.Err() == nil {
		t.Fatal("Run should record cancellation reason after cancel")
	}
	if len(in.Glyphs()) != 1 || in.Glyphs()[0].Text != "A" {
		t.Errorf("glyphs before cancel should be preserved: %+v", in.Glyphs())
	}
}

func TestNestedSameNameForms(t *testing.T) {
	// Nested Form chain with the same name but distinct objects (Acrobat
	// FillSign's three-level same-name Fm0 chain, issue19484_1): cycle
	// detection is by object identity, so the chain must drill down fully;
	// only reentry into the same object is a cycle.
	fonts := func(name string) *font.Font {
		if name == "Fx1" {
			return &font.Font{Kind: font.KindSimple, Encoding: "WinAnsiEncoding"}
		}
		return nil
	}
	leaf := func(string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		return []byte("BT /Fx1 8 Tf (DEEP) Tj ET"), [6]float64{1, 0, 0, 1, 0, 0}, fonts, nil, nil, "leaf", true
	}
	mid := func(string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		return []byte("/Fm0 Do"), [6]float64{1, 0, 0, 1, 0, 0}, fonts, leaf, nil, "mid", true
	}
	top := func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		if name == "Fm0" {
			return []byte("/Fm0 Do"), [6]float64{1, 0, 0, 1, 0, 0}, fonts, mid, nil, "top", true
		}
		return nil, [6]float64{}, nil, nil, nil, nil, false
	}
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.SetForms(top)
	in.Run([]byte("/Fm0 Do"), nil)
	glyphs := in.Glyphs()
	var b []byte
	for _, g := range glyphs {
		b = append(b, g.Text...)
	}
	// top/mid only drill down via /Fm0 Do; text is at leaf: DEEP should be emitted once.
	if len(glyphs) != 1 || string(b) != "DEEP" {
		t.Fatalf("same-name nested chain should drill down to leaf and draw DEEP: %q (%d glyphs)", string(b), len(glyphs))
	}
}

func TestFormSameObjectReentry(t *testing.T) {
	// Same Form object self-reference (true cycle): pruned by identity, terminates in bounded time.
	fonts := func(name string) *font.Font {
		if name == "Fx1" {
			return &font.Font{Kind: font.KindSimple, Encoding: "WinAnsiEncoding"}
		}
		return nil
	}
	var self FormProvider
	self = func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		return []byte("(X) Tj /Fm0 Do"), [6]float64{1, 0, 0, 1, 0, 0}, fonts, self, nil, "self", true
	}
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetForms(func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		return self(name)
	})
	in.Run([]byte("/Fm0 Do"), nil)
	// maxOut=100 truncation: after identity pruning the cycle emits X only
	// once; depth limits back the rest. Asserting output and well below the
	// cap proves boundedness.
	if n := len(in.Glyphs()); n == 0 || n > 100 {
		t.Fatalf("same-object reentry should terminate in bounded time: %d glyphs", n)
	}
}

// TestMarkedContentMCID marked content tracking: inline property dicts'
// MCIDs are stamped onto glyphs (content keys for Tagged PDF structure
// trees); unmarked content is -1.
func TestMarkedContentMCID(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetStructParents(func(id any) int { return 7 })
	in.SetIdentity("page")
	content := "/Span<</MCID 0>>BDC (Head) Tj EMC\n" +
		"(body) Tj\n" +
		"/P<</MCID 1>>BDC (tail) Tj EMC"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 3 {
		t.Fatalf("glyph count = %d, want 3", len(glyphs))
	}
	want := []struct {
		text string
		sP   int
		mcid int
	}{{"Head", 7, 0}, {"body", 7, -1}, {"tail", 7, 1}}
	for i, w := range want {
		if glyphs[i].Text != w.text || glyphs[i].SP != w.sP || glyphs[i].MCID != w.mcid {
			t.Errorf("glyph[%d] = %q SP=%d MCID=%d, want %q SP=%d MCID=%d",
				i, glyphs[i].Text, glyphs[i].SP, glyphs[i].MCID, w.text, w.sP, w.mcid)
		}
	}
}

// TestMarkedContentNesting nested marked content: inner style tags (Span)
// without MCID do not shadow the outer content item's MCID; EMC restores
// layer by layer.
func TestMarkedContentNesting(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetStructParents(func(any) int { return 0 })
	in.SetIdentity("page")
	content := "/P<</MCID 3>>BDC (a) Tj /Span<</Language/en-US>>BDC (b) Tj EMC (c) Tj EMC (d) Tj"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 4 {
		t.Fatalf("glyph count = %d, want 4", len(glyphs))
	}
	want := []int{3, 3, 3, -1}
	for i, mcid := range want {
		if glyphs[i].MCID != mcid {
			t.Errorf("glyph[%d] MCID = %d, want %d", i, glyphs[i].MCID, mcid)
		}
	}
}

// TestMarkedContentProperties DP and named BDC: properties resolve via the
// /Properties resource (current stream identity involved).
func TestMarkedContentProperties(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetStructParents(func(any) int { return 5 })
	in.SetProperties(func(id any, name string) *syntax.Dict {
		if name != "mc3" {
			return nil
		}
		d := syntax.NewDict()
		d.Set("MCID", syntax.Int(3))
		return d
	})
	in.SetIdentity("page")
	content := "/P /mc3 DP (x) Tj EMC /Span /mc3 BDC (y) Tj EMC"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 2 || glyphs[0].MCID != 3 || glyphs[1].MCID != 3 {
		for i, g := range glyphs {
			t.Logf("glyph[%d] %q MCID=%d", i, g.Text, g.MCID)
		}
		t.Fatalf("property dict resource resolution did not take effect: %d glyphs", len(glyphs))
	}
}

// TestMarkedContentFormBoundary Form XObject boundary: SP is swapped to the
// Form's own /StructParents, the MCID sequence does not cross streams, and
// exit restores page state.
func TestMarkedContentFormBoundary(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetStructParents(func(id any) int {
		if id == "form" {
			return 9
		}
		return 1
	})
	in.SetIdentity("page")
	in.SetForms(func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		return []byte("/P<</MCID 4>>BDC (in) Tj EMC"), [6]float64{1, 0, 0, 1, 0, 0}, nil, nil, nil, "form", true
	})
	content := "/P<</MCID 0>>BDC (out) Tj /Fm0 Do (after) Tj EMC"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 3 {
		t.Fatalf("glyph count = %d, want 3", len(glyphs))
	}
	if glyphs[0].SP != 1 || glyphs[0].MCID != 0 {
		t.Errorf("page glyph SP/MCID = %d/%d, want 1/0", glyphs[0].SP, glyphs[0].MCID)
	}
	if glyphs[1].SP != 9 || glyphs[1].MCID != 4 {
		t.Errorf("Form glyph SP/MCID = %d/%d, want 9/4", glyphs[1].SP, glyphs[1].MCID)
	}
	if glyphs[2].SP != 1 || glyphs[2].MCID != 0 {
		t.Errorf("SP/MCID after Form exit = %d/%d, want 1/0", glyphs[2].SP, glyphs[2].MCID)
	}
}

// TestMarkedContentActualText MC-level /ActualText (14.11.2.2): glyph text
// inside a BDC sequence is replaced by the declared text (first glyph
// carries it, the rest are cleared, geometry preserved); Spans without MCID
// also apply; EMC restores glyph facts; nesting picks the innermost.
func TestMarkedContentActualText(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	// Typesetting hyphenation soft-hyphen case: space glyphs are declared as U+00AD by /Span ActualText.
	content := "[(M)(i)(t)]TJ " +
		"/Span<</ActualText<feff00ad>>> BDC ( ) Tj EMC " +
		"(arbei)Tj " +
		"/Span<</ActualText<feff00ad>>> BDC ( ) Tj EMC " +
		"(t)Tj"
	in.Run([]byte(content), nil)
	gs := in.Glyphs()
	var got strings.Builder
	for _, g := range gs {
		got.WriteString(g.Text)
	}
	if got.String() != "Mit\u00adarbei\u00adt" {
		t.Errorf("ActualText replacement = %q, want %q", got.String(), "Mit\u00adarbei\u00adt")
	}
	// Geometry preserved: a replaced glyph's X1 advance matches the original
	// (per-glyph Tj cannot compare advances directly here, so checking X
	// monotonicity suffices).
	for i := 1; i < len(gs); i++ {
		if gs[i].X < gs[i-1].X {
			t.Errorf("glyph X not monotonic: glyphs[%d].X=%v < glyphs[%d].X=%v", i, gs[i].X, i-1, gs[i-1].X)
		}
	}
}

// TestMarkedContentActualTextNestedAndBMC nested /ActualText: the outer layer
// replaces the whole subtree (ISO 32000-1 §14.9.4), and inner BMC/EMC pairs
// do not pop the outer state early.
func TestMarkedContentActualTextNestedAndBMC(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetStructParents(func(any) int { return 1 })
	in.SetIdentity("page")
	content := "/Span<</MCID 7 /ActualText (OUTER)>> BDC " +
		"(a) Tj " +
		"/Span<</ActualText (INNER)>> BDC (b) Tj EMC " +
		"/Artifact BMC (c) Tj EMC " +
		"(d) Tj " +
		"EMC " +
		"(tail) Tj"
	in.Run([]byte(content), nil)
	gs := in.Glyphs()
	var got strings.Builder
	for _, g := range gs {
		got.WriteString(g.Text)
	}
	if got.String() != "OUTERtail" {
		t.Errorf("nested ActualText + BMC = %q, want %q", got.String(), "OUTERtail")
	}
	// (d) is still inside the outer BDC (not popped early by /Artifact BMC's
	// EMC), so MCID should be 7; (tail) comes after the outer EMC, so MCID
	// should be restored to -1.
	if len(gs) != 5 || gs[3].MCID != 7 || gs[4].MCID != -1 {
		t.Errorf("MCID state after BMC pairing = %+v", gs)
	}
}

// TestFormImagePlacement image placement callback name resolution swaps with
// the Form: page-level images use the page XObject dict, images inside a Form
// use the Form's own resource dict (tracemonkey-like layouts where the whole
// image sits in a Form; page-level resolution misses it and drops the image).
func TestFormImagePlacement(t *testing.T) {
	forms := func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		if name == "Fm0" {
			child := func(string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
				return nil, [6]float64{}, nil, nil, nil, nil, false
			}
			xo := func(n string) (syntax.Ref, bool) {
				if n == "ImForm" {
					return syntax.Ref{Num: 2}, true
				}
				return syntax.Ref{}, false
			}
			return []byte("/ImForm Do"), [6]float64{1, 0, 0, 1, 0, 0}, nil, child, xo, "Fm0", true
		}
		return nil, [6]float64{}, nil, nil, nil, nil, false
	}
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.SetForms(forms)
	in.SetXObjectRefs(func(n string) (syntax.Ref, bool) {
		if n == "ImPage" {
			return syntax.Ref{Num: 1}, true
		}
		return syntax.Ref{}, false
	})
	var got []string
	in.SetImagePlacement(func(name string, _ [4]float64, ref syntax.Ref, _ ImagePlacementState) {
		got = append(got, name, string(rune('0'+ref.Num)))
	})
	in.Run([]byte("/ImPage Do q 1 0 0 1 10 0 cm /Fm0 Do Q"), nil)
	// Both invoke the callback: page-level ImPage -> object 1, Form-internal ImForm -> object 2.
	if len(got) != 4 || got[0] != "ImPage" || got[1] != "1" || got[2] != "ImForm" || got[3] != "2" {
		t.Fatalf("image callback and object numbers = %v", got)
	}
}
