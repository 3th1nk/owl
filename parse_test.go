package owl

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestParseSourceMetadata(t *testing.T) {
	doc := parseSource(t, "sample.txt", "content")
	if doc.Schema != SchemaVersion {
		t.Errorf("schema = %d, want %d", doc.Schema, SchemaVersion)
	}
	if doc.Format != FormatText {
		t.Errorf("format = %q, want %q", doc.Format, FormatText)
	}
	if doc.Source.MIME != "text/plain" {
		t.Errorf("mime = %q, want text/plain", doc.Source.MIME)
	}
	if doc.Source.Size != int64(len("content")) {
		t.Errorf("size = %d, want %d", doc.Source.Size, len("content"))
	}
	if len(doc.Source.SHA256) != 64 {
		t.Errorf("sha256 length = %d, want 64", len(doc.Source.SHA256))
	}
}

func TestParseBrokenDocumentErrors(t *testing.T) {
	// Corrupt content in a supported format returns a parse error (not an ErrUnsupported placeholder).
	_, err := Parse(t.Context(), NewSource("doc.pdf", strings.NewReader("%PDF-1.7\ngarbage")))
	if err == nil || errors.Is(err, ErrUnsupported) {
		t.Errorf("corrupt PDF should return parse error, got %v", err)
	}
	_, err = Parse(t.Context(), NewSource("empty.docx", strings.NewReader("PK\x03\x04junk")))
	if err == nil {
		t.Error("corrupt DOCX should return parse error")
	}
}

func TestParseUnknownFormat(t *testing.T) {
	_, err := Parse(t.Context(), NewSource("unknown.bin", strings.NewReader("\x00\x01\x02\x03")))
	if !errors.Is(err, ErrUnknownFormat) {
		t.Errorf("binary garbage should return ErrUnknownFormat, got %v", err)
	}
}

func TestParseEmptySource(t *testing.T) {
	if _, err := Parse(t.Context(), NewSource("empty.txt", strings.NewReader(""))); !errors.Is(err, ErrEmptySource) {
		t.Errorf("empty input should return ErrEmptySource, got %v", err)
	}
	if _, err := Parse(t.Context(), nil); !errors.Is(err, ErrEmptySource) {
		t.Errorf("nil input should return ErrEmptySource, got %v", err)
	}
}

func TestParseContextCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// Canceled context: all formats (including lightweight ones) return the
	// cancellation error immediately (design chapter 12, "all interfaces accept context").
	if _, err := Parse(ctx, NewSource("a.txt", strings.NewReader("content"))); !errors.Is(err, context.Canceled) {
		t.Fatalf("parse with canceled context should return context.Canceled, got %v", err)
	}
}
