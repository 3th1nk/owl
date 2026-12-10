package assemble

import "testing"

func lineAt(y, size float64, pageH float64, text string, page int) Line {
	return Line{Text: text, Y: y, Size: size, Page: page, PageWidth: 612, PageHeight: pageH, X0: 72, X1: 72 + float64(len(text))*size*0.5}
}

func TestEdgeZoneAndRepeat(t *testing.T) {
	// 3 页：页 1/2 顶部重复 "Company Report"，页 3 顶部独立文本。
	pages := [][]Line{
		{lineAt(760, 8, 792, "Company Report", 1), lineAt(650, 12, 792, "Body text one here", 1), lineAt(40, 10, 792, "1", 1)},
		{lineAt(760, 8, 792, "Company Report", 2), lineAt(650, 12, 792, "Body text two here", 2), lineAt(40, 10, 792, "2", 2)},
		{lineAt(760, 8, 792, "Unique top line", 3), lineAt(650, 12, 792, "Body text three", 3), lineAt(40, 10, 792, "3", 3)},
	}
	out := Classify(pages)

	if out[0][0].Kind != KindHeader {
		t.Errorf("重复页眉应判 header, 得到 %v", out[0][0].Kind)
	}
	if out[2][0].Kind != KindBody {
		t.Errorf("非重复顶区行应保持 body, 得到 %v", out[2][0].Kind)
	}
	if out[0][2].Kind != KindFooter || out[1][2].Kind != KindFooter {
		t.Errorf("页码行应判 footer: %v %v", out[0][2].Kind, out[1][2].Kind)
	}
	if out[0][1].Kind != KindBody {
		t.Errorf("正文字应保持 body, 得到 %v", out[0][1].Kind)
	}
}

func TestTitleLevels(t *testing.T) {
	// 基准 12：标题 24（一档）与 16（二档），正文 12。
	pages := [][]Line{
		{
			lineAt(700, 24, 792, "Annual Report", 1),
			lineAt(650, 12, 792, "The quick brown fox jumps over the lazy dog", 1),
		},
		{
			lineAt(700, 16, 792, "Chapter Two", 2),
			lineAt(650, 12, 792, "Body paragraph follows right here now", 2),
		},
	}
	out := Classify(pages)
	if out[0][0].Kind != KindTitle || !out[0][0].DocTitle || out[0][0].Level != 1 {
		t.Errorf("最高档应为文档标题: %+v", out[0][0])
	}
	if out[1][0].Kind != KindTitle || out[1][0].DocTitle || out[1][0].Level != 2 {
		t.Errorf("次档应为二级标题: %+v", out[1][0])
	}
	if out[0][1].Kind != KindBody {
		t.Errorf("基准字号行应为正文: %+v", out[0][1])
	}
}

func TestListDetection(t *testing.T) {
	pages := [][]Line{
		{
			lineAt(650, 12, 792, "• Bullet item text here", 1),
			lineAt(630, 12, 792, "1. Numbered item text", 1),
			lineAt(610, 12, 792, "一、中文序号项目", 1),
			lineAt(590, 12, 792, "Plain paragraph without marker", 1),
		},
	}
	out := Classify(pages)
	want := []bool{true, true, true, false}
	for i, w := range want {
		if out[0][i].List != w {
			t.Errorf("行 %d List = %v, 期望 %v", i, out[0][i].List, w)
		}
	}
	if out[0][0].ListText != "Bullet item text here" {
		t.Errorf("符号剥离 = %q", out[0][0].ListText)
	}
	if out[0][1].ListText != "Numbered item text" {
		t.Errorf("编号剥离 = %q", out[0][1].ListText)
	}
	if out[0][2].ListText != "中文序号项目" {
		t.Errorf("中文序号剥离 = %q", out[0][2].ListText)
	}
}

func TestBaseFontSizeMode(t *testing.T) {
	pages := [][]Line{
		{lineAt(650, 12, 792, "Body line number one", 1), lineAt(620, 12, 792, "Body line number two", 1)},
		{lineAt(650, 12, 792, "Body line number three", 2), lineAt(620, 24, 792, "Big Title Here", 2)},
	}
	if got := BaseFontSize(pages); got != 12 {
		t.Errorf("基准字号 = %v, 期望 12（众数）", got)
	}
}
