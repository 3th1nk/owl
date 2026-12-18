package xlsx

import "testing"

func TestRenderNumber(t *testing.T) {
	cases := []struct {
		id     int
		code   string
		v      float64
		date04 bool
		want   string
		ok     bool
	}{
		{9, "", 0.5, false, "50%", true},              // built-in percent
		{7, "", 1234.5, false, "$1,234.50", true},     // built-in currency (two decimals)
		{0, "", 12.5, false, "", false},               // General returned to caller
		{14, "", 36526, false, "2000-01-01", true},    // date
		{164, `0.00%`, 0.1234, false, "12.34%", true}, // custom format code
	}
	for _, c := range cases {
		got, ok := RenderNumber(c.id, c.code, c.v, c.date04)
		if ok != c.ok || got != c.want {
			t.Errorf("RenderNumber(%d,%q,%v) = (%q,%v), want (%q,%v)", c.id, c.code, c.v, got, ok, c.want, c.ok)
		}
	}
}
