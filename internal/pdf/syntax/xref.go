package syntax

import (
	"bytes"
	"sort"
)

// xrefEntry 为交叉引用条目。
type xrefEntry struct {
	free     bool // f：空闲
	offset   int64
	objstm   int // 对象流对象号（type 2）
	index    int // 对象流内索引
	inObjStm bool
}

// Limits 为解析的资源上限。
type Limits struct {
	MaxObjects   int   // 对象号上限
	MaxStream    int64 // 单流解压字节数上限
	MaxDepth     int   // 间接引用展开深度上限
	MaxTotalData int64 // 全部流解压总量上限
}

// DefaultLimits 返回默认上限。
func DefaultLimits() Limits {
	return Limits{MaxObjects: 1 << 20, MaxStream: 256 << 20, MaxDepth: 128, MaxTotalData: 2 << 30}
}

// findStartXref 从文件尾向前找最后一个 startxref 的偏移。
func findStartXref(data []byte) (int64, error) {
	tail := data
	if len(tail) > 2048 {
		tail = tail[len(tail)-2048:]
	}
	idx := bytes.LastIndex(tail, []byte("startxref"))
	if idx < 0 {
		return 0, errf("未找到 startxref")
	}
	p := &parser{data: tail, pos: idx + len("startxref")}
	p.skipSpace()
	v, err := p.parseNumber()
	if err != nil {
		return 0, errf("startxref 值无效: %w", err)
	}
	return int64(v.(Int)), nil
}

// visitChain 从 startxref 开始沿 /Prev 链解析交叉引用。
// 新段先入表（后写入者不覆盖先写入者），实现增量更新的最新值优先。
func visitChain(doc *Document, data []byte, limits Limits) error {
	offset, err := findStartXref(data)
	if err != nil {
		return err
	}

	visited := map[int64]bool{}
	for {
		if doc.ctx != nil {
			if err := doc.ctx.Err(); err != nil {
				return err
			}
		}
		if offset < 0 || int(offset) >= len(data) || visited[offset] {
			return nil
		}
		visited[offset] = true
		next, err := visitOne(doc, data, limits, offset)
		if err != nil {
			if doc.trailer == nil {
				return err
			}
			return nil // 已有可用 trailer，链条损坏到此为止
		}
		if next < 0 {
			return nil
		}
		offset = next
	}
}

// visitOne 解析单个 xref 段（经典表或 xref stream），返回 /Prev 偏移（-1 为无）。
func visitOne(doc *Document, data []byte, limits Limits, offset int64) (int64, error) {
	p := &parser{data: data, pos: int(offset)}
	p.skipSpace()

	// xref stream：对象头 + 字典 + stream。/Prev 从当前段字典读——
	// 全局 trailer 只保留首段（最新段），读它会让第二段起自环断链。
	save := p.pos
	if n, gen, ok := peekObjHeader(p); ok {
		tr, err := parseXrefStreamBody(doc, data, p, n, gen, limits)
		if err != nil {
			p.pos = save
			return -1, err
		}
		if prev, ok := tr.Get("Prev").(Int); ok {
			return int64(prev), nil
		}
		return -1, nil
	}

	// 经典 xref 表。
	kw := p.parseKeyword()
	if kw != "xref" {
		return -1, errf("startxref 指向非 xref 表")
	}
	var subTrailer *Dict
	for {
		p.skipSpace()
		if p.pos >= len(data) {
			break
		}
		if bytes.HasPrefix(p.data[p.pos:], []byte("trailer")) {
			p.parseKeyword() // trailer
			p.skipSpace()
			t, err := p.parseDict()
			if err != nil {
				return -1, err
			}
			subTrailer = t.(*Dict)
			continue
		}
		_ = doc
		// 子段头两个数字。
		save := p.pos
		firstV, err1 := p.parseNumber()
		if err1 != nil {
			p.pos = save
			break
		}
		countV, err2 := p.parseNumber()
		if err2 != nil {
			p.pos = save
			break
		}
		first := int(firstV.(Int))
		count := int(countV.(Int))
		if count < 0 || count > limits.MaxObjects {
			return -1, errf("xref 子段数量异常: %d", count)
		}
		// 条目按 token 解析（对齐 pdf.js），不定宽 20 字节——线性化
		// 首页表允许短条目，定宽窗口会整体错位。
		for i := 0; i < count; i++ {
			offV, err := p.parseNumber()
			if err != nil {
				return -1, errf("xref 条目偏移无效: %v", err)
			}
			off, ok := offV.(Int)
			if !ok {
				return -1, errf("xref 条目偏移非整数")
			}
			genV, err := p.parseNumber()
			if err != nil {
				return -1, errf("xref 条目代际无效: %v", err)
			}
			if _, ok := genV.(Int); !ok {
				return -1, errf("xref 条目代际非整数")
			}
			p.skipSpace()
			if p.pos >= len(p.data) {
				return -1, errf("xref 条目截断")
			}
			typ := p.data[p.pos]
			p.pos++
			if typ != 'n' && typ != 'f' {
				return -1, errf("xref 条目类型无效: %q", string(typ))
			}
			num := first + i
			if num >= 0 && num < limits.MaxObjects {
				if _, exists := doc.xref[num]; !exists {
					doc.xref[num] = xrefEntry{offset: int64(off), free: typ == 'f'}
				}
			}
		}
	}
	if doc.trailer == nil {
		doc.trailer = subTrailer
	}
	if subTrailer != nil {
		// 混合引用：/XRefStm 指向的 xref stream 并入表。
		if stm, ok := subTrailer.Get("XRefStm").(Int); ok && int64(stm) != offset {
			_, _ = visitOne(doc, data, limits, int64(stm))
		}
		if prev, ok := subTrailer.Get("Prev").(Int); ok {
			return int64(prev), nil
		}
	}
	return -1, nil
}

// trialOffset 校验偏移处是否为 "num gen obj" 对象头（合并修复的
// 覆盖判据：既有条目指向的对象头缺失或号不符时才用扫描条目覆盖）。
func trialOffset(data []byte, offset int64, num int) bool {
	if offset < 0 || offset >= int64(len(data)) {
		return false
	}
	p := &parser{data: data, pos: int(offset)}
	p.skipSpace()
	n, _, ok := peekObjHeader(p)
	return ok && n == num
}

// trialObject 完整试解析：对象头匹配且 body 可解析（对齐 pdf.js
// issue13783 的覆盖前提——候选副本须解析通过才准覆盖既有条目）。
func trialObject(data []byte, offset int64, num int) bool {
	if !trialOffset(data, offset, num) {
		return false
	}
	p := &parser{data: data, pos: int(offset)}
	_, _, _ = peekObjHeader(p)
	_, err := p.parseObject(false)
	return err == nil
}

// scanForRoot 在扫描重建的候选偏移中找文档目录：/Type/Catalog 或含
// /Pages 的字典（trailer 全损时的兜底，pdf.js issue18986 同款）。
// 按对象号升序探测保证确定性。
func scanForRoot(data []byte, limits Limits, repair map[int]xrefEntry) (int, bool) {
	nums := make([]int, 0, len(repair))
	for num := range repair {
		nums = append(nums, num)
	}
	sort.Ints(nums)
	fallback := 0
	for _, num := range nums {
		p := &parser{data: data, pos: int(repair[num].offset)}
		p.skipSpace()
		n, _, ok := peekObjHeader(p)
		if !ok || n != num {
			continue
		}
		obj, err := p.parseObject(false)
		if err != nil {
			continue
		}
		dict, ok := obj.(*Dict)
		if !ok {
			continue
		}
		if nameOf(dict.Get("Type")) == "Catalog" {
			return num, true
		}
		if dict.Get("Pages") != nil && fallback == 0 {
			fallback = num // 含 /Pages 但非 Catalog：次优先
		}
	}
	return fallback, fallback > 0
}

// recoverTrailers 扫描字节流中的 trailer 字典：startxref 指向错误等
// 场景下从字节流回捞（对齐 pdf.js indexObjects 的 trailer 候选）。
// 返回最后一个含 /Root 键的候选，无则 nil。
func recoverTrailers(data []byte) *Dict {
	var lastWithRoot *Dict
	for pos := 0; pos < len(data); {
		idx := bytes.Index(data[pos:], []byte("trailer"))
		if idx < 0 {
			break
		}
		pos += idx + len("trailer")
		p := &parser{data: data, pos: pos}
		p.skipSpace()
		d, err := p.parseDict()
		if err != nil {
			continue
		}
		if dict, ok := d.(*Dict); ok && dict.Has("Root") {
			lastWithRoot = dict
		}
	}
	return lastWithRoot
}

// peekObjHeader 判断当前位置是否为 "N G obj" 对象头，成功则推进 pos。
// 编号为 Real（"12.0 0 obj"）的容错：截断取整（fuzz 2026-12-12 抓到）。
func peekObjHeader(p *parser) (int, int, bool) {
	save := p.pos
	p.skipSpace()
	numV, err1 := p.parseNumber()
	if err1 != nil {
		p.pos = save
		return 0, 0, false
	}
	genV, err2 := p.parseNumber()
	if err2 != nil {
		p.pos = save
		return 0, 0, false
	}
	kw := p.parseKeyword()
	if kw != "obj" {
		p.pos = save
		return 0, 0, false
	}
	return int(toInt(numV)), int(toInt(genV)), true
}

// parseXrefStreamBody 解析 xref stream 对象：字典即 trailer，流数据按
// /W 列宽与 /Index 子段展开为条目。
func parseXrefStreamBody(doc *Document, data []byte, p *parser, num, gen int, limits Limits) (*Dict, error) {
	dictV, err := p.parseDict()
	if err != nil {
		return nil, err
	}
	dict := dictV.(*Dict)
	p.skipSpace()
	if kw := p.parseKeyword(); kw != "stream" {
		return nil, errf("xref stream 缺少 stream 数据")
	}
	p.skipEOL()

	raw := decodeFilters(readRawStreamAt(data, dict, int64(p.pos), limits), dict, nil, limits)
	if raw == nil {
		if doc.trailer == nil {
			doc.trailer = dict
		}
		return dict, nil // 流读不出时至少保留 trailer
	}

	var widths []int
	if w, ok := dict.Get("W").(Array); ok {
		for _, item := range w {
			if n, ok := item.(Int); ok && n >= 0 && n < 16 {
				widths = append(widths, int(n))
			} else {
				widths = append(widths, 0)
			}
		}
	}
	entryLen := 0
	for _, w := range widths {
		entryLen += w
	}

	type span struct{ first, count int }
	var spans []span
	if idx, ok := dict.Get("Index").(Array); ok {
		for i := 0; i+1 < len(idx); i += 2 {
			f, ok1 := idx[i].(Int)
			c, ok2 := idx[i+1].(Int)
			if ok1 && ok2 {
				spans = append(spans, span{int(f), int(c)})
			}
		}
	} else if size, ok := dict.Get("Size").(Int); ok {
		spans = []span{{0, int(size)}}
	}

	pos := 0
	readField := func(width int) int64 {
		var v int64
		for i := 0; i < width && pos < len(raw); i++ {
			v = v<<8 | int64(raw[pos])
			pos++
		}
		return v
	}
	for _, sp := range spans {
		if sp.count < 0 || sp.count > limits.MaxObjects {
			continue
		}
		for i := 0; i < sp.count && pos+entryLen <= len(raw); i++ {
			var fields []int64
			for _, w := range widths {
				fields = append(fields, readField(w))
			}
			if len(fields) == 0 {
				continue
			}
			var e xrefEntry
			switch fields[0] {
			case 0:
				e.free = true
			case 1:
				if len(fields) > 1 {
					e.offset = fields[1]
				}
			case 2:
				if len(fields) < 3 {
					continue
				}
				e.inObjStm = true
				e.objstm = int(fields[1])
				e.index = int(fields[2])
			default:
				continue
			}
			num := sp.first + i
			if num >= 0 && num < limits.MaxObjects {
				if _, exists := doc.xref[num]; !exists {
					doc.xref[num] = e
				}
			}
		}
	}

	if doc.trailer == nil {
		doc.trailer = dict
	}
	return dict, nil
}

// readRawStreamAt 从 offset 起读取流原始字节：/Length（直接值优先），
// 缺失或越界时回退扫描 endstream。
func readRawStreamAt(data []byte, dict *Dict, offset int64, limits Limits) []byte {
	if offset < 0 || offset >= int64(len(data)) {
		return nil
	}
	length := int64(-1)
	if v, ok := dict.Get("Length").(Int); ok {
		length = int64(v)
	}
	if length < 0 || offset+length > int64(len(data)) {
		idx := bytes.Index(data[offset:], []byte("endstream"))
		if idx < 0 {
			return nil
		}
		end := offset + int64(idx)
		for end > offset && (data[end-1] == '\r' || data[end-1] == '\n') {
			end--
		}
		length = int64(end - offset)
	}
	if length > limits.MaxStream {
		return nil
	}
	return data[offset : offset+length]
}

// skipEOL 消费 stream 关键词后的换行。
func (p *parser) skipEOL() {
	if p.pos < len(p.data) && p.data[p.pos] == '\r' {
		p.pos++
	}
	if p.pos < len(p.data) && p.data[p.pos] == '\n' {
		p.pos++
	}
}

// scanRepair 修复模式：扫描全部 "N G obj" 重建对象表。
func scanRepair(data []byte, limits Limits) map[int]xrefEntry {
	table := map[int]xrefEntry{}
	needle := []byte(" obj")
	i := 0
	for i+4 <= len(data) {
		idx := bytes.Index(data[i:], needle)
		if idx < 0 {
			break
		}
		idx += i
		// 从 obj 关键词回溯最近的空白序列之前，尝试解析 "N G"。
		start := idx
		// 跳过 obj 前的空白。
		for start > 0 && (data[start-1] == ' ' || data[start-1] == '\r' || data[start-1] == '\n') {
			start--
		}
		// 回溯两段常规字符（gen 与 num）。
		for seg := 0; seg < 2 && start > 0; seg++ {
			for start > 0 && isRegular(data[start-1]) {
				start--
			}
			for start > 0 && (data[start-1] == ' ' || data[start-1] == '\r' || data[start-1] == '\n') {
				start--
			}
		}
		pp := &parser{data: data, pos: start}
		if n, _, ok := peekObjHeader(pp); ok && n > 0 && n < limits.MaxObjects {
			// 首现优先：坏副本常是后写入的（fuzz 样本实测），合并修复
			// 阶段会以"完整试解析通过"为准决定是否覆盖。
			if _, exists := table[n]; !exists {
				table[n] = xrefEntry{offset: int64(start)}
			}
		}
		i = idx + 4
	}
	return table
}
