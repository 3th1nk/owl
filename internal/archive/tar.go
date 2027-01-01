package archive

import (
	"archive/tar"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/3th1nk/owl/internal/sizecap"
)

// blockSize is the tar record size: every header and payload is padded to it.
const blockSize = 512

// scanTick is the byte interval between ctx polls of one pass over a
// container stream: one add and compare per Read call.
const scanTick = 256 << 10

// tarContainer lists a tar archive in archive order; only regular files and
// directories are listed (links, devices, FIFOs and volume headers are
// skipped). Plain tar is index-backed: the header walk records each entry's
// payload offset in the archive bytes and ReadEntry slices it without
// decompression. Compressed tar has no directory: the listing is one full
// decompression at Open and every ReadEntry decompresses the stream again up
// to the entry's offset.
type tarContainer struct {
	kind    Kind
	data    []byte                    // tar bytes, or the compressed stream
	stream  func() (io.Reader, error) // fresh decompressor over data; nil for plain tar
	entries []Entry
	offsets []int64 // payload offset per entry in the decompressed stream; -1 = sequential only (sparse files)
	limits  Limits
}

func openTar(ctx context.Context, data []byte, kind Kind, limits Limits) (Container, error) {
	c := &tarContainer{kind: kind, data: data, limits: limits}
	switch kind {
	case TarGZip:
		c.stream = func() (io.Reader, error) { return gzip.NewReader(bytes.NewReader(data)) }
	case TarBZip2:
		c.stream = func() (io.Reader, error) { return bzip2.NewReader(bytes.NewReader(data)), nil }
	}
	err := c.scan(ctx, func(e Entry, off int64, tr *tar.Reader) (bool, error) {
		if c.limits.MaxEntries > 0 && len(c.entries) >= c.limits.MaxEntries {
			return true, fmt.Errorf("%s: entry count exceeds cap %d", c.kind, c.limits.MaxEntries)
		}
		c.entries = append(c.entries, e)
		c.offsets = append(c.offsets, off)
		return false, nil
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

// visit is called by scan for every listed entry with a reader positioned at
// its payload; returning stop ends the scan.
type visit func(e Entry, off int64, tr *tar.Reader) (stop bool, err error)

// scan makes one pass over the tar stream (a fresh decompressor for the
// compressed kinds) and calls fn for each regular file or directory in
// archive order; payloads fn does not read are skipped by the tar reader.
// Every byte of the pass is polled against ctx and the scan cap.
func (c *tarContainer) scan(ctx context.Context, fn visit) error {
	var r io.Reader = bytes.NewReader(c.data)
	if c.stream != nil {
		s, err := c.stream()
		if err != nil {
			return fmt.Errorf("%s: open: %w", c.kind, err)
		}
		r = s
	}
	br := &boundedReader{ctx: ctx, r: r, label: c.kind.String(), limit: c.limits.MaxScan}
	tr := tar.NewReader(br)
	for id := 0; ; {
		hdr, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: read: %w", c.kind, err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeDir {
			continue
		}
		id++
		off := br.n
		if hdr.Typeflag == tar.TypeGNUSparse {
			off = -1 // the stored layout is fragmented: only the tar reader can assemble it
		}
		if stop, err := fn(tarEntry(c.kind, id, hdr), off, tr); stop || err != nil {
			return err
		}
	}
}

// tarEntry is the listing record of one tar header. The name is stored as raw
// bytes (PAX and GNU long names included) and takes the same legacy fallbacks
// as zip when it is not UTF-8. The stored size equals the payload size for
// plain tar and is unknown (0) for compressed tar; tar carries no encryption.
func tarEntry(kind Kind, id int, hdr *tar.Header) Entry {
	e := Entry{
		ID:       id,
		Name:     decodeLegacyName(hdr.Name),
		IsDir:    hdr.Typeflag == tar.TypeDir,
		Size:     hdr.Size,
		Modified: hdr.ModTime.UTC(),
	}
	if kind == Tar && !e.IsDir {
		e.CompressedSize = hdr.Size
	}
	return e
}

func (c *tarContainer) Kind() Kind { return c.kind }

// Entries returns the listing built at Open, in archive order.
func (c *tarContainer) Entries() []Entry {
	return append([]Entry(nil), c.entries...)
}

// ReadEntry returns one entry's payload bounded by MaxEntry. Plain tar slices
// the archive bytes; compressed tar (and sparse files) decompresses the stream
// from its start up to the entry, bounded by MaxScan.
func (c *tarContainer) ReadEntry(ctx context.Context, id int) (string, []byte, error) {
	if id < 1 || id > len(c.entries) {
		return "", nil, fmt.Errorf("%s: entry id %d out of range (1..%d)", c.kind, id, len(c.entries))
	}
	e := c.entries[id-1]
	if e.IsDir {
		return "", nil, fmt.Errorf("%s: entry %d is a directory: %s", c.kind, id, e.Name)
	}
	if err := c.checkEntryCap(e); err != nil {
		return "", nil, err
	}
	if c.stream == nil && c.offsets[id-1] >= 0 {
		off := c.offsets[id-1]
		if off+e.Size > int64(len(c.data)) {
			return "", nil, fmt.Errorf("%s: entry %d: payload extends past the archive", c.kind, id)
		}
		payload := make([]byte, e.Size)
		copy(payload, c.data[off:off+e.Size])
		return e.Name, payload, nil
	}
	var payload []byte
	err := c.scan(ctx, func(cur Entry, off int64, tr *tar.Reader) (bool, error) {
		if cur.ID != id {
			return false, nil
		}
		p, err := readTarPayload(tr, e.Size)
		payload = p
		return true, err
	})
	if err != nil {
		return "", nil, err
	}
	return e.Name, payload, nil
}

// checkEntryCap rejects an entry whose stated size exceeds MaxEntry before any
// byte is read.
func (c *tarContainer) checkEntryCap(e Entry) error {
	if c.limits.MaxEntry > 0 && e.Size > c.limits.MaxEntry {
		return fmt.Errorf("%w: entry %d (cap %d bytes)", sizecap.Err, e.ID, c.limits.MaxEntry)
	}
	return nil
}

// Walk visits the regular files in archive order with their payloads in one
// pass. An entry whose stated size exceeds MaxEntry is reported through fn
// with an err and skipped; a damaged or truncated stream ends the walk.
func (c *tarContainer) Walk(ctx context.Context, fn func(Entry, []byte, error) error) error {
	return c.scan(ctx, func(e Entry, off int64, tr *tar.Reader) (bool, error) {
		if e.IsDir {
			return false, nil
		}
		if err := c.checkEntryCap(e); err != nil {
			return false, fn(e, nil, err)
		}
		payload, err := readTarPayload(tr, e.Size)
		if err != nil {
			return true, fmt.Errorf("%s: entry %d: read: %w", c.kind, e.ID, err)
		}
		return false, fn(e, payload, nil)
	})
}

// readTarPayload reads the stated payload through tr. The buffer grows with
// the bytes actually read (a forged size never drives the allocation) and a
// payload shorter than stated is a truncated archive.
func readTarPayload(tr *tar.Reader, size int64) ([]byte, error) {
	payload, err := io.ReadAll(io.LimitReader(tr, size))
	if err != nil {
		return nil, err
	}
	if int64(len(payload)) != size {
		return nil, io.ErrUnexpectedEOF
	}
	return payload, nil
}

// boundedReader wraps one pass over a container stream: it polls ctx every
// scanTick bytes and fails the pass once more than limit decompressed bytes
// were consumed. limit <= 0 disables the scan cap.
type boundedReader struct {
	ctx   context.Context
	r     io.Reader
	label string
	limit int64
	n     int64 // decompressed bytes consumed so far
	next  int64 // byte position of the next ctx poll
}

func (b *boundedReader) Read(p []byte) (int, error) {
	if b.n >= b.next {
		if err := b.ctx.Err(); err != nil {
			return 0, err
		}
		b.next = b.n + scanTick
	}
	n, err := b.r.Read(p)
	b.n += int64(n)
	if b.limit > 0 && b.n > b.limit {
		return n, fmt.Errorf("%w: %s scan exceeded %d decompressed bytes", sizecap.Err, b.label, b.limit)
	}
	return n, err
}

// isTarHeader reports whether b starts with a valid tar header block: the
// ustar magic at offset 257 (POSIX and GNU) and a matching header checksum,
// the block summed with the checksum field read as spaces (signed or
// unsigned). The checksum keeps text that merely contains "ustar" at that
// offset from passing as tar.
func isTarHeader(b []byte) bool {
	if len(b) < blockSize || !bytes.Equal(b[257:262], []byte("ustar")) {
		return false
	}
	chk, err := strconv.ParseInt(strings.Trim(strings.Trim(string(b[148:156]), "\x00 "), " "), 8, 64)
	if err != nil {
		return false
	}
	var unsigned, signed int64
	for i, v := range b[:blockSize] {
		if i >= 148 && i < 156 {
			v = ' '
		}
		unsigned += int64(v)
		signed += int64(int8(v))
	}
	return chk == unsigned || chk == signed
}

// firstBlockIsTar reports whether the first 512 decompressed bytes of r form
// a tar header block; nothing beyond that block is read.
func firstBlockIsTar(r io.Reader) bool {
	var block [blockSize]byte
	if _, err := io.ReadFull(r, block[:]); err != nil {
		return false
	}
	return isTarHeader(block[:])
}
