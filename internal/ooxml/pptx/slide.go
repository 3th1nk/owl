package pptx

import (
	"strings"

	"github.com/3th1nk/owl/internal/ooxml"
)

// ReadSlide 解析单页：spTree 的文本框、图片、表格与演讲者备注。
// 部件损坏返回部分结果（调用方容忍跳过）。
func ReadSlide(p *ooxml.Package, path string) *Slide {
	s := &Slide{Path: path}
	data, err := p.Part(path)
	if err != nil {
		return s
	}
	root, _ := ooxml.ParseTree(data)

	// 顶层 spTree 的直接形状；分组（grpSp）递归拍平为顺序形状。
	rels := p.RelsOf(path)
	for _, spTree := range root.Descendants("spTree") {
		var walk func(el *ooxml.TreeNode)
		walk = func(el *ooxml.TreeNode) {
			switch el.Name {
			case "sp":
				s.Shapes = append(s.Shapes, readShape(el, rels))
			case "pic":
				if sh := readPic(el, rels); sh != nil {
					s.Shapes = append(s.Shapes, *sh)
				}
			case "graphicFrame":
				if sh := readFrame(p, el, rels); sh != nil {
					s.Shapes = append(s.Shapes, *sh)
				}
			case "grpSp":
				// 分组递归：组内形状按文档序拍平（嵌套分组同样处理）。
				for _, c := range el.Children {
					walk(c)
				}
			}
		}
		for _, el := range spTree.Children {
			walk(el)
		}
		break // 只取第一个 spTree（cSld 下）
	}

	s.Notes = readNotes(p, path)
	return s
}

// readShape 解析文本框：占位符与段落。
func readShape(sp *ooxml.TreeNode, rels ooxml.Rels) Shape {
	sh := Shape{Paras: nil}
	if nv := sp.Child("nvSpPr"); nv != nil {
		if cNvPr := nv.Child("cNvPr"); cNvPr != nil {
			sh.Name = cNvPr.Attr("name")
		}
		if nvPr := nv.Child("nvPr"); nvPr != nil {
			if ph := nvPr.Child("ph"); ph != nil {
				sh.PhType = ph.Attr("type")
				sh.Idx = ph.Attr("idx")
			}
		}
	}
	if txBody := sp.Child("txBody"); txBody != nil {
		sh.Paras = readParagraphs(txBody)
	}
	return sh
}

// readPic 解析图片：blipFill 的 r:embed 经关系解析为包内路径。
func readPic(pic *ooxml.TreeNode, rels ooxml.Rels) *Shape {
	var target string
	for _, blip := range pic.Descendants("blip") {
		if id := blip.Attr("embed"); id != "" {
			if rel, ok := rels.ByID(id); ok && !rel.External {
				target = rel.Target
			}
		}
	}
	if target == "" {
		return nil
	}
	sh := &Shape{Image: target}
	if nv := pic.Child("nvPicPr"); nv != nil {
		if cNvPr := nv.Child("cNvPr"); cNvPr != nil {
			sh.Name = cNvPr.Attr("name")
		}
	}
	return sh
}

// readFrame 解析图形框架（p:graphicFrame）：表格（a:tbl）、图表（c:chart）
// 与 SmartArt（dgm:relIds）。
func readFrame(p *ooxml.Package, frame *ooxml.TreeNode, rels ooxml.Rels) *Shape {
	graphic := frame.Child("graphic")
	if graphic == nil {
		return nil
	}
	data := graphic.Child("graphicData")
	if data == nil {
		return nil
	}
	if tbl := data.Child("tbl"); tbl != nil {
		return readTableFrame(tbl)
	}
	if chartRef := data.Child("chart"); chartRef != nil {
		if id := chartRef.Attr("id"); id != "" {
			if rel, ok := rels.ByID(id); ok && !rel.External {
				if ch := readChart(p, rel.Target); ch != nil {
					return &Shape{Chart: ch}
				}
			}
		}
		return nil
	}
	if relIds := data.Child("relIds"); relIds != nil {
		if id := relIds.Attr("dm"); id != "" {
			if rel, ok := rels.ByID(id); ok && !rel.External {
				if paras := readSmartArt(p, rel.Target); len(paras) > 0 {
					return &Shape{Paras: paras}
				}
			}
		}
		return nil
	}
	return nil
}

// readTableFrame 解析 a:tbl 元素为 Shape.Table。
func readTableFrame(tbl *ooxml.TreeNode) *Shape {
	sh := &Shape{Table: &Table{}}
	for _, tr := range tbl.ChildrenOf("tr") {
		row := TRow{}
		for _, tc := range tr.ChildrenOf("tc") {
			cell := TCell{Span: 1}
			if v := tc.Attr("gridSpan"); v != "" && v != "1" {
				if n := parseIntSafe(v); n > 1 {
					cell.Span = n
				}
			}
			cell.HMerge = tc.Attr("hMerge") == "1"
			cell.VMerge = tc.Attr("vMerge") == "1"
			if txBody := tc.Child("txBody"); txBody != nil {
				var lines []string
				for _, para := range readParagraphs(txBody) {
					lines = append(lines, para.Text)
				}
				cell.Text = strings.Join(lines, "\n")
			}
			row.Cells = append(row.Cells, cell)
		}
		sh.Table.Rows = append(sh.Table.Rows, row)
	}
	return sh
}

// readParagraphs 解析 txBody 的段落：文本、项目符号与缩进层级。
// 列表项判定即 bullet 非空（a:buChar / a:buAutoNum）；
// a:buNone 为显式关闭。
func readParagraphs(txBody *ooxml.TreeNode) []Para {
	var out []Para
	for _, ap := range txBody.ChildrenOf("p") {
		para := Para{}
		var text strings.Builder
		var bulletSeen, none bool

		var walk func(*ooxml.TreeNode)
		walk = func(el *ooxml.TreeNode) {
			switch el.Name {
			case "pPr":
				if lvl := el.Attr("lvl"); lvl != "" {
					para.Level = parseIntSafe(lvl)
					if para.Level < 0 || para.Level > 8 {
						para.Level = 0
					}
				}
				for _, c := range el.Children {
					switch c.Name {
					case "buChar", "buAutoNum":
						bulletSeen = true
					case "buNone":
						none = true
					}
				}
				return
			case "t":
				text.WriteString(el.Text.String())
				return
			case "br":
				text.WriteString("\n")
				return
			}
			for _, c := range el.Children {
				walk(c)
			}
		}
		walk(ap)

		para.Text = text.String()
		para.Bullet = bulletSeen && !none
		out = append(out, para)
	}
	return out
}

// readNotes 读取演讲者备注：slide 关系中第一个 notesSlide 部件，
// 取 type 为 body 或无 type 的形状文本（排除 sldImg，craft 语义）。
// 同一 notesSlide 被多页引用时由调用方按首见去重。
func readNotes(p *ooxml.Package, slidePath string) string {
	rels := p.RelsOf(slidePath)
	rel, ok := rels.First("notesSlide")
	if !ok || rel.External {
		return ""
	}
	data, err := p.Part(rel.Target)
	if err != nil {
		return ""
	}
	root, _ := ooxml.ParseTree(data)

	var lines []string
	for _, sp := range root.Descendants("sp") {
		var phType string
		if nv := sp.Child("nvSpPr"); nv != nil {
			if nvPr := nv.Child("nvPr"); nvPr != nil {
				if ph := nvPr.Child("ph"); ph != nil {
					phType = ph.Attr("type")
				}
			}
		}
		// 缩略图占位符排除；body 与无占位符的形状计入。
		if phType == "sldImg" {
			continue
		}
		if phType != "" && phType != "body" {
			continue
		}
		if txBody := sp.Child("txBody"); txBody != nil {
			for _, para := range readParagraphs(txBody) {
				if strings.TrimSpace(para.Text) != "" {
					lines = append(lines, para.Text)
				}
			}
		}
	}
	return strings.Join(lines, "\n")
}

// parseIntSafe 宽容解析整型，失败返回 0。
func parseIntSafe(s string) int {
	if s == "" {
		return 0
	}
	v := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		v = v*10 + int(c-'0')
		if v > 1<<20 {
			return v
		}
	}
	return v
}
