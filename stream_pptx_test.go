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

func collectStreamPPTX(t *testing.T, name string, raw []byte, opts ...Option) []PPTXSlide {
	t.Helper()
	var slides []PPTXSlide
	err := StreamPPTX(t.Context(), NewSource(name, bytes.NewReader(raw)), func(s PPTXSlide) error {
		slides = append(slides, s)
		return nil
	}, opts...)
	if err != nil {
		t.Fatalf("StreamPPTX(%s): %v", name, err)
	}
	return slides
}

func comparePPTXStreamToParse(t *testing.T, name string, raw []byte, opts ...Option) {
	t.Helper()
	full, err := Parse(t.Context(), NewSource(name, bytes.NewReader(raw)), opts...)
	if err != nil {
		return
	}
	slides := collectStreamPPTX(t, name, raw, opts...)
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
		if doc.Format != FormatPPTX || doc.Schema != SchemaVersion {
			t.Errorf("%s slide %d: format=%v schema=%d", name, i+1, doc.Format, doc.Schema)
		}
		if len(full.Pages) > 0 {
			if len(doc.Pages) != 1 || doc.Pages[0] != full.Pages[i] || s.Width != full.Pages[i].Width || s.Height != full.Pages[i].Height {
				t.Errorf("%s slide %d: page facts doc=%+v wrapper=%vx%v parse=%+v", name, i+1, doc.Pages, s.Width, s.Height, full.Pages[i])
			}
		} else if len(doc.Pages) != 0 || s.Width != 0 || s.Height != 0 {
			t.Errorf("%s slide %d: unexpected page facts doc=%+v wrapper=%vx%v", name, i+1, doc.Pages, s.Width, s.Height)
		}
		kids := doc.Node(doc.Root).Children
		if len(kids) != 1 {
			t.Fatalf("%s slide %d: root children = %d, want 1 slide group", name, i+1, len(kids))
		}
		comparePDFNode(t, name, i+1, full, doc, full.Node(root.Children[i]), doc.Node(kids[0]))
	}
}

func TestStreamPPTXMatchesParse(t *testing.T) {
	cases := []struct {
		name string
		raw  func(*testing.T) []byte
		opts []Option
	}{
		{"test.pptx", buildTestPptx, nil},
		{"test-store.pptx", buildTestPptx, []Option{WithResourceStore(&mapStore{})}},
		{"group.pptx", buildGroupPptx, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			comparePPTXStreamToParse(t, tc.name, tc.raw(t), tc.opts...)
		})
	}
	files, _ := filepath.Glob("testdata/pptx/*.pptx")
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.Base(path), func(t *testing.T) {
			comparePPTXStreamToParse(t, filepath.Base(path), raw)
		})
		t.Run(filepath.Base(path)+"-store", func(t *testing.T) {
			comparePPTXStreamToParse(t, filepath.Base(path), raw, WithResourceStore(&mapStore{}))
		})
	}
}

func TestStreamPPTXSlidesContent(t *testing.T) {
	slides := collectStreamPPTX(t, "report.pptx", buildTestPptx(t))
	if len(slides) != 2 {
		t.Fatalf("slides = %d, want 2", len(slides))
	}
	var titles []string
	var notes []string
	for _, s := range slides {
		Walk(s.Document, func(n *Node) bool {
			if n.Type == LabelTitle && n.Level == 1 {
				titles = append(titles, n.Text)
			}
			if n.Layer == LayerNotes && n.Attrs["pptx.notes"] == true {
				notes = append(notes, n.Text)
			}
			return true
		})
	}
	if !reflect.DeepEqual(titles, []string{"Project Review", "Second Slide Title"}) {
		t.Errorf("title texts = %v", titles)
	}
	// Both slides reference the same notesSlide part: attached only to slide 1.
	if len(notes) != 1 || notes[0] != "Speaker details" {
		t.Errorf("notes = %v, want one shared notes node on the first slide", notes)
	}
}

func TestStreamPPTXCallbackAndErrors(t *testing.T) {
	raw := buildTestPptx(t)
	stop := errors.New("stop after first slide")
	calls := 0
	err := StreamPPTX(t.Context(), NewSource("report.pptx", bytes.NewReader(raw)), func(PPTXSlide) error {
		calls++
		return stop
	})
	if !errors.Is(err, stop) || calls != 1 {
		t.Fatalf("callback error = %v calls=%d, want stop preserved after 1 slide", err, calls)
	}
	if err := StreamPPTX(t.Context(), NewSource("x.txt", bytes.NewReader([]byte("plain text"))), func(PPTXSlide) error { return nil }); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("non-PPTX error = %v, want ErrUnsupported", err)
	}
	if err := StreamPPTX(t.Context(), NewSource("x.pptx", bytes.NewReader(raw)), nil); err == nil || !strings.Contains(err.Error(), "nil yield") {
		t.Fatalf("nil yield error = %v", err)
	}
	if err := StreamPPTX(t.Context(), nil, func(PPTXSlide) error { return nil }); !errors.Is(err, ErrEmptySource) {
		t.Fatalf("nil source error = %v, want ErrEmptySource", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := StreamPPTX(ctx, NewSource("report.pptx", bytes.NewReader(raw)), func(PPTXSlide) error { return nil }); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-canceled error = %v, want context.Canceled", err)
	}
	ctx2, cancel2 := context.WithCancel(t.Context())
	calls = 0
	err = StreamPPTX(ctx2, NewSource("report.pptx", bytes.NewReader(raw)), func(PPTXSlide) error {
		calls++
		cancel2()
		return nil
	})
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("mid-stream cancel = %v calls=%d, want context.Canceled after 1 slide", err, calls)
	}
}
