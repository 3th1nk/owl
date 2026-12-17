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
		{9, "", 0.5, false, "50%", true},              // 内置百分比
		{7, "", 1234.5, false, "$1,234.50", true},     // 内置货币（两位小数）
		{0, "", 12.5, false, "", false},               // General 交回调用方
		{14, "", 36526, false, "2000-01-01", true},    // 日期
		{164, `0.00%`, 0.1234, false, "12.34%", true}, // 自定义格式码
	}
	for _, c := range cases {
		got, ok := RenderNumber(c.id, c.code, c.v, c.date04)
		if ok != c.ok || got != c.want {
			t.Errorf("RenderNumber(%d,%q,%v) = (%q,%v), 期望 (%q,%v)", c.id, c.code, c.v, got, ok, c.want, c.ok)
		}
	}
}
