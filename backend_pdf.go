package owl

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/pdf/font"
	"github.com/3th1nk/owl/internal/pdf/interpret"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// parsePDF 把 PDF 的文本层投影为 IR：页树展开为页面事实，内容流
// 解释为字符事实并聚合成行。扫描件 OCR 与标题/表格规则装配属 P2
// 后续批次。
func parsePDF(doc *Document, data []byte) error {
	pdf, err := syntax.Open(data, syntax.DefaultLimits())
	if err != nil {
		return err
	}
	root := pdf.Root()
	if root == nil {
		return fmt.Errorf("pdf: 缺少文档目录")
	}
	pagesDict, ok := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
	if !ok {
		return fmt.Errorf("pdf: 缺少页树")
	}

	pages := collectPages(pdf, pagesDict, 0)
	if len(pages) == 0 {
		return fmt.Errorf("pdf: 无页面")
	}

	for pi, pageDict := range pages {
		width, height := pageBox(pdf, pageDict)
		doc.Pages = append(doc.Pages, Page{Width: width, Height: height})

		fonts := pageFonts(pdf, pageDict)
		glyphs := pageGlyphs(pdf, pageDict, fonts, width, height)
		lines := groupLines(glyphs)

		for li, line := range lines {
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer = LayerBody
			n.Type = LabelText
			n.Text = line.text
			n.Prov = []Provenance{{
				Page: pi + 1,
				BBox: &Rect{
					X0: line.minX,
					Y0: height - line.maxY, // 坐标原点翻转为左上
					X1: line.maxX,
					Y1: height - line.minY,
				},
				Locators: []Locator{{Kind: LocatorLine, Value: strconv.Itoa(li + 1)}},
			}}
			doc.AddChild(doc.Root, id)
		}
	}
	return nil
}

// nameOf 取语法层对象的 Name 值。
func nameOf(v syntax.Object) string {
	if n, ok := v.(syntax.Name); ok {
		return string(n)
	}
	return ""
}

// collectPages 深度优先收集页树全部 /Page 字典（继承属性由调用方
// 逐级回填），depth 防页树环。
func collectPages(pdf *syntax.Document, node *syntax.Dict, depth int) []*syntax.Dict {
	if depth > 32 || node == nil {
		return nil
	}
	if nameOf(node.Get("Type")) == "Page" {
		return []*syntax.Dict{node}
	}
	var out []*syntax.Dict
	kids, ok := pdf.Resolve(node.Get("Kids")).(syntax.Array)
	if !ok {
		return nil
	}
	for _, k := range kids {
		if kid, ok := pdf.Resolve(k).(*syntax.Dict); ok {
			inheritEntry(kid, node, "MediaBox")
			inheritEntry(kid, node, "Resources")
			out = append(out, collectPages(pdf, kid, depth+1)...)
		}
	}
	return out
}

// inheritEntry 把父节点属性回填到子节点缺失处（页树继承语义）。
func inheritEntry(child, parent *syntax.Dict, name string) {
	if !child.Has(name) {
		child.Set(name, parent.Get(name))
	}
}

// pageBox 取 MediaBox 的宽高（缺省 A4）。
func pageBox(pdf *syntax.Document, pageDict *syntax.Dict) (w, h float64) {
	w, h = 595.28, 841.89
	if box, ok := pdf.Resolve(pageDict.Get("MediaBox")).(syntax.Array); ok && len(box) == 4 {
		x0, y0 := toFloat(box[0]), toFloat(box[1])
		x1, y1 := toFloat(box[2]), toFloat(box[3])
		w, h = x1-x0, y1-y0
		if w < 0 {
			w = -w
		}
		if h < 0 {
			h = -h
		}
	}
	return w, h
}

// pageFonts 构造页资源字体表（资源名 → 字体）。
func pageFonts(pdf *syntax.Document, pageDict *syntax.Dict) interpret.FontResolver {
	res, ok := pdf.Resolve(pageDict.Get("Resources")).(*syntax.Dict)
	if !ok {
		return nil
	}
	fontDicts, ok := pdf.Resolve(res.Get("Font")).(*syntax.Dict)
	if !ok {
		return nil
	}
	table := map[string]*font.Font{}
	for _, key := range fontDictNames(fontDicts) {
		fd, ok := pdf.Resolve(fontDicts.Get(key)).(*syntax.Dict)
		if !ok {
			continue
		}
		subtype := nameOf(fd.Get("Subtype"))
		encoding := nameOf(fd.Get("Encoding"))
		var cmapData []byte
		if tu, ok := pdf.Resolve(fd.Get("ToUnicode")).(*syntax.Stream); ok {
			cmapData = pdf.ReadStreamData(tu)
		}
		table[key] = font.FromDict(subtype, encoding, cmapData)
	}
	return func(name string) *font.Font { return table[name] }
}

// fontDictNames 返回字体资源字典的键名（语法层不暴露键遍历，这里
// 通过 Resolve 的有序副本实现最小遍历）。
func fontDictNames(d *syntax.Dict) []string { return d.Keys() }

// pageGlyphs 解释页内容流（/Contents 为流或流数组）。
func pageGlyphs(pdf *syntax.Document, pageDict *syntax.Dict, fonts interpret.FontResolver, width, height float64) []interpret.Glyph {
	var content []byte
	switch c := pdf.Resolve(pageDict.Get("Contents")).(type) {
	case *syntax.Stream:
		content = pdf.ReadStreamData(c)
	case syntax.Array:
		for _, item := range c {
			if stm, ok := pdf.Resolve(item).(*syntax.Stream); ok {
				content = append(content, pdf.ReadStreamData(stm)...)
			}
		}
	}
	if len(content) == 0 {
		return nil
	}
	in := interpret.New([6]float64{1, 0, 0, 1, 0, 0}, fonts, 200_000)
	in.Run(content, pdf.Resolve)
	return in.Glyphs()
}

// textLine 为聚合后的一行文本。
type textLine struct {
	text       string
	minX, maxX float64
	minY, maxY float64
}

// groupLines 按 y 中心聚类字符事实为行：容差取全部字号的中位数一半，
// 行内按 x 排序，间距超过 0.5 倍字号补空格。
func groupLines(glyphs []interpret.Glyph) []textLine {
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

	// 按 y 排序后聚类（PDF 坐标 y 向上，行自上而下 = y 递减）。
	sorted := make([]interpret.Glyph, len(glyphs))
	copy(sorted, glyphs)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Y != sorted[j].Y {
			return sorted[i].Y > sorted[j].Y
		}
		return sorted[i].X < sorted[j].X
	})

	var lines []textLine
	var cur []interpret.Glyph
	flush := func() {
		if len(cur) == 0 {
			return
		}
		sort.SliceStable(cur, func(i, j int) bool { return cur[i].X < cur[j].X })
		var text strings.Builder
		minX, maxX := math.MaxFloat64, -math.MaxFloat64
		minY, maxY := math.MaxFloat64, -math.MaxFloat64
		prev := cur[0]
		for i, g := range cur {
			if i > 0 && g.X-prev.X > prev.Size*0.5 {
				text.WriteString(" ")
			}
			text.WriteString(g.Text)
			minX = math.Min(minX, g.X)
			maxX = math.Max(maxX, g.X+float64(len(g.Text))*g.Size*0.5)
			minY = math.Min(minY, g.Y-g.Size*0.3)
			maxY = math.Max(maxY, g.Y+g.Size*0.8)
			prev = g
		}
		lines = append(lines, textLine{
			text: text.String(), minX: minX, maxX: maxX, minY: minY, maxY: maxY,
		})
		cur = cur[:0]
	}

	curY := math.NaN()
	for _, g := range sorted {
		if !math.IsNaN(curY) && math.Abs(g.Y-curY) > tolerance {
			flush()
			curY = math.NaN()
		}
		if math.IsNaN(curY) {
			curY = g.Y
		}
		cur = append(cur, g)
	}
	flush()
	return lines
}

// toFloat 宽容取数值。
func toFloat(v syntax.Object) float64 {
	switch t := v.(type) {
	case syntax.Int:
		return float64(t)
	case syntax.Real:
		return float64(t)
	}
	return 0
}
