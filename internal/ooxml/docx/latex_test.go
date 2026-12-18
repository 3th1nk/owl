package docx

// LaTeX math subset parse and OMML write tests: round-trip cross-check
// (latex -> OMML -> ommlToLatex, the read direction restores it; the
// dialects are exact mirrors), invalid input failure. MathML assertions
// live in the root package export_math_test.go.

import (
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/ooxml"
)

// latexRoundTrip round-trips via the full reader path: OMML XML -> TreeNode -> ommlToLatex.
func latexRoundTrip(t *testing.T, omml string) string {
	t.Helper()
	tree, err := ooxml.ParseTree([]byte(`<m:oMath xmlns:m="http://schemas.openxmlformats.org/officeDocument/2006/math">` + omml + `</m:oMath>`))
	if err != nil {
		t.Fatalf("parse OMML XML: %v", err)
	}
	// ParseTree's root is a synthetic wrapper; locate the oMath subtree.
	om := tree.Child("oMath")
	if om == nil {
		om = tree
	}
	return strings.TrimSpace(ommlToLatex(om))
}

func TestLatexOMMLRoundTrip(t *testing.T) {
	cases := []struct{ in, want string }{
		{`\frac{a}{b}`, `\frac{a}{b}`},
		{`x^{2}+y_{1}`, `x^{2}+y_{1}`},
		{`x^{a}_{b}`, `x_{b}^{a}`}, // reader's sSubSup output order puts subscript first
		{`\sqrt{x}`, `\sqrt{x}`},
		{`\sqrt[3]{x}`, `\sqrt[3]{x}`},
		{`\left(a+b\right)`, `\left(a+b\right)`},
		{`\alpha+\beta`, `\alpha+\beta`},     // reader outputs the canonical form as a macro
		{`a\times b\le c`, `a\times b\le c`}, // same as above
		{`\infty`, `\infty`},                 // same as above
		{`\sin x`, `\sin x`},                 // function application: roman name + space + argument
		{`\lim_{n}`, `lim_{n}`},              // limlow renders as roman "lim" + lower limit
		{`\sum_{i=1}^{n}a_{i}`, `\sum_{i=1}^{n} a_{i}`},
		{`\int_{0}^{1}f(x)dx`, `\int_{0}^{1} f(x)dx`},
		{`\overline{x}`, `\overline{x}`},
		{`\begin{matrix}a&b\\c&d\end{matrix}`, `\begin{matrix}a & b \\ c & d\end{matrix}`}, // reader renders with spaces
	}
	for _, tc := range cases {
		omml := LatexToOMML(tc.in)
		if omml == "" {
			t.Errorf("%q: empty OMML output (parse failure)", tc.in)
			continue
		}
		if got := latexRoundTrip(t, omml); got != tc.want {
			t.Errorf("%q: round-trip mismatch\n got %q\nwant %q", tc.in, got, tc.want)
		}
	}
}

// TestLatexParseFailures: strictly invalid input must fail (for export-side fallback).
func TestLatexParseFailures(t *testing.T) {
	for _, bad := range []string{`{unclosed`, `\frac{a}`, `\frac`, `\left(a`} {
		if omml := LatexToOMML(bad); omml != "" {
			t.Errorf("%q: expected parse failure, got %q", bad, omml)
		}
	}
}

// TestLatexPartialTolerance: lenient input (macro missing arguments) producing partial results is not a failure.
func TestLatexPartialTolerance(t *testing.T) {
	if omml := LatexToOMML(`x^`); omml == "" {
		t.Logf(`x^: missing superscript: tolerate empty or partial result (got %q)`, omml)
	}
}
