package assemble

import (
	"math"
	"regexp"
	"sort"
	"strings"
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

	// 标题候选：字号达标、长度受限、非列表、非家具。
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
			if ln.Size >= baseSize*titleRatio &&
				len([]rune(ln.Text)) <= titleMaxRun && !isListItemLine(ln.Text) {
				cands = append(cands, cand{pi, li, ln.Size})
			}
		}
	}

	// 字号降序聚类分档（同档 = 相对差 < bandRatio），最多 maxLevels 档。
	levels := map[[2]int]int{}
	if len(cands) > 0 {
		sort.SliceStable(cands, func(i, j int) bool { return cands[i].size > cands[j].size })
		var bands []float64
		for _, c := range cands {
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
			levels[[2]int{c.pageIdx, c.lineIdx}] = pos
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

// isListItemLine 判断是否列表项行（供标题候选排除）。
func isListItemLine(text string) bool {
	_, ok := matchListItem(text)
	return ok
}
