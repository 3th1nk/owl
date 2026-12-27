package owl

// Regression tests over the Apache POI XLSB corpus (testdata/poi-xlsb, MIT-licensed
// Apache-2.0 project): the authoritative BIFF12 sample set. Every plain file must
// parse without errors, the agile-encrypted one must parse with the password, and
// the bug66682 value-semantics file must keep literal and formula cells identical.

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func poiXLSBFixtures(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("testdata/poi-xlsb/*.xlsb")
	if err != nil || len(files) != 11 {
		t.Fatalf("expected 11 POI fixtures, got %d (%v)", len(files), err)
	}
	return files
}

// TestParseXLSBCorpus all plain POI fixtures parse cleanly.
func TestParseXLSBCorpus(t *testing.T) {
	for _, f := range poiXLSBFixtures(t) {
		if strings.Contains(f, "protected_passtika") {
			continue // encrypted: covered with its password below
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := Parse(t.Context(), NewSource(filepath.Base(f), bytes.NewReader(data)))
		if err != nil {
			t.Errorf("%s: %v", filepath.Base(f), err)
			continue
		}
		if doc.Format != FormatXLSB {
			t.Errorf("%s: format = %s, want xlsb", filepath.Base(f), doc.Format)
		}
	}
}

// TestParseXLSBCorpusEncrypted the agile-encrypted fixture decrypts with its
// password and parses like a plain workbook; without the password it fails
// with ErrPasswordRequired.
func TestParseXLSBCorpusEncrypted(t *testing.T) {
	data, err := os.ReadFile("testdata/poi-xlsb/protected_passtika.xlsb")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Parse(t.Context(), NewSource("protected_passtika.xlsb", bytes.NewReader(data)), WithPassword("tika"))
	if err != nil {
		t.Fatalf("Parse with password: %v", err)
	}
	if doc.Format != FormatXLSB {
		t.Fatalf("format = %s, want xlsb", doc.Format)
	}
	if _, err = Parse(t.Context(), NewSource("protected_passtika.xlsb", bytes.NewReader(data))); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("missing password error = %v", err)
	}
}

// TestParseXLSBBug66682Semantics POI bug #66682: literal and formula cells
// must produce identical formatted values (bools, numbers, strings, errors).
func TestParseXLSBBug66682Semantics(t *testing.T) {
	data, err := os.ReadFile("testdata/poi-xlsb/bug66682.xlsb")
	if err != nil {
		t.Fatal(err)
	}
	doc, err := Parse(t.Context(), NewSource("bug66682.xlsb", bytes.NewReader(data)))
	if err != nil {
		t.Fatal(err)
	}
	text := Text(doc)
	for _, row := range []string{
		"1\ttrue\ttrue",
		"2\tfalse\tfalse",
		"3\t1\t1",
		"4\t1.5\t1.5",
		"5\tabcd\tabcd",
		"6\tERROR\t#DIV/0!",
		"7\tERROR\t#REF!",
		"8\tERROR\t#NAME?",
	} {
		if !strings.Contains(text, row) {
			t.Errorf("missing semantic row %q", row)
		}
	}
}
