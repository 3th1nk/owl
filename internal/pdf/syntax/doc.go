package syntax

import (
	"bytes"
	"errors"
	"fmt"
)

// ErrEncrypted 表示 PDF 带加密字典，当前实现不支持。
var ErrEncrypted = errors.New("pdf: 加密文件暂不支持")

// Document 为打开的 PDF 文档。
type Document struct {
	data    []byte
	xref    map[int]xrefEntry
	trailer *Dict
	limits  Limits
	cache   map[int]Object
	read    int64
}

// Open 解析 PDF 字节流：定位 startxref、装载交叉引用链（含增量更新
// 与混合引用），失败时进入修复模式。带加密字典的文件返回 ErrEncrypted。
func Open(data []byte, limits Limits) (*Document, error) {
	head := data
	if len(head) > 1024 {
		head = head[:1024]
	}
	if len(data) < 8 || !bytes.Contains(head, []byte("%PDF-")) {
		return nil, errf("缺少 %%PDF 头")
	}
	doc := &Document{
		data:   data,
		xref:   map[int]xrefEntry{},
		limits: limits,
		cache:  map[int]Object{},
	}
	if err := visitChain(data, limits, doc.xref, &doc.trailer); err != nil {
		// 修复模式：扫描重建对象表。
		doc.xref = scanRepair(data, limits)
		if len(doc.xref) == 0 {
			return nil, fmt.Errorf("pdf: 交叉引用解析失败且修复未找到对象: %w", err)
		}
	}
	if doc.trailer == nil {
		// 修复模式补一个空 trailer。
		doc.trailer = NewDict()
	}
	if doc.trailer.Has("Encrypt") || doc.trailer.Has("__encrypt__") {
		return nil, ErrEncrypted
	}
	return doc, nil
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
	case *Dict:
		return v
	case Array:
		out := make(Array, len(t))
		for i, item := range t {
			out[i] = d.resolveDepth(item, depth+1)
		}
		return out
	}
	return v
}

// objectByNum 按对象号解析间接对象；结果缓存。
func (d *Document) objectByNum(num int) Object {
	if obj, ok := d.cache[num]; ok {
		return obj
	}
	entry, ok := d.xref[num]
	if !ok || entry.free {
		return nil
	}
	var obj Object
	switch {
	case entry.inObjStm:
		obj = d.objectInStream(entry.objstm, entry.index)
	default:
		obj = d.objectAtOffset(int(entry.offset), num)
	}
	d.cache[num] = obj
	return obj
}

// objectAtOffset 解析 "N G obj <object> endobj"。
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
	// 流对象：stream 关键词后读取数据。
	if kw := p.parseKeyword(); kw == "stream" {
		p.skipEOL()
		dict, _ := obj.(*Dict)
		stm := &Stream{Dict: dict, dataOffset: int64(p.pos)}
		d.fillStreamData(stm)
		return stm
	}
	return obj
}

// objectInStream 从对象流读取内嵌对象。
func (d *Document) objectInStream(objstmNum, index int) Object {
	stmObj := d.objectByNum(objstmNum)
	stm, ok := stmObj.(*Stream)
	if !ok || stm.Data == nil {
		return nil
	}
	n, _ := stm.Dict.Get("N").(Int)
	first, _ := stm.Dict.Get("First").(Int)
	count := int(n)
	if index >= count {
		return nil
	}
	// 对象流头部：count 个 "objnum offset" 对。
	p := &parser{data: stm.Data}
	var offset int64
	for i := 0; i <= index; i++ {
		p.skipSpace()
		if _, err := p.parseNumber(); err != nil {
			return nil
		}
		p.skipSpace()
		v, err := p.parseNumber()
		if err != nil {
			return nil
		}
		if i == index {
			offset = int64(v.(Int))
		}
	}
	inner := &parser{data: stm.Data, pos: int(first) + int(offset)}
	obj, err := inner.parseObject(false)
	if err != nil {
		return nil
	}
	return obj
}

// fillStreamData 读取并解码流数据（Length 允许间接引用）。
func (d *Document) fillStreamData(stm *Stream) {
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
	if length < 0 || stm.dataOffset+length > int64(len(d.data)) {
		// 容错：扫描 endstream。
		idx := bytes.Index(d.data[stm.dataOffset:], []byte("endstream"))
		if idx < 0 {
			return
		}
		end := stm.dataOffset + int64(idx)
		// 去掉尾随 EOL。
		for end > stm.dataOffset && (d.data[end-1] == '\r' || d.data[end-1] == '\n') {
			end--
		}
		length = end - stm.dataOffset
	}
	if length > d.limits.MaxStream || d.read+length > d.limits.MaxTotalData {
		return
	}
	raw := d.data[stm.dataOffset : stm.dataOffset+length]
	stm.Data = decodeFilters(raw, stm.Dict, func(v Object) Object { return d.Resolve(v) })
	d.read += int64(len(stm.Data))
}

// DictNum 按对象号取字典。
func (d *Document) DictNum(num int) *Dict {
	if dict, ok := d.Resolve(d.objectByNum(num)).(*Dict); ok {
		return dict
	}
	return nil
}

// ReadStreamData 导出流读取供页内容收集使用。
func (d *Document) ReadStreamData(stm *Stream) []byte {
	if stm == nil {
		return nil
	}
	if stm.Data == nil && stm.dataOffset >= 0 {
		d.fillStreamData(stm)
	}
	return stm.Data
}

// TrailerGet 返回 trailer 字典键值（诊断辅助，测试用）。
func (d *Document) TrailerGet(name string) Object {
	return d.trailer.Get(name)
}

// XrefCount 返回交叉引用条目数（诊断辅助，测试用）。
func (d *Document) XrefCount() int { return len(d.xref) }

// HasEntry 判断对象号是否在交叉引用表中（诊断辅助，测试用）。
func (d *Document) HasEntry(num int) bool {
	_, ok := d.xref[num]
	return ok
}
