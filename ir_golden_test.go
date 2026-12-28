package owl

// Wire-contract golden tests: the IR JSON and the content-list projection of
// the reference fixtures are locked byte for byte. Any change to the wire
// output fails these tests; intentional changes regenerate the goldens with
// UPDATE_GOLDEN=1 together with a schema-version review (see
// docs/ir-schema.md).

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

var goldenCases = []struct {
	fixture     string
	golden      string
	contentList bool
}{
	{"doc/sample-doc-revisions.doc", "ir-doc-revisions.json", false},
	{"eml/sample-attachments.eml", "ir-eml-attachments.json", false},
	{"docx/poi-table.docx", "content-list-poi-table.json", true},
}

func TestGoldenWire(t *testing.T) {
	for _, tc := range goldenCases {
		data, err := os.ReadFile(filepath.Join("testdata", tc.fixture))
		if err != nil {
			t.Fatalf("read fixture %s: %v", tc.fixture, err)
		}
		doc, err := Parse(t.Context(), NewSource(filepath.Base(tc.fixture), bytes.NewReader(data)))
		if err != nil {
			t.Fatalf("parse %s: %v", tc.fixture, err)
		}
		var out []byte
		if tc.contentList {
			out, err = ContentList(doc)
		} else {
			out, err = MarshalJSON(doc)
		}
		if err != nil {
			t.Fatalf("marshal %s: %v", tc.fixture, err)
		}
		golden := filepath.Join("testdata", "golden", tc.golden)
		if os.Getenv("UPDATE_GOLDEN") != "" {
			if err := os.WriteFile(golden, out, 0o644); err != nil {
				t.Fatalf("write golden %s: %v", golden, err)
			}
			continue
		}
		want, err := os.ReadFile(golden)
		if err != nil {
			t.Fatalf("read golden %s (regenerate with UPDATE_GOLDEN=1): %v", golden, err)
		}
		if !bytes.Equal(out, want) {
			t.Errorf("wire output for %s differs from golden %s", tc.fixture, tc.golden)
		}
	}
}
