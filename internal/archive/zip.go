package archive

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/3th1nk/owl/internal/sizecap"
)

// zipContainer lists a zip archive from its central directory. Entries are
// read by ID at random: unrelated entries are never decompressed, so a corrupt
// entry does not affect the others.
type zipContainer struct {
	zr     *zip.Reader
	limits Limits
}

// openZip parses the central directory; MaxEntries caps the listing.
func openZip(data []byte, limits Limits) (Container, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("zip: open: %w", err)
	}
	if limits.MaxEntries > 0 && len(zr.File) > limits.MaxEntries {
		return nil, fmt.Errorf("zip: entry count %d exceeds cap %d", len(zr.File), limits.MaxEntries)
	}
	return &zipContainer{zr: zr, limits: limits}, nil
}

func (c *zipContainer) Kind() Kind { return Zip }

// Entries lists the central directory without decompressing any payload.
// Order is central-directory order.
func (c *zipContainer) Entries() []Entry {
	out := make([]Entry, 0, len(c.zr.File))
	for i, f := range c.zr.File {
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

// ReadEntry decompresses entry id from the cached directory, bounded by
// MaxEntry; the CRC check runs at end of stream (stdlib). Directory, encrypted
// and out-of-range selections fail with distinct errors; the decoded entry
// name comes back alongside the payload. One entry is one bounded
// decompression, so ctx is checked around it rather than polled inside.
func (c *zipContainer) ReadEntry(ctx context.Context, id int) (string, []byte, error) {
	if id < 1 || id > len(c.zr.File) {
		return "", nil, fmt.Errorf("zip: entry id %d out of range (1..%d)", id, len(c.zr.File))
	}
	f := c.zr.File[id-1]
	name := entryName(f)
	if strings.HasSuffix(f.Name, "/") {
		return "", nil, fmt.Errorf("zip: entry %d is a directory: %s", id, name)
	}
	if f.Flags&0x1 != 0 {
		return "", nil, fmt.Errorf("zip: entry %d is encrypted (legacy zip crypto not supported): %s", id, name)
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	rc, err := f.Open()
	if err != nil {
		return "", nil, fmt.Errorf("zip: entry %d: open: %w", id, err)
	}
	defer rc.Close()
	limit := c.limits.MaxEntry
	hint := int64(f.UncompressedSize64)
	if limit > 0 && hint > limit { // claimed size exceeds the cap we will reject anyway: do not preallocate
		hint = 0
	}
	var r io.Reader = rc
	if limit > 0 {
		r = io.LimitReader(rc, limit+1)
	}
	payload, err := readAllHint(r, hint)
	if err != nil {
		return "", nil, fmt.Errorf("zip: entry %d: read: %w", id, err)
	}
	if limit > 0 && int64(len(payload)) > limit {
		return "", nil, fmt.Errorf("%w: entry %d (cap %d bytes)", sizecap.Err, id, limit)
	}
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	return name, payload, nil
}

// Walk visits the entries in central-directory order; directory entries are
// skipped and an unreadable one is reported through fn's err.
func (c *zipContainer) Walk(ctx context.Context, fn func(Entry, []byte, error) error) error {
	for i, f := range c.zr.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		e := entryFromFile(i+1, f)
		if e.IsDir {
			continue
		}
		_, payload, err := c.ReadEntry(ctx, e.ID)
		if err := fn(e, payload, err); err != nil {
			return err
		}
	}
	return nil
}

// entryName decodes an entry name: the Unicode Path extra field wins (only
// when it carries the CRC of this name), then the UTF-8 flag, then the legacy
// byte fallbacks. The name is never normalized: duplicates and case stay as
// recorded.
func entryName(f *zip.File) string {
	if name, ok := unicodePathExtra(f.Extra, f.Name); ok {
		return name
	}
	if f.Flags&0x800 != 0 {
		return f.Name
	}
	return decodeLegacyName(f.Name)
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
