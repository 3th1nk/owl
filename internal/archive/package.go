package archive

// Package is the shared zip package reader for spec'd document packages
// (EPUB/ODF/OFD): path normalization, size caps, and cumulative read caps
// (aligned with the OOXML package reader's protection criteria). Unlike
// Entry/Central (generic archives, ordinal identity), a Package is
// path-keyed: names normalize, duplicates collapse, and lookups tolerate
// case differences (the EPUB spec is case-sensitive, but real generators
// commonly produce mixed-case samples).

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"
)

// Package is a path-keyed zip document package.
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
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, fmt.Errorf("zip: read entry %s: %w", name, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("zip: entry exceeds size cap: %s", name)
	}
	z.read += int64(len(data))
	return data, nil
}

// Names returns the normalized entry name list.
func (z *Package) Names() []string { return z.order }
