package main

// -entry selection: numeric ID, unique path, ambiguous path (reports IDs
// instead of guessing), missing path, non-archive input, and the same over a
// gzip-compressed tar.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/3th1nk/owl"
)

// runEntrySelection exercises -entry against the archive at path and returns
// the results of each case in order.
type entryCase struct {
	sel  string
	text string // expected text of the parsed entry; empty means an error
	err  string // substring of the expected error
}

func runEntryCases(t *testing.T, path string, cases []entryCase) {
	t.Helper()
	for _, c := range cases {
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		doc, err := parseInput(context.Background(), path, f, c.sel, nil)
		f.Close()
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: -entry %q error = %v, want it to contain %q", filepath.Base(path), c.sel, err, c.err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: -entry %q: %v", filepath.Base(path), c.sel, err)
			continue
		}
		if !strings.Contains(owl.Text(doc), c.text) {
			t.Errorf("%s: -entry %q text = %q, want %q", filepath.Base(path), c.sel, owl.Text(doc), c.text)
		}
	}
}

func TestParseInputEntrySelection(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "arch.zip")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range []struct{ name, data string }{
		{"dup.txt", "first"},
		{"dup.txt", "second"},
		{"notes.txt", "notes content"},
	} {
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		w.Write([]byte(e.data))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o644); err != nil {
		t.Fatalf("write zip: %v", err)
	}
	cases := []entryCase{
		{"notes.txt", "notes content", ""}, // unique path
		{"2", "second", ""},                // numeric ID
		{"dup.txt", "", "ambiguous"},       // ambiguous path
		{"dup.txt", "", "[1 2]"},
		{"missing.txt", "", "entry not found"},
	}
	runEntryCases(t, zipPath, cases)

	// Non-archive input.
	txtPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(txtPath, []byte("plain"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(txtPath)
	if err != nil {
		t.Fatalf("open txt: %v", err)
	}
	defer f.Close()
	if _, err = parseInput(context.Background(), txtPath, f, "notes.txt", nil); err == nil || !strings.Contains(err.Error(), "requires a ZIP or TAR archive") {
		t.Errorf("non-archive error = %v", err)
	}
}

// TestParseInputEntrySelectionTar: the same selection rules over a
// gzip-compressed tar.
func TestParseInputEntrySelectionTar(t *testing.T) {
	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	for _, e := range []struct{ name, data string }{
		{"dup.txt", "first"},
		{"dup.txt", "second"},
		{"notes.txt", "tar notes content"},
	} {
		hdr := &tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.data)), ModTime: time.Unix(1700000000, 0)}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar write header: %v", err)
		}
		if _, err := tw.Write([]byte(e.data)); err != nil {
			t.Fatalf("tar write: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar close: %v", err)
	}
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	if _, err := zw.Write(raw.Bytes()); err != nil {
		t.Fatalf("gzip write: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	tgzPath := filepath.Join(t.TempDir(), "arch.tar.gz")
	if err := os.WriteFile(tgzPath, gz.Bytes(), 0o644); err != nil {
		t.Fatalf("write tar.gz: %v", err)
	}
	runEntryCases(t, tgzPath, []entryCase{
		{"notes.txt", "tar notes content", ""},
		{"2", "second", ""},
		{"dup.txt", "", "ambiguous"},
		{"dup.txt", "", "[1 2]"},
		{"missing.txt", "", "entry not found"},
	})
}
