package owl

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
)

// Source is the parse input: both the argument to Parse and, after parsing,
// metadata on Document. Fields other than Name are backfilled by Parse after
// reading and sniffing.
type Source struct {
	Name   string `json:"name"`             // file name, may be empty
	MIME   string `json:"mime,omitempty"`   // detected MIME type
	Size   int64  `json:"size,omitempty"`   // size in bytes
	SHA256 string `json:"sha256,omitempty"` // content digest, hex-encoded

	r    io.Reader // raw input, not serialized
	data []byte    // read content, not serialized
}

// NewSource builds a parse input from a file name and content.
func NewSource(name string, r io.Reader) *Source {
	return &Source{Name: name, r: r}
}

// ReadAll reads all content and backfills Size and SHA256. Repeated calls
// return the content read on the first call.
func (s *Source) ReadAll() ([]byte, error) {
	if s.data != nil {
		return s.data, nil
	}
	if s.r == nil {
		return nil, ErrEmptySource
	}
	data, err := io.ReadAll(s.r)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, ErrEmptySource
	}
	sum := sha256.Sum256(data)
	s.data = data
	s.Size = int64(len(data))
	s.SHA256 = hex.EncodeToString(sum[:])
	return data, nil
}
