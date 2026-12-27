package doc

import (
	"os"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/cfb"
)

// TestRevisionSpansFixture runs the tracked-changes sample (handwritten DOCX
// with w:ins by Alice / w:del by Bob, converted to DOC by LibreOffice) through
// the revision span extraction: author/date/action/text round trip, and the
// deleted text present only in the span (the body scan skips it).
func TestRevisionSpansFixture(t *testing.T) {
	data, err := os.ReadFile("../../testdata/doc/sample-doc-revisions.doc")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	f, err := cfb.Open(data)
	if err != nil {
		t.Fatalf("cfb: %v", err)
	}
	wd, err := f.Stream("WordDocument")
	if err != nil {
		t.Fatalf("WordDocument: %v", err)
	}
	tableName := "0Table"
	if _, err := f.Stream("1Table"); err == nil {
		tableName = "1Table"
	}
	table, err := f.Stream(tableName)
	if err != nil {
		t.Fatalf("table stream: %v", err)
	}
	res, err := Parse(wd, table, nil)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(res.Revisions) != 2 {
		t.Fatalf("revisions = %d, want 2", len(res.Revisions))
	}
	ins, del := res.Revisions[0], res.Revisions[1]
	if ins.Action != "insert" || ins.Author != "Alice" || ins.Date != "2026-01-15 10:30" ||
		!strings.Contains(ins.Text, "Inserted sentence by Alice.") {
		t.Errorf("insert span = %+v", ins)
	}
	if del.Action != "delete" || del.Author != "Bob" || del.Date != "2026-02-20 14:00" ||
		!strings.Contains(del.Text, "Deleted sentence by Bob.") {
		t.Errorf("delete span = %+v", del)
	}
	// Deleted text is skipped from the body blocks and recovered only in the
	// revision span.
	for _, b := range res.Blocks {
		if b.Text != "" && contains(b.Text, "Deleted sentence by Bob.") {
			t.Errorf("deleted text leaked into body blocks")
		}
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && strings.Contains(s, sub)
}
