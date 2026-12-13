package syntax

import "strings"

// OutlineItem 为解析后的书签条目。
type OutlineItem struct {
	Title string
	Level int // 1 基深度（/First 子链嵌套层级）
	Page  int // 1 基目标页码；目标不可解析为 0
}

// Outline 解析目录的 /Outlines 书签树（ISO 32000 12.3.3）：/First
// 进入子链、/Next 平移；/Count 只表折叠状态不影响遍历。名字目标
// （hyperref 的 "section.1" 形态）经 /Names/Dests 名字树或旧式
// /Dests 字典解析。pageIdx 为页字典指针 → 1 基页码（文档序，对象
// 缓存保证同物同指针）；目标页不在其中时记 0。环剪枝按字典指针。
func (d *Document) Outline(pageIdx map[*Dict]int) []OutlineItem {
	root := d.Root()
	if root == nil {
		return nil
	}
	outlines, ok := d.Resolve(root.Get("Outlines")).(*Dict)
	if !ok {
		return nil
	}
	var out []OutlineItem
	seen := map[*Dict]bool{}
	var walk func(item *Dict, level int)
	walk = func(item *Dict, level int) {
		for it := item; it != nil && !seen[it] && len(out) < 100_000; {
			seen[it] = true
			title := ""
			// /Title 可为间接引用（arXiv hyperref 语料实测），须先解引用。
			if s, ok := d.Resolve(it.Get("Title")).(String); ok {
				title = strings.TrimSpace(TextString(s))
			}
			if title != "" {
				out = append(out, OutlineItem{
					Title: title,
					Level: level,
					Page:  destPage(d, it, pageIdx),
				})
			}
			if first, ok := d.Resolve(it.Get("First")).(*Dict); ok {
				walk(first, level+1)
			}
			next, _ := d.Resolve(it.Get("Next")).(*Dict)
			it = next
		}
	}
	if first, ok := d.Resolve(outlines.Get("First")).(*Dict); ok {
		walk(first, 1)
	}
	return out
}

// destPage 取书签条目的目标页：/Dest 优先，/A /GoTo 兜底。
func destPage(d *Document, item *Dict, pageIdx map[*Dict]int) int {
	if p := destTargetPage(d, d.Resolve(item.Get("Dest")), pageIdx); p > 0 {
		return p
	}
	if a, ok := d.Resolve(item.Get("A")).(*Dict); ok && nameOf(a.Get("S")) == "GoTo" {
		return destTargetPage(d, d.Resolve(a.Get("D")), pageIdx)
	}
	return 0
}

// destTargetPage 解析目标形态：目标数组 [page /Fit …]、或名字
// （Name/String，经名字树与旧式 /Dests 解析；值可为数组或含 /D 字典）。
func destTargetPage(d *Document, v Object, pageIdx map[*Dict]int) int {
	switch t := v.(type) {
	case Array:
		return destArrayPage(d, t, pageIdx)
	case Name:
		return namedDestPage(d, string(t), pageIdx)
	case String:
		return namedDestPage(d, string(t), pageIdx)
	}
	return 0
}

// destArrayPage 取目标数组首元素（页引用）的页码。
func destArrayPage(d *Document, arr Array, pageIdx map[*Dict]int) int {
	if len(arr) == 0 {
		return 0
	}
	if pg, ok := d.Resolve(arr[0]).(*Dict); ok {
		return pageIdx[pg]
	}
	return 0
}

// namedDestPage 解析名字目标并取页码。
func namedDestPage(d *Document, name string, pageIdx map[*Dict]int) int {
	v := d.Resolve(lookupNamedDest(d, name))
	if dd, ok := v.(*Dict); ok {
		v = d.Resolve(dd.Get("D"))
	}
	if arr, ok := v.(Array); ok {
		return destArrayPage(d, arr, pageIdx)
	}
	return 0
}

// lookupNamedDest 查名字目标：/Names/Dests 名字树（现行）优先，
// 旧式 /Dests 字典兜底；未命中返回 nil。
func lookupNamedDest(d *Document, name string) Object {
	if names, ok := d.Resolve(d.Root().Get("Names")).(*Dict); ok {
		if tree, ok := d.Resolve(names.Get("Dests")).(*Dict); ok {
			if v := nameTreeLookup(d, tree, name, 0); v != nil {
				return v
			}
		}
	}
	if dests, ok := d.Resolve(d.Root().Get("Dests")).(*Dict); ok {
		return dests.Get(name)
	}
	return nil
}

// nameTreeLookup 名字树查找：/Kids 分枝按 /Limits 区间下钻，
// /Names 平铺数组 [key, value, …] 线性匹配（树规模小，不求二分）。
func nameTreeLookup(d *Document, node *Dict, name string, depth int) Object {
	if depth > 32 {
		return nil
	}
	if kids, ok := d.Resolve(node.Get("Kids")).(Array); ok {
		for _, k := range kids {
			kid, ok := d.Resolve(k).(*Dict)
			if !ok {
				continue
			}
			lo, hi := treeLimits(d, kid)
			// /Limits 双端含端（7.9.3：子树内的最小与最大键），上界取
			// name > hi 才跳——arXiv 语料实测存在叶子 hi 与目标键相等
			//（["section*.2","section.2"]），按半开区间会漏最后一叶。
			if lo == "" || name < lo || (hi != "" && name > hi) {
				continue
			}
			return nameTreeLookup(d, kid, name, depth+1)
		}
		return nil
	}
	if names, ok := d.Resolve(node.Get("Names")).(Array); ok {
		for i := 0; i+1 < len(names); i += 2 {
			if key, ok := names[i].(String); ok && string(key) == name {
				return names[i+1]
			}
		}
	}
	return nil
}

// treeLimits 取子节点 /Limits [lo, hi]（键字节序区间）。
func treeLimits(d *Document, kid *Dict) (lo, hi string) {
	lim, ok := d.Resolve(kid.Get("Limits")).(Array)
	if !ok || len(lim) != 2 {
		return "", ""
	}
	lo = nameBytes(lim[0])
	hi = nameBytes(lim[1])
	return lo, hi
}

func nameBytes(v Object) string {
	if s, ok := v.(String); ok {
		return string(s)
	}
	return ""
}
