package owl

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

func TestParseMHTML(t *testing.T) {
	data := "MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"boundary42\"\r\n" +
		"Content-Location: http://example.com/page.html\r\n\r\n" +
		"--boundary42\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"Content-Transfer-Encoding: quoted-printable\r\n" +
		"Content-Location: http://example.com/page.html\r\n\r\n" +
		"<html><head><title>Test Page</title></head><body><h1>Hello MHTML</h1><p>Body=20text=20=E4=BD=A0=E5=A5=BD</p></body></html>\r\n" +
		"--boundary42\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-Location: http://example.com/a.png\r\n\r\n" +
		"iVBORw0KGgo=\r\n" +
		"--boundary42--\r\n"
	doc := parseSource(t, "page.mht", data)
	if doc.Format != FormatMHTML {
		t.Fatalf("Format = %q, want mhtml", doc.Format)
	}
	if doc.Source.MIME != "multipart/related" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	var sb strings.Builder
	hasTitle := false
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle && n.Text == "Test Page" {
			hasTitle = true
		}
		if n.Text != "" {
			sb.WriteString(n.Text + "\n")
		}
		return true
	})
	text := sb.String()
	if !hasTitle {
		t.Errorf("missing HTML title: %q", text)
	}
	if !strings.Contains(text, "Hello MHTML") || !strings.Contains(text, "你好") {
		t.Errorf("missing body text: %q", text)
	}
	if doc.Node(doc.Root).Attrs["mhtml.mode"] != "html" {
		t.Errorf("mhtml.mode = %v", doc.Node(doc.Root).Attrs["mhtml.mode"])
	}
}

// TestParseMHTMLArchiveImages verifies that MHTML archive images are resolved by
// relative Content-Location and cid:Content-ID and written to ResourceStore
// through the HTML media path.
func TestParseMHTMLArchiveImages(t *testing.T) {
	data := "MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"b1\"\r\n" +
		"Content-Location: http://example.com/dir/page.html\r\n\r\n" +
		"--b1\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"Content-Location: http://example.com/dir/page.html\r\n\r\n" +
		`<html><body><p>Body<img src="a.png"/><img src="cid:img1@example"/><img src="missing.png"/></p></body></html>` + "\r\n" +
		"--b1\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"Content-Location: http://example.com/dir/a.png\r\n\r\n" +
		"iVBORw0KGgo=\r\n" +
		"--b1\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-ID: <img1@example>\r\n\r\n" +
		"CIDBYTES\r\n" +
		"--b1--\r\n"
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("page.mht", bytes.NewReader([]byte(data))), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Media) != 3 {
		t.Fatalf("Media count = %d, want 3: %+v", len(doc.Media), doc.Media)
	}
	// Relative URL resolution matches Content-Location.
	m0 := doc.Media[0]
	if m0.Ref != "stored/a.png" || m0.MIMEType != "image/png" {
		t.Errorf("relative URL image media mismatch: %+v", m0)
	}
	if got := store.written["a.png"]; !bytes.Equal(got, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		t.Errorf("a.png written bytes mismatch: %x", got)
	}
	// cid: matches Content-ID (angle brackets stripped).
	m1 := doc.Media[1]
	if m1.Ref != "stored/img1@example" || !bytes.Equal(store.written["img1@example"], []byte("CIDBYTES")) {
		t.Errorf("cid image media mismatch: %+v: %q", m1, store.written["img1@example"])
	}
	// Unmatched images keep the original src.
	if doc.Media[2].Ref != "missing.png" {
		t.Errorf("unmatched image Ref = %q", doc.Media[2].Ref)
	}
}

func TestParseMHTMLPlainFallback(t *testing.T) {
	data := "MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
		"Plain MHTML text body\r\n"
	doc := parseSource(t, "plain.mhtml", data)
	if doc.Node(doc.Root).Attrs["mhtml.mode"] != "text" {
		t.Errorf("mhtml.mode = %v", doc.Node(doc.Root).Attrs["mhtml.mode"])
	}
	if !strings.Contains(Text(doc), "Plain MHTML text body") {
		t.Errorf("missing body text: %q", Text(doc))
	}
}

func TestParseEML(t *testing.T) {
	data := "From: =?UTF-8?B?5byg5LiJ?= <zhang@example.com>\r\n" +
		"To: li@example.com\r\n" +
		"Subject: =?UTF-8?B?5rWL6K+V6YKu5Lu2?=\r\n" +
		"Date: Wed, 17 Dec 2025 10:00:00 +0800\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/alternative; boundary=\"alt\"\r\n\r\n" +
		"--alt\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nPlain text body\r\n" +
		"--alt\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		"<html><body><h2>Section Title</h2><p>HTML Body</p></body></html>\r\n" +
		"--alt--\r\n"
	doc := parseSource(t, "mail.eml", data)
	if doc.Format != FormatEML {
		t.Fatalf("Format = %q, want eml", doc.Format)
	}
	if doc.Source.MIME != "message/rfc822" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	root := doc.Node(doc.Root)
	if root.Attrs["eml.subject"] != "测试邮件" {
		t.Errorf("subject = %v", root.Attrs["eml.subject"])
	}
	if root.Attrs["eml.from"] != "张三 <zhang@example.com>" {
		t.Errorf("from = %v", root.Attrs["eml.from"])
	}
	if root.Attrs["eml.date"] != "Wed, 17 Dec 2025 10:00:00 +0800" {
		t.Errorf("date = %v", root.Attrs["eml.date"])
	}
	if root.Attrs["eml.mode"] != "html" {
		t.Errorf("eml.mode = %v", root.Attrs["eml.mode"])
	}
	var sb strings.Builder
	hasTitle := false
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelTitle && n.Text == "测试邮件" {
			hasTitle = true
		}
		if n.Text != "" {
			sb.WriteString(n.Text + "\n")
		}
		return true
	})
	text := sb.String()
	if !hasTitle {
		t.Errorf("Subject did not produce title node: %q", text)
	}
	if !strings.Contains(text, "Section Title") || !strings.Contains(text, "HTML Body") {
		t.Errorf("missing HTML body: %q", text)
	}
	if strings.Contains(text, "Plain text body") {
		t.Errorf("should prefer HTML body over plain text: %q", text)
	}
}

func TestParseEMLPlain(t *testing.T) {
	data := "From: a@example.com\r\nSubject: Plain Mail\r\n\r\nParagraph 1\r\n\r\nParagraph 2\r\n"
	doc := parseSource(t, "plain.eml", data)
	if got := doc.Node(doc.Root).Attrs["eml.mode"]; got != "text" {
		t.Errorf("eml.mode = %v", got)
	}
	txt := Text(doc)
	if !strings.Contains(txt, "Paragraph 1") || !strings.Contains(txt, "Paragraph 2") {
		t.Errorf("missing body text: %q", txt)
	}
}

// TestParseMHTMLRootBaseSrcset verifies MHTML multipart/related start root-part
// selection, HTML <base href> relative resolution, and img srcset archive
// fallback (matching DocVortex).
func TestParseMHTMLRootBaseSrcset(t *testing.T) {
	data := "MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"b2\"; start=\"main@id\"\r\n\r\n" +
		"--b2\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"Content-ID: <wrong@id>\r\n" +
		"Content-Location: http://example.com/wrong.html\r\n\r\n" +
		"<html><body><p>Wrong root text</p></body></html>\r\n" +
		"--b2\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"Content-ID: <main@id>\r\n" +
		"Content-Location: http://example.com/dir/page.html\r\n\r\n" +
		`<html><head><base href="http://example.com/sub/"/></head><body><p>Main body text<img src="pic.png"/><img src="fallback.png" srcset="fallback.png 1x, real.png 2x"/></p></body></html>` + "\r\n" +
		"--b2\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Location: http://example.com/sub/pic.png\r\n\r\n" +
		"PIC\r\n" +
		"--b2\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-Location: http://example.com/sub/real.png\r\n\r\n" +
		"REAL\r\n" +
		"--b2--\r\n"
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("page.mht", bytes.NewReader([]byte(data))), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "Main body text") || strings.Contains(txt, "Wrong root text") {
		t.Errorf("start root part selection mismatch: %q", txt)
	}
	if len(doc.Media) != 2 {
		t.Fatalf("Media count = %d, want 2: %+v", len(doc.Media), doc.Media)
	}
	if doc.Media[0].Ref != "stored/pic.png" || string(store.written["pic.png"]) != "PIC" {
		t.Errorf("base href image resolution mismatch: %+v %q", doc.Media[0], store.written["pic.png"])
	}
	if doc.Media[1].Ref != "stored/real.png" || string(store.written["real.png"]) != "REAL" {
		t.Errorf("srcset fallback image resolution mismatch: %+v %q", doc.Media[1], store.written["real.png"])
	}
}

func TestEMLAttachments(t *testing.T) {
	pdfBytes := []byte("%PDF-1.4 attachment payload 1234567890")
	b64 := base64.StdEncoding.EncodeToString(pdfBytes)
	data := "From: a@example.com\r\n" +
		"Subject: Attachments\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"BOUND\"\r\n\r\n" +
		"--BOUND\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nBody text here.\r\n" +
		"--BOUND\r\nContent-Type: application/pdf; name=\"report.pdf\"\r\n" +
		"Content-Disposition: attachment; filename=\"report.pdf\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\n" + b64 + "\r\n" +
		"--BOUND\r\nContent-Type: message/rfc822\r\n" +
		"Content-Disposition: inline; filename=\"forwarded.eml\"\r\n\r\n" +
		"Subject: Nested\r\nMIME-Version: 1.0\r\nContent-Type: text/plain\r\n\r\ninner body\r\n" +
		"--BOUND--\r\n"
	doc := parseSource(t, "mail.eml", data)

	// Two media entries: the PDF attachment and the attached message.
	if len(doc.Media) != 2 {
		t.Fatalf("Media count = %d, want 2 (%+v)", len(doc.Media), doc.Media)
	}
	m0, m1 := doc.Media[0], doc.Media[1]
	if m0.Name != "report.pdf" || m0.MIMEType != "application/pdf" {
		t.Errorf("media[0] = %+v", m0)
	}
	if m0.Size != int64(len(pdfBytes)) {
		t.Errorf("media[0].Size = %d, want %d", m0.Size, len(pdfBytes))
	}
	if m1.Name != "forwarded.eml" || m1.MIMEType != "message/rfc822" {
		t.Errorf("media[1] = %+v", m1)
	}
	sum := sha256.Sum256(pdfBytes)
	if m0.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("media[0].SHA256 mismatch")
	}

	// Notes-layer attachment nodes carry the file name and the media ref.
	var attNodes []*Node
	Walk(doc, func(n *Node) bool {
		if n.Attrs != nil && n.Attrs["eml.part"] == "attachment" {
			attNodes = append(attNodes, n)
		}
		return true
	})
	if len(attNodes) != 2 {
		t.Fatalf("attachment nodes = %d, want 2", len(attNodes))
	}
	if attNodes[0].Layer != LayerNotes || attNodes[0].Text != "report.pdf" || attNodes[0].Media == nil || attNodes[0].Media.Index != 0 {
		t.Errorf("attachment node[0] = %+v media %+v", attNodes[0], attNodes[0].Media)
	}
	if attNodes[1].Media == nil || attNodes[1].Media.Index != 1 {
		t.Errorf("attachment node[1] media %+v", attNodes[1].Media)
	}

	// Body text and attachment names both surface in the text projection.
	txt := Text(doc)
	if !strings.Contains(txt, "Body text here.") {
		t.Errorf("missing body text")
	}
	if !strings.Contains(txt, "report.pdf") || !strings.Contains(txt, "forwarded.eml") {
		t.Errorf("missing attachment names in text projection")
	}

	// The attached message's own body stays out of the outer body (it is
	// attachment payload), matching the pre-existing body-selection contract:
	// the outer body is the first text part.
	if strings.HasPrefix(strings.TrimSpace(txt), "inner body") {
		t.Errorf("attached message body leaked into the document body head")
	}
}

func TestEMLAttachmentsMediaDir(t *testing.T) {
	pdfBytes := []byte("%PDF-1.4 attachment payload 1234567890")
	data := "From: a@example.com\r\n" +
		"Subject: Attachments\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"BOUND\"\r\n\r\n" +
		"--BOUND\r\nContent-Type: text/plain\r\n\r\nBody\r\n" +
		"--BOUND\r\nContent-Type: application/pdf\r\n" +
		"Content-Disposition: attachment; filename=\"report.pdf\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(pdfBytes) + "\r\n" +
		"--BOUND--\r\n"
	dir := t.TempDir()
	doc, err := Parse(t.Context(), NewSource("mail.eml", bytes.NewReader([]byte(data))), WithMediaDir(dir))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc.Media) != 1 || doc.Media[0].Ref == "" {
		t.Fatalf("media = %+v", doc.Media)
	}
	written, err := os.ReadFile(doc.Media[0].Ref)
	if err != nil {
		t.Fatalf("read stored attachment %q: %v", doc.Media[0].Ref, err)
	}
	if !bytes.Equal(written, pdfBytes) {
		t.Errorf("stored attachment bytes differ from the MIME payload")
	}
}

// TestEMLInlineCIDImages verifies that inline images referenced from the HTML
// body by cid: URL resolve to their MIME part and register through the HTML
// media path, while a part carrying an attachment disposition stays on the
// attachment path (its payload is not registered twice).
func TestEMLInlineCIDImages(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\ninline payload")
	att := []byte("attachment payload")
	data := "From: a@example.com\r\n" +
		"Subject: Inline\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"REL\"; type=\"text/html\"\r\n\r\n" +
		"--REL\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		"<html><body><p>Body <img src=\"cid:logo@example.com\" alt=\"Logo\"/><img src=\"cid:doc@example.com\"/></p></body></html>\r\n" +
		"--REL\r\nContent-Type: image/png\r\nContent-ID: <logo@example.com>\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(png) + "\r\n" +
		"--REL\r\nContent-Type: image/png\r\nContent-ID: <doc@example.com>\r\n" +
		"Content-Disposition: attachment; filename=\"doc.png\"\r\n" +
		"Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString(att) + "\r\n" +
		"--REL--\r\n"
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("mail.eml", bytes.NewReader([]byte(data))), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// The attachment is registered before the body, then the two body images in
	// document order: the inline one resolved, the attachment-disposition one
	// left as an unresolved reference.
	if len(doc.Media) != 3 {
		t.Fatalf("Media count = %d, want 3: %+v", len(doc.Media), doc.Media)
	}
	if m := doc.Media[0]; m.Name != "doc.png" || m.Size != int64(len(att)) {
		t.Errorf("attachment media = %+v", m)
	}
	sum := sha256.Sum256(png)
	inline := doc.Media[1]
	if inline.MIMEType != "image/png" || inline.Size != int64(len(png)) || inline.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("inline media = %+v", inline)
	}
	if !bytes.Equal(store.written["logo@example.com"], png) {
		t.Errorf("stored inline bytes = %q", store.written["logo@example.com"])
	}
	if m := doc.Media[2]; m.Ref != "cid:doc@example.com" || m.Size != 0 {
		t.Errorf("unresolved media = %+v", m)
	}
	var pics []*Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics = append(pics, n)
		}
		return true
	})
	if len(pics) != 2 {
		t.Fatalf("picture nodes = %d, want 2", len(pics))
	}
	if pics[0].Media == nil || pics[0].Media.Index != 1 || pics[0].Media.Desc != "Logo" {
		t.Errorf("picture[0] media = %+v", pics[0].Media)
	}
	if pics[1].Media == nil || pics[1].Media.Index != 2 {
		t.Errorf("picture[1] media = %+v", pics[1].Media)
	}
}

// TestEMLHTMLAlternativeSelection: within the first multipart/alternative the
// last usable HTML wins (mail clients render the richest alternative), even
// when another HTML part appears earlier in document order.
func TestEMLHTMLAlternativeSelection(t *testing.T) {
	data := "From: a@example.com\r\n" +
		"Subject: Alt\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=\"MIX\"\r\n\r\n" +
		"--MIX\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		"<html><body><p>Stray html (forwarded)</p></body></html>\r\n" +
		"--MIX\r\nContent-Type: multipart/alternative; boundary=\"ALT\"\r\n\r\n" +
		"--ALT\r\nContent-Type: text/plain\r\n\r\nPlain body\r\n" +
		"--ALT\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		"<html><body><p>Alternative body</p></body></html>\r\n" +
		"--ALT--\r\n" +
		"--MIX--\r\n"
	doc := parseSource(t, "alt.eml", data)
	if doc.Node(doc.Root).Attrs["eml.mode"] != "html" {
		t.Fatalf("eml.mode = %v", doc.Node(doc.Root).Attrs["eml.mode"])
	}
	txt := Text(doc)
	if !strings.Contains(txt, "Alternative body") {
		t.Errorf("alternative HTML not selected: %q", txt)
	}
	if strings.Contains(txt, "Stray html") {
		t.Errorf("stray earlier HTML part won: %q", txt)
	}
	if strings.Contains(txt, "Plain body") {
		t.Errorf("plain part leaked into html mode: %q", txt)
	}
}
