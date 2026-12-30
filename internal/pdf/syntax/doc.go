package syntax

import (
	"bytes"
	"context"
	"errors"
	"fmt"
)

// ErrEncrypted indicates an encrypted file was opened without a password.
var ErrEncrypted = errors.New("pdf: encrypted file requires a password")

// Document is an opened PDF document.
type Document struct {
	data        []byte
	xref        map[int]xrefEntry
	trailer     *Dict
	limits      Limits
	cache       map[int]Object
	read        int64
	encrypt     *encryption
	encDictNum  int                 // encryption dictionary object number (skipped when decrypting)
	ctx         context.Context     // time budget (G4); nil means never cancelled
	objstmPairs map[int]map[int]int // ObjStm pair table cache: objstm number -> embedded object number -> in-stream offset
	repairs     []string            // recovery actions taken at open time, for parse diagnostics
}

// Context returns the time budget injected at open time (G4); shared by content-stream
// interpreter checkpoints and the page loop. Always non-nil.
func (d *Document) Context() context.Context { return d.ctx }

// RepairNotes returns the recovery actions taken at open time (empty for a
// file whose cross-reference structures parsed cleanly).
func (d *Document) RepairNotes() []string { return d.repairs }

// Encrypted reports whether the document uses the standard security handler
// (an empty user password still decrypts transparently).
func (d *Document) Encrypted() bool { return d.encrypt != nil }

// Trailer returns the document trailer dictionary (first-wins across the /Prev chain).
func (d *Document) Trailer() *Dict { return d.trailer }

// noteRepair records one recovery action.
func (d *Document) noteRepair(what string) { d.repairs = append(d.repairs, what) }

// Open parses PDF bytes (empty password; when an encrypted file returns ErrEncrypted,
// use OpenWithPassword instead).
func Open(data []byte, limits Limits) (*Document, error) {
	doc, err := OpenWithPassword(data, limits, "")
	if errors.Is(err, ErrWrongPassword) {
		return nil, ErrEncrypted
	}
	return doc, err
}

// OpenWithPassword parses a PDF: derives the key per standard security handler R2-R4
// and decrypts streams and strings. Returns ErrWrongPassword on a wrong password.
// Two-pass parsing: the first pass only gets the trailer and encryption dictionary
// (an encrypted document's xref stream entry data cannot be expanded without a key);
// after establishing encryption state, the second pass parses fully with the key.
func OpenWithPassword(data []byte, limits Limits, password string) (*Document, error) {
	return OpenWithContext(context.Background(), data, limits, password)
}

// OpenWithContext is like OpenWithPassword with a time budget: open-phase checkpoints
// (xref chain traversal, object parsing, repair scan) abort on cancellation/timeout.
func OpenWithContext(ctx context.Context, data []byte, limits Limits, password string) (*Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	doc := &Document{data: data, xref: map[int]xrefEntry{}, limits: limits, cache: map[int]Object{}, ctx: ctx}

	// First pass: parse (with encryption, xref stream entries may be invalid; only the trailer is taken).
	// If the chain does not resolve (wrong startxref, etc.), recover the trailer from the byte stream.
	_ = visitChain(doc, data, limits)
	walked := doc.trailer != nil
	if doc.trailer == nil {
		doc.trailer = recoverTrailers(data)
		if doc.trailer != nil {
			doc.noteRepair("startxref chain failed; trailer recovered by byte scan")
		}
	}
	if doc.trailer != nil && doc.trailer.Has("Encrypt") {
		encRef := doc.trailer.Get("Encrypt")
		if ref, isRef := encRef.(Ref); isRef {
			doc.encDictNum = ref.Num
		}
		if doc.Resolve(encRef) == nil {
			// Encryption dictionary unparseable: chain failed and object table incomplete; rebuild by scanning.
			for num, entry := range scanRepair(data, limits) {
				if _, exists := doc.xref[num]; !exists {
					doc.xref[num] = entry
				}
			}
			doc.cache = map[int]Object{}
			doc.noteRepair("encryption dictionary unresolvable; object table rebuilt by scan")
		}
		encDict, ok := doc.Resolve(encRef).(*Dict)
		if !ok {
			return nil, errf("encryption dictionary unreadable")
		}
		// /CF allows indirect references (valid per spec, e.g. /CF 7 0 R -> /StdCF 8 0 R):
		// resolve one layer of crypt filter dicts in place for cryptFilterFor lookups.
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
			// Second pass: full parse with the key (first-wins rules require starting over).
			doc.xref = map[int]xrefEntry{}
			doc.cache = map[int]Object{}
			doc.trailer = nil
			_ = visitChain(doc, data, limits)
			if doc.trailer == nil {
				doc.trailer = NewDict()
			}
		} else {
			// Chain did not resolve (repair-mode entries): keep repaired entries and the recovered
			// trailer; only clear the cache so objects are re-read with decryption state.
			doc.cache = map[int]Object{}
		}
	}

	if doc.trailer == nil {
		// Both passes failed and no encryption: repair mode.
		doc.trailer = recoverTrailers(data)
		doc.xref = scanRepair(data, limits)
		if len(doc.xref) == 0 {
			return nil, errf("cross-reference parsing failed and repair found no objects")
		}
		doc.noteRepair("cross-reference missing; object table rebuilt by scan")
		if doc.trailer == nil {
			doc.trailer = NewDict()
		}
	}

	// Merge repair (tolerates linearized entry misalignment and corrupted entries): when object
	// table coverage is low (below 90% of /Size) or the Root -> Pages chain is unreachable,
	// fill missing entries from the scan rebuild; overwrite existing entries when trial parsing
	// at their offset fails (missing object header or wrong number) and the candidate fully
	// parses -- aligning with pdf.js issue13783's trial-parse overwrite semantics; type-2
	// (object stream) entries are unaffected. Clear the cache so repaired entries are re-parsed.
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
				// Overwrite only when the candidate fully parses (pdf.js issue13783); a later copy in
				// physical order is a newer incremental-update write and also wins when the existing
				// entry parses but has wrong content (e.g. entry lands in another object) (PDFBOX-4352-0).
				doc.xref[num] = entry
				merged++
			}
		}
		if merged > 0 {
			doc.cache = map[int]Object{}
			doc.noteRepair(fmt.Sprintf("object table merged %d scanned entries", merged))
		}
		// Fallback (same as pdf.js issue18986): if the document catalog is still unusable
		// after recovery and merge repair (missing, or Root points to a non-Catalog), scan
		// objects for /Type/Catalog or a dict containing /Pages and synthesize a /Root-only trailer.
		if !pagesReachable(doc) {
			if rootNum, ok := scanForRoot(data, limits, repair); ok {
				doc.trailer = NewDict()
				doc.trailer.Set("Root", Ref{Num: rootNum})
				doc.cache = map[int]Object{}
				doc.noteRepair("document catalog recovered by object scan")
			}
		}
		// Fallback: if Root -> Pages is still unreachable, an object stream's own pair table is
		// the authoritative directory for its objects -- reload tables to overwrite corrupted/missing
		// type-2 entries (bug1978317: entry points to the wrong object; issue22370: /Index coverage gap).
		if !pagesReachable(doc) {
			if n := doc.reloadObjstmTables(); n > 0 {
				doc.cache = map[int]Object{}
				doc.noteRepair(fmt.Sprintf("object-stream pair tables reloaded (%d streams)", n))
			}
		}
	}
	return doc, nil
}

// pagesReachable checks whether the Root -> Pages reference chain resolves (aligning with
// pdf.js parse recovery trigger semantics: root instanceof Dict && root.get("Pages") instanceof Dict).
func pagesReachable(doc *Document) bool {
	root := doc.Root()
	if root == nil {
		return false
	}
	_, ok := doc.Resolve(root.Get("Pages")).(*Dict)
	return ok
}

// reloadObjstmTables rebuilds type-2 entries for an object stream's embedded objects
// from its own pair table (in recovery mode the ObjStm table is authoritative and
// overwrites any existing entry). Returns the number of reloaded entries. Note: only
// after parsing the dict and checking /Type/ObjStm does it read the stream -- going
// through objectByNum would decode every large content stream too (a 65564-entry
// document measured 30s+ timeout).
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

// Root returns the document catalog (trailer /Root).
func (d *Document) Root() *Dict {
	v := d.Resolve(d.trailer.Get("Root"))
	if dict, ok := v.(*Dict); ok {
		return dict
	}
	return nil
}

// Resolve recursively resolves indirect references and returns the final object (with a depth cap).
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

// objectByNum resolves an indirect object by object number; results are cached.
// objstmDepth tracks object-stream indirection depth (levels of type-2 entries pointing
// to another type-2 object) to prevent recursion cycles.
func (d *Document) objectByNum(num int) Object {
	return d.objectByNumDepth(num, 0)
}

func (d *Document) objectByNumDepth(num, objstmDepth int) Object {
	if obj, ok := d.cache[num]; ok {
		return obj
	}
	if d.ctx != nil {
		if err := d.ctx.Err(); err != nil {
			return nil // time budget exhausted: degrade object to missing; page-loop checkpoints will abort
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

// objectAtOffset parses "N G obj <object> endobj"; stream objects read data, and
// strings are decrypted with StrF (the encryption dictionary itself is skipped).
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
	// String decryption (objects inside object streams do not go through this path).
	obj = d.decryptStrings(obj, expectNum, 0)
	return obj
}

// objectInStream reads an embedded object from an object stream (strings inside object
// streams are not encrypted). The pair table is lazily parsed once per ObjStm and cached --
// repeated O(index) scans accumulate quadratically when high object numbers are parsed
// multiple times (bug1978317 measured 26s -> milliseconds). objstmDepth prevents cycles:
// if a type-2 entry points to an object number that is itself type-2, expansion is
// unbounded (crash risk); legal files have depth 1.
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

// objstmPairTable parses the ObjStm header pair table, storing in-stream offsets keyed by
// **position index** (a type-2 entry's index is a position, not an object number), cached
// per stream. Returns the parsed prefix if the table is corrupt.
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
		if _, err := p.parseNumber(); err != nil { // object number (consume only)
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

// atStreamEnd reports whether "endstream" immediately follows position p (the declared
// end of stream data) after skipping EOLs.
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

// fillStreamData reads, decrypts and decodes stream data (Length may be an indirect reference).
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
		// Tolerant: Length missing/non-positive (some generators write 0), out of bounds, or the
		// declared position is not endstream (issue6069 /Length truncated mid-string) --
		// recover by scanning for endstream, matching qpdf/GS repair behavior.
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
	// Decrypt first (ciphertext -> plaintext -> filters); xref streams and metadata streams
	// participate too. Streams whose /Filter contains /Crypt do not use the document-default
	// StmF; they pick a crypt filter by their /DecodeParms /Name (default Identity).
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

// decryptStrings recursively decrypts strings in an object tree (StrF crypt filter).
// The encryption dictionary object itself is skipped (/O /U are raw ciphertext values).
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

// DictNum gets a dictionary by object number.
func (d *Document) DictNum(num int) *Dict {
	if dict, ok := d.Resolve(d.objectByNum(num)).(*Dict); ok {
		return dict
	}
	return nil
}

// ReadStreamData returns decoded stream data (lazily triggers fill).
func (d *Document) ReadStreamData(stm *Stream) []byte {
	if stm == nil {
		return nil
	}
	if stm.Data == nil && stm.dataOffset >= 0 {
		d.fillStreamData(stm, 0, 0)
	}
	return stm.Data
}
