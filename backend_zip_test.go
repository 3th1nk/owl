package owl

// ZIP container and recursive attachment parsing tests: the EML fixture
// carries an attached XLSX (real bytes from testdata) whose content must fold
// into the parent IR as an attachment subtree when recursion is enabled.

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// buildEMLWithAttachments builds a simple MIME mail with the given binary
// attachments (base64-free: raw bodies via application/octet-stream).
func buildEMLWithAttachments(t *testing.T, atts map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("From: sender@example.com\r\nTo: rcpt@example.com\r\nSubject: 财务邮件\r\n")
	buf.WriteString("MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=BOUND\r\n\r\n")
	buf.WriteString("--BOUND\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n请查收附件。\r\n")
	for name, data := range atts {
		buf.WriteString("--BOUND\r\nContent-Type: application/octet-stream\r\n")
		buf.WriteString("Content-Disposition: attachment; filename=\"" + name + "\"\r\n")
		buf.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
		buf.Write(data)
		buf.WriteString("\r\n")
	}
	buf.WriteString("--BOUND--\r\n")
	return buf.Bytes()
}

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

func TestRecursionEMLAttachment(t *testing.T) {
	xlsx, err := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	if err != nil {
		t.Fatalf("attachment payload: %v", err)
	}
	eml := buildEMLWithAttachments(t, map[string][]byte{"quotes.xlsx": xlsx})

	// Recursion off (default): the attachment stays media, content not merged.
	off, err := Parse(t.Context(), NewSource("mail.eml", bytes.NewReader(eml)))
	if err != nil {
		t.Fatalf("Parse off: %v", err)
	}
	merged := false
	Walk(off, func(n *Node) bool {
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupAttachment {
			merged = true
		}
		return true
	})
	if merged {
		t.Errorf("attachment subtree present with recursion disabled")
	}

	// Recursion on: the XLSX folds in as an attachment subtree with tables.
	on, err := Parse(t.Context(), NewSource("mail.eml", bytes.NewReader(eml)),
		WithRecursion(2), WithResourceStore(&mapStore{}))
	if err != nil {
		t.Fatalf("Parse on: %v", err)
	}
	var groups, tables int
	var anchorage bool
	Walk(on, func(n *Node) bool {
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupAttachment {
			groups++
			if n.Group.Label == "quotes.xlsx" && n.Prov[0].Locators[0].Value == "attachment:quotes.xlsx" {
				anchorage = true
			}
		}
		if n.Type == LabelTable {
			tables++
		}
		return true
	})
	if groups != 1 || !anchorage {
		t.Errorf("attachment groups = %d anchored = %v; want 1 anchored group", groups, anchorage)
	}
	if tables == 0 {
		t.Errorf("attachment tables not merged (tables = 0)")
	}
	// Provenance: every table inside the attachment carries the anchor.
	Walk(on, func(n *Node) bool {
		if n.Type != LabelTable {
			return true
		}
		found := false
		for i := range n.Prov {
			for _, l := range n.Prov[i].Locators {
				if l.Value == "attachment:quotes.xlsx" {
					found = true
				}
			}
		}
		if !found {
			t.Errorf("merged table lost the attachment anchor")
		}
		return false
	})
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
// deferred restore granted +1 per failure).
func TestRecursionDepthNotInflatedByFailure(t *testing.T) {
	inner := buildZIP(t, map[string][]byte{"inner.txt": []byte("inner content")})
	base := buildZIP(t, map[string][]byte{"nested/inner.zip": inner})
	withBroken := buildZIP(t, map[string][]byte{
		"broken.pdf":       []byte("%PDF-1.7 garbage not a real pdf"),
		"nested/inner.zip": inner,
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

// TestRecursionGroupContainsContentAndTree: the attachment group actually
// contains the merged content (not an empty shell beside it), and no node's
// Children list carries duplicates (Codex-reported: explicit Children remap
// plus AddChild appended every merged child twice, and top-level content
// landed on the document root instead of the group).
func TestRecursionGroupContainsContentAndTree(t *testing.T) {
	xlsx, _ := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	eml := buildEMLWithAttachments(t, map[string][]byte{"quotes.xlsx": xlsx})
	doc, err := Parse(t.Context(), NewSource("mail.eml", bytes.NewReader(eml)), WithRecursion(2))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var group *Node
	dups := 0
	Walk(doc, func(n *Node) bool {
		seen := map[NodeID]bool{}
		for _, c := range n.Children {
			if seen[c] {
				dups++
			}
			seen[c] = true
		}
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupAttachment {
			group = n
		}
		return true
	})
	if dups != 0 {
		t.Errorf("%d duplicated child entries in Children lists", dups)
	}
	if group == nil {
		t.Fatal("attachment group missing")
	}
	if len(group.Children) == 0 {
		t.Fatal("attachment group is empty — merged content landed outside it")
	}
	// The merged tables must be descendants of the group.
	under := 0
	var cnt func(id NodeID)
	cnt = func(id NodeID) {
		n := doc.Node(id)
		if n.Type == LabelTable {
			under++
		}
		for _, c := range n.Children {
			cnt(c)
		}
	}
	for _, c := range group.Children {
		cnt(c)
	}
	if under == 0 {
		t.Errorf("attachment group contains no tables (content attached elsewhere)")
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
