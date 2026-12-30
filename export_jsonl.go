package owl

import (
	"bytes"
	"encoding/json"
	"io"
)

// JSONL writes the document as newline-delimited JSON: one content block per
// line, in document order, using the same projection as ContentList (block
// types, pt bbox, 0-based page_idx; furniture/background/hidden/notes layers
// omitted). The sequential form suits streaming consumers (ETL, ingestion
// pipelines) that process a document entry by entry.
func JSONL(doc *Document, w io.Writer) error {
	blocks := []map[string]any{}
	contentListWalk(doc, doc.Root, &blocks)
	// HTML-sensitive characters stay verbatim, matching ContentList.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	for _, b := range blocks {
		buf.Reset()
		if err := enc.Encode(b); err != nil { // Encode appends the line break
			return err
		}
		if _, err := w.Write(buf.Bytes()); err != nil {
			return err
		}
	}
	return nil
}
