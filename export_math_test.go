package owl

// Root-package formula export tests: MathML rendering shape, DOCX formula
// embedded as OMML and read back (upgraded to LabelFormula), HTML/EPUB
// MathML embedding and fallback.

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// TestDOCXFormulaOMMLRoundTrip: DOCX exports formulas as OMML; reading back
// through owl upgrades them to LabelFormula and restores text (reader
// symbols come in Unicode form).
func TestDOCXFormulaOMMLRoundTrip(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "math.pdf", SHA256: "aabb"}
	f := doc.NewNode()
	fn := doc.Node(f)
	fn.Layer, fn.Type, fn.Text = LayerBody, LabelFormula, `\frac{a}{b}+\alpha`
	fn.Prov = []Provenance{{Page: 1}}
	doc.AddChild(doc.Root, f)

	var buf bytes.Buffer
	if err := DOCX(doc, &buf); err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	back, err := Parse(t.Context(), NewSource("math.docx", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("parse readback: %v", err)
	}
	formulas := 0
	Walk(back, func(n *Node) bool {
		if n.Type == LabelFormula {
			formulas++
			if n.Text != `\frac{a}{b}+\alpha` { // reader emits canonical form as macros
				t.Errorf("formula round-trip mismatch: %q (reader symbols are Unicode form)", n.Text)
			}
		}
		return true
	})
	if formulas != 1 {
		t.Errorf("formula blocks = %d, want 1", formulas)
	}
}

// TestHTMLFormulaMathML: HTML exports formulas as MathML (parse failure
// falls back to raw text).
func TestHTMLFormulaMathML(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "m"}
	mk := func(text string) {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelFormula, text
		doc.AddChild(doc.Root, id)
	}
	mk(`\frac{a}{b}`)
	mk(`{unclosed`)
	out := HTML(doc)
	if !strings.Contains(out, `<math xmlns="http://www.w3.org/1998/Math/MathML">`) {
		t.Errorf("HTML missing MathML:\n%s", out)
	}
	if !strings.Contains(out, "<mfrac><mrow>") {
		t.Errorf("HTML missing mfrac")
	}
	if !strings.Contains(out, "$${unclosed$$") {
		t.Errorf("unparseable formula should fall back to raw text")
	}
	// EPUB same channel: MathML fragments go into content.xhtml (zip entries
	// are deflate-compressed; must decompress before searching -- searching
	// plaintext in compressed bytes is a false negative).
	var buf bytes.Buffer
	if err := EPUB(doc, &buf); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	content := string(mustZipFile(zr, "OEBPS/content.xhtml"))
	if !strings.Contains(content, "<mfrac><mrow>") {
		t.Errorf("EPUB missing MathML:\n%s", content)
	}
}

// TestLatexToMathML: basic conversion shapes (mn/mi/msup separate tags).
func TestLatexToMathML(t *testing.T) {
	mml := latexToMathML(`x^{2}`)
	if !strings.Contains(mml, "<msup>") || !strings.Contains(mml, "<mi>x</mi>") || !strings.Contains(mml, "<mn>2</mn>") {
		t.Errorf("unexpected MathML shape: %s", mml)
	}
	if latexToMathML(`\frac`) != "" {
		t.Errorf("invalid input should return empty string")
	}
}
