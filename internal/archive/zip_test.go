package archive

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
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

func TestCentralListing(t *testing.T) {
	data := buildStoredZip(t, []Entry{
		{Name: "docs/notes.txt", Size: 5},
		{Name: "空目录/", IsDir: true},
	})
	entries, err := Central(data, 20000)
	if err != nil {
		t.Fatalf("Central: %v", err)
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
	if _, err := Central(data, 1); err == nil || !strings.Contains(err.Error(), "exceeds cap") {
		t.Errorf("cap error = %v", err)
	}
}

func TestReadEntryChecks(t *testing.T) {
	data := buildStoredZip(t, []Entry{
		{Name: "big.txt", Size: 64},
		{Name: "sub/", IsDir: true},
	})
	if _, _, err := ReadEntry(data, 1, 32); err == nil || !strings.Contains(err.Error(), "size cap") {
		t.Errorf("cap error = %v, want a size cap message", err)
	}
	name, payload, err := ReadEntry(data, 1, 64)
	if err != nil || name != "big.txt" || len(payload) != 64 {
		t.Errorf("exact-cap read = %d bytes name %q err %v; want 64, big.txt, nil", len(payload), name, err)
	}
	if _, _, err := ReadEntry(data, 2, 1<<20); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("directory error = %v", err)
	}
	if _, _, err := ReadEntry(data, 3, 1<<20); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Errorf("range error = %v", err)
	}
	if _, _, err := ReadEntry([]byte("%PDF-1.7\nnope"), 1, 1<<20); err == nil || !strings.Contains(err.Error(), "zip: open") {
		t.Errorf("non-zip error = %v", err)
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
