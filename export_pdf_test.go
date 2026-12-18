package owl

// PDF export tests: Western base14 round-trip (owl's own text extraction),
// CJK embedded-font round-trip (system font, skipped if missing), determinism,
// and fail-fast on missing fonts.

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"golang.org/x/image/font/sfnt"

	"github.com/3th1nk/owl/internal/pdf/font"
)

// pdfLatinFixture builds a Western document (title/paragraphs/table).
func pdfLatinFixture(t *testing.T) *Document {
	t.Helper()
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "report.pdf", SHA256: "abcdef0123456789"}
	doc.Pages = []Page{{Width: 400, Height: 300}}
	mk := func(typ Label, text string, y0, y1 float64) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, typ, text
		n.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 40, Y0: y0, X1: 300, Y1: y1}}}
		doc.AddChild(doc.Root, id)
		return n
	}
	mk(LabelTitle, "Annual Report", 30, 48)
	mk(LabelText, "The quick brown fox jumps over the lazy dog.", 60, 74)
	mk(LabelText, "Second paragraph with numbers 12345.", 80, 94)
	tbl := doc.NewNode()
	tn := doc.Node(tbl)
	tn.Layer, tn.Type = LayerBody, LabelTable
	tn.Table = &TableData{Rows: 2, Cols: 2, Cells: [][]Cell{
		{{Text: "name"}, {Text: "value"}},
		{{Text: "alpha"}, {Text: "beta"}},
	}}
	tn.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 40, Y0: 100, X1: 300, Y1: 130}}}
	doc.AddChild(doc.Root, tbl)
	return doc
}

func TestPDFExportLatin(t *testing.T) {
	var buf bytes.Buffer
	if err := PDF(pdfLatinFixture(t), &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
	if back.Format != FormatPDF {
		t.Fatalf("read-back format = %v, want pdf", back.Format)
	}
	out := Text(back)
	for _, want := range []string{"Annual Report", "The quick brown fox jumps over the lazy dog.", "12345", "name", "beta"} {
		if !strings.Contains(out, want) {
			t.Errorf("round-trip missing %q.\nread-back text:\n%s", want, out)
		}
	}
}

// TestPDFExportDeterminism verifies two exports of the same document are byte-identical.
func TestPDFExportDeterminism(t *testing.T) {
	var a, b bytes.Buffer
	if err := PDF(pdfLatinFixture(t), &a); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if err := PDF(pdfLatinFixture(t), &b); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("two exports differ in bytes")
	}
}

// TestPDFExportNoFontForCJK verifies non-Latin text without an injected font
// returns an error instead of silently dropping text.
func TestPDFExportNoFontForCJK(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "cn.pdf"}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer, n.Type, n.Text = LayerBody, LabelText, "中文段落"
	n.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 40, Y0: 50, X1: 200, Y1: 70}}}
	doc.AddChild(doc.Root, id)
	if err := PDF(doc, &bytes.Buffer{}); err == nil {
		t.Fatalf("expected error without embedded font")
	}
}

// TestPDFExportNoFontForCJKTable verifies non-Latin text in table cells also
// triggers the missing-font error (needCJK covers TableData, not just node Text).
func TestPDFExportNoFontForCJKTable(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "table-cn.pdf"}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer, n.Type = LayerBody, LabelTable
	n.Table = &TableData{Rows: 1, Cols: 1, Cells: [][]Cell{{{Text: "表格中文"}}}}
	doc.AddChild(doc.Root, id)
	if err := PDF(doc, &bytes.Buffer{}); err == nil {
		t.Fatalf("expected error for CJK table without injected font")
	}
}

// TestPDFExportCJK verifies embedded-font round-trip (uses a system font,
// skipped if missing): Chinese text is extractable by owl itself via Type0/ToUnicode.
func TestPDFExportCJK(t *testing.T) {
	const fontPath = "/System/Library/Fonts/Supplemental/Arial Unicode.ttf"
	if _, err := os.Stat(fontPath); err != nil {
		t.Skipf("system font unavailable: %v", err)
	}
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "cn.pdf"}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer, n.Type, n.Text = LayerBody, LabelText, "中文段落测试"
	n.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 40, Y0: 50, X1: 300, Y1: 70}}}
	doc.AddChild(doc.Root, id)

	var buf bytes.Buffer
	if err := PDF(doc, &buf, WithPDFFont(fontPath)); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
	if out := Text(back); !strings.Contains(out, "中文段落测试") {
		t.Errorf("CJK round-trip missing text:\n%s", out)
	}
}

// TestPDFRunWidthMeasure checks width measurement: Helvetica "Hello" at 10pt = 22.78;
// CJK glyph advance is non-zero (sfnt.GlyphAdvance returns 0 at ppem=0).
func TestPDFRunWidthMeasure(t *testing.T) {
	latin := font.Base14Widths("Helvetica", "WinAnsiEncoding", nil)
	bold := font.Base14Widths("Helvetica-Bold", "WinAnsiEncoding", nil)
	mono := font.Base14Widths("Courier", "WinAnsiEncoding", nil)
	encTable := font.WinAnsiRunes()
	encByte := map[rune]byte{}
	for code := 0; code < 256; code++ {
		if r := encTable[code]; r > 0 {
			if _, ok := encByte[r]; !ok {
				encByte[r] = byte(code)
			}
		}
	}
	rc := &pdfRunCtx{latin: latin, bold: bold, mono: mono, encByte: encByte}
	if got := rc.runWidth([]rune("Hello"), latin, 10); got < 22.77 || got > 22.79 {
		t.Errorf("Helvetica Hello @10pt = %v, want 22.78", got)
	}
	if got := rc.runWidth([]rune("Hello"), latin, 20); got < 45.55 || got > 45.57 {
		t.Errorf("font size scaling should be linear: %v", got)
	}
	raw, err := os.ReadFile(pdfTestFontPath)
	if err != nil {
		return // system font unavailable: skip CJK width check
	}
	f, err := sfnt.Parse(raw)
	if err != nil {
		t.Fatalf("parse font: %v", err)
	}
	cjk := &pdfCJK{font: f, raw: raw, units: float64(f.UnitsPerEm()), used: map[rune]int{}}
	rc.cjk = cjk
	for _, r := range "中文测试" {
		if a := cjk.advance(r); a < 500 || a > 2000 {
			t.Errorf("CJK advance(%q) = %v (want ~1000)", r, a)
		}
	}
	if w := rc.runWidth([]rune("中文测试"), latin, 10); w < 20 || w > 40 {
		t.Errorf("4 CJK chars @10pt = %v", w)
	}
}
