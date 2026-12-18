// Package mathml converts common Presentation MathML to LaTeX, following the
// common-structure subset of DocVortex content/mathml.py.
package mathml

import (
	"regexp"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

var operatorMap = map[string]string{
	"−": `-`, "×": `\times `, "÷": `\div `, "·": `\cdot `, "±": `\pm `, "∓": `\mp `,
	"∞": `\infty `, "≠": `\ne `, "≤": `\le `, "≥": `\ge `, "≈": `\approx `, "≡": `\equiv `,
	"∈": `\in `, "∉": `\notin `, "⊂": `\subset `, "⊆": `\subseteq `, "∪": `\cup `, "∩": `\cap `,
	"∑": `\sum `, "∏": `\prod `, "∫": `\int `, "∂": `\partial `, "√": `\sqrt{}`,
	"→": `\to `, "←": `\leftarrow `, "↔": `\leftrightarrow `,
}

var greekMap = map[string]string{
	"α": `\alpha `, "β": `\beta `, "γ": `\gamma `, "δ": `\delta `, "ε": `\epsilon `,
	"θ": `\theta `, "λ": `\lambda `, "μ": `\mu `, "π": `\pi `, "σ": `\sigma `,
	"φ": `\phi `, "ω": `\omega `, "Γ": `\Gamma `, "Δ": `\Delta `, "Θ": `\Theta `,
	"Λ": `\Lambda `, "Π": `\Pi `, "Σ": `\Sigma `, "Φ": `\Phi `, "Ω": `\Omega `,
}

var mathTokenEscapes = map[rune]string{
	'\\': `\backslash{}`, '#': `\#`, '$': `\$`, '%': `\%`, '&': `\&`,
	'_': `\_`, '^': `\^{}`, '{': `\{`, '}': `\}`, '~': `\~{}`,
}

var textEscapeRe = regexp.MustCompile(`[#$%&_{}]`)
var equationTagRe = regexp.MustCompile(`\\#\s*\(([^()]*)\)\s*$`)

func escapeText(s string) string {
	return textEscapeRe.ReplaceAllStringFunc(s, func(m string) string { return `\` + m })
}

func escapeMathToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		if esc, ok := mathTokenEscapes[r]; ok {
			b.WriteString(esc)
		} else {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ToLaTeX converts a MathML root node, preferring the TeX annotation preserved
// by the producer.
func ToLaTeX(root *ooxml.TreeNode) string {
	if root == nil {
		return ""
	}
	if tex := findTeXAnnotation(root); tex != "" {
		return tex
	}
	latex := strings.TrimSpace(convert(root))
	if tagged := tagEquationNumber(latex); tagged != "" {
		return tagged
	}
	return latex
}

func findTeXAnnotation(n *ooxml.TreeNode) string {
	if n.Name == "annotation" && strings.Contains(strings.ToLower(n.Attr("encoding")), "tex") {
		if s := strings.TrimSpace(n.DeepText()); s != "" {
			return s
		}
	}
	for _, c := range n.Children {
		if s := findTeXAnnotation(c); s != "" {
			return s
		}
	}
	return ""
}

func tagEquationNumber(latex string) string {
	m := equationTagRe.FindStringSubmatch(latex)
	if m == nil {
		return ""
	}
	loc := equationTagRe.FindStringIndex(latex)
	if loc == nil {
		return ""
	}
	formula := strings.TrimSpace(latex[:loc[0]])
	tagContent := strings.TrimSpace(m[1])
	if formula == "" || tagContent == "" {
		return ""
	}
	return formula + `\tag{` + tagContent + `}`
}

func directText(n *ooxml.TreeNode) string {
	return strings.TrimSpace(n.Text.String())
}

func joinChildren(n *ooxml.TreeNode) string {
	var b strings.Builder
	for _, c := range n.Children {
		b.WriteString(convert(c))
	}
	return b.String()
}

func convert(n *ooxml.TreeNode) string {
	name := n.Name
	children := n.Children
	text := directText(n)
	switch name {
	case "semantics":
		if len(children) == 0 || children[0].Name == "annotation" || children[0].Name == "annotation-xml" {
			return ""
		}
		return convert(children[0])
	case "math", "mrow", "mstyle", "mpadded", "mphantom":
		return joinChildren(n)
	case "mi", "mn":
		if g, ok := greekMap[text]; ok {
			return g
		}
		return escapeMathToken(text)
	case "mo":
		if op, ok := operatorMap[text]; ok {
			return op
		}
		return escapeMathToken(text)
	case "mtext":
		return `\text{` + escapeText(text) + `}`
	case "mspace":
		return `\,`
	case "mfrac":
		if len(children) >= 2 {
			return `\frac{` + convert(children[0]) + `}{` + convert(children[1]) + `}`
		}
	case "msqrt":
		return `\sqrt{` + joinChildren(n) + `}`
	case "mroot":
		if len(children) >= 2 {
			return `\sqrt[` + convert(children[1]) + `]{` + convert(children[0]) + `}`
		}
	case "msup":
		if len(children) >= 2 {
			return `{` + convert(children[0]) + `}^{` + convert(children[1]) + `}`
		}
	case "msub":
		if len(children) >= 2 {
			return `{` + convert(children[0]) + `}_{` + convert(children[1]) + `}`
		}
	case "msubsup":
		if len(children) >= 3 {
			return `{` + convert(children[0]) + `}_{` + convert(children[1]) + `}^{` + convert(children[2]) + `}`
		}
	case "mover":
		if len(children) >= 2 {
			return `\overset{` + convert(children[1]) + `}{` + convert(children[0]) + `}`
		}
	case "munder":
		if len(children) >= 2 {
			return `\underset{` + convert(children[1]) + `}{` + convert(children[0]) + `}`
		}
	case "munderover":
		if len(children) >= 3 {
			base := convert(children[0])
			return `\underset{` + convert(children[1]) + `}{\overset{` + convert(children[2]) + `}{` + base + `}}`
		}
	case "mfenced":
		open := n.Attr("open")
		if open == "" {
			open = "("
		}
		close := n.Attr("close")
		if close == "" {
			close = ")"
		}
		seps := n.Attr("separators")
		if seps == "" {
			seps = ","
		}
		sep := string([]rune(seps)[0])
		var values []string
		for _, c := range children {
			values = append(values, convert(c))
		}
		return `\left` + open + strings.Join(values, sep) + `\right` + close
	case "mtable":
		var rows []string
		for _, c := range children {
			if c.Name == "mtr" || c.Name == "mlabeledtr" {
				rows = append(rows, convert(c))
			}
		}
		if len(rows) == 1 {
			if tagged := tagEquationNumber(rows[0]); tagged != "" {
				return tagged
			}
		}
		return `\begin{matrix}` + strings.Join(rows, ` \\ `) + `\end{matrix}`
	case "mtr", "mlabeledtr":
		var cells []string
		for _, c := range children {
			cells = append(cells, convert(c))
		}
		return strings.Join(cells, " & ")
	case "mtd":
		return joinChildren(n)
	case "annotation":
		if strings.Contains(strings.ToLower(n.Attr("encoding")), "tex") {
			return text
		}
	}
	if s := joinChildren(n); s != "" {
		return s
	}
	return text
}
