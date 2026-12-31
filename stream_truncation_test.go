package owl

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/ooxml"
	"github.com/3th1nk/owl/internal/ooxml/docx"
)

func TestDOCXTruncationDiagnostic(t *testing.T) {
	raw := buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
<w:p><w:r><w:t>Before cut</w:t></w:r></w:p>
<w:p><w:r><w:t>Truncated`,
	})
	doc, err := Parse(t.Context(), NewSource("trunc.docx", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("Parse truncated docx: %v", err)
	}
	var parseDiag bool
	for _, d := range doc.Diagnostics {
		if d.Code == "docx.truncated" && d.Severity == SeverityWarning {
			parseDiag = true
		}
	}
	if !parseDiag {
		t.Fatalf("Parse missing docx.truncated diagnostic: %+v", doc.Diagnostics)
	}
	if !strings.Contains(Text(doc), "Before cut") {
		t.Fatalf("Parse lost blocks before truncation: %q", Text(doc))
	}

	blocks := collectStreamDOCX(t, "trunc.docx", raw)
	if len(blocks) == 0 {
		t.Fatal("StreamDOCX yielded no blocks")
	}
	var streamDiag bool
	for _, d := range blocks[len(blocks)-1].Document.Diagnostics {
		if d.Code == "docx.truncated" && d.Severity == SeverityWarning {
			streamDiag = true
		}
	}
	if !streamDiag {
		t.Fatalf("StreamDOCX missing docx.truncated diagnostic: %+v", blocks[len(blocks)-1].Document.Diagnostics)
	}
	var combined strings.Builder
	for _, b := range blocks {
		combined.WriteString(Text(b.Document))
	}
	if !strings.Contains(combined.String(), "Before cut") {
		t.Fatalf("StreamDOCX lost blocks before truncation: %q", combined.String())
	}
}

func TestDOCXStreamSizeCapPropagates(t *testing.T) {
	raw := buildTestDocx(t)
	pkg, err := ooxml.Open(raw, ooxml.Limits{MaxEntries: 100, MaxPart: 64, MaxTotal: 1 << 20})
	if err != nil {
		t.Fatalf("ooxml.Open: %v", err)
	}
	_, _, err = docx.ReadStream(t.Context(), pkg, func(int, docx.Block, *docx.Styles) error { return nil })
	if !errors.Is(err, ErrSizeCap) {
		t.Fatalf("ReadStream over-cap error = %v, want ErrSizeCap", err)
	}
}

// TestSizeCapSentinelCoversPackageReaders: the buffered package readers raise
// the same exported sentinel as the streaming ones.
func TestSizeCapSentinelCoversPackageReaders(t *testing.T) {
	pkg, err := ooxml.Open(buildTestDocx(t), ooxml.Limits{MaxEntries: 100, MaxPart: 64, MaxTotal: 1 << 20})
	if err != nil {
		t.Fatalf("ooxml.Open: %v", err)
	}
	if _, err := pkg.Part("word/document.xml"); !errors.Is(err, ErrSizeCap) {
		t.Fatalf("ooxml Part over-cap error = %v, want ErrSizeCap", err)
	}
	raw := buildODFZip(t, "application/vnd.oasis.opendocument.text", strings.Repeat("x", 200))
	z, err := archive.OpenPackage(raw, 100, 64, 1<<20)
	if err != nil {
		t.Fatalf("archive.OpenPackage: %v", err)
	}
	if _, err := z.Read("content.xml"); !errors.Is(err, ErrSizeCap) {
		t.Fatalf("archive Read over-cap error = %v, want ErrSizeCap", err)
	}
}

func TestODFTruncationDiagnostic(t *testing.T) {
	content := `<?xml version="1.0"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:text><text:p>Before cut</text:p><text:p>Truncated`
	raw := buildODFZip(t, "application/vnd.oasis.opendocument.text", content)
	doc, err := Parse(t.Context(), NewSource("trunc.odt", bytes.NewReader(raw)))
	if err != nil {
		t.Fatalf("Parse truncated odt: %v", err)
	}
	var diag bool
	for _, d := range doc.Diagnostics {
		if d.Code == "odf.truncated" && d.Severity == SeverityWarning {
			diag = true
		}
	}
	if !diag {
		t.Fatalf("Parse missing odf.truncated diagnostic: %+v", doc.Diagnostics)
	}
	if !strings.Contains(Text(doc), "Before cut") {
		t.Fatalf("Parse lost content before truncation: %q", Text(doc))
	}
}
