package docx

// LaTeX 数学子集解析器（写方向，与 omml.go 的 OMML→LaTeX 序列化方言
// 严格对齐）：结构覆盖 \frac、上下标 ^_、\sqrt（含可选次数）、
// \left..\right 定界、\begin{matrix}/aligned、N 元算符（\sum \int 等
// 带上下限）、函数应用（\sin 等）、\lim_、上下重音/划线、符号宏全集
// （ommlRuneMap 的反向映射）。AST 供 OMML（DOCX 导出）与 MathML
// （HTML/EPUB 导出）双后端渲染。

import (
	"fmt"
	"strings"
)

// MathNode 为数学公式 AST。
type MathNode struct {
	Kind     string      // row / sym / frac / sup / sub / subsup / sqrt / delim / matrix / func / nary / limlow / acc / bar
	Text     string      // sym：字面文本（宏已展开为 Unicode rune）
	Children []*MathNode // row / frac(num,den) / sup(e,sup) / sub(e,sub) / subsup(e,sub,sup) / delim(内层) / matrix(行=row 子节点) / func(fName,e) / nary(chr?,sub,sup,e) / limlow(e,lim) / acc/bar(e)
	Beg, End string      // delim 定界符（缺省圆括号）
	Chr      string      // nary 算符 rune（∑ ∫ ∏…）
}

// latexMacroRev 为宏 → rune 反向映射（由 ommlRuneMap 派生；多 rune
// 宏如 \mathbb{R} 单列）。
var latexMacroRev = buildMacroRev()

func buildMacroRev() map[string]rune {
	m := map[string]rune{}
	for r, macro := range ommlRuneMap {
		if _, exists := m[macro]; !exists {
			m[macro] = r
		}
	}
	return m
}

// ParseLatex 把 LaTeX 数学子集解析为 AST。解析失败返回 nil 与位置
// 说明（调用方降级为文本占位）。
func ParseLatex(s string) (*MathNode, error) {
	p := &latexParser{src: []rune(s)}
	row := p.parseRow(true)
	if p.pos < len(p.src) {
		return nil, fmt.Errorf("latex: position %d has leftover %q", p.pos, string(p.src[p.pos:min(p.pos+8, len(p.src))]))
	}
	if row == nil {
		row = &MathNode{Kind: "row"}
	}
	return row, nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// latexParser 为递归下降解析器。
type latexParser struct {
	src []rune
	pos int
}

func (p *latexParser) peek() rune {
	if p.pos < len(p.src) {
		return p.src[p.pos]
	}
	return 0
}

// parseRow 解析到输入尾或闭组界（depth 限制嵌套）。
func (p *latexParser) parseRow(top bool) *MathNode {
	row := &MathNode{Kind: "row"}
	depth := 0
	for p.pos < len(p.src) {
		c := p.peek()
		if c == '}' {
			if top {
				return nil // 闭组界无配对：解析失败
			}
			break
		}
		if c == '\\' && p.pos+1 < len(p.src) {
			next := p.src[p.pos+1]
			if next == ']' || next == ',' { // \right 前的定界或对齐符在组层处理
				// 仅 top 层的 \] 视为结束；其余按命令解析
			}
		}
		if !top && depth > 64 {
			return nil
		}
		atom := p.parseAtom(&depth)
		if atom == nil {
			return nil
		}
		// 后缀上下标绑定（^ 与 _ 任意顺序，各至多一次）。
		atom = p.parsePostfix(atom)
		row.Children = append(row.Children, atom)
		depth++
		if depth > 4096 {
			return nil
		}
	}
	return row
}

// parsePostfix 解析 ^/_ 后缀（含 sSubSup 形态）。
func (p *latexParser) parsePostfix(base *MathNode) *MathNode {
	var sub, sup *MathNode
	for {
		c := p.peek()
		if c == '^' && sup == nil {
			p.pos++
			sup = p.parseArg()
			if sup == nil {
				return nil
			}
			continue
		}
		if c == '_' && sub == nil {
			p.pos++
			sub = p.parseArg()
			if sub == nil {
				return nil
			}
			continue
		}
		break
	}
	switch {
	case sub != nil && sup != nil:
		return &MathNode{Kind: "subsup", Children: []*MathNode{base, sub, sup}}
	case sub != nil:
		return &MathNode{Kind: "sub", Children: []*MathNode{base, sub}}
	case sup != nil:
		return &MathNode{Kind: "sup", Children: []*MathNode{base, sup}}
	}
	return base
}

// parseArg 解析命令参数：花括号组或单 atom。
func (p *latexParser) parseArg() *MathNode {
	if p.peek() == '{' {
		return p.parseGroup()
	}
	return p.parseAtomCmd(false)
}

// parseGroup 解析 {…} 组（内容为 row）。
func (p *latexParser) parseGroup() *MathNode {
	if p.peek() != '{' {
		return nil
	}
	p.pos++ // 消费 {
	row := &MathNode{Kind: "row"}
	depth := 0
	for {
		if p.pos >= len(p.src) {
			return nil // 未闭合
		}
		if p.peek() == '}' {
			p.pos++
			return row
		}
		atom := p.parseAtom(&depth)
		if atom == nil {
			return nil
		}
		atom = p.parsePostfix(atom)
		row.Children = append(row.Children, atom)
		depth++
		if depth > 4096 {
			return nil
		}
	}
}

// parseAtom 解析单个原子：命令、组、函数、N 元算符、定界符或字符。
func (p *latexParser) parseAtom(depth *int) *MathNode {
	return p.parseAtomCmd(true)
}

// parseAtomCmd 解析原子；allowPlain=false 时仅接受命令与组（参数位）。
func (p *latexParser) parseAtomCmd(allowPlain bool) *MathNode {
	c := p.peek()
	switch {
	case c == '{':
		return p.parseGroup()
	case c == '\\':
		return p.parseCommand(allowPlain)
	case !allowPlain:
		return nil
	case c == 0:
		return nil
	default:
		// 普通字符：连续字符合并为一段 sym（宏符号单独成段）。
		start := p.pos
		p.pos++
		for p.pos < len(p.src) {
			r := p.src[p.pos]
			if r == '{' || r == '}' || r == '^' || r == '_' || r == '\\' || r == '&' || r == ']' {
				break
			}
			if _, isMacro := latexMacroRev[string(r)]; isMacro && r > 0x2000 {
				break // 宏符号单独成段（转义与空格语义按 reader 口径）
			}
			p.pos++
		}
		return &MathNode{Kind: "sym", Text: string(p.src[start:p.pos])}
	}
}

// parseCommand 解析反斜杠命令。
func (p *latexParser) parseCommand(allowPlain bool) *MathNode {
	if p.peek() != '\\' {
		return nil
	}
	p.pos++ // 消费 \
	start := p.pos
	for p.pos < len(p.src) && ((p.src[p.pos] >= 'a' && p.src[p.pos] <= 'z') || (p.src[p.pos] >= 'A' && p.src[p.pos] <= 'Z')) {
		p.pos++
	}
	name := "\\" + string(p.src[start:p.pos])

	// 环境命令（matrix / aligned）。
	if name == "\\begin" || name == "\\end" {
		env := p.parseBraced()
		if env == "" {
			return nil
		}
		if name == "\\begin" && (env == "matrix" || env == "aligned") {
			return p.parseEnv(env)
		}
		// \end 在 parseEnv 内消费；裸 \end 视为错误。
		return nil
	}

	// 定界符：\left X … \right Y。
	if name == "\\left" {
		beg := p.parseDelimToken()
		if beg == "" {
			return nil
		}
		inner := &MathNode{Kind: "row"}
		depth := 0
		for {
			if p.pos >= len(p.src) {
				return nil
			}
			if p.peek() == '\\' {
				// 可能是 \right：先读全名再比较（预消费再比较会错位——
				// 实踩：读 "ight" 比 "right" 永不匹配）。
				save := p.pos
				p.pos++
				cmdEnd := p.readCmdName()
				if cmdEnd == "right" {
					end := p.parseDelimToken()
					if end == "" {
						return nil
					}
					return &MathNode{Kind: "delim", Beg: beg, End: end, Children: []*MathNode{inner}}
				}
				p.pos = save // 非 right：按普通命令回退
			}
			atom := p.parseAtom(&depth)
			if atom == nil {
				return nil
			}
			atom = p.parsePostfix(atom)
			inner.Children = append(inner.Children, atom)
			depth++
			if depth > 4096 {
				return nil
			}
		}
	}

	// 函数应用：\sin 等函数名 + 参数 atom（reader 的 latexFuncNames 同源）。
	if isLatexFuncName(strings.TrimPrefix(name, "\\")) {
		fn := &MathNode{Kind: "sym", Text: funcRuneText(name)}
		if p.pos < len(p.src) && p.peek() != '^' && p.peek() != '_' && p.peek() != '{' && p.peek() != '}' && p.peek() != '&' {
			arg := p.parseAtomCmd(true)
			if arg != nil {
				return &MathNode{Kind: "func", Children: []*MathNode{fn, arg}}
			}
		}
		return fn
	}

	// 分数（双参数）。
	if name == "\\frac" {
		num := p.parseArg()
		if num == nil {
			return nil
		}
		den := p.parseArg()
		if den == nil {
			return nil
		}
		return &MathNode{Kind: "frac", Children: []*MathNode{num, den}}
	}

	// 根号（可选 [次数] + 参数）；须先于符号宏反查（\sqrt 经 '√' 也会
	// 命中反向表，但那会丢结构）。Children=[次数?, 底数]——有次数时
	// 首个子节点为 deg（渲染层据此发 <m:deg> 并去掉 degHide）。
	if name == "\\sqrt" {
		node := &MathNode{Kind: "sqrt"}
		if p.peek() == '[' {
			p.pos++
			deg := &MathNode{Kind: "row"}
			depth := 0
			for {
				if p.pos >= len(p.src) {
					return nil
				}
				if p.src[p.pos] == ']' {
					p.pos++
					break
				}
				atom := p.parseAtom(&depth)
				if atom == nil {
					return nil
				}
				deg.Children = append(deg.Children, atom)
				depth++
				if depth > 4096 {
					return nil
				}
			}
			node.Children = append(node.Children, deg)
		}
		arg := p.parseArg()
		if arg == nil {
			return nil
		}
		node.Children = append(node.Children, arg)
		return node
	}

	// 上下限（\lim_）。
	if name == "\\lim" {
		lim := &MathNode{Kind: "sym", Text: "lim"}
		if p.peek() == '_' {
			p.pos++
			sub := p.parseArg()
			if sub == nil {
				return nil
			}
			return &MathNode{Kind: "limlow", Children: []*MathNode{lim, sub}}
		}
		return lim
	}

	// N 元算符宏（\sum \int 等）：带上下限时构造 nary。
	if r, ok := latexMacroRev[name]; ok {
		switch r {
		case '∑', '∏', '∫', '∬', '∭', '∮':
			node := &MathNode{Kind: "nary", Chr: string(r)}
			var sub, sup *MathNode
			for p.peek() == '_' || p.peek() == '^' {
				mark := p.peek()
				p.pos++
				arg := p.parseArg()
				if arg == nil {
					return nil
				}
				if mark == '_' {
					sub = arg
				} else {
					sup = arg
				}
			}
			if sub != nil {
				node.Children = append(node.Children, sub)
			}
			if sup != nil {
				node.Children = append(node.Children, sup)
			}
			if p.pos < len(p.src) && p.peek() != '^' && p.peek() != '_' && p.peek() != '+' && p.peek() != '-' {
				if atom := p.parseAtomCmd(true); atom != nil {
					node.Children = append(node.Children, atom)
				}
			}
			return node
		}
	}

	// 重音与划线（单参数命令）。
	if arg := p.trySingleArgCommand(name); arg != nil {
		return arg
	}

	// 符号宏：反向查表展开为 Unicode 文本。
	if r, ok := latexMacroRev[name]; ok {
		return &MathNode{Kind: "sym", Text: string(r)}
	}
	// 未知命令：按字面文本保留（降级宽容）。
	return &MathNode{Kind: "sym", Text: name}
}

// trySingleArgCommand 处理 \overline / \underline / \hat 等单参数命令。
func (p *latexParser) trySingleArgCommand(name string) *MathNode {
	kind := ""
	switch name {
	case "\\overline", "\\underline":
		kind = "bar"
	case "\\hat", "\\bar", "\\vec", "\\tilde", "\\dot", "\\ddot":
		kind = "acc"
	default:
		return nil
	}
	arg := p.parseArg()
	if arg == nil {
		return nil
	}
	return &MathNode{Kind: kind, Text: name, Children: []*MathNode{arg}}
}

// parseBraced 解析 {名称}。
func (p *latexParser) parseBraced() string {
	if p.peek() != '{' {
		return ""
	}
	p.pos++
	start := p.pos
	for p.pos < len(p.src) && p.src[p.pos] != '}' {
		p.pos++
	}
	if p.pos >= len(p.src) {
		return ""
	}
	s := string(p.src[start:p.pos])
	p.pos++ // 消费 }
	return s
}

// readCmdName 读取命令名（不含反斜杠）。
func (p *latexParser) readCmdName() string {
	start := p.pos
	for p.pos < len(p.src) && ((p.src[p.pos] >= 'a' && p.src[p.pos] <= 'z') || (p.src[p.pos] >= 'A' && p.src[p.pos] <= 'Z')) {
		p.pos++
	}
	return string(p.src[start:p.pos])
}

// parseDelimToken 解析定界符 token（字符或 . / \{ 等）。
func (p *latexParser) parseDelimToken() string {
	if p.pos >= len(p.src) {
		return ""
	}
	c := p.src[p.pos]
	if c == '.' {
		p.pos++
		return ""
	}
	if c == '\\' {
		p.pos++
		name := p.readCmdName()
		switch name {
		case "{":
			return "{"
		case "}":
			return "}"
		case "langle":
			return "〈"
		case "rangle":
			return "〉"
		case "lfloor":
			return "⌊"
		case "rfloor":
			return "⌋"
		case "lceil":
			return "⌈"
		case "rceil":
			return "⌉"
		}
		return ""
	}
	p.pos++
	return string(c)
}

// parseEnv 解析 \begin{env} … \end{env} 环境体：\\ 拆行、& 拆格
// （matrix 行子节点为格，OMML 每格一个 m:e / MathML 每格一个 mtd）。
func (p *latexParser) parseEnv(env string) *MathNode {
	node := &MathNode{Kind: "matrix"}
	depth := 0
	row := &MathNode{Kind: "row"}
	cell := &MathNode{Kind: "row"}
	cellDone := func() {
		if len(cell.Children) > 0 {
			row.Children = append(row.Children, cell)
		}
		cell = &MathNode{Kind: "row"}
	}
	rowDone := func() {
		cellDone()
		if len(row.Children) > 0 {
			node.Children = append(node.Children, row)
		}
		row = &MathNode{Kind: "row"}
	}
	for {
		if p.pos >= len(p.src) {
			return nil // 未闭合
		}
		if p.peek() == '\\' {
			save := p.pos
			p.pos++
			if p.readCmdName() == "end" {
				if p.parseBraced() == env {
					rowDone()
					return node
				}
				return nil
			}
			p.pos = save
		}
		if p.peek() == '\\' && p.pos+1 < len(p.src) && p.src[p.pos+1] == '\\' {
			p.pos += 2
			rowDone()
			continue
		}
		if p.peek() == '&' {
			p.pos++
			cellDone()
			continue
		}
		atom := p.parseAtom(&depth)
		if atom == nil {
			return nil
		}
		atom = p.parsePostfix(atom)
		cell.Children = append(cell.Children, atom)
		depth++
		if depth > 4096 {
			return nil
		}
	}
}

// isLatexFuncName 判断是否函数应用宏（键不带反斜杠，reader 同源）。
func isLatexFuncName(name string) bool {
	return latexFuncNames[name]
}

// funcRuneText 函数名的正体文本（\sin → sin）。
func funcRuneText(name string) string {
	return strings.TrimPrefix(name, "\\")
}
