package syntax

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzParse is the object-layer fuzz target (design chapter 12 requirement:
// native fuzzing at the object layer). Covers xref parsing/repair, object
// graph parsing, filter chains and standard encryption derivation. Seeds come
// from small testdata/pdf samples (checked-in samples are natural corpus).
func FuzzParse(f *testing.F) {
	seeds, _ := filepath.Glob("../../testdata/pdf/*.pdf")
	for _, p := range seeds {
		if data, err := os.ReadFile(p); err == nil && len(data) < 200<<10 {
			f.Add(data)
		}
	}
	f.Add([]byte("%PDF-1.4\n1 0 obj << /Type /Catalog >> endobj\ntrailer << /Root 1 0 R >>\n%%EOF"))
	f.Add([]byte("not a pdf"))

	f.Fuzz(func(t *testing.T, data []byte) {
		doc, err := Open(data, Limits{MaxObjects: 4096, MaxStream: 1 << 20, MaxDepth: 32, MaxTotalData: 8 << 20})
		if err != nil {
			return
		}
		// Trigger catalog/page tree/object parsing and stream reads.
		if root := doc.Root(); root != nil {
			_ = doc.Resolve(root.Get("Pages"))
		}
		for num := 1; num <= 32; num++ {
			if d := doc.DictNum(num); d != nil {
				_ = doc.Resolve(d.Get("Contents"))
			}
		}
	})
}
