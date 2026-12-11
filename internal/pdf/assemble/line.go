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
	// RTL 行：X 升序读出的字符序恰为逻辑序逆序——反转整行并加
	// U+202B/U+202C 包裹，对齐 poppler 的 bidi 输出。仅当行内映射
	// 字符主体落在阿拉伯/希伯来区才触发。
	if isRTLText(lineText) {
		lineText = "\u202B" + reverseString(lineText) + "\u202C"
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

// isRTLText 判定行文本是否 RTL 主导：非空白 rune 中过半落在希伯来/
// 阿拉伯基本区与呈现形区。
func isRTLText(s string) bool {
	total, rtl := 0, 0
	for _, r := range s {
		if r == ' ' || r == '\t' {
			continue
		}
		total++
		if (r >= 0x0590 && r <= 0x08FF) || (r >= 0xFB50 && r <= 0xFDFF) || (r >= 0xFE70 && r <= 0xFEFF) {
			rtl++
		}
	}
	return total > 0 && rtl*2 > total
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
