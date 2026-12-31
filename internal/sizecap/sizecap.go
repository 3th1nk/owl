// Package sizecap holds the size-cap sentinel shared by the container package
// readers (internal/ooxml, internal/archive) and re-exported as owl.ErrSizeCap,
// so callers can match every built-in size-cap error with errors.Is.
package sizecap

import "errors"

// Err marks reads rejected because a package part or archive entry exceeded a
// built-in size cap. Streaming callers must propagate it instead of treating
// it as truncation.
var Err = errors.New("owl: input exceeds size cap")
