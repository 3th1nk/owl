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
