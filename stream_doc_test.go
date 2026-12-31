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

func collectStreamDOC(t *testing.T, name string, raw []byte, opts ...Option) []DOCBlock {
	t.Helper()
	var blocks []DOCBlock
	err := StreamDOC(t.Context(), NewSource(name, bytes.NewReader(raw)), func(b DOCBlock) error {
		blocks = append(blocks, b)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamDOC(%s): %v", name, err)
	}
	return blocks
}

func compareDOCStreamToParse(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	blocks := collectStreamDOC(t, name, raw, opts...)
	var streamed []*Node
	var streamDocs []*Document
	for i, b := range blocks {
		if b.Number != i+1 {
			t.Errorf("%s block %d: Number = %d", name, i, b.Number)
		}
		doc := b.Document
		if doc == nil || doc.Format != FormatDOC || doc.Schema != SchemaVersion {
			t.Fatalf("%s block %d: bad document %+v", name, i, doc)
		}
		if len(full.Node(full.Root).Attrs) > 0 {
			for k, v := range full.Node(full.Root).Attrs {
				if doc.Node(doc.Root).Attrs[k] != v {
					t.Errorf("%s block %d: root attr %s = %v, want %v", name, i, k, doc.Node(doc.Root).Attrs[k], v)
					break
				}
			}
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

func TestStreamDOCMatchesParse(t *testing.T) {
	files, _ := filepath.Glob("testdata/doc/*.doc")
	if len(files) == 0 {
		t.Skip("no DOC fixtures present")
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(path)
		if name == "rc4cryptoapi_password.doc" {
			if _, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw))); err == nil {
				t.Fatalf("%s parsed without password", name)
			}
			compareDOCStreamToParse(t, name, raw, WithPassword(legacyPassword))
			continue
		}
		compareDOCStreamToParse(t, name, raw)
	}
}

func TestStreamDOCCallbackAndErrors(t *testing.T) {
	raw, err := os.ReadFile("testdata/doc/sample-doc-rich.doc")
	if err != nil {
		t.Skipf("fixture unavailable: %v", err)
	}
	stop := errors.New("stop after first block")
	calls := 0
	err = StreamDOC(t.Context(), NewSource("rich.doc", bytes.NewReader(raw)), func(DOCBlock) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop preserved after 1 block", err, calls)
	}
	if err := StreamDOC(t.Context(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(DOCBlock) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-DOC error = %v, want ErrUnsupported", err)
	}
	if err := StreamDOC(t.Context(), NewSource("x.doc", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamDOC(t.Context(), nil, func(DOCBlock) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamDOC(ctx, NewSource("rich.doc", bytes.NewReader(raw)), func(DOCBlock) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamDOC(ctx2, NewSource("rich.doc", bytes.NewReader(raw)), func(DOCBlock) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 block", err, calls)
	}
	// Password gate.
	enc := legacyFixture(t, "testdata/doc/rc4cryptoapi_password.doc")
	if err := StreamDOC(t.Context(), NewSource("enc.doc", bytes.NewReader(enc)), func(DOCBlock) error { return nil }); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("encrypted DOC without password = %v, want ErrPasswordRequired", err)
	}
	if err := StreamDOC(t.Context(), NewSource("enc.doc", bytes.NewReader(enc)), func(DOCBlock) error { return nil }, WithPassword("wrong")); !errors.Is(err, ErrPasswordRequired) {
		t.Fatalf("encrypted DOC wrong password = %v, want ErrPasswordRequired", err)
	}
}
