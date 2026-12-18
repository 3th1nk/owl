package syntax

import "strings"

// OutlineItem is a parsed bookmark entry.
type OutlineItem struct {
	Title string
	Level int // 1-based depth (/First child chain nesting)
	Page  int // 1-based target page number; 0 if the target cannot be resolved
}

// Outline parses the catalog's /Outlines bookmark tree (ISO 32000 12.3.3):
// /First enters the child chain, /Next advances; /Count only reflects
// collapsed state and does not affect traversal. Named destinations (hyperref
// "section.1" form) resolve through the /Names/Dests name tree or legacy
// /Dests dict. pageIdx maps page dict pointers -> 1-based page number
// (document order; the object cache guarantees identical pointers for
// identical objects); targets not in it are recorded as 0. Cycles are pruned
// by dict pointer.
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
			// /Title may be an indirect reference (observed in arXiv hyperref corpus); dereference first.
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

// destPage returns a bookmark entry's target page: /Dest first, /A /GoTo fallback.
func destPage(d *Document, item *Dict, pageIdx map[*Dict]int) int {
	if p := destTargetPage(d, d.Resolve(item.Get("Dest")), pageIdx); p > 0 {
		return p
	}
	if a, ok := d.Resolve(item.Get("A")).(*Dict); ok && nameOf(a.Get("S")) == "GoTo" {
		return destTargetPage(d, d.Resolve(a.Get("D")), pageIdx)
	}
	return 0
}

// destTargetPage resolves a destination: target array [page /Fit ...] or a
// name (Name/String, via name tree and legacy /Dests; value may be an array or a dict with /D).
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

// destArrayPage returns the page number of the target array's first element (page reference).
func destArrayPage(d *Document, arr Array, pageIdx map[*Dict]int) int {
	if len(arr) == 0 {
		return 0
	}
	if pg, ok := d.Resolve(arr[0]).(*Dict); ok {
		return pageIdx[pg]
	}
	return 0
}

// namedDestPage resolves a named destination and returns its page number.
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

// lookupNamedDest looks up a named destination: /Names/Dests name tree
// (current) first, legacy /Dests dict fallback; nil if not found.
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

// nameTreeLookup searches a name tree: descend /Kids branches by /Limits
// range; linearly match /Names flat array [key, value, ...] (trees are small, no binary search).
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
			// /Limits is inclusive on both ends (7.9.3: min and max keys in
			// the subtree), so skip only when name > hi -- arXiv corpus has a
			// leaf hi equal to the target key (["section*.2","section.2"]),
			// and a half-open range would miss the last leaf.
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

// treeLimits returns a child's /Limits [lo, hi] (key byte-order range).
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
