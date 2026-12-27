package owl

import "errors"

var (
	// ErrUnsupported means the format is recognized but has no backend yet.
	ErrUnsupported = errors.New("owl: format not supported yet")
	// ErrUnknownFormat means the input format cannot be recognized.
	ErrUnknownFormat = errors.New("owl: unrecognized format")
	// ErrEmptySource means the input is empty.
	ErrEmptySource = errors.New("owl: empty input")
	// ErrPasswordRequired means an encrypted OOXML document could not be
	// opened: either no password was supplied (WithPassword) or the supplied
	// password did not decrypt the package.
	ErrPasswordRequired = errors.New("owl: password required or incorrect for encrypted document")
)
