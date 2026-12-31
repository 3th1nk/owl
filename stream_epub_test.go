package owl

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func collectStreamEPUB(t *testing.T, name string, raw []byte, opts ...Option) []EPUBChapter {
	t.Helper()
	var chapters []EPUBChapter
	err := StreamEPUB(t.Context(), NewSource(name, bytes.NewReader(raw)), func(ch EPUBChapter) error {
		chapters = append(chapters, ch)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamEPUB(%s): %v", name, err)
	}
	return chapters
}

func normalizedText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func TestStreamEPUBMatchesParse(t *testing.T) {
	raw := buildTestEPUB(t)
	full, err := Parse(t.Context(), NewSource("book.epub", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	chapters := collectStreamEPUB(t, "book.epub", raw)
	if len(chapters) != 2 {
		t.Fatalf("chapters = %d, want 2", len(chapters))
	}
	var combined strings.Builder
	for i, ch := range chapters {
		if ch.Number != i+1 {
			t.Errorf("chapter %d Number = %d", i, ch.Number)
		}
		if ch.Document == nil || ch.Document.Format != FormatEPUB || ch.Document.Node(ch.Document.Root) == nil {
			t.Fatalf("chapter %d document header missing", i+1)
		}
		if got := ch.Document.Node(ch.Document.Root).Attrs["epub.title"]; got != "Test Book" {
			t.Errorf("chapter %d epub.title = %v", i+1, got)
		}
		combined.WriteString(Text(ch.Document))
	}
	if got := combined.String(); normalizedText(got) != normalizedText(Text(full)) {
		t.Errorf("streamed chapter text differs from Parse:\n stream=%q\n  parse=%q", got, Text(full))
	}
	if chapters[0].ID != "ch1" || chapters[0].Path != "OEBPS/text/ch1.xhtml" || chapters[1].ID != "ch2" {
		t.Errorf("chapter identity = %+v / %+v", chapters[0], chapters[1])
	}
	// First chapter carries the book title node first, matching Parse.
	kids := chapters[0].Document.Node(chapters[0].Document.Root).Children
	if len(kids) == 0 {
		t.Fatal("chapter 1 has no nodes")
	}
	first := chapters[0].Document.Node(kids[0])
	if first.Type != LabelTitle || first.Level != 1 || first.Text != "Test Book" {
		t.Errorf("chapter 1 first node = %+v, want book title", first)
	}
	// Second chapter has no book title node.
	for _, id := range chapters[1].Document.Node(chapters[1].Document.Root).Children {
		n := chapters[1].Document.Node(id)
		if n.Type == LabelTitle && n.Text == "Test Book" {
			t.Errorf("chapter 2 duplicated the book title node")
		}
	}
	// Footnotes and linear=no chapters follow Parse behavior.
	if strings.Contains(Text(chapters[1].Document), "Auxiliary content") {
		t.Errorf("linear=no chapter leaked into chapter 2")
	}
	var noteOK bool
	Walk(chapters[1].Document, func(n *Node) bool {
		if n.Layer == LayerNotes && n.Text == "Chapter two footnote" {
			noteOK = true
		}
		return true
	})
	if !noteOK {
		t.Errorf("chapter 2 footnote missing from notes layer")
	}
	// Image media metadata matches Parse (with a ResourceStore).
	storeFull := &mapStore{}
	fullStore, err := Parse(t.Context(), NewSource("book.epub", bytes.NewReader(raw)), WithResourceStore(storeFull))
	if err != nil {
		t.Fatalf("Parse store: %v", err)
	}
	streamChapters := collectStreamEPUB(t, "book.epub", raw, WithResourceStore(&mapStore{}))
	var pic *Node
	Walk(streamChapters[0].Document, func(n *Node) bool {
		if n.Type == LabelPicture {
			pic = n
		}
		return true
	})
	if pic == nil || pic.Media == nil {
		t.Fatalf("chapter 1 picture missing")
	}
	var fullPic *Node
	Walk(fullStore, func(n *Node) bool {
		if n.Type == LabelPicture {
			fullPic = n
		}
		return true
	})
	if fullPic == nil || fullPic.Media == nil {
		t.Fatalf("parse picture missing")
	}
	if !reflect.DeepEqual(mediaMeta(streamChapters[0].Document, pic.Media), mediaMeta(fullStore, fullPic.Media)) {
		t.Errorf("picture media mismatch stream=%+v parse=%+v",
			mediaMeta(streamChapters[0].Document, pic.Media), mediaMeta(fullStore, fullPic.Media))
	}
}

func TestStreamEPUBTestdata(t *testing.T) {
	files, _ := filepath.Glob("testdata/epub/*.epub")
	if len(files) == 0 {
		t.Skip("no EPUB fixtures present")
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(path)
		full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)))
		if err != nil {
			t.Logf("%s: Parse failed (%v), skipped", name, err)
			continue
		}
		chapters := collectStreamEPUB(t, name, raw)
		var combined strings.Builder
		for i, ch := range chapters {
			if ch.Number != i+1 {
				t.Errorf("%s: chapter %d Number = %d", name, i+1, ch.Number)
			}
			combined.WriteString(Text(ch.Document))
		}
		if normalizedText(combined.String()) != normalizedText(Text(full)) {
			t.Errorf("%s: streamed chapter text differs from Parse (chapters=%d)", name, len(chapters))
		}
	}
}

func buildTestSVPEPUB(t *testing.T) []byte {
	t.Helper()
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
	return buf.Bytes()
}

func TestStreamEPUBErrorsAndSVG(t *testing.T) {
	raw := buildTestEPUB(t)
	stop := errors.New("stop after first chapter")
	calls := 0
	err := StreamEPUB(t.Context(), NewSource("book.epub", bytes.NewReader(raw)), func(EPUBChapter) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop preserved after 1 chapter", err, calls)
	}
	if err := StreamEPUB(t.Context(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(EPUBChapter) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-EPUB error = %v, want ErrUnsupported", err)
	}
	if err := StreamEPUB(t.Context(), NewSource("x.epub", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamEPUB(t.Context(), nil, func(EPUBChapter) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamEPUB(ctx, NewSource("book.epub", bytes.NewReader(raw)), func(EPUBChapter) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamEPUB(ctx2, NewSource("book.epub", bytes.NewReader(raw)), func(EPUBChapter) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 chapter", err, calls)
	}
	// SVG spine chapter matches Parse text and media.
	svgRaw := buildTestSVPEPUB(t)
	full, err := Parse(t.Context(), NewSource("svg.epub", bytes.NewReader(svgRaw)))
	if err != nil {
		t.Fatalf("Parse SVG EPUB: %v", err)
	}
	chapters := collectStreamEPUB(t, "svg.epub", svgRaw)
	if len(chapters) != 1 || normalizedText(Text(chapters[0].Document)) != normalizedText(Text(full)) {
		t.Fatalf("SVG EPUB chapters=%d or text mismatch", len(chapters))
	}
}
