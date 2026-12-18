package owl

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"
	"unicode/utf16"
)

// zipPackage is the shared zip reader wrapper for EPUB/ODF/OFD: path
// normalization, size caps, and cumulative read caps (aligned with the OOXML
// package reader's protection criteria).
type zipPackage struct {
	files    map[string]*zip.File
	lower    map[string]string
	order    []string
	maxPart  int64
	maxTotal int64
	read     int64
}

// openZipPackage opens a zip byte stream. Rejects when maxEntries is exceeded.
func openZipPackage(data []byte, maxEntries int, maxPart, maxTotal int64) (*zipPackage, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("zip: open: %w", err)
	}
	if len(zr.File) > maxEntries {
		return nil, fmt.Errorf("zip: entry count %d exceeds cap %d", len(zr.File), maxEntries)
	}
	z := &zipPackage{
		files:    make(map[string]*zip.File, len(zr.File)),
		lower:    make(map[string]string, len(zr.File)),
		maxPart:  maxPart,
		maxTotal: maxTotal,
	}
	for _, f := range zr.File {
		key := normalizeZipName(f.Name)
		if _, dup := z.files[key]; dup {
			continue
		}
		z.files[key] = f
		z.lower[strings.ToLower(key)] = key
		z.order = append(z.order, key)
	}
	return z, nil
}

// normalizeZipName normalizes a zip path: backslashes to slashes, leading
// slash removed, path.Clean.
func normalizeZipName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimPrefix(name, "/")
	if name == "" {
		return ""
	}
	return path.Clean(name)
}

// lookup looks up an entry by exact match first, then case-insensitive (the
// EPUB spec is case-sensitive, but real generators commonly produce mixed-case
// samples; tolerant fallback).
func (z *zipPackage) lookup(name string) *zip.File {
	key := normalizeZipName(name)
	if f, ok := z.files[key]; ok {
		return f
	}
	if k, ok := z.lower[strings.ToLower(key)]; ok {
		return z.files[k]
	}
	return nil
}

// Has reports whether an entry exists.
func (z *zipPackage) Has(name string) bool { return z.lookup(name) != nil }

// Read reads entry bytes, bounded by per-part and cumulative caps.
func (z *zipPackage) Read(name string) ([]byte, error) {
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
func (z *zipPackage) Names() []string { return z.order }

// decodeXMLCharset handles XML bytes as UTF-8/BOM; for non-UTF-8 input it
// decodes per UTF-16 BOM or falls back to UTF-8 (EPUB/ODF specs require
// UTF-8/UTF-16).
func decodeXMLCharset(data []byte) []byte {
	if len(data) >= 2 && ((data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF)) {
		if out := decodeUTF16(data); out != nil {
			return out
		}
	}
	return bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
}

// decodeUTF16 decodes BOM-prefixed UTF-16 LE/BE.
func decodeUTF16(data []byte) []byte {
	if len(data) < 2 {
		return nil
	}
	little := data[0] == 0xFF && data[1] == 0xFE
	data = data[2:]
	if len(data)%2 != 0 {
		data = data[:len(data)-1]
	}
	u := make([]uint16, 0, len(data)/2)
	for i := 0; i+1 < len(data); i += 2 {
		if little {
			u = append(u, uint16(data[i])|uint16(data[i+1])<<8)
		} else {
			u = append(u, uint16(data[i])<<8|uint16(data[i+1]))
		}
	}
	return []byte(string(utf16.Decode(u)))
}
