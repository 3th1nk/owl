package docx

// OMML (Office Math Markup Language, ECMA-376 Part 1 §22.1) to LaTeX.
// Covers core math structures (fractions, scripts, radicals, N-ary operators,
// delimiters, matrices, equation arrays, functions, limits, accents,
// overlines/underlines, grouping braces) and common Unicode math symbols.

import (
	"strings"
	"unicode"

	"github.com/3th1nk/owl/internal/ooxml"
)

// ommlToLatex converts an m:oMathPara or m:oMath subtree to a LaTeX string.
func ommlToLatex(n *ooxml.TreeNode) string {
	if n == nil {
		return ""
	}
	return strings.TrimSpace(renderOMML(n, 0))
}

// OMMLToLatex reuses OMML->LaTeX conversion in other internal backends (e.g. RTF Office Math).
func OMMLToLatex(n *ooxml.TreeNode) string { return ommlToLatex(n) }

// mathNodeText collects text from t elements and their nested children. m:t
// is a leaf in docx, but RTF->OMML construction may produce t wrapping runs
// (aligned with DocVortex's construction).
func mathNodeText(n *ooxml.TreeNode) string {
	if n == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(n.Text.String())
	for _, c := range n.Children {
		b.WriteString(mathNodeText(c))
	}
	return b.String()
}

// renderOMML recursively renders an OMML node; depth guards nesting.
func renderOMML(n *ooxml.TreeNode, depth int) string {
	if n == nil || depth > 64 {
		return ""
	}
	switch n.Name {
	case "oMathPara":
		var lines []string
		for _, c := range n.Children {
			if c.Name == "oMath" {
				if s := strings.TrimSpace(renderOMML(c, depth+1)); s != "" {
					lines = append(lines, s)
				}
			}
		}
		return strings.Join(lines, ` \\ `)

	case "oMath", "e", "num", "den", "sub", "sup", "deg", "lim", "fName":
		return renderOMMLChildren(n, depth+1)

	case "r":
		return renderMathRun(n)

	case "t":
		return mathTextToLatex(mathNodeText(n))

	case "f": // fraction
		num := strings.TrimSpace(renderOMML(n.Child("num"), depth+1))
		den := strings.TrimSpace(renderOMML(n.Child("den"), depth+1))
		typ := childVal(n.Child("fPr"), "type")
		switch typ {
		case "noBar":
			return "{" + num + ` \atop ` + den + "}"
		case "lin", "skw":
			return num + "/" + den
		default:
			return `\frac{` + num + "}{" + den + "}"
		}

	case "sSup": // superscript
		base := renderOMML(n.Child("e"), depth+1)
		sup := strings.TrimSpace(renderOMML(n.Child("sup"), depth+1))
		if sup == "" {
			return base
		}
		return base + "^{" + sup + "}"

	case "sSub": // subscript
		base := renderOMML(n.Child("e"), depth+1)
		sub := strings.TrimSpace(renderOMML(n.Child("sub"), depth+1))
		if sub == "" {
			return base
		}
		return base + "_{" + sub + "}"

	case "sSubSup": // subscript and superscript
		base := renderOMML(n.Child("e"), depth+1)
		sub := strings.TrimSpace(renderOMML(n.Child("sub"), depth+1))
		sup := strings.TrimSpace(renderOMML(n.Child("sup"), depth+1))
		var b strings.Builder
		b.WriteString(base)
		if sub != "" {
			b.WriteString("_{" + sub + "}")
		}
		if sup != "" {
			b.WriteString("^{" + sup + "}")
		}
		return b.String()

	case "sPre": // pre-sub/superscript
		base := renderOMML(n.Child("e"), depth+1)
		sub := strings.TrimSpace(renderOMML(n.Child("sub"), depth+1))
		sup := strings.TrimSpace(renderOMML(n.Child("sup"), depth+1))
		var b strings.Builder
		b.WriteString("{}")
		if sub != "" {
			b.WriteString("_{" + sub + "}")
		}
		if sup != "" {
			b.WriteString("^{" + sup + "}")
		}
		b.WriteString(base)
		return b.String()

	case "rad": // radical
		body := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		degHide := childVal(n.Child("radPr"), "degHide") == "1"
		deg := ""
		if !degHide {
			deg = strings.TrimSpace(renderOMML(n.Child("deg"), depth+1))
		}
		if deg != "" {
			return `\sqrt[` + deg + "]{" + body + "}"
		}
		return `\sqrt{` + body + "}"

	case "nary": // N-ary operator (sum/integral/product etc.; ECMA-376 §22.1.2.70 default chr is ∫)
		pr := n.Child("naryPr")
		chr := childVal(pr, "chr")
		if chr == "" {
			chr = "∫"
		}
		op := naryOpLatex(chr)
		subHide := childVal(pr, "subHide") == "1"
		supHide := childVal(pr, "supHide") == "1"
		var b strings.Builder
		b.WriteString(op)
		if !subHide {
			if sub := strings.TrimSpace(renderOMML(n.Child("sub"), depth+1)); sub != "" {
				b.WriteString("_{" + sub + "}")
			}
		}
		if !supHide {
			if sup := strings.TrimSpace(renderOMML(n.Child("sup"), depth+1)); sup != "" {
				b.WriteString("^{" + sup + "}")
			}
		}
		if body := strings.TrimSpace(renderOMML(n.Child("e"), depth+1)); body != "" {
			b.WriteByte(' ')
			b.WriteString(body)
		}
		return b.String()

	case "d": // delimiter parentheses
		pr := n.Child("dPr")
		beg := "("
		if pr != nil && pr.Child("begChr") != nil {
			beg = pr.Child("begChr").Attr("val")
		}
		end := ")"
		if pr != nil && pr.Child("endChr") != nil {
			end = pr.Child("endChr").Attr("val")
		}
		sep := "|"
		if pr != nil && pr.Child("sepChr") != nil {
			sep = pr.Child("sepChr").Attr("val")
		}
		var items []string
		for _, e := range n.ChildrenOf("e") {
			items = append(items, strings.TrimSpace(renderOMML(e, depth+1)))
		}
		inner := strings.Join(items, delimSepLatex(sep))
		if beg == "" && end == "" {
			return inner
		}
		return `\left` + delimLatex(beg) + inner + `\right` + delimLatex(end)

	case "m": // matrix
		var rows []string
		for _, mr := range n.ChildrenOf("mr") {
			var cols []string
			for _, e := range mr.ChildrenOf("e") {
				cols = append(cols, strings.TrimSpace(renderOMML(e, depth+1)))
			}
			rows = append(rows, strings.Join(cols, " & "))
		}
		return `\begin{matrix}` + strings.Join(rows, ` \\ `) + `\end{matrix}`

	case "eqArr": // equation array
		var rows []string
		for _, e := range n.ChildrenOf("e") {
			rows = append(rows, strings.TrimSpace(renderOMML(e, depth+1)))
		}
		return `\begin{aligned}` + strings.Join(rows, ` \\ `) + `\end{aligned}`

	case "func": // function application (sin / cos / lim / log etc.)
		fn := strings.TrimSpace(renderOMML(n.Child("fName"), depth+1))
		arg := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		if latexFuncNames[fn] {
			fn = `\` + fn
		}
		if arg == "" {
			return fn
		}
		return fn + " " + arg

	case "limLow": // lower limit
		base := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		lim := strings.TrimSpace(renderOMML(n.Child("lim"), depth+1))
		if latexFuncNames[base] {
			return `\` + base + "_{" + lim + "}"
		}
		if strings.HasPrefix(base, `\`) {
			return base + "_{" + lim + "}"
		}
		return `\underset{` + lim + "}{" + base + "}"

	case "limUpp": // upper limit
		base := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		lim := strings.TrimSpace(renderOMML(n.Child("lim"), depth+1))
		return `\overset{` + lim + "}{" + base + "}"

	case "acc": // accent (hat / vec / bar / tilde / dot etc.)
		chr := childVal(n.Child("accPr"), "chr")
		body := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		return accentLatex(chr) + "{" + body + "}"

	case "bar": // overline/underline
		pos := childVal(n.Child("barPr"), "pos")
		body := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		if pos == "bot" {
			return `\underline{` + body + "}"
		}
		return `\overline{` + body + "}"

	case "groupChr": // overbrace/underbrace
		pos := childVal(n.Child("groupChrPr"), "pos")
		body := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		if pos == "top" {
			return `\overbrace{` + body + "}"
		}
		return `\underbrace{` + body + "}"

	case "box", "borderBox", "phant":
		return renderOMML(n.Child("e"), depth+1)

	case "oMathParaPr", "fPr", "sSupPr", "sSubPr", "sSubSupPr", "sPrePr",
		"radPr", "naryPr", "dPr", "mPr", "eqArrPr", "funcPr",
		"limLowPr", "limUppPr", "accPr", "barPr", "groupChrPr",
		"boxPr", "borderBoxPr", "phantPr", "rPr", "ctrlPr", "argPr",
		"del", "moveFrom":
		// Property nodes and tracked-deletion subtrees produce no formula text.
		return ""

	default:
		// Descend through wrapper nodes such as w:ins / w:moveTo / w:sdt.
		return renderOMMLChildren(n, depth+1)
	}
}

func renderOMMLChildren(n *ooxml.TreeNode, depth int) string {
	var b strings.Builder
	for _, c := range n.Children {
		part := renderOMML(c, depth)
		if part == "" {
			continue
		}
		// If the previous part ends with a LaTeX macro letter and the new part starts with an ASCII letter, insert a space to avoid merging.
		if b.Len() > 0 && endsWithLatexMacro(b.String()) && isASCIILetter(part[0]) {
			b.WriteByte(' ')
		}
		b.WriteString(part)
	}
	return b.String()
}

// renderMathRun renders m:r: handles the normal-text flag (nor) in m:rPr and m:t text.
func renderMathRun(r *ooxml.TreeNode) string {
	normalText := false
	if rPr := r.Child("rPr"); rPr != nil && rPr.Child("nor") != nil {
		normalText = true
	}
	var raw strings.Builder
	for _, c := range r.Children {
		switch c.Name {
		case "t":
			raw.WriteString(mathNodeText(c))
		case "br":
			raw.WriteString(` \\ `)
		}
	}
	s := raw.String()
	if s == "" {
		return ""
	}
	if normalText {
		return `\text{` + s + "}"
	}
	return mathTextToLatex(s)
}

// mathTextToLatex converts Unicode math symbols in a formula run to LaTeX
// macros, inserting a space after a macro followed by an ASCII letter to
// avoid merging (e.g. "αx" -> "\alpha x").
func mathTextToLatex(s string) string {
	var b strings.Builder
	prevMacro := false
	for _, r := range s {
		if macro, ok := ommlRuneMap[r]; ok {
			b.WriteString(macro)
			prevMacro = len(macro) > 0 && isASCIILetter(macro[len(macro)-1])
			continue
		}
		if prevMacro && ((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')) {
			b.WriteByte(' ')
		}
		prevMacro = false
		if r == '\u2061' || r == '\u2062' || r == '\u2063' {
			// Skip Unicode invisible function application/multiplication/separator chars.
			continue
		}
		if unicode.IsControl(r) && r != ' ' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func childVal(pr *ooxml.TreeNode, child string) string {
	if pr == nil {
		return ""
	}
	if c := pr.Child(child); c != nil {
		return c.Attr("val")
	}
	return ""
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// endsWithLatexMacro reports whether s ends with an alphabetic macro of the form "\xxx".
func endsWithLatexMacro(s string) bool {
	i := len(s) - 1
	if i < 1 || !isASCIILetter(s[i]) {
		return false
	}
	for i >= 0 && isASCIILetter(s[i]) {
		i--
	}
	return i >= 0 && s[i] == '\\'
}

func naryOpLatex(chr string) string {
	switch chr {
	case "∫":
		return `\int`
	case "∬":
		return `\iint`
	case "∭":
		return `\iiint`
	case "∮":
		return `\oint`
	case "∑":
		return `\sum`
	case "∏":
		return `\prod`
	case "∐":
		return `\coprod`
	case "⋃", "∪":
		return `\bigcup`
	case "⋂", "∩":
		return `\bigcap`
	case "⋁", "∨":
		return `\bigvee`
	case "⋀", "∧":
		return `\bigwedge`
	default:
		return mathTextToLatex(chr)
	}
}

func delimLatex(ch string) string {
	switch ch {
	case "":
		return "."
	case "{":
		return `\{`
	case "}":
		return `\}`
	case "‖", "∥":
		return `\|`
	case "⟨", "〈":
		return `\langle`
	case "⟩", "〉":
		return `\rangle`
	case "⌊":
		return `\lfloor`
	case "⌋":
		return `\rfloor`
	case "⌈":
		return `\lceil`
	case "⌉":
		return `\rceil`
	default:
		return ch
	}
}

func delimSepLatex(sep string) string {
	switch sep {
	case "":
		return " "
	case "|":
		return ` \middle| `
	default:
		return sep + " "
	}
}

func accentLatex(chr string) string {
	switch chr {
	case "", "\u0302", "^":
		return `\hat`
	case "\u0303", "~":
		return `\tilde`
	case "\u0304", "¯":
		return `\bar`
	case "\u0305":
		return `\overline`
	case "\u0307", "˙":
		return `\dot`
	case "\u0308", "¨":
		return `\ddot`
	case "\u20D7", "→":
		return `\vec`
	case "\u0300":
		return `\grave`
	case "\u0301":
		return `\acute`
	case "\u0306":
		return `\breve`
	case "\u030C":
		return `\check`
	default:
		return `\hat`
	}
}

var latexFuncNames = map[string]bool{
	"sin": true, "cos": true, "tan": true, "cot": true, "sec": true, "csc": true,
	"arcsin": true, "arccos": true, "arctan": true,
	"sinh": true, "cosh": true, "tanh": true, "coth": true,
	"log": true, "ln": true, "exp": true, "lim": true,
	"max": true, "min": true, "sup": true, "inf": true,
	"det": true, "dim": true, "gcd": true, "arg": true, "deg": true, "ker": true, "Pr": true,
}

var ommlRuneMap = map[rune]string{
	// Greek letters (lowercase and common variants)
	'α': `\alpha`, 'β': `\beta`, 'γ': `\gamma`, 'δ': `\delta`,
	'ε': `\varepsilon`, 'ϵ': `\epsilon`, 'ζ': `\zeta`, 'η': `\eta`,
	'θ': `\theta`, 'ϑ': `\vartheta`, 'ι': `\iota`, 'κ': `\kappa`,
	'λ': `\lambda`, 'μ': `\mu`, 'ν': `\nu`, 'ξ': `\xi`,
	'π': `\pi`, 'ϖ': `\varpi`, 'ρ': `\rho`, 'ϱ': `\varrho`,
	'σ': `\sigma`, 'ς': `\varsigma`, 'τ': `\tau`, 'υ': `\upsilon`,
	'φ': `\varphi`, 'ϕ': `\phi`, 'χ': `\chi`, 'ψ': `\psi`, 'ω': `\omega`,
	// Greek letters (uppercase non-Latin forms)
	'Γ': `\Gamma`, 'Δ': `\Delta`, 'Θ': `\Theta`, 'Λ': `\Lambda`,
	'Ξ': `\Xi`, 'Π': `\Pi`, 'Σ': `\Sigma`, 'Υ': `\Upsilon`,
	'Φ': `\Phi`, 'Ψ': `\Psi`, 'Ω': `\Omega`,
	// Binary operators and relations
	'−': "-", '±': `\pm`, '∓': `\mp`, '×': `\times`, '÷': `\div`,
	'·': `\cdot`, '⋅': `\cdot`, '∗': `*`, '∘': `\circ`, '∙': `\bullet`,
	'≤': `\le`, '≥': `\ge`, '≠': `\neq`, '≈': `\approx`, '≡': `\equiv`,
	'≢': `\not\equiv`, '≪': `\ll`, '≫': `\gg`, '∝': `\propto`,
	'∼': `\sim`, '≃': `\simeq`, '≅': `\cong`, '≺': `\prec`, '≻': `\succ`,
	'∈': `\in`, '∉': `\notin`, '∋': `\ni`, '⊂': `\subset`, '⊃': `\supset`,
	'⊆': `\subseteq`, '⊇': `\supseteq`, '∪': `\cup`, '∩': `\cap`,
	'∧': `\wedge`, '∨': `\vee`, '⊕': `\oplus`, '⊗': `\otimes`,
	// Logic, calculus and set constants
	'∀': `\forall`, '∃': `\exists`, '¬': `\neg`, '∂': `\partial`, '∇': `\nabla`,
	'∞': `\infty`, '∅': `\emptyset`, '√': `\sqrt`,
	'∑': `\sum`, '∏': `\prod`, '∫': `\int`, '∬': `\iint`, '∭': `\iiint`, '∮': `\oint`,
	// Arrows and ellipses
	'←': `\leftarrow`, '→': `\rightarrow`, '↔': `\leftrightarrow`,
	'⇐': `\Leftarrow`, '⇒': `\Rightarrow`, '⇔': `\Leftrightarrow`, '↦': `\mapsto`,
	'…': `\ldots`, '⋯': `\cdots`, '⋮': `\vdots`, '⋱': `\ddots`,
	// Blackboard bold number sets
	'ℝ': `\mathbb{R}`, 'ℂ': `\mathbb{C}`, 'ℕ': `\mathbb{N}`, 'ℤ': `\mathbb{Z}`, 'ℚ': `\mathbb{Q}`,
	// Miscellaneous
	'⊥': `\perp`, '∥': `\parallel`, '∠': `\angle`, '°': `^\circ`,
}
