package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"hash/crc32"
	"io"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func buildStoredZip(t *testing.T, entries []Entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.Name, Method: zip.Store})
		if err != nil {
			t.Fatalf("zip create %s: %v", e.Name, err)
		}
		if !e.IsDir {
			w.Write(make([]byte, e.Size))
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// listZip opens data and returns its listing.
func listZip(t *testing.T, data []byte, maxEntries int) ([]Entry, error) {
	t.Helper()
	c, err := Open(context.Background(), data, Limits{MaxEntries: maxEntries})
	if err != nil {
		return nil, err
	}
	return c.Entries(), nil
}

// readZipEntry opens data with limits and reads one entry by ID.
func readZipEntry(t *testing.T, data []byte, limits Limits, id int) (string, []byte, error) {
	t.Helper()
	c, err := Open(context.Background(), data, limits)
	if err != nil {
		return "", nil, err
	}
	return c.ReadEntry(context.Background(), id)
}

func TestCentralListing(t *testing.T) {
	data := buildStoredZip(t, []Entry{
		{Name: "docs/notes.txt", Size: 5},
		{Name: "空目录/", IsDir: true},
	})
	entries, err := listZip(t, data, 20000)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 2 || entries[0].ID != 1 || entries[1].ID != 2 {
		t.Fatalf("entries = %+v, want ordinal IDs 1..2", entries)
	}
	if entries[0].IsDir || entries[0].Size != 5 {
		t.Errorf("entry 1 = %+v", entries[0])
	}
	if !entries[1].IsDir {
		t.Errorf("entry 2 not flagged as directory")
	}
	if _, err := listZip(t, data, 1); err == nil || !strings.Contains(err.Error(), "exceeds cap") {
		t.Errorf("cap error = %v", err)
	}
}

func TestReadEntryChecks(t *testing.T) {
	data := buildStoredZip(t, []Entry{
		{Name: "big.txt", Size: 64},
		{Name: "sub/", IsDir: true},
	})
	if _, _, err := readZipEntry(t, data, Limits{MaxEntry: 32}, 1); err == nil || !strings.Contains(err.Error(), "size cap") {
		t.Errorf("cap error = %v, want a size cap message", err)
	}
	name, payload, err := readZipEntry(t, data, Limits{MaxEntry: 64}, 1)
	if err != nil || name != "big.txt" || len(payload) != 64 {
		t.Errorf("exact-cap read = %d bytes name %q err %v; want 64, big.txt, nil", len(payload), name, err)
	}
	if name, payload, err := readZipEntry(t, data, Limits{}, 1); err != nil || name != "big.txt" || len(payload) != 64 {
		t.Errorf("uncapped read = %d bytes name %q err %v; want 64, big.txt, nil", len(payload), name, err)
	}
	if _, _, err := readZipEntry(t, data, Limits{MaxEntry: 1 << 20}, 2); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("directory error = %v", err)
	}
	if _, _, err := readZipEntry(t, data, Limits{MaxEntry: 1 << 20}, 3); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Errorf("range error = %v", err)
	}
	if _, _, err := readZipEntry(t, []byte("%PDF-1.7\nnope"), Limits{}, 1); err == nil || !strings.Contains(err.Error(), "unrecognized container") {
		t.Errorf("non-archive error = %v", err)
	}
}

// TestZipWalk: entries in central-directory order, directories skipped, an
// over-cap entry reported through the callback instead of ending the walk.
func TestZipWalk(t *testing.T) {
	data := buildStoredZip(t, []Entry{
		{Name: "b.txt", Size: 8},
		{Name: "dir/", IsDir: true},
		{Name: "a.txt", Size: 4},
	})
	c, err := Open(context.Background(), data, Limits{MaxEntry: 6})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	var names []string
	var failed []string
	err = c.Walk(context.Background(), func(e Entry, payload []byte, err error) error {
		names = append(names, e.Name)
		if err != nil {
			failed = append(failed, e.Name)
		} else if len(payload) != int(e.Size) {
			t.Errorf("%s: payload = %d bytes, want %d", e.Name, len(payload), e.Size)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Walk: %v", err)
	}
	if strings.Join(names, ",") != "b.txt,a.txt" {
		t.Errorf("walked = %v, want b.txt,a.txt (directory skipped)", names)
	}
	if len(failed) != 1 || failed[0] != "b.txt" {
		t.Errorf("failed entries = %v, want [b.txt] (over cap)", failed)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Walk(ctx, func(Entry, []byte, error) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled walk = %v, want context.Canceled", err)
	}
}

// buildUnicodePathZip builds a one-entry stored zip with the given raw header
// name bytes and extra field (written to both headers).
func buildUnicodePathZip(t *testing.T, name string, extra []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store, Extra: extra})
	if err != nil {
		t.Fatalf("zip create: %v", err)
	}
	w.Write([]byte("x"))
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

// unicodePathField builds a Unicode Path extra field (0x7075) carrying the
// given version, name CRC32 and UTF-8 name.
func unicodePathField(version byte, nameCRC uint32, name string) []byte {
	body := append([]byte{version, byte(nameCRC), byte(nameCRC >> 8), byte(nameCRC >> 16), byte(nameCRC >> 24)}, name...)
	return append([]byte{0x75, 0x70, byte(len(body)), byte(len(body) >> 8)}, body...)
}

// TestUnicodePathExtraField: the field only applies to the name it accompanies
// (CRC of the header name, version 0 or 1); otherwise the GBK header name is
// decoded instead.
func TestUnicodePathExtraField(t *testing.T) {
	header, err := simplifiedchinese.GB18030.NewEncoder().Bytes([]byte("旧名.txt"))
	if err != nil {
		t.Fatal(err)
	}
	const legacy, current = "旧名.txt", "新名.txt"
	match := crc32.ChecksumIEEE(header)
	for _, tc := range []struct {
		desc  string
		extra []byte
		want  string
	}{
		{"no field", nil, legacy},
		{"matching CRC", unicodePathField(1, match, current), current},
		{"stale CRC", unicodePathField(1, match+1, current), legacy},
		{"version 0", unicodePathField(0, match, current), current},
		{"version above 1", unicodePathField(2, match, current), legacy},
		{"invalid UTF-8 name", unicodePathField(1, match, "\xff"), legacy},
	} {
		entries, err := listZip(t, buildUnicodePathZip(t, string(header), tc.extra), 10)
		if err != nil {
			t.Fatalf("%s: list: %v", tc.desc, err)
		}
		if len(entries) != 1 {
			t.Fatalf("%s: entries = %d, want 1", tc.desc, len(entries))
		}
		if entries[0].Name != tc.want {
			t.Errorf("%s: name = %q, want %q", tc.desc, entries[0].Name, tc.want)
		}
	}
}

func TestPackageOpenPart(t *testing.T) {
	data := buildStoredZip(t, []Entry{
		{Name: "content.xml", Size: 64},
		{Name: "empty.txt", Size: 0},
	})
	pkg, err := OpenPackage(data, 10, 64, 128)
	if err != nil {
		t.Fatalf("OpenPackage: %v", err)
	}
	rc, err := pkg.OpenPart("content.xml")
	if err != nil {
		t.Fatalf("OpenPart: %v", err)
	}
	buf := make([]byte, 64)
	n, err := io.ReadFull(rc, buf)
	if err != nil || n != 64 {
		t.Fatalf("exact-cap stream read = %d, %v; want 64, nil", n, err)
	}
	if _, err := rc.Read(buf[:1]); err != io.EOF {
		t.Fatalf("EOF read = %v, want io.EOF", err)
	}
	rc.Close()
	// Per-entry cap overflow reports the shared size-cap error.
	pkg2, err := OpenPackage(data, 10, 32, 128)
	if err != nil {
		t.Fatal(err)
	}
	rc2, err := pkg2.OpenPart("content.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(rc2); err == nil || !errors.Is(err, ErrEntryTooLarge) || !strings.Contains(err.Error(), "size cap") {
		t.Fatalf("overflow = %v, want ErrEntryTooLarge", err)
	}
	rc2.Close()
	// Missing entry and cumulative cap.
	if _, err := pkg.OpenPart("missing.xml"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing = %v, want not found", err)
	}
	pkg3, err := OpenPackage(data, 10, 64, 64)
	if err != nil {
		t.Fatal(err)
	}
	rc3, err := pkg3.OpenPart("content.xml")
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, rc3)
	rc3.Close()
	if _, err := pkg3.Read("content.xml"); err == nil {
		t.Fatalf("cumulative cap not enforced")
	}
}
