package owl

import "os"

// Debug environment switches, read once at package init: debug output is a
// process-wide decision, and per-line os.Getenv calls scattered through the
// parse pipeline (a lock+map lookup at every check) bought nothing over one
// initialization read.
var (
	ocrDebugEnabled    = os.Getenv("OWL_OCR_DEBUG") != ""
	layoutDebugEnabled = os.Getenv("OWL_LAYOUT_DEBUG") != ""
)
