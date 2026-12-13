package syntax

// Tagged PDF 结构树（ISO 32000 14.7）：遍历 StructTreeRoot，产出内容项
// → 标题层级的映射，供装配层锚定标题（Word/Acrobat 导出文档的规范
// 层级答案）。遍历方向为自顶向下（/K 子树），不经 ParentTree——后者
// 是 pdf.js 按页进入的入口，全文档装配无需它；未挂到 /K 树上的孤儿
// 元素（MuPDF 校验器提示的常见缺陷）拿不到，由书签/启发式兜底。
// 遍历语义参照 pdf.js struct_tree.js（Apache-2.0，见 NOTICE）：
// RoleMap 单层解析、/K 子项三形态（整数 MCID / MCR / OBJR / 元素）、
// /Pg 对裸整数 MCID 必填但对生成器缺陷回退祖先链（Edge 打印 PDF 的
// H1 自身无 /Pg，/Pg 在内层包装元素上，实测）。

// MarkKey 编码 (StructParents, MCID) 为 map 键：内容流的标记内容命名
// 空间按流隔离（页面 /StructParents、Form XObject /StructParents 各自
// 独立编号，MCR 的 /Stm 指明所属流）。
func MarkKey(sp, mcid int) int64 {
	return int64(uint64(uint32(sp))<<32 | uint64(uint32(mcid)))
}

// 结构树遍历上限：深度对齐 pdf.js MAX_DEPTH，元素数对齐 Outline 的
// 10 万条，内容项封顶防病态树灌爆 map。
const (
	structMaxDepth  = 40
	structMaxElems  = 100_000
	structMaxMarks  = 200_000
	structMaxRoleLn = 32
)

// StructTree 解析结构树，返回标记内容 (StructParents, MCID) → 标题层级
// (1..6)。仅 H1–H6 与 RoleMap 后命中的标题角色入表；无结构树或无标题
// 角色时返回 nil。 OBJR（对象引用：注释/图像/整 Form）不产出文本内容项
// ——Form 内文本走其自身流的 MCR；注释文本在 owl 属备注层。
func (d *Document) StructTree() map[int64]int {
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
	out := make(map[int64]int)
	seen := make(map[*Dict]bool)
	// 首个元素缺 /Pg 时的祖先兜底为 nil；元素级回退在 descend 传入。
	for _, kid := range structKids(d, str.Get("K")) {
		if el, ok := d.Resolve(kid).(*Dict); ok {
			d.walkStructElem(el, nil, 0, out, seen, roleMap)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// structKids 归一 /K 形态：数组逐项、单字典/单整数单项。
func structKids(d *Document, v Object) []Object {
	switch t := d.Resolve(v).(type) {
	case Array:
		return t
	case *Dict:
		return []Object{t}
	case Int:
		return []Object{t}
	}
	return nil
}

// walkStructElem 深度优先遍历结构元素。pg 为祖先链上最近的 /Pg（元素
// 自身 /Pg 优先）；heading 为当前最近标题层级（0 为无，嵌套标题就近
// 覆盖）；depth/headDepth 防环与 /H 嵌套计层。
func (d *Document) walkStructElem(el *Dict, pg *Dict, heading int, out map[int64]int, seen map[*Dict]bool, roleMap map[string]string) {
	if len(seen) >= structMaxElems || len(out) >= structMaxMarks || seen[el] {
		return
	}
	seen[el] = true
	if selfPg, ok := d.Resolve(el.Get("Pg")).(*Dict); ok {
		pg = selfPg
	}
	role := structRole(d, el, roleMap)
	if lvl := headingRoleLevel(role, heading+1); lvl > 0 {
		heading = lvl
	}
	for _, kid := range structKids(d, el.Get("K")) {
		switch t := d.Resolve(kid).(type) {
		case Int:
			if heading <= 0 || pg == nil {
				continue
			}
			if sp := structParents(d, pg); sp >= 0 && int(t) >= 0 && int(t) < 1<<30 {
				out[MarkKey(sp, int(t))] = heading
			}
		case *Dict:
			switch nameOf(t.Get("Type")) {
			case "MCR":
				// 标注内容引用：/MCID + /Pg（规范必填，缺陷流回退元素链）
				// + /Stm（内容在 Form XObject 流内时指明所属流，其
				// /StructParents 是键的一半；无 /Stm 归页面流）。
				if heading <= 0 {
					continue
				}
				kidPg := pg
				if p, ok := d.Resolve(t.Get("Pg")).(*Dict); ok {
					kidPg = p
				}
				if kidPg == nil {
					continue
				}
				sp := -1
				if stm, ok := d.Resolve(t.Get("Stm")).(*Stream); ok {
					sp = structParents(d, stm.Dict)
				} else {
					sp = structParents(d, kidPg)
				}
				mcid := -1
				if v, ok := d.Resolve(t.Get("MCID")).(Int); ok {
					mcid = int(v)
				}
				if sp >= 0 && mcid >= 0 && mcid < 1<<30 && len(out) < structMaxMarks {
					out[MarkKey(sp, mcid)] = heading
				}
			case "OBJR":
				// 对象引用（注释/图像 XObject 等）：不产出文本内容项。
			default:
				// 子结构元素：PostScript 好坏参半的生成器常省 /Type
				// （pdf.js 同款容忍），非 MCR/OBJR 的字典一律按元素走。
				d.walkStructElem(t, pg, heading, out, seen, roleMap)
			}
		}
	}
}

// structRole 取元素经 RoleMap 单层解析后的角色名（ISO 32000 14.7.3：
// 映射目标即标准类型，不再递归映射；pdf.js 同款单层查找）。
func structRole(d *Document, el *Dict, roleMap map[string]string) string {
	n, ok := d.Resolve(el.Get("S")).(Name)
	if !ok {
		return ""
	}
	role := string(n)
	if mapped, ok := roleMap[role]; ok {
		role = mapped
	}
	if len(role) > structMaxRoleLn {
		role = role[:structMaxRoleLn]
	}
	return role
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

// structParents 取页面/Form XObject 字典的 /StructParents（内容流标记
// 内容命名空间的键）；缺失或负值返回 -1。
func structParents(d *Document, dict *Dict) int {
	if v, ok := d.Resolve(dict.Get("StructParents")).(Int); ok && int(v) >= 0 && int(v) < 1<<30 {
		return int(v)
	}
	return -1
}
