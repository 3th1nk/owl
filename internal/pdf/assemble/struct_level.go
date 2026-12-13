package assemble

// Tagged PDF 结构树的标题锚定（ISO 32000 14.7）。levels 为
// syntax.StructTree 的产出：(StructParents, MCID) → 标题层级(1..6)。
// 结构树是 Word/Acrobat 导出文档的规范层级答案（RAG 场景的对外定位，
// 仓库所有者 2026-12-13 确认）——锚定过的行以结构树为准，不再被书签
// 覆盖：生效时调用方跳过书签锚定，口径单一、量化数字可归因。

import "github.com/3th1nk/owl/internal/pdf/syntax"

var _ = syntax.MarkKey // 键编码由 syntax.MarkKey 定义，显式引用防两侧口径漂移

// ApplyStructLevels 按结构树标记改判行分类，返回是否有锚定生效。
// 行内字符按标记归账：命中标题层级的字符过半时该行判为标题、层级取
// 最高票（同票取更小层级）——长标题折行后各行独立判定，标题内逐
// run 多 MCID 自动聚合。页眉页脚不改判（家具由位置/重复性判定）；
// 列表行可被改判（Word 编号标题的样式标签常令启发式误判列表）。
// 有锚定生效时重算 DocTitle（文档序首个最小层级标题）。
func ApplyStructLevels(classified [][]ClassifiedLine, levels map[int64]int) bool {
	if len(levels) == 0 {
		return false
	}
	applied := 0
	for _, lines := range classified {
		for li := range lines {
			cl := &lines[li]
			if cl.Kind == KindHeader || cl.Kind == KindFooter || len(cl.Marks) == 0 {
				continue
			}
			counts := map[int]int{}
			total := 0
			for key, n := range cl.Marks {
				total += n
				if lvl := levels[key]; lvl > 0 {
					counts[lvl] += n
				}
			}
			best, bestN := 0, 0
			for lvl, n := range counts {
				if n > bestN || (n == bestN && lvl < best) {
					best, bestN = lvl, n
				}
			}
			// 覆盖过半才改判：与正文行拼行（同 y 聚类）的标题行不因
			// 少数标记字符误升级。
			if best == 0 || bestN*2 < total {
				continue
			}
			if cl.Kind != KindTitle || cl.Level != best {
				cl.Kind = KindTitle
				cl.Level = best
				applied++
			}
		}
	}
	if applied == 0 {
		return false
	}
	minLvl := 1 << 30
	for _, lines := range classified {
		for _, cl := range lines {
			if cl.Kind == KindTitle && cl.Level > 0 && cl.Level < minLvl {
				minLvl = cl.Level
			}
		}
	}
	assigned := false
	for _, lines := range classified {
		for li := range lines {
			cl := &lines[li]
			cl.DocTitle = false
			if !assigned && cl.Kind == KindTitle && cl.Level == minLvl {
				cl.DocTitle = true
				assigned = true
			}
		}
	}
	return true
}

// 编译期对齐：MarkKey 的编码键由 syntax 层定义，此处仅显式引用防
// 两侧口径漂移。
var _ = syntax.MarkKey
