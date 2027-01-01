// Package archive provides container-level access to archive formats: central
// directory listing and per-entry reads for zip (random access; unrelated
// entries are never decompressed). The generic ZIP backend and the per-entry
// public API consume it; document packages with path semantics (EPUB/ODF/OFD)
// use Package; OOXML keeps its own reader in internal/ooxml.
package archive

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// Entry is one central-directory record: identity and stated sizes, no
// payload read. ID is the 1-based ordinal (archive-scoped handle, stable for
// the same bytes); names are decoded and never normalized, so duplicate
// names and explicit directory entries stay distinct records.
type Entry struct {
	ID             int
	Name           string
	IsDir          bool
	Size           int64
	CompressedSize int64
	Modified       time.Time
	Encrypted      bool
}

// Reader is a reusable central-directory index over zip bytes: Open parses the
// directory once and Entries/ReadEntry reuse it without reparsing. Methods are
// safe for concurrent use; data must stay valid for the Reader's lifetime.
type Reader struct {
	zr *zip.Reader
}

// Open parses the central directory. maxEntries <= 0 disables the entry-count
// cap (ReadEntry's legacy stateless path); callers listing archives pass the
// policy cap.
func Open(data []byte, maxEntries int) (*Reader, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("zip: open: %w", err)
	}
	if maxEntries > 0 && len(zr.File) > maxEntries {
		return nil, fmt.Errorf("zip: entry count %d exceeds cap %d", len(zr.File), maxEntries)
	}
	return &Reader{zr: zr}, nil
}

// Entries lists the central directory without decompressing any payload.
// Order is central-directory order.
func (r *Reader) Entries() []Entry {
	out := make([]Entry, 0, len(r.zr.File))
	for i, f := range r.zr.File {
		out = append(out, entryFromFile(i+1, f))
	}
	return out
}

func entryFromFile(id int, f *zip.File) Entry {
	return Entry{
		ID:             id,
		Name:           entryName(f),
		IsDir:          strings.HasSuffix(f.Name, "/"),
		Size:           int64(f.UncompressedSize64),
		CompressedSize: int64(f.CompressedSize64),
		Modified:       f.Modified,
		Encrypted:      f.Flags&0x1 != 0,
	}
}

// Central lists the central directory without decompressing any payload.
// Order is central-directory order.
func Central(data []byte, maxEntries int) ([]Entry, error) {
	r, err := Open(data, maxEntries)
	if err != nil {
		return nil, err
	}
	return r.Entries(), nil
}

// ReadEntry decompresses one entry selected by ID, bounded by limit; the CRC
// check runs at end of stream (stdlib). Directory, encrypted and out-of-range
// selections fail with distinct errors; the decoded entry name comes back
// alongside the payload.
func ReadEntry(data []byte, id int, limit int64) (string, []byte, error) {
	r, err := Open(data, 0)
	if err != nil {
		return "", nil, err
	}
	return r.ReadEntry(id, limit)
}

// ReadEntry decompresses entry id from the cached directory, bounded by limit.
func (r *Reader) ReadEntry(id int, limit int64) (string, []byte, error) {
	if id < 1 || id > len(r.zr.File) {
		return "", nil, fmt.Errorf("zip: entry id %d out of range (1..%d)", id, len(r.zr.File))
	}
	f := r.zr.File[id-1]
	name := entryName(f)
	if strings.HasSuffix(f.Name, "/") {
		return "", nil, fmt.Errorf("zip: entry %d is a directory: %s", id, name)
	}
	if f.Flags&0x1 != 0 {
		return "", nil, fmt.Errorf("zip: entry %d is encrypted (legacy zip crypto not supported): %s", id, name)
	}
	rc, err := f.Open()
	if err != nil {
		return "", nil, fmt.Errorf("zip: entry %d: open: %w", id, err)
	}
	defer rc.Close()
	hint := int64(f.UncompressedSize64)
	if hint > limit { // claimed size exceeds the cap we will reject anyway: do not preallocate
		hint = 0
	}
	payload, err := readAllHint(io.LimitReader(rc, limit+1), hint)
	if err != nil {
		return "", nil, fmt.Errorf("zip: entry %d: read: %w", id, err)
	}
	if int64(len(payload)) > limit {
		return "", nil, fmt.Errorf("%w: entry %d (cap %d bytes)", ErrEntryTooLarge, id, limit)
	}
	return name, payload, nil
}

// entryName decodes an entry name: the Unicode Path extra field wins (only
// when it carries the CRC of this name), then the UTF-8 flag, then bytes that
// are already valid UTF-8 (generators that forget the flag), then GB18030 for
// legacy East-Asian names (invalid sequences, shown as replacement runes,
// fall back to CP437). The name is never normalized: duplicates and case stay
// as recorded.
func entryName(f *zip.File) string {
	if name, ok := unicodePathExtra(f.Extra, f.Name); ok {
		return name
	}
	if f.Flags&0x800 != 0 || utf8.ValidString(f.Name) {
		return f.Name
	}
	if dec, err := simplifiedchinese.GB18030.NewDecoder().Bytes([]byte(f.Name)); err == nil && !strings.ContainsRune(string(dec), utf8.RuneError) {
		return string(dec)
	}
	if dec, err := charmap.CodePage437.NewDecoder().Bytes([]byte(f.Name)); err == nil {
		return string(dec)
	}
	return f.Name
}

// unicodePathExtra extracts the UTF-8 name from a Unicode Path Extra Field
// (header 0x7075: version byte, name CRC32, UTF-8 name; APPNOTE 5.8.8.1). The
// field only applies to the name it accompanies: versions above 1 and a CRC
// that does not match the header name are ignored, so a stale field cannot
// override the recorded name.
func unicodePathExtra(extra []byte, name string) (string, bool) {
	for len(extra) >= 4 {
		tag := binary.LittleEndian.Uint16(extra)
		size := int(binary.LittleEndian.Uint16(extra[2:]))
		if len(extra) < 4+size {
			return "", false
		}
		body := extra[4 : 4+size]
		if tag == 0x7075 && len(body) >= 5 && body[0] <= 1 &&
			binary.LittleEndian.Uint32(body[1:5]) == crc32.ChecksumIEEE([]byte(name)) {
			if s := string(body[5:]); utf8.ValidString(s) {
				return s, true
			}
		}
		extra = extra[4+size:]
	}
	return "", false
}
