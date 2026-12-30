package owl

// Severity classifies a Diagnostic.
type Severity string

// Diagnostic severities.
const (
	SeverityInfo    Severity = "info"    // observable outcome, extraction is complete
	SeverityWarning Severity = "warning" // degradation, recovery, or potentially incomplete content
)

// Diagnostic is one observable parse event: skipped content, recovery
// attempts, OCR use, or partial failures. Codes are dotted namespaced
// identifiers with a documented, additive-only contract (docs/ir-schema.md).
// Diagnostics describe the parse process and never flow into content exports
// (Text, Markdown, HTML, ContentList, JSONL); they attach to the Document
// only.
type Diagnostic struct {
	Code     string   `json:"code"`              // machine-readable reason code, e.g. "pdf.page.ocr_routed"
	Severity Severity `json:"severity"`          // info | warning
	Page     int      `json:"page,omitempty"`    // page number starting at 1; omitted for document-level events
	Loc      *Rect    `json:"loc,omitempty"`     // page-local location in pt, when known
	Count    int      `json:"count,omitempty"`   // aggregate count, e.g. rescued spans per page
	Message  string   `json:"message,omitempty"` // human-readable detail (English)
}

// diagnosticSink collects diagnostics while a backend parses. Backends parse
// sequentially today; the sink is a plain slice.
type diagnosticSink struct {
	items []Diagnostic
}

// add appends one event.
func (s *diagnosticSink) add(code string, sev Severity, page int, msg string) {
	if s == nil {
		return
	}
	s.items = append(s.items, Diagnostic{Code: code, Severity: sev, Page: page, Message: msg})
}

// addCount appends one aggregated event carrying a count.
func (s *diagnosticSink) addCount(code string, sev Severity, page int, count int, msg string) {
	if s == nil {
		return
	}
	s.items = append(s.items, Diagnostic{Code: code, Severity: sev, Page: page, Count: count, Message: msg})
}

// addLoc appends one event with a page-local location.
func (s *diagnosticSink) addLoc(code string, sev Severity, page int, loc *Rect, msg string) {
	if s == nil {
		return
	}
	s.items = append(s.items, Diagnostic{Code: code, Severity: sev, Page: page, Loc: loc, Message: msg})
}

// list returns the collected events (nil when empty, so the Document JSON
// field stays omitted for clean parses).
func (s *diagnosticSink) list() []Diagnostic {
	if s == nil || len(s.items) == 0 {
		return nil
	}
	return s.items
}
