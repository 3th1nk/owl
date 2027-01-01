package owl

// Attachment recursive parsing over EML fixtures: attached documents (real
// XLSX bytes from testdata) fold into the parent IR under an attachment group
// when recursion is enabled and stay media otherwise. The EML builder is
// shared with the attachment, encryption and combination-matrix suites.

import (
	"bytes"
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
