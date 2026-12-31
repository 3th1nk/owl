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

func collectStreamPPT(t *testing.T, name string, raw []byte, opts ...Option) []PPTSlide {
	t.Helper()
	var slides []PPTSlide
	err := StreamPPT(t.Context(), NewSource(name, bytes.NewReader(raw)), func(s PPTSlide) error {
		slides = append(slides, s)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamPPT(%s): %v", name, err)
	}
	return slides
}

func comparePPTStreamToParse(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		t.Fatalf("Parse(%s): %v", name, err)
	}
	slides := collectStreamPPT(t, name, raw, opts...)
	root := full.Node(full.Root)
	if len(slides) != len(root.Children) {
		t.Fatalf("%s: stream slides = %d, parse slides = %d", name, len(slides), len(root.Children))
	}
	for i, s := range slides {
		doc := s.Document
		if doc == nil {
			t.Fatalf("%s slide %d: nil document", name, i+1)
		}
		if s.Number != i+1 {
			t.Errorf("%s slide %d: Number = %d", name, i+1, s.Number)
		}
		if doc.Format != FormatPPT || doc.Schema != SchemaVersion {
			t.Errorf("%s slide %d: format=%v schema=%d", name, i+1, doc.Format, doc.Schema)
		}
		kids := doc.Node(doc.Root).Children
		if len(kids) != 1 {
			t.Fatalf("%s slide %d: root children = %d, want 1 slide group", name, i+1, len(kids))
		}
		comparePDFNode(t, name, i+1, full, doc, full.Node(root.Children[i]), doc.Node(kids[0]))
	}
}

func TestStreamPPTMatchesParse(t *testing.T) {
	files, _ := filepath.Glob("testdata/ppt/*.ppt")
	if len(files) == 0 {
		t.Skip("no PPT fixtures present")
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(path)
		if name == "rc4cryptoapi_password.ppt" {
			// Password-protected fixture: requires the password option.
			if _, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw))); err == nil {
				t.Fatalf("%s parsed without password", name)
			}
			comparePPTStreamToParse(t, name, raw, WithPassword(legacyPassword))
			continue
		}
		comparePPTStreamToParse(t, name, raw)
	}
}

func TestStreamPPTSlidesContent(t *testing.T) {
	raw, err := os.ReadFile("testdata/ppt/poi-basic.ppt")
	if err != nil {
		t.Skipf("fixture unavailable: %v", err)
	}
	slides := collectStreamPPT(t, "poi-basic.ppt", raw)
	if len(slides) < 2 {
		t.Fatalf("slides = %d, want >= 2", len(slides))
	}
	notes := 0
	for _, s := range slides {
		Walk(s.Document, func(n *Node) bool {
			if n.Layer == LayerNotes && n.Attrs["ppt.notes"] == true {
				notes++
			}
			return true
		})
	}
	if notes < 2 {
		t.Errorf("notes across streamed slides = %d, want >= 2", notes)
	}
}

func TestStreamPPTCallbackAndErrors(t *testing.T) {
	raw, err := os.ReadFile("testdata/ppt/poi-basic.ppt")
	if err != nil {
		t.Skipf("fixture unavailable: %v", err)
	}
	stop := errors.New("stop after first slide")
	calls := 0
	err = StreamPPT(t.Context(), NewSource("deck.ppt", bytes.NewReader(raw)), func(PPTSlide) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop preserved after 1 slide", err, calls)
	}
	if err := StreamPPT(t.Context(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(PPTSlide) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-PPT error = %v, want ErrUnsupported", err)
	}
	if err := StreamPPT(t.Context(), NewSource("x.ppt", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamPPT(t.Context(), nil, func(PPTSlide) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamPPT(ctx, NewSource("deck.ppt", bytes.NewReader(raw)), func(PPTSlide) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamPPT(ctx2, NewSource("deck.ppt", bytes.NewReader(raw)), func(PPTSlide) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 slide", err, calls)
	}
	// Password gate: encrypted fixture requires the password option.
	enc, err := os.ReadFile("testdata/ppt/rc4cryptoapi_password.ppt")
	if err == nil {
		if err := StreamPPT(t.Context(), NewSource("enc.ppt", bytes.NewReader(enc)), func(PPTSlide) error { return nil }); !errors.Is(err, ErrPasswordRequired) {
			t.Fatalf("protected PPT error = %v, want ErrPasswordRequired", err)
		}
		if got := collectStreamPPT(t, "enc.ppt", enc, WithPassword(legacyPassword)); len(got) == 0 {
			t.Error("protected PPT with password produced no slides")
		}
	}
}
