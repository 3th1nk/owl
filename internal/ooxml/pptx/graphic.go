package pptx

// Chart (DrawingML Chart, ECMA-376 §21.2) and SmartArt (DrawingML Diagram,
// ECMA-376 §21.4) parsing. Returns nil on corrupt parts or missing cached
// data without affecting other shapes on the same slide.

import (
	"sort"
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// chartSeries holds the name, categories, and values extracted for one chart series.
type chartSeries struct {
	name string
	cats []string
	vals []string
}

// readChart parses a chart part (e.g. ppt/charts/chart1.xml), extracting the
// title and each series' cached data table. Returns nil if both title and data
// are empty.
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

// chartTxText extracts chart title or series name text: supports c:rich
// (a:p/a:r/a:t), c:strRef/c:strCache, and direct c:v literals.
func chartTxText(tx *ooxml.TreeNode) string {
	if tx == nil {
		return ""
	}
	if rich := tx.Child("rich"); rich != nil {
		var lines []string
		for _, p := range readParagraphs(rich, ooxml.Rels{}, nil) {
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

// chartPoints parses point sequences under c:strCache / c:strLit / c:numCache /
// c:numLit / c:multiLvlStrCache, placed by pt@idx.
func chartPoints(el *ooxml.TreeNode) []string {
	if el == nil {
		return nil
	}
	// Multi-level categories (e.g. "2025 / Q1"): combine each lvl at the same idx.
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
					// In OOXML multiLvlStrCache, lvl is stored in reverse order (finest level first); iterate in reverse to build "major / minor".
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

	// Single-level string or numeric cache/literal sequence.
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

// buildChartTable assembles series data into a table with columns [category (optional), series1, series2, ...].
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

// readSmartArt parses a SmartArt data model (e.g. ppt/diagrams/data1.xml):
// skips pres presentation copies (to avoid duplicating text) and transition
// nodes; emits nested bullet paragraphs depth-first along cxnLst parOf
// hierarchy links first, then collects isolated data nodes.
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
		// pres is a presentation-layer copy (duplicates data nodes); sibTrans/parTrans are connector placeholders; skip all.
		if typ == "pres" || typ == "sibTrans" || typ == "parTrans" {
			continue
		}
		var texts []string
		if tEl := pt.Child("t"); tEl != nil {
			for _, para := range readParagraphs(tEl, ooxml.Rels{}, nil) {
				if s := strings.TrimSpace(para.Text); s != "" {
					texts = append(texts, s)
				}
			}
		}
		if id != "" {
			nodes[id] = &ptInfo{id: id, texts: texts}
			order = append(order, id)
		} else if len(texts) > 0 {
			// Collect degenerate nodes without modelId directly.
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
			// ECMA-376 §21.4.3.2: missing type means parOf (parent-child hierarchy).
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
	// Fallback: collect isolated data nodes not reachable from docID, preserving ptLst document order.
	for _, id := range order {
		if visited[id] {
			continue
		}
		visited[id] = true
		emit(id, 0)
	}
	return out
}
