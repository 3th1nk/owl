package syntax

import (
	"bytes"
	"context"
	"errors"
)

// ErrEncrypted 表示加密文件未提供密码。
var ErrEncrypted = errors.New("pdf: encrypted file requires a password")

// Document 为打开的 PDF 文档。
type Document struct {
	data        []byte
	xref        map[int]xrefEntry
	trailer     *Dict
	limits      Limits
	cache       map[int]Object
	read        int64
	encrypt     *encryption
	encDictNum  int                 // 加密字典对象号（解密时跳过）
	ctx         context.Context     // 时间预算（G4）；nil 视为永不取消
	objstmPairs map[int]map[int]int // ObjStm pair 表缓存：objstm 号 → 内嵌对象号 → 流内偏移
}

// Context 返回打开期注入的时间预算（G4）；由内容流解释器的检查点
// 与页循环共享。恒非 nil。
func (d *Document) Context() context.Context { return d.ctx }

// Open 解析 PDF 字节流（空密码；加密文件返回 ErrEncrypted 时可改用
// OpenWithPassword）。
func Open(data []byte, limits Limits) (*Document, error) {
	doc, err := OpenWithPassword(data, limits, "")
	if errors.Is(err, ErrWrongPassword) {
		return nil, ErrEncrypted
	}
	return doc, err
}

// OpenWithPassword 解析 PDF：按标准 security handler R2–R4 派生密钥
// 并解密流与字符串。密码错误返回 ErrWrongPassword。
// 两遍解析：第一遍仅为拿到 trailer 与加密字典（加密文档的 xref
// stream 条目数据无密钥时无法展开），建立加密状态后第二遍带密钥
// 完整解析。
func OpenWithPassword(data []byte, limits Limits, password string) (*Document, error) {
	return OpenWithContext(context.Background(), data, limits, password)
}

// OpenWithContext 同 OpenWithPassword，附带时间预算：打开期（xref
// 链遍历、对象解析、修复扫描）各检查点发现取消/超时即中止。
func OpenWithContext(ctx context.Context, data []byte, limits Limits, password string) (*Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	doc := &Document{data: data, xref: map[int]xrefEntry{}, limits: limits, cache: map[int]Object{}, ctx: ctx}

	// 第一遍：解析（加密时 xref stream 条目可能无效，只取 trailer）。
	// 链条没走通（startxref 指向错误等）时从字节流回捞 trailer。
	_ = visitChain(doc, data, limits)
	walked := doc.trailer != nil
	if doc.trailer == nil {
		doc.trailer = recoverTrailers(data)
	}
	if doc.trailer != nil && doc.trailer.Has("Encrypt") {
		encRef := doc.trailer.Get("Encrypt")
		if ref, isRef := encRef.(Ref); isRef {
			doc.encDictNum = ref.Num
		}
		if doc.Resolve(encRef) == nil {
			// 加密字典不可解析：链条没走通、对象表不完整，扫描重建。
			for num, entry := range scanRepair(data, limits) {
				if _, exists := doc.xref[num]; !exists {
					doc.xref[num] = entry
				}
			}
			doc.cache = map[int]Object{}
		}
		encDict, ok := doc.Resolve(encRef).(*Dict)
		if !ok {
			return nil, errf("加密字典不可读")
		}
		// /CF 允许间接引用（spec 合法，如 /CF 7 0 R → /StdCF 8 0 R）：
		// 就地解一层 crypt filter 字典供 cryptFilterFor 查表。
		if cf := encDict.Get("CF"); cf != nil {
			if _, isDict := cf.(*Dict); !isDict {
				if r, ok2 := doc.Resolve(cf).(*Dict); ok2 {
					encDict.Set("CF", r)
					cf = r
				}
			}
			if cfDict, isDict := cf.(*Dict); isDict {
				for _, k := range cfDict.Keys() {
					if _, isDict := cfDict.Get(k).(*Dict); !isDict {
						if r, ok2 := doc.Resolve(cfDict.Get(k)).(*Dict); ok2 {
							cfDict.Set(k, r)
						}
					}
				}
			}
		}
		var id0 []byte
		if ids, ok := doc.Resolve(doc.trailer.Get("ID")).(Array); ok && len(ids) > 0 {
			if s, ok := ids[0].(String); ok {
				id0 = s
			}
		}
		enc, cerr := newEncryption(encDict, id0, password)
		if cerr != nil {
			return nil, cerr
		}
		doc.encrypt = enc
		doc.encDictNum = 0
		if walked {
			// 第二遍：带密钥完整解析（先入优先规则下需清空重来）。
			doc.xref = map[int]xrefEntry{}
			doc.cache = map[int]Object{}
			doc.trailer = nil
			_ = visitChain(doc, data, limits)
			if doc.trailer == nil {
				doc.trailer = NewDict()
			}
		} else {
			// 链条没走通（修复模式取数）：保留修复的条目与回捞的
			// trailer，只清缓存让对象带解密状态重读。
			doc.cache = map[int]Object{}
		}
	}

	if doc.trailer == nil {
		// 两遍都失败且无加密：修复模式。
		doc.trailer = recoverTrailers(data)
		doc.xref = scanRepair(data, limits)
		if len(doc.xref) == 0 {
			return nil, errf("交叉引用解析失败且修复未找到对象")
		}
		if doc.trailer == nil {
			doc.trailer = NewDict()
		}
	}

	// 合并修复（线性化条目错位与条目损坏容错）：当对象表覆盖不足
	// （/Size 的 90% 以下）或 Root→Pages 链不可达时，用扫描重建的
	// 条目补缺失；既有条目在其 offset 试解析失败（对象头缺失或号不
	// 符）且候选完整可解析时覆盖——对齐 pdf.js issue13783 的试解析
	// 覆盖语义，type-2（对象流条目）不受影响。清空缓存让修复后的
	// 条目重新解析。
	expected := 0
	if sizeV, ok := doc.trailer.Get("Size").(Int); ok {
		expected = int(sizeV)
	}
	if expected > 0 && len(doc.xref)*10 < expected*9 || !pagesReachable(doc) {
		repair := scanRepair(data, limits)
		merged := 0
		for num, entry := range repair {
			cur, exists := doc.xref[num]
			if !exists {
				doc.xref[num] = entry
				merged++
			} else if !cur.inObjStm && trialObject(data, entry.offset, num) &&
				(cur.free || !trialOffset(data, cur.offset, num) || entry.offset > cur.offset) {
				// 候选完整可解析才覆盖（pdf.js issue13783）；物理序更靠
				// 后的副本是增量更新的新写入，既有条目可解析但内容错误
				//（如条目落进另一对象）时同样让位（PDFBOX-4352-0）。
				doc.xref[num] = entry
				merged++
			}
		}
		if merged > 0 {
			doc.cache = map[int]Object{}
		}
		// 兜底（pdf.js issue18986 同款）：回捞与合并修复后文档目录
		// 仍不可用（缺失或 Root 指向非 Catalog）时，扫描对象找
		// /Type/Catalog 或含 /Pages 的字典，合成仅含 /Root 的 trailer。
		if !pagesReachable(doc) {
			if rootNum, ok := scanForRoot(data, limits, repair); ok {
				doc.trailer = NewDict()
				doc.trailer.Set("Root", Ref{Num: rootNum})
				doc.cache = map[int]Object{}
			}
		}
		// 兜底：Root→Pages 仍不可达时，对象流自身的 pair 表是其内
		// 对象的权威目录——用重载的表覆盖损坏/缺失的 type-2 条目
		//（bug1978317：条目指错对象；issue22370：/Index 覆盖缺口）。
		if !pagesReachable(doc) {
			if n := doc.reloadObjstmTables(); n > 0 {
				doc.cache = map[int]Object{}
			}
		}
	}
	return doc, nil
}

// pagesReachable 判定 Root→Pages 引用链可解（对齐 pdf.js parse 的
// 恢复触发语义：root instanceof Dict && root.get("Pages") instanceof Dict）。
func pagesReachable(doc *Document) bool {
	root := doc.Root()
	if root == nil {
		return false
	}
	_, ok := doc.Resolve(root.Get("Pages")).(*Dict)
	return ok
}

// reloadObjstmTables 用对象流自身的 pair 表重建其内对象的 type-2
// 条目（恢复模式下 ObjStm 表是权威，覆盖任何既有条目）。返回重载
// 条目数。注意只解字典判 /Type/ObjStm 后才读流——经 objectByNum
// 会把每个大内容流也解码一遍（65564 条目文档实测 30s+ 超时）。
func (d *Document) reloadObjstmTables() int {
	fixed := 0
	for num, entry := range d.xref {
		if entry.inObjStm || entry.free ||
			entry.offset < 0 || entry.offset >= int64(len(d.data)) {
			continue
		}
		p := &parser{data: d.data, pos: int(entry.offset)}
		p.skipSpace()
		if n, _, ok := peekObjHeader(p); !ok || n != num {
			continue
		}
		p.skipSpace()
		dictV, err := p.parseDict()
		if err != nil {
			continue
		}
		dict, ok := dictV.(*Dict)
		if !ok || nameOf(dict.Get("Type")) != "ObjStm" {
			continue
		}
		p.skipSpace()
		if kw := p.parseKeyword(); kw != "stream" {
			continue
		}
		p.skipEOL()
		stm := &Stream{Dict: dict, dataOffset: int64(p.pos)}
		d.fillStreamData(stm, num, 0)
		if stm.Data == nil {
			continue
		}
		n, _ := dict.Get("N").(Int)
		pp := &parser{data: stm.Data}
		for i := 0; i < int(n); i++ {
			pp.skipSpace()
			objnumV, err := pp.parseNumber()
			if err != nil {
				break
			}
			pp.skipSpace()
			if _, err = pp.parseNumber(); err != nil {
				break
			}
			objnum, ok := objnumV.(Int)
			if !ok {
				continue
			}
			d.xref[int(objnum)] = xrefEntry{inObjStm: true, objstm: num, index: i}
			fixed++
		}
	}
	return fixed
}

// Root 返回文档目录（trailer /Root）。
func (d *Document) Root() *Dict {
	v := d.Resolve(d.trailer.Get("Root"))
	if dict, ok := v.(*Dict); ok {
		return dict
	}
	return nil
}

// Resolve 递归解出间接引用，返回最终对象（带深度上限）。
func (d *Document) Resolve(v Object) Object {
	return d.resolveDepth(v, 0)
}

func (d *Document) resolveDepth(v Object, depth int) Object {
	if depth > d.limits.MaxDepth {
		return nil
	}
	switch t := v.(type) {
	case Ref:
		return d.resolveDepth(d.objectByNum(t.Num), depth+1)
	case Array:
		out := make(Array, len(t))
		for i, item := range t {
			out[i] = d.resolveDepth(item, depth+1)
		}
		return out
	}
	return v
}

// objectByNum 按对象号解析间接对象；结果缓存。objstmDepth 为对象流
// 间接链深度（type-2 条目指向另一个 type-2 对象的层数），防环递归。
func (d *Document) objectByNum(num int) Object {
	return d.objectByNumDepth(num, 0)
}

func (d *Document) objectByNumDepth(num, objstmDepth int) Object {
	if obj, ok := d.cache[num]; ok {
		return obj
	}
	if d.ctx != nil {
		if err := d.ctx.Err(); err != nil {
			return nil // 时间预算耗尽：对象降级为缺失，页循环检查点会中止
		}
	}
	entry, ok := d.xref[num]
	if !ok || entry.free {
		return nil
	}
	var obj Object
	switch {
	case entry.inObjStm:
		obj = d.objectInStream(entry.objstm, entry.index, objstmDepth)
	default:
		obj = d.objectAtOffset(int(entry.offset), num)
	}
	d.cache[num] = obj
	return obj
}

// objectAtOffset 解析 "N G obj <object> endobj"，流对象读取数据，
// 字符串按 StrF 解密（加密字典自身跳过）。
func (d *Document) objectAtOffset(offset, expectNum int) Object {
	if offset < 0 || offset >= len(d.data) {
		return nil
	}
	p := &parser{data: d.data, pos: offset}
	n, _, ok := peekObjHeader(p)
	if !ok || n != expectNum {
		return nil
	}
	p.skipSpace()
	obj, err := p.parseObject(false)
	if err != nil {
		return nil
	}
	p.skipSpace()
	if kw := p.parseKeyword(); kw == "stream" {
		p.skipEOL()
		dict, _ := obj.(*Dict)
		stm := &Stream{Dict: dict, dataOffset: int64(p.pos)}
		d.fillStreamData(stm, expectNum, 0)
		return stm
	}
	// 字符串解密（对象流内的对象不经过此路径）。
	obj = d.decryptStrings(obj, expectNum, 0)
	return obj
}

// objectInStream 从对象流读取内嵌对象（对象流内的字符串不加密）。
// pair 表按 ObjStm 惰性解析一次并缓存——O(index) 重复扫描在高号
// 对象多次解析时是平方级累积（bug1978317 实测 26s → 毫秒级）。
// objstmDepth 防环：type-2 条目指向的对象号自身也是 type-2 时递归
// 展开无界（crash 风险），合法文件深度为 1。
func (d *Document) objectInStream(objstmNum, index, objstmDepth int) Object {
	if objstmDepth > 4 {
		return nil
	}
	stmObj := d.objectByNumDepth(objstmNum, objstmDepth+1)
	stm, ok := stmObj.(*Stream)
	if !ok || stm.Data == nil {
		return nil
	}
	n, _ := stm.Dict.Get("N").(Int)
	if index >= int(n) {
		return nil
	}
	offset, ok := d.objstmPairTable(objstmNum, stm)[index]
	if !ok {
		return nil
	}
	first, _ := stm.Dict.Get("First").(Int)
	inner := &parser{data: stm.Data, pos: int(first) + int(offset)}
	obj, err := inner.parseObject(false)
	if err != nil {
		return nil
	}
	return obj
}

// objstmPairTable 解析 ObjStm 头部 pair 表，按**位置序号**存流内偏移
// （type-2 条目的 index 是位置，不是对象号），按流缓存。表坏时返回
// 已解析部分。
func (d *Document) objstmPairTable(objstmNum int, stm *Stream) map[int]int {
	if d.objstmPairs == nil {
		d.objstmPairs = map[int]map[int]int{}
	}
	if t, ok := d.objstmPairs[objstmNum]; ok {
		return t
	}
	n, _ := stm.Dict.Get("N").(Int)
	p := &parser{data: stm.Data}
	t := make(map[int]int, int(n))
	for i := 0; i < int(n); i++ {
		p.skipSpace()
		if _, err := p.parseNumber(); err != nil { // 对象号（仅消费）
			break
		}
		p.skipSpace()
		offV, err := p.parseNumber()
		if err != nil {
			break
		}
		if off, ok := offV.(Int); ok {
			t[i] = int(off)
		}
	}
	d.objstmPairs[objstmNum] = t
	return t
}

// atStreamEnd 判断位置 p（流数据声明结尾）跳过 EOL 后是否紧跟
// "endstream"。
func atStreamEnd(data []byte, p int64) bool {
	i := int(p)
	if i < 0 || i > len(data) {
		return false
	}
	for i < len(data) && (data[i] == '\r' || data[i] == '\n') {
		i++
	}
	return bytes.HasPrefix(data[i:], []byte("endstream"))
}

// fillStreamData 读取、解密并解码流数据（Length 允许间接引用）。
func (d *Document) fillStreamData(stm *Stream, num, gen int) {
	if stm == nil || stm.Dict == nil || stm.dataOffset < 0 {
		return
	}
	length := int64(-1)
	switch v := d.Resolve(stm.Dict.Get("Length")).(type) {
	case Int:
		length = int64(v)
	case Real:
		length = int64(v)
	}
	if length <= 0 || stm.dataOffset+length > int64(len(d.data)) || !atStreamEnd(d.data, stm.dataOffset+length) {
		// 容错：Length 缺失/非正（部分生成器写 0）、越界，或声明位置
		// 不是 endstream（issue6069 的 /Length 截断于字符串中间）——
		// 按 endstream 扫描恢复，qpdf/GS 修复行为一致。
		idx := bytes.Index(d.data[stm.dataOffset:], []byte("endstream"))
		if idx < 0 {
			return
		}
		end := stm.dataOffset + int64(idx)
		for end > stm.dataOffset && (d.data[end-1] == '\r' || d.data[end-1] == '\n') {
			end--
		}
		length = end - stm.dataOffset
	}
	if length > d.limits.MaxStream || d.read+length > d.limits.MaxTotalData {
		return
	}
	raw := d.data[stm.dataOffset : stm.dataOffset+length]
	// 先解密（密文 → 明文 → 滤镜），xref stream 与元数据流同样参与。
	// /Filter 含 /Crypt 的流不走文档缺省的 StmF，按其 /DecodeParms 的
	// /Name 选 crypt filter（缺省 Identity）。
	if d.encrypt != nil {
		if name, ok := cryptFilterParms(stm.Dict, d.Resolve); ok {
			raw = d.encrypt.decryptCrypt(raw, num, gen, name)
		} else {
			raw = d.encrypt.decryptBytes(raw, num, gen, true)
		}
		if raw == nil {
			return
		}
	}
	stm.Data = decodeFiltersStream(raw, stm.Dict, func(v Object) Object { return d.Resolve(v) }, d.limits, func(v Object) []byte {
		g, ok := d.Resolve(v).(*Stream)
		if !ok || g == stm {
			return nil
		}
		return d.ReadStreamData(g)
	})
	d.read += int64(len(stm.Data))
}

// decryptStrings 递归解密对象树中的字符串（StrF crypt filter）。
// 加密字典对象自身跳过（/O /U 为密文原值）。
func (d *Document) decryptStrings(v Object, num, gen int) Object {
	if d.encrypt == nil || num == d.encDictNum {
		return v
	}
	switch t := v.(type) {
	case String:
		if dec := d.encrypt.decryptBytes(t, num, gen, false); dec != nil {
			return String(dec)
		}
		return v
	case *Dict:
		for _, key := range t.Keys() {
			t.Set(key, d.decryptStrings(t.Get(key), num, gen))
		}
		return v
	case Array:
		for i, item := range t {
			t[i] = d.decryptStrings(item, num, gen)
		}
		return v
	}
	return v
}

// DictNum 按对象号取字典。
func (d *Document) DictNum(num int) *Dict {
	if dict, ok := d.Resolve(d.objectByNum(num)).(*Dict); ok {
		return dict
	}
	return nil
}

// ReadStreamData 返回流的解码数据（惰性触发填充）。
func (d *Document) ReadStreamData(stm *Stream) []byte {
	if stm == nil {
		return nil
	}
	if stm.Data == nil && stm.dataOffset >= 0 {
		d.fillStreamData(stm, 0, 0)
	}
	return stm.Data
}
