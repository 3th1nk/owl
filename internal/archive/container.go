// Package archive provides container-level access to archive formats. The
// format-neutral Container interface covers index-backed containers (zip:
// entries are read by ID without touching unrelated payloads) and sequential
// ones (a listing is one decompression pass and reading an entry decompresses
// the stream again up to its offset); zip.go implements it. The generic
// container backend and the per-entry public API consume it; document
// packages with path semantics (EPUB/ODF/OFD) use Package; OOXML keeps its
// own reader in internal/ooxml.
package archive

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// Kind identifies the container format of a generic archive.
type Kind int

const (
	Zip Kind = iota + 1 // central-directory indexed
)

func (k Kind) String() string {
	switch k {
	case Zip:
		return "zip"
	}
	return fmt.Sprintf("archive.Kind(%d)", int(k))
}

// Limits bounds the listing and the reads of a generic archive; a zero field
// disables that cap. Callers pass the policy; this package carries no
// defaults.
type Limits struct {
	MaxEntries int   // entry-count cap of the listing
	MaxEntry   int64 // decompressed bytes of one entry read
	MaxScan    int64 // decompressed bytes one index scan, seek-to-entry or walk may consume
}

// Entry is one listing record: identity and stated sizes, no payload read. ID
// is the 1-based archive-order ordinal (an archive-scoped handle, stable for
// the same bytes); names are decoded and never normalized, so duplicate names
// and explicit directory entries stay distinct records.
type Entry struct {
	ID             int
	Name           string
	IsDir          bool
	Size           int64
	CompressedSize int64
	Modified       time.Time
	Encrypted      bool
}

// Container is a format-neutral generic archive: a listing addressed by
// archive-scoped 1-based IDs with bounded per-entry reads, plus one sequential
// pass. Entries returns the listing built at Open; ReadEntry returns one
// entry's decompressed bytes bounded by Limits.MaxEntry; Walk visits every
// non-directory entry in archive order with its payload in a single pass over
// the container (sequential containers decode the stream once instead of
// rescanning per entry). An entry-level failure (over cap, unreadable) reaches
// fn as its err argument and fn decides whether to continue; a stream-level
// failure (damaged container, scan cap, cancellation) ends the walk and is
// returned. Methods are safe for concurrent use; the data passed to Open must
// stay valid for the container's lifetime.
type Container interface {
	Kind() Kind
	Entries() []Entry
	ReadEntry(ctx context.Context, id int) (string, []byte, error)
	Walk(ctx context.Context, fn func(Entry, []byte, error) error) error
}

// Open sniffs the container format and builds its listing: zip parses the
// central directory. Scans poll ctx.
func Open(ctx context.Context, data []byte, limits Limits) (Container, error) {
	if kind, _ := Sniff(data); kind == Zip {
		return openZip(data, limits)
	}
	return nil, fmt.Errorf("archive: unrecognized container")
}

// Sniff identifies the container format from the leading bytes.
func Sniff(data []byte) (Kind, bool) {
	if bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return Zip, true
	}
	return 0, false
}

// decodeLegacyName decodes a name stored as raw bytes with no encoding mark:
// bytes that are already valid UTF-8 (generators that forget the flag), then
// GB18030 for legacy East-Asian names (invalid sequences, shown as replacement
// runes, fall back to CP437), then the raw bytes unchanged.
func decodeLegacyName(raw string) string {
	if utf8.ValidString(raw) {
		return raw
	}
	if dec, err := simplifiedchinese.GB18030.NewDecoder().Bytes([]byte(raw)); err == nil && !strings.ContainsRune(string(dec), utf8.RuneError) {
		return string(dec)
	}
	if dec, err := charmap.CodePage437.NewDecoder().Bytes([]byte(raw)); err == nil {
		return string(dec)
	}
	return raw
}
