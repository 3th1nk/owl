package owl

// Tagged PDF export (ISO 32000 14.7): a structure element tree built from the
// IR during layout, ParentTree number-tree mapping per page, and MarkedContent
// (BDC/EMC + MCID) annotations around each node's drawing operations. Roles
// map directly to PDF 1.7 standard structure types (H1-H6, P, L/LI/Lbl/LBody,
// Table/TR/TH/TD, Figure, Code); formulas project as P (Formula is a PDF 2.0
// role). Elements may carry content marks on several pages (a paragraph split
// by reflow pagination keeps one element with per-page MCIDs); such elements
// omit /Pg and rely on the ParentTree for page association.

import (
	"fmt"
	"sort"
	"strings"
)

// taggedBuilder collects structure elements during layout (document order).
type taggedBuilder struct {
	elems     []*tagElem
	stack     []int       // open container element indexes
	pageMCIDs map[int]int // 0-based page -> next MCID
	pageSP    map[int]int // 0-based page -> structParents number
	spCount   int
}

// tagElem is one structure element. marks holds one entry per (page, MCID)
// content item; container elements have none.
type tagElem struct {
	role   string
	parent int // index into elems; -1 = child of the Document root
	marks  []tagMark
	alt    string      // Figure alternative text ("" when none)
	bbox   *[4]float64 // Figure placement bbox in PDF user space
}

// tagMark is one content item of an element.
type tagMark struct {
	page int // 0-based
	mcid int
}

func newTaggedBuilder() *taggedBuilder {
	return &taggedBuilder{pageMCIDs: map[int]int{}, pageSP: map[int]int{}}
}

// push opens a structure element (role) under the current container and
// returns its index; pop closes it.
func (b *taggedBuilder) push(role string) int {
	parent := -1
	if len(b.stack) > 0 {
		parent = b.stack[len(b.stack)-1]
	}
	b.elems = append(b.elems, &tagElem{role: role, parent: parent})
	idx := len(b.elems) - 1
	b.stack = append(b.stack, idx)
	return idx
}

// pop closes the innermost open element.
func (b *taggedBuilder) pop() {
	if len(b.stack) > 0 {
		b.stack = b.stack[:len(b.stack)-1]
	}
}

// mark allocates an MCID for el on page and returns it (drawing operations
// for this content item go between BDC and EMC).
func (b *taggedBuilder) mark(el, page int) int {
	if _, ok := b.pageSP[page]; !ok {
		b.pageSP[page] = b.spCount
		b.spCount++
	}
	mcid := b.pageMCIDs[page]
	b.pageMCIDs[page] = mcid + 1
	b.elems[el].marks = append(b.elems[el].marks, tagMark{page: page, mcid: mcid})
	return mcid
}

// setFigure records a Figure element's alternative text and placement bbox.
func (b *taggedBuilder) setFigure(el int, alt string, bbox *[4]float64) {
	b.elems[el].alt = alt
	b.elems[el].bbox = bbox
}

// pdfStructRole maps a node to its structure role (PDF 1.7 standard types).
func pdfStructRole(n *Node) string {
	switch n.Type {
	case LabelTitle:
		return "H1"
	case LabelSectionHeader:
		lvl := n.Level
		if lvl < 2 {
			lvl = 2
		}
		if lvl > 6 {
			lvl = 6
		}
		return "H" + itoa(lvl)
	case LabelCode:
		return "Code"
	case LabelPicture:
		return "Figure"
	}
	return "P" // LabelText, LabelUnknown, LabelFormula, list item bodies
}

// bdcOpen opens a MarkedContent sequence for (role, mcid) in a content stream.
func bdcOpen(b *strings.Builder, role string, mcid int) {
	fmt.Fprintf(b, "/%s <</MCID %d>> BDC\n", role, mcid)
}

// bdcClose closes a MarkedContent sequence.
func bdcClose(b *strings.Builder) {
	b.WriteString("EMC\n")
}

// structTreeObjs holds the pre-allocated object numbers of the structure tree.
type structTreeObjs struct {
	root    int
	elems   []int // one per taggedBuilder element, document order
	parents int   // ParentTree number tree
}

// countStructTreeObjs returns the object count of the structure tree for n
// elements (root + elements + ParentTree), 0 for no tree.
func countStructTreeObjs(n int) int {
	if n == 0 {
		return 0
	}
	return 2 + n
}

// writeStructTree writes the structure elements, the StructTreeRoot, and the
// ParentTree at pre-allocated numbers (elements at elems[i], root at root,
// ParentTree at parents). pageObjs maps 0-based page index to page object
// number; spOf maps 0-based page index to its /StructParents value.
func writeStructTree(p *pdfWriter, objs structTreeObjs, tb *taggedBuilder, pageObjs []int, spOf func(page int) int) {
	if tb == nil || len(tb.elems) == 0 {
		return
	}
	// Children grouped by parent element index (-1 = StructTreeRoot).
	children := map[int][]int{}
	for i, el := range tb.elems {
		children[el.parent] = append(children[el.parent], i)
	}
	// Elements first (the root's /K list and cross references need their
	// numbers; numbers are pre-allocated so write order is free).
	var docKids []int
	for i, el := range tb.elems {
		p.obj()
		parentRef := objs.root
		if el.parent >= 0 {
			parentRef = objs.elems[el.parent]
		} else {
			docKids = append(docKids, objs.elems[i])
		}
		fmt.Fprintf(&p.out, "<< /Type /StructElem /S /%s /P %d 0 R", el.role, parentRef)
		// /K: child element references followed by content MCIDs.
		var kids []string
		for _, ci := range children[i] {
			kids = append(kids, fmt.Sprintf("%d 0 R", objs.elems[ci]))
		}
		for _, m := range el.marks {
			kids = append(kids, itoa(m.mcid))
		}
		if len(kids) == 1 {
			fmt.Fprintf(&p.out, " /K %s", kids[0])
		} else if len(kids) > 1 {
			fmt.Fprintf(&p.out, " /K [%s]", strings.Join(kids, " "))
		}
		if len(el.marks) == 1 {
			fmt.Fprintf(&p.out, " /Pg %d 0 R", pageObjs[el.marks[0].page])
		}
		if el.alt != "" {
			fmt.Fprintf(&p.out, " /Alt %s", pdfTextString(el.alt))
		}
		if el.bbox != nil {
			fmt.Fprintf(&p.out, " /BBox [%s %s %s %s]", num2s(el.bbox[0]), num2s(el.bbox[1]), num2s(el.bbox[2]), num2s(el.bbox[3]))
		}
		p.out.WriteString(" >>\n")
		p.end()
	}
	// StructTreeRoot.
	p.obj()
	kids := make([]string, len(docKids))
	for i, o := range docKids {
		kids[i] = fmt.Sprintf("%d 0 R", o)
	}
	fmt.Fprintf(&p.out, "<< /Type /StructTreeRoot /ParentTree %d 0 R /K [%s] >>\n", objs.parents, strings.Join(kids, " "))
	p.end()
	// ParentTree number tree: one entry per page with tagged content; the value
	// is the array of structure elements indexed by that page's MCIDs.
	p.obj()
	var nums []string
	pages := make([]int, 0, len(tb.pageMCIDs))
	for pg := range tb.pageMCIDs {
		pages = append(pages, pg)
	}
	sort.Ints(pages)
	for _, pg := range pages {
		// Collect elements in this page's MCID order.
		byMCID := map[int]int{}
		for i, el := range tb.elems {
			for _, m := range el.marks {
				if m.page == pg {
					byMCID[m.mcid] = i
				}
			}
		}
		total := tb.pageMCIDs[pg]
		arr := make([]string, total)
		for m := 0; m < total; m++ {
			if el, ok := byMCID[m]; ok {
				arr[m] = fmt.Sprintf("%d 0 R", objs.elems[el])
			} else {
				arr[m] = "null"
			}
		}
		nums = append(nums, fmt.Sprintf("%d [%s]", spOf(pg), strings.Join(arr, " ")))
	}
	fmt.Fprintf(&p.out, "<< /Nums [%s] >>\n", strings.Join(nums, " "))
	p.end()
}
