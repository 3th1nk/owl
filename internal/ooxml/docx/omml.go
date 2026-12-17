package docx

// OMML（Office Math Markup Language，ECMA-376 Part 1 §22.1）转 LaTeX。
// 覆盖核心数学结构（分数、上下标、根号、N 元算符、定界符、矩阵、方程组、
// 函数、极限、重音、上下划线、分组括号）与常用 Unicode 数学符号。

import (
	"strings"
	"unicode"

	"github.com/3th1nk/owl/internal/ooxml"
)

// ommlToLatex 把 m:oMathPara 或 m:oMath 子树转换为 LaTeX 字符串。
func ommlToLatex(n *ooxml.TreeNode) string {
	if n == nil {
		return ""
	}
	return strings.TrimSpace(renderOMML(n, 0))
}

// OMMLToLatex 供其他内部后端（如 RTF Office Math）复用 OMML→LaTeX 转换。
func OMMLToLatex(n *ooxml.TreeNode) string { return ommlToLatex(n) }

// mathNodeText 收集 t 元素及其嵌套子元素的文本。docx 的 m:t 是叶子，
// 但 RTF→OMML 构造可能产生 t 包 run 的嵌套形态（对齐 DocVortex 的构造）。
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

// renderOMML 递归渲染 OMML 节点，depth 为嵌套深度守卫。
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

	case "f": // 分数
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

	case "sSup": // 上标
		base := renderOMML(n.Child("e"), depth+1)
		sup := strings.TrimSpace(renderOMML(n.Child("sup"), depth+1))
		if sup == "" {
			return base
		}
		return base + "^{" + sup + "}"

	case "sSub": // 下标
		base := renderOMML(n.Child("e"), depth+1)
		sub := strings.TrimSpace(renderOMML(n.Child("sub"), depth+1))
		if sub == "" {
			return base
		}
		return base + "_{" + sub + "}"

	case "sSubSup": // 上下标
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

	case "sPre": // 前上下标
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

	case "rad": // 根号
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

	case "nary": // N 元算符（求和/积分/连乘等；ECMA-376 §22.1.2.70 缺省 chr 为 ∫）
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

	case "d": // 定界符括号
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

	case "m": // 矩阵
		var rows []string
		for _, mr := range n.ChildrenOf("mr") {
			var cols []string
			for _, e := range mr.ChildrenOf("e") {
				cols = append(cols, strings.TrimSpace(renderOMML(e, depth+1)))
			}
			rows = append(rows, strings.Join(cols, " & "))
		}
		return `\begin{matrix}` + strings.Join(rows, ` \\ `) + `\end{matrix}`

	case "eqArr": // 方程组
		var rows []string
		for _, e := range n.ChildrenOf("e") {
			rows = append(rows, strings.TrimSpace(renderOMML(e, depth+1)))
		}
		return `\begin{aligned}` + strings.Join(rows, ` \\ `) + `\end{aligned}`

	case "func": // 函数应用（sin / cos / lim / log 等）
		fn := strings.TrimSpace(renderOMML(n.Child("fName"), depth+1))
		arg := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		if latexFuncNames[fn] {
			fn = `\` + fn
		}
		if arg == "" {
			return fn
		}
		return fn + " " + arg

	case "limLow": // 下极限
		base := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		lim := strings.TrimSpace(renderOMML(n.Child("lim"), depth+1))
		if latexFuncNames[base] {
			return `\` + base + "_{" + lim + "}"
		}
		if strings.HasPrefix(base, `\`) {
			return base + "_{" + lim + "}"
		}
		return `\underset{` + lim + "}{" + base + "}"

	case "limUpp": // 上极限
		base := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		lim := strings.TrimSpace(renderOMML(n.Child("lim"), depth+1))
		return `\overset{` + lim + "}{" + base + "}"

	case "acc": // 重音符（hat / vec / bar / tilde / dot 等）
		chr := childVal(n.Child("accPr"), "chr")
		body := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		return accentLatex(chr) + "{" + body + "}"

	case "bar": // 上/下划线
		pos := childVal(n.Child("barPr"), "pos")
		body := strings.TrimSpace(renderOMML(n.Child("e"), depth+1))
		if pos == "bot" {
			return `\underline{` + body + "}"
		}
		return `\overline{` + body + "}"

	case "groupChr": // 上/下花括号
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
		// 属性节点与修订删除子树不产出公式文本。
		return ""

	default:
		// 穿透 w:ins / w:moveTo / w:sdt 等包装节点。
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
		// 若前一段以 LaTeX 宏字母结尾且新段以 ASCII 字母开头，补空格防粘连。
		if b.Len() > 0 && endsWithLatexMacro(b.String()) && isASCIILetter(part[0]) {
			b.WriteByte(' ')
		}
		b.WriteString(part)
	}
	return b.String()
}

// renderMathRun 渲染 m:r：处理 m:rPr 的普通文本标记（nor）与 m:t 文本。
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

// mathTextToLatex 把公式 run 中的 Unicode 数学符号转为 LaTeX 宏，
// 宏后紧跟 ASCII 字母时自动插空格防粘连（如 "αx" → "\alpha x"）。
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
			// Unicode 不可见函数应用/乘号/分隔符跳过。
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

// endsWithLatexMacro 判断字符串是否以 "\xxx" 形式的字母宏结尾。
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
	// 希腊字母（小写及常见变体）
	'α': `\alpha`, 'β': `\beta`, 'γ': `\gamma`, 'δ': `\delta`,
	'ε': `\varepsilon`, 'ϵ': `\epsilon`, 'ζ': `\zeta`, 'η': `\eta`,
	'θ': `\theta`, 'ϑ': `\vartheta`, 'ι': `\iota`, 'κ': `\kappa`,
	'λ': `\lambda`, 'μ': `\mu`, 'ν': `\nu`, 'ξ': `\xi`,
	'π': `\pi`, 'ϖ': `\varpi`, 'ρ': `\rho`, 'ϱ': `\varrho`,
	'σ': `\sigma`, 'ς': `\varsigma`, 'τ': `\tau`, 'υ': `\upsilon`,
	'φ': `\varphi`, 'ϕ': `\phi`, 'χ': `\chi`, 'ψ': `\psi`, 'ω': `\omega`,
	// 希腊字母（大写非拉丁同形）
	'Γ': `\Gamma`, 'Δ': `\Delta`, 'Θ': `\Theta`, 'Λ': `\Lambda`,
	'Ξ': `\Xi`, 'Π': `\Pi`, 'Σ': `\Sigma`, 'Υ': `\Upsilon`,
	'Φ': `\Phi`, 'Ψ': `\Psi`, 'Ω': `\Omega`,
	// 二元算符与关系符
	'−': "-", '±': `\pm`, '∓': `\mp`, '×': `\times`, '÷': `\div`,
	'·': `\cdot`, '⋅': `\cdot`, '∗': `*`, '∘': `\circ`, '∙': `\bullet`,
	'≤': `\le`, '≥': `\ge`, '≠': `\neq`, '≈': `\approx`, '≡': `\equiv`,
	'≢': `\not\equiv`, '≪': `\ll`, '≫': `\gg`, '∝': `\propto`,
	'∼': `\sim`, '≃': `\simeq`, '≅': `\cong`, '≺': `\prec`, '≻': `\succ`,
	'∈': `\in`, '∉': `\notin`, '∋': `\ni`, '⊂': `\subset`, '⊃': `\supset`,
	'⊆': `\subseteq`, '⊇': `\supseteq`, '∪': `\cup`, '∩': `\cap`,
	'∧': `\wedge`, '∨': `\vee`, '⊕': `\oplus`, '⊗': `\otimes`,
	// 逻辑、微积分与集合常量
	'∀': `\forall`, '∃': `\exists`, '¬': `\neg`, '∂': `\partial`, '∇': `\nabla`,
	'∞': `\infty`, '∅': `\emptyset`, '√': `\sqrt`,
	'∑': `\sum`, '∏': `\prod`, '∫': `\int`, '∬': `\iint`, '∭': `\iiint`, '∮': `\oint`,
	// 箭头与省略号
	'←': `\leftarrow`, '→': `\rightarrow`, '↔': `\leftrightarrow`,
	'⇐': `\Leftarrow`, '⇒': `\Rightarrow`, '⇔': `\Leftrightarrow`, '↦': `\mapsto`,
	'…': `\ldots`, '⋯': `\cdots`, '⋮': `\vdots`, '⋱': `\ddots`,
	// 黑板粗体数集
	'ℝ': `\mathbb{R}`, 'ℂ': `\mathbb{C}`, 'ℕ': `\mathbb{N}`, 'ℤ': `\mathbb{Z}`, 'ℚ': `\mathbb{Q}`,
	// 杂项
	'⊥': `\perp`, '∥': `\parallel`, '∠': `\angle`, '°': `^\circ`,
}
