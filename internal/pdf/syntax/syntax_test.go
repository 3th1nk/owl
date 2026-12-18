package syntax

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
)

// pdfBuilder dynamically constructs minimal PDF byte streams (classic xref table).
type pdfBuilder struct {
	objects map[int]string // object number -> full "N 0 obj ... endobj" text
	rootNum int
}

func newPDFBuilder(rootNum int) *pdfBuilder {
	return &pdfBuilder{objects: map[int]string{}, rootNum: rootNum}
}

// add registers an object body (auto-wrapped with "N 0 obj/endobj" when omitted).
func (b *pdfBuilder) add(num int, body string) *pdfBuilder {
	b.objects[num] = fmt.Sprintf("%d 0 obj\n%s\nendobj", num, body)
	return b
}

// addStream registers a stream object.
func (b *pdfBuilder) addStream(num int, dict string, data []byte) *pdfBuilder {
	b.objects[num] = fmt.Sprintf("%d 0 obj\n%s\nstream\n%s\nendstream\nendobj", num, dict, data)
	return b
}

// build produces complete PDF bytes: header, object bodies, xref table, trailer, startxref.
func (b *pdfBuilder) build() []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")

	// Output in object-number order.
	nums := make([]int, 0, len(b.objects))
	maxNum := 0
	for n := range b.objects {
		nums = append(nums, n)
		if n > maxNum {
			maxNum = n
		}
	}
	for i := 0; i < len(nums); i++ {
		for j := i + 1; j < len(nums); j++ {
			if nums[j] < nums[i] {
				nums[i], nums[j] = nums[j], nums[i]
			}
		}
	}

	offsets := map[int]int{}
	for _, n := range nums {
		offsets[n] = buf.Len()
		buf.WriteString(b.objects[n])
		buf.WriteString("\n")
	}

	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", maxNum+1)
	fmt.Fprintf(&buf, "0000000000 65535 f\r\n")
	for n := 1; n <= maxNum; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			fmt.Fprintf(&buf, "0000000000 65535 f\r\n")
		}
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", maxNum+1, b.rootNum, xrefPos)
	return buf.Bytes()
}

func TestParseObjects(t *testing.T) {
	p := &parser{data: []byte(`[42 -7 3.14 (str\)ing) <48656C6C6F> /Name#20X << /A 1 /B (x) >> true null]`)}
	v, err := p.parseObject(false)
	if err != nil {
		t.Fatalf("parseObject: %v", err)
	}
	arr := v.(Array)
	if len(arr) != 9 {
		t.Fatalf("array length = %d, want 9", len(arr))
	}
	if arr[0].(Int) != 42 || arr[1].(Int) != -7 || arr[2].(Real) != 3.14 {
		t.Errorf("numeric parse mismatch: %v %v %v", arr[0], arr[1], arr[2])
	}
	if string(arr[3].(String)) != "str)ing" {
		t.Errorf("escaped paren = %q", arr[3])
	}
	if string(arr[4].(String)) != "Hello" {
		t.Errorf("hex string = %q", arr[4])
	}
	if arr[5].(Name) != "Name X" {
		t.Errorf("name escape = %q", arr[5])
	}
	dict := arr[6].(*Dict)
	if dict.Get("A").(Int) != 1 {
		t.Errorf("dict value mismatch")
	}
	if arr[7] != true || arr[8] != nil {
		t.Errorf("bool and null mismatch: %v %v", arr[7], arr[8])
	}
}

func TestOpenClassicXref(t *testing.T) {
	data := newPDFBuilder(1).
		add(1, `<< /Type /Catalog /Pages 2 0 R >>`).
		add(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`).
		add(3, `<< /Type /Page /Parent 2 0 R >>`).
		build()

	doc, err := Open(data, DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	root := doc.Root()
	if nameOf(root.Get("Type")) != "Catalog" {
		t.Errorf("Root /Type = %v", root.Get("Type"))
	}
	pages := doc.Resolve(root.Get("Pages")).(*Dict)
	if nameOf(pages.Get("Type")) != "Pages" {
		t.Errorf("Pages resolution failed")
	}
	kids := doc.Resolve(pages.Get("Kids")).(Array)
	if nameOf(doc.Resolve(kids[0]).(*Dict).Get("Type")) != "Page" {
		t.Errorf("Kids[0] resolution failed")
	}
}

func TestOpenXrefStream(t *testing.T) {
	catalog := "1 0 obj\n<< /Type /Catalog /Pages 3 0 R >>\nendobj\n"
	pageTree := "3 0 obj\n<< /Type /Pages /Kids [] /Count 0 >>\nendobj\n"

	// Entries /W [1 4 2]: type, offset (4 bytes), field3 (2 bytes).
	var raw []byte
	appendEntry := func(typ byte, f2 int64) {
		raw = append(raw, typ)
		for shift := 24; shift >= 0; shift -= 8 {
			raw = append(raw, byte(f2>>shift))
		}
		raw = append(raw, 0, 0)
	}
	appendEntry(0, 0)

	var pre bytes.Buffer
	pre.WriteString("%PDF-1.7\n")
	appendEntry(1, int64(pre.Len()))
	pre.WriteString(catalog)
	appendEntry(1, int64(pre.Len()))
	pre.WriteString(pageTree)
	appendEntry(1, int64(pre.Len()))
	offXref := pre.Len()

	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write(raw)
	zw.Close()

	var final bytes.Buffer
	final.Write(pre.Bytes())
	fmt.Fprintf(&final, "2 0 obj\n<< /Type /XRef /W [1 4 2] /Index [0 4] /Root 1 0 R /Size 4 /Filter /FlateDecode /Length %d >>\nstream\n", comp.Len())
	final.Write(comp.Bytes())
	final.WriteString("\nendstream\nendobj\nstartxref\n")
	fmt.Fprintf(&final, "%d\n%%%%EOF\n", offXref)

	doc, err := Open(final.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open xref stream: %v", err)
	}
	root := doc.Root()
	if nameOf(root.Get("Type")) != "Catalog" {
		t.Errorf("Root resolution failed under xref stream: %v", root.Get("Type"))
	}
}

func TestIncrementalUpdate(t *testing.T) {
	// v1 defines object 1 as (A); the incremental update changes object 1 to
	// (B): new xref section + /Prev points back to the old section.
	var full bytes.Buffer
	full.WriteString("%PDF-1.7\n")
	off1 := full.Len()
	full.WriteString("1 0 obj\n(A)\nendobj\n")
	xref1 := full.Len()
	full.WriteString("xref\n0 2\n0000000000 65535 f\r\n")
	fmt.Fprintf(&full, "%010d 00000 n\r\n", off1)
	full.WriteString("trailer\n<< /Size 2 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&full, "%d\n%%%%EOF\n", xref1)
	// Incremental section: new object 1 and new xref.
	off2 := full.Len()
	full.WriteString("1 0 obj\n(B)\nendobj\n")
	xref2 := full.Len()
	full.WriteString("xref\n0 2\n0000000000 65535 f\r\n")
	fmt.Fprintf(&full, "%010d 00000 n\r\n", off2)
	fmt.Fprintf(&full, "trailer\n<< /Size 2 /Root 1 0 R /Prev %d >>\nstartxref\n%d\n%%%%EOF\n", xref1, xref2)

	doc, err := Open(full.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open incremental: %v", err)
	}
	// Latest value should be B (new section wins; old section does not overwrite).
	obj := doc.objectByNum(1)
	if s, ok := obj.(String); !ok || string(s) != "B" {
		t.Errorf("value after incremental update = %v, want (B)", obj)
	}
}

func TestRepairMode(t *testing.T) {
	data := newPDFBuilder(1).
		add(1, `<< /Type /Catalog >>`).
		add(5, `<< /Type /Pages >>`).
		build()
	// Break the startxref pointer (points to 0, not an xref).
	idx := bytes.LastIndex(data, []byte("startxref"))
	copy(data[idx+len("startxref")+1:], "0000000000")

	doc, err := Open(data, DefaultLimits())
	if err != nil {
		t.Fatalf("Open repair: %v", err)
	}
	if doc.objectByNum(1) == nil || doc.objectByNum(5) == nil {
		t.Error("repair mode should recover objects 1 and 5")
	}
}

func TestEncryptDetection(t *testing.T) {
	// Dangling /Encrypt (dictionary object missing): returns an error (any type; corrupt file).
	var broken bytes.Buffer
	broken.WriteString("%PDF-1.7\n")
	xref := broken.Len()
	broken.WriteString("xref\n0 1\n0000000000 65535 f\r\n")
	broken.WriteString("trailer\n<< /Size 1 /Encrypt 9 0 R /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&broken, "%d\n%%%%EOF\n", xref)
	if _, err := Open(broken.Bytes(), DefaultLimits()); err == nil {
		t.Error("dangling encrypt dictionary should return error")
	}

	// Complete encryption dict (R2 fake O/U): empty password returns ErrEncrypted.
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	off := buf.Len()
	buf.WriteString("9 0 obj\n<< /Filter /Standard /V 2 /R 2 /P -1 /O <")
	buf.WriteString(strings.Repeat("41", 32))
	buf.WriteString("> /U <")
	buf.WriteString(strings.Repeat("42", 32))
	buf.WriteString("> >>\nendobj\n")
	xref = buf.Len()
	buf.WriteString("xref\n0 10\n0000000000 65535 f\r\n")
	for i := 1; i <= 8; i++ {
		buf.WriteString("0000000000 65535 f\r\n")
	}
	fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
	buf.WriteString("trailer\n<< /Size 10 /Encrypt 9 0 R /Root 1 0 R /ID [<6964313233343> <6964313233343>] >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	if _, err := Open(buf.Bytes(), DefaultLimits()); err != ErrEncrypted {
		t.Errorf("encrypted file (empty password) should return ErrEncrypted, got %v", err)
	}
	if _, err := OpenWithPassword(buf.Bytes(), DefaultLimits(), "wrongpw"); err != ErrWrongPassword {
		t.Errorf("wrong password should return ErrWrongPassword, got %v", err)
	}
}

func TestFilters(t *testing.T) {
	// ASCIIHex.
	dict := NewDict()
	dict.Set("Filter", Name("ASCIIHexDecode"))
	if got := decodeFilters([]byte("48656C6C6F>"), dict, nil, DefaultLimits()); string(got) != "Hello" {
		t.Errorf("ASCIIHex = %q", got)
	}
	// Flate.
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte("flate content"))
	zw.Close()
	dict2 := NewDict()
	dict2.Set("Filter", Name("FlateDecode"))
	if got := decodeFilters(comp.Bytes(), dict2, nil, DefaultLimits()); string(got) != "flate content" {
		t.Errorf("Flate = %q", got)
	}
}

// TestEncryptedRealCorpus end-to-end verifies a real encrypted sample
// (crypt_filters.pdf, empty password, stream AESV2 + string RC4-128 dual
// paths). The sample is in /tmp and not checked in.
func TestEncryptedRealCorpus(t *testing.T) {
	data, err := os.ReadFile("/tmp/pdf-corpus/crypt_filters.pdf")
	if err != nil {
		t.Skip("sample unavailable")
	}
	// Empty password: Open should succeed directly (a common form for encrypted PDFs).
	doc, oerr := OpenWithPassword(data, DefaultLimits(), "")
	if oerr != nil {
		t.Fatalf("empty password decryption failed: %v", oerr)
	}
	root := doc.Root()
	if root == nil || nameOf(root.Get("Type")) != "Catalog" {
		t.Fatalf("Root mismatch after decryption: %v", root)
	}
	// Page object -> /Annots -> widget /T and /V are encrypted strings (RC4-128).
	pagesDict, ok := doc.Resolve(root.Get("Pages")).(*Dict)
	if !ok {
		t.Fatalf("Pages resolution failed: %T", doc.Resolve(root.Get("Pages")))
	}
	kids, _ := doc.Resolve(pagesDict.Get("Kids")).(Array)
	if len(kids) == 0 {
		t.Fatal("no pages")
	}
	pageDict, _ := doc.Resolve(kids[0]).(*Dict)
	annots, ok := doc.Resolve(pageDict.Get("Annots")).(Array)
	if !ok || len(annots) == 0 {
		t.Fatal("annotation array missing")
	}
	ann, ok := doc.Resolve(annots[0]).(*Dict)
	if !ok {
		t.Fatal("annotation object unreadable")
	}
	// Title string should decrypt to readable ASCII (observed "field"/"Field value: ...").
	title := string(bytesOf(ann.Get("T")))
	if title == "" || strings.ContainsRune(title, '\uFFFD') {
		t.Errorf("title decryption mismatch: %q", title)
	}
	t.Logf("widget title=%q value=%q", title, string(bytesOf(ann.Get("V"))))
}

func TestLZWDecode(t *testing.T) {
	// Construct a canonical LZW stream: string "ABRA" (re-encoded from
	// Wikipedia's GIF LZW variant vector -- here a self-consistent round-trip:
	// hand-write a code stream first).
	// Minimal encoding of "AB": Clear(256), 65, 66, EOD(257), 9-bit codes.
	// Pack three 9-bit codes: expanded by hand.
	codes := []int{256, 65, 66, 257}
	bits := 0
	var acc int
	var out2 []byte
	for _, c := range codes {
		acc = acc<<9 | c
		bits += 9
		for bits >= 8 {
			bits -= 8
			out2 = append(out2, byte(acc>>bits))
			acc &= (1 << bits) - 1
		}
	}
	if bits > 0 {
		out2 = append(out2, byte(acc<<(8-bits)))
	}
	raw := out2
	t.Logf("packed=%x", raw)
	if got := lzwDecode(raw, true, 1<<20); string(got) != "AB" {
		t.Errorf("LZW = %q, want AB", got)
	}
	// Quick RunLength and ASCII85 checks: literal length 0 copies the following 1 byte.
	if got := runLengthDecode([]byte{0, 'x', 0xFE, 'y', 128}, 1<<20); string(got) != "x"+strings.Repeat("y", 3) {
		t.Errorf("RunLength = %q", got)
	}
	if got := ascii85Decode([]byte("87cUR@~")); string(got) != "Hell" {
		t.Errorf("ASCII85 = %q, want Hell", got)
	}
}

// TestEncryptedR6Corpus end-to-end verifies an R6 (AES-256) sample
// (empty_protected.pdf, empty password, pdf.js corpus). The sample is in /tmp
// and not checked in.
func TestEncryptedR6Corpus(t *testing.T) {
	data, err := os.ReadFile("/tmp/pdf-corpus/empty_protected.pdf")
	if err != nil {
		t.Skip("sample unavailable")
	}
	doc, oerr := OpenWithPassword(data, DefaultLimits(), "")
	if oerr != nil {
		t.Fatalf("R6 empty password decryption failed: %v", oerr)
	}
	root := doc.Root()
	if root == nil {
		t.Fatal("Root missing")
	}
	// Pages live in an AESV3-encrypted ObjStm (type-2 entry), locking the R6 stream decryption path.
	pages, ok := doc.Resolve(root.Get("Pages")).(*Dict)
	if !ok {
		t.Fatalf("Pages resolution failed: %T", doc.Resolve(root.Get("Pages")))
	}
	kids, _ := doc.Resolve(pages.Get("Kids")).(Array)
	if len(kids) == 0 {
		t.Fatal("no pages")
	}
	if _, werr := OpenWithPassword(data, DefaultLimits(), "wrongpw"); werr != ErrWrongPassword {
		t.Errorf("wrong password should return ErrWrongPassword, got %v", werr)
	}
}

// TestEncryptedAttachmentCorpus end-to-end verifies a sample with a wrong
// startxref value (encrypted-attachment.pdf, writer defect: value off by 19
// bytes) -- repair mode must recover the trailer from the byte stream to find
// /Root. Sample password is "000000" (confirmed by pdf.js issue #20139); the
// main document is plaintext and attachment streams are encrypted. The sample
// is in /tmp and not checked in.
func TestEncryptedAttachmentCorpus(t *testing.T) {
	data, err := os.ReadFile("/tmp/pdf-corpus/encrypted-attachment.pdf")
	if err != nil {
		t.Skip("sample unavailable")
	}
	if _, werr := OpenWithPassword(data, DefaultLimits(), ""); werr != ErrWrongPassword {
		t.Errorf("empty password should return ErrWrongPassword, got %v", werr)
	}
	doc, oerr := OpenWithPassword(data, DefaultLimits(), "000000")
	if oerr != nil {
		t.Fatalf("R6 password decryption failed: %v", oerr)
	}
	root := doc.Root()
	if root == nil || nameOf(root.Get("Type")) != "Catalog" {
		t.Fatalf("Root mismatch after recovery: %v", root)
	}
	if _, ok := doc.Resolve(root.Get("Pages")).(*Dict); !ok {
		t.Fatalf("Pages resolution failed: %T", doc.Resolve(root.Get("Pages")))
	}
}

// TestLinearizedCorpus end-to-end verifies a linearized sample
// (annotation-text-widget.pdf; original linearized file + incremental update,
// three xref stream sections total; the /Prev chain must be walked fully).
// The sample is in /tmp and not checked in.
func TestLinearizedCorpus(t *testing.T) {
	data, err := os.ReadFile("/tmp/pdf-corpus/annotation-text-widget.pdf")
	if err != nil {
		t.Skip("sample unavailable")
	}
	doc, oerr := OpenWithPassword(data, DefaultLimits(), "")
	if oerr != nil {
		t.Fatalf("linearized sample parse failed: %v", oerr)
	}
	root := doc.Root()
	if root == nil {
		t.Fatal("Root missing")
	}
	pagesDict, ok := doc.Resolve(root.Get("Pages")).(*Dict)
	if !ok {
		t.Fatalf("Pages resolution failed: %T", doc.Resolve(root.Get("Pages")))
	}
	kids, ok := doc.Resolve(pagesDict.Get("Kids")).(Array)
	if !ok || len(kids) == 0 {
		t.Fatal("no pages")
	}

}

func TestXrefStreamPrevChain(t *testing.T) {
	// Three xref stream chain: C (newest, holds Root) -> B -> A (oldest,
	// holds the Pages object). The second section's /Prev must come from its
	// own dict, not the global trailer; otherwise the chain self-loops at B,
	// A is never visited, and Pages cannot be resolved.
	var buf bytes.Buffer
	mark := func() int { return buf.Len() }
	obj := func(num int, body string) {
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	// Entries: W[1 2 1] (type + 2-byte offset + 1-byte placeholder).
	entries := func(target int) []byte {
		return []byte{1, byte(target >> 8), byte(target), 0}
	}
	xrefStream := func(num int, extra string, data []byte) int {
		o := mark()
		fmt.Fprintf(&buf, "%d 0 obj\n<</Type/XRef/Size 4/W[1 2 1]%s/Length %d>>\nstream\n", num, extra, len(data))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
		return o
	}

	o1 := mark()
	obj(1, "<</Type/Pages/Kids[2 0 R]/Count 1>>")
	o2 := mark()
	obj(2, "<</Type/Page/Parent 1 0 R>>")
	o3 := mark()
	obj(3, "<</Type/Catalog/Pages 1 0 R>>")
	a := xrefStream(10, fmt.Sprintf("/Index[1 1]/Root 3 0 R"), entries(o1))
	b := xrefStream(11, fmt.Sprintf("/Index[2 1]/Prev %d", a), entries(o2))
	c := xrefStream(12, fmt.Sprintf("/Index[3 1]/Root 3 0 R/Prev %d", b), entries(o3))
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", c)

	doc, err := Open(buf.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	root := doc.Root()
	if root == nil {
		t.Fatal("Root missing")
	}
	pages, ok := doc.Resolve(root.Get("Pages")).(*Dict)
	if !ok {
		t.Fatalf("Pages unresolved (three-section /Prev chain broken): %T", doc.Resolve(root.Get("Pages")))
	}
	if nameOf(pages.Get("Type")) != "Pages" {
		t.Errorf("Pages /Type = %v", pages.Get("Type"))
	}
}

func TestClassicShortEntries(t *testing.T) {
	// Classic table with short entries (truncated linearized entries / MuPDF's
	// "19-byte entry" case): tokenized parsing must not misalign its window
	// because an entry is shorter than 20 bytes.
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	o1 := buf.Len()
	fmt.Fprintf(&buf, "1 0 obj\n<</Type/Pages/Kids[]/Count 0>>\nendobj\n")
	o2 := buf.Len()
	fmt.Fprintf(&buf, "2 0 obj\n<</Type/Catalog/Pages 1 0 R>>\nendobj\n")
	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 3\n")
	fmt.Fprintf(&buf, "0000000000 65535 f \n") // standard 20-byte free entry
	fmt.Fprintf(&buf, "%d 0 n\n", o1)          // short entry
	fmt.Fprintf(&buf, "%d 00000 n\n", o2)      // short entry
	fmt.Fprintf(&buf, "trailer\n<</Size 3/Root 2 0 R>>\nstartxref\n%d\n%%%%EOF\n", xrefPos)

	doc, err := Open(buf.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if e := doc.xref[0]; !e.free {
		t.Errorf("entry 0 should be free: %+v", e)
	}
	if e := doc.xref[1]; e.free || e.offset != int64(o1) {
		t.Errorf("entry 1 = %+v, want offset %d", e, o1)
	}
	if e := doc.xref[2]; e.free || e.offset != int64(o2) {
		t.Errorf("entry 2 = %+v, want offset %d", e, o2)
	}
}

func TestStartXrefOffsetWrong(t *testing.T) {
	// startxref points to the wrong position (writer defect, e.g.
	// encrypted-attachment off by 19 bytes): when the chain fails, recover the
	// trailer to find /Root.
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	o1 := buf.Len()
	fmt.Fprintf(&buf, "1 0 obj\n<</Type/Pages/Kids[]/Count 0>>\nendobj\n")
	o2 := buf.Len()
	fmt.Fprintf(&buf, "2 0 obj\n<</Type/Catalog/Pages 1 0 R>>\nendobj\n")
	fmt.Fprintf(&buf, "xref\n0 3\n0000000000 65535 f \n%010d 00000 n\r\n%010d 00000 n\r\n", o1, o2)
	fmt.Fprintf(&buf, "trailer\n<</Size 3/Root 2 0 R>>\n")
	wrong := buf.Len() + 7 // deliberately point to a wrong position inside the xref table
	fmt.Fprintf(&buf, "startxref\n%d\n%%%%EOF\n", wrong)

	doc, err := Open(buf.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	root := doc.Root()
	if root == nil || nameOf(root.Get("Type")) != "Catalog" {
		t.Fatalf("Root mismatch after recovery: %v", root)
	}
	if _, ok := doc.Resolve(root.Get("Pages")).(*Dict); !ok {
		t.Fatalf("Pages resolution failed: %T", doc.Resolve(root.Get("Pages")))
	}
}

func TestParseObjectDeepNesting(t *testing.T) {
	// Deep nesting `[[[[...` (300 levels > maxParseDepth): error instead of stack overflow.
	p := &parser{data: []byte(strings.Repeat("[", 300) + strings.Repeat("]", 300))}
	if _, err := p.parseObject(false); err == nil {
		t.Fatal("deep nesting should return error")
	}
}

func TestMergeRepairOverwritesBrokenEntry(t *testing.T) {
	// Corrupt entry (Pages entry offset points to the wrong position) but
	// intact object body: merge repair overwrites the bad entry with a fully
	// parseable candidate, recovering Root -> Pages.
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	o1 := buf.Len()
	fmt.Fprintf(&buf, "1 0 obj\n<</Type/Pages/Kids[3 0 R]/Count 1>>\nendobj\n")
	o2 := buf.Len()
	fmt.Fprintf(&buf, "2 0 obj\n<</Type/Catalog/Pages 1 0 R>>\nendobj\n")
	o3 := buf.Len()
	fmt.Fprintf(&buf, "3 0 obj\n<</Type/Page/Parent 1 0 R>>\nendobj\n")
	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 4\n0000000000 65535 f \n")
	fmt.Fprintf(&buf, "%010d 00000 n\r\n", o1+3) // deliberately off by 3 bytes
	fmt.Fprintf(&buf, "%010d 00000 n\r\n", o2)
	fmt.Fprintf(&buf, "%010d 00000 n\r\n", o3)
	fmt.Fprintf(&buf, "trailer\n<</Size 4/Root 2 0 R>>\nstartxref\n%d\n%%%%EOF\n", xrefPos)

	doc, err := Open(buf.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	pages, ok := doc.Resolve(doc.Root().Get("Pages")).(*Dict)
	if !ok {
		t.Fatalf("bad entry was not fixed by scan overwrite: %T", doc.Resolve(doc.Root().Get("Pages")))
	}
	if nameOf(pages.Get("Type")) != "Pages" {
		t.Errorf("Pages /Type = %v", pages.Get("Type"))
	}
}

func TestScanForRootFallback(t *testing.T) {
	// Trailer lacks /Root (total loss): scan objects of /Type/Catalog to synthesize a fallback trailer.
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	buf.WriteString("1 0 obj\n<</Type/Pages/Kids[3 0 R]/Count 1>>\nendobj\n")
	buf.WriteString("2 0 obj\n<</Type/Catalog/Pages 1 0 R>>\nendobj\n")
	buf.WriteString("3 0 obj\n<</Type/Page/Parent 1 0 R>>\nendobj\n")
	xrefPos := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 4\n0000000000 65535 f \n%010d 00000 n\r\n%010d 00000 n\r\n%010d 00000 n\r\n", 9, 62, 111)
	fmt.Fprintf(&buf, "trailer\n<</Size 4>>\nstartxref\n%d\n%%%%EOF\n", xrefPos)

	doc, err := Open(buf.Bytes(), DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if nameOf(doc.Root().Get("Type")) != "Catalog" {
		t.Fatalf("scan fallback did not recover Catalog: %v", doc.Root().Get("Type"))
	}
}

func TestObjstmTableReload(t *testing.T) {
	// type-2 entries missing (xref covers only some objects), Pages hidden in
	// an ObjStm: the recovery path rebuilds entries from the ObjStm's own pair
	// table. Constructed via xref stream expansion, reusing buildXrefStreamPDF
	// to assemble the ObjStm object.
	data := buildObjstmPDF(t)
	doc, err := Open(data, DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if nameOf(doc.Root().Get("Type")) != "Catalog" {
		t.Fatalf("Root mismatch: %v", doc.Root().Get("Type"))
	}
	pages, ok := doc.Resolve(doc.Root().Get("Pages")).(*Dict)
	if !ok || nameOf(pages.Get("Type")) != "Pages" {
		t.Fatalf("ObjStm table reload did not recover Pages: %T", doc.Resolve(doc.Root().Get("Pages")))
	}
}

// buildObjstmPDF builds a sample with plaintext Catalog + Pages hidden in an
// ObjStm, broken startxref, and no /Root in the trailer
// (issue22370/bug1978317 combined form).
func buildObjstmPDF(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	obj := func(num int, body string) {
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	obj(1, "<</Type/Catalog/Pages 2 0 R>>")
	// ObjStm (object 5): pair table "2 0" (object 2, offset 0 in stream);
	// First points to the first embedded object.
	stm := "2 0\n<</Type/Pages/Kids[]/Count 0>>"
	fmt.Fprintf(&buf, "5 0 obj\n<</Type/ObjStm/N 1/First 4/Length %d>>\nstream\n", len(stm))
	buf.WriteString(stm)
	buf.WriteString("\nendstream\nendobj\n")
	fmt.Fprintf(&buf, "trailer\n<</Size 6>>\n")
	return buf.Bytes()
}

func TestHashAES256R5(t *testing.T) {
	// R5 = single SHA-256(password+salt+udata) truncated to 32 bytes (pypdf
	// AlgV5 / qpdf / pdf.js PDF17 all agree, verified 2026-12-11).
	pw, salt := []byte("pässwört"), []byte{1, 2, 3, 4, 5, 6, 7, 8}
	sum := sha256.Sum256(append(append(append([]byte{}, pw...), salt...), []byte("ud")...))
	if got := hashAES256(5, pw, salt, []byte("ud")); string(got) != string(sum[:32]) {
		t.Errorf("R5 hash = %x, want %x", got, sum[:32])
	}
	// R6 runs the full Algorithm 2.B (necessarily differs from R5).
	if string(hashAES256(6, pw, salt, []byte("ud"))) == string(hashAES256(5, pw, salt, []byte("ud"))) {
		t.Error("R6 hash should not equal R5 single round")
	}
}

// TestEncryptedR5Corpus end-to-end verifies an R5 (Acrobat X transitional
// AES-256) sample (issue21579.pdf, password in pdf.js test_manifest). The
// sample is in /tmp and not checked in.
func TestEncryptedR5Corpus(t *testing.T) {
	data, err := os.ReadFile("/tmp/pdf-corpus-full/test/pdfs/issue21579.pdf")
	if err != nil {
		t.Skip("sample unavailable")
	}
	doc, oerr := OpenWithPassword(data, DefaultLimits(), "pässwört")
	if oerr != nil {
		t.Fatalf("R5 password decryption failed: %v", oerr)
	}
	if nameOf(doc.Root().Get("Type")) != "Catalog" {
		t.Fatalf("Root mismatch: %v", doc.Root().Get("Type"))
	}
	if _, werr := OpenWithPassword(data, DefaultLimits(), ""); werr != ErrWrongPassword {
		t.Errorf("empty password should return ErrWrongPassword, got %v", werr)
	}
}

// When /Length is too small (truncates mid-string), recover by scanning for
// endstream (issue6069; same repair behavior as qpdf/GS).
func TestStreamLengthRecovery(t *testing.T) {
	content := "BT /F1 12 Tf (Missing value for startxref) Tj ET"
	b := newPDFBuilder(1).
		add(1, `<< /Type /Catalog /Pages 2 0 R >>`).
		add(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 /MediaBox [0 0 200 50] /Contents 4 0 R >>`).
		add(3, `<< /Type /Page /Parent 2 0 R >>`)
	// Place the object manually: /Length is deliberately too small (declared position falls mid-string).
	b.objects[4] = fmt.Sprintf("4 0 obj\n<< /Length %d >>\nstream\n%s\nendstream\nendobj", 10, content)
	data := b.build()

	doc, err := Open(data, DefaultLimits())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	pages := doc.Resolve(doc.Root().Get("Pages")).(*Dict)
	contents := doc.Resolve(pages.Get("Contents")).(*Stream)
	got := string(doc.ReadStreamData(contents))
	if got != content {
		t.Errorf("stream recovery failed: got %q want %q", got, content)
	}
}
