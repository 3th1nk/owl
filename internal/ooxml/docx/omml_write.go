package docx

// MathNode → OMML（Office Math Markup Language）XML 写出（DOCX 导出
// 用）。结构命名与 omml.go 读方向严格互为镜像：\frac↔m:f、^↔sSup、
// _↔sSub、上下标↔sSubSup、\sqrt↔m:rad、\left..\right↔m:d、
// \begin{matrix}↔m:m、函数↔m:func、N 元算符↔m:nary、\lim_↔limLow、
// 符号宏 ↔ Unicode rune（ommlRuneMap 正向）。

import (
	"fmt"
	"strings"
)

// LatexToOMML 把 LaTeX 数学子集转换为 m:oMath 内层 XML（不含命名
// 空间声明，由 w:document 根元素统一声明）。解析失败返回空串。
func LatexToOMML(latex string) string {
	root, err := ParseLatex(latex)
	if err != nil || root == nil {
		return ""
	}
	inner := ommlChildren(root.Children)
	if strings.TrimSpace(stripTags(inner)) == "" {
		return ""
	}
	return inner
}

func stripTags(s string) string {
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

// ommlChildren 渲染子节点序列。
func ommlChildren(nodes []*MathNode) string {
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(ommlNode(n))
	}
	return b.String()
}

// ommlNode 渲染单个节点。
func ommlNode(n *MathNode) string {
	if n == nil {
		return ""
	}
	switch n.Kind {
	case "row":
		return ommlChildren(n.Children)
	case "sym":
		return "<m:r><m:t>" + xmlEscapeMath(n.Text) + "</m:t></m:r>"
	case "frac":
		return "<m:f><m:num>" + ommlChild(n, 0) + "</m:num><m:den>" +
			ommlChild(n, 1) + "</m:den></m:f>"
	case "sup":
		return "<m:sSup><m:e>" + ommlChild(n, 0) + "</m:e><m:sup>" +
			ommlChild(n, 1) + "</m:sup></m:sSup>"
	case "sub":
		return "<m:sSub><m:e>" + ommlChild(n, 0) + "</m:e><m:sub>" +
			ommlChild(n, 1) + "</m:sub></m:sSub>"
	case "subsup":
		return "<m:sSubSup><m:e>" + ommlChild(n, 0) + "</m:e><m:sub>" +
			ommlChild(n, 1) + "</m:sub><m:sup>" +
			ommlChild(n, 2) + "</m:sup></m:sSubSup>"
	case "sqrt":
		if len(n.Children) == 2 { // [deg, body]：带次数（去掉 degHide 并发 <m:deg>）
			return "<m:rad><m:deg>" + ommlNode(n.Children[0]) + "</m:deg><m:e>" +
				ommlNode(n.Children[1]) + "</m:e></m:rad>"
		}
		return "<m:rad><m:radPr><m:degHide m:val=\"1\"/></m:radPr><m:deg/><m:e>" +
			ommlChildren(n.Children) + "</m:e></m:rad>"
	case "delim":
		beg, end := n.Beg, n.End
		pr := ""
		if beg != "" || end != "" {
			pr = fmt.Sprintf(`<m:dPr><m:begChr m:val="%s"/><m:endChr m:val="%s"/></m:dPr>`, xmlEscapeMath(beg), xmlEscapeMath(end))
		}
		return "<m:d>" + pr + "<m:e>" + ommlChildren(n.Children) + "</m:e></m:d>"
	case "matrix":
		// 行子节点为 row，其子节点为格：每格一个 <m:e>。
		var rows strings.Builder
		for _, row := range n.Children {
			rows.WriteString("<m:mr>")
			for _, cell := range row.Children {
				rows.WriteString("<m:e>" + ommlChildren(cell.Children) + "</m:e>")
			}
			rows.WriteString("</m:mr>")
		}
		return "<m:m>" + rows.String() + "</m:m>"
	case "func":
		fName := ""
		e := ""
		if len(n.Children) > 0 {
			fName = ommlNode(n.Children[0])
		}
		if len(n.Children) > 1 {
			e = ommlNode(n.Children[1])
		}
		return "<m:func><m:fName>" + fName + "</m:fName><m:e>" + e + "</m:e></m:func>"
	case "nary":
		// Children 布局：[chr?] 不含——Chr 字段承载算符；[sub?, sup?, e?]
		chr := n.Chr
		if chr == "" {
			chr = "∫"
		}
		var sub, sup, e string
		switch len(n.Children) {
		case 1:
			e = ommlNode(n.Children[0])
		case 2:
			sub = ommlNode(n.Children[0])
			e = ommlNode(n.Children[1])
		default:
			sub = ommlNode(n.Children[0])
			sup = ommlNode(n.Children[1])
			e = ommlNode(n.Children[2])
		}
		return fmt.Sprintf(`<m:nary><m:naryPr><m:chr m:val="%s"/><m:limLoc m:val="undOvr"/></m:naryPr>`+
			`<m:sub>%s</m:sub><m:sup>%s</m:sup><m:e>%s</m:e></m:nary>`, xmlEscapeMath(chr), sub, sup, e)
	case "limlow":
		e, lim := "", ""
		if len(n.Children) > 0 {
			e = ommlNode(n.Children[0])
		}
		if len(n.Children) > 1 {
			lim = ommlNode(n.Children[1])
		}
		return "<m:limLow><m:e>" + e + "</m:e><m:lim>" + lim + "</m:lim></m:limLow>"
	case "acc":
		return "<m:acc><m:accPr><m:chr m:val=\"" + xmlEscapeMath(accChar(n.Text)) + "\"/></m:accPr><m:e>" +
			ommlChildren(n.Children) + "</m:e></m:acc>"
	case "bar":
		pos := "bot"
		if n.Text == "\\overline" {
			pos = "top"
		}
		return "<m:bar><m:barPr><m:pos m:val=\"" + pos + "\"/></m:barPr><m:e>" +
			ommlChildren(n.Children) + "</m:e></m:bar>"
	}
	return ""
}

// ommlChild 渲染第 i 个子节点（越界返回空）。
func ommlChild(n *MathNode, i int) string {
	if i < len(n.Children) {
		return ommlNode(n.Children[i])
	}
	return ""
}

// accChar 由命令名取重音符。
func accChar(cmd string) string {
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

// xmlEscapeMath 转义 XML 敏感字符（属性与文本通用）。
func xmlEscapeMath(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}
