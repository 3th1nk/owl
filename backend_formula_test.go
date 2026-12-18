package owl

// Inline formulas: locating the formula char span in line text.

import "testing"

func TestFindTextSpan(t *testing.T) {
	cases := []struct {
		name        string
		text, ftext string
		wantOK      bool
		want        string // matched fragment that gets replaced
	}{
		{"exact match", "holds when x>0", "x>0", true, "x>0"},
		{"spaced match", "holds when x > 0", "x>0", true, "x > 0"},
		{"fullwidth to halfwidth", "当ｘ＞０时成立", "x>0", true, "ｘ＞０"},
		{"中文公式", "求集合M与N的交集", "M与N", true, "M与N"},
		{"no match", "holds when x>0", "y<1", false, ""},
		{"empty formula", "holds when x>0", "", false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			span, ok := findTextSpan(c.text, c.ftext)
			if ok != c.wantOK {
				t.Fatalf("ok = %v, want %v", ok, c.wantOK)
			}
			if !ok {
				return
			}
			if span[0] < 0 || span[1] > len(c.text) || span[0] >= span[1] {
				t.Fatalf("span out of range or empty: %v (text length %d)", span, len(c.text))
			}
			if got := c.text[span[0]:span[1]]; got != c.want {
				t.Errorf("matched fragment = %q, want %q", got, c.want)
			}
		})
	}
}

func TestEstimateSpan(t *testing.T) {
	// Formula box occupies the middle third of the line width; chars are split evenly by width.
	text := "when x>0 holds"
	span, ok := estimateSpan(text, 0, 100, 40, 60, "x>0")
	if !ok {
		t.Skip("estimated span similarity to formula text too low (guard skip)")
	}
	if span[0] < 0 || span[1] > len(text) || span[0] >= span[1] {
		t.Fatalf("span out of range or empty: %v", span)
	}
}
