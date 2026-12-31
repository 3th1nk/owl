package owl

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func collectStreamDOCX(t *testing.T, name string, raw []byte, opts ...Option) []DOCXBlock {
	t.Helper()
	var blocks []DOCXBlock
	err := StreamDOCX(t.Context(), NewSource(name, bytes.NewReader(raw)), func(b DOCXBlock) error {
		blocks = append(blocks, b)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamDOCX(%s): %v", name, err)
	}
	return blocks
}

func compareDOCXStreamToParse(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	blocks := collectStreamDOCX(t, name, raw, opts...)
	var streamed []*Node
	var streamDocs []*Document
	for i, b := range blocks {
		if b.Number != i+1 {
			t.Errorf("%s block %d: Number = %d", name, i, b.Number)
		}
		doc := b.Document
		if doc == nil || doc.Format != FormatDOCX || doc.Schema != SchemaVersion {
			t.Fatalf("%s block %d: bad document %+v", name, i, doc)
		}
		for _, id := range doc.Node(doc.Root).Children {
			streamed = append(streamed, doc.Node(id))
			streamDocs = append(streamDocs, doc)
		}
	}
	want := full.Node(full.Root).Children
	if len(streamed) != len(want) {
		t.Fatalf("%s: streamed root children = %d, parse = %d", name, len(streamed), len(want))
	}
	for i := range want {
		comparePDFNode(t, name, 0, full, streamDocs[i], full.Node(want[i]), streamed[i])
	}
	// Standalone round-trip and text parity.
	if len(blocks) > 0 {
		data, err := MarshalJSON(blocks[0].Document)
		if err != nil {
			t.Fatalf("%s: MarshalJSON block: %v", name, err)
		}
		if _, err := UnmarshalJSON(data); err != nil {
			t.Fatalf("%s: block round-trip: %v", name, err)
		}
	}
	var combined strings.Builder
	for _, b := range blocks {
		combined.WriteString(Text(b.Document))
	}
	if normalizedText(combined.String()) != normalizedText(Text(full)) {
		t.Errorf("%s: streamed text differs from Parse", name)
	}
}

func TestStreamDOCXMatchesParse(t *testing.T) {
	compareDOCXStreamToParse(t, "manual.docx", buildTestDocx(t))
	files, _ := filepath.Glob("testdata/docx/*.docx")
	if len(files) == 0 {
		t.Skip("no DOCX fixtures present")
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		compareDOCXStreamToParse(t, filepath.Base(path), raw)
	}
}

func TestStreamDOCXListGroupingAndBoxes(t *testing.T) {
	// Synthetic document with a heading-styled list fallback, a list spanning
	// two blocks, a text box and empty paragraphs.
	raw := buildZipGeneric(t, map[string]string{
		"_rels/.rels":         `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="r1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>`,
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="xml" ContentType="application/xml"/></Types>`,
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="urn:test"><w:body>
<w:p><w:r><w:t>Intro</w:t></w:r></w:p>
<w:p><w:r><w:t></w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>one</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>two</w:t></w:r></w:p>
<w:p><w:r><w:t>Middle</w:t></w:r></w:p>
<w:p><w:pPr><w:numPr><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>three</w:t></w:r></w:p>
<w:p><w:r><w:t>Host</w:t></w:r><w:r><w:pict><v:shape xmlns:v="urn:v"><v:textbox><w:txbxContent><w:p><w:r><w:t>Boxed</w:t></w:r></w:p></w:txbxContent></v:textbox></v:shape></w:pict></w:r></w:p>
<w:sectPr/></w:body></w:document>`,
	})
	compareDOCXStreamToParse(t, "boxes.docx", raw)
}

func TestStreamDOCXCallbackAndErrors(t *testing.T) {
	raw := buildTestDocx(t)
	stop := errors.New("stop after first block")
	calls := 0
	err := StreamDOCX(t.Context(), NewSource("manual.docx", bytes.NewReader(raw)), func(DOCXBlock) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop preserved after 1 block", err, calls)
	}
	if err := StreamDOCX(t.Context(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(DOCXBlock) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-DOCX error = %v, want ErrUnsupported", err)
	}
	if err := StreamDOCX(t.Context(), NewSource("x.docx", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamDOCX(t.Context(), nil, func(DOCXBlock) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamDOCX(ctx, NewSource("manual.docx", bytes.NewReader(raw)), func(DOCXBlock) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamDOCX(ctx2, NewSource("manual.docx", bytes.NewReader(raw)), func(DOCXBlock) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 block", err, calls)
	}
}
