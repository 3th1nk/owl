package owl

import (
	"archive/zip"
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

// testPNG is a valid minimal 1x1 PNG byte stream (used for archive image tests).
func testPNG(t *testing.T) []byte {
	t.Helper()
	b, err := hex.DecodeString("89504e470d0a1a0a0000000d4948445200000001000000010802000000907753de0000000c49444154789c63f8cfc0000003010100c9fe92ef0000000049454e44ae426082")
	if err != nil {
		t.Fatalf("hex: %v", err)
	}
	return b
}

func buildTestEPUB(t *testing.T) []byte {
	t.Helper()
	entries := []struct {
		name, body string
		stored     bool
	}{
		{"mimetype", "application/epub+zip", true},
		{"META-INF/container.xml", `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`, false},
		{"OEBPS/content.opf", `<?xml version="1.0" encoding="utf-8"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Test Book</dc:title></metadata><manifest><item id="ch1" href="text/ch1.xhtml" media-type="application/xhtml+xml"/><item id="ch2" href="text/ch2.xhtml" media-type="application/xhtml+xml"/><item id="aux" href="text/aux.xhtml" media-type="application/xhtml+xml"/><item id="img1" href="images/a.png" media-type="image/png"/></manifest><spine><itemref idref="ch1"/><itemref idref="ch2"/><itemref idref="aux" linear="no"/></spine></package>`, false},
		{"OEBPS/images/a.png", string(testPNG(t)), false},
		{"OEBPS/text/ch1.xhtml", `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml"><head><title>Chapter One Title</title></head><body><h1>Chapter One</h1><p>Chapter one body<img src="../images/a.png" alt="illustration"/></p></body></html>`, false},
		{"OEBPS/text/ch2.xhtml", `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml" xmlns:epub="http://www.idpf.org/2007/ops"><head><title>Chapter Two Title</title></head><body><h2>Chapter Two</h2><p>Chapter two body<a epub:type="noteref" href="#fn1">[1]</a></p><aside epub:type="footnote" id="fn1"><p>Chapter two footnote</p></aside></body></html>`, false},
		{"OEBPS/text/aux.xhtml", `<?xml version="1.0" encoding="utf-8"?><html xmlns="http://www.w3.org/1999/xhtml"><body><p>Auxiliary content</p></body></html>`, false},
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		if e.stored {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip.CreateHeader: %v", err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatalf("write %s: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	return buf.Bytes()
}

func TestParseEPUB(t *testing.T) {
	doc := parseSourceBytes(t, "book.epub", buildTestEPUB(t))
	if doc.Format != FormatEPUB {
		t.Fatalf("format = %q, want epub", doc.Format)
	}
	if doc.Source.MIME != "application/epub+zip" {
		t.Errorf("MIME = %q", doc.Source.MIME)
	}
	if got := doc.Node(doc.Root).Attrs["epub.title"]; got != "Test Book" {
		t.Errorf("epub.title = %v", got)
	}
	var texts []string
	Walk(doc, func(n *Node) bool {
		if n.Text != "" {
			texts = append(texts, string(n.Type)+":"+n.Text)
		}
		return true
	})
	joined := strings.Join(texts, "|")
	if !strings.Contains(joined, "title:Test Book") {
		t.Errorf("missing book title: %q", joined)
	}
	i1 := strings.Index(joined, "Chapter One")
	i2 := strings.Index(joined, "Chapter Two")
	if i1 < 0 || i2 < 0 || i1 > i2 {
		t.Errorf("chapter order/content = %q", joined)
	}
	if !strings.Contains(joined, "Chapter one body") || !strings.Contains(joined, "Chapter two body") {
		t.Errorf("missing chapter body: %q", joined)
	}
	if strings.Contains(joined, "Auxiliary content") {
		t.Errorf("linear=no chapter should not enter reading order: %q", joined)
	}
	if strings.Contains(joined, "Chapter One Title") || strings.Contains(joined, "Chapter Two Title") {
		t.Errorf("chapter <title> should not be emitted twice: %q", joined)
	}
	// Heading nodes: book title L1 + chapter h1 (HTML backend convention: title) / h2 (section_header).
	if !strings.Contains(joined, ":Chapter One|") || !strings.Contains(joined, "section_header:Chapter Two") {
		t.Errorf("chapter heading types = %q", joined)
	}
	// EPUB footnotes (epub:type=footnote) go to the notes layer, not the body flow.
	var noteOK, bodyLeak bool
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerNotes && n.Text == "Chapter two footnote" && n.Attrs["html.part"] == "footnote" {
			noteOK = true
		}
		if n.Layer != LayerNotes && strings.Contains(n.Text, "Chapter two footnote") {
			bodyLeak = true
		}
		return true
	})
	if !noteOK {
		t.Error("EPUB footnote not routed to notes layer (html.part=footnote)")
	}
	if bodyLeak {
		t.Error("footnote text should not remain in body nodes")
	}
}

// TestParseEPUBArchiveImages verifies EPUB chapter images resolve relative paths
// and are written to ResourceStore (Media.Ref/metadata backfill + picture nodes;
// without a store, the in-package path is kept).
func TestParseEPUBArchiveImages(t *testing.T) {
	data := buildTestEPUB(t)

	// No store: Ref keeps the normalized in-package path.
	doc := parseSourceBytes(t, "book.epub", data)
	if len(doc.Media) != 1 || doc.Media[0].Ref != "OEBPS/images/a.png" {
		t.Fatalf("without store, Media = %+v", doc.Media)
	}
	var pics int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
			if n.Media == nil || n.Media.Index != 0 {
				t.Errorf("picture ref = %+v", n.Media)
			}
		}
		return true
	})
	if pics != 1 {
		t.Errorf("picture node count = %d, want 1", pics)
	}

	// With store: bytes written, metadata backfilled.
	store := newMemStore()
	doc2, err := Parse(t.Context(), NewSource("book.epub", bytes.NewReader(data)), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(doc2.Media) != 1 {
		t.Fatalf("Media count = %d", len(doc2.Media))
	}
	m := doc2.Media[0]
	if m.Ref != "stored/a.png" || m.Name != "a.png" || m.MIMEType != "image/png" {
		t.Errorf("Media metadata = %+v", m)
	}
	if got := store.written["a.png"]; !bytes.Equal(got, testPNG(t)) {
		t.Errorf("written bytes mismatch: %d bytes", len(got))
	}
	if m.Size != int64(len(testPNG(t))) || m.SHA256 == "" {
		t.Errorf("Size/SHA256 not backfilled: %+v", m)
	}
}

// TestParseEPUBSVGSpine verifies text and image projection for a standalone SVG
// spine item (image/svg+xml) (minimal counterpart of DocVortex convert_svg_spine).
func TestParseEPUBSVGSpine(t *testing.T) {
	entries := map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
		"OEBPS/content.opf":      `<?xml version="1.0" encoding="utf-8"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>SVG Book</dc:title></metadata><manifest><item id="svg1" href="text/page.svg" media-type="image/svg+xml"/><item id="img1" href="images/a.png" media-type="image/png"/></manifest><spine><itemref idref="svg1"/></spine></package>`,
		"OEBPS/images/a.png":     string(testPNG(t)),
		"OEBPS/text/page.svg":    `<?xml version="1.0" encoding="UTF-8"?><svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink"><title>Figure Title</title><text x="10" y="20">Label <tspan>A</tspan></text><image xlink:href="../images/a.png"/></svg>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range entries {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		if name == "mimetype" {
			hdr.Method = zip.Store
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("zip: %v", err)
		}
		w.Write([]byte(body))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip.Close: %v", err)
	}
	store := newMemStore()
	doc, err := Parse(t.Context(), NewSource("svg.epub", bytes.NewReader(buf.Bytes())), WithResourceStore(store))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	txt := collectText(doc)
	if !strings.Contains(txt, "Figure Title") || !strings.Contains(txt, "Label A") {
		t.Errorf("missing SVG text: %q", txt)
	}
	if len(doc.Media) != 1 || doc.Media[0].Ref != "stored/a.png" || !bytes.Equal(store.written["a.png"], testPNG(t)) {
		t.Errorf("SVG image media = %+v", doc.Media)
	}
	pics := 0
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		return true
	})
	if pics != 1 {
		t.Errorf("SVG picture node count = %d, want 1", pics)
	}
}

// TestParseHTMLFootnotes verifies generic HTML footnote semantics (epub:type /
// class token) go to the notes layer.
func TestParseHTMLFootnotes(t *testing.T) {
	data := `<html><head><title>Notes Page</title></head><body><p>Body paragraph</p><div class="footnote"><p>Class footnote</p></div><aside epub:type="endnote"><p>Endnote content</p></aside></body></html>`
	doc := parseSource(t, "notes.html", data)
	notes := map[string]string{}
	var bodyHasNote bool
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerNotes {
			if part, _ := n.Attrs["html.part"].(string); part != "" {
				notes[n.Text] = part
			}
		} else if strings.Contains(n.Text, "Class footnote") || strings.Contains(n.Text, "Endnote content") {
			bodyHasNote = true
		}
		return true
	})
	if notes["Class footnote"] != "footnote" || notes["Endnote content"] != "endnote" {
		t.Errorf("HTML footnote notes layer = %+v", notes)
	}
	if bodyHasNote {
		t.Error("footnote text should not remain in body")
	}
}
