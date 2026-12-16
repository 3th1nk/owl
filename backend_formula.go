package owl

// 行内公式（版面 inline_formula 区域）的投影与行文本改写。
//
// 契约：行内公式不单独成节点，而是把行文本中公式那一段的 OCR 字符替换为
// "$LaTeX$"——与 OmniDocBench 真值形态一致（真值 text_block 文本里内嵌
// "$...$"，md 口径下 "$...$" 被评测器解析为行内公式项），且不拆散段落
// 语义（行仍是普通正文节点）。

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/3th1nk/owl/internal/pdf/assemble"
)

// 行内公式的版面与尺寸门槛：行内公式可以很小（单个符号），但过小的框
// 多为版面误检；分数阈值沿用版面模型缺省。
const (
	inlineFormulaMinScore = 0.45
	inlineFormulaMinW     = 8.0
	inlineFormulaMinH     = 8.0
)

// formulaRefMinChars 为相容性守卫的参照可信门槛：区域 OCR 文本的字母数字
// 字符少于该数时，OCR 基本没认出内容，不得据此否决公式识别结果。
const formulaRefMinChars = 4

// inlineFormulaCtx 为一次行内公式处理所需的输入。
type inlineFormulaCtx struct {
	ols     []OCRLine // 原始 OCR 行（图像像素坐标）
	olsIdx  []int     // 每个装配行对应的 ols 下标
	lines   []assemble.Line
	regions []LayoutRegion
	w, h    int
	rgb     []uint8
	formula FormulaRecognizer
	text    TextRegionRecognizer
}

// ocrInlineFormula 把版面 inline_formula 区域识别为 LaTeX 并写回行文本。
// 返回改写过的行数。
func ocrInlineFormula(c inlineFormulaCtx) int {
	if c.formula == nil || c.text == nil || len(c.lines) == 0 {
		return 0
	}
	// 先按行归组：一行可能含多个行内公式，需按横向位置依次替换（后一个的
	// 字符定位不得落进前一个已写入的 LaTeX 里）。
	type hit struct {
		box   [4]float64
		latex string
		ftext string // 该区域的二次识别文本（字符定位与守卫共用）
	}
	perLine := map[int][]hit{}
	for _, r := range c.regions {
		if r.Class != "inline_formula" || r.Score < inlineFormulaMinScore {
			continue
		}
		fw, fh := r.Box[2]-r.Box[0], r.Box[3]-r.Box[1]
		if fw < inlineFormulaMinW || fh < inlineFormulaMinH {
			continue
		}
		latex, err := c.formula.RecognizeFormulaRegion(c.w, c.h, c.rgb, r.Box)
		if err != nil || latex == "" {
			continue // 识别失败：行文本保持原样
		}
		// 区域二次识别（每区域一次）：既作字符定位的参照，也作相容性守卫的
		// 依据——公式模型对过小/截断的裁剪图会幻觉出与画面无关的 LaTeX，
		// 此时保留原 OCR 文本更稳。
		ftext, err := c.text.RecognizeTextRegion(c.w, c.h, c.rgb, r.Box)
		if err != nil || ftext == "" {
			continue
		}
		if !formulaConsistent(ftext, latex) {
			if os.Getenv("OWL_LAYOUT_DEBUG") != "" {
				fmt.Println("[dbg] 行内公式否决 画面:", ftext, "| 识别:", latex)
			}
			continue
		}
		li, ok := c.lineOf(r.Box)
		if !ok {
			continue
		}
		perLine[li] = append(perLine[li], hit{box: r.Box, latex: latex, ftext: ftext})
	}
	changed := 0
	for li, hits := range perLine {
		sort.SliceStable(hits, func(a, b int) bool { return hits[a].box[0] < hits[b].box[0] })
		cursor := 0 // 下一个公式在行文本中的起始字节位置
		for _, h := range hits {
			if c.replaceWholeLine(li, h.box, h.latex) {
				changed++
				break // 整行即公式：同行不再有其它公式
			}
			next, ok := c.replaceInline(li, h.box, h.latex, h.ftext, cursor)
			if ok {
				changed++
				cursor = next // 后续公式只在此位置之后找
			}
		}
	}
	return changed
}

// lineOf 找出承载该公式框的 OCR 行：与公式框在 x、y 上均有重叠，取重叠
// 面积最大者。
func (c inlineFormulaCtx) lineOf(box [4]float64) (int, bool) {
	best, bestOv := -1, 0.0
	for li := range c.lines {
		if li >= len(c.olsIdx) {
			break
		}
		ol := c.ols[c.olsIdx[li]]
		x0, x1, y0, y1 := polyBBox(ol.Poly)
		ox := overlapLen(x0, x1, box[0], box[2])
		oy := overlapLen(y0, y1, box[1], box[3])
		if ox <= 0 || oy <= 0 {
			continue
		}
		if ov := ox * oy; ov > bestOv {
			best, bestOv = li, ov
		}
	}
	return best, best >= 0
}

// replaceWholeLine 整行即公式（检测器已把公式切成独立文本框）时，整行文本
// 替换为公式 LaTeX。
func (c inlineFormulaCtx) replaceWholeLine(li int, box [4]float64, latex string) bool {
	ol := c.ols[c.olsIdx[li]]
	x0, x1, _, _ := polyBBox(ol.Poly)
	// 行几乎完全落在公式框内（容差 2px）
	if x0 >= box[0]-2 && x1 <= box[2]+2 {
		c.lines[li].Text = "$" + latex + "$"
		return true
	}
	return false
}

// replaceInline 行内混排：把行文本中公式对应的那段字符替换为 "$LaTeX$"。
// ftext 为该区域的二次识别文本（字符定位的参照）；from 为允许的起始字节
// 位置（同行前一个公式之后的偏移），避免后一个公式的字符定位落进前一个已
// 写入的 LaTeX 里。返回替换后该公式的结束字节位置。
func (c inlineFormulaCtx) replaceInline(li int, box [4]float64, latex, ftext string, from int) (int, bool) {
	ol := c.ols[c.olsIdx[li]]
	lx0, lx1, _, _ := polyBBox(ol.Poly)
	text := c.lines[li].Text
	if text == "" {
		return from, false
	}
	if from > len(text) {
		from = len(text)
	}
	span, ok := findTextSpanFrom(text, ftext, from)
	if !ok {
		// 几何兜底：按公式框在行内的横向占比估算字符区间。仅在本行尚未做过
		// 替换时可用——几何映射针对的是原始行文本，已有插入后坐标系不再对
		// 应，宁可不替换也不改错行文。
		if from > 0 {
			return from, false
		}
		span, ok = estimateSpan(text, lx0, lx1, box[0], box[2], ftext)
		if !ok {
			return from, false
		}
	}
	ins := "$" + latex + "$"
	c.lines[li].Text = text[:span[0]] + ins + text[span[1]:]
	return span[0] + len(ins), true
}

// formulaConsistent 判断识别出的 LaTeX 与该区域 OCR 到的字符是否相容。
//
// 公式模型对过小/被截断的裁剪图会"幻觉"出与画面无关的 LaTeX（实测
// "∠MBN=∠a" → "= 1 1 \div \square"），此时替换掉本可用的 OCR 文本反而更差。
//
// 判据分两层：
//   - **参照可信度**：区域 OCR 文本的字母数字字符不足 4 个时，OCR 基本没认出
//     内容，参照不可靠——此时不得据此否决（实测真值含
//     "J_{k+1}-J_k=h(X_{k+1})-..." 与 "\dot{\widetilde{\mathcal{E}}}_z^{m,q}"
//     的两页，区域 OCR 只认出 "((Xx" 与 "εm,9"，模型识别是对的，按字符重合
//     度否决会误杀正确结果）。
//   - **相容性**：参照可信时，OCR 文本的字母数字字符与 LaTeX 内容字符（剔除
//     命令名）完全无交集 → 判定为幻觉，否决。
func formulaConsistent(ocrText, latex string) bool {
	want := map[rune]bool{}
	for _, r := range ocrText {
		if isAlnumRune(r) {
			want[r] = true
		}
	}
	if len(want) < formulaRefMinChars {
		return true // 参照不可靠：不做否决
	}
	have := map[rune]bool{}
	for _, r := range latexContentRunes(latex) {
		have[r] = true
	}
	for r := range want {
		if have[r] {
			return true
		}
	}
	return false // 与画面字符完全无交集：判为幻觉
}

// latexContentRunes 取 LaTeX 的内容字符：剔除命令名（反斜杠 + 字母），
// 保留其后的参数字符与数字/字母。
func latexContentRunes(latex string) []rune {
	out := make([]rune, 0, len(latex))
	rs := []rune(latex)
	for i := 0; i < len(rs); i++ {
		if rs[i] == '\\' {
			i++ // 跳过命令名的首字符
			for i < len(rs) && isAlnumRune(rs[i]) {
				i++
			}
			i-- // 循环自增会多跳一位
			continue
		}
		out = append(out, rs[i])
	}
	return out
}

// isAlnumRune 判断是否为字母或数字（ASCII）。
func isAlnumRune(r rune) bool {
	return (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// findTextSpan 在 text 中定位 ftext 的字符区间：先精确匹配，再按去空白、
// 全角转半角的归一化匹配。区间为字节下标（可直接用于字符串切片）。
func findTextSpan(text, ftext string) ([2]int, bool) {
	return findTextSpanFrom(text, ftext, 0)
}

// findTextSpanFrom 在 text 的 from 字节位置之后定位 ftext 的字符区间。
func findTextSpanFrom(text, ftext string, from int) ([2]int, bool) {
	if ftext == "" {
		return [2]int{}, false
	}
	if from < 0 {
		from = 0
	}
	if from > len(text) {
		return [2]int{}, false
	}
	if i := strings.Index(text[from:], ftext); i >= 0 {
		i += from
		return [2]int{i, i + len(ftext)}, true
	}
	norm, starts, ends := normalizeForMatch(text)
	target, _, _ := normalizeForMatch(ftext)
	if target == "" {
		return [2]int{}, false
	}
	search := 0
	for search < len(norm) {
		j := strings.Index(norm[search:], target)
		if j < 0 {
			return [2]int{}, false
		}
		j += search
		ja := utf8.RuneCountInString(norm[:j])
		jb := ja + utf8.RuneCountInString(target)
		if ja >= len(starts) || jb > len(starts) {
			return [2]int{}, false
		}
		// 起始位置须落在 from 之后（归一化后长度与原文不同，按字节比较）
		if starts[ja] >= from {
			return [2]int{starts[ja], ends[jb-1]}, true
		}
		search = j + 1
	}
	return [2]int{}, false
}

// normalizeForMatch 归一化文本用于匹配：去空白、全角 ASCII 转半角。返回
// 归一化串，以及每个归一化字符在原串中的字节区间（起止）。
func normalizeForMatch(s string) (string, []int, []int) {
	var b strings.Builder
	starts := make([]int, 0, len(s))
	ends := make([]int, 0, len(s))
	for i, r := range s {
		origLen := len(string(r))
		switch {
		case r == ' ' || r == '\t' || r == '　':
			continue
		case r >= '！' && r <= '～':
			r = r - '！' + '!'
		}
		b.WriteRune(r)
		starts = append(starts, i)
		ends = append(ends, i+origLen) // 原字符的字节长度（全角转半角后长度不同）
	}
	return b.String(), starts, ends
}

// estimateSpan 按公式框在行内的横向占比估算公式对应的字符区间；估算区间
// 的字符与公式的二次识别文本相似度不足时放弃（宁可不替换，也不改错行文）。
func estimateSpan(text string, lx0, lx1, fx0, fx1 float64, ftext string) ([2]int, bool) {
	if lx1 <= lx0 {
		return [2]int{}, false
	}
	runes := []rune(text)
	n := len(runes)
	if n == 0 {
		return [2]int{}, false
	}
	// 字符字节位置
	offsets := make([]int, n+1)
	for i, r := range runes {
		offsets[i+1] = offsets[i] + len(string(r))
	}
	start := int(float64(n) * (fx0 - lx0) / (lx1 - lx0))
	end := int(float64(n) * (fx1 - lx0) / (lx1 - lx0))
	if start < 0 {
		start = 0
	}
	if end > n {
		end = n
	}
	if end <= start {
		return [2]int{}, false
	}
	seg := string(runes[start:end])
	if !similarEnough(seg, ftext) {
		return [2]int{}, false
	}
	return [2]int{offsets[start], offsets[end]}, true
}

// similarEnough 比较两段文本的字符重合度（按去空白后的字符集合）。
func similarEnough(a, b string) bool {
	na, _, _ := normalizeForMatch(a)
	nb, _, _ := normalizeForMatch(b)
	if na == "" || nb == "" {
		return false
	}
	set := map[rune]bool{}
	for _, r := range nb {
		set[r] = true
	}
	hit := 0
	for _, r := range na {
		if set[r] {
			hit++
		}
	}
	return float64(hit)/float64(len([]rune(na))) >= 0.5
}

// polyBBox 取四点多边形的包围盒。
func polyBBox(p [4][2]float64) (x0, x1, y0, y1 float64) {
	x0, y0 = p[0][0], p[0][1]
	x1, y1 = x0, y0
	for _, pt := range p[1:] {
		if pt[0] < x0 {
			x0 = pt[0]
		}
		if pt[0] > x1 {
			x1 = pt[0]
		}
		if pt[1] < y0 {
			y0 = pt[1]
		}
		if pt[1] > y1 {
			y1 = pt[1]
		}
	}
	return x0, x1, y0, y1
}

// overlapLen 求两区间重叠长度。
func overlapLen(a0, a1, b0, b1 float64) float64 {
	lo, hi := a0, b0
	if b0 > a0 {
		lo = b0
	}
	if a1 > lo {
		hi = a1
	} else {
		hi = lo
	}
	if b1 < hi {
		hi = b1
	}
	if hi <= lo {
		return 0
	}
	return hi - lo
}
