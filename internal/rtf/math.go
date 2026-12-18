package rtf

// RTF Office Math (\mmath) -> OMML -> LaTeX (compare DocVortex rtf/math.py).
// Control words inside \mmath groups are OMML local names with an m prefix (\moMath, \mr, \mf...).
// After parsing into a lightweight group tree, build OMML TreeNodes and reuse docx.OMMLToLatex for conversion.

import (
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/docx"
)

// mathOMMLLocalNames lists the OMML local names corresponding to m-prefixed RTF math control words.
var mathOMMLLocalNames = []string{
	"acc", "accPr", "aln", "alnScr", "argPr", "argSz", "bar", "barPr",
	"baseJc", "begChr", "borderBox", "borderBoxPr", "box", "boxPr", "brk",
	"brkBin", "brkBinSub", "cGp", "cGpRule", "chr", "count", "cSp",
	"ctrlPr", "d", "defJc", "deg", "degHide", "den", "diff", "dispDef",
	"dPr", "e", "endChr", "eqArr", "eqArrPr", "f", "fName", "fPr", "func",
	"funcPr", "groupChr", "groupChrPr", "grow", "hideBot", "hideLeft",
	"hideRight", "hideTop", "interSp", "intLim", "intraSp", "jc", "lim",
	"limLoc", "limLow", "limLowPr", "limUpp", "limUppPr", "lit", "lMargin",
	"m", "mathFont", "mathPr", "maxDist", "mc", "mcJc", "mcPr", "mcs",
	"mPr", "mr", "nary", "naryLim", "naryPr", "noBreak", "nor", "num",
	"objDist", "oMath", "oMathPara", "oMathParaPr", "opEmu", "phant",
	"phantPr", "plcHide", "pos", "postSp", "preSp", "r", "rad", "radPr",
	"rMargin", "rPr", "rSp", "rSpRule", "scr", "sepChr", "show", "shp",
	"smallFrac", "sPre", "sPrePr", "sSub", "sSubPr", "sSubSup", "sSubSupPr",
	"sSup", "sSupPr", "strikeBLTR", "strikeH", "strikeTLBR", "strikeV",
	"sty", "sub", "subHide", "sup", "supHide", "t", "transp", "type",
	"vertJc", "wrapIndent", "wrapRight", "zeroAsc", "zeroDesc", "zeroWid",
}

var mathControlToLocal = func() map[string]string {
	m := make(map[string]string, len(mathOMMLLocalNames))
	for _, name := range mathOMMLLocalNames {
		m["m"+strings.ToLower(name)] = name
	}
	return m
}()

// mathPropertyLocals are OMML property elements whose value is carried in the m:val attribute.
var mathPropertyLocals = map[string]bool{
	"baseJc": true, "begChr": true, "chr": true, "degHide": true,
	"endChr": true, "grow": true, "jc": true, "limLoc": true, "nor": true,
	"pos": true, "scr": true, "sepChr": true, "show": true, "sty": true,
	"subHide": true, "supHide": true, "type": true,
}

var mathScrValues = map[int]string{
	0: "roman", 1: "script", 2: "fraktur", 3: "double-struck",
	4: "sans-serif", 5: "monospace",
}

// mathGroup is the Office Math local tree corresponding to one RTF group.
type mathGroup struct {
	local    string
	text     strings.Builder
	controls []mathControl
	children []*mathGroup
}

type mathControl struct {
	local string
	param int
}

// parseMathGroups builds a tree isomorphic to RTF groups from a math destination byte stream.
func parseMathGroups(data []byte, decode func([]byte) string) *mathGroup {
	root := &mathGroup{local: "math"}
	stack := []*mathGroup{root}
	ucSkip := 1
	fallbackSkip := 0
	var hiSur int // pending high surrogate (-1 means none)
	hiSur = -1

	appendRune := func(r rune) {
		stack[len(stack)-1].text.WriteRune(r)
	}
	appendUnit := func(unit int) {
		unit &= 0xFFFF
		if unit >= 0xD800 && unit <= 0xDBFF {
			if hiSur >= 0 {
				appendRune('\uFFFD')
			}
			hiSur = unit
			return
		}
		if unit >= 0xDC00 && unit <= 0xDFFF && hiSur >= 0 {
			cp := 0x10000 + ((hiSur - 0xD800) << 10) + (unit - 0xDC00)
			hiSur = -1
			appendRune(rune(cp))
			return
		}
		if hiSur >= 0 {
			appendRune('\uFFFD')
			hiSur = -1
		}
		if unit >= 0xD800 && unit <= 0xDFFF {
			appendRune('\uFFFD')
		} else {
			appendRune(rune(unit))
		}
	}

	i := 0
	for i < len(data) {
		c := data[i]
		switch {
		case c == '{':
			g := &mathGroup{}
			stack[len(stack)-1].children = append(stack[len(stack)-1].children, g)
			stack = append(stack, g)
			i++
		case c == '}':
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
			i++
		case c == '\\':
			i++
			if i >= len(data) {
				break
			}
			ch := data[i]
			if isAlpha(ch) {
				start := i
				for i < len(data) && isAlpha(data[i]) {
					i++
				}
				word := strings.ToLower(string(data[start:i]))
				param, hasParam := 0, false
				if i < len(data) && (data[i] == '-' || isDigit(data[i])) {
					neg := false
					if data[i] == '-' {
						neg = true
						i++
					}
					ns := i
					for i < len(data) && isDigit(data[i]) {
						i++
					}
					if i > ns {
						v, _ := strconv.Atoi(string(data[ns:i]))
						if neg {
							v = -v
						}
						param, hasParam = v, true
					}
				}
				if i < len(data) && data[i] == ' ' {
					i++
				}
				if word == "bin" && hasParam && param > 0 {
					i += param
					if i > len(data) {
						i = len(data)
					}
					continue
				}
				g := stack[len(stack)-1]
				switch word {
				case "uc":
					if param >= 0 {
						ucSkip = param
					}
				case "u":
					unit := param
					if unit < 0 {
						unit += 65536
					}
					appendUnit(unit)
					fallbackSkip = ucSkip
				default:
					if local, ok := mathControlToLocal[word]; ok {
						if g.local == "" {
							g.local = local
						} else {
							g.controls = append(g.controls, mathControl{local: local, param: param})
						}
					}
				}
				continue
			}
			// Control symbol.
			if ch == '\'' {
				if i+2 < len(data) {
					if hb, ok := hexByte(data[i+1], data[i+2]); ok {
						i += 3
						if fallbackSkip > 0 {
							fallbackSkip--
							continue
						}
						stack[len(stack)-1].text.WriteString(decode([]byte{hb}))
						continue
					}
				}
				i++
				continue
			}
			i++
			if ch == '\r' && i < len(data) && data[i] == '\n' {
				i++
			}
			continue
		default:
			start := i
			for i < len(data) && data[i] != '{' && data[i] != '}' && data[i] != '\\' {
				i++
			}
			raw := data[start:i]
			if len(raw) == 0 {
				continue
			}
			clean := make([]byte, 0, len(raw))
			for _, b := range raw {
				if b != '\r' && b != '\n' {
					clean = append(clean, b)
				}
			}
			if fallbackSkip > 0 {
				if fallbackSkip >= len(clean) {
					fallbackSkip -= len(clean)
					continue
				}
				clean = clean[fallbackSkip:]
				fallbackSkip = 0
			}
			if len(clean) > 0 {
				stack[len(stack)-1].text.WriteString(decode(clean))
			}
		}
	}
	if hiSur >= 0 {
		appendRune('\uFFFD')
	}
	return root
}

// mathFindGroups collects groups with the given OMML local name in depth-first order.
func mathFindGroups(root *mathGroup, local string) []*mathGroup {
	var out []*mathGroup
	var walk func(*mathGroup)
	walk = func(g *mathGroup) {
		if g == nil {
			return
		}
		if g.local == local {
			out = append(out, g)
		}
		for _, c := range g.children {
			walk(c)
		}
	}
	walk(root)
	return out
}

func mathNewNode(name string) *ooxml.TreeNode {
	return &ooxml.TreeNode{Name: name, Attrs: map[string]string{}}
}

func mathTextNode(text string) *ooxml.TreeNode {
	t := mathNewNode("t")
	t.Text.WriteString(text)
	return t
}

// mathBuildElement converts a named math group into a canonical OMML node
// (aligned with DocVortex _build_omml_element construction rules).
func mathBuildElement(g *mathGroup, depth int) *ooxml.TreeNode {
	if g == nil || depth > 64 {
		return nil
	}
	if g.local == "" || g.local == "math" {
		return nil
	}
	el := mathNewNode(g.local)
	text := g.text.String()
	switch {
	case g.local == "r":
		var props [][2]string
		for _, ctl := range g.controls {
			switch ctl.local {
			case "scr":
				v, ok := mathScrValues[ctl.param]
				if !ok {
					v = strconv.Itoa(ctl.param)
				}
				props = append(props, [2]string{"scr", v})
			case "sty", "nor":
				props = append(props, [2]string{ctl.local, strconv.Itoa(ctl.param)})
			}
		}
		if len(props) > 0 {
			rPr := mathNewNode("rPr")
			for _, p := range props {
				pn := mathNewNode(p[0])
				pn.Attrs["val"] = p[1]
				rPr.Children = append(rPr.Children, pn)
			}
			el.Children = append(el.Children, rPr)
		}
		if text != "" {
			el.Children = append(el.Children, mathTextNode(text))
		}
	case mathPropertyLocals[g.local]:
		val := strings.TrimSpace(text)
		if val == "" {
			if len(g.controls) > 0 {
				val = strconv.Itoa(g.controls[len(g.controls)-1].param)
			} else {
				val = "1"
			}
		}
		el.Attrs["val"] = val
	default:
		if text != "" {
			r := mathNewNode("r")
			r.Children = append(r.Children, mathTextNode(text))
			el.Children = append(el.Children, r)
		}
	}
	for _, child := range g.children {
		if ce := mathBuildElement(child, depth+1); ce != nil {
			el.Children = append(el.Children, ce)
		}
	}
	return el
}

// parseRTFMath parses the content of an \mmath group and returns LaTeX formulas and whether they are display (oMathPara).
func parseRTFMath(data []byte, decode func([]byte) string) ([]string, bool) {
	root := parseMathGroups(data, decode)
	paras := mathFindGroups(root, "oMathPara")
	var eqGroups []*mathGroup
	display := false
	if len(paras) > 0 {
		display = true
		for _, p := range paras {
			eqGroups = append(eqGroups, mathFindGroups(p, "oMath")...)
		}
	} else {
		eqGroups = mathFindGroups(root, "oMath")
	}
	var formulas []string
	for _, g := range eqGroups {
		el := mathBuildElement(g, 0)
		if el == nil {
			continue
		}
		if latex := strings.TrimSpace(docx.OMMLToLatex(el)); latex != "" {
			formulas = append(formulas, latex)
		}
	}
	return formulas, display
}

// mathPicts extracts fallback \pict images from \mmath group content (used when formula parsing fails).
// Only collects data at the pict group's own level; nested groups (picprop, etc.) are ignored.
func mathPicts(data []byte) []Image {
	var out []Image
	type capState struct {
		depth int
		pc    *pictCapture
	}
	var cur *capState
	depth := 0
	i := 0
	finish := func() {
		if cur == nil {
			return
		}
		pc := cur.pc
		cur = nil
		if len(pc.data) == 0 {
			return
		}
		ext, mime := pc.ext, pc.mime
		if ext == "" {
			ext, mime = detectPictType(pc.data)
		}
		if ext == "" {
			return
		}
		out = append(out, Image{Data: pc.data, Ext: ext, MIME: mime})
	}
	for i < len(data) {
		c := data[i]
		switch {
		case c == '{':
			depth++
			i++
		case c == '}':
			if cur != nil && depth == cur.depth {
				finish()
			}
			if depth > 0 {
				depth--
			}
			i++
		case c == '\\':
			i++
			if i >= len(data) {
				break
			}
			ch := data[i]
			if isAlpha(ch) {
				start := i
				for i < len(data) && isAlpha(data[i]) {
					i++
				}
				word := strings.ToLower(string(data[start:i]))
				param := 0
				if i < len(data) && (data[i] == '-' || isDigit(data[i])) {
					neg := false
					if data[i] == '-' {
						neg = true
						i++
					}
					ns := i
					for i < len(data) && isDigit(data[i]) {
						i++
					}
					if i > ns {
						v, _ := strconv.Atoi(string(data[ns:i]))
						if neg {
							v = -v
						}
						param = v
					}
				}
				if i < len(data) && data[i] == ' ' {
					i++
				}
				if word == "pict" && cur == nil {
					cur = &capState{depth: depth, pc: &pictCapture{}}
					continue
				}
				if cur != nil && depth == cur.depth {
					switch word {
					case "pngblip":
						cur.pc.ext, cur.pc.mime = "png", "image/png"
					case "jpegblip":
						cur.pc.ext, cur.pc.mime = "jpg", "image/jpeg"
					case "emfblip":
						cur.pc.ext, cur.pc.mime = "emf", "image/emf"
					case "macpict":
						cur.pc.ext, cur.pc.mime = "pict", "image/pict"
					case "wmetafile", "pmmetafile":
						cur.pc.ext, cur.pc.mime = "wmf", "image/x-wmf"
					case "dibitmap", "wbitmap":
						cur.pc.ext, cur.pc.mime = "bmp", "image/bmp"
					case "bin":
						if param > 0 {
							n := param
							if i+n > len(data) {
								n = len(data) - i
							}
							cur.pc.data = append(cur.pc.data, data[i:i+n]...)
							i += n
						}
					}
				}
				continue
			}
			if ch == '\'' {
				if i+2 < len(data) {
					if hb, ok := hexByte(data[i+1], data[i+2]); ok {
						i += 3
						if cur != nil && depth == cur.depth {
							cur.pc.data = append(cur.pc.data, hb)
						}
						continue
					}
				}
				i++
				continue
			}
			i++
			continue
		default:
			if cur != nil && depth == cur.depth {
				cur.pc.feedHex(c)
			}
			i++
		}
	}
	return out
}
