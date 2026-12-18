package docx

// LaTeX math subset parser, strictly aligned with the OMML->LaTeX
// serialization dialect in omml.go: covers \frac, scripts ^_, \sqrt (with an
// optional degree), \left..\right delimiters, \begin{matrix}/aligned, N-ary
// operators (\sum \int etc. with limits), function application (\sin etc.),
// \lim_, accents/overlines, and the full symbol macro set (reverse mapping
// of ommlRuneMap). The AST renders to both OMML (DOCX export) and MathML
// (HTML/EPUB export) backends.

import (
	"fmt"
	"strings"
)

// MathNode is the math formula AST.
type MathNode struct {
	Kind     string      // row / sym / frac / sup / sub / subsup / sqrt / delim / matrix / func / nary / limlow / acc / bar
	Text     string      // sym: literal text (macros expanded to Unicode runes)
	Children []*MathNode // row / frac(num,den) / sup(e,sup) / sub(e,sub) / subsup(e,sub,sup) / delim(inner) / matrix(rows=row children) / func(fName,e) / nary(chr?,sub,sup,e) / limlow(e,lim) / acc/bar(e)
	Beg, End string      // delim delimiters (default parentheses)
	Chr      string      // nary operator rune (∑ ∫ ∏...)
}

// latexMacroRev is the macro -> rune reverse map (derived from ommlRuneMap;
// multi-rune macros such as \mathbb{R} are listed separately).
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

// ParseLatex parses the LaTeX math subset into an AST. On failure it returns
// nil and a position description (callers fall back to a text placeholder).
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

// latexParser is a recursive-descent parser.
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

// parseRow parses to end of input or a closing group boundary (depth limits nesting).
func (p *latexParser) parseRow(top bool) *MathNode {
	row := &MathNode{Kind: "row"}
	depth := 0
	for p.pos < len(p.src) {
		c := p.peek()
		if c == '}' {
			if top {
				return nil // unmatched closing group: parse failure
			}
			break
		}
		if c == '\\' && p.pos+1 < len(p.src) {
			next := p.src[p.pos+1]
			if next == ']' || next == ',' { // delimiters or alignment markers before \right are handled at the group level
				// only top-level \] is treated as an end; others are parsed as commands
			}
		}
		if !top && depth > 64 {
			return nil
		}
		atom := p.parseAtom(&depth)
		if atom == nil {
			return nil
		}
		// Bind postfix scripts (^ and _ in either order, at most once each).
		atom = p.parsePostfix(atom)
		row.Children = append(row.Children, atom)
		depth++
		if depth > 4096 {
			return nil
		}
	}
	return row
}

// parsePostfix parses ^/_ suffixes (including the sSubSup form).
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

// parseArg parses a command argument: a brace group or a single atom.
func (p *latexParser) parseArg() *MathNode {
	if p.peek() == '{' {
		return p.parseGroup()
	}
	return p.parseAtomCmd(false)
}

// parseGroup parses a {...} group (contents are a row).
func (p *latexParser) parseGroup() *MathNode {
	if p.peek() != '{' {
		return nil
	}
	p.pos++ // consume {
	row := &MathNode{Kind: "row"}
	depth := 0
	for {
		if p.pos >= len(p.src) {
			return nil // unclosed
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

// parseAtom parses a single atom: command, group, function, N-ary operator, delimiter, or character.
func (p *latexParser) parseAtom(depth *int) *MathNode {
	return p.parseAtomCmd(true)
}

// parseAtomCmd parses an atom; with allowPlain=false only commands and groups are accepted (argument position).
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
		// Plain characters: consecutive chars merge into one sym (macro symbols stand alone).
		start := p.pos
		p.pos++
		for p.pos < len(p.src) {
			r := p.src[p.pos]
			if r == '{' || r == '}' || r == '^' || r == '_' || r == '\\' || r == '&' || r == ']' {
				break
			}
			if _, isMacro := latexMacroRev[string(r)]; isMacro && r > 0x2000 {
				break // macro symbols stand alone (escaping and space semantics follow the reader convention)
			}
			p.pos++
		}
		return &MathNode{Kind: "sym", Text: string(p.src[start:p.pos])}
	}
}

// parseCommand parses a backslash command.
func (p *latexParser) parseCommand(allowPlain bool) *MathNode {
	if p.peek() != '\\' {
		return nil
	}
	p.pos++ // consume \
	start := p.pos
	for p.pos < len(p.src) && ((p.src[p.pos] >= 'a' && p.src[p.pos] <= 'z') || (p.src[p.pos] >= 'A' && p.src[p.pos] <= 'Z')) {
		p.pos++
	}
	name := "\\" + string(p.src[start:p.pos])

	// Environment commands (matrix / aligned).
	if name == "\\begin" || name == "\\end" {
		env := p.parseBraced()
		if env == "" {
			return nil
		}
		if name == "\\begin" && (env == "matrix" || env == "aligned") {
			return p.parseEnv(env)
		}
		// \end is consumed inside parseEnv; a bare \end is an error.
		return nil
	}

	// Delimiters: \left X ... \right Y.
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
				// May be \right: read the full name before comparing (pre-consuming
				// shifts the position -- a real bug: reading "ight" never matches "right").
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
				p.pos = save // not "right": backtrack to a normal command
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

	// Function application: \sin etc. plus an argument atom (same source as the reader's latexFuncNames).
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

	// Fraction (two arguments).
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

	// Square root (optional [degree] + argument); must come before symbol
	// macro lookup (\sqrt also hits the reverse map via '√', but that loses
	// structure). Children=[degree?, radicand] -- when a degree is present,
	// the first child is deg (renderers emit <m:deg> and clear degHide).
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

	// Limit below (\lim_).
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

	// N-ary operator macros (\sum \int etc.): build nary with limits when present.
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

	// Accents and overlines (single-argument commands).
	if arg := p.trySingleArgCommand(name); arg != nil {
		return arg
	}

	// Symbol macro: reverse-lookup expanded to Unicode text.
	if r, ok := latexMacroRev[name]; ok {
		return &MathNode{Kind: "sym", Text: string(r)}
	}
	// Unknown command: keep as literal text (tolerant fallback).
	return &MathNode{Kind: "sym", Text: name}
}

// trySingleArgCommand handles single-argument commands such as \overline / \underline / \hat.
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

// parseBraced parses {name}.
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
	p.pos++ // consume }
	return s
}

// readCmdName reads a command name (without the backslash).
func (p *latexParser) readCmdName() string {
	start := p.pos
	for p.pos < len(p.src) && ((p.src[p.pos] >= 'a' && p.src[p.pos] <= 'z') || (p.src[p.pos] >= 'A' && p.src[p.pos] <= 'Z')) {
		p.pos++
	}
	return string(p.src[start:p.pos])
}

// parseDelimToken parses a delimiter token (a character or . / \{ etc.).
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

// parseEnv parses the \begin{env} ... \end{env} body: \\ splits rows, &
// splits cells (matrix row children are cells; one m:e per cell in OMML,
// one mtd per cell in MathML).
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
			return nil // unclosed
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

// isLatexFuncName reports whether the name is a function-application macro (keys have no backslash, same source as the reader).
func isLatexFuncName(name string) bool {
	return latexFuncNames[name]
}

// funcRuneText returns the roman text of a function name (\sin -> sin).
func funcRuneText(name string) string {
	return strings.TrimPrefix(name, "\\")
}
