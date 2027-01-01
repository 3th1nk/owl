package owl

// ZIP container backend tests: the entry listing and attachment recursion
// through nested containers (real XLSX bytes from testdata must fold into the
// parent IR as an attachment subtree when recursion is enabled).

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestParseZIPListing(t *testing.T) {
	data := buildZIP(t, map[string][]byte{"notes.txt": []byte("hello"), "data/bin.dat": {1, 2, 3}})
	doc, err := Parse(t.Context(), NewSource("arch.zip", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Format != FormatZIP {
		t.Fatalf("format = %v, want zip", doc.Format)
	}
	if !strings.Contains(collectText(doc), "notes.txt") {
		t.Errorf("entry listing missing notes.txt")
	}
}

// TestParseZIPListingArchiveOrder: the listing follows the central directory
// under the stored names — duplicate names stay separate records and nothing
// is sorted or normalized — matching Inspect and mainstream archive tools.
func TestParseZIPListingArchiveOrder(t *testing.T) {
	data := buildZIPOrdered(t, []zipFixture{
		{"b.txt", []byte("second")},
		{"sub/", nil},
		{"a.txt", []byte("first")},
		{`docs\readme.md`, []byte("stored name")},
		{"a.txt", []byte("third")},
		{"empty.txt", nil},
	})
	doc, err := Parse(t.Context(), NewSource("arch.zip", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var names, anchors []string
	Walk(doc, func(n *Node) bool {
		if n.Attrs["zip.part"] == "entry" {
			names = append(names, n.Text)
			anchors = append(anchors, n.Prov[0].Locators[0].Value)
		}
		return true
	})
	if want := "b.txt (6 bytes)|a.txt (5 bytes)|docs\\readme.md (11 bytes)|a.txt (5 bytes)"; strings.Join(names, "|") != want {
		t.Errorf("listing = %v, want archive order %s", names, want)
	}
	if want := "zip-entry:b.txt|zip-entry:a.txt|zip-entry:docs\\readme.md|zip-entry:a.txt"; strings.Join(anchors, "|") != want {
		t.Errorf("anchors = %v, want %s", anchors, want)
	}
	if got := doc.Node(doc.Root).Attrs["zip.entries"]; got != 6 {
		t.Errorf("zip.entries = %v, want 6 (every entry counted)", got)
	}
	// Inspect names the same entries in the same order.
	var listed []string
	for _, e := range inspectEntries(t, data) {
		if !e.IsDir && e.Size > 0 {
			listed = append(listed, fmt.Sprintf("%s (%d bytes)", e.Name, e.Size))
		}
	}
	if strings.Join(listed, "|") != strings.Join(names, "|") {
		t.Errorf("Inspect order %v differs from the Parse listing %v", listed, names)
	}
}

func TestRecursionZIPNested(t *testing.T) {
	xlsx, _ := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	inner := buildZIP(t, map[string][]byte{"inner.txt": []byte("inner content")})
	outer := buildZIP(t, map[string][]byte{
		"报价单.xlsx":         xlsx,
		"nested/inner.zip": inner,
	})
	// depth 1: the outer zip parses, the xlsx folds in; inner.zip is an
	// attachment whose parse would need depth 2 and stays media.
	doc, err := Parse(t.Context(), NewSource("outer.zip", bytes.NewReader(outer)), WithRecursion(1))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var tables, txt int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTable {
			tables++
		}
		if n.Type == LabelText && strings.Contains(n.Text, "inner content") {
			txt++
		}
		return true
	})
	if tables == 0 {
		t.Errorf("xlsx content not merged at depth 1")
	}
	if txt != 0 {
		t.Errorf("nested zip content merged below the depth budget")
	}
	// depth 2 reaches it.
	doc2, err := Parse(t.Context(), NewSource("outer.zip", bytes.NewReader(outer)), WithRecursion(2))
	if err != nil {
		t.Fatalf("Parse d2: %v", err)
	}
	txt = 0
	Walk(doc2, func(n *Node) bool {
		if n.Type == LabelText && strings.Contains(n.Text, "inner content") {
			txt++
		}
		return true
	})
	if txt == 0 {
		t.Errorf("nested zip content not merged at depth 2")
	}
}

// TestRecursionDepthNotInflatedByFailure: a failed attachment parse consumes
// its depth attempt exactly once — a later sibling must not inherit extra
// budget (Codex-reported: an explicit depth++ on the failure path plus the
// deferred restore granted +1 per failure). The broken sibling is stored
// first so the walk reaches it before the nested archive.
func TestRecursionDepthNotInflatedByFailure(t *testing.T) {
	inner := buildZIPOrdered(t, []zipFixture{{"inner.txt", []byte("inner content")}})
	base := buildZIPOrdered(t, []zipFixture{{"nested/inner.zip", inner}})
	withBroken := buildZIPOrdered(t, []zipFixture{
		{"broken.pdf", []byte("%PDF-1.7 garbage not a real pdf")},
		{"nested/inner.zip", inner},
	})
	parse := func(data []byte) int {
		doc, err := Parse(t.Context(), NewSource("outer.zip", bytes.NewReader(data)), WithRecursion(1))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		n := 0
		Walk(doc, func(x *Node) bool {
			if x.Type == LabelText && strings.Contains(x.Text, "inner content") {
				n++
			}
			return true
		})
		return n
	}
	if got := parse(base); got != 0 {
		t.Errorf("clean case at depth 1: inner content merges = %d, want 0", got)
	}
	if got := parse(withBroken); got != 0 {
		t.Errorf("failed sibling inflated the depth budget: inner content merges = %d, want 0 (same as clean case)", got)
	}
}

// TestRecursionChildDiagnosticsKept: child-container diagnostics (e.g. the
// nested zip's budget-exceeded event) must survive the parent's final
// diagnostics assignment (Codex-reported: parseSniffed assigned instead of
// appending, wiping merged child diagnostics).
func TestRecursionChildDiagnosticsKept(t *testing.T) {
	xlsx, _ := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	inner := buildZIP(t, map[string][]byte{"inner.txt": []byte("inner content")})
	outer := buildZIP(t, map[string][]byte{
		"报价单.xlsx":         xlsx,
		"nested/inner.zip": inner,
	})
	doc, err := Parse(t.Context(), NewSource("outer.zip", bytes.NewReader(outer)), WithRecursion(2))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// The nested zip's own sink emits the inner.txt skip event; only the child
	// document's diagnostics carry it (the outer sink's events name the zip
	// entry itself). If parseSniffed assigns instead of appends, the merged
	// child diagnostics are wiped.
	found := false
	for _, d := range doc.Diagnostics {
		if strings.Contains(d.Message, "inner.txt") {
			found = true
		}
	}
	if !found {
		t.Errorf("child-container diagnostics lost (inner.txt skip event missing): %d diagnostics", len(doc.Diagnostics))
	}
}
