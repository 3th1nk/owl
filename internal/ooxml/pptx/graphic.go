package pptx

// 图表（DrawingML Chart，ECMA-376 §21.2）与 SmartArt（DrawingML Diagram，
// ECMA-376 §21.4）解析。部件损坏或缺少缓存数据时返回 nil，不影响同页其它形状。

import (
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// chartSeries 为单个图表系列提取出的名称、分类与数值。
type chartSeries struct {
	name string
	cats []string
	vals []string
}

// readChart 解析图表部件（如 ppt/charts/chart1.xml），提取标题与各系列
// 缓存数据表。若标题与数据均为空返回 nil。
func readChart(p *ooxml.Package, target string) *Chart {
	data, err := p.Part(target)
	if err != nil {
		return nil
	}
	root, _ := ooxml.ParseTree(data)
	chartEl := root.Child("chart")
	if chartEl == nil {
		if root.Name == "chart" {
			chartEl = root
		} else {
			return nil
		}
	}

	ch := &Chart{}
	if titleEl := chartEl.Child("title"); titleEl != nil {
		ch.Title = chartTxText(titleEl.Child("tx"))
	}

	var series []chartSeries
	if plotArea := chartEl.Child("plotArea"); plotArea != nil {
		for _, ser := range plotArea.Descendants("ser") {
			s := chartSeries{
				name: chartTxText(ser.Child("tx")),
			}
			if cat := ser.Child("cat"); cat != nil {
				s.cats = chartPoints(cat)
			} else if xVal := ser.Child("xVal"); xVal != nil {
				s.cats = chartPoints(xVal)
			}
			if val := ser.Child("val"); val != nil {
				s.vals = chartPoints(val)
			} else if yVal := ser.Child("yVal"); yVal != nil {
				s.vals = chartPoints(yVal)
			}
			if len(s.cats) > 0 || len(s.vals) > 0 || s.name != "" {
				series = append(series, s)
			}
		}
	}

	if len(series) > 0 {
		ch.Table = buildChartTable(series)
	}
	if ch.Title == "" && ch.Table == nil {
		return nil
	}
	return ch
}

// chartTxText 提取图表标题或系列名的文本：支持 c:rich（a:p/a:r/a:t）、
// c:strRef/c:strCache 与直接 c:v 字面值。
func chartTxText(tx *ooxml.TreeNode) string {
	if tx == nil {
		return ""
	}
	if rich := tx.Child("rich"); rich != nil {
		var lines []string
		for _, p := range readParagraphs(rich) {
			if t := strings.TrimSpace(p.Text); t != "" {
				lines = append(lines, t)
			}
		}
		if len(lines) > 0 {
			return strings.Join(lines, "\n")
		}
	}
	if pts := chartPoints(tx); len(pts) > 0 {
		return strings.Join(pts, " ")
	}
	if v := tx.Child("v"); v != nil {
		return strings.TrimSpace(v.Text.String())
	}
	return ""
}

// chartPoints 解析 c:strCache / c:strLit / c:numCache / c:numLit /
// c:multiLvlStrCache 下的点序列，按 pt@idx 归位。
func chartPoints(el *ooxml.TreeNode) []string {
	if el == nil {
		return nil
	}
	// 多层分类（如 "2025 / Q1"）：各 lvl 同 idx 拼合。
	if multi := el.Descendants("multiLvlStrCache"); len(multi) > 0 {
		lvls := multi[0].ChildrenOf("lvl")
		if len(lvls) > 0 {
			maxIdx := -1
			perLvl := make([]map[int]string, len(lvls))
			for i, lvl := range lvls {
				m := map[int]string{}
				for _, pt := range lvl.ChildrenOf("pt") {
					idx := parseIntSafe(pt.Attr("idx"))
					if v := pt.Child("v"); v != nil {
						m[idx] = strings.TrimSpace(v.Text.String())
						if idx > maxIdx {
							maxIdx = idx
						}
					}
				}
				perLvl[i] = m
			}
			if maxIdx >= 0 && maxIdx < 10000 {
				out := make([]string, maxIdx+1)
				for idx := 0; idx <= maxIdx; idx++ {
					var parts []string
					// OOXML multiLvlStrCache 中 lvl 逆序存放（最细层在前），反序拼出 "大类 / 小类"。
					for i := len(perLvl) - 1; i >= 0; i-- {
						if v := perLvl[i][idx]; v != "" {
							parts = append(parts, v)
						}
					}
					out[idx] = strings.Join(parts, " / ")
				}
				return out
			}
		}
	}

	// 单层字符串或数值缓存/字面序列。
	var container *ooxml.TreeNode
	for _, name := range []string{"strCache", "strLit", "numCache", "numLit"} {
		if found := el.Descendants(name); len(found) > 0 {
			container = found[0]
			break
		}
	}
	if container == nil {
		return nil
	}
	pts := container.ChildrenOf("pt")
	if len(pts) == 0 {
		return nil
	}
	byIdx := make(map[int]string, len(pts))
	maxIdx := -1
	for i, pt := range pts {
		idx := i
		if raw := pt.Attr("idx"); raw != "" {
			idx = parseIntSafe(raw)
		}
		if idx > 10000 {
			continue
		}
		if v := pt.Child("v"); v != nil {
			byIdx[idx] = strings.TrimSpace(v.Text.String())
			if idx > maxIdx {
				maxIdx = idx
			}
		}
	}
	if maxIdx < 0 {
		return nil
	}
	out := make([]string, maxIdx+1)
	for i := 0; i <= maxIdx; i++ {
		out[i] = byIdx[i]
	}
	return out
}

// buildChartTable 把系列数据组装为表格：列为 [类别(可选), 系列1, 系列2, ...]。
func buildChartTable(series []chartSeries) *Table {
	var cats []string
	maxRows := 0
	hasName := false
	for _, s := range series {
		if len(cats) == 0 && len(s.cats) > 0 {
			cats = s.cats
		}
		if len(s.vals) > maxRows {
			maxRows = len(s.vals)
		}
		if len(s.cats) > maxRows {
			maxRows = len(s.cats)
		}
		if s.name != "" {
			hasName = true
		}
	}
	if maxRows == 0 && !hasName {
		return nil
	}

	hasCats := len(cats) > 0
	t := &Table{}
	if hasCats || hasName {
		header := TRow{}
		if hasCats {
			header.Cells = append(header.Cells, TCell{Span: 1})
		}
		for _, s := range series {
			header.Cells = append(header.Cells, TCell{Text: s.name, Span: 1})
		}
		t.Rows = append(t.Rows, header)
	}
	for r := 0; r < maxRows; r++ {
		row := TRow{}
		if hasCats {
			cat := ""
			if r < len(cats) {
				cat = cats[r]
			}
			row.Cells = append(row.Cells, TCell{Text: cat, Span: 1})
		}
		for _, s := range series {
			val := ""
			if r < len(s.vals) {
				val = s.vals[r]
			}
			row.Cells = append(row.Cells, TCell{Text: val, Span: 1})
		}
		t.Rows = append(t.Rows, row)
	}
	if len(t.Rows) == 0 {
		return nil
	}
	return t
}

// readSmartArt 解析 SmartArt 数据模型（如 ppt/diagrams/data1.xml）：
// 跳过 pres 展示副本（防文本双份重复）与过渡节点，优先沿 cxnLst 的
// parOf 层次关系深度优先输出带层级的列表段落，再补收孤立数据节点。
func readSmartArt(p *ooxml.Package, target string) []Para {
	data, err := p.Part(target)
	if err != nil {
		return nil
	}
	root, _ := ooxml.ParseTree(data)
	ptLst := root.Child("ptLst")
	if ptLst == nil {
		if found := root.Descendants("ptLst"); len(found) > 0 {
			ptLst = found[0]
		} else {
			return nil
		}
	}

	type ptInfo struct {
		id    string
		texts []string
	}
	var order []string
	nodes := map[string]*ptInfo{}
	docID := ""

	for _, pt := range ptLst.ChildrenOf("pt") {
		typ := pt.Attr("type")
		id := pt.Attr("modelId")
		if typ == "doc" {
			docID = id
		}
		// pres 为展示层副本（与数据节点重复），sibTrans/parTrans 为连接器占位，均跳过。
		if typ == "pres" || typ == "sibTrans" || typ == "parTrans" {
			continue
		}
		var texts []string
		if tEl := pt.Child("t"); tEl != nil {
			for _, para := range readParagraphs(tEl) {
				if s := strings.TrimSpace(para.Text); s != "" {
					texts = append(texts, s)
				}
			}
		}
		if id != "" {
			nodes[id] = &ptInfo{id: id, texts: texts}
			order = append(order, id)
		} else if len(texts) > 0 {
			// 无 modelId 的退化节点直接收集。
			key := "__anon_" + strings.Join(texts, "\n")
			nodes[key] = &ptInfo{id: key, texts: texts}
			order = append(order, key)
		}
	}

	type edge struct {
		dst string
		ord int
		seq int
	}
	children := map[string][]edge{}
	if cxnLst := root.Child("cxnLst"); cxnLst != nil {
		for seq, cxn := range cxnLst.ChildrenOf("cxn") {
			typ := cxn.Attr("type")
			// ECMA-376 §21.4.3.2：缺省 type 即 parOf（父子层次关系）。
			if typ != "" && typ != "parOf" {
				continue
			}
			src := cxn.Attr("srcId")
			dst := cxn.Attr("destId")
			if src == "" || dst == "" {
				continue
			}
			children[src] = append(children[src], edge{
				dst: dst,
				ord: parseIntSafe(cxn.Attr("srcOrd")),
				seq: seq,
			})
		}
		for src := range children {
			sort.Slice(children[src], func(i, j int) bool {
				if children[src][i].ord != children[src][j].ord {
					return children[src][i].ord < children[src][j].ord
				}
				return children[src][i].seq < children[src][j].seq
			})
		}
	}

	var out []Para
	visited := map[string]bool{}
	emit := func(id string, level int) {
		info, ok := nodes[id]
		if !ok || len(info.texts) == 0 {
			return
		}
		if level < 0 {
			level = 0
		}
		if level > 8 {
			level = 8
		}
		for _, txt := range info.texts {
			out = append(out, Para{Text: txt, Bullet: true, Level: level})
		}
	}

	var dfs func(id string, depth int)
	dfs = func(id string, depth int) {
		if visited[id] || depth > 16 {
			return
		}
		visited[id] = true
		if id != docID {
			emit(id, depth-1)
		}
		for _, e := range children[id] {
			dfs(e.dst, depth+1)
		}
	}
	if docID != "" && len(children[docID]) > 0 {
		dfs(docID, 0)
	}
	// 兜底：补收未通过 docID 可达的孤立数据节点，保持 ptLst 文档顺序。
	for _, id := range order {
		if visited[id] {
			continue
		}
		visited[id] = true
		emit(id, 0)
	}
	return out
}
