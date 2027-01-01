package owl

import (
	"errors"

	"github.com/3th1nk/owl/internal/sizecap"
)

// isStreamSizeCapError reports whether an XML/stream read failed because the
// underlying bounded part reader hit its size cap. Unlike malformed XML, a
// size-cap error must abort streaming instead of being treated as truncation.
func isStreamSizeCapError(err error) bool {
	return errors.Is(err, ErrSizeCap)
}

var (
	// ErrUnsupported means the format is recognized but has no backend yet.
	ErrUnsupported = errors.New("owl: format not supported yet")
	// ErrUnknownFormat means the input format cannot be recognized.
	ErrUnknownFormat = errors.New("owl: unrecognized format")
	// ErrEmptySource means the input is empty.
	ErrEmptySource = errors.New("owl: empty input")
	// ErrPasswordRequired means an encrypted document could not be opened:
	// either no password was supplied (WithPassword) or the supplied password
	// did not decrypt it.
	ErrPasswordRequired = errors.New("owl: password required or incorrect for encrypted document")
	// ErrAttachmentLimit means a lazily decoded embedded attachment (PDF
	// embedded file or Office embedded package) exceeded a read budget
	// (per-entry size, cumulative bytes or file count); errors.Is matches the
	// more specific errors returned by Attachments.Read and Attachments.Parse.
	// EML/MSG payloads are already in memory and are returned without a budget.
	ErrAttachmentLimit = errors.New("owl: attachment budget exceeded")
	// ErrSizeCap means a package part or archive entry exceeded a built-in
	// size cap (256 MiB per part or entry, 512 MiB per package or archive, an
	// 8 GiB decompression scan for compressed tar) in OOXML, ODF, EPUB, ZIP or
	// TAR input; errors.Is matches it from Parse, the Stream* functions and
	// Archive reads.
	ErrSizeCap = sizecap.Err
)
