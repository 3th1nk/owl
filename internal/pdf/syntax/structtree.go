package syntax

import "strings"

// Tagged PDF structure tree (ISO 32000 14.7/14.8): traverses StructTreeRoot
// to produce three kinds of structural semantics for the assembly layer to
// anchor -- heading levels (H1-H6), list context (/L//LI//Lbl//LBody and
// ListNumbering), and table grid (/Table//TR//TH//TD with RowSpan/ColSpan).
// Content items are uniformly located by (StructParents, MCID) keys (MarkKey
// encoding).
//
// Traversal is top-down (/K subtrees) without the ParentTree -- that is
// pdf.js's per-page entry point and is not needed for full-document assembly;
// orphan elements not attached to the /K tree (a common defect flagged by
// MuPDF's checker) are unreachable and fall back to outlines/heuristics.
// Traversal semantics reference pdf.js struct_tree.js (Apache-2.0, see NOTICE):
// single-level RoleMap resolution, /K child forms (integer MCID / MCR / OBJR /
// element), depth limit 40, and tolerance for element dicts omitting /Type.
// Falling back to the ancestor chain for /Pg on bare integer MCIDs is this
// library's addition for the Edge-printed PDF observed in testing (that sample's
// H1 has no /Pg of its own; pdf.js traverses per page and does not hit that
// defect path).
//
// Attributes (/A) are read per 14.8: dispatch by /O owner (Table -> RowSpan/ColSpan,
// List -> ListNumbering); when /A is an array it may mix revision numbers
// (integers), which are skipped; bare keys without an owner are tolerated
// (unambiguous meaning). Class attributes (/C through the root /ClassMap,
// 14.7.3) are expanded before the element's own /A; class values that are
// structure types carry no attributes and are ignored, as in pdf.js and
// Poppler.
// List ordering follows ListNumbering (14.8.5): Decimal/Roman/alpha count as
// ordered; Disc/Circle/Square/None and absent count as unordered; a nested /L
// inherits the outer value when the attribute is missing (a sloppy form where
// generators annotate only the outer list).

// MarkKey encodes (StructParents, MCID) as a map key: marked-content naming
// space is per-stream (page /StructParents and Form XObject /StructParents
// are numbered independently; an MCR's /Stm names its stream).
func MarkKey(sp, mcid int) int64 {
	return int64(uint64(uint32(sp))<<32 | uint64(uint32(mcid)))
}

// ListMark is the list context of a content item.
type ListMark struct {
	Item    int  // document-order identity of the containing /LI (key for cross-row item merging)
	Level   int  // list nesting level, 0-based (nested /L depth of the /LI minus 1)
	Lbl     bool // content item is in /Lbl (bullet/number) rather than /LBody
	Ordered bool // list ListNumbering is counting style (Decimal/Roman/alpha)
}

// StructCell is a table cell: content item key set and spans. RowSpan/ColSpan
// values of 0/1 are equivalent to 1.
type StructCell struct {
	Marks   []int64 // (SP,MCID) keys, document order
	Header  bool    // /TH (table header)
	RowSpan int
	ColSpan int
}

// StructTR is a table row.
type StructTR struct {
	Cells []*StructCell
}

// StructTable is one structure-tree table (rows in document order).
type StructTable struct {
	Rows []*StructTR
}

// StructAlt is an /Alt alternative-text entry (human-readable description for
// images/formulas; owl does not extract PDF images, so alternative text is
// emitted as body text for RAG retrieval).
type StructAlt struct {
	Text   string
	Pg     *Dict // page it is on (element /Pg; nil skips projection)
	Obj    Ref   // reference number of the image XObject pointed to by OBJR (geometry association when HasObj)
	HasObj bool
	BBox   *[4]float64 // image placement bounding box (filled by backend from Do CTM); nil means no geometry
	keep   bool        // kept only when the subtree has no text content -- redundant Alt duplicating visible text is not projected
}

// StructTreeData is the output of structure-tree traversal; StructTree returns
// nil when there is no structure tree or no heading/list/table semantics.
type StructTreeData struct {
	Headings    map[int64]int      // (SP,MCID) -> heading level (1..6)
	Lists       map[int64]ListMark // (SP,MCID) -> list context
	Tables      []*StructTable     // document order
	ActualTexts map[int64]string   // (SP,MCID) -> /ActualText replacement text
	AltItems    []*StructAlt       // /Alt entries, document order
}

// Traversal limits: depth matches pdf.js MAX_DEPTH, element count matches
// Outline's 100k entries, and cell content items are capped against pathological trees.
const (
	structMaxDepth = 40
	structMaxElems = 100_000
	structMaxMarks = 200_000
	structMaxCell  = 64 * 1024
	structMaxRole  = 32
	structMaxAlt   = 100_000
)

// StructTree parses the structure tree. Returns nil when absent.
func (d *Document) StructTree() *StructTreeData {
	root := d.Root()
	if root == nil {
		return nil
	}
	str, ok := d.Resolve(root.Get("StructTreeRoot")).(*Dict)
	if !ok {
		return nil
	}
	roleMap := map[string]string{}
	if rm, ok := d.Resolve(str.Get("RoleMap")).(*Dict); ok {
		for _, k := range rm.Keys() {
			if n, ok := rm.Get(k).(Name); ok {
				roleMap[k] = string(n)
			}
		}
	}
	classMap, _ := d.Resolve(str.Get("ClassMap")).(*Dict)
	out := &StructTreeData{
		Headings:    map[int64]int{},
		Lists:       map[int64]ListMark{},
		ActualTexts: map[int64]string{},
	}
	st := &structWalk{d: d, out: out, roleMap: roleMap, classMap: classMap, seen: map[*Dict]bool{}, altMarkBaseline: map[int]int{}, altObj: map[int]Ref{}}
	for _, kid := range st.kids(str.Get("K")) {
		if el, ok := d.Resolve(kid).(*Dict); ok {
			st.walk(el, structCtx{}, 0)
		}
	}
	if len(out.Headings) == 0 && len(out.Lists) == 0 && len(out.Tables) == 0 &&
		len(out.ActualTexts) == 0 && len(out.AltItems) == 0 {
		return nil
	}
	// Orphan element fallback: elements not attached to the /K tree but
	// reachable through ParentTree (a common defect flagged by MuPDF's checker)
	// are filled in by the same traversal; seen prevents double counting.
	if pt, ok := d.Resolve(str.Get("ParentTree")).(*Dict); ok {
		st.eachParentTreeElem(pt, 0)
	}
	// Decorative filtering: the same alternative text (normalized by stripping
	// whitespace and lowercasing) appearing >=2 times indicates repeated
	// annotation of a decorative image (observed for the "bullet" bullet image
	// in smaskdim); drop the whole group. Decorative descriptions and high-value
	// Alt (Word formula images' linearized formulas, unique) cannot be
	// distinguished statically; repetition is the only reliable signal.
	counts := map[string]int{}
	for _, a := range out.AltItems {
		if a != nil && a.keep {
			counts[normAlt(a.Text)]++
		}
	}
	kept := out.AltItems[:0]
	for _, a := range out.AltItems {
		if a != nil && a.keep && counts[normAlt(a.Text)] < 2 {
			kept = append(kept, a)
		}
	}
	out.AltItems = kept
	if len(out.Headings) == 0 && len(out.Lists) == 0 && len(out.Tables) == 0 &&
		len(out.ActualTexts) == 0 && len(out.AltItems) == 0 {
		return nil
	}
	return out
}

// eachParentTreeElem enumerates all values of a number tree (interior nodes in
// /Kids plus flat /Nums key-value pairs): values are arrays of element
// references (ParentTree's MCID-index form) invoked one by one; a single
// reference or nested tree node is handled likewise.
func (st *structWalk) eachParentTreeElem(node *Dict, depth int) {
	if depth > structMaxDepth {
		return
	}
	if kids, ok := st.d.Resolve(node.Get("Kids")).(Array); ok {
		for _, k := range kids {
			if kd, ok := st.d.Resolve(k).(*Dict); ok {
				st.eachParentTreeElem(kd, depth+1)
			}
		}
		return
	}
	if nums, ok := st.d.Resolve(node.Get("Nums")).(Array); ok {
		for i := 0; i+1 < len(nums); i += 2 {
			st.eachParentTreeValue(st.d.Resolve(nums[i+1]))
		}
	}
}

// eachParentTreeValue handles one ParentTree value: element-reference arrays
// item by item, nested tree nodes recursively, a single reference directly;
// unreached elements go through the same traversal.
func (st *structWalk) eachParentTreeValue(v Object) {
	switch t := v.(type) {
	case Array:
		for _, x := range t {
			st.eachParentTreeValue(x)
		}
	case *Dict:
		if nameOf(t.Get("Type")) == "StructTreeRoot" || t.Get("Nums") != nil || t.Get("Kids") != nil {
			st.eachParentTreeElem(t, 0)
			return
		}
		if !st.seen[t] {
			st.walk(t, structCtx{}, 0)
		}
	}
}

// structCtx is the structure context during traversal (nearest-wins
// override): heading level, list nesting, table cell membership, and nearest
// /Pg (page ownership of bare integer MCIDs; the Edge form's H1 has no /Pg
// itself and needs ancestor-chain fallback).
type structCtx struct {
	pg      *Dict
	heading int    // nearest heading level, 0 = none
	actual  string // nearest /ActualText replacement, "" = none
	alt     int    // index of nearest /Alt candidate, -1 = none
	list    *listState
	tbl     *StructTable
	row     *StructTR
	cell    *StructCell
}

type listState struct {
	depth   int // /L nesting depth, 1-based
	ordered bool
	inLbl   bool
	item    int // document-order identity of containing /LI
}

type structWalk struct {
	d       *Document
	out     *StructTreeData
	roleMap map[string]string
	// classMap is the root /ClassMap (class name -> attribute objects); nil when absent.
	classMap *Dict
	seen     map[*Dict]bool
	liSeq    int // /LI allocation counter
	// altObj[i] = OBJR target reference of /Alt candidate i (image XObject), for geometry association.
	altObj map[int]Ref
	// altMarkBaseline[i] = text semantics count recorded when /Alt candidate i
	// was noted; compared after subtree traversal to decide whether the subtree
	// contains text (resolveAlt).
	altMarkBaseline map[int]int
}

// kids normalizes the /K form: array item by item, single dict or single integer as one item.
func (st *structWalk) kids(v Object) []Object {
	switch t := st.d.Resolve(v).(type) {
	case Array:
		return t
	case *Dict:
		return []Object{t}
	case Int:
		return []Object{t}
	}
	return nil
}

// walk depth-first traverses structure elements. Role dispatch uses
// nearest-wins semantics: entering /Table clears list and heading state;
// entering /TH//TD clears list state and collects content items into the cell
// (except nested H elements inside TD -- they become headings and are not
// added to the cell, see mark); entering /L increments the level, /LI resets
// Lbl state and allocates an item identity, /Lbl sets Lbl state, /LBody
// clears it; nested headings override nearest-wins.
func (st *structWalk) walk(el *Dict, ctx structCtx, depth int) {
	if depth > structMaxDepth || len(st.seen) >= structMaxElems || st.seen[el] {
		return
	}
	st.seen[el] = true
	if selfPg, ok := st.d.Resolve(el.Get("Pg")).(*Dict); ok {
		ctx.pg = selfPg
	}
	// /ActualText nearest-wins (inner element wins when nested); /Alt records
	// a candidate entry (alternative description for images etc., usually on
	// Figure, not limited to a role) -- whether to keep is decided by whether
	// the subtree has text content (resolved below).
	if at, ok := st.d.Resolve(el.Get("ActualText")).(String); ok {
		ctx.actual = TextString(at)
	}
	prevAlt := ctx.alt
	altIdx := -1
	if alt, ok := st.d.Resolve(el.Get("Alt")).(String); ok {
		if txt := TextString(alt); txt != "" && len(st.out.AltItems) < structMaxAlt {
			st.out.AltItems = append(st.out.AltItems, &StructAlt{Text: txt, Pg: ctx.pg})
			altIdx = len(st.out.AltItems) - 1
			st.altMarkBaseline[altIdx] = len(st.out.Headings) + len(st.out.Lists) + len(st.out.ActualTexts)
		}
		if altIdx >= 0 {
			ctx.alt = altIdx
		}
	}
	role := st.role(el)

	switch role {
	case "Table":
		tbl := &StructTable{}
		st.out.Tables = append(st.out.Tables, tbl)
		nc := ctx
		nc.tbl, nc.row, nc.cell, nc.list, nc.heading = tbl, nil, nil, nil, 0
		st.forEachKid(el, nc, depth)
		return
	case "TR", "THead", "TFoot", "TBody":
		if ctx.tbl != nil {
			nc := ctx
			nc.cell, nc.list, nc.heading = nil, nil, 0
			if role == "TR" {
				nc.row = &StructTR{}
				ctx.tbl.Rows = append(ctx.tbl.Rows, nc.row)
			} else {
				nc.row = ctx.row // wrapper layer (THead/TFoot/TBody) inherits row ownership
			}
			st.forEachKid(el, nc, depth)
			return
		}
	case "TH", "TD":
		if ctx.tbl != nil {
			cell := &StructCell{Header: role == "TH"}
			cell.RowSpan, cell.ColSpan = tableSpans(st.attrDicts(el))
			if ctx.row == nil {
				// Pathological form without /TR: the cell forms its own row.
				ctx.row = &StructTR{}
				ctx.tbl.Rows = append(ctx.tbl.Rows, ctx.row)
			}
			ctx.row.Cells = append(ctx.row.Cells, cell)
			nc := ctx
			nc.cell, nc.list, nc.heading = cell, nil, 0
			st.forEachKid(el, nc, depth)
			return
		}
	case "L":
		depth1, ordered := 1, false
		if ctx.list != nil {
			depth1, ordered = ctx.list.depth+1, ctx.list.ordered
		}
		if own, has := listNumbering(st.attrDicts(el)); has {
			ordered = own == "Decimal" || own == "UpperRoman" || own == "LowerRoman" ||
				own == "UpperAlpha" || own == "LowerAlpha"
		}
		nc := ctx
		nc.tbl, nc.row, nc.cell, nc.heading = nil, nil, nil, 0
		nc.list = &listState{depth: depth1, ordered: ordered, inLbl: false}
		if ctx.list != nil {
			nc.list.item = ctx.list.item // before entering /LI, reuse outer item identity
		}
		st.forEachKid(el, nc, depth)
		return
	case "LI":
		if ctx.list != nil {
			nc := ctx
			nc.tbl, nc.row, nc.cell, nc.heading = nil, nil, nil, 0
			st.liSeq++
			nc.list = &listState{depth: ctx.list.depth, ordered: ctx.list.ordered, inLbl: false, item: st.liSeq}
			st.forEachKid(el, nc, depth)
			return
		}
	case "Lbl":
		if ctx.list != nil {
			nc := ctx
			nc.tbl, nc.row, nc.cell, nc.heading = nil, nil, nil, 0
			nc.list = &listState{depth: ctx.list.depth, ordered: ctx.list.ordered, inLbl: true, item: ctx.list.item}
			st.forEachKid(el, nc, depth)
			return
		}
	case "LBody":
		if ctx.list != nil {
			nc := ctx
			nc.tbl, nc.row, nc.cell, nc.heading = nil, nil, nil, 0
			nc.list = &listState{depth: ctx.list.depth, ordered: ctx.list.ordered, inLbl: false, item: ctx.list.item}
			st.forEachKid(el, nc, depth)
			return
		}
	}
	// Heading elements take effect both outside and inside cells (H nested in
	// TD, Word semantics: a heading paragraph inside a cell) -- nested headings override nearest-wins.
	if lvl := headingRoleLevel(role, ctx.heading+1); lvl > 0 {
		ctx.heading = lvl
	}
	st.forEachKid(el, ctx, depth)
	st.resolveAlt(altIdx)
	if altIdx >= 0 {
		ctx.alt = prevAlt
	}
}

// normAlt normalizes alternative text for duplicate counting (strip whitespace, lowercase).
func normAlt(text string) string {
	var b strings.Builder
	for _, r := range text {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}

// resolveAlt resolves an /Alt candidate after its element subtree is
// traversed: if any text semantics (heading/list/ActualText) were registered
// in the subtree, Alt duplicates visible text and is dropped -- observed in
// the structure-tree tail batch where redundant Alt causes duplicated text
// (structure_form_xobject_mcid's H1 carries an identical /Alt). nil slots are
// compacted at the end of StructTree.
func (st *structWalk) resolveAlt(altIdx int) {
	if altIdx < 0 {
		return
	}
	if ref, ok := st.altObj[altIdx]; ok {
		st.out.AltItems[altIdx].Obj = ref
		st.out.AltItems[altIdx].HasObj = true
	}
	if len(st.out.Headings)+len(st.out.Lists)+len(st.out.ActualTexts) != st.altMarkBaseline[altIdx] {
		st.out.AltItems[altIdx].keep = false
		return
	}
	st.out.AltItems[altIdx].keep = true
}

// forEachKid processes each /K child item.
func (st *structWalk) forEachKid(el *Dict, ctx structCtx, depth int) {
	for _, kid := range st.kids(el.Get("K")) {
		st.kid(kid, ctx, depth+1)
	}
}

// kid handles one /K child: integer MCID (page from ctx.pg), MCR (/Stm
// selects stream, /Pg falls back to ctx.pg), OBJR (skipped) or child element
// (recursive walk).
func (st *structWalk) kid(kid Object, ctx structCtx, depth int) {
	if depth > structMaxDepth || len(st.seen) >= structMaxElems {
		return
	}
	switch t := st.d.Resolve(kid).(type) {
	case Int:
		if int(t) < 0 || int(t) >= 1<<30 || ctx.pg == nil {
			return
		}
		if sp := parentsInt(st.d, ctx.pg); sp >= 0 {
			st.mark(MarkKey(sp, int(t)), ctx)
		}
	case *Dict:
		switch nameOf(t.Get("Type")) {
		case "MCR":
			// Marked-content reference: /MCID + /Pg (required by spec,
			// defective streams fall back to ctx.pg from the element chain) +
			// /Stm (separate MCID namespace inside a Form stream).
			mcid := -1
			if v, ok := st.d.Resolve(t.Get("MCID")).(Int); ok {
				mcid = int(v)
			}
			if mcid < 0 || mcid >= 1<<30 {
				return
			}
			if stm, ok := st.d.Resolve(t.Get("Stm")).(*Stream); ok {
				if sp := parentsInt(st.d, stm.Dict); sp >= 0 {
					st.mark(MarkKey(sp, mcid), ctx)
				}
				return
			}
			pg := ctx.pg
			if p, ok := st.d.Resolve(t.Get("Pg")).(*Dict); ok {
				pg = p
			}
			if pg == nil {
				return
			}
			if sp := parentsInt(st.d, pg); sp >= 0 {
				st.mark(MarkKey(sp, mcid), ctx)
			}
		case "OBJR":
			// Object reference (image XObject etc.): produces no text content
			// item, but records /Obj for associating /Alt candidates with
			// image placement geometry.
			if ctx.alt >= 0 {
				if obj, ok := t.Get("Obj").(Ref); ok {
					st.altObj[ctx.alt] = obj
				}
			}
		default:
			// Child structure element: omitting /Type is common among
			// generators (same tolerance as pdf.js); any dict that is not
			// MCR/OBJR is treated as an element.
			st.walk(t, ctx, depth)
		}
	}
}

// mark registers current-context semantics on a content item key: inside a
// cell -- a heading mark only raises the heading and is not added to the cell
// (a TD-nested H takes a split identity: "heading node + table excludes the
// row", avoiding the same text being both a heading and a duplicate block
// inside the cell; heading keys are not added to tableMarks, so their row is
// not claimed by the table and they naturally go through the classification
// pipeline); other keys are collected into the cell; outside a cell it records
// headings and lists (both may coexist -- headings inside list items).
func (st *structWalk) mark(key int64, ctx structCtx) {
	if key < 0 {
		return
	}
	// /ActualText applies to content items both inside and outside cells (replacement text is the authoritative reading).
	if ctx.actual != "" && len(st.out.ActualTexts) < structMaxMarks {
		st.out.ActualTexts[key] = ctx.actual
	}
	if ctx.cell != nil {
		if ctx.heading > 0 {
			if len(st.out.Headings) < structMaxMarks {
				st.out.Headings[key] = ctx.heading
			}
			return
		}
		if len(ctx.cell.Marks) < structMaxCell {
			ctx.cell.Marks = append(ctx.cell.Marks, key)
		}
		return
	}
	if len(st.out.Headings)+len(st.out.Lists) >= structMaxMarks {
		return
	}
	if ctx.heading > 0 {
		st.out.Headings[key] = ctx.heading
	}
	if ctx.list != nil {
		st.out.Lists[key] = ListMark{Item: ctx.list.item, Level: ctx.list.depth - 1, Lbl: ctx.list.inLbl, Ordered: ctx.list.ordered}
	}
}

// parentsInt reads a dict's /StructParents; returns -1 if missing or out of range.
func parentsInt(d *Document, dict *Dict) int {
	if v, ok := d.Resolve(dict.Get("StructParents")).(Int); ok && int(v) >= 0 && int(v) < 1<<30 {
		return int(v)
	}
	return -1
}

// role returns the element's role name after single-level RoleMap resolution
// (ISO 32000 14.7.3: mapping targets are standard types and are not
// recursively mapped; pdf.js uses the same single-level lookup).
func (st *structWalk) role(el *Dict) string {
	n, ok := st.d.Resolve(el.Get("S")).(Name)
	if !ok {
		return ""
	}
	role := string(n)
	if mapped, ok := st.roleMap[role]; ok {
		role = mapped
	}
	if len(role) > structMaxRole {
		role = role[:structMaxRole]
	}
	return role
}

// attrDicts reads an element's attribute sets: the class attribute objects
// referenced by /C through the root /ClassMap (14.7.3) come first, then the
// element's own /A, so explicit attributes override class ones (pdf.js collects
// in the same order). Each value is a single dict, or an array that may mix
// revision numbers (integers, 14.8: attribute arrays can interleave attribute
// objects and revision numbers) and only dicts are kept. ClassMap values that
// are structure types (names) carry no attributes and are ignored, as in
// pdf.js and Poppler.
func (st *structWalk) attrDicts(el *Dict) []*Dict {
	var out []*Dict
	if st.classMap != nil {
		var classes []string
		switch c := st.d.Resolve(el.Get("C")).(type) {
		case Name:
			classes = []string{string(c)}
		case Array:
			for _, item := range c {
				if n, ok := st.d.Resolve(item).(Name); ok {
					classes = append(classes, string(n))
				}
			}
		}
		for _, name := range classes {
			out = append(out, st.collectAttrDicts(st.d.Resolve(st.classMap.Get(name)))...)
		}
	}
	return append(out, st.collectAttrDicts(st.d.Resolve(el.Get("A")))...)
}

// collectAttrDicts keeps the attribute objects of one attribute value.
func (st *structWalk) collectAttrDicts(v Object) []*Dict {
	switch t := v.(type) {
	case *Dict:
		return []*Dict{t}
	case Array:
		var out []*Dict
		for _, item := range t {
			if dd, ok := st.d.Resolve(item).(*Dict); ok {
				out = append(out, dd)
			}
		}
		return out
	}
	return nil
}

// tableSpans gets RowSpan/ColSpan from attribute sets (/O owner=Table dicts
// first; bare keys without an owner are tolerated -- unambiguous meaning).
func tableSpans(attrs []*Dict) (rowSpan, colSpan int) {
	for _, a := range attrs {
		if nameOf(a.Get("O")) != "Table" {
			continue
		}
		if v, ok := a.Get("RowSpan").(Int); ok && int(v) > 1 && int(v) < 1<<16 {
			rowSpan = int(v)
		}
		if v, ok := a.Get("ColSpan").(Int); ok && int(v) > 1 && int(v) < 1<<16 {
			colSpan = int(v)
		}
	}
	if rowSpan == 0 && colSpan == 0 {
		// Bare keys without an owner: tolerated only when the set has no owner=Table dict.
		for _, a := range attrs {
			if nameOf(a.Get("O")) == "Table" {
				continue
			}
			if v, ok := a.Get("RowSpan").(Int); ok && int(v) > 1 && int(v) < 1<<16 {
				rowSpan = int(v)
			}
			if v, ok := a.Get("ColSpan").(Int); ok && int(v) > 1 && int(v) < 1<<16 {
				colSpan = int(v)
			}
		}
	}
	return rowSpan, colSpan
}

// listNumbering gets ListNumbering from attribute sets (/O owner=List wins over
// bare keys); within each group the last entry wins, so an explicit /A
// overrides a class attribute (attrDicts orders class attributes first). The
// second return value reports whether the attribute exists.
func listNumbering(attrs []*Dict) (string, bool) {
	owned, bare := "", ""
	for _, a := range attrs {
		n := nameOf(a.Get("ListNumbering"))
		if n == "" {
			continue
		}
		if nameOf(a.Get("O")) == "List" {
			owned = n
		} else {
			bare = n
		}
	}
	if owned != "" {
		return owned, true
	}
	return bare, bare != ""
}

// headingRoleLevel returns the level of a standard heading role: H1-H6 use the
// digit directly; PDF 2.0's generic /H uses nested heading depth (top-level /H
// is 1). Other roles return 0.
func headingRoleLevel(role string, depth int) int {
	switch role {
	case "H1", "H2", "H3", "H4", "H5", "H6":
		return int(role[1] - '0')
	case "H":
		if depth < 1 {
			return 1
		}
		if depth > 6 {
			return 6
		}
		return depth
	}
	return 0
}
