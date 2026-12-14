package assemble

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Kind 为行的装配分类。
type Kind int

const (
	KindBody   Kind = iota // 正文
	KindHeader             // 页眉（家具）
	KindFooter             // 页脚（家具）
	KindTitle              // 标题（层级在 Level）
)

// ClassifiedLine 为分类后的行。
type ClassifiedLine struct {
	Line
	Kind      Kind
	Level     int    // 标题层级（1..maxLevels），非标题为 0
	DocTitle  bool   // 全文首个最高档标题（文档标题）
	List      bool   // 列表项
	ListText  string // 剥离列表符号后的文本
	ListLevel int    // 列表缩进层级，0 起
}

// 位置区域与重复性参数（保守值，见批准计划的规则说明）。
const (
	headerZone  = 0.12 // 页高顶部 12%
	footerZone  = 0.10 // 页高底部 10%
	titleRatio  = 1.15 // 标题字号 ≥ 基准 × 1.15
	titleMaxRun = 120  // 标题最大字符数
	bandRatio   = 0.05 // 字号聚类相对差
	maxLevels   = 3    // 标题最多 3 档
	minBodyRune = 8    // 参与字号统计的单行最少字符数
)

// 页码模式：行首尾可带短横线的纯数字，或 "Page N"。
var (
	pageNumRe  = regexp.MustCompile(`^\s*[-–—]?\s*\d{1,4}\s*[-–—]?\s*$`)
	pageWordRe = regexp.MustCompile(`^\s*Page\s+\d{1,4}\s*$`)
)

// 列表符号模式。
var (
	bulletRe    = regexp.MustCompile(`^[-–—•●◦‣▪·○*]\s+`)
	numItemRe   = regexp.MustCompile(`^\d{1,3}[.、)]\s+`)
	alphaItemRe = regexp.MustCompile(`^[A-Za-z][.、)]\s+`)
	cjkItemRe   = regexp.MustCompile(`^[一二三四五六七八九十]+[、.]\s*`)
	listRules   = []*regexp.Regexp{bulletRe, numItemRe, alphaItemRe, cjkItemRe}
)

// Classify 对全文档的行做装配分类（输入按页序排列）。
func Classify(pages [][]Line) [][]ClassifiedLine {
	baseSize := BaseFontSize(pages)

	// 页眉页脚候选：位置区域内的行，按归一化文本计出现页数。
	repeat := map[string]int{}
	for _, lines := range pages {
		seen := map[string]bool{}
		for _, ln := range lines {
			if !inEdgeZone(ln) {
				continue
			}
			key := NormalizeText(ln.Text)
			if seen[key] {
				continue
			}
			seen[key] = true
			repeat[key]++
		}
	}

	// 标题候选：字号达标或粗体/斜体同字号（LaTeX 小节粗体同字号与
	// amsart 斜体同字号是漏检主因，arXiv 语料实测覆盖率 15%）、长度
	// 受限、非家具。竖排行（水印戳，tm 或 CTM 旋转、横向推进远小于
	// 预期宽度）在横排为主的页上排除；整页旋转文档不排除。样式中性
	// 化：基准字号的字体众数本身带样式时（通篇粗体/斜体）信号失效，
	// 避免整文标题化。
	rotCount := make([]int, len(pages))
	for pi, lines := range pages {
		for _, ln := range lines {
			if lnRotated(ln) {
				rotCount[pi]++
			}
		}
	}
	bodyFont := dominantBodyFont(pages, baseSize)
	type cand struct {
		pageIdx, lineIdx int
		size             float64
	}
	var cands []cand
	for pi, lines := range pages {
		for li, ln := range lines {
			if inEdgeZone(ln) && (repeat[NormalizeText(ln.Text)] >= 2 || isPageNumber(ln.Text)) {
				continue
			}
			if lnRotated(ln) && rotCount[pi]*2 <= len(lines) {
				continue
			}
			styled := (isBoldFontName(ln.FontName) || isItalicFontName(ln.FontName) ||
				isCapsFontName(ln.FontName)) && ln.FontName != bodyFont
			sizeOK := ln.Size >= baseSize*titleRatio
			styledOK := styled && ln.Size >= baseSize*0.95
			if (!sizeOK && !styledOK) || len([]rune(ln.Text)) > titleMaxRun {
				continue
			}
			if isDisplayMathOrSymbolLine(ln.Text) {
				continue
			}
			cands = append(cands, cand{pi, li, ln.Size})
		}
	}

	// 字号降序聚类分档（同档 = 相对差 < bandRatio），最多 maxLevels 档。
	// 编号候选不进分档、不占档位：层级由显式编号给出（档位在标题/水印
	// 垃圾多的文档会被挤出 maxLevels，编号标题随之整层丢失——arXiv 语料
	// 实测 12pt 小节落在第 4 档被整体丢弃）。
	levels := map[[2]int]int{}
	numbered := map[[2]int]int{}
	for _, c := range cands {
		if nl := headingNumberLevel(pages[c.pageIdx][c.lineIdx].Text); nl > 0 {
			numbered[[2]int{c.pageIdx, c.lineIdx}] = nl
		}
	}
	if len(cands) > 0 {
		sort.SliceStable(cands, func(i, j int) bool { return cands[i].size > cands[j].size })
		var bands []float64
		for _, c := range cands {
			key := [2]int{c.pageIdx, c.lineIdx}
			if _, ok := numbered[key]; ok {
				continue
			}
			pos := -1
			for bi, b := range bands {
				if c.size >= b*(1-bandRatio) {
					pos = bi
					break
				}
			}
			if pos < 0 {
				if len(bands) >= maxLevels {
					continue
				}
				bands = append(bands, c.size)
				pos = len(bands) - 1
			}
			levels[key] = pos
		}
	}

	// 逐行输出分类。
	out := make([][]ClassifiedLine, len(pages))
	titleAssigned := false
	for pi, lines := range pages {
		out[pi] = make([]ClassifiedLine, len(lines))
		prevList := false
		firstListX := math.Inf(1)
		for li, ln := range lines {
			cl := ClassifiedLine{Line: ln, ListText: ln.Text}
			key := NormalizeText(ln.Text)
			if inEdgeZone(ln) && (repeat[key] >= 2 || isPageNumber(ln.Text)) {
				if ln.Y >= ln.PageHeight*(1-headerZone) {
					cl.Kind = KindHeader
				} else {
					cl.Kind = KindFooter
				}
				out[pi][li] = cl
				prevList = false
				continue
			}
			if nl, ok := numbered[[2]int{pi, li}]; ok {
				cl.Kind = KindTitle
				cl.Level = nl
				out[pi][li] = cl
				prevList = false
				continue
			}
			if lvl, ok := levels[[2]int{pi, li}]; ok {
				cl.Kind = KindTitle
				cl.Level = lvl + 1
				if lvl == 0 && !titleAssigned {
					cl.DocTitle = true
					titleAssigned = true
				}
				out[pi][li] = cl
				prevList = false
				continue
			}
			if item, ok := matchListItem(ln.Text); ok {
				cl.Kind = KindBody
				cl.List = true
				cl.ListText = item
				switch {
				case !prevList:
					firstListX, cl.ListLevel = ln.X0, 0
				case ln.X0 > firstListX+ln.Size:
					cl.ListLevel = 1
				}
				out[pi][li] = cl
				prevList = true
				continue
			}
			cl.Kind = KindBody
			out[pi][li] = cl
			prevList = false
		}
	}
	return out
}

// BaseFontSize 返回全文档正文基准字号：非边区且字符数达标的行内
// 字号众数；无样本时退化为全文档最大字号。
func BaseFontSize(pages [][]Line) float64 {
	count := map[int]int{}
	sizeOf := map[int]float64{}
	total := 0
	for _, lines := range pages {
		for _, ln := range lines {
			if inEdgeZone(ln) || len([]rune(ln.Text)) < minBodyRune {
				continue
			}
			key := int(ln.Size * 2) // 0.5pt 步进量化
			count[key]++
			sizeOf[key] = ln.Size
			total++
		}
	}
	if total == 0 {
		best := 0.0
		for _, lines := range pages {
			for _, ln := range lines {
				if ln.Size > best {
					best = ln.Size
				}
			}
		}
		return best
	}
	bestKey, bestN := 0, -1
	for k, n := range count {
		if n > bestN {
			bestKey, bestN = k, n
		}
	}
	return sizeOf[bestKey]
}

// inEdgeZone 判断行是否位于页眉/页脚区域。
func inEdgeZone(ln Line) bool {
	if ln.PageHeight <= 0 {
		return false
	}
	ratio := ln.Y / ln.PageHeight
	return ratio >= 1-headerZone || ratio < footerZone
}

// isPageNumber 判断纯页码模式。
func isPageNumber(text string) bool {
	return pageNumRe.MatchString(text) || pageWordRe.MatchString(text)
}

// matchListItem 匹配行首列表符号，返回剥离符号后的文本。
func matchListItem(text string) (string, bool) {
	text = strings.TrimLeft(text, " \t")
	if text == "" {
		return "", false
	}
	for _, re := range listRules {
		if loc := re.FindStringIndex(text); loc != nil && loc[0] == 0 {
			return strings.TrimLeft(text[loc[1]:], " \t"), true
		}
	}
	return "", false
}

// headingNumberLevel 提取行首显式编号的层级深度："1 Introduction"→1、
// "2.1 Starlike"→2、"3.4.1 X"→3；无编号返回 0。编号是技术文档小节
// 层级的可靠来源（arXiv hyperref 树深度与之逐条一致的实测前提）。
var headingNumRe = regexp.MustCompile(`^(\d{1,3}(?:\.\d{1,3})*)\.?\s+\S`)

func headingNumberLevel(text string) int {
	m := headingNumRe.FindStringSubmatch(strings.TrimLeft(text, " \t"))
	if m == nil {
		return 0
	}
	return strings.Count(m[1], ".") + 1
}

// isBoldFontName 字体名粗体信号：常见粗体字重词（Medium 视觉粗度
// 不足不识别；subset 前缀不影响包含判断）。
func isBoldFontName(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "bold") || strings.Contains(n, "black") ||
		strings.Contains(n, "semibold") || strings.Contains(n, "extrabold") ||
		strings.Contains(n, "heavy") || strings.Contains(n, "demi")
}

// isItalicFontName 字体名斜体信号（amsart 类小节为斜体同字号，
// arXiv 语料实测）；oblique 视同斜体。
func isItalicFontName(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "italic") || strings.Contains(n, "oblique")
}

// isCapsFontName 小型大写字体信号（LMRomanCaps10/CMCSC 等，AMS 风格
// 小节标题的常态；arXiv 语料实测该类标题无任何其它信号可辨）。
func isCapsFontName(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "caps") || strings.Contains(n, "csc")
}

// lnRotated 判断行是否竖排：字符事实的 tm 旋转标志，或横向推进远
// 小于预期宽度（预期 ≈ 0.55em/字；arXiv 戳的旋转走 CTM，tm 标志
// 探不到，宽度判定兜底）。
func lnRotated(ln Line) bool {
	if ln.Rotated {
		return true
	}
	n := len([]rune(ln.Text))
	if n == 0 {
		return false
	}
	return ln.X1-ln.X0 < 0.25*0.55*float64(n)*ln.Size
}

// dominantBodyFont 基准字号行的字体众数（粗体中性化的基准）：
// 非边区、字符数达标且字号量化后等于基准的行；无样本返回空串。
func dominantBodyFont(pages [][]Line, baseSize float64) string {
	count := map[string]int{}
	key := int(baseSize * 2)
	for _, lines := range pages {
		for _, ln := range lines {
			if inEdgeZone(ln) || len([]rune(ln.Text)) < minBodyRune || ln.FontName == "" {
				continue
			}
			if int(ln.Size*2) == key {
				count[ln.FontName]++
			}
		}
	}
	best, bestN := "", 0
	for n, c := range count {
		if c > bestN {
			best, bestN = n, c
		}
	}
	return best
}

// eqNumTailRe 匹配行尾的独立公式编号（如 "(1)"、"(2.3)"、"[4]"）。
var eqNumTailRe = regexp.MustCompile(`\s*(?:\(\d+(?:\.\d+)*\)|\[\d+(?:\.\d+)*\])$`)

// isDisplayMathOrSymbolLine 保守过滤明显非标题的纯符号装饰行与独立数学
// 公式行（display math），避免其以大字号/斜体样式被误判为标题或抢占
// DocTitle 与字号档位。带显式小节编号的行一律豁免。
func isDisplayMathOrSymbolLine(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" {
		return true
	}
	if headingNumberLevel(s) > 0 {
		return false
	}

	var hasAlnum, hasStrongMathOp, hasCJKWord bool
	latinRun, maxLatinWord, cjkRun := 0, 0, 0
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			hasAlnum = true
		}
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			latinRun++
			if latinRun > maxLatinWord {
				maxLatinWord = latinRun
			}
		} else {
			latinRun = 0
		}
		if unicode.Is(unicode.Han, r) {
			cjkRun++
			if cjkRun >= 2 {
				hasCJKWord = true
			}
		} else {
			cjkRun = 0
		}
		if isStrongMathOp(r) {
			hasStrongMathOp = true
		}
	}
	if !hasAlnum {
		return true
	}
	if !hasStrongMathOp {
		return false
	}
	// 含强数学算符且带公式尾号，或不含常规英文词（≥4 字母）与中文词（≥2 汉字）。
	if eqNumTailRe.MatchString(s) {
		return true
	}
	return !hasCJKWord && maxLatinWord < 4
}

func isStrongMathOp(r rune) bool {
	switch r {
	case '=', '≤', '≥', '≠', '≈', '≡',
		'∈', '∉', '⊂', '⊆', '⊃', '⊇', '∪', '∩',
		'∑', '∏', '∫', '∬', '∮', '∂', '∇',
		'∀', '∃', '→', '←', '⇒', '⇐', '⇔',
		'∞', '±', '∓', '√', '∝', '⊥', '∥', '⊗', '⊕':
		return true
	}
	return false
}
