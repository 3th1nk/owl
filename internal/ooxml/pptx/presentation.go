// Package pptx 提供 PPTX（PresentationML）的读取器：页序、幻灯片形状
// （占位符/文本/表格/图片/图表/SmartArt）与演讲者备注。移植语义参照
// craft-libs/craft-pptx（MIT OR Apache-2.0），见 NOTICE；不含
// layout/master 占位符兜底继承与动画（见仓库 AGENTS.md 欠账）。
package pptx

import (
	"fmt"

	"github.com/3th1nk/owl/internal/ooxml"
)

// Slide 为单页幻灯片的解析结果。
type Slide struct {
	Path   string // 部件路径
	Shapes []Shape
	Notes  string // 演讲者备注文本，空为无
}

// Shape 为页内形状：文本框（含 SmartArt）、图片、表格或图表。
type Shape struct {
	PhType string // 占位符类型（p:ph@type），无占位符为空串
	Idx    string // 占位符 idx
	Name   string
	Paras  []Para // 文本框或 SmartArt 段落
	Image  string // 图片的包内部件路径，非图片为空
	Table  *Table // 表格，非表格为 nil
	Chart  *Chart // 图表，非图表为 nil
}

// Chart 为内嵌图表（DrawingML Chart）的标题与数据表。
type Chart struct {
	Title string
	Table *Table
}

// IsTitle 判断形状是否为标题占位符（Title | CtrTitle，craft is_title 语义）。
func (s *Shape) IsTitle() bool {
	return s.PhType == "title" || s.PhType == "ctrTitle"
}

// Para 为文本框段落。
type Para struct {
	Text   string
	Bullet bool // a:buChar / a:buAutoNum 存在
	Level  int  // 缩进层级，0 起
}

// TCell 为表格单元格：gridSpan 与 hMerge/vMerge 合并标记。
type TCell struct {
	Text   string
	Span   int  // gridSpan，缺省 1
	HMerge bool // 被左侧格水平合并
	VMerge bool // 被上方格垂直合并
}

// TRow 为表格行。
type TRow struct {
	Cells []TCell
}

// Table 为表格。
type Table struct {
	Rows []TRow
}

// Read 解析 presentation.xml 得到页序（sldIdLst + 关系解析），
// 路径按归一化形式去重、保留首次出现顺序。
func Read(p *ooxml.Package) ([]string, error) {
	main := "ppt/presentation.xml"
	if target, ok := p.ByKind(p.RootRels(), "officeDocument"); ok {
		main = target
	}
	data, err := p.Part(main)
	if err != nil {
		return nil, fmt.Errorf("pptx: %w", err)
	}
	root, _ := ooxml.ParseTree(data)
	rels := p.RelsOf(main)

	var paths []string
	seen := map[string]bool{}
	for _, lst := range root.ChildrenOf("sldIdLst") {
		for _, id := range lst.ChildrenOf("sldId") {
			rid := id.Attr("id")
			rel, ok := rels.ByID(rid)
			if !ok || rel.External {
				continue
			}
			key := ooxml.NormalizeName(rel.Target)
			if seen[key] {
				continue
			}
			seen[key] = true
			paths = append(paths, rel.Target)
		}
	}
	return paths, nil
}
