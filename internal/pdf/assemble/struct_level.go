package assemble

// Tagged PDF 结构树的标题锚定（ISO 32000 14.7）。levels 为
// syntax.StructTree 的产出：(StructParents, MCID) → 标题层级(1..6)。
// 结构树负责检出（补启发式漏检）并给缺省层级；层级随后可被书签校正
// （ApplyOutlineLevels，调用方照常调用）——LibreOffice 类生成器的
// 标签层级按样式名数字而非 outline 层级映射（bug59058 实测：书签
// L2–L4、标签 H5×9/H6×8），书签树来自 outline 层级即作者意图结构，
// 竞品产物确定是 bug 的按对改写而非照抄（2026-12-13 所有者明确）。

import (
	"strings"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

var _ = syntax.MarkKey // 键编码由 syntax.MarkKey 定义，显式引用防两侧口径漂移

// ApplyStructLevels 按结构树标记改判行分类，返回是否有锚定生效。
// 行内字符按标记归账：命中标题层级的字符过半时该行判为标题、层级取
// 最高票（同票取更小层级）——长标题折行后各行独立判定，标题内逐
// run 多 MCID 自动聚合。页眉页脚不改判（家具由位置/重复性判定）；
// 列表行可被改判（Word 编号标题的样式标签常令启发式误判列表）。
// 有锚定生效时重算 DocTitle（文档序首个最小层级标题；此后书签校正
// 只改层级不改标志，与未 tagged 路径的 Classify→Outline 次序一致）。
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

// ApplyStructLists 结构树列表上下文（/L//LI//Lbl//LBody）改判正文行，
// 返回改判行数。列表标记字符过半的行按其主导 /LI 条目归类：条目
// 身份（Item）相同的相邻行合并为一条——折行列表项的续行并入首行
// （续行行身清空，body 投影跳过空文本）；层级取条目的 /LI 嵌套深度
// （0 起，对齐启发式缩进口径）；文本沿用启发式符号剥离
// （matchListItem，不匹配的 Lbl 形态保留全文）。只动 KindBody——
// 标题锚定先行，列表项内标题不受影响；标题/家具行与无列表标记行
// 打断合并链；线框表格消耗的行不在分类结果里。
func ApplyStructLists(classified [][]ClassifiedLine, lists map[int64]syntax.ListMark) int {
	if len(lists) == 0 {
		return 0
	}
	applied := 0
	prevItem := -1
	var prevLine *ClassifiedLine
	for _, lines := range classified {
		for li := range lines {
			cl := &lines[li]
			if cl.Kind != KindBody || len(cl.Marks) == 0 {
				prevItem, prevLine = -1, nil
				continue
			}
			itemChars := map[int]int{}
			total, listChars := 0, 0
			for key, n := range cl.Marks {
				total += n
				if lm, ok := lists[key]; ok {
					listChars += n
					itemChars[lm.Item] += n
				}
			}
			// 覆盖过半才归类：与正文拼行的少数列表标记不升级。
			if listChars == 0 || listChars*2 < total {
				prevItem, prevLine = -1, nil
				continue
			}
			bestItem, bestN := -1, 0
			for it, n := range itemChars {
				if n > bestN {
					bestItem, bestN = it, n
				}
			}
			if bestItem == prevItem && prevLine != nil {
				// 同一条目的折行续行：并入首行，行身清空。
				prevLine.ListText += " " + strings.TrimSpace(cl.Text)
				cl.List = false
				cl.ListText = ""
				applied++
				continue
			}
			levelChars := map[int]int{}
			for key, n := range cl.Marks {
				if lm, ok := lists[key]; ok && lm.Item == bestItem {
					levelChars[lm.Level] += n
				}
			}
			bestLevel, bestLN := 0, 0
			for lvl, n := range levelChars {
				if n > bestLN || (n == bestLN && lvl < bestLevel) {
					bestLevel, bestLN = lvl, n
				}
			}
			cl.List = true
			cl.ListLevel = bestLevel
			if item, ok := matchListItem(cl.Text); ok {
				cl.ListText = item
			} else {
				cl.ListText = cl.Text
			}
			prevItem, prevLine = bestItem, cl
			applied++
		}
	}
	return applied
}
