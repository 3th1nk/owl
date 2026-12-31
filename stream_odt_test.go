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

func collectStreamODT(t *testing.T, name string, raw []byte, opts ...Option) []ODTBlock {
	t.Helper()
	var blocks []ODTBlock
	err := StreamODT(t.Context(), NewSource(name, bytes.NewReader(raw)), func(b ODTBlock) error {
		blocks = append(blocks, b)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamODT(%s): %v", name, err)
	}
	return blocks
}

func compareODTStreamToParse(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	blocks := collectStreamODT(t, name, raw, opts...)
	var streamed []*Node
	var streamDocs []*Document
	for i, b := range blocks {
		if b.Number != i+1 {
			t.Errorf("%s block %d: Number = %d", name, i, b.Number)
		}
		doc := b.Document
		if doc == nil || doc.Format != FormatODT || doc.Schema != SchemaVersion {
			t.Fatalf("%s block %d: bad document %+v", name, i, doc)
		}
		if !reflect.DeepEqual(doc.Pages, full.Pages) {
			t.Errorf("%s block %d: Pages = %+v, want %+v", name, i, doc.Pages, full.Pages)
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
		comparePDFNode(t, name, 1, full, streamDocs[i], full.Node(want[i]), streamed[i])
	}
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

func TestStreamODTMatchesParse(t *testing.T) {
	png := testPNG(t)
	content := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"
 xmlns:table="urn:oasis:names:tc:opendocument:xmlns:table:1.0"
 xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"
 xmlns:fo="urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0"
 xmlns:draw="urn:oasis:names:tc:opendocument:xmlns:drawing:1.0"
 xmlns:xlink="http://www.w3.org/1999/xlink">
<office:automatic-styles>
 <text:list-style style:name="L1"><text:list-level-style-bullet text:level="1" text:bullet-char="•"/></text:list-style>
 <style:style style:name="P1" style:family="paragraph"><style:text-properties fo:font-weight="bold"/></style:style>
</office:automatic-styles>
<office:body><office:text>
 <text:h text:outline-level="1">Heading One</text:h>
 <text:p style="P1">Body<text:s text:c="2"/>Paragraph</text:p>
 <text:list text:style-name="L1"><text:list-item><text:p>Item A</text:p></text:list-item><text:list-item><text:p>Item B</text:p></text:list-item></text:list>
 <table:table>
  <table:table-header-rows><table:table-row><table:table-cell><text:p>Col A</text:p></table:table-cell><table:table-cell><text:p>Col B</text:p></table:table-cell></table:table-row></table:table-header-rows>
  <table:table-row><table:table-cell table:number-columns-spanned="2"><text:p>Wide Cell</text:p></table:table-cell><table:covered-table-cell/></table:table-row>
 </table:table>
 <text:p>With <draw:frame><draw:image xlink:href="Pictures/t.png"/></draw:frame><text:note text:note-class="footnote"><text:note-body><text:p>Foot note</text:p></text:note-body></text:note></text:p>
 <text:p>Annotated<office:annotation><text:p>Comment text</text:p></office:annotation></text:p>
</office:text></office:body></office:document-content>`
	styles := `<?xml version="1.0" encoding="UTF-8"?>
<office:document-styles xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0"
 xmlns:style="urn:oasis:names:tc:opendocument:xmlns:style:1.0"
 xmlns:fo="urn:oasis:names:tc:opendocument:xmlns:xsl-fo-compatible:1.0"
 xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0">
<office:styles>
 <style:style style:name="Standard" style:family="paragraph"/>
</office:styles>
<office:automatic-styles>
 <style:page-layout style:name="pm1"><style:page-layout-properties fo:page-width="21cm" fo:page-height="29.7cm"/></style:page-layout>
</office:automatic-styles>
<office:master-styles>
 <style:master-page style:name="Default" style:page-layout-name="pm1">
  <style:header><text:p>Header Text</text:p></style:header>
  <style:footer><text:p>Footer Text</text:p></style:footer>
 </style:master-page>
</office:master-styles>
</office:document-styles>`
	raw := buildODFZipFiles(t, "application/vnd.oasis.opendocument.text", content, map[string][]byte{
		"styles.xml":     []byte(styles),
		"Pictures/t.png": png,
		"Object 1/x.xml": []byte(`<x/>`),
	})
	compareODTStreamToParse(t, "rich.odt", raw)
	files, _ := filepath.Glob("testdata/odt/*.odt")
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		compareODTStreamToParse(t, filepath.Base(path), data)
	}
}

func TestStreamODTCallbackAndErrors(t *testing.T) {
	raw := buildODFZip(t, "application/vnd.oasis.opendocument.text", `<?xml version="1.0"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:text><text:p>One</text:p><text:p>Two</text:p></office:text></office:body></office:document-content>`)
	stop := errors.New("stop after first block")
	calls := 0
	err := StreamODT(t.Context(), NewSource("a.odt", bytes.NewReader(raw)), func(ODTBlock) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop after 1 block", err, calls)
	}
	if err := StreamODT(t.Context(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(ODTBlock) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-ODT error = %v, want ErrUnsupported", err)
	}
	if err := StreamODT(t.Context(), NewSource("x.odt", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamODT(t.Context(), nil, func(ODTBlock) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamODT(ctx, NewSource("a.odt", bytes.NewReader(raw)), func(ODTBlock) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamODT(ctx2, NewSource("a.odt", bytes.NewReader(raw)), func(ODTBlock) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 block", err, calls)
	}
}
