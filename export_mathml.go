package owl

// MathML 渲染（HTML/EPUB 导出的公式显示通道）：LaTeX 数学子集 →
// MathML Presentation。解析器与 OMML 写出同源（internal/ooxml/docx
// 的 ParseLatex，结构方言对齐 omml.go 读方向）；符号宏经 ommlRuneMap
// 正向展开为 Unicode。HTML 导出与 EPUB 的公式节点用它替换 $$..$$
// 文本占位；解析失败降级为原文文本。

import (
	"strings"
	"unicode"

	"github.com/3th1nk/owl/internal/ooxml/docx"
)

// latexToMathML 把 LaTeX 数学子集渲染为 MathML Presentation 片段
// （<math>…</math>，含 xmlns 声明）。解析失败返回空串（调用方降级
// 为文本）。仅服务 HTML/EPUB 导出：方言与 OMML 读方向严格镜像，
// 不是通用 LaTeX 转换器，不对外公开。
func latexToMathML(latex string) string {
	root, err := docx.ParseLatex(latex)
	if err != nil || root == nil {
		return ""
	}
	inner := mathmlChildren(root.Children)
	if strings.TrimSpace(mathmlStripTags(inner)) == "" {
		return ""
	}
	return `<math xmlns="http://www.w3.org/1998/Math/MathML">` + inner + `</math>`
}

func mathmlStripTags(s string) string {
	var b strings.Builder
	inTag := false
	for _, r := range s {
		switch {
		case r == '<':
			inTag = true
		case r == '>':
			inTag = false
		case !inTag:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func mathmlChildren(nodes []*docx.MathNode) string {
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(mathmlNode(n))
	}
	return b.String()
}

// mathmlNode 渲染单个节点。
func mathmlNode(n *docx.MathNode) string {
	if n == nil {
		return ""
	}
	switch n.Kind {
	case "row":
		if len(n.Children) == 1 {
			return mathmlNode(n.Children[0]) // 单原子不包 mrow
		}
		return "<mrow>" + mathmlChildren(n.Children) + "</mrow>"
	case "sym":
		return mathmlSym(n.Text)
	case "frac":
		return "<mfrac><mrow>" + mathmlChild(n, 0) + "</mrow><mrow>" +
			mathmlChild(n, 1) + "</mrow></mfrac>"
	case "sup":
		return "<msup><mrow>" + mathmlChild(n, 0) + "</mrow><mrow>" +
			mathmlChild(n, 1) + "</mrow></msup>"
	case "sub":
		return "<msub><mrow>" + mathmlChild(n, 0) + "</mrow><mrow>" +
			mathmlChild(n, 1) + "</mrow></msub>"
	case "subsup":
		return "<msubsup><mrow>" + mathmlChild(n, 0) + "</mrow><mrow>" +
			mathmlChild(n, 1) + "</mrow><mrow>" +
			mathmlChild(n, 2) + "</mrow></msubsup>"
	case "sqrt":
		// 带次数的根在 MathML 无原生形态，v1 丢弃次数（仅底数）。
		body := n.Children
		if len(n.Children) == 2 {
			body = n.Children[1:]
		}
		return "<msqrt>" + mathmlChildren(body) + "</msqrt>"
	case "delim":
		beg, end := n.Beg, n.End
		if beg == "" {
			beg = "("
		}
		if end == "" {
			end = ")"
		}
		return `<mo fence="true">` + escapeMathML(beg) + `</mo>` + mathmlChildren(n.Children) +
			`<mo fence="true">` + escapeMathML(end) + `</mo>`
	case "matrix":
		var rows strings.Builder
		for _, row := range n.Children {
			rows.WriteString("<mtr>")
			for _, cell := range row.Children {
				rows.WriteString("<mtd>" + mathmlChildren(cell.Children) + "</mtd>")
			}
			rows.WriteString("</mtr>")
		}
		return "<mtable>" + rows.String() + "</mtable>"
	case "func":
		fName, e := "", ""
		if len(n.Children) > 0 {
			fName = mathmlNode(n.Children[0])
		}
		if len(n.Children) > 1 {
			e = mathmlNode(n.Children[1])
		}
		return fName + `&ApplyFunction;` + e
	case "nary":
		chr := n.Chr
		if chr == "" {
			chr = "∫"
		}
		var sub, sup, e string
		switch len(n.Children) {
		case 1:
			e = mathmlNode(n.Children[0])
		case 2:
			sub = mathmlNode(n.Children[0])
			e = mathmlNode(n.Children[1])
		default:
			sub = mathmlNode(n.Children[0])
			sup = mathmlNode(n.Children[1])
			e = mathmlNode(n.Children[2])
		}
		return `<munderover><mo>` + escapeMathML(chr) + `</mo><mrow>` + sub + `</mrow><mrow>` + sup + `</mrow></munderover>` + e
	case "limlow":
		e, lim := "", ""
		if len(n.Children) > 0 {
			e = mathmlNode(n.Children[0])
		}
		if len(n.Children) > 1 {
			lim = mathmlNode(n.Children[1])
		}
		return "<munder>" + e + "<mrow>" + lim + "</mrow></munder>"
	case "acc":
		return "<mover>" + mathmlChildren(n.Children) + "<mo>" + escapeMathML(mathmlAccChar(n.Text)) + "</mo></mover>"
	case "bar":
		pos := "under"
		if n.Text == "\\overline" {
			pos = "over"
		}
		return "<mover accent=\"false\">" + mathmlChildren(n.Children) + "<mo>" + escapeMathML(mathmlBarChar(n.Text)) + "</mo></mover>" +
			"<!--" + pos + "-->"
	}
	return ""
}

// mathmlSym 文本按字符类型分标签（数字 mn / 运算符 mo / 其余 mi）。
func mathmlSym(text string) string {
	if text == "" {
		return ""
	}
	isOp := true
	isNum := true
	for _, r := range text {
		switch {
		case unicode.IsDigit(r):
			isOp = false
		case strings.ContainsRune("+-=<>≤≥≠±×÷·∑∏∫", r):
			isNum = false
		default:
			isOp = false
			isNum = false
		}
	}
	switch {
	case isNum:
		return "<mn>" + escapeMathML(text) + "</mn>"
	case isOp:
		return "<mo>" + escapeMathML(text) + "</mo>"
	}
	return "<mi>" + escapeMathML(text) + "</mi>"
}

func mathmlChild(n *docx.MathNode, i int) string {
	if i < len(n.Children) {
		return mathmlNode(n.Children[i])
	}
	return ""
}

func mathmlAccChar(cmd string) string {
	switch cmd {
	case "\\hat":
		return "^"
	case "\\bar":
		return "¯"
	case "\\vec":
		return "→"
	case "\\tilde":
		return "~"
	case "\\dot":
		return "˙"
	case "\\ddot":
		return "¨"
	}
	return "^"
}

func mathmlBarChar(cmd string) string {
	if cmd == "\\overline" {
		return "‾"
	}
	return "_"
}

// escapeMathML 转义 XML 敏感字符。
func escapeMathML(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}
