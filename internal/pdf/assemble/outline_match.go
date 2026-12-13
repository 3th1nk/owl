package assemble

import (
	"strings"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// ApplyOutlineLevels 用书签树锚定标题：两段式。
//
// 第一段：已检出标题行在同一页与书签文本配对（归一化互为包含，沿用
// 既有行为），命中行以书签深度覆盖启发式层级——每条书签至多消费一次。
//
// 第二段（反推）：未消费书签在同一页找正文行，归一化**相等**或强包含
// （较短方 ≥ 长方 60% 且 ≥6 字符）时把该行升为标题、层级取书签深度
// ——LaTeX 小型大写（LMRomanCaps10）与更小字号（9pt "Setting"）等
// 无静态信号可辨的小节样式是 arXiv 语料 L2 漏检 1078 条的主要构成，
// 只有书签能给权威答案，MinerU 的版面模型同理。防误升：仅正文行、
// 非列表、非边区，弱包含不升。
func ApplyOutlineLevels(classified [][]ClassifiedLine, items []syntax.OutlineItem) {
	used := make([]bool, len(items))
	byPage := make(map[int][]int, len(items))
	for i, it := range items {
		if it.Page > 0 && it.Title != "" {
			byPage[it.Page] = append(byPage[it.Page], i)
		}
	}
	// 第一段：标题行配对，覆盖层级。
	for _, lines := range classified {
		for li := range lines {
			cl := &lines[li]
			if cl.Kind != KindTitle || cl.Page <= 0 {
				continue
			}
			if i, ok := bestBookmark(byPage, items, used, cl.Page, cl.Text, false); ok {
				cl.Level = items[i].Level
				used[i] = true
			}
		}
	}
	// 第二段：反推升格。
	for _, lines := range classified {
		for li := range lines {
			cl := &lines[li]
			if cl.Kind != KindBody || cl.List || cl.Page <= 0 || inEdgeZone(cl.Line) {
				continue
			}
			if i, ok := bestBookmark(byPage, items, used, cl.Page, cl.Text, true); ok {
				cl.Kind = KindTitle
				cl.Level = items[i].Level
				used[i] = true
			}
		}
	}
}

// bestBookmark 在同页未消费书签中找与文本归一化互为包含的最佳条目；
// strict 时要求相等或强包含（防正文句偶含书签词被误升）。
func bestBookmark(byPage map[int][]int, items []syntax.OutlineItem, used []bool, page int, text string, strict bool) (int, bool) {
	t := NormalizeText(text)
	if t == "" {
		return 0, false
	}
	best, bestSim := -1, -1
	for _, i := range byPage[page] {
		if used[i] {
			continue
		}
		b := NormalizeText(items[i].Title)
		if b == "" {
			continue
		}
		if t != b && !strings.Contains(t, b) && !strings.Contains(b, t) {
			continue
		}
		if strict && !strongPair(t, b) {
			continue
		}
		if s := commonPrefixLen(t, b); s > bestSim {
			best, bestSim = i, s
		}
	}
	if best < 0 {
		return 0, false
	}
	return best, true
}

// strongPair 强包含判定：相等直过；否则较短方 ≥ 长方 60% 且 ≥6 字符。
func strongPair(a, b string) bool {
	if a == b {
		return true
	}
	m, n := len(a), len(b)
	if m > n {
		m, n = n, m
	}
	return m >= 6 && m*5 >= n*3
}

// commonPrefixLen 归一化文本的最长公共前缀（字节级，UTF-8 自同步保证
// 前缀字节即前缀字符）。
func commonPrefixLen(a, b string) int {
	n := 0
	for n < len(a) && n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}
