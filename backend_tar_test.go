package owl

// TAR container backend tests: the entry listing in archive order (tar.part
// nodes, the tar.entries root attribute, the 200-entry cap with Inspect and
// ParseEntry reaching past it) and attachment recursion through nested
// archives, for plain and gzip-compressed tar alike.

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

// tarListing returns the text and the anchor of every tar listing node.
func tarListing(doc *Document) (names, anchors []string) {
	Walk(doc, func(n *Node) bool {
		if n.Attrs["tar.part"] == "entry" {
			names = append(names, n.Text)
			if len(n.Prov) > 0 && len(n.Prov[0].Locators) > 0 {
				anchors = append(anchors, n.Prov[0].Locators[0].Value)
			}
		}
		return true
	})
	return names, anchors
}

func TestParseTARListing(t *testing.T) {
	entries := []tarFile{
		{name: "b.txt", data: []byte("second")},
		{name: "sub/", dir: true},
		{name: "a.txt", data: []byte("first")},
		{name: "empty.txt"},
	}
	for name, data := range map[string][]byte{
		"arch.tar":    buildTARArchive(t, false, entries...),
		"arch.tar.gz": buildTARArchive(t, true, entries...),
	} {
		doc, err := Parse(t.Context(), NewSource(name, bytes.NewReader(data)))
		if err != nil {
			t.Fatalf("%s: Parse: %v", name, err)
		}
		if doc.Format != FormatTAR {
			t.Fatalf("%s: format = %v, want tar", name, doc.Format)
		}
		if doc.Source.MIME != "application/x-tar" {
			t.Errorf("%s: MIME = %q, want application/x-tar", name, doc.Source.MIME)
		}
		// Archive order: b.txt precedes a.txt although it sorts later.
		names, anchors := tarListing(doc)
		if strings.Join(names, "|") != "b.txt (6 bytes)|a.txt (5 bytes)" {
			t.Errorf("%s: listing = %v, want b.txt then a.txt (directory and empty file skipped)", name, names)
		}
		if strings.Join(anchors, "|") != "tar-entry:b.txt|tar-entry:a.txt" {
			t.Errorf("%s: anchors = %v", name, anchors)
		}
		Walk(doc, func(n *Node) bool {
			if n.Attrs["tar.part"] == "entry" && n.Layer != LayerNotes {
				t.Errorf("%s: listing node %q in layer %q, want notes", name, n.Text, n.Layer)
			}
			return true
		})
		if got := doc.Node(doc.Root).Attrs["tar.entries"]; got != 4 {
			t.Errorf("%s: tar.entries = %v, want 4", name, got)
		}
	}
}

func TestParseTARListingCap(t *testing.T) {
	var entries []tarFile
	for i := 0; i < 220; i++ {
		entries = append(entries, tarFile{fmt.Sprintf("f%03d.txt", i), []byte(fmt.Sprintf("content-%03d", i)), false})
	}
	data := buildTARArchive(t, true, entries...)
	doc, err := Parse(t.Context(), NewSource("arch.tar.gz", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if names, _ := tarListing(doc); len(names) != 200 {
		t.Errorf("listed entries = %d, want the 200 cap", len(names))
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
		doc, err := ParseEntry(t.Context(), NewSource("arch.tar.gz", bytes.NewReader(data)), tc.id)
		if err != nil {
			t.Fatalf("ParseEntry(%d): %v", tc.id, err)
		}
		if got := collectText(doc); !strings.Contains(got, tc.want) {
			t.Errorf("ParseEntry(%d) text = %q, want %q", tc.id, got, tc.want)
		}
		requireIR(t, doc)
	}
}

// TestParseTARNestedRecursion: a tar.gz container folds its entries in as
// attachment content subtrees under WithRecursion; nested archives recurse
// once the depth budget reaches them, exactly like the zip backend.
func TestParseTARNestedRecursion(t *testing.T) {
	xlsx, err := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	innerZIP := buildZIP(t, map[string][]byte{"inner.txt": []byte("inner zip content")})
	innerTAR := buildTARArchive(t, true, tarFile{"inner2.txt", []byte("inner tar content"), false})
	outer := buildTARArchive(t, true,
		tarFile{"报价单.xlsx", xlsx, false},
		tarFile{"nested/inner.zip", innerZIP, false},
		tarFile{"nested/inner.tar.gz", innerTAR, false},
	)
	count := func(depth int) (tables, zipTxt, tarTxt int) {
		doc, err := Parse(t.Context(), NewSource("outer.tar.gz", bytes.NewReader(outer)), WithRecursion(depth))
		if err != nil {
			t.Fatalf("Parse (depth %d): %v", depth, err)
		}
		Walk(doc, func(n *Node) bool {
			if n.Type == LabelTable {
				tables++
			}
			if n.Type == LabelText {
				if strings.Contains(n.Text, "inner zip content") {
					zipTxt++
				}
				if strings.Contains(n.Text, "inner tar content") {
					tarTxt++
				}
			}
			return true
		})
		return tables, zipTxt, tarTxt
	}
	// depth 1: the xlsx folds in; the nested archives stay media.
	if tables, zipTxt, tarTxt := count(1); tables == 0 || zipTxt != 0 || tarTxt != 0 {
		t.Errorf("depth 1: tables = %d, nested zip/tar text = %d/%d; want xlsx merged and no nested content", tables, zipTxt, tarTxt)
	}
	if tables, zipTxt, tarTxt := count(2); tables == 0 || zipTxt != 1 || tarTxt != 1 {
		t.Errorf("depth 2: tables = %d, nested zip/tar text = %d/%d; want 1/1 nested contents merged", tables, zipTxt, tarTxt)
	}
}
