package owl

// The archive surface of the root package: the public per-entry API over
// generic containers and the guardrail policy it shares with the per-container
// backend (backend_zip.go). Container mechanics (central directory, per-entry
// reads, name decoding, the path-keyed package reader) live in
// internal/archive. Without recursion a container backend emits an entry
// listing (capped); with WithRecursion, entries whose sniffed format has a
// backend fold in as attachment content subtrees, and unsupported entries stay
// in the listing.

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/3th1nk/owl/internal/archive"
	"github.com/3th1nk/owl/internal/detect"
)

// archiveMaxEntries bounds the entry listing (both Inspect and ParseEntry) —
// the same guard the OOXML-family package reader applies.
const archiveMaxEntries = 20000

// archiveEntryReadCap bounds one entry's decompressed size (the shared per-part
// cap of the zip package readers).
const archiveEntryReadCap = 256 << 20

// archiveReadCap bounds the cumulative decompressed bytes an Archive returns
// across Parse and ReadEntry calls (the same total budget the recursive zip
// backend applies per task).
const archiveReadCap = 512 << 20

// archiveListCap bounds the entry listing emitted for a container: a 20k-entry
// archive would otherwise flood the text flow with filename noise.
const archiveListCap = 200

// archiveLimits is the guardrail policy the public API passes to
// internal/archive.
func archiveLimits() archive.Limits {
	return archive.Limits{MaxEntries: archiveMaxEntries, MaxEntry: archiveEntryReadCap}
}

// ArchiveEntry describes one archive listing record without reading its
// payload: identity, decoded name and stated sizes. IDs are archive-scoped
// (valid for the same archive bytes) and remain the address even when the
// parse-path text listing is capped below the entry count.
type ArchiveEntry struct {
	ID             int    `json:"id"`                        // 1-based listing ordinal
	Name           string `json:"name"`                      // decoded name; never normalized
	IsDir          bool   `json:"is_dir,omitempty"`          // explicit directory entry (name ends in /)
	Size           int64  `json:"size,omitempty"`            // stated uncompressed size
	CompressedSize int64  `json:"compressed_size,omitempty"` // stated compressed size
	Modified       string `json:"modified,omitempty"`        // best-effort "2006-01-02 15:04:05" (DOS fields carry no zone)
	Encrypted      bool   `json:"encrypted,omitempty"`       // per-entry zip crypto flag
}

// ParseEntry parses one archive entry, selected by its archive-scoped ID from
// Inspect's zip entry listing, into a standalone document. Only the selected
// entry is decompressed; other entries are never read, so corrupt unrelated
// entries do not affect the result. The output follows the normal format
// dispatch (sniffed from the entry name and payload); unsupported formats
// return ErrUnsupported. Recursion, media and password options behave as in
// Parse.
func ParseEntry(ctx context.Context, src *Source, id int, opts ...Option) (*Document, error) {
	if src == nil {
		return nil, ErrEmptySource
	}
	data, err := src.ReadAll()
	if err != nil {
		return nil, err
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}

	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if o.store == nil && o.mediaDir != "" {
		o.store = &DirStore{Dir: filepath.Join(o.mediaDir, mediaScope(src))}
	}
	c, err := archive.Open(ctx, data, archiveLimits())
	if err != nil {
		return nil, err
	}
	name, payload, err := c.ReadEntry(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(payload) == 0 {
		return nil, ErrEmptySource
	}
	childSrc := &Source{Name: name}
	return parseSniffed(ctx, childSrc, payload, o)
}

// Archive is a reusable view of one ZIP archive: the central directory is
// parsed once at OpenArchive and shared by Entries, ReadEntry and Parse, so
// sequential previews of many entries do not reparse the directory or re-read
// the archive bytes. Entry IDs and limits match Inspect/ParseEntry (one entry
// bounded by 256 MiB, cumulative decompressed bytes across the Archive bounded
// by 512 MiB). The archive bytes are retained for the Archive's lifetime;
// Entries, ReadEntry and Parse are safe for concurrent use.
type Archive struct {
	container archive.Container
	data      []byte
	src       Source
	entries   []ArchiveEntry
	mu        sync.Mutex
	read      int64 // cumulative decompressed bytes returned so far
}

// OpenArchive opens a generic ZIP archive for repeated entry access. The
// source bytes are read once and retained; the format must be a generic ZIP
// archive (OOXML, EPUB and other document packages are not archive inputs).
func OpenArchive(ctx context.Context, src *Source) (*Archive, error) {
	if src == nil {
		return nil, ErrEmptySource
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := src.ReadAll()
	if err != nil {
		return nil, err
	}
	if Format(detect.Sniff(src.Name, data)) != FormatZIP {
		return nil, fmt.Errorf("%w: OpenArchive supports ZIP archives only", ErrUnsupported)
	}
	c, err := archive.Open(ctx, data, archiveLimits())
	if err != nil {
		return nil, err
	}
	return &Archive{
		container: c,
		data:      data,
		src:       *src,
		entries:   archiveEntryList(c.Entries()),
	}, nil
}

// Entries returns a copy of the archive's central-directory listing in
// central-directory order. IDs address entries in ReadEntry and Parse.
func (a *Archive) Entries() []ArchiveEntry {
	if a == nil {
		return nil
	}
	return append([]ArchiveEntry(nil), a.entries...)
}

// ReadEntry decompresses one entry selected by its archive-scoped ID and
// returns its raw bytes without format parsing (name comes from Entries). The
// entry is bounded by the per-entry and cumulative archive budgets; corrupt
// unrelated entries are never read.
func (a *Archive) ReadEntry(ctx context.Context, id int) ([]byte, error) {
	if a == nil {
		return nil, ErrEmptySource
	}
	_, payload, err := a.readEntry(ctx, id)
	return payload, err
}

// Parse parses one archive entry selected by its archive-scoped ID into a
// standalone document, reusing the archive's cached directory. Options behave
// as in ParseEntry (recursion, media, password); the output matches ParseEntry
// on the same entry.
func (a *Archive) Parse(ctx context.Context, id int, opts ...Option) (*Document, error) {
	if a == nil {
		return nil, ErrEmptySource
	}
	name, payload, err := a.readEntry(ctx, id)
	if err != nil {
		return nil, err
	}
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	if o.store == nil && o.mediaDir != "" {
		o.store = &DirStore{Dir: filepath.Join(o.mediaDir, mediaScope(&a.src))}
	}
	if len(payload) == 0 {
		return nil, ErrEmptySource
	}
	childSrc := &Source{Name: name}
	return parseSniffed(ctx, childSrc, payload, o)
}

// readEntry decompresses one entry under the cumulative archive budget.
func (a *Archive) readEntry(ctx context.Context, id int) (string, []byte, error) {
	if err := ctxErr(ctx); err != nil {
		return "", nil, err
	}
	a.mu.Lock()
	if a.read >= archiveReadCap {
		a.mu.Unlock()
		return "", nil, fmt.Errorf("%w: archive read cap exceeded (%d bytes)", ErrSizeCap, archiveReadCap)
	}
	a.mu.Unlock()
	name, payload, err := a.container.ReadEntry(ctx, id)
	if err != nil {
		return "", nil, err
	}
	if err := ctxErr(ctx); err != nil {
		return "", nil, err
	}
	a.mu.Lock()
	if a.read+int64(len(payload)) > archiveReadCap {
		a.mu.Unlock()
		return "", nil, fmt.Errorf("%w: archive read cap exceeded (%d bytes)", ErrSizeCap, archiveReadCap)
	}
	a.read += int64(len(payload))
	a.mu.Unlock()
	return name, payload, nil
}

// archiveEntries lists a container without reading any payload (the Inspect
// listing), mapped to the public ArchiveEntry shape.
func archiveEntries(ctx context.Context, data []byte) ([]ArchiveEntry, error) {
	c, err := archive.Open(ctx, data, archiveLimits())
	if err != nil {
		return nil, err
	}
	return archiveEntryList(c.Entries()), nil
}

func archiveEntryList(entries []archive.Entry) []ArchiveEntry {
	out := make([]ArchiveEntry, 0, len(entries))
	for _, e := range entries {
		a := ArchiveEntry{
			ID:             e.ID,
			Name:           e.Name,
			IsDir:          e.IsDir,
			Size:           e.Size,
			CompressedSize: e.CompressedSize,
			Encrypted:      e.Encrypted,
		}
		if !e.Modified.IsZero() {
			a.Modified = e.Modified.Format("2006-01-02 15:04:05")
		}
		out = append(out, a)
	}
	return out
}
