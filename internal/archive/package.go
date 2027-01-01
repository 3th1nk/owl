package archive

// Package is the shared zip package reader for spec'd document packages
// (EPUB/ODF/OFD): path normalization, size caps, and cumulative read caps
// (aligned with the OOXML package reader's protection criteria). Unlike the
// generic Container (ordinal identity), a Package is path-keyed: names
// normalize, duplicates collapse, and lookups tolerate
// case differences (the EPUB spec is case-sensitive, but real generators
// commonly produce mixed-case samples).

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/3th1nk/owl/internal/sizecap"
)

// ErrEntryTooLarge marks reads rejected because an entry exceeded maxPart or
// the remaining maxTotal budget. Streaming callers must propagate this error
// instead of treating it as XML truncation.
var ErrEntryTooLarge = fmt.Errorf("%w (zip entry)", sizecap.Err)

// Package is a path-keyed zip document package. It is not safe for concurrent
// use: the cumulative read budget field (read) is updated without
// synchronization.
type Package struct {
	files    map[string]*zip.File
	lower    map[string]string
	order    []string
	maxPart  int64
	maxTotal int64
	read     int64
}

// OpenPackage opens a zip byte stream. Rejects when maxEntries is exceeded.
func OpenPackage(data []byte, maxEntries int, maxPart, maxTotal int64) (*Package, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("zip: open: %w", err)
	}
	if len(zr.File) > maxEntries {
		return nil, fmt.Errorf("zip: entry count %d exceeds cap %d", len(zr.File), maxEntries)
	}
	z := &Package{
		files:    make(map[string]*zip.File, len(zr.File)),
		lower:    make(map[string]string, len(zr.File)),
		maxPart:  maxPart,
		maxTotal: maxTotal,
	}
	for _, f := range zr.File {
		key := NormalizeName(f.Name)
		if _, dup := z.files[key]; dup {
			continue
		}
		z.files[key] = f
		z.lower[strings.ToLower(key)] = key
		z.order = append(z.order, key)
	}
	return z, nil
}

// NormalizeName normalizes a zip path: backslashes to slashes, leading slash
// removed, path.Clean.
func NormalizeName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimPrefix(name, "/")
	if name == "" {
		return ""
	}
	return path.Clean(name)
}

// lookup looks up an entry by exact match first, then case-insensitive.
func (z *Package) lookup(name string) *zip.File {
	key := NormalizeName(name)
	if f, ok := z.files[key]; ok {
		return f
	}
	if k, ok := z.lower[strings.ToLower(key)]; ok {
		return z.files[k]
	}
	return nil
}

// Has reports whether an entry exists.
func (z *Package) Has(name string) bool { return z.lookup(name) != nil }

// Size reports an entry's uncompressed size from the zip directory without
// reading its payload.
func (z *Package) Size(name string) (int64, bool) {
	f := z.lookup(name)
	if f == nil {
		return 0, false
	}
	return int64(f.UncompressedSize64), true
}

// Read reads entry bytes, bounded by per-part and cumulative caps.
func (z *Package) Read(name string) ([]byte, error) {
	f := z.lookup(name)
	if f == nil {
		return nil, fmt.Errorf("zip: entry not found: %s", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("zip: open entry %s: %w", name, err)
	}
	defer rc.Close()
	limit := z.maxPart
	if remain := z.maxTotal - z.read; remain < limit {
		limit = remain
	}
	hint := int64(f.UncompressedSize64)
	if hint > limit { // claimed size exceeds the cap we will reject anyway: do not preallocate
		hint = 0
	}
	data, err := readAllHint(io.LimitReader(rc, limit+1), hint)
	if err != nil {
		return nil, fmt.Errorf("zip: read entry %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: %s", ErrEntryTooLarge, name)
	}
	z.read += int64(len(data))
	return data, nil
}

// OpenPart opens an entry as a bounded streaming reader without buffering the
// decompressed bytes in memory. MaxPart bounds the bytes delivered by one
// stream; MaxTotal is shared with Read and charged as bytes are consumed. The
// caller must close the returned reader.
func (z *Package) OpenPart(name string) (io.ReadCloser, error) {
	f := z.lookup(name)
	if f == nil {
		return nil, fmt.Errorf("zip: entry not found: %s", name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("zip: open entry %s: %w", name, err)
	}
	limit := z.maxPart
	if remain := z.maxTotal - z.read; remain < limit {
		limit = remain
	}
	if limit < 0 {
		limit = 0
	}
	return &entryStream{z: z, rc: rc, name: name, limit: limit}, nil
}

// entryStream bounds an OpenPart read by the per-entry and cumulative caps.
type entryStream struct {
	z     *Package
	rc    io.ReadCloser
	name  string
	limit int64
	read  int64
}

func (s *entryStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if s.read >= s.limit {
		var probe [1]byte
		for {
			n, err := s.rc.Read(probe[:])
			if n > 0 {
				return 0, fmt.Errorf("%w: %s", ErrEntryTooLarge, s.name)
			}
			if err == io.EOF {
				return 0, io.EOF
			}
			if err != nil {
				return 0, err
			}
		}
	}
	buf := p
	if remain := s.limit - s.read; int64(len(buf)) > remain {
		buf = buf[:remain]
	}
	n, err := s.rc.Read(buf)
	if n > 0 {
		s.read += int64(n)
		s.z.read += int64(n)
	}
	return n, err
}

func (s *entryStream) Close() error { return s.rc.Close() }

// Names returns the normalized entry name list.
func (z *Package) Names() []string { return z.order }

// readAllHint reads r until EOF (the caller has already wrapped r in its size
// limiter). hint is the central directory's stated uncompressed size: the
// buffer is preallocated from it so large entries do not go through
// io.ReadAll's doubling growth. A wrong/forged hint is harmless — the buffer
// still grows like io.ReadAll and the caller enforces the hard byte limit.
func readAllHint(r io.Reader, hint int64) ([]byte, error) {
	capacity := int64(512)
	if hint > 0 {
		capacity = hint + 1 // one spare byte lets an exact-size entry hit EOF without regrow
	}
	buf := make([]byte, 0, capacity)
	for {
		if len(buf) == cap(buf) {
			nb := make([]byte, len(buf), 2*cap(buf))
			copy(nb, buf)
			buf = nb
		}
		n, err := r.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if err != nil {
			if err == io.EOF {
				return buf, nil
			}
			return buf, err
		}
	}
}
