package owl

// Archive API tests over zip fixtures: the Inspect listing (IDs, duplicates,
// explicit directories, legacy encodings, the encrypted flag) and the
// per-entry API that never decompresses unrelated entries (corrupt neighbors,
// entries beyond the parse-path text listing cap, size caps, cancellation).
// The container backend is tested in backend_zip_test.go.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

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

// tarFile is one entry for the stdlib-writer tar builder.
type tarFile struct {
	name string
	data []byte
	dir  bool
}

// buildTARArchive assembles a tar stream (stdlib writer); gzipOn wraps it in
// the gzip filter.
func buildTARArchive(t *testing.T, gzipOn bool, entries ...tarFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := &tar.Header{Name: e.name, Mode: 0o644, ModTime: time.Unix(1700000000, 0)}
		if e.dir {
			hdr.Typeflag = tar.TypeDir
		} else {
			hdr.Typeflag = tar.TypeReg
			hdr.Size = int64(len(e.data))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar write header %s: %v", e.name, err)
		}
		if len(e.data) > 0 {
			if _, err := tw.Write(e.data); err != nil {
				t.Fatalf("tar write %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	if !gzipOn {
		return buf.Bytes()
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(buf.Bytes()); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	return gz.Bytes()
}

// TestArchiveContainerParity: the same files packaged as zip, tar and tar.gz
// behave the same through Inspect, ParseEntry, OpenArchive and Parse.
func TestArchiveContainerParity(t *testing.T) {
	xlsx, err := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	files := []tarFile{
		{name: "notes.txt", data: []byte("hello world")},
		{name: "data.csv", data: []byte("a,b\n1,2\n")},
		{name: "报价单.xlsx", data: xlsx},
		{name: "sub/", dir: true},
		{name: "empty.txt"},
		{name: "raw.bin", data: []byte{0, 1, 2, 3}},
	}
	var zf []zipFixture
	for _, f := range files {
		zf = append(zf, zipFixture{f.name, f.data})
	}
	containers := []struct {
		name   string
		data   []byte
		format Format
		part   string
	}{
		{"arch.zip", buildZIPOrdered(t, zf), FormatZIP, "zip"},
		{"arch.tar", buildTARArchive(t, false, files...), FormatTAR, "tar"},
		{"arch.tar.gz", buildTARArchive(t, true, files...), FormatTAR, "tar"},
	}
	var wantShape, wantEntries, wantListing []string
	for _, c := range containers {
		src := func() *Source { return NewSource(c.name, bytes.NewReader(c.data)) }
		info, err := Inspect(t.Context(), src())
		if err != nil {
			t.Fatalf("%s: Inspect: %v", c.name, err)
		}
		if info.Format != c.format {
			t.Errorf("%s: format = %v, want %v", c.name, info.Format, c.format)
		}
		shape := make([]string, len(info.Entries))
		for i, e := range info.Entries {
			shape[i] = fmt.Sprintf("%d:%s:%v:%d", e.ID, e.Name, e.IsDir, e.Size)
			if e.Encrypted {
				t.Errorf("%s: entry %d flagged encrypted", c.name, e.ID)
			}
		}
		if wantShape == nil {
			wantShape = shape
		} else if strings.Join(shape, "|") != strings.Join(wantShape, "|") {
			t.Errorf("%s: listing = %v, want %v", c.name, shape, wantShape)
		}
		// Per-entry access: the same documents and the same failure classes.
		var got []string
		for id := 1; id <= len(files); id++ {
			doc, err := ParseEntry(t.Context(), src(), id)
			switch {
			case err == nil:
				got = append(got, string(doc.Format)+"|"+doc.Source.MIME+"|"+Text(doc))
			case errors.Is(err, ErrEmptySource):
				got = append(got, "empty")
			case errors.Is(err, ErrUnknownFormat):
				got = append(got, "unknown")
			case strings.Contains(err.Error(), "is a directory"):
				got = append(got, "directory")
			default:
				t.Fatalf("%s: ParseEntry(%d): %v", c.name, id, err)
			}
		}
		if wantEntries == nil {
			wantEntries = got
		} else if strings.Join(got, "|") != strings.Join(wantEntries, "|") {
			t.Errorf("%s: per-entry results differ from the first container", c.name)
		}
		// The reusable archive view mirrors the stateless API.
		a, err := OpenArchive(t.Context(), src())
		if err != nil {
			t.Fatalf("%s: OpenArchive: %v", c.name, err)
		}
		if !reflect.DeepEqual(a.Entries(), info.Entries) {
			t.Errorf("%s: Archive.Entries differs from Inspect", c.name)
		}
		if raw, err := a.ReadEntry(t.Context(), 3); err != nil || !bytes.Equal(raw, xlsx) {
			t.Errorf("%s: ReadEntry(3) = %d bytes, %v; want the %d xlsx bytes", c.name, len(raw), err, len(xlsx))
		}
		// The container parse lists the same entries (order differs by backend).
		doc, err := Parse(t.Context(), src())
		if err != nil {
			t.Fatalf("%s: Parse: %v", c.name, err)
		}
		var listing []string
		Walk(doc, func(n *Node) bool {
			if n.Attrs[c.part+".part"] == "entry" {
				listing = append(listing, n.Text)
			}
			return true
		})
		sort.Strings(listing)
		if wantListing == nil {
			wantListing = listing
		} else if strings.Join(listing, "|") != strings.Join(wantListing, "|") {
			t.Errorf("%s: listing = %v, want %v", c.name, listing, wantListing)
		}
		if got := doc.Node(doc.Root).Attrs[c.part+".entries"]; got != len(files) {
			t.Errorf("%s: %s.entries = %v, want %d", c.name, c.part, got, len(files))
		}
	}
	if len(wantListing) != 4 {
		t.Errorf("listing has %d entries, want 4 (directory and empty file skipped)", len(wantListing))
	}
}

// TestArchiveBZ2Fixture: the committed bzip2 tar (the stdlib has no bzip2
// writer; built once with `/usr/bin/tar --format=ustar -cf sample.tar docs
// 空目录 && bzip2 -9 sample.tar`) goes through the same API.
func TestArchiveBZ2Fixture(t *testing.T) {
	data, err := osReadFile("testdata/tar/sample-bz2.tar.bz2")
	if err != nil {
		t.Fatal(err)
	}
	src := func() *Source { return NewSource("sample-bz2.tar.bz2", bytes.NewReader(data)) }
	info, err := Inspect(t.Context(), src())
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if info.Format != FormatTAR {
		t.Fatalf("format = %v, want tar", info.Format)
	}
	var shape []string
	for _, e := range info.Entries {
		shape = append(shape, fmt.Sprintf("%d:%s:%v:%d", e.ID, e.Name, e.IsDir, e.Size))
	}
	if want := "1:docs/:true:0|2:docs/data.csv:false:8|3:docs/readme.md:false:44|4:空目录/:true:0"; strings.Join(shape, "|") != want {
		t.Errorf("listing = %v, want %s", shape, want)
	}
	doc, err := ParseEntry(t.Context(), src(), 2)
	if err != nil || doc.Format != FormatCSV || len(Tables(doc)) != 1 {
		t.Errorf("ParseEntry(2) = %v, %v, %d tables; want a CSV with one table", doc.Format, err, len(Tables(doc)))
	}
	if doc, err = ParseEntry(t.Context(), src(), 3); err != nil || !strings.Contains(Text(doc), "bzip2 fixture") {
		t.Errorf("ParseEntry(3) = %v, %v; want the readme text", doc.Format, err)
	}
	a, err := OpenArchive(t.Context(), src())
	if err != nil {
		t.Fatalf("OpenArchive: %v", err)
	}
	if raw, err := a.ReadEntry(t.Context(), 2); err != nil || string(raw) != "a,b\n1,2\n" {
		t.Errorf("ReadEntry(2) = %q, %v", raw, err)
	}
}
