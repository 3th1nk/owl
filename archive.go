package owl

// The archive surface of the root package: the public per-entry API over
// generic containers (ZIP and the tar family), the guardrail policy it shares
// with the container backends and the shared projection both backends
// (backend_zip.go, backend_tar.go) dispatch to. Container mechanics (central
// directory, tar header walk, per-entry reads, name decoding, the path-keyed
// package reader) live in internal/archive. Without recursion a container
// backend emits an entry listing (capped); with WithRecursion, entries whose
// sniffed format has a backend fold in as attachment content subtrees, and
// unsupported entries stay in the listing.

import (
	"context"
	"errors"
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

// archiveScanCap bounds the decompressed bytes one pass over a compressed tar
// may consume (indexing, reading an entry, listing the container). Sequential
// containers are rescanned from their start, so this is the CPU bound of one
// call; it is deliberately far above archiveReadCap because a scan passes over
// payloads it never materializes.
const archiveScanCap = 8 << 30

// archiveLimits is the guardrail policy the public API and the container
// backends pass to internal/archive.
func archiveLimits() archive.Limits {
	return archive.Limits{MaxEntries: archiveMaxEntries, MaxEntry: archiveEntryReadCap, MaxScan: archiveScanCap}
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
	CompressedSize int64  `json:"compressed_size,omitempty"` // stated compressed size (0 = unknown for compressed tar)
	Modified       string `json:"modified,omitempty"`        // best-effort "2006-01-02 15:04:05" (zip DOS fields carry no zone; tar times are UTC)
	Encrypted      bool   `json:"encrypted,omitempty"`       // per-entry zip crypto flag
}

// ParseEntry parses one archive entry, selected by its archive-scoped ID from
// Inspect's entry listing, into a standalone document. Only the selected
// entry is decompressed: zip reads it at random and never touches the other
// entries, so corrupt unrelated entries do not affect the result; a
// compressed tar has no directory and decompresses its stream from the start
// up to the entry (bounded by an 8 GiB scan cap). The output follows the
// normal format dispatch (sniffed from the entry name and payload);
// unsupported formats return ErrUnsupported. Recursion, media and password
// options behave as in Parse.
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

// Archive is a reusable view of one ZIP or TAR archive: the entry listing is
// built once at OpenArchive and shared by Entries, ReadEntry and Parse, so
// sequential previews of many entries do not re-index the archive or re-read
// its bytes (a compressed tar still decompresses its stream up to the entry
// on every read). Entry IDs and limits match Inspect/ParseEntry (one entry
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

// OpenArchive opens a generic ZIP or TAR archive (plain, gzip or bzip2) for
// repeated entry access. The source bytes are read once and retained; the
// format must be a generic archive (OOXML, EPUB and other document packages
// are not archive inputs).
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
	switch Format(detect.Sniff(src.Name, data)) {
	case FormatZIP, FormatTAR:
	default:
		return nil, fmt.Errorf("%w: OpenArchive supports ZIP and TAR archives only", ErrUnsupported)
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

// Entries returns a copy of the archive's listing: central-directory order
// for zip, archive order for tar. IDs address entries in ReadEntry and Parse.
func (a *Archive) Entries() []ArchiveEntry {
	if a == nil {
		return nil
	}
	return append([]ArchiveEntry(nil), a.entries...)
}

// ReadEntry decompresses one entry selected by its archive-scoped ID and
// returns its raw bytes without format parsing (name comes from Entries). The
// entry is bounded by the per-entry and cumulative archive budgets; corrupt
// unrelated zip entries are never read.
func (a *Archive) ReadEntry(ctx context.Context, id int) ([]byte, error) {
	if a == nil {
		return nil, ErrEmptySource
	}
	_, payload, err := a.readEntry(ctx, id)
	return payload, err
}

// Parse parses one archive entry selected by its archive-scoped ID into a
// standalone document, reusing the archive's cached listing. Options behave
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

// archiveEntries lists a container for Inspect, mapped to the public
// ArchiveEntry shape: zip reads no payload, a compressed tar needs one
// decompression pass to reach every header.
func archiveEntries(ctx context.Context, data []byte) ([]ArchiveEntry, error) {
	c, err := archive.Open(ctx, data, archiveLimits())
	if err != nil {
		return nil, err
	}
	return archiveEntryList(c.Entries()), nil
}

// archiveListingStep is the entry policy shared by the container backends,
// applied to one readable payload: with recursion, an entry whose sniffed
// format has a backend folds in as an attachment content subtree; otherwise it
// counts toward the listing cap and, within it, becomes a notes-layer listing
// node under the given format prefix ("zip", "tar"). It returns the updated
// number of listed entries.
func archiveListingStep(ctx context.Context, doc *Document, name string, data []byte, o parseOptions, listed int, part string) int {
	if o.recursion != nil && listed < maxAttachmentFiles &&
		supportedAttachmentFormat(Format(detect.Sniff(name, data))) {
		if parseAttachmentDocument(ctx, doc, doc.Root, name, data, o) {
			return listed
		}
	}
	if listed >= archiveListCap {
		return listed // listing cap reached; only recursed content is emitted
	}
	id := doc.NewNode()
	n := doc.Node(id)
	n.Layer = LayerNotes
	n.Type = LabelText
	n.Text = fmt.Sprintf("%s (%d bytes)", name, len(data))
	n.Attrs = Attrs{part + ".part": "entry"}
	n.Prov = []Provenance{{Locators: []Locator{{Kind: LocatorAnchor, Value: part + "-entry:" + name}}}}
	doc.AddChild(doc.Root, id)
	return listed + 1
}

// errArchiveReadBudget stops a listing walk once the materialized payloads
// reached archiveReadCap; it is not a parse failure.
var errArchiveReadBudget = errors.New("owl: archive read budget reached")

// parseContainer is the shared projection of the generic container backends
// (zip, tar): one pass in archive order yields a notes-layer entry listing
// under the given format prefix, capped at archiveListCap, with WithRecursion
// folding supported entries in as attachment content subtrees. The listing
// shares the ordinal contract of Inspect — every readable entry appears under
// its stored name, so duplicate names stay separate records and names are
// never normalized — as in mainstream archive tools. Unreadable or empty
// entries are skipped; the payloads materialized by one parse share the
// archive read cap.
func parseContainer(ctx context.Context, doc *Document, data []byte, o parseOptions, part string) error {
	c, err := archive.Open(ctx, data, archiveLimits())
	if err != nil {
		return err
	}
	root := doc.Node(doc.Root)
	if root.Attrs == nil {
		root.Attrs = Attrs{}
	}
	root.Attrs[part+".entries"] = len(c.Entries())

	listed := 0
	var read int64
	err = c.Walk(ctx, func(e archive.Entry, payload []byte, err error) error {
		if err != nil || len(payload) == 0 {
			return nil // unreadable/empty entry: listing only mentions readable payloads
		}
		read += int64(len(payload))
		if read > archiveReadCap {
			return errArchiveReadBudget
		}
		listed = archiveListingStep(ctx, doc, e.Name, payload, o, listed, part)
		return nil
	})
	if errors.Is(err, errArchiveReadBudget) {
		return nil
	}
	return err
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
