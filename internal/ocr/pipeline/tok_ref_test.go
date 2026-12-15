// BPE 解码对拍(参照由 tokenizers 库生成,case JSON: ids[] + text)。
package pipeline

import (
	"encoding/json"
	"os"
	"testing"
)

func TestFormulaTokenizerReference(t *testing.T) {
	dir := os.Getenv("OWL_TOK_REF")
	tokDir := os.Getenv("OWL_TOK_DIR")
	if dir == "" || tokDir == "" {
		t.Skip("未设 OWL_TOK_REF/OWL_TOK_DIR")
	}
	tk, err := LoadFormulaTokenizer(tokDir)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(dir + "/cases.json")
	if err != nil {
		t.Skipf("无参照: %v", err)
	}
	var cases []struct {
		IDs  []int  `json:"ids"`
		Text string `json:"text"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for i, c := range cases {
		got := tk.Decode(c.IDs)
		if got != c.Text {
			t.Errorf("case %d(%s) 不一致:\n got %q\nwant %q", i, c.Kind, got, c.Text)
		}
	}
}
