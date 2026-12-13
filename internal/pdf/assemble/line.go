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
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// Line 为聚合后的一行文本事实。
type Line struct {
	Text                  string
	X0, X1                float64 // 行的横向范围（用户空间，原点左下）
	Y                     float64 // 行基线中心
	Size                  float64 // 行内字号（取最大）
	Page                  int     // 页码，1 起
	PageWidth, PageHeight float64
	FontName              string // 行内占比最大的字体基础名，供粗体信号；可为空
	Rotated               bool   // 过半字符事实带旋转分量（竖排水印戳等）
	// Marks 为行内标记内容 (StructParents, MCID) → 字符数直方图，仅
	// Tagged PDF 文档非 nil（syntax.MarkKey 编码键），供结构树锚定标题。
	Marks map[int64]int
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

	// RTL 行按 glyph 级重构逻辑序：块序反转、glyph 文本保持原样——
	// ToUnicode dst（单连字字形映射双码位）是规范规定的逻辑序，
	// 字符级反转会把 dst 颠倒（lam-alef 连字实测：poppler 字符级
	// 反转输出 0623 0644，规范序为 0644 0623）。
	rtl := lineIsRTL(cur)
	if rtl {
		cur = reverseRuns(cur)
	}

	var text strings.Builder
	if rtl {
		text.WriteRune('\u202B')
	}
	x0, x1 := math.MaxFloat64, -math.MaxFloat64
	size := 0.0
	ltrOpen := false
	openLTR := func(on bool) {
		if on && !ltrOpen {
			text.WriteRune('\u202A')
			ltrOpen = true
		} else if !on && ltrOpen {
			text.WriteRune('\u202C')
			ltrOpen = false
		}
	}
	prevLTR := false

	// 词界两段式（对齐 poppler TextOutputDev 的 addChar + TextLine::
	// coalesce）：第一段按 0.1×字号切原始词段（相关实测：RelatedWork
	// 边界 gap/size=0.250 须切），负间隙重叠（-0.2×字号）与字号变化
	// 同切；第二段行级自适应回并——全部子词为单字符时（均匀字距被
	// 第一段切散的形态，如 french_diacritics 全行 0.331 均匀间距），
	// 阈值取 1.3×行内最小正间隙（封顶 0.4×字号），显著大于行内特征
	// 间距的边界才成词界；含多字符子词的行阈值为 0.03×字号。单一
	// 静态阈值无法同时满足两形态（0.36 阈值实验全量净负已回滚）。
	breaks := make([]bool, len(cur))
	deltas := make([]float64, len(cur))
	for i := 1; i < len(cur); i++ {
		g, p := cur[i], cur[i-1]
		gap := g.X - p.X1
		if p.X1 <= 0 {
			gap = g.X - p.X
		}
		deltas[i] = gap
		// CJK-CJK 边界切分阈值放宽到 0.4×字号：CJK 排版无词间空格，
		// ≤0.4em 的字距拉开是排版行为而非分词（vertical-text-selection
		// 的 0.2em 跟踪实测被逐字切分；issue8424 韩文 jamo 表列间隙
		// 3.75×size 仍切分保空格）。0.4 与 poppler 的 maxWideCharSpacing
		// 上限同源。
		splitThr := 0.1 * g.Size
		if cjkRune(p.Text) && cjkRune(g.Text) {
			splitThr = 0.4 * g.Size
		}
		breaks[i] = gap > splitThr || gap < -0.2*p.Size
	}
	szFirst := cur[0].Size
	threshold := 0.03 * szFirst
	allSingle := true
	{
		count := len([]rune(cur[0].Text))
		for i := 1; i < len(cur); i++ {
			if breaks[i] {
				if count > 1 {
					allSingle = false
					break
				}
				count = len([]rune(cur[i].Text))
			} else {
				count += len([]rune(cur[i].Text))
			}
		}
		if count > 1 {
			allSingle = false
		}
	}
	if allSingle && len(cur) > 1 {
		minSpace := math.Inf(1)
		for i := 1; i < len(cur); i++ {
			if breaks[i] && deltas[i] > 0 && deltas[i] < minSpace {
				minSpace = deltas[i]
			}
		}
		if minSpace > 0 && !math.IsInf(minSpace, 1) {
			threshold = 1.3 * minSpace
			if capSp := 0.4 * szFirst; threshold > capSp {
				threshold = capSp
			}
		}
	}

	for i, g := range cur {
		if i > 0 {
			// 仅子词边界处按行级自适应阈值补空格；子词内部（均匀字距）
			// 不补——poppler 的 0.1×字号切词 + 行级回并的两段语义。
			if breaks[i] && deltas[i] >= threshold {
				text.WriteString(" ")
			}
		}
		if rtl {
			ltr := glyphIsLTR(g, prevLTR)
			openLTR(ltr)
			prevLTR = ltr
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
	}
	if rtl {
		openLTR(false)
		text.WriteRune('\u202C')
	}
	// 字体基础名按字符数取占比最大者；旋转按字符事实过半计。
	// 标记内容直方图同场累计（仅 Tagged PDF 文档的字形带非负 SP/MCID）。
	fontCounts := map[string]int{}
	var marks map[int64]int
	rotated := 0
	for _, g := range cur {
		if g.FontName != "" {
			fontCounts[g.FontName] += len([]rune(g.Text))
		}
		if g.Rotated {
			rotated++
		}
		if g.SP >= 0 && g.MCID >= 0 {
			if marks == nil {
				marks = map[int64]int{}
			}
			marks[syntax.MarkKey(g.SP, g.MCID)] += len([]rune(g.Text))
		}
	}
	fontName := ""
	best := 0
	for name, n := range fontCounts {
		if n > best {
			fontName, best = name, n
		}
	}
	return Line{
		Text:       text.String(),
		X0:         x0,
		X1:         x1,
		Y:          cur[0].Y,
		Size:       size,
		Page:       pageNum,
		PageWidth:  pageWidth,
		PageHeight: pageHeight,
		FontName:   fontName,
		Rotated:    rotated*2 > len(cur),
		Marks:      marks,
	}
}

// glyphIsLTR 判定 glyph 的方向：Text 内首个强方向字符决定；全中性
// （标点/空格）随前一段方向。
func glyphIsLTR(g interpret.Glyph, prevLTR bool) bool {
	for _, r := range g.Text {
		if isLTRChar(r) {
			return true
		}
		if isRTLStrong(r) {
			return false
		}
	}
	return prevLTR
}

// lineIsRTL 判定 glyph 序列是否 RTL 主导：强方向字符过半。
func lineIsRTL(cur []interpret.Glyph) bool {
	total, rtl := 0, 0
	for _, g := range cur {
		for _, r := range g.Text {
			if isRTLStrong(r) {
				rtl++
				total++
			} else if isLTRChar(r) {
				total++
			}
		}
	}
	return total > 0 && rtl*2 > total
}

// isRTLStrong 判定强方向字符（希伯来/阿拉伯基本区与呈现形区）。
func isRTLStrong(r rune) bool {
	return (r >= 0x0590 && r <= 0x08FF) || (r >= 0xFB50 && r <= 0xFDFF) || (r >= 0xFE70 && r <= 0xFEFF)
}

// splitGlyphsByDir 把多字符 glyph 按字符方向预切成单方向子 glyph
// （整行单 TJ 串的情形：字符级 run 边界在 glyph 内部）；Logical 段
// （dst 逻辑序）整体保持不切。子段共享原 glyph 几何（段内无词界）。
func splitGlyphsByDir(cur []interpret.Glyph) []interpret.Glyph {
	out := make([]interpret.Glyph, 0, len(cur))
	for _, g := range cur {
		if g.Logical || len([]rune(g.Text)) <= 1 {
			out = append(out, g)
			continue
		}
		// 仅方向混合（LTR 与强 RTL 并存）才拆：纯 RTL+中性段（呈现
		// 形连写等）整段保持——Basmala 类样本整段反转才是正确行为，
		// 拆分会让元音符号脱离宿主字母。
		hasLTR, hasRTL := false, false
		for _, r := range g.Text {
			if isLTRChar(r) {
				hasLTR = true
			} else if isRTLStrong(r) {
				hasRTL = true
			}
		}
		if !hasLTR || !hasRTL {
			out = append(out, g)
			continue
		}
		type seg struct {
			ltr bool
			buf []rune
		}
		var segs []seg
		for _, r := range g.Text {
			ltr := isLTRChar(r)
			strongRTL := isRTLStrong(r)
			if len(segs) > 0 && (segs[len(segs)-1].ltr == ltr || (!ltr && !strongRTL)) {
				segs[len(segs)-1].buf = append(segs[len(segs)-1].buf, r)
				continue
			}
			segs = append(segs, seg{ltr: ltr, buf: []rune{r}})
		}
		for _, s := range segs {
			ng := g
			ng.Text = string(s.buf)
			ng.Logical = false
			out = append(out, ng)
		}
	}
	return out
}

// reverseRuns 把 X 升序 glyph 序列按方向切 run 后重构逻辑序：
// run 序列反转（RTL 主行从右往左读）；RTL run 内 glyph 顺序反转，
// 且非 Logical 的多字符 glyph 段内字符反转（解码直出的视觉序字节
// 串）；Logical（单码位 dst 逻辑序）与 LTR run 内文本保持。
// 中性 glyph 随前一个 run。
func reverseRuns(cur []interpret.Glyph) []interpret.Glyph {
	cur = splitGlyphsByDir(cur)
	type run struct {
		ltr   bool
		items []interpret.Glyph
	}
	var runs []run
	prevLTR := false
	for _, g := range cur {
		ltr := glyphIsLTR(g, prevLTR)
		if len(runs) > 0 && runs[len(runs)-1].ltr == ltr {
			runs[len(runs)-1].items = append(runs[len(runs)-1].items, g)
		} else {
			runs = append(runs, run{ltr: ltr, items: []interpret.Glyph{g}})
		}
		prevLTR = ltr
	}
	out := make([]interpret.Glyph, 0, len(cur))
	for i := len(runs) - 1; i >= 0; i-- {
		items := runs[i].items
		if !runs[i].ltr {
			for a, b := 0, len(items)-1; a < b; a, b = a+1, b-1 {
				items[a], items[b] = items[b], items[a]
			}
			for k := range items {
				if !items[k].Logical && len([]rune(items[k].Text)) > 1 {
					items[k].Text = reverseString(items[k].Text)
				}
			}
		}
		out = append(out, items...)
	}
	return out
}

// reverseString 按 rune 反转字符串。
func reverseString(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// isLTRChar 判定 LTR 子 run 的成员：数字与拉丁字母（弱/LTR 方向）。
func isLTRChar(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')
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

// cjkRune 判断文本段首字符是否 CJK/表意文种：CJK 部首/表意/假名
// 0x2E80 起、全宽形式 0xFF00 起、谚文 jamo 与兼容 jamo、CJK 符号在
// 0x2E80 以下需单列（issue8424 韩文 jamo 表）。
func cjkRune(text string) bool {
	for _, r := range text {
		return r >= 0x2E80 || (r >= 0x1100 && r <= 0x11FF) || (r >= 0x3000 && r <= 0x318F)
	}
	return false
}
