package owl

// PDF navigation aids for export: hierarchical bookmarks (/Outlines, built
// from IR heading levels on both layout paths) and URI link annotations
// (/Annots, one per text node carrying a single hyperlink target; IR links
// are node-level and deduplicated, so nodes with multiple targets are skipped
// rather than mapped to the wrong one).

import (
	"bytes"
	"fmt"
)

// pdfOutline is one bookmark entry collected during layout (document order).
type pdfOutline struct {
	level int     // 1-based depth (IR heading Level, clamped)
	title string  // heading text
	page  int     // 0-based target page index
	y     float64 // target top position in PDF user space
}

// pdfAnnot is one URI link annotation collected during layout.
type pdfAnnot struct {
	page int        // 0-based page index
	rect [4]float64 // x0 y0 x1 y1 in PDF user space
	uri  string
}

// pdfWriter is the object ledger shared by pdfWrite: sequential object
// numbering with recorded offsets (determinism comes from fixed write order).
type pdfWriter struct {
	out     bytes.Buffer
	offsets []int
}

// obj starts a new object and returns its 1-based object number.
func (w *pdfWriter) obj() int {
	w.offsets = append(w.offsets, w.out.Len())
	fmt.Fprintf(&w.out, "%d 0 obj\n", len(w.offsets))
	return len(w.offsets)
}

// end closes the current object.
func (w *pdfWriter) end() { w.out.WriteString("endobj\n") }

// outlineNode is an intermediate outline tree entry (chain fields are object
// numbers; 0 = none).
type outlineNode struct {
	obj                int
	parent, prev, next int
	first, last        int
	count              int // visible descendants (all nodes are expanded)
	item               pdfOutline
}

// writeOutlineTree writes the /Outlines tree at pre-allocated object numbers
// (root at rootObj, items at firstObj..firstObj+len(items)-1): the
// parent/prev/next/first/last chain is built with a level stack; every node is
// expanded, so /Count holds the number of visible descendants. pageObjs maps
// 0-based page index to page object number.
func writeOutlineTree(w *pdfWriter, rootObj, firstObj int, items []pdfOutline, pageObjs []int) {
	if len(items) == 0 {
		return
	}
	byObj := map[int]*outlineNode{}
	var order []*outlineNode
	var stack []*outlineNode
	for i, it := range items {
		lvl := it.level
		if lvl < 1 {
			lvl = 1
		}
		for len(stack) > 0 && stack[len(stack)-1].item.level >= lvl {
			stack = stack[:len(stack)-1]
		}
		n := &outlineNode{obj: firstObj + i, item: pdfOutline{level: lvl, title: it.title, page: it.page, y: it.y}}
		byObj[n.obj] = n
		order = append(order, n)
		if len(stack) > 0 {
			p := stack[len(stack)-1]
			n.parent = p.obj
			if p.last != 0 {
				byObj[p.last].next = n.obj
				n.prev = p.last
			} else {
				p.first = n.obj
			}
			p.last = n.obj
		}
		for s := len(stack) - 1; s >= 0; s-- {
			stack[s].count++
		}
		stack = append(stack, n)
	}
	for _, no := range order {
		w.obj()
		fmt.Fprintf(&w.out, "<< /Title %s /Parent %d 0 R", pdfTextString(no.item.title), rootObj)
		if no.prev != 0 {
			fmt.Fprintf(&w.out, " /Prev %d 0 R", no.prev)
		}
		if no.next != 0 {
			fmt.Fprintf(&w.out, " /Next %d 0 R", no.next)
		}
		if no.first != 0 {
			fmt.Fprintf(&w.out, " /First %d 0 R /Last %d 0 R /Count %d", no.first, no.last, no.count)
		}
		if no.item.page >= 0 && no.item.page < len(pageObjs) {
			fmt.Fprintf(&w.out, " /Dest [%d 0 R /XYZ 0 %s null]", pageObjs[no.item.page], num2s(no.item.y))
		}
		w.out.WriteString(" >>\n")
		w.end()
	}
	w.obj()
	fmt.Fprintf(&w.out, "<< /Type /Outlines /First %d 0 R /Last %d 0 R /Count %d >>\n", order[0].obj, order[len(order)-1].obj, len(order))
	w.end()
}

// writeLinkAnnots writes the /Link annotation objects at pre-allocated
// numbers (firstObj..firstObj+len(annots)-1) and returns those numbers.
func writeLinkAnnots(w *pdfWriter, annots []pdfAnnot, firstObj int) []int {
	objs := make([]int, len(annots))
	for i, a := range annots {
		objs[i] = firstObj + i
		w.obj()
		fmt.Fprintf(&w.out, "<< /Type /Annot /Subtype /Link /Rect [%s %s %s %s] /Border [0 0 0] /F 4 /A << /S /URI /URI %s >> >>\n",
			num2s(a.rect[0]), num2s(a.rect[1]), num2s(a.rect[2]), num2s(a.rect[3]), pdfTextString(a.uri))
		w.end()
	}
	return objs
}
