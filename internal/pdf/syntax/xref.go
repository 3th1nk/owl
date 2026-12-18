package syntax

import (
	"bytes"
	"sort"
)

// xrefEntry is a cross-reference entry.
type xrefEntry struct {
	free     bool // 'f' entry: free
	offset   int64
	objstm   int // object stream object number (type 2)
	index    int // index within object stream
	inObjStm bool
}

// Limits are parser resource limits.
type Limits struct {
	MaxObjects   int   // max object number
	MaxStream    int64 // max decompressed bytes per stream
	MaxDepth     int   // max indirect reference expansion depth
	MaxTotalData int64 // max total decompressed bytes across all streams
}

// DefaultLimits returns the default limits.
func DefaultLimits() Limits {
	return Limits{MaxObjects: 1 << 20, MaxStream: 256 << 20, MaxDepth: 128, MaxTotalData: 2 << 30}
}

// findStartXref finds the offset of the last startxref from the end of the file.
func findStartXref(data []byte) (int64, error) {
	tail := data
	if len(tail) > 2048 {
		tail = tail[len(tail)-2048:]
	}
	idx := bytes.LastIndex(tail, []byte("startxref"))
	if idx < 0 {
		return 0, errf("startxref not found")
	}
	p := &parser{data: tail, pos: idx + len("startxref")}
	p.skipSpace()
	v, err := p.parseNumber()
	if err != nil {
		return 0, errf("invalid startxref value: %w", err)
	}
	return int64(v.(Int)), nil
}

// visitChain parses cross-references starting at startxref along the /Prev chain.
// New sections are inserted first (later writers do not overwrite earlier ones), so incremental updates take precedence.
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
			return nil // trailer already available; stop at broken chain
		}
		if next < 0 {
			return nil
		}
		offset = next
	}
}

// visitOne parses one xref section (classic table or xref stream) and returns the /Prev offset (-1 if none).
func visitOne(doc *Document, data []byte, limits Limits, offset int64) (int64, error) {
	p := &parser{data: data, pos: int(offset)}
	p.skipSpace()

	// xref stream: object header + dict + stream. /Prev is read from the segment's own dict --
	// the global trailer keeps only the first (newest) segment, reading it would loop from the second segment on.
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

	// Classic xref table.
	kw := p.parseKeyword()
	if kw != "xref" {
		return -1, errf("startxref does not point to an xref table")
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
		// Subsection header: two numbers.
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
			return -1, errf("invalid xref subsection count: %d", count)
		}
		// Entries are parsed as tokens (aligned with pdf.js), not fixed-width 20 bytes --
		// linearized first-page tables allow short entries, and a fixed-width window would misalign everything.
		for i := 0; i < count; i++ {
			offV, err := p.parseNumber()
			if err != nil {
				return -1, errf("invalid xref entry offset: %v", err)
			}
			off, ok := offV.(Int)
			if !ok {
				return -1, errf("xref entry offset is not an integer")
			}
			genV, err := p.parseNumber()
			if err != nil {
				return -1, errf("invalid xref entry generation: %v", err)
			}
			if _, ok := genV.(Int); !ok {
				return -1, errf("xref entry generation is not an integer")
			}
			p.skipSpace()
			if p.pos >= len(p.data) {
				return -1, errf("truncated xref entry")
			}
			typ := p.data[p.pos]
			p.pos++
			if typ != 'n' && typ != 'f' {
				return -1, errf("invalid xref entry type: %q", string(typ))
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
		// Hybrid reference: merge the xref stream pointed to by /XRefStm into the table.
		if stm, ok := subTrailer.Get("XRefStm").(Int); ok && int64(stm) != offset {
			_, _ = visitOne(doc, data, limits, int64(stm))
		}
		if prev, ok := subTrailer.Get("Prev").(Int); ok {
			return int64(prev), nil
		}
	}
	return -1, nil
}

// trialOffset checks whether offset holds a "num gen obj" header (override criterion for merged repair:
// a scanned entry overrides an existing one only when the existing header is missing or has the wrong number).
func trialOffset(data []byte, offset int64, num int) bool {
	if offset < 0 || offset >= int64(len(data)) {
		return false
	}
	p := &parser{data: data, pos: int(offset)}
	p.skipSpace()
	n, _, ok := peekObjHeader(p)
	return ok && n == num
}

// trialObject runs a full trial parse: matching object header and parseable body (aligned with pdf.js
// issue13783 override rule -- a candidate copy must parse before overriding an existing entry).
func trialObject(data []byte, offset int64, num int) bool {
	if !trialOffset(data, offset, num) {
		return false
	}
	p := &parser{data: data, pos: int(offset)}
	_, _, _ = peekObjHeader(p)
	_, err := p.parseObject(false)
	return err == nil
}

// scanForRoot finds the document catalog among scanned candidate offsets: /Type/Catalog or a dict containing
// /Pages (fallback when the trailer is completely lost, same as pdf.js issue18986).
// Probing in ascending object-number order keeps it deterministic.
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
			fallback = num // has /Pages but is not a Catalog: lower priority
		}
	}
	return fallback, fallback > 0
}

// recoverTrailers scans byte-stream trailer dicts, recovering them when startxref is wrong
// (aligned with pdf.js indexObjects trailer candidates).
// Returns the last candidate containing a /Root key, or nil if none.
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

// peekObjHeader checks whether the current position is an "N G obj" header and advances pos on success.
// Tolerates a Real object number ("12.0 0 obj") by truncating to an integer (found by fuzzing 2026-12-12).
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

// parseXrefStreamBody parses an xref stream object: the dict is the trailer, and stream data
// is expanded into entries using /W field widths and /Index subsections.
func parseXrefStreamBody(doc *Document, data []byte, p *parser, num, gen int, limits Limits) (*Dict, error) {
	dictV, err := p.parseDict()
	if err != nil {
		return nil, err
	}
	dict := dictV.(*Dict)
	p.skipSpace()
	if kw := p.parseKeyword(); kw != "stream" {
		return nil, errf("xref stream missing stream data")
	}
	p.skipEOL()

	raw := decodeFilters(readRawStreamAt(data, dict, int64(p.pos), limits), dict, nil, limits)
	if raw == nil {
		if doc.trailer == nil {
			doc.trailer = dict
		}
		return dict, nil // keep at least the trailer when the stream cannot be read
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

// readRawStreamAt reads raw stream bytes from offset using /Length (direct value preferred),
// falling back to scanning for endstream when missing or out of range.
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

// skipEOL consumes the line ending after the stream keyword.
func (p *parser) skipEOL() {
	if p.pos < len(p.data) && p.data[p.pos] == '\r' {
		p.pos++
	}
	if p.pos < len(p.data) && p.data[p.pos] == '\n' {
		p.pos++
	}
}

// scanRepair rebuilds the object table in repair mode by scanning all "N G obj" headers.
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
		// Back up from the obj keyword before the nearest whitespace run to parse "N G".
		start := idx
		// Skip whitespace before obj.
		for start > 0 && (data[start-1] == ' ' || data[start-1] == '\r' || data[start-1] == '\n') {
			start--
		}
		// Back up two regular-character segments (gen and num).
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
			// First occurrence wins: bad copies are usually written later (observed in fuzz samples);
			// the repair merge stage decides overrides based on a full trial parse.
			if _, exists := table[n]; !exists {
				table[n] = xrefEntry{offset: int64(start)}
			}
		}
		i = idx + 4
	}
	return table
}
