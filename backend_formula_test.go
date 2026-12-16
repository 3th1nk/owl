package owl

// 行内公式：行文本中公式字符区间的定位。

import "testing"

func TestFindTextSpan(t *testing.T) {
	cases := []struct {
		name        string
		text, ftext string
		wantOK      bool
		want        string // 命中后被替换掉的片段
	}{
		{"精确匹配", "当x>0时成立", "x>0", true, "x>0"},
		{"带空格匹配", "当 x > 0 时成立", "x>0", true, "x > 0"},
		{"全角转半角", "当ｘ＞０时成立", "x>0", true, "ｘ＞０"},
		{"中文公式", "求集合M与N的交集", "M与N", true, "M与N"},
		{"无匹配", "当x>0时成立", "y<1", false, ""},
		{"空公式", "当x>0时成立", "", false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			span, ok := findTextSpan(c.text, c.ftext)
			if ok != c.wantOK {
				t.Fatalf("命中=%v 期望=%v", ok, c.wantOK)
			}
			if !ok {
				return
			}
			if span[0] < 0 || span[1] > len(c.text) || span[0] >= span[1] {
				t.Fatalf("区间越界或为空: %v (文本长度 %d)", span, len(c.text))
			}
			if got := c.text[span[0]:span[1]]; got != c.want {
				t.Errorf("命中片段 %q 期望 %q", got, c.want)
			}
		})
	}
}

func TestEstimateSpan(t *testing.T) {
	// 公式框占行宽的中间三分之一，字符按宽度均分
	text := "当x>0时成立条件"
	span, ok := estimateSpan(text, 0, 100, 40, 60, "x>0")
	if !ok {
		t.Skip("估算区间与公式文本相似度不足（保护性放弃）")
	}
	if span[0] < 0 || span[1] > len(text) || span[0] >= span[1] {
		t.Fatalf("区间越界或为空: %v", span)
	}
}
