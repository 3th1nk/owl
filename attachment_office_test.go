package owl

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"
)

// buildEmbeddedHostDOCX builds an ordered DOCX with three embedded parts in
// word/embeddings/: a nested xlsx package, a legacy DOC compound file (OLE
// object stored as raw CFB) and a plain-text attachment.
func buildEmbeddedHostDOCX(t *testing.T) ([]byte, []byte, []byte, []byte) {
	t.Helper()
	xlsxData := buildOfficeTestXLSX(t, "Embedded Excel Cell")
	docData, err := os.ReadFile("testdata/doc/sample-doc.doc")
	if err != nil {
		t.Fatalf("read doc fixture: %v", err)
	}
	txtData := []byte("embedded notes line")
	data := buildZIPOrdered(t, []zipFixture{
		{"_rels/.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`)},
		{"[Content_Types].xml", []byte(`<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/><Override PartName="/word/embeddings/Microsoft_Excel_Worksheet1.xlsx" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"/><Override PartName="/word/embeddings/oleObject1.bin" ContentType="application/vnd.openxmlformats-officedocument.oleObject"/><Override PartName="/word/embeddings/notes.txt" ContentType="text/plain"/></Types>`)},
		{"word/document.xml", []byte(`<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body><w:p><w:r><w:t>Host document body</w:t></w:r></w:p></w:body></w:document>`)},
		{"word/embeddings/Microsoft_Excel_Worksheet1.xlsx", xlsxData},
		{"word/embeddings/oleObject1.bin", docData},
		{"word/embeddings/notes.txt", txtData},
		{"word/theme/theme1.xml", []byte(`<?xml version="1.0"?><a:theme xmlns:a="urn:test"/>`)},
	})
	return data, xlsxData, docData, txtData
}

// buildOfficeTestXLSX builds a minimal ordered XLSX whose single cell holds text.
func buildOfficeTestXLSX(t *testing.T, text string) []byte {
	t.Helper()
	return buildZIPOrdered(t, []zipFixture{
		{"_rels/.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`)},
		{"[Content_Types].xml", []byte(`<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`)},
		{"xl/workbook.xml", []byte(`<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Sheet1" sheetId="1" r:id="rS1"/></sheets></workbook>`)},
		{"xl/_rels/workbook.xml.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`)},
		{"xl/styles.xml", []byte(`<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cellStyleXfs><xf numFmtId="0"/></cellStyleXfs><cellXfs><xf numFmtId="0"/></cellXfs></styleSheet>`)},
		{"xl/worksheets/sheet1.xml", []byte(`<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>` + text + `</t></is></c></row></sheetData></worksheet>`)},
	})
}

// buildOfficeTestPPTX builds a minimal ordered PPTX with one slide.
func buildOfficeTestPPTX(t *testing.T) []byte {
	t.Helper()
	return buildZIPOrdered(t, []zipFixture{
		{"_rels/.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`)},
		{"[Content_Types].xml", []byte(`<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`)},
		{"ppt/presentation.xml", []byte(`<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/></p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`)},
		{"ppt/_rels/presentation.xml.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`)},
		{"ppt/slides/slide1.xml", []byte(`<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree><p:sp><p:nvSpPr><p:cNvPr name="Title"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>Host Slides</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`)},
	})
}

func TestOfficeEmbeddedDOCXInspectAndOpenAttachments(t *testing.T) {
	host, xlsxData, docData, txtData := buildEmbeddedHostDOCX(t)
	ctx := context.Background()
	src := NewSource("host.docx", bytes.NewReader(host))

	// Without recursion the IR carries no embedded attachment nodes.
	doc, err := Parse(ctx, src)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if doc.Format != FormatDOCX {
		t.Fatalf("format = %q, want docx", doc.Format)
	}
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerNotes {
			t.Errorf("unexpected notes node without recursion: %q", n.Text)
		}
		return true
	})

	info, err := Inspect(ctx, NewSource("host.docx", bytes.NewReader(host)))
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if len(info.Attachments) != 3 {
		t.Fatalf("Inspect attachments = %+v, want 3 entries", info.Attachments)
	}
	wantNames := []string{
		"word/embeddings/Microsoft_Excel_Worksheet1.xlsx",
		"word/embeddings/oleObject1.bin",
		"word/embeddings/notes.txt",
	}
	wantSizes := []int64{int64(len(xlsxData)), int64(len(docData)), int64(len(txtData))}
	for i, want := range wantNames {
		if info.Attachments[i].ID != i+1 || info.Attachments[i].Name != want {
			t.Errorf("attachment %d = %+v, want ID %d name %q", i, info.Attachments[i], i+1, want)
		}
		if info.Attachments[i].Size != wantSizes[i] {
			t.Errorf("attachment %d size = %d, want %d", i, info.Attachments[i].Size, wantSizes[i])
		}
	}
	if got := info.Attachments[0].MIMEType; got != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Errorf("xlsx attachment MIME = %q", got)
	}
	if got := info.Attachments[1].MIMEType; got != "application/vnd.openxmlformats-officedocument.oleObject" {
		t.Errorf("ole attachment MIME = %q", got)
	}

	atts, err := OpenAttachments(ctx, NewSource("host.docx", bytes.NewReader(host)))
	if err != nil {
		t.Fatalf("OpenAttachments: %v", err)
	}
	list := atts.List()
	if len(list) != 3 || list[0].Name != wantNames[0] || list[1].Name != wantNames[1] || list[2].Name != wantNames[2] {
		t.Fatalf("List = %+v", list)
	}
	read := func(id int) []byte {
		t.Helper()
		data, err := atts.Read(ctx, id)
		if err != nil {
			t.Fatalf("Read(%d): %v", id, err)
		}
		return data
	}
	if !bytes.Equal(read(1), xlsxData) {
		t.Errorf("Read(1) does not return the embedded xlsx bytes")
	}
	if !bytes.Equal(read(2), docData) {
		t.Errorf("Read(2) does not return the raw legacy DOC compound bytes")
	}
	if got := read(3); string(got) != "embedded notes line" {
		t.Errorf("Read(3) = %q", got)
	}
	parsed, err := atts.Parse(ctx, 1)
	if err != nil {
		t.Fatalf("Parse(1): %v", err)
	}
	if parsed.Format != FormatXLSX || !documentJSONContains(t, parsed, "Embedded Excel Cell") {
		t.Errorf("Parse(1) format = %q, content missing", parsed.Format)
	}
	parsed, err = atts.Parse(ctx, 2)
	if err != nil {
		t.Fatalf("Parse(2): %v", err)
	}
	if parsed.Format != FormatDOC {
		t.Errorf("Parse(2) format = %q, want doc", parsed.Format)
	}
	if _, err := atts.Read(ctx, 4); err == nil {
		t.Error("Read(4) should fail out of range")
	}
}

func TestOfficeEmbeddedDOCXRecursion(t *testing.T) {
	host, xlsxData, docData, txtData := buildEmbeddedHostDOCX(t)
	doc, err := Parse(context.Background(), NewSource("host.docx", bytes.NewReader(host)), WithRecursion(1))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	notes := map[string]*Node{}
	groups := map[string]*Node{}
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerNotes && n.Attrs["docx.part"] == "attachment" {
			notes[n.Text] = n
		}
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupAttachment {
			groups[n.Group.Label] = n
		}
		return true
	})
	names := []string{
		"word/embeddings/Microsoft_Excel_Worksheet1.xlsx",
		"word/embeddings/oleObject1.bin",
		"word/embeddings/notes.txt",
	}
	sizes := map[string]int64{
		names[0]: int64(len(xlsxData)),
		names[1]: int64(len(docData)),
		names[2]: int64(len(txtData)),
	}
	for _, name := range names {
		n := notes[name]
		if n == nil {
			t.Fatalf("missing notes attachment node %q (have %v)", name, mapKeys(notes))
		}
		if n.Media == nil {
			t.Errorf("attachment node %q has no media entry", name)
		} else {
			m := doc.Media[n.Media.Index]
			if m.Name != name || m.Size != sizes[name] || m.SHA256 == "" {
				t.Errorf("media for %q = %+v", name, m)
			}
		}
		if len(n.Prov) == 0 || len(n.Prov[0].Locators) == 0 || n.Prov[0].Locators[0].Value != "attachment:"+name {
			t.Errorf("attachment node %q provenance = %+v", name, n.Prov)
		}
		if groups[name] == nil {
			t.Errorf("missing GroupAttachment for %q", name)
		}
	}
	// Folded content: nested xlsx cell, legacy doc text, plain text.
	if !documentJSONContains(t, doc, "Embedded Excel Cell") {
		t.Error("recursive xlsx content missing from parent IR")
	}
	if !documentJSONContains(t, doc, "embedded notes line") {
		t.Error("recursive txt content missing from parent IR")
	}
	parsed := 0
	for _, d := range doc.Diagnostics {
		if d.Code == "container.attachment_parsed" {
			parsed++
		}
		if d.Code == "container.attachment_failed" || d.Code == "container.attachment_skipped" {
			t.Errorf("unexpected diagnostic: %+v", d)
		}
	}
	if parsed != 3 {
		t.Errorf("attachment_parsed diagnostics = %d, want 3", parsed)
	}
	// Every merged child node carries the attachment anchor for its path.
	for _, name := range names {
		g := groups[name]
		anchored := false
		Walk(doc, func(n *Node) bool {
			if n.Parent == g.ID {
				for _, p := range n.Prov {
					for _, l := range p.Locators {
						if l.Value == "attachment:"+name {
							anchored = true
						}
					}
				}
			}
			return true
		})
		if !anchored {
			t.Errorf("no merged child of %q carries the attachment anchor", name)
		}
	}
}

func TestOfficeEmbeddedXLSXAndPPTXRecursion(t *testing.T) {
	// XLSX host with an embedded text document.
	xlsxHost := buildZIPOrdered(t, []zipFixture{
		{"_rels/.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`)},
		{"[Content_Types].xml", []byte(`<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`)},
		{"xl/workbook.xml", []byte(`<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Sheet1" sheetId="1" r:id="rS1"/></sheets></workbook>`)},
		{"xl/_rels/workbook.xml.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`)},
		{"xl/styles.xml", []byte(`<?xml version="1.0"?><styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><cellStyleXfs><xf numFmtId="0"/></cellStyleXfs><cellXfs><xf numFmtId="0"/></cellXfs></styleSheet>`)},
		{"xl/worksheets/sheet1.xml", []byte(`<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>Host cell</t></is></c></row></sheetData></worksheet>`)},
		{"xl/embeddings/embedded.txt", []byte("xlsx embedded text")},
	})
	doc, err := Parse(context.Background(), NewSource("host.xlsx", bytes.NewReader(xlsxHost)), WithRecursion(1))
	if err != nil {
		t.Fatalf("Parse xlsx: %v", err)
	}
	if !hasAttachmentNotes(doc, "xlsx.part", "xl/embeddings/embedded.txt") {
		t.Error("xlsx attachment notes node missing")
	}
	if !documentJSONContains(t, doc, "xlsx embedded text") {
		t.Error("xlsx embedded content missing")
	}

	// PPTX host with an embedded text document.
	pptxEntries := []zipFixture{
		{"_rels/.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rP" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/></Relationships>`)},
		{"[Content_Types].xml", []byte(`<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`)},
		{"ppt/presentation.xml", []byte(`<?xml version="1.0"?><p:presentation xmlns:p="urn:p" xmlns:r="urn:r"><p:sldIdLst><p:sldId id="256" r:id="rS1"/></p:sldIdLst><p:sldSz cx="12192000" cy="6858000"/></p:presentation>`)},
		{"ppt/_rels/presentation.xml.rels", []byte(`<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rS1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/slide" Target="slides/slide1.xml"/></Relationships>`)},
		{"ppt/slides/slide1.xml", []byte(`<?xml version="1.0"?><p:sld xmlns:p="urn:p" xmlns:a="urn:a"><p:cSld><p:spTree><p:sp><p:nvSpPr><p:cNvPr name="Title"/><p:nvPr><p:ph type="title"/></p:nvPr></p:nvSpPr><p:txBody><a:p><a:r><a:t>Host Slides</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`)},
		{"ppt/embeddings/embedded.txt", []byte("pptx embedded text")},
	}
	doc, err = Parse(context.Background(), NewSource("host.pptx", bytes.NewReader(buildZIPOrdered(t, pptxEntries))), WithRecursion(1))
	if err != nil {
		t.Fatalf("Parse pptx: %v", err)
	}
	if !hasAttachmentNotes(doc, "pptx.part", "ppt/embeddings/embedded.txt") {
		t.Error("pptx attachment notes node missing")
	}
	if !documentJSONContains(t, doc, "pptx embedded text") {
		t.Error("pptx embedded content missing")
	}
}

// buildODFEmbeddedHost builds an ordered ODT host with one spreadsheet object
// (Object 1) and one chart object (Object 2, not a document and skipped).
func buildODFEmbeddedHost(t *testing.T, withManifestEntry bool) []byte {
	t.Helper()
	odsContent := `<?xml version="1.0"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:spreadsheet><table:table table:name="Data"><table:table-row><table:table-cell office:value-type="string"><text:p>Embedded Cell Value</text:p></table:table-cell></table:table-row></table:table></office:spreadsheet></office:body></office:document-content>`
	hostContent := `<?xml version="1.0"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:text><text:p>Host ODF body</text:p></office:text></office:body></office:document-content>`
	manifest := `<?xml version="1.0"?><manifest:manifest xmlns:manifest="urn:oasis:names:tc:opendocument:xmlns:manifest:1.0">`
	if withManifestEntry {
		manifest += `<manifest:file-entry manifest:full-path="Object 1/" manifest:media-type="application/vnd.oasis.opendocument.spreadsheet"/>`
	}
	manifest += `<manifest:file-entry manifest:full-path="Object 2/" manifest:media-type="application/vnd.oasis.opendocument.chart"/></manifest:manifest>`
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateHeader(&zip.FileHeader{Name: "mimetype", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("application/vnd.oasis.opendocument.text"))
	writeZip := func(name, data string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(data))
	}
	writeZip("content.xml", hostContent)
	writeZip("META-INF/manifest.xml", manifest)
	writeZip("Object 1/content.xml", odsContent)
	writeZip("Object 1/styles.xml", `<office:document-styles xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"/>`)
	writeZip("Object 2/content.xml", `<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:chart="urn:oasis:names:tc:opendocument:xmlns:chart:1.0"><office:body><office:chart><chart:chart/></office:chart></office:body></office:document-content>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestOfficeEmbeddedODFInspectReadRecursion(t *testing.T) {
	ctx := context.Background()
	for _, withManifest := range []bool{true, false} {
		host := buildODFEmbeddedHost(t, withManifest)
		info, err := Inspect(ctx, NewSource("host.odt", bytes.NewReader(host)))
		if err != nil {
			t.Fatalf("Inspect (manifest=%v): %v", withManifest, err)
		}
		if len(info.Attachments) != 1 {
			t.Fatalf("Inspect attachments (manifest=%v) = %+v, want 1 document object", withManifest, info.Attachments)
		}
		att := info.Attachments[0]
		if att.ID != 1 || att.Name != "Object 1" || att.MIMEType != "application/vnd.oasis.opendocument.spreadsheet" || att.Size == 0 {
			t.Errorf("attachment (manifest=%v) = %+v", withManifest, att)
		}

		atts, err := OpenAttachments(ctx, NewSource("host.odt", bytes.NewReader(host)))
		if err != nil {
			t.Fatalf("OpenAttachments (manifest=%v): %v", withManifest, err)
		}
		payload, err := atts.Read(ctx, 1)
		if err != nil {
			t.Fatalf("Read (manifest=%v): %v", withManifest, err)
		}
		sub, err := Parse(ctx, NewSource("Object 1", bytes.NewReader(payload)))
		if err != nil {
			t.Fatalf("Parse embedded ODS (manifest=%v): %v", withManifest, err)
		}
		if sub.Format != FormatODS || !documentJSONContains(t, sub, "Embedded Cell Value") {
			t.Errorf("embedded ODS format = %q, content missing (manifest=%v)", sub.Format, withManifest)
		}
		parsed, err := atts.Parse(ctx, 1)
		if err != nil || parsed.Format != FormatODS {
			t.Fatalf("Attachments.Parse (manifest=%v): %v format=%v", withManifest, err, parsed)
		}
	}

	host := buildODFEmbeddedHost(t, true)
	doc, err := Parse(ctx, NewSource("host.odt", bytes.NewReader(host)), WithRecursion(1))
	if err != nil {
		t.Fatalf("Parse odt: %v", err)
	}
	if !hasAttachmentNotes(doc, "odf.part", "Object 1") {
		t.Error("odf attachment notes node missing")
	}
	if !documentJSONContains(t, doc, "Embedded Cell Value") {
		t.Error("recursive ODS content missing from parent ODT IR")
	}
	foundGroup := false
	Walk(doc, func(n *Node) bool {
		if n.Type == LabelGroup && n.Group != nil && n.Group.Kind == GroupAttachment && n.Group.Label == "Object 1" {
			foundGroup = true
		}
		return true
	})
	if !foundGroup {
		t.Error("missing GroupAttachment for Object 1")
	}
}

func TestOLE10NativePayload(t *testing.T) {
	payload := []byte("embedded package payload")
	makeStream := func(leading bool) []byte {
		var b bytes.Buffer
		str := func(s string) { b.WriteString(s); b.WriteByte(0) }
		u32 := func(v uint32) { var x [4]byte; binary.LittleEndian.PutUint32(x[:], v); b.Write(x[:]) }
		u16 := func(v uint16) { var x [2]byte; binary.LittleEndian.PutUint16(x[:], v); b.Write(x[:]) }
		if leading {
			u32(uint32(18 + len("file.xlsx") + len("C:\\src\\file.xlsx") + len("C:\\tmp\\file.xlsx") + len(payload)))
		}
		u16(2)
		str("file.xlsx")
		str("C:\\src\\file.xlsx")
		u32(0)
		u32(0)
		str("C:\\tmp\\file.xlsx")
		u32(uint32(len(payload)))
		b.Write(payload)
		return b.Bytes()
	}
	if got := ole10NativePayload(makeStream(true)); !bytes.Equal(got, payload) {
		t.Errorf("leading-size Ole10Native payload = %q", got)
	}
	if got := ole10NativePayload(makeStream(false)); !bytes.Equal(got, payload) {
		t.Errorf("no-leading-size Ole10Native payload = %q", got)
	}
	if ole10NativePayload([]byte("short")) != nil {
		t.Error("malformed Ole10Native stream should return nil")
	}
	raw := []byte("plain part bytes")
	if got := ooxmlAttachmentPayload(raw); !bytes.Equal(got, raw) {
		t.Error("non-CFB part must pass through unchanged")
	}
}

func TestAttachmentBudgetChecks(t *testing.T) {
	b := &attachmentBudget{entryCap: 10, totalCap: 15, maxFiles: 2}
	if err := b.precheck(11); !errors.Is(err, ErrAttachmentLimit) {
		t.Errorf("entry cap precheck err = %v", err)
	}
	if err := b.precheck(10); err != nil {
		t.Fatalf("precheck(10): %v", err)
	}
	if err := b.postcheck(10); err != nil {
		t.Fatalf("postcheck(10): %v", err)
	}
	if err := b.precheck(6); !errors.Is(err, ErrAttachmentLimit) {
		t.Errorf("cumulative precheck err = %v", err)
	}
	if err := b.postcheck(6); !errors.Is(err, ErrAttachmentLimit) {
		t.Errorf("cumulative postcheck err = %v", err)
	}
	if err := b.postcheck(5); err != nil {
		t.Fatalf("postcheck(5): %v", err)
	}
	if err := b.precheck(0); !errors.Is(err, ErrAttachmentLimit) {
		t.Errorf("file count precheck err = %v", err)
	}
}

func hasAttachmentNotes(doc *Document, partAttr, name string) bool {
	found := false
	Walk(doc, func(n *Node) bool {
		if n.Layer == LayerNotes && n.Attrs[partAttr] == "attachment" && n.Text == name {
			found = true
		}
		return true
	})
	return found
}

func documentJSONContains(t *testing.T, doc *Document, text string) bool {
	t.Helper()
	data, err := MarshalJSON(doc)
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	return strings.Contains(string(data), text)
}

func mapKeys(m map[string]*Node) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
