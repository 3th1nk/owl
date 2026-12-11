// Package assemble 提供 PDF 页面事实到结构的规则装配：行聚合、
// 页眉页脚判定、字号标题推断与列表检测。规则思路参照
// PdfCraft（text/order、reading，MIT OR Apache-2.0）与 docling，
// 全部为保守启发式，见仓库 AGENTS.md 的参数说明。
package assemble

import (
	"math"
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/interpret"
)

// Line 为聚合后的一行文本事实。
type Line struct {
	Text                  string
	X0, X1                float64 // 行的横向范围（用户空间，原点左下）
	Y                     float64 // 行基线中心
	Size                  float64 // 行内字号（取最大）
	Page                  int     // 页码，1 起
	PageWidth, PageHeight float64
}

// GroupLines 把字符事实聚合为行：y 中心聚类（容差取全部字号的中位数
// 一半），行内按 x 排序，间距超过 0.5 倍字号补空格。
// coordinates 保持用户空间（原点左下），翻转为投影层职责。
func GroupLines(glyphs []interpret.Glyph, pageNum int, pageWidth, pageHeight float64) []Line {
	if len(glyphs) == 0 {
		return nil
	}
	sizes := make([]float64, len(glyphs))
	for i, g := range glyphs {
		sizes[i] = g.Size
	}
	sort.Float64s(sizes)
	tolerance := sizes[len(sizes)/2] * 0.5
	if tolerance <= 0 {
		tolerance = 2
	}

	sorted := make([]interpret.Glyph, len(glyphs))
	copy(sorted, glyphs)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Y != sorted[j].Y {
			return sorted[i].Y > sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})

	var lines []Line
	var cur []interpret.Glyph
	curY := math.NaN()
	var prevGlyph *interpret.Glyph

	flush := func() {
		if len(cur) == 0 {
			return
		}
		lines = append(lines, buildLine(cur, pageNum, pageWidth, pageHeight))
		cur = cur[:0]
	}
	for _, g := range sorted {
		if !math.IsNaN(curY) && math.Abs(g.Y-curY) > tolerance {
			flush()
			curY = math.NaN()
			prevGlyph = nil
		}
		if math.IsNaN(curY) {
			curY = g.Y
		}
		// 重叠去重：同字符且位置几乎重合（假粗体/阴影的双字体逐字形
		// 重绘）丢弃后一个，对齐 poppler TextBlock::coalesce 的
		// keepSecond 语义（dupMaxPriDelta 0.1 / dupMaxSecDelta 0.2 ×
		// 字号）。正常重复字符（如 LL）的字距远超阈值不受影响。
		if prevGlyph != nil && g.Text == prevGlyph.Text &&
			math.Abs(g.X-prevGlyph.X) < 0.1*g.Size &&
			math.Abs(g.Y-prevGlyph.Y) < 0.2*g.Size {
			continue
		}
		cur = append(cur, g)
		prevGlyph = &cur[len(cur)-1]
	}
	flush()
	return lines
}

// buildLine 由一行内的字符事实构造行事实。
func buildLine(cur []interpret.Glyph, pageNum int, pageWidth, pageHeight float64) Line {
	sort.SliceStable(cur, func(i, j int) bool { return cur[i].X < cur[j].X })
	var text strings.Builder
	x0, x1 := math.MaxFloat64, -math.MaxFloat64
	size := 0.0
	prev := cur[0]
	for i, g := range cur {
		if i > 0 {
			// 间距判定用精确终点：上一段的 X1 与本段 X 的间隙超过
			// 字号的 0.3 倍（近似空格宽）时补空格；无 X1 数据时退回估值。
			gap := g.X - prev.X1
			if prev.X1 <= 0 {
				gap = g.X - prev.X
			}
			if gap > prev.Size*0.3 {
				text.WriteString(" ")
			}
		}
		text.WriteString(g.Text)
		x0 = math.Min(x0, g.X)
		end := g.X1
		if end <= 0 {
			end = g.X + estimateWidth(g)
		}
		x1 = math.Max(x1, end)
		if g.Size > size {
			size = g.Size
		}
		prev = g
	}
	lineText := text.String()
	// RTL 行：X 升序读出的字符序恰为逻辑序逆序。按 poppler 的输出
	// 形式重构逻辑序：行首 U+202B、行尾 U+202C，行内连续 LTR 子 run
	//（数字/拉丁及紧随的中性符）用 U+202A/U+202C 嵌入包裹。
	if isRTLText(lineText) {
		lineText = bidiLine(lineText)
	}
	return Line{
		Text:       lineText,
		X0:         x0,
		X1:         x1,
		Y:          cur[0].Y,
		Size:       size,
		Page:       pageNum,
		PageWidth:  pageWidth,
		PageHeight: pageHeight,
	}
}

// isRTLText 判定行文本是否 RTL 主导：**强方向字符**（希伯来/阿拉伯
// 区与呈现形区）过半即 RTL——数字/拉丁为弱方向不计入分母，混合行
//（如 עובד:00123 数字占多数）仍按 poppler 判 RTL（issue12705 曾因
// 数字计入分母而失判不反转）。
func isRTLText(s string) bool {
	total, rtl := 0, 0
	for _, r := range s {
		if (r >= 0x0590 && r <= 0x08FF) || (r >= 0xFB50 && r <= 0xFDFF) || (r >= 0xFE70 && r <= 0xFEFF) {
			rtl++
			total++
		} else if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
			total++
		}
	}
	return total > 0 && rtl*2 > total
}

// isLTRChar 判定 LTR 子 run 的成员：数字与拉丁字母（弱/LTR 方向）。
func isLTRChar(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
}

// isNeutralChar 判定中性字符（空格/标点）：方向随邻接 run。
func isNeutralChar(r rune) bool {
	return !isLTRChar(r) &&
		!((r >= 0x0590 && r <= 0x08FF) || (r >= 0xFB50 && r <= 0xFDFF) || (r >= 0xFE70 && r <= 0xFEFF))
}

// bidiLine 把视觉序（X 升序）行文本重构为 poppler 式逻辑序输出：
// 按字符方向切 run（RTL 强方向 / LTR 数字拉丁 / 中性随邻），段序列
// 从右往左读（视觉序反转），RTL 段反转字符、LTR 段保序并包
// U+202A/U+202C；行首 U+202B 行尾 U+202C。中性段归属视觉右邻段
//（reversed 后置于段后）。
func bidiLine(visual string) string {
	// 切段：[方向, 文本]；中性段并入前一段（视觉左邻），行首中性并入后一段。
	type seg struct {
		ltr bool
		buf []rune
	}
	var segs []seg
	for _, r := range visual {
		dirLTR := isLTRChar(r)
		neutral := isNeutralChar(r)
		if neutral && len(segs) > 0 {
			segs[len(segs)-1].buf = append(segs[len(segs)-1].buf, r)
			continue
		}
		if len(segs) > 0 && segs[len(segs)-1].ltr == dirLTR && !neutral {
			segs[len(segs)-1].buf = append(segs[len(segs)-1].buf, r)
			continue
		}
		segs = append(segs, seg{ltr: dirLTR, buf: []rune{r}})
	}
	// 段序列反转（RTL 主行从右往左读）；RTL 段段内反转、LTR 段保序。
	var b strings.Builder
	b.WriteRune('\u202B')
	ltrOpen := false
	for i := len(segs) - 1; i >= 0; i-- {
		s := segs[i]
		text := string(s.buf)
		if s.ltr {
			if !ltrOpen {
				b.WriteRune('\u202A')
				ltrOpen = true
			}
			b.WriteString(text)
		} else {
			if ltrOpen {
				b.WriteRune('\u202C')
				ltrOpen = false
			}
			b.WriteString(reverseString(text))
		}
	}
	if ltrOpen {
		b.WriteRune('\u202C')
	}
	b.WriteRune('\u202C')
	return b.String()
}

// reverseString 按 rune 反转字符串。
func reverseString(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// estimateWidth 估算字符事实的横向宽度：无字宽度量时按字号 × 字符
// 估值（CJK 满宽、拉丁半宽的混合近似）。
func estimateWidth(g interpret.Glyph) float64 {
	w := 0.0
	for _, r := range g.Text {
		if r > 0x2E80 { // CJK 与全宽区
			w += g.Size
		} else {
			w += g.Size * 0.5
		}
	}
	if w == 0 {
		w = g.Size * 0.5
	}
	return w
}

// NormalizeText 归一化行文本用于重复性比较：压缩空白。
func NormalizeText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
