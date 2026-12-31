package owl

import (
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// collectStreamPDF runs StreamPDF and returns its yielded pages.
func collectStreamPDF(t *testing.T, name string, raw []byte, opts ...Option) []PDFPage {
	t.Helper()
	var pages []PDFPage
	err := StreamPDF(t.Context(), NewSource(name, bytes.NewReader(raw)), func(p PDFPage) error {
		pages = append(pages, p)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamPDF(%s): %v", name, err)
	}
	return pages
}

// nodePageOf resolves the page a root-level node belongs to (list containers
// carry provenance on their children).
func nodePageOf(doc *Document, n *Node) int {
	if len(n.Prov) > 0 {
		return n.Prov[0].Page
	}
	for _, c := range n.Children {
		if ch := doc.Node(c); ch != nil {
			if p := nodePageOf(doc, ch); p > 0 {
				return p
			}
		}
	}
	return 0
}

// comparePDFStreamToParse parses the same input both ways and verifies that
// every streamed page document matches the whole-document Parse projection
// for that page (root children, text, tables, media metadata, diagnostics).
func comparePDFStreamToParse(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		return // unparsable fixture for this test: covered by dedicated error tests
	}
	pages := collectStreamPDF(t, name, raw, opts...)
	if len(pages) != len(full.Pages) {
		t.Fatalf("%s: stream pages = %d, parse pages = %d", name, len(pages), len(full.Pages))
	}
	groups := map[int][]NodeID{}
	for _, id := range full.Node(full.Root).Children {
		n := full.Node(id)
		groups[nodePageOf(full, n)] = append(groups[nodePageOf(full, n)], id)
	}
	for i, pg := range pages {
		doc := pg.Document
		if doc == nil {
			t.Fatalf("%s page %d: nil document", name, pg.Number)
		}
		if len(doc.Pages) != 1 || doc.Pages[0].Width != pg.Width || doc.Pages[0].Height != pg.Height {
			t.Errorf("%s page %d: page facts %+v / wrapper %vx%v", name, pg.Number, doc.Pages, pg.Width, pg.Height)
		}
		if i < len(full.Pages) && (pg.Width != full.Pages[i].Width || pg.Height != full.Pages[i].Height) {
			t.Errorf("%s page %d: size %vx%v != parse %vx%v", name, pg.Number, pg.Width, pg.Height, full.Pages[i].Width, full.Pages[i].Height)
		}
		if doc.Format != FormatPDF || doc.Schema != SchemaVersion || doc.Node(doc.Root) == nil {
			t.Errorf("%s page %d: document header format=%v schema=%d", name, pg.Number, doc.Format, doc.Schema)
		}
		// Root children must match Parse's root children of this page.
		want := groups[pg.Number]
		got := doc.Node(doc.Root).Children
		if len(got) != len(want) {
			var gotT, wantT []string
			for _, id := range got {
				n := doc.Node(id)
				gotT = append(gotT, string(n.Type)+":"+truncateText(n.Text, 40))
			}
			for _, id := range want {
				n := full.Node(id)
				wantT = append(wantT, string(n.Type)+":"+truncateText(n.Text, 40))
			}
			t.Errorf("%s page %d: root children stream=%d parse=%d\n stream=%v\n parse=%v", name, pg.Number, len(got), len(want), gotT, wantT)
			continue
		}
		for j := range got {
			comparePDFNode(t, name, pg.Number, full, doc, full.Node(want[j]), doc.Node(got[j]))
		}
		// Diagnostics: page-local events (plus document-level events on the
		// first page).
		var wantDiags []Diagnostic
		for _, d := range full.Diagnostics {
			if d.Page == pg.Number || (i == 0 && d.Page == 0) {
				wantDiags = append(wantDiags, d)
			}
		}
		if !reflect.DeepEqual(doc.Diagnostics, wantDiags) {
			t.Errorf("%s page %d: diagnostics mismatch\n stream=%+v\n parse=%+v", name, pg.Number, doc.Diagnostics, wantDiags)
		}
	}
}

func truncateText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}

func mediaMeta(doc *Document, ref *MediaRef) *Media {
	if ref == nil {
		return nil
	}
	if ref.Index < 0 || ref.Index >= len(doc.Media) {
		return &Media{Ref: "<<invalid media index>>"}
	}
	m := doc.Media[ref.Index]
	return &m
}

func comparePDFNode(t *testing.T, name string, page int, fullDoc, streamDoc *Document, a, b *Node) {
	t.Helper()
	where := func() string {
		return name + " page " + streamItoa(page) + " node " + string(a.Type) + " " + truncateText(a.Text, 30)
	}
	if a == nil || b == nil {
		if a != b {
			t.Errorf("%s: nil node mismatch", where())
		}
		return
	}
	if a.Type != b.Type || a.Layer != b.Layer || a.Text != b.Text || a.Level != b.Level {
		t.Errorf("%s: node mismatch full={type=%s layer=%s level=%d text=%q} stream={type=%s layer=%s level=%d text=%q}",
			where(), a.Type, a.Layer, a.Level, a.Text, b.Type, b.Layer, b.Level, b.Text)
		return
	}
	if !reflect.DeepEqual(a.Group, b.Group) || !reflect.DeepEqual(a.Links, b.Links) ||
		!reflect.DeepEqual(a.Style, b.Style) || !reflect.DeepEqual(a.Prov, b.Prov) {
		t.Errorf("%s: metadata mismatch\n full=%+v\nstream=%+v", where(), []any{a.Group, a.Links, a.Style, a.Prov}, []any{b.Group, b.Links, b.Style, b.Prov})
	}
	if !reflect.DeepEqual(a.Attrs, b.Attrs) {
		t.Errorf("%s: attrs mismatch full=%v stream=%v", where(), a.Attrs, b.Attrs)
	}
	if am, bm := mediaMeta(fullDoc, a.Media), mediaMeta(streamDoc, b.Media); !reflect.DeepEqual(am, bm) {
		t.Errorf("%s: media mismatch full=%+v stream=%+v", where(), am, bm)
	}
	comparePDFTable(t, where(), fullDoc, streamDoc, a.Table, b.Table)
	if len(a.Children) != len(b.Children) {
		t.Errorf("%s: children count full=%d stream=%d", where(), len(a.Children), len(b.Children))
		return
	}
	for i := range a.Children {
		comparePDFNode(t, name, page, fullDoc, streamDoc, fullDoc.Node(a.Children[i]), streamDoc.Node(b.Children[i]))
	}
}

func streamItoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func cellMediaMetas(doc *Document, idxs []int) []Media {
	out := make([]Media, 0, len(idxs))
	for _, idx := range idxs {
		if idx >= 0 && idx < len(doc.Media) {
			out = append(out, doc.Media[idx])
		} else {
			out = append(out, Media{Ref: "<<invalid media index>>"})
		}
	}
	return out
}

func comparePDFTable(t *testing.T, where string, fullDoc, streamDoc *Document, a, b *TableData) {
	t.Helper()
	if a == nil || b == nil {
		if a != b {
			t.Errorf("%s: table nil mismatch", where)
		}
		return
	}
	if a.Rows != b.Rows || a.Cols != b.Cols || !reflect.DeepEqual(a.ColX, b.ColX) {
		t.Errorf("%s: table shape full=%dx%d stream=%dx%d colx=%v/%v", where, a.Rows, a.Cols, b.Rows, b.Cols, a.ColX, b.ColX)
	}
	if len(a.Cells) != len(b.Cells) {
		t.Errorf("%s: table rows full=%d stream=%d", where, len(a.Cells), len(b.Cells))
		return
	}
	for i := range a.Cells {
		if len(a.Cells[i]) != len(b.Cells[i]) {
			t.Errorf("%s: table row %d cells full=%d stream=%d", where, i, len(a.Cells[i]), len(b.Cells[i]))
			continue
		}
		for j := range a.Cells[i] {
			ca, cb := a.Cells[i][j], b.Cells[i][j]
			if !reflect.DeepEqual(cellMediaMetas(fullDoc, ca.Media), cellMediaMetas(streamDoc, cb.Media)) {
				t.Errorf("%s: cell(%d,%d) media mismatch", where, i, j)
			}
			ca.Media, cb.Media = nil, nil
			if !reflect.DeepEqual(ca, cb) {
				t.Errorf("%s: cell(%d,%d) mismatch full=%+v stream=%+v", where, i, j, ca, cb)
			}
		}
	}
}

func TestStreamPDFMatchesParse(t *testing.T) {
	cases := []struct {
		name string
		raw  func(*testing.T) []byte
		opts []Option
	}{
		{"basic.pdf", buildTestPDF, nil},
		{"assemble.pdf", buildAssemblePDF, nil},
		{"npage.pdf", func(t *testing.T) []byte { return buildNPagePDF(t, 3) }, nil},
		{"outline.pdf", buildOutlinePDF, nil},
		{"two-column.pdf", buildTwoColumnPDF, nil},
		{"form.pdf", buildFormPDF, nil},
		{"crosspage.pdf", func(t *testing.T) []byte {
			return buildTwoPagePDF3(t,
				[][3]any{{18, 720, "Chapter One"}, {12, 700, "First paragraph ends here."}, {12, 660, "The quick brown fox jumps over the lazy con-"}},
				[][3]any{{12, 720, "tinued across the page boundary."}, {12, 660, "Second paragraph continues without a break"}},
				[][3]any{{12, 720, "and finishes on the third page."}})
		}, nil},
		{"tagged-crosspage.pdf", buildTaggedCrossPagePDF, nil},
		{"tagged-altgeom.pdf", buildTaggedAltGeomPDF, nil},
		{"tagged.pdf", buildTaggedPDF, nil},
		{"tagged-list-table.pdf", buildTaggedListTablePDF, nil},
		{"heading-signals.pdf", buildHeadingSignalsPDF, nil},
		{"outline-promote.pdf", buildOutlinePromotePDF, nil},
		{"media.pdf", buildMediaPDF, []Option{WithPDFMedia(true), WithResourceStore(&mapStore{})}},
		{"scan-ocr.pdf", buildScanPDF, []Option{WithOCR(&stubOCR{lines: []OCRLine{{Poly: [4][2]float64{{1, 1}, {3, 1}, {3, 3}, {1, 3}}, Text: "hello ocr"}}})}},
		{"two-page-scan-ocr.pdf", buildTwoPageScanPDF, []Option{WithOCR(&stubOCR{lines: []OCRLine{{Poly: [4][2]float64{{1, 1}, {3, 1}, {3, 3}, {1, 3}}, Text: "hello ocr"}}})}},
		{"digital-layout.pdf", buildDigitalLayoutPDF, []Option{WithLayout(&stubLayout{regions: []LayoutRegion{
			{Class: "doc_title", Score: 0.9, Box: [4]float64{0, 200, 1700, 300}},
			{Class: "paragraph_title", Score: 0.9, Box: [4]float64{0, 330, 1700, 400}},
		}})}},
		{"scan-layout-formula.pdf", func(t *testing.T) []byte { return buildScanPDFSize(t, 100, 50) }, []Option{
			WithOCR(&stubTextOCR{stubOCR: stubOCR{lines: []OCRLine{
				{Poly: [4][2]float64{{10, 8}, {50, 8}, {50, 20}, {10, 20}}, Text: "when x>0"},
				{Poly: [4][2]float64{{10, 30}, {90, 30}, {90, 40}, {10, 40}}, Text: "fraction block"},
			}}, textByBox: map[[4]float64]string{{15, 8, 30, 20}: "x>0", {5, 25, 95, 45}: "1/2"}}),
			WithLayout(&stubLayout{regions: []LayoutRegion{
				{Class: "inline_formula", Score: 0.9, Box: [4]float64{15, 8, 30, 20}},
				{Class: "display_formula", Score: 0.9, Box: [4]float64{5, 25, 95, 45}},
			}}),
			WithFormula(&stubFormula{byBox: map[[4]float64]string{{5, 25, 95, 45}: `\frac{1}{2}`, {15, 8, 30, 20}: "x>0"}}),
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			comparePDFStreamToParse(t, tc.name, tc.raw(t), tc.opts...)
		})
	}
	files, _ := filepath.Glob("testdata/pdf/*.pdf")
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.Base(path), func(t *testing.T) {
			comparePDFStreamToParse(t, filepath.Base(path), raw)
		})
	}
}

// buildTwoPageScanPDF builds a text-less two-page image PDF: each page is a
// 4x4 DeviceGray bitmap, MediaBox 400x200 (same layout as buildScanPDF).
func buildTwoPageScanPDF(t *testing.T) []byte {
	t.Helper()
	pix := []byte{16, 32, 64, 128, 200, 240, 8, 48, 96, 160, 220, 250, 4, 12, 20, 28}
	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	zw.Write(pix)
	zw.Close()
	var buf bytes.Buffer
	offsets := map[int]int{}
	writeObj := func(num int, body string) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nendobj\n", num, body)
	}
	writeStream := func(num int, dictFmt string, data []byte) {
		offsets[num] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n%s\nstream\n", num, fmt.Sprintf(dictFmt, len(data)))
		buf.Write(data)
		buf.WriteString("\nendstream\nendobj\n")
	}
	writeObj(1, `<< /Type /Catalog /Pages 2 0 R >>`)
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] /Resources << /XObject << /Im0 7 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 400 200] /Resources << /XObject << /Im0 7 0 R >> >> /Contents 6 0 R >>`)
	writeStream(5, `<< /Length %d >>`, []byte("0 0 0 rg\n"))
	writeStream(6, `<< /Length %d >>`, []byte("0 0 0 rg\n"))
	writeStream(7, `<< /Type /XObject /Subtype /Image /Width 4 /Height 4 /ColorSpace /DeviceGray /BitsPerComponent 8 /Filter /FlateDecode /Length %d >>`, comp.Bytes())
	xref := buf.Len()
	buf.WriteString("xref\n0 8\n0000000000 65535 f\r\n")
	for n := 1; n <= 7; n++ {
		fmt.Fprintf(&buf, "%010d 00000 n\r\n", offsets[n])
	}
	buf.WriteString("trailer\n<< /Size 8 /Root 1 0 R >>\nstartxref\n")
	fmt.Fprintf(&buf, "%d\n%%%%EOF\n", xref)
	return buf.Bytes()
}

func TestStreamPDFWithPages(t *testing.T) {
	raw := buildNPagePDF(t, 4)
	comparePDFStreamToParse(t, "npage.pdf", raw, WithPages("1,3-4"))
	pages := collectStreamPDF(t, "npage.pdf", raw, WithPages("1,3-4"))
	var nums []int
	for _, p := range pages {
		nums = append(nums, p.Number)
	}
	if !reflect.DeepEqual(nums, []int{1, 3, 4}) {
		t.Fatalf("page numbers = %v, want [1 3 4]", nums)
	}
}

func TestStreamPDFCallbackAndErrors(t *testing.T) {
	raw := buildNPagePDF(t, 3)
	stop := errors.New("stop after first page")
	calls := 0
	err := StreamPDF(t.Context(), NewSource("npage.pdf", bytes.NewReader(raw)), func(PDFPage) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v, calls=%d, want stop preserved after 1 page", err, calls)
	}
	if err := StreamPDF(t.Context(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(PDFPage) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-PDF error = %v, want ErrUnsupported", err)
	}
	if err := StreamPDF(t.Context(), NewSource("x.pdf", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamPDF(t.Context(), nil, func(PDFPage) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamPDF(ctx, NewSource("npage.pdf", bytes.NewReader(raw)), func(PDFPage) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	// Cancellation during the stream stops on the next page boundary.
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamPDF(ctx2, NewSource("npage.pdf", bytes.NewReader(raw)), func(PDFPage) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 page", err, calls)
	}
}

func TestStreamPDFCrossPageContent(t *testing.T) {
	raw := buildTwoPagePDF3(t,
		[][3]any{{18, 720, "Chapter One"}, {12, 700, "First paragraph ends here."}, {12, 660, "The quick brown fox jumps over the lazy con-"}},
		[][3]any{{12, 720, "tinued across the page boundary."}, {12, 660, "Second paragraph continues without a break"}},
		[][3]any{{12, 720, "and finishes on the third page."}})
	pages := collectStreamPDF(t, "crosspage.pdf", raw)
	if len(pages) != 3 {
		t.Fatalf("pages = %d, want 3", len(pages))
	}
	var p1 []string
	Walk(pages[0].Document, func(n *Node) bool {
		if n.Layer == LayerBody && n.Type == LabelText && n.Text != "" {
			p1 = append(p1, n.Text)
		}
		return true
	})
	if len(p1) != 2 || p1[1] != "The quick brown fox jumps over the lazy continued across the page boundary." {
		t.Fatalf("page 1 merged text = %q", p1)
	}
	n1 := pages[0].Document.Node(pages[0].Document.Root).Children
	merged := pages[0].Document.Node(n1[len(n1)-1])
	if len(merged.Prov) != 2 || merged.Prov[0].Page != 1 || merged.Prov[1].Page != 2 {
		t.Fatalf("merged node provenance = %+v, want pages 1 and 2", merged.Prov)
	}
	// Page 2 must not still carry the absorbed continuation line.
	var p2 []string
	Walk(pages[1].Document, func(n *Node) bool {
		if n.Layer == LayerBody && n.Type == LabelText && n.Text != "" {
			p2 = append(p2, n.Text)
		}
		return true
	})
	if len(p2) != 1 || !strings.HasPrefix(p2[0], "Second paragraph") {
		t.Fatalf("page 2 body text = %q", p2)
	}
	// Page 3's continuation joins page 2's second paragraph, not page 1.
	var p3 []string
	Walk(pages[2].Document, func(n *Node) bool {
		if n.Layer == LayerBody && n.Type == LabelText && n.Text != "" {
			p3 = append(p3, n.Text)
		}
		return true
	})
	if len(p3) != 0 {
		t.Fatalf("page 3 body text = %q, want empty (absorbed into page 2)", p3)
	}
	var p2b []string
	Walk(pages[1].Document, func(n *Node) bool {
		if n.Layer == LayerBody && n.Type == LabelText && n.Text != "" {
			p2b = append(p2b, n.Text)
		}
		return true
	})
	if !strings.HasSuffix(p2b[len(p2b)-1], "and finishes on the third page.") {
		t.Fatalf("page 2 continuation merge = %q", p2b)
	}
}

func TestStreamPDFStructTableCrossPage(t *testing.T) {
	raw := buildTaggedCrossPagePDF(t)
	pages := collectStreamPDF(t, "tagged-crosspage.pdf", raw)
	if len(pages) != 2 {
		t.Fatalf("pages = %d, want 2", len(pages))
	}
	var tables []*Node
	Walk(pages[0].Document, func(n *Node) bool {
		if n.Type == LabelTable {
			tables = append(tables, n)
		}
		return true
	})
	if len(tables) != 1 {
		t.Fatalf("page 1 tables = %d, want 1", len(tables))
	}
	if tables[0].Table.Rows != 3 || tables[0].Table.Cells[2][0].Text != "P2 second" {
		t.Fatalf("merged table = %+v", tables[0].Table)
	}
	if !tables[0].Table.Cells[0][0].Header {
		t.Errorf("merged table first row not marked header")
	}
	if len(tables[0].Prov) != 2 || tables[0].Prov[1].Page != 2 {
		t.Errorf("merged table provenance = %+v", tables[0].Prov)
	}
	var p2Tables int
	Walk(pages[1].Document, func(n *Node) bool {
		if n.Type == LabelTable {
			p2Tables++
		}
		return true
	})
	if p2Tables != 0 {
		t.Errorf("page 2 keeps %d table node(s), want 0 after cross-page merge", p2Tables)
	}
}
