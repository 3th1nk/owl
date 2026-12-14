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

func TestOrderColumns(t *testing.T) {
	// 两栏：左栏 x 100–250、右栏 x 350–500，各 3 行（y 交错）。
	mk := func(x0, y float64, text string) Line {
		return Line{Text: text, X0: x0, X1: x0 + 120, Y: y, Size: 12, Page: 1, PageWidth: 612, PageHeight: 792}
	}
	lines := []Line{
		mk(100, 700, "left-a"),
		mk(350, 690, "right-a"),
		mk(100, 660, "left-b"),
		mk(350, 650, "right-b"),
		mk(100, 620, "left-c"),
		mk(350, 610, "right-c"),
	}
	out := OrderColumns(lines, 612)
	// 栏序重排后：左栏三行在前，右栏三行在后。
	if len(out) != 6 {
		t.Fatalf("行数 = %d", len(out))
	}
	for i, want := range []string{"left-a", "left-b", "left-c", "right-a", "right-b", "right-c"} {
		if out[i].Text != want {
			t.Errorf("行 %d = %q, 期望 %q", i, out[i].Text, want)
		}
	}
}

func TestOrderColumnsSingleColumn(t *testing.T) {
	// 无空白带的单栏布局：应原样返回（不重排）。
	mk := func(x0, y float64, text string) Line {
		return Line{Text: text, X0: x0, X1: x0 + 200, Y: y, Size: 12, Page: 1, PageWidth: 612, PageHeight: 792}
	}
	lines := []Line{
		mk(72, 700, "full-width-a"),
		mk(72, 660, "full-width-b"),
		mk(72, 620, "full-width-c"),
	}
	out := OrderColumns(lines, 612)
	if len(out) != 3 || out[0].Text != "full-width-a" {
		t.Errorf("单栏布局不应重排")
	}
}

func TestDisplayMathExcludedFromTitles(t *testing.T) {
	pages := [][]Line{
		{
			lineAt(695, 20, 792, "—————", 1),                          // 纯装饰符号，不得抢占 DocTitle
			lineAt(680, 18, 792, "f(x) = ∑ a_i x^i (1.2)", 1),         // display math 带公式尾号
			lineAt(665, 18, 792, "∀x ∈ R, g(x) ≥ 0", 1),               // 纯公式行
			lineAt(650, 18, 792, "On α-Convex Functions", 1),          // 含希腊字母的真实标题
			lineAt(630, 14, 792, "2.1 Properties of L_p = Spaces", 1), // 显式编号标题豁免
			lineAt(610, 14, 792, "C++ 内存模型", 1),                       // 普通中英文标题
			lineAt(580, 10, 792, "Body text establishing base font size here.", 1),
			lineAt(560, 10, 792, "Second body line establishing base font size.", 1),
			lineAt(540, 10, 792, "Third body line establishing base font size.", 1),
			lineAt(520, 10, 792, "Fourth body line establishing base font size.", 1),
		},
	}
	out := Classify(pages)
	if out[0][0].Kind == KindTitle {
		t.Errorf("纯符号行不应判为标题: %+v", out[0][0])
	}
	if out[0][1].Kind == KindTitle {
		t.Errorf("带公式尾号的等式行不应判为标题: %+v", out[0][1])
	}
	if out[0][2].Kind == KindTitle {
		t.Errorf("纯公式行不应判为标题: %+v", out[0][2])
	}
	if out[0][3].Kind != KindTitle || !out[0][3].DocTitle {
		t.Errorf("真实标题应获判 DocTitle: %+v", out[0][3])
	}
	if out[0][4].Kind != KindTitle || out[0][4].Level != 2 {
		t.Errorf("显式编号标题应保留为 2 级标题: %+v", out[0][4])
	}
	if out[0][5].Kind != KindTitle {
		t.Errorf("含 C++ 的常规标题应保留: %+v", out[0][5])
	}
}

func TestOrderColumnsFourColsAndNested(t *testing.T) {
	// 4 栏布局：页宽 1000，栏间隔 ≥ 80（8%），每栏 3 行（y 交错）。
	mk := func(x0, x1, y float64, text string) Line {
		return Line{Text: text, X0: x0, X1: x1, Y: y, Size: 10, Page: 1, PageWidth: 1000, PageHeight: 800}
	}
	var lines []Line
	xs := [][2]float64{{20, 150}, {260, 390}, {500, 630}, {740, 870}}
	names := []string{"c1", "c2", "c3", "c4"}
	for r := 0; r < 3; r++ {
		y := 700.0 - float64(r)*20
		for ci, x := range xs {
			lines = append(lines, mk(x[0], x[1], y, names[ci]+"-"+string(rune('a'+r))))
		}
	}
	out := OrderColumns(lines, 1000)
	want := []string{
		"c1-a", "c1-b", "c1-c",
		"c2-a", "c2-b", "c2-c",
		"c3-a", "c3-b", "c3-c",
		"c4-a", "c4-b", "c4-c",
	}
	if len(out) != len(want) {
		t.Fatalf("行数 = %d, 期望 %d", len(out), len(want))
	}
	for i, w := range want {
		if out[i].Text != w {
			t.Errorf("4 栏重排[%d] = %q, 期望 %q", i, out[i].Text, w)
		}
	}
}
