package docx

// MathNode -> OMML (Office Math Markup Language) XML writer (for DOCX
// export). Structure names mirror the read direction in omml.go exactly:
// \frac<->m:f, ^<->sSup, _<->sSub, sub+sup<->sSubSup, \sqrt<->m:rad,
// \left..\right<->m:d, \begin{matrix}<->m:m, function<->m:func,
// N-ary<->m:nary, \lim_<->limLow, symbol macro<->Unicode rune (forward
// ommlRuneMap).

import (
	"fmt"
	"strings"
)

// LatexToOMML converts the LaTeX math subset to m:oMath inner XML (without
// the namespace declaration, which the w:document root declares). Returns an
// empty string on parse failure.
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

// ommlChildren renders a sequence of child nodes.
func ommlChildren(nodes []*MathNode) string {
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(ommlNode(n))
	}
	return b.String()
}

// ommlNode renders a single node.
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
		if len(n.Children) == 2 { // [deg, body]: with degree (clear degHide and emit <m:deg>)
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
		// Row children are row nodes whose children are cells: one <m:e> per cell.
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
		// Children layout: chr is not included (the Chr field holds the operator); [sub?, sup?, e?]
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

// ommlChild renders child i (empty if out of bounds).
func ommlChild(n *MathNode, i int) string {
	if i < len(n.Children) {
		return ommlNode(n.Children[i])
	}
	return ""
}

// accChar returns the accent char for a command name.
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

// xmlEscapeMath escapes XML-sensitive chars (for both attributes and text).
func xmlEscapeMath(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}
