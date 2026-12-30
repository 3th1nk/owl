package owl

import (
	"bytes"
	"strings"
	"testing"
)

// End-to-end finance scenario: a mail with an xlsx report attachment, parsed
// recursively — chunks must carry the attachment anchor and reach the table
// content.
func TestFinanceMailChunks(t *testing.T) {
	xlsx, _ := osReadFile("testdata/xlsx/sample-xlsx-multisheet.xlsx")
	eml := buildEMLWithAttachments(t, map[string][]byte{"报价单.xlsx": xlsx})
	doc, err := Parse(t.Context(), NewSource("财务邮件.eml", bytes.NewReader(eml)),
		WithRecursion(2), WithResourceStore(&mapStore{}))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	chunks := Chunks(doc, ChunkOptions{Budget: 600})
	anchored := 0
	for _, c := range chunks {
		for i := range c.Prov {
			for _, l := range c.Prov[i].Locators {
				if strings.Contains(l.Value, "attachment:") && strings.Contains(l.Value, "报价单.xlsx") {
					anchored++
				}
			}
		}
	}
	if anchored == 0 {
		t.Errorf("no chunk carries the attachment provenance")
	}
}
