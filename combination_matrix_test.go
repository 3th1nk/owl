package owl

// Combination regression matrix (ROADMAP milestone A): containers, recursion,
// chunking, source maps, slicing and exports interacting with each other.
// Every case asserts specific content and structure, not error-free-ness.

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// 1. ZIP + XLSX -> recursion -> Chunk: every worksheet table appears exactly
// once across the chunk stream (labelled by its sheet in the heading path).
func TestComboZipXLSXChunks(t *testing.T) {
	// Build a two-sheet workbook with owl's own writer: each sheet carries a
	// distinct table, so "each table appears exactly once" is assertable.
	wb := &Document{Schema: SchemaVersion, Root: 0, Nodes: []*Node{{ID: 0, Type: LabelGroup, Group: &Group{Kind: GroupRoot}}}}
	for _, head := range []string{"H1A", "H2B"} {
		id := wb.NewNode()
		n := wb.Node(id)
		n.Layer, n.Type = LayerBody, LabelTable
		n.Table = &TableData{Rows: 1, Cols: 1, Cells: [][]Cell{{{Text: head}}}}
		wb.AddChild(wb.Root, id)
	}
	var xlsx bytes.Buffer
	if err := XLSX(wb, &xlsx); err != nil {
		t.Fatalf("workbook build: %v", err)
	}
	data := buildZIP(t, map[string][]byte{"quotes.xlsx": xlsx.Bytes()})
	doc, err := Parse(t.Context(), NewSource("a.zip", bytes.NewReader(data)), WithRecursion(2))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	requireIR(t, doc)
	chunks := Chunks(doc, ChunkOptions{Budget: 800})
	headers := strings.Count(strings.Join(chunkTexts(chunks), "\n"), "| H")
	if headers != 2 {
		t.Errorf("worksheet table renders = %d, want 2 (H1A and H2B, each exactly once)", headers)
	}
}

// 2. ZIP + PDF -> recursion -> Source Map: the mapped span of the embedded
// PDF's content carries the attachment anchor and the original page number.
func TestComboZipPDFSourceMap(t *testing.T) {
	pdf, _ := osReadFile("testdata/pdf/span-table.pdf")
	data := buildZIP(t, map[string][]byte{"span-table.pdf": pdf})
	doc, err := Parse(t.Context(), NewSource("a.zip", bytes.NewReader(data)), WithRecursion(2))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	requireIR(t, doc)
	md, spans := MarkdownMapped(doc)
	found := false
	for _, s := range spans {
		text := md[s.Start:s.End]
		if !strings.Contains(text, "A1+B1") {
			continue
		}
		for _, pv := range s.Prov {
			if pv.Page != 1 {
				t.Errorf("embedded pdf span page = %d, want 1", pv.Page)
			}
			for _, l := range pv.Locators {
				if l.Value == "attachment:span-table.pdf" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Errorf("no span for the embedded pdf content carries the attachment anchor")
	}
}

// 3. EML + DOCX -> recursion -> Markdown: subject, body and attachment table
// content are all present, nothing lost.
func TestComboEMLDOCXMarkdown(t *testing.T) {
	docx, _ := osReadFile("testdata/docx/poi-table.docx")
	eml := buildEMLWithAttachments(t, map[string][]byte{"poi-table.docx": docx})
	doc, err := Parse(t.Context(), NewSource("mail.eml", bytes.NewReader(eml)), WithRecursion(2))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	requireIR(t, doc)
	md := Markdown(doc)
	for _, want := range []string{"财务邮件", "请查收附件", "SDT Cell 1"} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown missing %q", want)
		}
	}
}

// 4. MSG + XLSX -> recursion -> JSON: parent/child relations and media
// references survive serialization.
func TestComboMSGXLSXJSON(t *testing.T) {
	xlsx, _ := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	data := buildMSG(t, "季度报价", "李四", []byte("body"), map[string][]byte{"quotes.xlsx": xlsx})
	doc, err := Parse(t.Context(), NewSource("m.msg", bytes.NewReader(data)), WithRecursion(2))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	j, err := MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	back, err := UnmarshalJSON(j)
	if err != nil {
		t.Fatalf("UnmarshalJSON: %v", err)
	}
	requireIR(t, back)
	if back.Format != FormatMSG {
		t.Errorf("round-trip format = %v", back.Format)
	}
	if !strings.Contains(string(j), `"kind":"attachment"`) {
		t.Errorf("json lost the attachment group")
	}
}

// 5. PDF table with an in-cell image -> XLSX export -> re-parse: cell text
// round-trips and the workbook carries the anchored image.
func TestComboPDFTableCellImageToXLSX(t *testing.T) {
	data := buildCellMediaPDF(t, 1)
	store := &mapStore{}
	doc, err := Parse(t.Context(), NewSource("cellimg.pdf", bytes.NewReader(data)),
		WithResourceStore(store), WithPDFMedia(true))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cellMedia := 0
	for _, n := range doc.Nodes {
		if n.Table != nil {
			for _, row := range n.Table.Cells {
				for _, c := range row {
					cellMedia += len(c.Media)
				}
			}
		}
	}
	if cellMedia == 0 {
		t.Fatal("no in-cell media attributed by the parse")
	}
	var buf bytes.Buffer
	if err := XLSX(doc, &buf, WithMediaSource(store.mediaSource())); err != nil {
		t.Fatalf("XLSX export: %v", err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("workbook zip: %v", err)
	}
	hasMedia, hasDrawing := false, false
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "xl/media/image1.") {
			hasMedia = true
		}
		if f.Name == "xl/drawings/drawing1.xml" {
			hasDrawing = true
		}
	}
	if !hasMedia || !hasDrawing {
		t.Errorf("workbook missing media (%v) or drawing (%v)", hasMedia, hasDrawing)
	}
	back, err := Parse(t.Context(), NewSource("out.xlsx", bytes.NewReader(buf.Bytes())))
	if err != nil {
		t.Fatalf("re-parse: %v", err)
	}
	tables := Tables(back)
	if len(tables) == 0 || tables[0].Cells[0][0].Text != "Name Value" {
		t.Errorf("round-trip cell text broken: %d tables", len(tables))
	}
}

// 6. Multi-page PDF -> Chunk -> Source Map: a paragraph continued across the
// page boundary carries both page rectangles in its provenance.
func TestComboMultiPageChunkSourceMap(t *testing.T) {
	data := buildTwoPageParagraphPDF(t)
	doc, err := Parse(t.Context(), NewSource("two.pdf", bytes.NewReader(data)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	requireIR(t, doc)
	chunks := Chunks(doc, ChunkOptions{Budget: 2000})
	bothChunks, bothSpans := false, false
	for _, c := range chunks {
		if pagesOf(c.Prov).count(1) > 0 && pagesOf(c.Prov).count(2) > 0 &&
			strings.Contains(c.Text, "crossing the page boundary") {
			bothChunks = true
		}
	}
	md, spans := MarkdownMapped(doc)
	for _, s := range spans {
		if pagesOf(s.Prov).count(1) > 0 && pagesOf(s.Prov).count(2) > 0 &&
			strings.Contains(md[s.Start:s.End], "crossing the page boundary") {
			bothSpans = true
		}
	}
	if !bothChunks {
		t.Errorf("no chunk spans pages 1-2 with the continued paragraph")
	}
	if !bothSpans {
		t.Errorf("no markdown span covers both pages of the continued paragraph")
	}
}

// pagesOf counts how many provenance entries carry the given page number.
type pageSet map[int]int

func pagesOf(prov []Provenance) pageSet {
	p := pageSet{}
	for _, pv := range prov {
		if pv.Page > 0 {
			p[pv.Page]++
		}
	}
	return p
}
func (p pageSet) count(page int) int { return p[page] }

// 7. XLSX -> Slice -> JSON -> Unmarshal: remapped references stay inside the
// slice document.
func TestComboXLSXSliceRoundTrip(t *testing.T) {
	xlsx, _ := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	doc, err := Parse(t.Context(), NewSource("book.xlsx", bytes.NewReader(xlsx)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	n := SliceCount(doc)
	if n < 2 {
		t.Fatalf("slices = %d, want at least one per sheet", n)
	}
	for i := 0; i < n; i++ {
		slice := Slice(doc, i)
		requireIR(t, slice)
		j, err := SliceJSON(doc, i)
		if err != nil {
			t.Fatalf("SliceJSON %d: %v", i, err)
		}
		back, err := UnmarshalJSON(j)
		if err != nil {
			t.Fatalf("Unmarshal %d: %v", i, err)
		}
		requireIR(t, back)
		if len(back.Media) != len(slice.Media) {
			t.Errorf("slice %d media count changed across json round-trip", i)
		}
	}
}

// 8. Cancellation: a canceled context aborts the parse with the context
// error instead of producing a document.
func TestComboCancellation(t *testing.T) {
	xlsx, _ := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	files := map[string][]byte{}
	for i := 0; i < 8; i++ {
		files[strings.Repeat("d", i+1)+"/quotes.xlsx"] = xlsx
	}
	data := buildZIP(t, files)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Parse(ctx, NewSource("outer.zip", bytes.NewReader(data)), WithRecursion(2))
	if err == nil {
		t.Fatal("parse succeeded on a canceled context")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

// buildTwoPageParagraphPDF builds a two-page PDF whose paragraph continues
// across the page boundary (page 1 ends mid-sentence, page 2 completes it).
func buildTwoPageParagraphPDF(t *testing.T) []byte {
	t.Helper()
	comp := func(s string) []byte {
		var out bytes.Buffer
		w := zlib.NewWriter(&out)
		w.Write([]byte(s))
		w.Close()
		return out.Bytes()
	}
	c1 := comp("BT /F2 10 Tf 72 700 Td (Quarterly revenue grew across every region, crossing the page boundary) Tj ET")
	c2 := comp("BT /F2 10 Tf 72 700 Td (before the fiscal year closed.) Tj ET")

	var buf bytes.Buffer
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
	writeObj(2, `<< /Type /Pages /Kids [3 0 R 4 0 R] /Count 2 >>`)
	writeObj(3, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F2 7 0 R >> >> /Contents 5 0 R >>`)
	writeObj(4, `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F2 7 0 R >> >> /Contents 6 0 R >>`)
	writeObj(7, `<< /Type /Font /Subtype /Type1 /Encoding /WinAnsiEncoding >>`)
	writeStream(5, "<< /Length "+fmt.Sprint(len(c1))+" /Filter /FlateDecode >>", c1)
	writeStream(6, "<< /Length "+fmt.Sprint(len(c2))+" /Filter /FlateDecode >>", c2)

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
