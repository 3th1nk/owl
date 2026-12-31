package owl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type streamedSlice struct {
	entry SliceEntry
	doc   *Document
}

func collectStreamSlices(t *testing.T, name string, raw []byte, opts ...Option) (SliceManifest, []streamedSlice) {
	t.Helper()
	var out []streamedSlice
	m, err := StreamSlices(t.Context(), NewSource(name, bytes.NewReader(raw)), func(entry SliceEntry, doc *Document) error {
		out = append(out, streamedSlice{entry: entry, doc: doc})
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamSlices(%s): %v", name, err)
	}
	return m, out
}

func sliceSheetTables(doc *Document) map[string]*TableData {
	out := map[string]*TableData{}
	root := doc.Node(doc.Root)
	for _, gid := range root.Children {
		g := doc.Node(gid)
		if g == nil || g.Group == nil || g.Group.Kind != GroupSheet {
			continue
		}
		for _, cid := range g.Children {
			n := doc.Node(cid)
			if n != nil && n.Type == LabelTable && n.Table != nil {
				if n.Attrs != nil && (n.Attrs["odf.part"] == "chart" || n.Attrs["xls.part"] == "chart") {
					continue
				}
				out[g.Group.Label] = n.Table
				break
			}
		}
	}
	return out
}

func compareSheetSlices(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	m, slices := collectStreamSlices(t, name, raw, opts...)
	if m.Slices != SliceKindSheets {
		t.Fatalf("%s: slices kind = %q, want sheets", name, m.Slices)
	}
	if len(m.Entries) != len(slices) {
		t.Fatalf("%s: manifest entries=%d yielded=%d", name, len(m.Entries), len(slices))
	}
	fullTables := sliceSheetTables(full)
	for i, s := range slices {
		if s.entry.ID != m.Entries[i].ID || s.entry.Label != m.Entries[i].Label {
			t.Errorf("%s entry %d mismatch: yielded=%+v manifest=%+v", name, i, s.entry, m.Entries[i])
		}
		if s.entry.ID != "sheet-"+itoa(i+1) {
			t.Errorf("%s entry %d ID = %q", name, i, s.entry.ID)
		}
		if s.doc == nil || s.doc.Format != m.Format || s.doc.Schema != SchemaVersion {
			t.Fatalf("%s slice %d bad document", name, i)
		}
		requireIR(t, s.doc)
		tables := sliceSheetTables(s.doc)
		got := tables[s.entry.Label]
		want := fullTables[s.entry.Label]
		if got == nil || want == nil {
			t.Fatalf("%s slice %s missing table (got=%v want=%v)", name, s.entry.Label, got != nil, want != nil)
		}
		if got.Rows != want.Rows || got.Cols != want.Cols || !reflect.DeepEqual(got.Cells, want.Cells) {
			t.Errorf("%s slice %s table mismatch: stream=%dx%d parse=%dx%d", name, s.entry.Label, got.Rows, got.Cols, want.Rows, want.Cols)
		}
		// Standalone JSON round-trip.
		data, err := MarshalJSON(s.doc)
		if err != nil {
			t.Fatalf("%s slice %d marshal: %v", name, i, err)
		}
		if _, err := UnmarshalJSON(data); err != nil {
			t.Fatalf("%s slice %d round-trip: %v", name, i, err)
		}
	}
}

func compareSheetSlicesExact(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	wantManifest := Manifest(full)
	m, slices := collectStreamSlices(t, name, raw, opts...)
	if m.Slices != wantManifest.Slices || len(m.Entries) != len(wantManifest.Entries) || len(slices) != len(wantManifest.Entries) {
		t.Fatalf("%s: stream slices=%d manifest=%+v parse=%+v", name, len(slices), m, wantManifest)
	}
	for i, s := range slices {
		wantEntry := wantManifest.Entries[i]
		if s.entry.ID != wantEntry.ID || s.entry.Label != wantEntry.Label || s.entry.Width != wantEntry.Width || s.entry.Height != wantEntry.Height {
			t.Errorf("%s entry %d: stream=%+v parse=%+v", name, i, s.entry, wantEntry)
		}
		wantDoc := Slice(full, i)
		if wantDoc == nil || s.doc == nil {
			t.Fatalf("%s slice %d nil", name, i)
		}
		requireIR(t, s.doc)
		wantKids := wantDoc.Node(wantDoc.Root).Children
		gotKids := s.doc.Node(s.doc.Root).Children
		if len(gotKids) != len(wantKids) {
			t.Fatalf("%s slice %d root children stream=%d parse=%d", name, i, len(gotKids), len(wantKids))
		}
		for j := range wantKids {
			comparePDFNode(t, name, i+1, wantDoc, s.doc, wantDoc.Node(wantKids[j]), s.doc.Node(gotKids[j]))
		}
	}
}

func buildMetaXLSX(t *testing.T) []byte {
	t.Helper()
	return buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"xl/workbook.xml": `<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets>
<sheet name="Data" sheetId="1" r:id="rS1"/>
<sheet name="Empty Hidden" sheetId="2" state="hidden" r:id="rS2"/>
</sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/><Relationship Id="rS2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet2.xml"/></Relationships>`,
		"xl/worksheets/sheet1.xml": `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheetData>
<row r="1"><c r="A1" t="inlineStr"><is><t>Name</t></is></c><c r="B1"><v>5</v></c></row>
<row r="2"><c r="A2" t="inlineStr"><is><t>Apple</t></is></c><c r="B2"><v>7</v></c></row>
</sheetData><tableParts count="1"><tablePart r:id="rT1"/></tableParts><hyperlinks><hyperlink ref="A2" r:id="rL1"/></hyperlinks></worksheet>`,
		"xl/worksheets/sheet2.xml":            `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData/></worksheet>`,
		"xl/worksheets/_rels/sheet1.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rL1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink" Target="https://example.com" TargetMode="External"/><Relationship Id="rT1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/table" Target="../tables/table1.xml"/><Relationship Id="rCm1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments" Target="../comments1.xml"/></Relationships>`,
		"xl/tables/table1.xml":                `<table xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" id="1" name="T1" displayName="T1" ref="A1:B2" headerRowCount="1" totalsRowCount="0"><tableColumns count="2"><tableColumn id="1" name="Name"/><tableColumn id="2" name="Qty"/></tableColumns></table>`,
		"xl/comments1.xml":                    `<?xml version="1.0"?><comments xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><authors><author>Tester</author></authors><commentList><comment ref="A1" authorId="0"><text><r><t>Watch this</t></r></text></comment></commentList></comments>`,
	})
}

func TestStreamSlicesSheetMetadata(t *testing.T) {
	compareSheetSlicesExact(t, "meta.xlsx", buildMetaXLSX(t))
	compareSheetSlicesExact(t, "sales.xlsx", buildTestXlsx(t))
	xlsxFiles, _ := filepath.Glob("testdata/xlsx/*.xlsx")
	for _, path := range xlsxFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		compareSheetSlicesExact(t, filepath.Base(path), raw)
	}
	xlsbFiles, _ := filepath.Glob("testdata/xlsb/*.xlsb")
	for _, path := range xlsbFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var opts []Option
		if strings.Contains(filepath.Base(path), "protected") {
			opts = append(opts, WithPassword("tika"))
		}
		compareSheetSlicesExact(t, filepath.Base(path), raw, opts...)
	}
}

func TestStreamSlicesXLSIncludesEmptySheets(t *testing.T) {
	raw, err := os.ReadFile("testdata/xls/poi-1900-date.xls")
	if err != nil {
		t.Skipf("fixture unavailable: %v", err)
	}
	full, err := Parse(t.Context(), NewSource("poi-1900-date.xls", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	wantManifest := Manifest(full)
	m, slices := collectStreamSlices(t, "poi-1900-date.xls", raw)
	if m.Slices != SliceKindSheets || len(slices) != len(wantManifest.Entries) {
		t.Fatalf("XLS slices=%d manifest=%+v", len(slices), wantManifest)
	}
	for i, s := range slices {
		if s.entry.ID != wantManifest.Entries[i].ID || s.entry.Label != wantManifest.Entries[i].Label {
			t.Errorf("XLS entry %d = %+v, want %+v", i, s.entry, wantManifest.Entries[i])
		}
		requireIR(t, s.doc)
		wantGroup := Slice(full, i).Node(Slice(full, i).Root).Children[0]
		wantNode := Slice(full, i).Node(wantGroup)
		gotGroup := s.doc.Node(s.doc.Root).Children[0]
		gotNode := s.doc.Node(gotGroup)
		if !reflect.DeepEqual(gotNode.Group, wantNode.Group) || !reflect.DeepEqual(gotNode.Attrs, wantNode.Attrs) || !reflect.DeepEqual(gotNode.Prov, wantNode.Prov) {
			t.Errorf("XLS slice %d group mismatch stream=%+v parse=%+v", i, gotNode, wantNode)
		}
	}
}

func TestStreamSlicesZeroChapterEPUB(t *testing.T) {
	entries := map[string]string{
		"mimetype":               "application/epub+zip",
		"META-INF/container.xml": `<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`,
		"OEBPS/content.opf":      `<?xml version="1.0" encoding="utf-8"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0"><metadata xmlns:dc="http://purl.org/dc/elements/1.1/"><dc:title>Empty Book</dc:title></metadata><manifest><item id="aux" href="aux.xhtml" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="aux" linear="no"/></spine></package>`,
		"OEBPS/aux.xhtml":        `<?xml version="1.0"?><html xmlns="http://www.w3.org/1999/xhtml"><body><p>Aux</p></body></html>`,
	}
	raw := buildZipGeneric(t, entries)
	full, err := Parse(t.Context(), NewSource("empty.epub", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	wantManifest := Manifest(full)
	m, slices := collectStreamSlices(t, "empty.epub", raw)
	if m.Slices != SliceKindNone || len(slices) != 1 || slices[0].entry.ID != "doc" || len(wantManifest.Entries) != 1 {
		t.Fatalf("zero-chapter EPUB slices=%+v entries=%+v want=%+v", m, slices, wantManifest)
	}
	if normalizedText(collectText(slices[0].doc)) != normalizedText(collectText(full)) {
		t.Errorf("zero-chapter EPUB doc text mismatch")
	}
}

func TestStreamSlicesSheets(t *testing.T) {
	compareSheetSlices(t, "sales.xlsx", buildTestXlsx(t))
	xlsxFiles, _ := filepath.Glob("testdata/xlsx/*.xlsx")
	for _, path := range xlsxFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		compareSheetSlices(t, filepath.Base(path), raw)
	}
	ods, err := os.ReadFile("testdata/ods/sample-ods.ods")
	if err == nil {
		compareSheetSlices(t, "sample-ods.ods", ods)
	}
	xls, err := os.ReadFile("testdata/xls/sample-xls.xls")
	if err == nil {
		compareSheetSlices(t, "sample-xls.xls", xls)
	}
}

func compareUnitSlicesToParse(t *testing.T, name string, raw []byte, wantKind SliceKind, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	fullManifest := Manifest(full)
	if fullManifest.Slices != wantKind {
		t.Fatalf("%s: Parse manifest slices = %q, want %q", name, fullManifest.Slices, wantKind)
	}
	m, slices := collectStreamSlices(t, name, raw, opts...)
	if m.Slices != wantKind || m.Format != full.Format {
		t.Fatalf("%s: manifest=%+v, want slices %q format %q", name, m, wantKind, full.Format)
	}
	if len(m.Entries) != len(fullManifest.Entries) || len(slices) != len(m.Entries) {
		t.Fatalf("%s: slices stream=%d manifest=%d parse=%d", name, len(slices), len(m.Entries), len(fullManifest.Entries))
	}
	for i, s := range slices {
		wantEntry := fullManifest.Entries[i]
		if s.entry.ID != wantEntry.ID || s.entry.Label != wantEntry.Label || s.entry.Width != wantEntry.Width || s.entry.Height != wantEntry.Height {
			t.Errorf("%s entry %d: stream=%+v parse=%+v", name, i, s.entry, wantEntry)
		}
		wantDoc := Slice(full, i)
		if wantDoc == nil || s.doc == nil {
			t.Fatalf("%s slice %d nil", name, i)
		}
		requireIR(t, s.doc)
		wantKids := wantDoc.Node(wantDoc.Root).Children
		gotKids := s.doc.Node(s.doc.Root).Children
		if len(gotKids) != len(wantKids) {
			t.Fatalf("%s slice %d root children stream=%d parse=%d", name, i, len(gotKids), len(wantKids))
		}
		for j := range wantKids {
			comparePDFNode(t, name, i+1, wantDoc, s.doc, wantDoc.Node(wantKids[j]), s.doc.Node(gotKids[j]))
		}
		data, err := MarshalJSON(s.doc)
		if err != nil {
			t.Fatalf("%s slice %d marshal: %v", name, i, err)
		}
		if _, err := UnmarshalJSON(data); err != nil {
			t.Fatalf("%s slice %d round-trip: %v", name, i, err)
		}
	}
}

func TestStreamSlicesUnits(t *testing.T) {
	// PDF pages.
	compareUnitSlicesToParse(t, "report.pdf", buildAssemblePDF(t), SliceKindPages)
	// OFD pages.
	compareUnitSlicesToParse(t, "two.ofd", buildTwoPageOFD(t), SliceKindPages)
	// PPTX slides.
	pptxFiles, _ := filepath.Glob("testdata/pptx/*.pptx")
	if len(pptxFiles) == 0 {
		t.Skip("no PPTX fixtures present")
	}
	for _, path := range pptxFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		compareUnitSlicesToParse(t, filepath.Base(path), raw, SliceKindSlides)
	}
	// Legacy PPT slides.
	ppt, err := os.ReadFile("testdata/ppt/poi-basic.ppt")
	if err != nil {
		t.Fatal(err)
	}
	compareUnitSlicesToParse(t, "poi-basic.ppt", ppt, SliceKindSlides)
	// EPUB chapters.
	compareUnitSlicesToParse(t, "book.epub", buildTestEPUB(t), SliceKindChapters)
}

func TestStreamSlicesFlowDocs(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		opts []Option
	}{
		{"manual.docx", buildTestDocx(t), nil},
		{"book.odt", buildODFZip(t, "application/vnd.oasis.opendocument.text", `<?xml version="1.0"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:text><text:h text:outline-level="1">Head</text:h><text:p>Body</text:p></office:text></office:body></office:document-content>`), nil},
	}
	if raw, err := os.ReadFile("testdata/doc/sample-doc-rich.doc"); err == nil {
		cases = append(cases, struct {
			name string
			raw  []byte
			opts []Option
		}{"sample-doc-rich.doc", raw, nil})
	}
	for _, tc := range cases {
		full, err := Parse(t.Context(), NewSource(tc.name, bytes.NewReader(tc.raw)))
		if err != nil {
			t.Fatalf("Parse(%s): %v", tc.name, err)
		}
		m, slices := collectStreamSlices(t, tc.name, tc.raw, tc.opts...)
		if m.Slices != SliceKindNone || len(slices) != 1 || slices[0].entry.ID != "doc" {
			t.Fatalf("%s: flow slices = %+v", tc.name, m)
		}
		got := slices[0].doc
		requireIR(t, got)
		if got.Format != full.Format || got.Schema != SchemaVersion {
			t.Fatalf("%s: doc format/schema mismatch", tc.name)
		}
		wantKids := full.Node(full.Root).Children
		gotKids := got.Node(got.Root).Children
		if len(gotKids) != len(wantKids) {
			t.Fatalf("%s: root children stream=%d parse=%d", tc.name, len(gotKids), len(wantKids))
		}
		for j := range wantKids {
			comparePDFNode(t, tc.name, 0, full, got, full.Node(wantKids[j]), got.Node(gotKids[j]))
		}
		if !reflect.DeepEqual(got.Node(got.Root).Attrs, full.Node(full.Root).Attrs) {
			t.Errorf("%s: root attrs stream=%v parse=%v", tc.name, got.Node(got.Root).Attrs, full.Node(full.Root).Attrs)
		}
	}
}

func TestStreamSlicesFallbackAndErrors(t *testing.T) {
	// ODP has no streaming backend: falls back to Parse + Manifest/Slice.
	if raw, err := os.ReadFile("testdata/odp/sample-odp.odp"); err == nil {
		full, err := Parse(t.Context(), NewSource("sample-odp.odp", bytes.NewReader(raw)))
		if err != nil {
			t.Fatalf("Parse ODP: %v", err)
		}
		want := Manifest(full)
		m, slices := collectStreamSlices(t, "sample-odp.odp", raw)
		if m.Slices != want.Slices || len(slices) != len(want.Entries) {
			t.Fatalf("ODP fallback manifest = %+v, want %+v", m, want)
		}
		for i, s := range slices {
			if s.entry.ID != want.Entries[i].ID || s.entry.Label != want.Entries[i].Label {
				t.Errorf("ODP entry %d = %+v, want %+v", i, s.entry, want.Entries[i])
			}
		}
	}
	raw := buildTestXlsx(t)
	stop := errors.New("stop after first slice")
	calls := 0
	_, err := StreamSlices(t.Context(), NewSource("sales.xlsx", bytes.NewReader(raw)), func(SliceEntry, *Document) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop after 1 slice", err, calls)
	}
	if _, err := StreamSlices(t.Context(), nil, func(SliceEntry, *Document) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	if _, err := StreamSlices(t.Context(), NewSource("sales.xlsx", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := StreamSlices(ctx, NewSource("sales.xlsx", bytes.NewReader(raw)), func(SliceEntry, *Document) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	// Mid-stream cancel from the callback after the first page.
	pdfRaw := buildAssemblePDF(t)
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	_, err = StreamSlices(ctx2, NewSource("report.pdf", bytes.NewReader(pdfRaw)), func(SliceEntry, *Document) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 page", err, calls)
	}
}

func TestSliceChapters(t *testing.T) {
	full := parseSourceBytes(t, "book.epub", buildTestEPUB(t))
	if got := SliceCount(full); got != 2 {
		t.Fatalf("EPUB SliceCount = %d, want 2", got)
	}
	m := Manifest(full)
	if m.Slices != SliceKindChapters || len(m.Entries) != 2 {
		t.Fatalf("EPUB manifest = %+v", m)
	}
	if m.Entries[0].ID != "chapter-1" || m.Entries[0].Label != "ch1" ||
		m.Entries[1].ID != "chapter-2" || m.Entries[1].Label != "ch2" {
		t.Fatalf("chapter entries = %+v", m.Entries)
	}
	s0 := Slice(full, 0)
	s1 := Slice(full, 1)
	if s0 == nil || s1 == nil {
		t.Fatal("chapter slices nil")
	}
	txt0 := collectText(s0)
	txt1 := collectText(s1)
	if !strings.Contains(txt0, "Test Book") || !strings.Contains(txt0, "Chapter One") || strings.Contains(txt0, "Chapter Two") {
		t.Errorf("chapter 1 slice text = %q", txt0)
	}
	if strings.Contains(txt1, "Test Book") || strings.Contains(txt1, "Chapter One") || !strings.Contains(txt1, "Chapter Two") {
		t.Errorf("chapter 2 slice text = %q", txt1)
	}
	data, err := SliceJSON(full, 1)
	if err != nil {
		t.Fatalf("SliceJSON chapter: %v", err)
	}
	back, err := UnmarshalJSON(data)
	if err != nil {
		t.Fatalf("chapter JSON round-trip: %v", err)
	}
	if back.Format != FormatEPUB || !strings.Contains(collectText(back), "Chapter Two") {
		t.Fatalf("round-tripped chapter slice wrong")
	}
}

func TestStreamSlicesEncryptedOOXML(t *testing.T) {
	docx := encFixture(t, "ecma376standard_password.docx")
	m, slices := collectStreamSlices(t, "enc.docx", docx, WithPassword(encPassword))
	if m.Format != FormatDOCX || m.Slices != SliceKindNone || len(slices) != 1 {
		t.Fatalf("encrypted DOCX manifest = %+v", m)
	}
	if err := StreamDOCX(t.Context(), NewSource("enc.docx", bytes.NewReader(docx)), func(DOCXBlock) error { return nil }); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("StreamDOCX without password = %v", err)
	}
	xlsx := encFixture(t, "example_password.xlsx")
	m, slices = collectStreamSlices(t, "enc.xlsx", xlsx, WithPassword(encPassword))
	if m.Format != FormatXLSX || m.Slices != SliceKindSheets || len(slices) != len(m.Entries) || len(slices) == 0 {
		t.Fatalf("encrypted XLSX manifest = %+v", m)
	}
	if _, err := StreamSlices(t.Context(), NewSource("enc.xlsx", bytes.NewReader(xlsx)), func(SliceEntry, *Document) error { return nil }); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("StreamSlices without password = %v", err)
	}
}
