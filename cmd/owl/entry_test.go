package main

// -entry selection: numeric ID, unique path, ambiguous path (reports IDs
// instead of guessing), missing path, and non-zip input.

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/3th1nk/owl"
)

func TestParseInputEntrySelection(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "arch.zip")
	build := func() {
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
	}
	build()

	open := func() *os.File {
		f, err := os.Open(zipPath)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		return f
	}

	// Unique path resolves.
	f := open()
	doc, err := parseInput(context.Background(), zipPath, f, "notes.txt", nil)
	f.Close()
	if err != nil {
		t.Fatalf("unique path: %v", err)
	}
	if !strings.Contains(owl.Text(doc), "notes content") {
		t.Errorf("unique path text = %q", owl.Text(doc))
	}

	// Numeric ID selects directly.
	f = open()
	doc, err = parseInput(context.Background(), zipPath, f, "2", nil)
	f.Close()
	if err != nil {
		t.Fatalf("id select: %v", err)
	}
	if !strings.Contains(owl.Text(doc), "second") {
		t.Errorf("id 2 text = %q, want the second dup.txt", owl.Text(doc))
	}

	// Ambiguous path reports the matching IDs.
	f = open()
	_, err = parseInput(context.Background(), zipPath, f, "dup.txt", nil)
	f.Close()
	if err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), "[1 2]") {
		t.Errorf("ambiguous error = %v, want ids [1 2]", err)
	}

	// Missing path.
	f = open()
	_, err = parseInput(context.Background(), zipPath, f, "missing.txt", nil)
	f.Close()
	if err == nil || !strings.Contains(err.Error(), "entry not found") {
		t.Errorf("missing error = %v", err)
	}

	// Non-zip input.
	txtPath := filepath.Join(dir, "notes.txt")
	os.WriteFile(txtPath, []byte("plain"), 0o644)
	f, err = os.Open(txtPath)
	if err != nil {
		t.Fatalf("open txt: %v", err)
	}
	defer f.Close()
	if _, err = parseInput(context.Background(), txtPath, f, "notes.txt", nil); err == nil || !strings.Contains(err.Error(), "requires a zip archive") {
		t.Errorf("non-zip error = %v", err)
	}
}
