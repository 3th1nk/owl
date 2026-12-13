package syntax

import "strings"

// Tagged PDF 结构树（ISO 32000 14.7/14.8）：遍历 StructTreeRoot，产出
// 三类结构语义供装配层锚定——标题层级（H1–H6）、列表上下文
// （/L//LI//Lbl//LBody 与 ListNumbering）、表格网格（/Table//TR//TH//
// TD 与 RowSpan/ColSpan）。内容项统一以 (StructParents, MCID) 键定位
// （MarkKey 编码）。
//
// 遍历方向为自顶向下（/K 子树），不经 ParentTree——那是 pdf.js 按页
// 进入的入口，全文档装配无需它；未挂到 /K 树上的孤儿元素（MuPDF
// 校验器提示的常见缺陷）拿不到，由书签/启发式兜底。遍历语义参照
// pdf.js struct_tree.js（Apache-2.0，见 NOTICE）：RoleMap 单层解析、
// /K 子项形态判定（整数 MCID / MCR / OBJR / 元素）、深度上限 40、
// 对省略 /Type 的元素字典容忍。裸整数 MCID 的祖先链 /Pg 回退为本库
// 对 Edge 打印 PDF 实测形态的补强（该样本 H1 自身无 /Pg，pdf.js 按
// 页遍历不触发此缺陷路径）。
//
// 属性（/A）按 14.8 读：/O owner 分派（Table→RowSpan/ColSpan，
// List→ListNumbering），/A 为数组时混有修订号（整数）需跳过；无
// owner 的裸键容忍（键义无歧义）。ClassMap 不展开（语料未出现，
// 欠账）。列表有序性取 ListNumbering（14.8.5）：Decimal/罗马/字母计
// 有序，Disc/Circle/Square/None 与缺省计无序；嵌套 /L 未写该属性时
// 继承外层（生成器只在外层列表标注的 sloppy 形态）。

// MarkKey 编码 (StructParents, MCID) 为 map 键：内容流的标记内容命名
// 空间按流隔离（页面 /StructParents、Form XObject /StructParents 各自
// 独立编号，MCR 的 /Stm 指明所属流）。
func MarkKey(sp, mcid int) int64 {
	return int64(uint64(uint32(sp))<<32 | uint64(uint32(mcid)))
}

// ListMark 为内容项的列表上下文。
type ListMark struct {
	Item    int  // 所属 /LI 条目的文档序身份（跨行条目合并的键）
	Level   int  // 列表嵌套层级，0 起（/LI 所在 /L 的嵌套深度-1）
	Lbl     bool // 内容项属 /Lbl（项目符号/编号）而非 /LBody
	Ordered bool // 列表 ListNumbering 为计数式（Decimal/罗马/字母）
}

// StructCell 为表格单元格：内容项键集与跨度。RowSpan/ColSpan 的
// 0/1 值与 1 同义。
type StructCell struct {
	Marks   []int64 // (SP,MCID) 键，文档序
	Header  bool    // /TH（表头）
	RowSpan int
	ColSpan int
}

// StructTR 为表格行。
type StructTR struct {
	Cells []*StructCell
}

// StructTable 为一张结构树表格（文档序的行）。
type StructTable struct {
	Rows []*StructTR
}

// StructAlt 为 /Alt 替代文本条目（图像/公式的可读描述，owl 未提取
// PDF 图像，替代文本按正文文本输出供 RAG 检索）。
type StructAlt struct {
	Text   string
	Pg     *Dict // 所在页（元素 /Pg，nil 跳过投影）
	Obj    Ref   // OBJR 指向的图像 XObject 引用号（HasObj 时可关联放置几何）
	HasObj bool
	BBox   *[4]float64 // 图像放置包围盒（backend 由 Do 的 CTM 回填），nil 无几何
	keep   bool        // 子树无文本内容时才保留——Alt 与可见文本重复的冗余标注不投影
}

// StructTreeData 为结构树遍历的产出；无结构树或无任何标题/列表/
// 表格语义时 StructTree 返回 nil。
type StructTreeData struct {
	Headings    map[int64]int      // (SP,MCID) → 标题层级(1..6)
	Lists       map[int64]ListMark // (SP,MCID) → 列表上下文
	Tables      []*StructTable     // 文档序
	ActualTexts map[int64]string   // (SP,MCID) → /ActualText 替换文本
	AltItems    []*StructAlt       // /Alt 条目，文档序
}

// 结构树遍历上限：深度对齐 pdf.js MAX_DEPTH，元素数对齐 Outline 的
// 10 万条，单元格内容项封顶防病态树灌爆。
const (
	structMaxDepth = 40
	structMaxElems = 100_000
	structMaxMarks = 200_000
	structMaxCell  = 64 * 1024
	structMaxRole  = 32
	structMaxAlt   = 100_000
)

// StructTree 解析结构树。无结构树返回 nil。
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
	out := &StructTreeData{
		Headings:    map[int64]int{},
		Lists:       map[int64]ListMark{},
		ActualTexts: map[int64]string{},
	}
	st := &structWalk{d: d, out: out, roleMap: roleMap, seen: map[*Dict]bool{}, altMarkBaseline: map[int]int{}, altObj: map[int]Ref{}}
	for _, kid := range st.kids(str.Get("K")) {
		if el, ok := d.Resolve(kid).(*Dict); ok {
			st.walk(el, structCtx{}, 0)
		}
	}
	if len(out.Headings) == 0 && len(out.Lists) == 0 && len(out.Tables) == 0 &&
		len(out.ActualTexts) == 0 && len(out.AltItems) == 0 {
		return nil
	}
	// 孤儿元素兜底：未挂到 /K 树、仅 ParentTree 可达的元素（MuPDF
	// 校验器提示的常见缺陷形态）按同一遍历补齐；seen 保证已达元素
	// 不重复计。
	if pt, ok := d.Resolve(str.Get("ParentTree")).(*Dict); ok {
		st.eachParentTreeElem(pt, 0)
	}
	// 装饰性过滤：同一替代文本（去空白小写归一）出现 ≥2 次 = 装饰性
	// 图片的重复标注（smaskdim 的 "bullet" 项目符号图实测），整组弃
	// 用——装饰描述与高价值 Alt（Word 公式图片的线性化公式，唯一）
	// 静态不可分，重复性是唯一可靠信号。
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

// eachParentTreeElem 枚举数字树（/Kids 内点 + /Nums 平铺键值对）的
// 全部值：值为元素引用数组（ParentTree 的 MCID 索引形态）逐个回调，
// 单引用/嵌套树节点同样处理。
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

// eachParentTreeValue 处理 ParentTree 的单个值：元素引用数组逐项、
// 嵌套树节点递归、单引用直接回调；未达元素走同一遍历。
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

// structCtx 为遍历中的结构上下文（就近覆盖）：标题层级、列表嵌套、
// 表格格归属、最近的 /Pg（裸整数 MCID 的页归属，Edge 形态 H1 自身
// 无 /Pg 需祖先链回退）。
type structCtx struct {
	pg      *Dict
	heading int    // 最近标题层级，0 无
	actual  string // 最近 /ActualText 替换文本，"" 无
	alt     int    // 最近 /Alt 候选下标，-1 无
	list    *listState
	tbl     *StructTable
	row     *StructTR
	cell    *StructCell
}

type listState struct {
	depth   int // /L 嵌套深度，1 起
	ordered bool
	inLbl   bool
	item    int // 所属 /LI 的文档序身份
}

type structWalk struct {
	d       *Document
	out     *StructTreeData
	roleMap map[string]string
	seen    map[*Dict]bool
	liSeq   int // /LI 分配计数器
	// altObj[i] = /Alt 候选 i 的 OBJR 目标引用（图像 XObject），几何关联用。
	altObj map[int]Ref
	// altMarkBaseline[i] = /Alt 候选 i 记录时的文本语义计数，子树遍历
	// 完成后比较判定子树是否含文本内容（resolveAlt）。
	altMarkBaseline map[int]int
}

// kids 归一 /K 形态：数组逐项、单字典/单整数单项。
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

// walk 深度优先遍历结构元素。角色分派按就近覆盖语义：入 /Table 清空
// 列表与标题态，入 /TH//TD 清空列表态并把内容项收进格（格内 H 元素
// 例外——TD 内嵌 H 升为标题且不进格，见 mark）；入 /L 层数递增，
// /LI 重置 Lbl 态并分配条目身份，/Lbl 置 Lbl 态，/LBody 清 Lbl 态；
// 标题嵌套就近覆盖。
func (st *structWalk) walk(el *Dict, ctx structCtx, depth int) {
	if depth > structMaxDepth || len(st.seen) >= structMaxElems || st.seen[el] {
		return
	}
	st.seen[el] = true
	if selfPg, ok := st.d.Resolve(el.Get("Pg")).(*Dict); ok {
		ctx.pg = selfPg
	}
	// /ActualText 就近覆盖（嵌套时内层元素胜出）；/Alt 记候选条目
	// （图像等替代描述，通常挂 Figure，不限于特定角色）——keep 与否
	// 由子树是否有文本内容决定（见下方消解）。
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
				nc.row = ctx.row // 包裹层（THead/TFoot/TBody）行归属继承
			}
			st.forEachKid(el, nc, depth)
			return
		}
	case "TH", "TD":
		if ctx.tbl != nil {
			cell := &StructCell{Header: role == "TH"}
			cell.RowSpan, cell.ColSpan = tableSpans(st.attrDicts(el))
			if ctx.row == nil {
				// 缺 /TR 的病态形态：格子自成一行。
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
			nc.list.item = ctx.list.item // 未入 /LI 前沿用外层条目身份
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
	// 标题元素在格外与格内（TD 内嵌 H，Word 语义：单元格里的标题
	// 段落）都生效——嵌套标题就近覆盖。
	if lvl := headingRoleLevel(role, ctx.heading+1); lvl > 0 {
		ctx.heading = lvl
	}
	st.forEachKid(el, ctx, depth)
	st.resolveAlt(altIdx)
	if altIdx >= 0 {
		ctx.alt = prevAlt
	}
}

// normAlt 归一替代文本用于重复计数（去空白、小写）。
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

// resolveAlt 在元素子树遍历完成后消解 /Alt 候选：子树内登记过任何
// 文本语义（标题/列表/ActualText）则 Alt 与可见文本重复，弃用——
// 结构树尾部批实测冗余 Alt 会造成文本重复（structure_form_xobject_
// mcid 的 H1 带 /Alt 同文）。nil 槽位在 StructTree 收尾压缩。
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

// forEachKid 逐个处理 /K 子项。
func (st *structWalk) forEachKid(el *Dict, ctx structCtx, depth int) {
	for _, kid := range st.kids(el.Get("K")) {
		st.kid(kid, ctx, depth+1)
	}
}

// kid 处理一个 /K 子项：整数 MCID（页取 ctx.pg）、MCR（/Stm 定流，
// /Pg 回退 ctx.pg）、OBJR（跳过）或子元素（递归 walk）。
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
			// 标注内容引用：/MCID + /Pg（规范必填，缺陷流回退元素链
			// 的 ctx.pg）+ /Stm（Form 流内的独立 MCID 命名空间）。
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
			// 对象引用（图像 XObject 等）：不产出文本内容项，但记录
			// /Obj 引用供 /Alt 候选关联图像放置几何。
			if ctx.alt >= 0 {
				if obj, ok := t.Get("Obj").(Ref); ok {
					st.altObj[ctx.alt] = obj
				}
			}
		default:
			// 子结构元素：省略 /Type 的生成器常态（pdf.js 同款容忍），
			// 非 MCR/OBJR 的字典一律按元素走。
			st.walk(t, ctx, depth)
		}
	}
}

// mark 在内容项键上登记当前上下文的语义：格内——标题标记只升标题
// 不进格（TD 内嵌 H 的双重身份取"标题节点 + 表格不含该行"的拆分，
// 避免同一文本既成标题又在格内重复成块；标题键不入 tableMarks，
// 所在行不被表格认领，自然走分类管线），其余键收进格；格外记录
// 标题与列表（二者可并存——列表项内标题）。
func (st *structWalk) mark(key int64, ctx structCtx) {
	if key < 0 {
		return
	}
	// /ActualText 对格内外内容项都生效（替换文本是内容项的权威读法）。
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

// parentsInt 读字典的 /StructParents；缺失或越界返回 -1。
func parentsInt(d *Document, dict *Dict) int {
	if v, ok := d.Resolve(dict.Get("StructParents")).(Int); ok && int(v) >= 0 && int(v) < 1<<30 {
		return int(v)
	}
	return -1
}

// role 取元素经 RoleMap 单层解析后的角色名（ISO 32000 14.7.3：映射
// 目标即标准类型，不再递归映射；pdf.js 同款单层查找）。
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

// attrDicts 读元素的 /A 属性集合：字典单值；数组混有修订号（整数，
// 14.8：属性数组可交错属性对象与修订号）只取字典。不做 ClassMap
// 展开（欠账）。
func (st *structWalk) attrDicts(el *Dict) []*Dict {
	v := st.d.Resolve(el.Get("A"))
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

// tableSpans 从属性集合取 RowSpan/ColSpan（/O owner=Table 的字典
// 优先；无 owner 的裸键容忍——键义无歧义）。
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
		// 无 owner 的裸键容忍：仅当集合里没有 owner=Table 的字典时。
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

// listNumbering 从属性集合取 ListNumbering（/O owner=List 优先，裸键
// 容忍）；第二个返回值表示属性存在。
func listNumbering(attrs []*Dict) (string, bool) {
	for _, a := range attrs {
		if nameOf(a.Get("O")) == "List" {
			if n := nameOf(a.Get("ListNumbering")); n != "" {
				return n, true
			}
		}
	}
	for _, a := range attrs {
		if nameOf(a.Get("O")) != "List" {
			if n := nameOf(a.Get("ListNumbering")); n != "" {
				return n, true
			}
		}
	}
	return "", false
}

// headingRoleLevel 标准标题角色的层级：H1–H6 直接取序号；PDF 2.0 的
// 泛化 /H 以嵌套标题深度计层（顶层 /H 为 1）。其余角色返回 0。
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
