package owl

// PDF navigation and image payload export tests: hierarchical bookmarks
// round-trip through owl's own outline parser (both layout paths), URI link
// annotations (single-target nodes only), PNG alpha SMask split, grayscale
// JPEG color space, CJK bold variant embedding, PNG decompression-bomb cap,
// and the /Info trailer reference.

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// navReadOutlines re-opens a generated PDF with owl's syntax layer and
// returns its parsed bookmark tree.
func navReadOutlines(t *testing.T, pdf []byte) []syntax.OutlineItem {
	t.Helper()
	sd, err := syntax.Open(pdf, syntax.DefaultLimits())
	if err != nil {
		t.Fatalf("syntax open: %v", err)
	}
	pagesDict, ok := sd.Resolve(sd.Root().Get("Pages")).(*syntax.Dict)
	if !ok {
		t.Fatalf("missing page tree")
	}
	return sd.Outline(pageIndexOf(collectPages(sd, pagesDict, 0)))
}

// TestPDFExportOutlineGeometry: geometry-path headings become bookmarks.
func TestPDFExportOutlineGeometry(t *testing.T) {
	var buf bytes.Buffer
	if err := PDF(pdfLatinFixture(t), &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	items := navReadOutlines(t, buf.Bytes())
	if len(items) != 1 {
		t.Fatalf("outline entries = %d, want 1", len(items))
	}
	if items[0].Title != "Annual Report" || items[0].Level != 1 || items[0].Page != 1 {
		t.Errorf("outline = %+v, want {Annual Report level 1 page 1}", items[0])
	}
}

// TestPDFExportOutline: reflow headings (level 1/2) build a hierarchical
// bookmark tree whose targets follow pagination.
func TestPDFExportOutline(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Pages = []Page{{Width: 320, Height: 280}}
	add := func(typ Label, text string, level int) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text, n.Level = LayerBody, typ, text, level
		doc.AddChild(doc.Root, id)
		return n
	}
	add(LabelTitle, "Alpha", 1)
	add(LabelText, strings.Repeat("Filler paragraph long enough to wrap and paginate across pages. ", 40), 0)
	add(LabelSectionHeader, "Beta", 2)
	add(LabelText, strings.Repeat("More filler text to push the next heading onto a later page. ", 40), 0)
	add(LabelSectionHeader, "Gamma", 2)

	var buf bytes.Buffer
	if err := PDF(doc, &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	items := navReadOutlines(t, buf.Bytes())
	if len(items) != 3 {
		t.Fatalf("outline entries = %d, want 3:\n%+v", len(items), items)
	}
	if items[0].Title != "Alpha" || items[0].Level != 1 || items[0].Page != 1 {
		t.Errorf("items[0] = %+v", items[0])
	}
	if items[1].Title != "Beta" || items[1].Level != 2 || items[1].Page < 1 {
		t.Errorf("items[1] = %+v", items[1])
	}
	if items[2].Title != "Gamma" || items[2].Level != 2 || items[2].Page < 2 {
		t.Errorf("items[2] = %+v, want page >= 2 (second heading pushed by pagination)", items[2])
	}
}

// TestPDFExportLinkAnnots: nodes with a single hyperlink target get a URI
// annotation; multi-target nodes are skipped rather than mis-mapped. Reflow
// (no geometry) annotates the paragraph block; the geometry path annotates
// the node's bounding box.
func TestPDFExportLinkAnnots(t *testing.T) {
	newDoc := func() *Document {
		return &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	}
	add := func(doc *Document, typ Label, text string, links []string, bbox *Rect) {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text, n.Links = LayerBody, typ, text, links
		if bbox != nil {
			n.Prov = []Provenance{{Page: 1, BBox: bbox}}
		}
		doc.AddChild(doc.Root, id)
	}

	// Reflow path (no page geometry): single-target paragraph annotates.
	flow := newDoc()
	add(flow, LabelText, "Linked paragraph.", []string{"https://example.com/one"}, nil)
	add(flow, LabelText, "Multi-link paragraph.", []string{"https://multi.example/a", "https://multi.example/b"}, nil)
	var buf bytes.Buffer
	if err := PDF(flow, &buf); err != nil {
		t.Fatalf("PDF flow: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "(https://example.com/one)") {
		t.Errorf("reflow output missing URI annotation")
	}
	if strings.Contains(out, "multi.example") {
		t.Errorf("multi-target node must not produce an annotation")
	}

	// Geometry path: single-target node annotates its bounding box.
	geo := newDoc()
	geo.Pages = []Page{{Width: 400, Height: 300}}
	add(geo, LabelText, "Geometry linked paragraph.", []string{"https://example.com/geo"}, &Rect{X0: 40, Y0: 50, X1: 200, Y1: 70})
	var gbuf bytes.Buffer
	if err := PDF(geo, &gbuf); err != nil {
		t.Fatalf("PDF geometry: %v", err)
	}
	if !strings.Contains(gbuf.String(), "(https://example.com/geo)") {
		t.Errorf("geometry output missing URI annotation")
	}
	if _, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
}

// TestPDFExportImageAlpha: a PNG with transparency embeds a /SMask object;
// a fully opaque PNG does not.
func TestPDFExportImageAlpha(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	encode := func(m *image.RGBA) []byte {
		var b bytes.Buffer
		if err := png.Encode(&b, m); err != nil {
			t.Fatalf("png encode: %v", err)
		}
		return b.Bytes()
	}
	alpha := image.NewRGBA(image.Rect(0, 0, 4, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 4; x++ {
			alpha.Set(x, y, color.RGBA{R: uint8(x * 60), G: uint8(y * 80), B: 200, A: 128})
		}
	}
	opaque := image.NewRGBA(image.Rect(0, 0, 4, 3))
	for y := 0; y < 3; y++ {
		for x := 0; x < 4; x++ {
			opaque.Set(x, y, color.RGBA{R: uint8(x * 60), G: uint8(y * 80), B: 200, A: 255})
		}
	}
	doc.Media = []Media{{Ref: "alpha.png"}, {Ref: "opaque.png"}}
	addPic := func(i int) {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type = LayerBody, LabelPicture
		n.Media = &MediaRef{Index: i}
		doc.AddChild(doc.Root, id)
	}
	addPic(0)
	addPic(1)
	src := func(ref string) ([]byte, error) {
		switch ref {
		case "alpha.png":
			return encode(alpha), nil
		case "opaque.png":
			return encode(opaque), nil
		}
		return nil, os.ErrNotExist
	}
	var buf bytes.Buffer
	if err := PDF(doc, &buf, WithMediaSource(src)); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if got := strings.Count(buf.String(), "/SMask"); got != 1 {
		t.Errorf("/SMask count = %d, want 1 (transparent image only)", got)
	}
	if _, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes()))); err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
}

// TestPDFExportJPEGGray: a grayscale JPEG embeds with /DeviceGray and no
// /Decode reversal (CMYK JPEGs get the reversal; the standard library cannot
// encode CMYK, so that path is exercised only by the color-space selection).
func TestPDFExportJPEGGray(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	img := image.NewGray(image.Rect(0, 0, 8, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 8; x++ {
			img.SetGray(x, y, color.Gray{Y: uint8(x * 30)})
		}
	}
	var jb bytes.Buffer
	if err := jpeg.Encode(&jb, img, nil); err != nil {
		t.Fatalf("jpeg encode: %v", err)
	}
	doc.Media = []Media{{Ref: "gray.jpg"}}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer, n.Type = LayerBody, LabelPicture
	n.Media = &MediaRef{Index: 0}
	doc.AddChild(doc.Root, id)

	var buf bytes.Buffer
	if err := PDF(doc, &buf, WithMediaSource(func(string) ([]byte, error) { return jb.Bytes(), nil })); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "/ColorSpace /DeviceGray") {
		t.Errorf("output missing /DeviceGray for grayscale JPEG")
	}
	if strings.Contains(out, "/Decode [") {
		t.Errorf("grayscale JPEG must not carry a /Decode reversal")
	}
}

// TestPDFExportCJKBold: an injected bold variant is used for bold CJK runs
// (/F5) while text stays extractable.
func TestPDFExportCJKBold(t *testing.T) {
	if _, err := os.Stat(pdfTestFontPath); err != nil {
		t.Skipf("system font unavailable: %v", err)
	}
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	add := func(typ Label, text string) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, typ, text
		doc.AddChild(doc.Root, id)
		return n
	}
	add(LabelTitle, "中文标题")
	add(LabelText, "正文段落")

	var buf bytes.Buffer
	if err := PDF(doc, &buf, WithPDFFont(pdfTestFontPath), WithPDFFontBold(pdfTestFontPath)); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	out := buf.String()
	for _, want := range []string{"/F5", "Owl-Bold"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q", want)
		}
	}
	back, err := Parse(t.Context(), NewSource("out.pdf", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("round-trip parse failed: %v", err)
	}
	got := pdfTestSqueeze(Text(back))
	for _, want := range []string{"中文标题", "正文段落"} {
		if !strings.Contains(got, want) {
			t.Errorf("round-trip missing %q:\n%s", want, got)
		}
	}
}

// pngIHDRHeader builds a minimal PNG whose IHDR claims w x h pixels (no
// pixel data; DecodeConfig only reads the header).
func pngIHDRHeader(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], uint32(w))
	binary.BigEndian.PutUint32(ihdr[4:8], uint32(h))
	ihdr[8], ihdr[9] = 8, 6 // bit depth, RGBA
	for _, c := range []struct {
		typ  string
		data []byte
	}{
		{"IHDR", ihdr},
		{"IDAT", nil},
	} {
		binary.Write(&b, binary.BigEndian, uint32(len(c.data)))
		b.WriteString(c.typ)
		b.Write(c.data)
		crc := crc32.NewIEEE()
		crc.Write([]byte(c.typ))
		crc.Write(c.data)
		binary.Write(&b, binary.BigEndian, crc.Sum32())
	}
	return b.Bytes()
}

// TestPDFExportPNGSizeCap: a PNG claiming more pixels than the decode cap is
// skipped instead of allocating the pixel buffer.
func TestPDFExportPNGSizeCap(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	doc.Media = []Media{{Ref: "huge.png"}}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer, n.Type = LayerBody, LabelPicture
	n.Media = &MediaRef{Index: 0}
	doc.AddChild(doc.Root, id)

	huge := pngIHDRHeader(t, 20000, 20000) // 4e8 pixels > maxPNGDecodePixels
	var buf bytes.Buffer
	if err := PDF(doc, &buf, WithMediaSource(func(string) ([]byte, error) { return huge, nil })); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if strings.Contains(buf.String(), "/Im1") {
		t.Errorf("oversized PNG must be skipped, not embedded")
	}
}

// TestPDFExportInfoTrailer: the Info object is referenced from the trailer
// (metadata reachable per spec).
func TestPDFExportInfoTrailer(t *testing.T) {
	var buf bytes.Buffer
	if err := PDF(pdfLatinFixture(t), &buf); err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if !strings.Contains(buf.String(), "/Root 1 0 R /Info ") {
		t.Errorf("trailer does not reference the Info object")
	}
}
