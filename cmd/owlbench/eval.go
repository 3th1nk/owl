package main

// olmOCR-Bench 测试判定（对齐 allenai/olmocr olmocr/bench/tests.py，
// 2026-12-15 核对；math 类型需 KaTeX 渲染比对，Go 不移植——调用方跳过）。
//
// 与 Python 原版的刻意偏差（登记 docs/benchmarks.md）：partial_ratio 与
// find_near_matches 的原生实现为 rapidfuzz/fuzzysearch 库；此处以
// Levenshtein 自由起点对齐 DP 等价实现（partial_ratio 的库实现基于
// Indel 距离，替换计 2 分而非 1 分——对判定阈值的影响在等价性校验里
// 以 owl 基线跑批口径覆盖，回归门按 owl 自身基线计）。

import (
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// normalizeText 对齐 tests.py 的 normalize_text：markdown 剥离 → 空白
// 折叠 → NFC → 标点 ASCII 化。
func normalizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	// <br> 与 <br/> → 空格
	s = replaceRegex(s, "<br>", "<br/>", " ")
	// 粗体（**…** 与 __…__，单行内）
	s = stripPaired(s, "**")
	s = stripPaired(s, "__")
	s = strings.ReplaceAll(s, "<b>", "")
	s = strings.ReplaceAll(s, "</b>", "")
	s = strings.ReplaceAll(s, "<i>", "")
	s = strings.ReplaceAll(s, "</i>", "")
	// 斜体（*…* 与 _…_ 成对，单行内）
	s = stripPaired(s, "*")
	s = stripPaired(s, "_")
	// 空白折叠
	s = collapseSpace(s)
	// NFC 归一
	s = normNFC(s)
	// 标点 ASCII 化
	r := strings.NewReplacer(
		"‘", "'", "’", "'", "‚", "'",
		"“", `"`, "”", `"`, "„", `"`,
		"＿", "_", "–", "-", "—", "-", "‑", "-", "‒", "-", "−", "-",
		"\u00b5", "\u03bc",
	)
	return r.Replace(s)
}

// replaceRegex 替换字面 <br>/<br/> 变体（避免引入 regexp 依赖路径——
// 就地处理两种形态）。
func replaceRegex(s, a, b, repl string) string {
	for _, pat := range []string{a, b} {
		s = strings.ReplaceAll(s, pat, repl)
	}
	return s
}

// stripPaired 移除成对标记（单行内：闭合不得跨行；未闭合的标记按
// 字面保留）。线性单遍：每个标记出现至多触发一次 Index，整体 O(n×标记数)
// ——旧实现遇未闭合标记逐字节全文重扫为 O(n²)，评测"挂起"数十分钟的根因
// （md 里孤立 * / _ 极常见：3*3、snake_case）。
func stripPaired(s, mark string) string {
	if !strings.Contains(s, mark) {
		return s
	}
	var b strings.Builder
	i := 0
	for i < len(s) {
		lineEnd := strings.IndexByte(s[i:], '\n')
		segEnd := len(s)
		if lineEnd >= 0 {
			segEnd = i + lineEnd
		}
		// 行内逐对消费标记。
		j := i
		for j < segEnd {
			k := strings.Index(s[j:segEnd], mark)
			if k < 0 {
				b.WriteString(s[j:segEnd])
				j = segEnd
				break
			}
			k += j
			closeK := strings.Index(s[k+len(mark):segEnd], mark)
			if closeK < 0 {
				// 未闭合：标记按字面保留，跳过该标记继续。
				b.WriteString(s[j : k+len(mark)])
				j = k + len(mark)
				continue
			}
			closeK += k + len(mark)
			b.WriteString(s[j:k])
			b.WriteString(s[k+len(mark) : closeK])
			j = closeK + len(mark)
		}
		if lineEnd < 0 {
			break
		}
		b.WriteString("\n")
		i = segEnd + 1
	}
	return b.String()
}

// collapseSpace 折叠全部空白为单空格。
func collapseSpace(s string) string {
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
			}
			prevSpace = true
			continue
		}
		prevSpace = false
		b.WriteRune(r)
	}
	return strings.Trim(b.String(), " ")
}

// normNFC 经 x/text/unicode/norm。
func normNFC(s string) string { return norm.NFC.String(s) }

// partialRatio 计算 needle 相对 haystack 的最佳模糊包含相似度（0–100）。
// 自由起点 Levenshtein 对齐：best = min_j dp[m][j]，similarity =
// (1 - best/len(needle)) × 100。
func partialRatio(needle, hay string) float64 {
	if len(needle) == 0 || len(hay) == 0 {
		if len(needle) == len(hay) {
			return 100
		}
		return 0
	}
	n, h := []rune(needle), []rune(hay)
	m := len(n)
	prev := make([]int, len(h)+1)
	cur := make([]int, len(h)+1)
	for j := 0; j <= len(h); j++ {
		prev[j] = 0 // 自由起点
	}
	best := m
	for i := 1; i <= m; i++ {
		cur[0] = i
		for j := 1; j <= len(h); j++ {
			cost := 1
			if n[i-1] == h[j-1] {
				cost = 0
			}
			v := prev[j-1] + cost // 替换/匹配
			if prev[j]+1 < v {
				v = prev[j] + 1 // needle 删字符
			}
			if cur[j-1]+1 < v {
				v = cur[j-1] + 1 // needle 插字符
			}
			cur[j] = v
		}
		if cur[len(h)] < best {
			best = cur[len(h)]
		}
		for j := 0; j <= len(h); j++ {
			if cur[j] < best {
				best = cur[j] // 任意中间位置即可能是最佳窗口终点
			}
		}
		prev, cur = cur, prev
	}
	return (1 - float64(best)/float64(m)) * 100
}

// nearMatchStarts 返回 needle 在 haystack 中编辑距离 ≤ maxDist 的全部
// 匹配起点（自由起点 DP，start 列随最优路径回溯）。
func nearMatchStarts(needle, hay string, maxDist int) []int {
	n, h := []rune(needle), []rune(hay)
	m := len(n)
	if m == 0 || len(h) == 0 {
		return nil
	}
	prevD := make([]int, len(h)+1)
	curD := make([]int, len(h)+1)
	prevS := make([]int, len(h)+1)
	curS := make([]int, len(h)+1)
	for j := 0; j <= len(h); j++ {
		prevD[j] = 0
		prevS[j] = j
	}
	ends := []int{}
	for i := 1; i <= m; i++ {
		curD[0] = i
		curS[0] = 0
		for j := 1; j <= len(h); j++ {
			cost := 1
			if n[i-1] == h[j-1] {
				cost = 0
			}
			best, st := prevD[j-1]+cost, prevS[j-1]
			if prevD[j]+1 < best {
				best, st = prevD[j]+1, prevS[j]
			}
			if curD[j-1]+1 < best {
				best, st = curD[j-1]+1, curS[j-1]
			}
			curD[j], curS[j] = best, st
		}
		for j := 0; j <= len(h); j++ {
			if curD[j] <= maxDist && (i == m) {
				ends = append(ends, curS[j])
			}
		}
		prevD, curD = curD, prevD
		prevS, curS = curS, prevS
	}
	// 去重保序。
	seen := map[int]bool{}
	var out []int
	for _, s := range ends {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// runTest 分派单条测试判定。math 返回 (false, "not-implemented")。
func runTest(tc *testcase, md string) (bool, string) {
	switch tc.Type {
	case "present", "absent":
		return runPresence(tc, md, tc.Type == "absent")
	case "order":
		return runOrder(tc, md)
	case "baseline":
		return runBaseline(tc, md)
	case "format":
		return runFormat(tc, md)
	case "footnote":
		return runFootnote(tc, md)
	case "table":
		return runTable(tc, md)
	case "math":
		return false, "math type requires KaTeX rendering comparison, not implemented"
	}
	return false, "unknown type " + tc.Type
}

// presenceThreshold 阈值 = 1 - max_diffs/len(query)。
func presenceThreshold(query string, maxDiffs int) float64 {
	l := len([]rune(query))
	if l == 0 {
		l = 1
	}
	return 1.0 - float64(maxDiffs)/float64(l)
}

// runPresence present/absent。
func runPresence(tc *testcase, md string, absent bool) (bool, string) {
	query := normalizeText(tc.Text)
	doc := normalizeText(md)
	if tc.CaseSensitiveOff {
		query, doc = strings.ToLower(query), strings.ToLower(doc)
	}
	// first_n / last_n 截断（基准语料当前未用，支持保留）。
	rn := []rune(doc)
	if tc.FirstN != nil && tc.LastN != nil {
		doc = string(rn[:minInt(*tc.FirstN, len(rn))]) + string(rn[maxInt(0, len(rn)-*tc.LastN):])
	} else if tc.FirstN != nil {
		doc = string(rn[:minInt(*tc.FirstN, len(rn))])
	} else if tc.LastN != nil {
		doc = string(rn[maxInt(0, len(rn)-*tc.LastN):])
	}
	threshold := presenceThreshold(query, tc.MaxDiffs)
	best := partialRatio(query, doc) / 100
	if absent {
		if best < threshold {
			return true, ""
		}
		return false, fmt.Sprintf("expected absent %q (threshold %.3f, best %.3f)", trunc(query, 40), threshold, best)
	}
	if best >= threshold {
		return true, ""
	}
	return false, fmt.Sprintf("expected present %q (threshold %.3f, best %.3f)", trunc(query, 40), threshold, best)
}

// runOrder order：before 与 after 双 near-match 且 before 在前。
func runOrder(tc *testcase, md string) (bool, string) {
	doc := normalizeText(md)
	before := normalizeText(tc.Before)
	after := normalizeText(tc.After)
	bm := nearMatchStarts(before, doc, tc.MaxDiffs)
	am := nearMatchStarts(after, doc, tc.MaxDiffs)
	if len(bm) == 0 {
		return false, fmt.Sprintf("before %q not matched (max_l_dist %d)", trunc(before, 40), tc.MaxDiffs)
	}
	if len(am) == 0 {
		return false, fmt.Sprintf("after %q not matched (max_l_dist %d)", trunc(after, 40), tc.MaxDiffs)
	}
	for _, bs := range bm {
		for _, as := range am {
			if bs < as {
				return true, ""
			}
		}
	}
	return false, "no before/after position pair found in order"
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
