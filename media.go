package owl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"strings"
	"unicode"
)

// MediaRef is a node reference to a media resource; binary content never enters the IR.
type MediaRef struct {
	Index int    `json:"index"`          // index in Document.Media
	Desc  string `json:"desc,omitempty"` // alt text, e.g. the alt of a Markdown image
}

// Media holds media resource metadata. Ref is the external storage location:
// filled in after the backend writes to ResourceStore, or used directly for
// external references (e.g. image URLs in HTML and Markdown).
type Media struct {
	Ref      string `json:"ref,omitempty"`  // external URL or reference name returned by ResourceStore
	Name     string `json:"name,omitempty"` // original file name
	MIMEType string `json:"mime,omitempty"`
	Size     int64  `json:"size,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
}

// ResourceStore is the external storage for media binaries, implemented and
// supplied by the caller; the library itself never writes to disk. Behavior on
// repeated writes to the same reference name is up to the implementation.
type ResourceStore interface {
	Put(ctx context.Context, name string, r ReadSeeker) (ref string, err error)
}

// ReadSeeker is the read capability required for writing media.
type ReadSeeker interface {
	Read(p []byte) (int, error)
	Seek(offset int64, whence int) (int64, error)
}

// mimeByExt returns the MIME type for common image extensions; unknown
// extensions return an empty string.
func mimeByExt(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".bmp":
		return "image/bmp"
	case ".tif", ".tiff":
		return "image/tiff"
	case ".webp":
		return "image/webp"
	case ".emf":
		return "image/emf"
	case ".wmf":
		return "image/x-wmf"
	}
	return ""
}

// storeMedia writes media bytes to ResourceStore and fills in m's Ref and
// metadata (Name/MIME/Size/SHA256). If store is nil or the write fails, Ref is
// left as-is (in-package path or external URL). For an in-package ref, the base
// name is used as Name.
func storeMedia(ctx context.Context, store ResourceStore, m *Media, ref string, data []byte) {
	if store == nil || len(data) == 0 {
		return
	}
	sum := sha256.Sum256(data)
	m.SHA256 = hex.EncodeToString(sum[:])
	m.Size = int64(len(data))
	if m.MIMEType == "" {
		m.MIMEType = mimeByExt(ref)
	}
	if m.Name == "" {
		m.Name = path.Base(ref)
	}
	if newRef, err := store.Put(ctx, m.Name, bytes.NewReader(data)); err == nil {
		m.Ref = newRef
	}
}

// mediaScope computes the media subdirectory scope name:
// "<sanitized-doc-name>-<first 8 chars of content digest>". Sanitization keeps
// letters/digits/CJK and _-., replaces other characters with underscores, trims
// leading/trailing separator characters and truncates to 64 runes; an empty
// document name becomes "doc". The content digest suffix prevents collisions
// across different files and sends repeated parses of the same file to the same
// directory (idempotent).
func mediaScope(src *Source) string {
	base := path.Base(strings.ReplaceAll(src.Name, "\\", "/"))
	if base == "." || base == "/" || base == "" {
		base = "doc"
	}
	if ext := path.Ext(base); ext != "" && ext != base {
		base = strings.TrimSuffix(base, ext)
	}
	var b strings.Builder
	n := 0
	for _, r := range base {
		if n >= 64 {
			break
		}
		switch {
		case r >= 0x80, unicode.IsLetter(r), unicode.IsDigit(r), r == '-', r == '_':
			b.WriteRune(r)
			n++
		default:
			b.WriteByte('_')
			n++
		}
	}
	stem := strings.Trim(b.String(), "._-")
	if stem == "" {
		stem = "doc"
	}
	hash := src.SHA256
	if len(hash) > 8 {
		hash = hash[:8]
	}
	return stem + "-" + hash
}
