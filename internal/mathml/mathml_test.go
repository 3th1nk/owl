package mathml

import (
	"testing"

	"github.com/3th1nk/owl/internal/ooxml"
)

func parseMath(t *testing.T, src string) *ooxml.TreeNode {
	t.Helper()
	tree, err := ooxml.ParseTree([]byte(src))
	if err != nil || tree == nil {
		t.Fatalf("ParseTree: %v", err)
	}
	return tree
}

func TestToLaTeX(t *testing.T) {
	cases := []struct{ in, want string }{
		{`<math><mfrac><mn>1</mn><mn>2</mn></mfrac></math>`, `\frac{1}{2}`},
		{`<math><msqrt><mi>a</mi></msqrt></math>`, `\sqrt{a}`},
		{`<math><msubsup><mi>x</mi><mn>1</mn><mn>2</mn></msubsup></math>`, `{x}_{1}^{2}`},
		{`<math><mfenced open="[" close="]"><mi>a</mi><mi>b</mi></mfenced></math>`, `\left[a,b\right]`},
		{`<math><mrow><mi>α</mi><mo>+</mo><mi>β</mi></mrow></math>`, `\alpha +\beta`},
		{`<math><semantics><mrow><mi>x</mi></mrow><annotation encoding="application/x-tex">x^2</annotation></semantics></math>`, `x^2`},
	}
	for _, c := range cases {
		if got := ToLaTeX(parseMath(t, c.in)); got != c.want {
			t.Errorf("ToLaTeX(%s) = %q, want %q", c.in, got, c.want)
		}
	}
}
