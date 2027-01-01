package owl

// Archive API tests over zip fixtures: the Inspect listing (IDs, duplicates,
// explicit directories, legacy encodings, the encrypted flag) and the
// per-entry API that never decompresses unrelated entries (corrupt neighbors,
// entries beyond the parse-path text listing cap, size caps, cancellation).
// The container backend is tested in backend_zip_test.go.

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"reflect"
	"strings"
	"sync"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"

	"github.com/3th1nk/owl/internal/archive"
)

func buildZIP(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		w.Write(data)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// zipFixture is one ordered entry for the stdlib-writer fixtures.
type zipFixture struct {
	name string
	data []byte
}

func buildZIPOrdered(t *testing.T, entries []zipFixture) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatalf("zip create %s: %v", e.name, err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatalf("zip write %s: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// craftedEntry is a raw central-directory/local-header record (store method,
// caller-controlled flags and extra field) for encoding and flag cases the
// stdlib writer cannot produce.
type craftedEntry struct {
	name    []byte // raw stored name bytes
	data    []byte
	extra   []byte // central directory extra field
	flags   uint16 // general purpose bit flags
	dataOff *int64 // optional out: offset of the entry payload in the archive
}

// craftZIP assembles raw zip records (store method, DOS time zero).
func craftZIP(t *testing.T, entries []craftedEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	type cd struct {
		header []byte
		name   []byte
		extra  []byte
	}
	var cds []cd
	for _, e := range entries {
		hdrOff := int64(buf.Len()) // local-header offset, before any write
		if e.dataOff != nil {
			*e.dataOff = hdrOff + 30 + int64(len(e.name))
		}
		local := make([]byte, 30)
		binary.LittleEndian.PutUint32(local[0:], 0x04034b50)
		binary.LittleEndian.PutUint16(local[4:], 20)
		binary.LittleEndian.PutUint16(local[6:], e.flags)
		binary.LittleEndian.PutUint16(local[8:], 0) // store
		binary.LittleEndian.PutUint32(local[14:], crc32.ChecksumIEEE(e.data))
		binary.LittleEndian.PutUint32(local[18:], uint32(len(e.data)))
		binary.LittleEndian.PutUint32(local[22:], uint32(len(e.data)))
		binary.LittleEndian.PutUint16(local[26:], uint16(len(e.name)))
		buf.Write(local)
		buf.Write(e.name)
		buf.Write(e.data)

		cdFix := make([]byte, 46)
		binary.LittleEndian.PutUint32(cdFix[0:], 0x02014b50)
		binary.LittleEndian.PutUint16(cdFix[4:], 20)
		binary.LittleEndian.PutUint16(cdFix[6:], 20)
		binary.LittleEndian.PutUint16(cdFix[8:], e.flags)
		binary.LittleEndian.PutUint32(cdFix[16:], crc32.ChecksumIEEE(e.data))
		binary.LittleEndian.PutUint32(cdFix[20:], uint32(len(e.data)))
		binary.LittleEndian.PutUint32(cdFix[24:], uint32(len(e.data)))
		binary.LittleEndian.PutUint16(cdFix[28:], uint16(len(e.name)))
		binary.LittleEndian.PutUint16(cdFix[30:], uint16(len(e.extra)))
		binary.LittleEndian.PutUint32(cdFix[42:], uint32(hdrOff))
		// The whole central-directory record (header, name, extra) lands after
		// cdStart; writing names inline here would interleave them into the
		// entry area and corrupt both offsets and the directory.
		cds = append(cds, cd{header: cdFix, name: e.name, extra: e.extra})
	}
	cdStart := int64(buf.Len())
	for _, c := range cds {
		buf.Write(c.header)
		buf.Write(c.name)
		buf.Write(c.extra)
	}
	cdSize := int64(buf.Len()) - cdStart
	eocd := make([]byte, 22)
	binary.LittleEndian.PutUint32(eocd[0:], 0x06054b50)
	binary.LittleEndian.PutUint16(eocd[8:], uint16(len(entries)))
	binary.LittleEndian.PutUint16(eocd[10:], uint16(len(entries)))
	binary.LittleEndian.PutUint32(eocd[12:], uint32(cdSize))
	binary.LittleEndian.PutUint32(eocd[16:], uint32(cdStart))
	buf.Write(eocd)
	return buf.Bytes()
}

func inspectEntries(t *testing.T, data []byte) []ArchiveEntry {
	t.Helper()
	info, err := Inspect(t.Context(), NewSource("arch.zip", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	return info.Entries
}

func TestInspectZIPEntries(t *testing.T) {
	xlsx, _ := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	data := buildZIPOrdered(t, []zipFixture{
		{"docs/notes.txt", []byte("hello")},
		{"空目录/", nil},
		{"报价单.xlsx", xlsx},
	})
	entries := inspectEntries(t, data)
	if len(entries) != 3 {
		t.Fatalf("entries = %d, want 3 (explicit directory included)", len(entries))
	}
	for i, e := range entries {
		if e.ID != i+1 {
			t.Errorf("entry %d id = %d, want %d", i, e.ID, i+1)
		}
	}
	if !entries[1].IsDir || entries[1].Name != "空目录/" {
		t.Errorf("entry 2 = %+v, want explicit directory 空目录/", entries[1])
	}
	if entries[0].Size != 5 || entries[2].Size != int64(len(xlsx)) {
		t.Errorf("sizes = %d/%d, want %d/%d", entries[0].Size, entries[2].Size, 5, len(xlsx))
	}
	if entries[0].Modified == "" {
		t.Errorf("modification time not reported for %s", entries[0].Name)
	}
}

func TestInspectZIPDuplicateNames(t *testing.T) {
	data := buildZIPOrdered(t, []zipFixture{
		{"dup.txt", []byte("one")},
		{"sub/dup.txt", []byte("two")},
		{"dup.txt", []byte("three")},
	})
	entries := inspectEntries(t, data)
	if len(entries) != 3 {
		t.Fatalf("entries = %d, want 3 (duplicates preserved)", len(entries))
	}
	if entries[0].Name != "dup.txt" || entries[2].Name != "dup.txt" || entries[1].Name != "sub/dup.txt" {
		t.Errorf("names = %q,%q,%q; duplicates must keep separate records", entries[0].Name, entries[1].Name, entries[2].Name)
	}
	// And the payloads are still reachable per ID.
	for _, tc := range []struct {
		id   int
		want string
	}{{1, "one"}, {2, "two"}, {3, "three"}} {
		doc, err := ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), tc.id)
		if err != nil {
			t.Fatalf("ParseEntry(%d): %v", tc.id, err)
		}
		if got := collectText(doc); !strings.Contains(got, tc.want) {
			t.Errorf("ParseEntry(%d) text = %q, want it to contain %q", tc.id, got, tc.want)
		}
	}
}

func TestZipEntryNameEncodings(t *testing.T) {
	gbkName, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("合同文件/采购合同.txt"))
	if err != nil {
		t.Fatalf("gbk encode: %v", err)
	}
	utf8Name := []byte("报价单.txt")
	var gbkOff int64
	data := craftZIP(t, []craftedEntry{
		// Legacy GBK name, no UTF-8 flag.
		{name: gbkName, data: []byte("hello"), dataOff: &gbkOff},
		// UTF-8 bytes without the flag (forgotten by the generator).
		{name: utf8Name, data: []byte("hello")},
		// GBK stored name plus a Unicode Path extra field carrying UTF-8.
		{name: gbkName, data: []byte("hello"), extra: unicodePathExtraField(gbkName, "合同.txt")},
		// Bytes invalid in GB18030 fall back to CP437 (x/text's CP437 table
		// maps 0xFF to NBSP).
		{name: []byte{0xFF, 'x', '.', 't', 'x', 't'}, data: []byte("hello")},
	})
	entries := inspectEntries(t, data)
	want := []string{"合同文件/采购合同.txt", "报价单.txt", "合同.txt", "\u00a0x.txt"}
	for i, w := range want {
		if entries[i].Name != w {
			t.Errorf("entry %d name = %q, want %q", i, entries[i].Name, w)
		}
	}
	// End to end: the decoded name is the child document's source name.
	doc, err := ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), 1)
	if err != nil {
		t.Fatalf("ParseEntry(1): %v", err)
	}
	if doc.Source.Name != "合同文件/采购合同.txt" {
		t.Errorf("source name = %q, want the decoded entry name", doc.Source.Name)
	}
	if got := collectText(doc); !strings.Contains(got, "hello") {
		t.Errorf("text = %q, want hello", got)
	}
}

// unicodePathExtraField builds a Unicode Path Extra Field (0x7075) for the
// stored header name: the CRC32 of that name, then the UTF-8 name.
func unicodePathExtraField(stored []byte, name string) []byte {
	body := make([]byte, 5+len(name))
	body[0] = 1 // version
	binary.LittleEndian.PutUint32(body[1:], crc32.ChecksumIEEE(stored))
	copy(body[5:], name)
	out := make([]byte, 4+len(body))
	binary.LittleEndian.PutUint16(out[0:], 0x7075)
	binary.LittleEndian.PutUint16(out[2:], uint16(len(body)))
	copy(out[4:], body)
	return out
}

func TestParseEntryBasics(t *testing.T) {
	xlsx, _ := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	data := buildZIPOrdered(t, []zipFixture{
		{"notes.txt", []byte("hello world")},
		{"data.csv", []byte("a,b\n1,2\n")},
		{"报价单.xlsx", xlsx},
		{"sub/", nil},
		{"empty.txt", nil},
		{"raw.bin", []byte{0x00, 1, 2, 3}},
	})
	// Text entry.
	doc, err := ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), 1)
	if err != nil {
		t.Fatalf("ParseEntry text: %v", err)
	}
	if doc.Format != FormatText || !strings.Contains(collectText(doc), "hello world") {
		t.Errorf("text entry: format=%v text=%q", doc.Format, collectText(doc))
	}
	requireIR(t, doc)
	// CSV entry.
	doc, err = ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), 2)
	if err != nil {
		t.Fatalf("ParseEntry csv: %v", err)
	}
	if doc.Format != FormatCSV || len(Tables(doc)) != 1 {
		t.Errorf("csv entry: format=%v tables=%d", doc.Format, len(Tables(doc)))
	}
	// XLSX entry (structured content parsed, not just carried).
	doc, err = ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), 3)
	if err != nil {
		t.Fatalf("ParseEntry xlsx: %v", err)
	}
	if doc.Format != FormatXLSX || len(Tables(doc)) == 0 {
		t.Errorf("xlsx entry: format=%v tables=%d", doc.Format, len(Tables(doc)))
	}
	requireIR(t, doc)
	// Directory, empty and unsupported entries report distinct failures.
	if _, err = ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), 4); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("directory entry error = %v, want a directory message", err)
	}
	if _, err = ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), 5); !errors.Is(err, ErrEmptySource) {
		t.Errorf("empty entry error = %v, want ErrEmptySource", err)
	}
	if _, err = ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), 6); !errors.Is(err, ErrUnknownFormat) {
		t.Errorf("unsupported entry error = %v, want ErrUnknownFormat", err)
	}
	// Out-of-range IDs and non-archive input.
	for _, id := range []int{0, -1, 7, 100} {
		if _, err = ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), id); err == nil || !strings.Contains(err.Error(), "out of range") {
			t.Errorf("id %d error = %v, want out of range", id, err)
		}
	}
	if _, err = ParseEntry(t.Context(), NewSource("doc.pdf", bytes.NewReader([]byte("%PDF-1.7\nnot really"))), 1); err == nil || !strings.Contains(err.Error(), "unrecognized container") {
		t.Errorf("non-archive error = %v, want an unrecognized container error", err)
	}
}

func TestInspectZIPEncryptedFlag(t *testing.T) {
	data := craftZIP(t, []craftedEntry{
		{name: []byte("secret.txt"), data: []byte("hello"), flags: 0x1},
		{name: []byte("plain.txt"), data: []byte("hello")},
	})
	entries := inspectEntries(t, data)
	if !entries[0].Encrypted || entries[1].Encrypted {
		t.Errorf("encrypted flags = %v/%v, want true/false", entries[0].Encrypted, entries[1].Encrypted)
	}
	// stdlib refuses encrypted payloads: the entry cannot be parsed.
	if _, err := ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), 1); err == nil || !strings.Contains(err.Error(), "encrypt") {
		t.Errorf("encrypted entry error = %v, want an encryption failure", err)
	}
}

func TestParseEntryBeyondTextListingCap(t *testing.T) {
	var entries []zipFixture
	for i := 0; i < 220; i++ {
		entries = append(entries, zipFixture{fmt.Sprintf("f%03d.txt", i), []byte("content-" + fmt.Sprintf("%03d", i))})
	}
	data := buildZIPOrdered(t, entries)

	// The parse-path text listing stays capped at 200.
	doc, err := Parse(t.Context(), NewSource("arch.zip", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	listed := 0
	Walk(doc, func(n *Node) bool {
		if n.Attrs != nil && n.Attrs["zip.part"] == "entry" {
			listed++
		}
		return true
	})
	if listed != 200 {
		t.Errorf("listed entries = %d, want the 200 cap", listed)
	}
	// The Inspect listing and per-entry access reach past the cap.
	listing := inspectEntries(t, data)
	if len(listing) != 220 {
		t.Fatalf("inspect entries = %d, want 220", len(listing))
	}
	for _, tc := range []struct {
		id   int
		want string
	}{{1, "content-000"}, {201, "content-200"}, {220, "content-219"}} {
		doc, err := ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), tc.id)
		if err != nil {
			t.Fatalf("ParseEntry(%d): %v", tc.id, err)
		}
		if got := collectText(doc); !strings.Contains(got, tc.want) {
			t.Errorf("ParseEntry(%d) text = %q, want %q", tc.id, got, tc.want)
		}
		requireIR(t, doc)
	}
}

func TestParseEntryCorruptUnrelated(t *testing.T) {
	offs := make([]int64, 3)
	data := craftZIP(t, []craftedEntry{
		{name: []byte("a.txt"), data: []byte("first"), dataOff: &offs[0]},
		{name: []byte("broken.bin"), data: []byte("middle"), dataOff: &offs[1]},
		{name: []byte("c.txt"), data: []byte("third"), dataOff: &offs[2]},
	})
	data[offs[1]+1] ^= 0xFF // corrupt only the middle payload

	entries := inspectEntries(t, data)
	if len(entries) != 3 || entries[1].Size != 6 {
		t.Fatalf("listing unaffected by corrupt payload: %+v", entries)
	}
	for _, tc := range []struct {
		id   int
		want string
	}{{1, "first"}, {3, "third"}} {
		doc, err := ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), tc.id)
		if err != nil {
			t.Fatalf("ParseEntry(%d): %v", tc.id, err)
		}
		if got := collectText(doc); !strings.Contains(got, tc.want) {
			t.Errorf("ParseEntry(%d) text = %q, want %q", tc.id, got, tc.want)
		}
	}
	if _, err := ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), 2); err == nil {
		t.Errorf("corrupt entry parsed without error, want a read failure")
	}
}

func TestParseEntryCancellation(t *testing.T) {
	data := buildZIPOrdered(t, []zipFixture{{"notes.txt", []byte("hello")}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ParseEntry(ctx, NewSource("arch.zip", bytes.NewReader(data)), 1); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled error = %v, want context.Canceled", err)
	}
}

func TestOpenArchiveReuse(t *testing.T) {
	var fixtures []zipFixture
	for i := 0; i < 205; i++ {
		fixtures = append(fixtures, zipFixture{fmt.Sprintf("d%d/f%03d.txt", i%5, i), []byte(fmt.Sprintf("content-%03d", i))})
	}
	data := buildZIPOrdered(t, fixtures)
	info, err := Inspect(t.Context(), NewSource("arch.zip", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	a, err := OpenArchive(t.Context(), NewSource("arch.zip", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("OpenArchive: %v", err)
	}
	list := a.Entries()
	if !reflect.DeepEqual(list, info.Entries) {
		t.Fatalf("Entries mismatch: archive=%d inspect=%d", len(list), len(info.Entries))
	}
	// Entries returns a copy; mutating it must not change the archive.
	list[0].Name = "mutated"
	if a.Entries()[0].Name != "d0/f000.txt" {
		t.Errorf("Entries returned an aliased slice")
	}
	// Raw entry bytes and parsed document match the stateless API.
	raw, err := a.ReadEntry(t.Context(), 201)
	if err != nil {
		t.Fatalf("ReadEntry(201): %v", err)
	}
	if string(raw) != "content-200" {
		t.Errorf("ReadEntry(201) = %q", raw)
	}
	docA, err := a.Parse(t.Context(), 201)
	if err != nil {
		t.Fatalf("Archive.Parse(201): %v", err)
	}
	docP, err := ParseEntry(t.Context(), NewSource("arch.zip", bytes.NewReader(data)), 201)
	if err != nil {
		t.Fatalf("ParseEntry(201): %v", err)
	}
	if Text(docA) != Text(docP) || !strings.Contains(Text(docA), "content-200") {
		t.Errorf("Archive.Parse text = %q, ParseEntry text = %q", Text(docA), Text(docP))
	}
	requireIR(t, docA)
	// Invalid IDs, cancellation and non-ZIP rejection.
	if _, err := a.ReadEntry(t.Context(), 999); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Errorf("out-of-range ReadEntry error = %v", err)
	}
	if _, err := a.Parse(t.Context(), 0); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Errorf("out-of-range Parse error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.ReadEntry(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled ReadEntry error = %v, want context.Canceled", err)
	}
	if _, err := a.Parse(ctx, 1); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled Parse error = %v, want context.Canceled", err)
	}
	var nilArchive *Archive
	if _, err := nilArchive.ReadEntry(t.Context(), 1); !errors.Is(err, ErrEmptySource) {
		t.Errorf("nil archive ReadEntry error = %v, want ErrEmptySource", err)
	}
	if _, err := OpenArchive(t.Context(), nil); !errors.Is(err, ErrEmptySource) {
		t.Errorf("nil source OpenArchive error = %v, want ErrEmptySource", err)
	}
	if _, err := OpenArchive(t.Context(), NewSource("x.pdf", bytes.NewReader([]byte("%PDF-1.7\n")))); !errors.Is(err, ErrUnsupported) {
		t.Errorf("non-zip OpenArchive error = %v, want ErrUnsupported", err)
	}
}

func TestOpenArchiveCorruptUnrelated(t *testing.T) {
	offs := make([]int64, 3)
	data := craftZIP(t, []craftedEntry{
		{name: []byte("a.txt"), data: []byte("first"), dataOff: &offs[0]},
		{name: []byte("broken.bin"), data: []byte("middle"), dataOff: &offs[1]},
		{name: []byte("c.txt"), data: []byte("third"), dataOff: &offs[2]},
	})
	data[offs[1]+1] ^= 0xFF // corrupt only the middle payload
	a, err := OpenArchive(t.Context(), NewSource("arch.zip", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("OpenArchive: %v", err)
	}
	if len(a.Entries()) != 3 {
		t.Fatalf("entries = %d, want 3", len(a.Entries()))
	}
	raw, err := a.ReadEntry(t.Context(), 1)
	if err != nil || string(raw) != "first" {
		t.Fatalf("ReadEntry(1) = %q, %v", raw, err)
	}
	doc, err := a.Parse(t.Context(), 3)
	if err != nil {
		t.Fatalf("Parse(3): %v", err)
	}
	if got := collectText(doc); !strings.Contains(got, "third") {
		t.Errorf("Parse(3) text = %q", got)
	}
	if _, err := a.ReadEntry(t.Context(), 2); err == nil {
		t.Errorf("corrupt entry read without error")
	}
}

func TestOpenArchiveConcurrent(t *testing.T) {
	var fixtures []zipFixture
	for i := 0; i < 16; i++ {
		fixtures = append(fixtures, zipFixture{fmt.Sprintf("f%02d.txt", i), []byte(fmt.Sprintf("content-%02d", i))})
	}
	data := buildZIPOrdered(t, fixtures)
	a, err := OpenArchive(t.Context(), NewSource("arch.zip", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("OpenArchive: %v", err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 16; i++ {
				id := 1 + (g*5+i)%16
				doc, err := a.Parse(t.Context(), id)
				if err != nil {
					t.Errorf("Parse(%d): %v", id, err)
					return
				}
				want := fmt.Sprintf("content-%02d", id-1)
				if got := collectText(doc); !strings.Contains(got, want) {
					t.Errorf("Parse(%d) text = %q, want %q", id, got, want)
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestArchiveReadCap(t *testing.T) {
	data := buildZIPOrdered(t, []zipFixture{{"a.txt", []byte("hello")}, {"b.txt", []byte("hi")}})
	a, err := OpenArchive(t.Context(), NewSource("arch.zip", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("OpenArchive: %v", err)
	}
	a.mu.Lock()
	a.read = archiveReadCap - 3
	a.mu.Unlock()
	if raw, err := a.ReadEntry(t.Context(), 2); err != nil || string(raw) != "hi" {
		t.Fatalf("ReadEntry under remaining budget = %q, %v", raw, err)
	}
	if _, err := a.ReadEntry(t.Context(), 1); !errors.Is(err, ErrSizeCap) || !strings.Contains(err.Error(), "archive read cap exceeded") {
		t.Fatalf("over-budget ReadEntry error = %v, want ErrSizeCap (archive read cap exceeded)", err)
	}
	if _, err := a.Parse(t.Context(), 2); !errors.Is(err, ErrSizeCap) || !strings.Contains(err.Error(), "archive read cap exceeded") {
		t.Fatalf("over-budget Parse error = %v, want ErrSizeCap (archive read cap exceeded)", err)
	}
	// Per-entry cap on the container: the same exported sentinel.
	small, err := archive.Open(context.Background(), data, archive.Limits{MaxEntry: 1})
	if err != nil {
		t.Fatalf("small-cap open: %v", err)
	}
	a.container = small
	if _, _, err := a.container.ReadEntry(t.Context(), 2); !errors.Is(err, ErrSizeCap) {
		t.Fatalf("over-cap entry error = %v, want ErrSizeCap", err)
	}
	if _, err := a.ReadEntry(t.Context(), 999); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("out-of-range after budget check error = %v", err)
	}
}
