package owl

import "errors"

var (
	// ErrUnsupported means the format is recognized but has no backend yet.
	ErrUnsupported = errors.New("owl: format not supported yet")
	// ErrUnknownFormat means the input format cannot be recognized.
	ErrUnknownFormat = errors.New("owl: unrecognized format")
	// ErrEmptySource means the input is empty.
	ErrEmptySource = errors.New("owl: empty input")
	// ErrPasswordRequired means an encrypted Office document could not be opened.
	ErrPasswordRequired = errors.New("owl: password required for encrypted document")
)
