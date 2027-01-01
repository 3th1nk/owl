package owl

// Synthetic fixture tests for PDF embedded image extraction (WithPDFMedia):
// JPEG pass-through, Flate bitmap to PNG, shared dedup, reading-order
// projection, and caption text association.

import (
	"bytes"
	"compress/zlib"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// mapStore is a stub store that captures writes.
type mapStore struct {
	files map[string][]byte
}

func (s *mapStore) Put(ctx context.Context, name string, r ReadSeeker) (string, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	if s.files == nil {
		s.files = map[string][]byte{}
	}
	s.files[name] = data
	return "stored/" + name, nil
}

// buildMediaPDF builds a single-page PDF (MediaBox 200x500) with one JPEG and
// one Flate RGB bitmap: the JPEG image is drawn in user space at
// (60,400)-(140,460) with a caption line 12pt below its bottom edge; the Flate
// image is at (60,300)-(100,340), away from body text.
func buildMediaPDF(t *testing.T) []byte {
	t.Helper()
	jpegBytes := buildTinyJPEG(t)
	pix := make([]byte, 4*4*3)
	for i := range pix {
		pix[i] = byte(i * 7)
	}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write(pix)
	zw.Close()

	content := "q 80 0 0 60 60 400 cm /Im0 Do Q\n" +
		"q 40 0 0 40 60 300 cm /Im1 Do Q\n" +
		"BT /F2 10 Tf 60 388 Td (Figure 1 caption) Tj ET\n" +
		"BT /F2 10 Tf 60 250 Td (Body text line) Tj ET\n"

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dict string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 500] /Resources << /Font << /F2 4 0 R >> /XObject << /Im0 5 0 R /Im1 6 0 R >> >> /Contents 7 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, "<< /Type /XObject /Subtype /Image /Width 8 /Height 8 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length "+fmt.Sprint(len(jpegBytes))+" >>", jpegBytes)
	writeStream(6, "<< /Type /XObject /Subtype /Image /Width 4 /Height 4 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /FlateDecode /Length "+fmt.Sprint(comp.Len())+" >>", comp.Bytes())
	writeStream(7, "<< /Length "+fmt.Sprint(len(compBytes(content)))+" /Filter /FlateDecode >>", compBytes(content))

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// compBytes compresses a content stream (same helper form as the bitmap compression).
func compBytes(s string) []byte {
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	zw.Write([]byte(s))
	zw.Close()
	return buf.Bytes()
}

// buildTinyJPEG encodes an 8x8 gradient JPEG.
func buildTinyJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.SetRGBA(x, y, color.RGBA{uint8(x * 30), uint8(y * 30), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatalf("jpeg encode: %v", err)
	}
	return buf.Bytes()
}

func TestParsePDFMediaExtract(t *testing.T) {
	store := &mapStore{}
	doc, err := Parse(t.Context(), NewSource("media.pdf", bytes.NewReader(buildMediaPDF(t))),
		WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(store.files) != 2 {
		t.Fatalf("stored files = %d, want 2: %v", len(store.files), keysOf(store.files))
	}
	jpgName, pngName := "img-5.jpg", "img-6.png"
	if len(store.files[jpgName]) == 0 || len(store.files[pngName]) == 0 {
		t.Fatalf("stored file names mismatch: %v", keysOf(store.files))
	}
	if len(doc.Media) != 2 {
		t.Fatalf("Media entries = %d, want 2", len(doc.Media))
	}
	if doc.Media[0].MIMEType != "image/jpeg" || doc.Media[1].MIMEType != "image/png" {
		t.Errorf("MIME mismatch: %q / %q", doc.Media[0].MIMEType, doc.Media[1].MIMEType)
	}
	if doc.Media[0].Ref != "stored/"+jpgName || doc.Media[1].Ref != "stored/"+pngName {
		t.Errorf("Ref mismatch: %q / %q", doc.Media[0].Ref, doc.Media[1].Ref)
	}
	if doc.Media[0].SHA256 == "" || doc.Media[0].Size == 0 {
		t.Errorf("JPEG Media metadata missing: %+v", doc.Media[0])
	}
	// JPEG pass-through: stored bytes start with the JPEG magic (FF D8).
	if len(store.files[jpgName]) < 2 || store.files[jpgName][0] != 0xFF || store.files[jpgName][1] != 0xD8 {
		t.Fatalf("JPEG original bytes not passed through: %x", store.files[jpgName][:2])
	}

	// Picture nodes: 2; the JPEG bbox is flipped correctly (user space
	// (60,400)-(140,460) -> top-origin (60,40)-(140,100)), and the caption line
	// touching the bottom edge is associated.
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
	bb := pics[0].Prov[0].BBox
	if bb.X0 != 60 || bb.X1 != 140 || bb.Y0 != 40 || bb.Y1 != 100 {
		t.Errorf("JPEG image bbox mismatch: %+v", bb)
	}
	if cap := pics[0].Attrs["pdf.caption"]; cap != "Figure 1 caption" {
		t.Errorf("caption association mismatch: %q", cap)
	}
	if cap, _ := pics[1].Attrs["pdf.caption"].(string); cap != "" {
		t.Errorf("image away from body text should not associate a caption: %q", cap)
	}
	// No picture nodes are produced when extraction is disabled.
	doc2, err := Parse(t.Context(), NewSource("media.pdf", bytes.NewReader(buildMediaPDF(t))))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	Walk(doc2, func(n *Node) bool {
		if n.Type == LabelPicture {
			t.Errorf("picture node emitted with extraction disabled")
		}
		return true
	})
}

// TestContentListImageCaption verifies content_list image blocks carry the associated caption.
func TestContentListImageCaption(t *testing.T) {
	store := &mapStore{}
	doc, err := Parse(t.Context(), NewSource("media.pdf", bytes.NewReader(buildMediaPDF(t))),
		WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	data, err := ContentList(doc)
	if err != nil {
		t.Fatalf("ContentList: %v", err)
	}
	out := string(data)
	for _, want := range []string{
		`"type": "image"`,
		`"img_path": "stored/img-5.jpg"`,
		`"image_caption": [`,
		`"Figure 1 caption"`,
	} {
		if !bytes.Contains(data, []byte(want)) {
			t.Errorf("content_list missing %q.\nfull output:\n%s", want, out)
		}
	}
}

func keysOf(m map[string][]byte) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestAssociateTableCaptions verifies table caption association: the closest
// body line touching the table top edge with >50% horizontal overlap is claimed
// as pdf.table_caption; lines below or far away are not claimed.
func TestAssociateTableCaptions(t *testing.T) {
	doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	mkText := func(text string, y0, y1 float64) *Node {
		id := doc.NewNode()
		n := doc.Node(id)
		n.Layer, n.Type, n.Text = LayerBody, LabelText, text
		n.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 50, Y0: y0, X1: 200, Y1: y1}}}
		doc.AddChild(doc.Root, id)
		return n
	}
	above := mkText("Table 1 Regional Statistics", 80, 90) // 2pt above table top edge
	far := mkText("Body paragraph", 55, 65)                // 27pt from top edge, over limit
	mkText("Table note: data source", 155, 165)            // below table, wrong claim direction
	tbl := doc.NewNode()
	tn := doc.Node(tbl)
	tn.Layer, tn.Type = LayerBody, LabelTable
	tn.Table = &TableData{Rows: 2, Cols: 2, Cells: [][]Cell{{{Text: "a"}, {Text: "b"}}, {{Text: "1"}, {Text: "2"}}}}
	tn.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 50, Y0: 92, X1: 200, Y1: 150}}}
	doc.AddChild(doc.Root, tbl)

	associateCaptions(doc)
	if got, _ := tn.Attrs["pdf.table_caption"].(string); got != "Table 1 Regional Statistics" {
		t.Errorf("table caption association mismatch: %q", got)
	}
	if _, has := above.Attrs["pdf.table_caption"]; has {
		t.Errorf("body line should not have table caption attribute")
	}
	// Picture caption attributes belong only to picture nodes: text lines are not rewritten.
	if above.Text != "Table 1 Regional Statistics" || far.Text != "Body paragraph" {
		t.Errorf("body line was rewritten")
	}
}

// TestMediaDirScopedStore verifies WithMediaDir managed mode: files land in
// <root>/<sanitized-doc-name>-<first-8-of-hash>/ subdirectories; multiple docs
// do not collide and the same file is idempotent.
func TestMediaDirScopedStore(t *testing.T) {
	root := t.TempDir()
	pdf := buildMediaPDF(t)
	doc, err := Parse(t.Context(), NewSource("stats report.pdf", bytes.NewReader(pdf)), WithMediaDir(root), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	scope := mediaScope(&doc.Source)
	if scope == "" || scope == "stats report" {
		t.Fatalf("scope name not sanitized or missing digest suffix: %q", scope)
	}
	wantDir := filepath.Join(root, scope)
	if doc.Media[0].Ref != filepath.Join(wantDir, "img-5.jpg") {
		t.Errorf("Ref not under managed subdirectory: %q", doc.Media[0].Ref)
	}
	if _, err := os.Stat(filepath.Join(wantDir, "img-5.jpg")); err != nil {
		t.Errorf("stored file missing: %v", err)
	}
	// Same doc name, different content -> different subdirectories (hash distinguishes).
	doc2, err := Parse(t.Context(), NewSource("stats report.pdf", bytes.NewReader(buildTestPDF(t))), WithMediaDir(root))
	if err != nil {
		t.Fatalf("Parse (second document): %v", err)
	}
	if s2 := mediaScope(&doc2.Source); s2 == scope {
		t.Errorf("same-name files with different content collided in scope dir: %q", s2)
	}
	// Re-parsing the same file -> same subdirectory (idempotent).
	doc3, err := Parse(t.Context(), NewSource("stats report.pdf", bytes.NewReader(pdf)), WithMediaDir(root), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse (repeat): %v", err)
	}
	if mediaScope(&doc3.Source) != scope {
		t.Errorf("scope drifted on re-parse of the same file: %q vs %q", mediaScope(&doc3.Source), scope)
	}
}

// TestMediaScopeSanitize verifies scope name sanitization: strip extension,
// replace separators, path-traversal safe, empty-name fallback, hash suffix
// always present.
func TestMediaScopeSanitize(t *testing.T) {
	mk := func(name string) *Source {
		s := NewSource(name, bytes.NewReader([]byte("x")))
		if _, err := s.ReadAll(); err != nil {
			t.Fatalf("ReadAll: %v", err)
		}
		return s
	}
	if s := mediaScope(mk("report.pdf")); s != "report-"+mk("report.pdf").SHA256[:8] {
		t.Errorf("regular name mismatch: %q", s)
	}
	for _, name := range []string{`../../etc/passwd.pdf`, `a/b/c report.docx`, string(make([]byte, 0))} {
		s := mediaScope(mk(name))
		if strings.ContainsAny(s, "/\\") || strings.Contains(s, "..") {
			t.Errorf("scope name contains path-sensitive characters: %q (name=%q)", s, name)
		}
		if !strings.Contains(s, "-") || len(s) < 9 {
			t.Errorf("scope name missing digest suffix: %q (name=%q)", s, name)
		}
	}
	if s := mediaScope(mk("")); !strings.HasPrefix(s, "doc-") {
		t.Errorf("empty name should fall back to doc-: %q", s)
	}
}

// buildNPagePDF builds an N-page PDF: one text line per page (PAGE-<index>),
// WinAnsi literal.
func buildNPagePDF(t *testing.T, n int) []byte {
	t.Helper()
	names := []string{"PAGE-ONE", "PAGE-TWO", "PAGE-THREE", "PAGE-FOUR"}
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dict string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	kids := make([]string, n)
	pageObj := make([]int, n)
	for i := 0; i < n; i++ {
		pageObj[i] = 3 + i
		kids[i] = fmt.Sprintf("%d 0 R", pageObj[i])
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), n))
	for i := 0; i < n; i++ {
		writeObj(pageObj[i], fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 300] /Resources << /Font << /F2 %d 0 R >> >> /Contents %d 0 R >>", 3+n, 3+n+i+1))
	}
	writeObj(3+n, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	for i := 0; i < n; i++ {
		name := names[i]
		if i >= len(names) {
			name = fmt.Sprintf("PAGE-%d", i+1)
		}
		content := fmt.Sprintf("BT /F2 10 Tf 60 250 Td (%s) Tj ET\n", name)
		writeStream(3+n+i+1, "<< /Length "+fmt.Sprint(len(content))+" >>", []byte(content))
	}
	total := 3 + n + 1 + n
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f\r\n", total+1)
	for obj := 1; obj < total; obj++ {
		if offsets[obj] == 0 {
			continue
		}
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[obj])
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", total+1, xref)
	return buf.Bytes()
}

// TestParsePDFPageSelection verifies page selection: only selected pages are
// produced, IR page numbers keep the original document page numbers (1 and 3,
// no renumbering), and unselected page content does not appear.
func TestParsePDFPageSelection(t *testing.T) {
	doc, err := Parse(t.Context(), NewSource("multi.pdf", bytes.NewReader(buildNPagePDF(t, 3))), WithPages("1,3"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	out := Text(doc)
	if strings.Contains(out, "PAGE-TWO") {
		t.Errorf("unselected page content leaked:\n%s", out)
	}
	if !strings.Contains(out, "PAGE-ONE") || !strings.Contains(out, "PAGE-THREE") {
		t.Fatalf("selected page content missing:\n%s", out)
	}
	pages := map[int]bool{}
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelText && n.Prov != nil && n.Prov[0].Page > 0 {
			pages[n.Prov[0].Page] = true
		}
		return true
	})
	if len(pages) != 2 || !pages[1] || !pages[3] {
		t.Errorf("IR page numbers should keep original document pages {1,3}: %v", pages)
	}
	if len(doc.Pages) != 2 {
		t.Errorf("page facts should contain only selected pages: %d", len(doc.Pages))
	}
	// All-pages (unselected) baseline: all three pages present.
	full, err := Parse(t.Context(), NewSource("multi.pdf", bytes.NewReader(buildNPagePDF(t, 3))))
	if err != nil {
		t.Fatalf("Parse (all pages): %v", err)
	}
	if !strings.Contains(Text(full), "PAGE-TWO") {
		t.Errorf("all-pages baseline missing page two")
	}
	// Invalid expression and out-of-range selection both error.
	if _, err := Parse(t.Context(), NewSource("multi.pdf", bytes.NewReader(buildNPagePDF(t, 3))), WithPages("2-1")); err == nil {
		t.Errorf("invalid range should error")
	}
	if _, err := Parse(t.Context(), NewSource("multi.pdf", bytes.NewReader(buildNPagePDF(t, 3))), WithPages("99")); err == nil {
		t.Errorf("out-of-range selection should error")
	}
}

// TestParsePDFMediaFormImage verifies an image drawn inside a Form XObject:
// its name is in the Form's own resource dictionary and cannot be resolved from
// the page-level XObject dictionary (tracemonkey-style layout) -- extraction
// must follow the runForm resource switch.
func TestParsePDFMediaFormImage(t *testing.T) {
	store := &mapStore{}
	jpegBytes := buildTinyJPEG(t)
	pageContent := "BT /F2 10 Tf 60 250 Td (Body text line) Tj ET\n/Fm0 Do\n"
	formContent := "q 80 0 0 60 60 400 cm /Im0 Do Q\n"

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dict string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, dict)
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	// Page resources contain only Fm0; Im0 is in the Form's /Resources/XObject.
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 500] /Resources << /Font << /F2 4 0 R >> /XObject << /Fm0 8 0 R >> >> /Contents 7 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, "<< /Type /XObject /Subtype /Image /Width 8 /Height 8 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length "+fmt.Sprint(len(jpegBytes))+" >>", jpegBytes)
	writeStream(7, "<< /Length "+fmt.Sprint(len(pageContent))+" >>", []byte(pageContent))
	writeStream(8, "<< /Type /XObject /Subtype /Form /BBox [0 0 200 500] /Resources << /XObject << /Im0 5 0 R >> >> /Length "+fmt.Sprint(len(formContent))+" >>", []byte(formContent))

	xref := buf.Len()
	buf.WriteString("xref\n0 9\n0000000000 65535 f\r\n")
	for n := 1; n <= 8; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 9 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)

	doc, err := Parse(t.Context(), NewSource("formimg.pdf", bytes.NewReader(buf.Bytes())),
		WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(store.files) != 1 || len(store.files["img-5.jpg"]) == 0 {
		t.Fatalf("image inside Form not extracted: %v", keysOf(store.files))
	}
	if store.files["img-5.jpg"][0] != 0xFF || store.files["img-5.jpg"][1] != 0xD8 {
		t.Fatalf("JPEG original bytes not passed through: %x", store.files["img-5.jpg"][:2])
	}
	var pics []*Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics = append(pics, n)
		}
		return true
	})
	if len(pics) != 1 {
		t.Fatalf("picture nodes = %d, want 1", len(pics))
	}
	bb := pics[0].Prov[0].BBox
	if bb.X0 != 60 || bb.X1 != 140 || bb.Y0 != 40 || bb.Y1 != 100 {
		t.Errorf("bbox mismatch: %+v", bb)
	}
}

// buildCellMediaPDF builds a one-page PDF (612x792) with a 2x2 ruled table
// (x 72-432, y 600-680; row 0 is the top row 640-680) and one JPEG object
// placed 1+extra times: the first placement sits in table cell (row 0, col 1),
// the remaining extra placements form a strip below the table at y=100. The
// same object exercises Media sharing; extra >= maxObjectPlacementsPerPage
// exercises the tiled-watermark collapse.
func buildCellMediaPDF(t *testing.T, extra int) []byte {
	mats := []string{"40 0 0 30 262 645"}
	for i := 0; i < extra; i++ {
		mats = append(mats, fmt.Sprintf("40 0 0 30 %d 100", 30+i*38))
	}
	return buildTableImagePDF(t, mats)
}

// buildTableImagePDF builds the ruled-table page with the given image
// placement matrices (cm operands for the single /Im0 object).
func buildTableImagePDF(t *testing.T, mats []string) []byte {
	t.Helper()
	jpegBytes := buildTinyJPEG(t)

	var content strings.Builder
	content.WriteString("72 600 360 2 re f\n") // bottom edge
	content.WriteString("72 678 360 2 re f\n") // top edge
	content.WriteString("72 600 2 80 re f\n")  // left edge
	content.WriteString("430 600 2 80 re f\n") // right edge
	content.WriteString("72 638 360 2 re f\n") // middle horizontal line
	content.WriteString("252 600 2 80 re f\n") // middle vertical line
	content.WriteString("BT /F2 12 Tf 82 650 Td (Name Value) Tj ET\n")
	content.WriteString("BT /F2 12 Tf 82 610 Td (alpha beta) Tj ET\n")
	for _, m := range mats {
		content.WriteString("q " + m + " cm /Im0 Do Q\n")
	}

	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte(content.String()))
	zw.Close()

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F2 6 0 R >> /XObject << /Im0 5 0 R >> >> /Contents 7 0 R >>`)
	writeObj(4, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	offsets[5] = buf.Len()
	fmt.Fprintf(&buf, "5 0 obj\n<< /Type /XObject /Subtype /Image /Width 8 /Height 8 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n", len(jpegBytes))
	buf.Write(jpegBytes)
	buf.WriteString("\nendstream\nendobj\n")
	offsets[7] = buf.Len()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			buf.WriteString("0000000000 65535 f\r\n")
		}
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// TestParsePDFCellMediaAttribution: repeated placements of one image keep
// per-placement anchors (strip below the table is not dropped), and the
// placement inside a ruled table cell lands in Cell.Media of its holder cell.
func TestParsePDFCellMediaAttribution(t *testing.T) {
	store := &mapStore{}
	doc, err := Parse(t.Context(), NewSource("cellimg.pdf", bytes.NewReader(buildCellMediaPDF(t, 1))),
		WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// One shared Media entry, one picture node per placement.
	if len(doc.Media) != 1 {
		t.Fatalf("Media entries = %d, want 1 (shared object)", len(doc.Media))
	}
	var pics []*Node
	var table *Node
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics = append(pics, n)
		}
		if n.Type == LabelTable {
			table = n
		}
		return true
	})
	if len(pics) != 2 {
		t.Fatalf("picture nodes = %d, want 2 (per-placement anchors)", len(pics))
	}
	// Reading order (top edge): the in-cell image (top 117) precedes the strip image (top 662).
	inCell, strip := pics[0], pics[1]
	if bb := inCell.Prov[0].BBox; bb.X0 != 262 || bb.X1 != 302 || bb.Y0 != 117 || bb.Y1 != 147 {
		t.Errorf("in-cell image bbox mismatch: %+v", bb)
	}
	if bb := strip.Prov[0].BBox; bb.X0 != 30 || bb.X1 != 70 || bb.Y0 != 662 || bb.Y1 != 692 {
		t.Errorf("strip image bbox mismatch: %+v", bb)
	}
	// The in-cell placement is attributed to holder cell (0, 1); nothing else.
	if table == nil {
		t.Fatal("ruled table not detected")
	}
	if got := table.Table.Cells[0][1].Media; len(got) != 1 || got[0] != 0 {
		t.Errorf("cell (0,1) media = %v, want [0]", got)
	}
	for r := 0; r < 2; r++ {
		for c := 0; c < 2; c++ {
			if r == 0 && c == 1 {
				continue
			}
			if got := table.Table.Cells[r][c].Media; len(got) != 0 {
				t.Errorf("cell (%d,%d) media = %v, want empty", r, c, got)
			}
		}
	}
	// JSON round-trip keeps the field.
	data, err := MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	if !bytes.Contains(data, []byte(`"media":[0]`)) {
		t.Errorf("JSON output lost cell media attribution")
	}
}

// buildPlacedPDF builds a one-page PDF (612x792) drawing one JPEG object at
// the given cm matrices (content-stream operands verbatim). alpha < 1 adds a
// /GS0 ExtGState (/ca alpha) applied before every Do; alpha >= 1 draws opaque
// with no ExtGState resource at all. No table, no text: pure placement counts.
func buildPlacedPDF(t *testing.T, alpha float64, mats []string) []byte {
	t.Helper()
	jpegBytes := buildTinyJPEG(t)

	var content strings.Builder
	for _, m := range mats {
		if alpha < 1 {
			content.WriteString("q /GS0 gs " + m + " cm /Im0 Do Q\n")
		} else {
			content.WriteString("q " + m + " cm /Im0 Do Q\n")
		}
	}

	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write([]byte(content.String()))
	zw.Close()

	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	extGS := ""
	if alpha < 1 {
		extGS = fmt.Sprintf(" /ExtGState << /GS0 << /Type /ExtGState /ca %g >> >>", alpha)
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R] /Count 1 >>`)
	writeObj(3, fmt.Sprintf(`<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /XObject << /Im0 5 0 R >>%s >> /Contents 7 0 R >>`, extGS))
	offsets[5] = buf.Len()
	fmt.Fprintf(&buf, "5 0 obj\n<< /Type /XObject /Subtype /Image /Width 8 /Height 8 /ColorSpace /DeviceRGB /BitsPerComponent 8 /Filter /DCTDecode /Length %d >>\nstream\n", len(jpegBytes))
	buf.Write(jpegBytes)
	buf.WriteString("\nendstream\nendobj\n")
	offsets[7] = buf.Len()
	fmt.Fprintf(&buf, "7 0 obj\n<< /Length %d /Filter /FlateDecode >>\nstream\n", comp.Len())
	buf.Write(comp.Bytes())
	buf.WriteString("\nendstream\nendobj\n")

	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		if off, ok := offsets[n]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n\r\n", off)
		} else {
			buf.WriteString("0000000000 65535 f\r\n")
		}
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

// pictureCount parses a built PDF with media extraction and returns the number
// of picture nodes.
func pictureCount(t *testing.T, data []byte) int {
	t.Helper()
	doc, err := Parse(t.Context(), NewSource("placed.pdf", bytes.NewReader(data)),
		WithResourceStore(&mapStore{}), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	n := 0
	Walk(doc, func(nd *Node) bool {
		if nd.Type == LabelPicture {
			n++
		}
		return true
	})
	return n
}

// TestParsePDFCellMediaOversizeSkipped: an image larger than its holder cell
// (span-extended) crosses cells or the table edge -- the center cell must not
// own it, so no Cell.Media attribution happens while the picture node stays.
func TestParsePDFCellMediaOversizeSkipped(t *testing.T) {
	store := &mapStore{}
	// 260x50 placement at (240,645)-(500,695): center (370,670) falls in cell
	// (row 0, col 1) (180x40), but both dimensions exceed the cell.
	doc, err := Parse(t.Context(), NewSource("oversize.pdf", bytes.NewReader(buildTableImagePDF(t, []string{"260 0 0 50 240 645"}))),
		WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	var table *Node
	var pics int
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelPicture {
			pics++
		}
		if n.Type == LabelTable {
			table = n
		}
		return true
	})
	if pics != 1 || table == nil {
		t.Fatalf("pics = %d, table found = %v; want picture kept and table detected", pics, table != nil)
	}
	for r, row := range table.Table.Cells {
		for c, cell := range row {
			if len(cell.Media) != 0 {
				t.Errorf("oversize image attributed to cell (%d,%d): %v", r, c, cell.Media)
			}
		}
	}
	// An image that fits its cell still attributes (guard is size-only).
	doc2, err := Parse(t.Context(), NewSource("fit.pdf", bytes.NewReader(buildTableImagePDF(t, []string{"60 0 0 30 300 645"}))),
		WithResourceStore(&mapStore{}), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse fit: %v", err)
	}
	Walk(doc2, func(n *Node) bool {
		if n.Type != LabelTable {
			return true
		}
		if got := n.Table.Cells[0][1].Media; len(got) != 1 {
			t.Errorf("fitting image not attributed to cell (0,1): %v", got)
		}
		return false
	})
}

// TestParsePDFWatermarkTransparencyCollapse: semi-transparent placements are
// watermark-shaped and collapse to the first per object, regardless of count
// (3 tiles are far below any repetition threshold).
func TestParsePDFWatermarkTransparencyCollapse(t *testing.T) {
	mats := []string{"40 0 0 30 30 700", "40 0 0 30 200 500", "40 0 0 30 380 300"}
	if got := pictureCount(t, buildPlacedPDF(t, 0.25, mats)); got != 1 {
		t.Errorf("transparent tiles: picture nodes = %d, want 1 (collapsed)", got)
	}
	// The same placements drawn opaque are content-shaped: all kept.
	if got := pictureCount(t, buildPlacedPDF(t, 1, mats)); got != 3 {
		t.Errorf("opaque tiles: picture nodes = %d, want 3 (kept)", got)
	}
}

// TestParsePDFRotatedTilingCollapse: 3+ rotated placements of one object are
// tiling; one or two rotated placements stay (a stamp pasted into a table row
// may legitimately be rotated).
func TestParsePDFRotatedTilingCollapse(t *testing.T) {
	rot := []string{"34.64 20 -15 25.98 100 400", "34.64 20 -15 25.98 300 300", "34.64 20 -15 25.98 450 550"}
	if got := pictureCount(t, buildPlacedPDF(t, 1, rot)); got != 1 {
		t.Errorf("3 rotated tiles: picture nodes = %d, want 1 (tiled watermark)", got)
	}
	if got := pictureCount(t, buildPlacedPDF(t, 1, rot[:2])); got != 2 {
		t.Errorf("2 rotated placements: picture nodes = %d, want 2 (kept)", got)
	}
}

// TestParsePDFPlacementFloodGuard: beyond maxObjectPlacementsPerPage
// axis-aligned placements of one object the page is pathological; only the
// first placement is recorded.
func TestParsePDFPlacementFloodGuard(t *testing.T) {
	var mats []string
	for row := 0; row < 5; row++ {
		for col := 0; col < 13; col++ {
			mats = append(mats, fmt.Sprintf("40 0 0 30 %d %d", 30+col*44, 100+row*130))
		}
	}
	if len(mats) <= maxObjectPlacementsPerPage {
		t.Fatalf("fixture must exceed the guard: %d", len(mats))
	}
	if got := pictureCount(t, buildPlacedPDF(t, 1, mats)); got != 1 {
		t.Errorf("flood: picture nodes = %d, want 1 (guard)", got)
	}
}

// TestAssociateTableCaptionTieDeterministic: two candidate caption lines at
// the same gap from the table top edge tie; the earlier node (document order)
// must win on every call, never map iteration order.
func TestAssociateTableCaptionTieDeterministic(t *testing.T) {
	newDoc := func() (*Document, *Node) {
		doc := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
		mkText := func(text string, x0, x1 float64) *Node {
			id := doc.NewNode()
			n := doc.Node(id)
			n.Layer, n.Type, n.Text = LayerBody, LabelText, text
			n.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: x0, Y0: 80, X1: x1, Y1: 90}}}
			doc.AddChild(doc.Root, id)
			return n
		}
		mkText("Table 1 Left Caption", 50, 120)
		mkText("Table 1 Right Caption", 130, 200)
		tbl := doc.NewNode()
		tn := doc.Node(tbl)
		tn.Layer, tn.Type = LayerBody, LabelTable
		tn.Table = &TableData{Rows: 2, Cols: 2, Cells: [][]Cell{{{Text: "a"}, {Text: "b"}}, {{Text: "1"}, {Text: "2"}}}}
		tn.Prov = []Provenance{{Page: 1, BBox: &Rect{X0: 50, Y0: 92, X1: 200, Y1: 150}}}
		doc.AddChild(doc.Root, tbl)
		return doc, tn
	}
	for i := 0; i < 16; i++ {
		doc, tn := newDoc()
		associateCaptions(doc)
		if got, _ := tn.Attrs["pdf.table_caption"].(string); got != "Table 1 Left Caption" {
			t.Fatalf("iteration %d: table caption = %q, want the earlier line (smaller node ID wins ties)", i, got)
		}
	}
}
