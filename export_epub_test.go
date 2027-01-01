package owl

// EPUB 3 export tests: container structure, determinism, media embedding
// and degradation, formula escaping, and content round-trip (exported
// content.xhtml read back through the HTML backend).

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// epubFixture programmatically builds a document with title/paragraph/
// list/table/formula/image nodes; the stub store provides two media byte
// blobs (prefixed with JPEG magic and PNG magic respectively).
func epubFixture(t *testing.T) (*Document, func(ref string) ([]byte, error)) {
	t.Helper()
	store := &mapStore{files: map[string][]byte{
		"img-0.jpg": append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte{0xAA}, 32)...),
		"img-1.png": append([]byte{0x89, 'P', 'N', 'G'}, bytes.Repeat([]byte{0xBB}, 32)...),
	}}
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Source = Source{Name: "manual.pdf", SHA256: "0123456789abcdef"}
	mk := func(typ Label, text string) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, typ, text
		doc.AddChild(doc.Root, id)
		return n
	}
	mk(LabelTitle, "Manual").Level = 1
	mk(LabelSectionHeader, "Getting Started").Level = 2
	mk(LabelText, "Call directly after installation.")

	list := doc.NewNode()
	ln := doc.Node(list)
	ln.Layer, ln.Type = LayerBody, LabelGroup
	ln.Group = &Group{Kind: GroupList}
	ln.Attrs = Attrs{"md.ordered": false}
	doc.AddChild(doc.Root, list)
	for _, item := range []string{"Step A", "Step B"} {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelListItem, item
		doc.AddChild(list, id)
	}

	tbl := doc.NewNode()
	tn := doc.Node(tbl)
	tn.Layer, tn.Type = LayerBody, LabelTable
	tn.Table = &TableData{Rows: 2, Cols: 2, Cells: [][]Cell{
		{{Text: "Name", Header: true}, {Text: "Value", Header: true}},
		{{Text: "A"}, {Text: "1"}},
	}}
	doc.AddChild(doc.Root, tbl)
	mk(LabelFormula, `a &\\ b = c`)

	for i, desc := range []string{"Figure 1", "Figure 2"} {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type = LayerBody, LabelPicture
		n.Media = &MediaRef{Index: i, Desc: desc}
		doc.AddChild(doc.Root, id)
	}
	doc.Media = []Media{
		{Ref: "stored/img-0.jpg", MIMEType: "image/jpeg", Size: 36},
		{Ref: "stored/img-1.png", MIMEType: "image/png", Size: 36},
	}
	return doc, store.mediaSource()
}

// mediaSource returns a reader source over the stored bytes (simulating
// DirStore path reads).
func (s *mapStore) mediaSource() func(ref string) ([]byte, error) {
	return func(ref string) ([]byte, error) {
		if strings.HasPrefix(ref, "stored/") {
			if data, ok := s.files[ref[len("stored/"):]]; ok {
				return data, nil
			}
		}
		return nil, &epubTestMissError{ref}
	}
}

type epubTestMissError struct{ ref string }

func (e *epubTestMissError) Error() string { return "missing: " + e.ref }

func TestEPUBStructure(t *testing.T) {
	doc, src := epubFixture(t)
	var buf bytes.Buffer
	if err := EPUB(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	if len(zr.File) == 0 || zr.File[0].Name != "mimetype" {
		t.Fatalf("mimetype is not the first entry")
	}
	if zr.File[0].Method != zip.Store {
		t.Errorf("mimetype should be STORED (uncompressed)")
	}
	mf, _ := openZipFile(zr, "mimetype")
	if string(mf) != "application/epub+zip" {
		t.Errorf("mimetype content = %q", mf)
	}
	for _, name := range []string{
		"META-INF/container.xml", "OEBPS/content.opf",
		"OEBPS/nav.xhtml", "OEBPS/content.xhtml", "OEBPS/styles.css",
	} {
		if _, err := openZipFile(zr, name); err != nil {
			t.Errorf("missing entry %s: %v", name, err)
		}
	}
	opf := string(mustZipFile(zr, "OEBPS/content.opf"))
	for _, want := range []string{
		`urn:uuid:`, `<dc:title>Manual</dc:title>`, `properties="nav"`,
		`href="images/img-0.jpg"`, `media-type="image/jpeg"`,
		`href="images/img-1.png"`, `media-type="image/png"`,
	} {
		if !strings.Contains(opf, want) {
			t.Errorf("opf missing %q", want)
		}
	}
	css := string(mustZipFile(zr, "OEBPS/styles.css"))
	for _, want := range []string{
		"td, th { border: 1px solid #999; padding: 2pt 6pt; text-align: left; vertical-align: top; }",
		"th { background: #f2f2f2; }",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("styles.css missing %q", want)
		}
	}
	content := string(mustZipFile(zr, "OEBPS/content.xhtml"))
	for _, want := range []string{
		`<h1 id="h-1">`, `<li>Step A</li>`, `<td>A</td>`,
		`<math xmlns="http://www.w3.org/1998/Math/MathML">`, // formula embedded as MathML
		`src="images/img-0.jpg"`,
	} {
		if !strings.Contains(content, want) {
			t.Errorf("content.xhtml missing %q", want)
		}
	}
	nav := string(mustZipFile(zr, "OEBPS/nav.xhtml"))
	if !strings.Contains(nav, `href="content.xhtml#h-1"`) {
		t.Errorf("nav missing anchor link: %s", nav)
	}
	// Media bytes embedded and identical to the source.
	img, err := openZipFile(zr, "OEBPS/images/img-0.jpg")
	if err != nil {
		t.Fatalf("embedded image missing: %v", err)
	}
	if img[0] != 0xFF || img[1] != 0xD8 {
		t.Errorf("embedded JPEG bytes mismatch")
	}
}

// TestEPUBMimetypeNoExtraField: repeated exports of the same document are
// byte-identical; per OCF the mimetype entry must not carry a ZIP extra field
// (epubcheck PKG-005). archive/zip writes the extended timestamp field
// (0x5455) only when Modified is non-zero.
func TestEPUBMimetypeNoExtraField(t *testing.T) {
	doc, src := epubFixture(t)
	var buf bytes.Buffer
	if err := EPUB(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	if zr.File[0].Name != "mimetype" {
		t.Fatalf("first entry = %q, want mimetype", zr.File[0].Name)
	}
	if len(zr.File[0].Extra) != 0 {
		t.Errorf("mimetype entry has %d bytes of extra field (forbidden by OCF spec, epubcheck PKG-005)", len(zr.File[0].Extra))
	}
	if zr.File[0].Method != zip.Store {
		t.Errorf("mimetype entry is not stored (method=%v)", zr.File[0].Method)
	}
}

func TestEPUBDeterminism(t *testing.T) {
	doc, src := epubFixture(t)
	var a, b bytes.Buffer
	if err := EPUB(doc, &a, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	if err := EPUB(doc, &b, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatalf("two exports differ (determinism broken)")
	}
}

// TestEPUBMediaDegraded: media read failure degrades images to alt-text
// paragraphs without emitting empty img tags or dead links.
func TestEPUBMediaDegraded(t *testing.T) {
	doc, _ := epubFixture(t)
	var buf bytes.Buffer
	// No reader source injected and Ref is stored/* (not present on disk) -> all reads fail.
	if err := EPUB(doc, &buf); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	if _, err := openZipFile(zr, "OEBPS/images/img-0.jpg"); err == nil {
		t.Errorf("failed media read should not be embedded")
	}
	content := string(mustZipFile(zr, "OEBPS/content.xhtml"))
	if strings.Contains(content, `<img src=`) {
		t.Errorf("img tag should not remain after degradation: %s", content)
	}
}

// TestEPUBRoundTrip: exported content.xhtml read back through owl's HTML
// backend preserves body semantics (title/paragraph/table cell text present).
func TestEPUBRoundTrip(t *testing.T) {
	doc, src := epubFixture(t)
	var buf bytes.Buffer
	if err := EPUB(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("EPUB: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("zip: %v", err)
	}
	content, _ := openZipFile(zr, "OEBPS/content.xhtml")
	back, err := Parse(t.Context(), NewSource("content.xhtml", bytes.NewReader(content)))
	if err != nil {
		t.Fatalf("parse readback: %v", err)
	}
	out := Text(back)
	for _, want := range []string{"Manual", "Getting Started", "Step A", "A\t1"} {
		if !strings.Contains(out, want) {
			t.Errorf("round-trip missing %q\nreadback text:\n%s", want, out)
		}
	}
}

func mustZipFile(zr *zip.Reader, name string) []byte {
	data, err := openZipFile(zr, name)
	if err != nil {
		panic(err)
	}
	return data
}

func openZipFile(zr *zip.Reader, name string) ([]byte, error) {
	for _, f := range zr.File {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			var buf bytes.Buffer
			if _, err := buf.ReadFrom(rc); err != nil {
				return nil, err
			}
			return buf.Bytes(), nil
		}
	}
	return nil, &epubTestMissError{name}
}
