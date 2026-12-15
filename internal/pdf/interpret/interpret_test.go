package interpret

import (
	"context"
	"strings"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/font"
	"github.com/3th1nk/owl/internal/pdf/syntax"
)

// tounicode：字节码 → 中文。
const testCMap = `beginbfchar
<4142> <4E2D>
<4243> <6587>
endbfchar`

func testFont(name string) *font.Font {
	if name == "F1" {
		// CID 0x4142→宽 500、0x4243→宽 600，供前进测试断言。
		widths := font.ParseCIDWidths(1000, []font.WidthEntry{
			{First: 0x4142, Last: 0x4142, Single: 500},
			{First: 0x4243, Last: 0x4243, Single: 600},
		})
		return font.FromDict("Type0", "", nil, widths, []byte(testCMap), nil)
	}
	return nil
}

func TestTdTjText(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, testFont, 1000)
	content := "BT /F1 12 Tf 100 700 Td <41424243> Tj ET"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 1 {
		t.Fatalf("字符事实数 = %d, 期望 1", len(glyphs))
	}
	g := glyphs[0]
	if g.Text != "中文" || g.X != 100 || g.Y != 700 {
		t.Errorf("字符事实不符: %+v", g)
	}
	if g.Size != 12 {
		t.Errorf("字号 = %v, 期望 12", g.Size)
	}
	if g.FontRef != "F1" {
		t.Errorf("字体名 = %q", g.FontRef)
	}
}

func TestTJArray(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, testFont, 1000)
	content := "BT /F1 10 Tf 0 0 Td [<4142> -100 <41424243>] TJ ET"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 2 {
		t.Fatalf("字符事实数 = %d, 期望 2（TJ 逐段）", len(glyphs))
	}
	if glyphs[0].Text != "中" || glyphs[1].Text != "中文" {
		t.Errorf("TJ 段文本不符: %q %q", glyphs[0].Text, glyphs[1].Text)
	}
	// 第一段一个 CID：500/1000 × 10pt = 5pt。
	if got := glyphs[0].X1 - glyphs[0].X; got < 4.99 || got > 5.01 {
		t.Errorf("宽度推进不符: %v, 期望 5pt", got)
	}
	// -100 的 TJ 位移：100/1000 × 10pt = 1pt 正向间隔。
	if got := glyphs[1].X - glyphs[0].X1; got < 0.99 || got > 1.01 {
		t.Errorf("TJ 位移 = %v, 期望 1pt（两段间隔）", got)
	}
}

func TestLineBreakWithQuote(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, testFont, 1000)
	content := "BT /F1 10 Tf 20 30 Td 15 TL <4142> Tj ' <4243> Tj ET"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 2 {
		t.Fatalf("字符事实数 = %d, 期望 2", len(glyphs))
	}
	// ' 使 Tm 下移一行（-TL = -15）。
	if glyphs[0].Y != 30 || glyphs[1].Y != 15 {
		t.Errorf("行距不符: %v %v", glyphs[0].Y, glyphs[1].Y)
	}
}

func TestGraphicsStateStack(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, testFont, 1000)
	content := "q 2 0 0 2 0 0 cm BT /F1 5 Tf 10 10 Td <41424243> Tj ET Q BT /F1 5 Tf 10 10 Td <41424243> Tj ET"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 2 {
		t.Fatalf("字符事实数 = %d", len(glyphs))
	}
	// cm 放大两倍后坐标翻倍；Q 恢复后坐标不变。
	if glyphs[0].X != 20 || glyphs[1].X != 10 {
		t.Errorf("变换坐标不符: %v %v", glyphs[0].X, glyphs[1].X)
	}
}

func TestPathStrokeCollect(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	// 直线段描边 + 矩形描边。
	content := "100 500 m 300 500 l S\n" +
		"100 400 200 20 re S\n" +
		"50 50 m 60 60 l n\n" // n 不产生线段
	in.Run([]byte(content), nil)
	segs := in.Paths()
	if len(segs) != 5 { // 1 条直线 + 矩形 4 边
		t.Fatalf("线段数 = %d, 期望 5", len(segs))
	}
	if segs[0].X0 != 100 || segs[0].Y0 != 500 || segs[0].X1 != 300 || segs[0].Y1 != 500 {
		t.Errorf("直线段不符: %+v", segs[0])
	}
	// 细长填充矩形也产生线段。
	in2 := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in2.Run([]byte("100 200 200 2 re f\n"), nil)
	if len(in2.Paths()) != 4 {
		t.Errorf("细长填充矩形应产生 4 边, 得到 %d", len(in2.Paths()))
	}
	// 厚填充矩形不产生线段（背景块）。
	in3 := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in3.Run([]byte("100 200 200 100 re f\n"), nil)
	if len(in3.Paths()) != 0 {
		t.Errorf("厚填充矩形不应产生线段, 得到 %d", len(in3.Paths()))
	}
}

func TestPathCTMTransform(t *testing.T) {
	in := New([6]float64{2, 0, 0, 2, 10, 10}, nil, 100)
	in.Run([]byte("100 100 m 200 100 l S\n"), nil)
	segs := in.Paths()
	if len(segs) != 1 {
		t.Fatalf("线段数 = %d", len(segs))
	}
	// CTM 平移缩放：(100,100)→(210,210)、(200,100)→(410,210)。
	if segs[0].X0 != 210 || segs[0].Y0 != 210 || segs[0].X1 != 410 {
		t.Errorf("CTM 变换不符: %+v", segs[0])
	}
}

func TestFormXObjectRecursion(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, testFont, 1000)
	// 表单字体：WinAnsi 直映。
	localFonts := func(name string) *font.Font {
		if name == "Fx1" {
			return &font.Font{Kind: font.KindSimple, Encoding: "WinAnsiEncoding"}
		}
		return nil
	}
	// Form 内容：局部字体在 (50, 80) 画 "FORM"；/Matrix 平移 (10, 5)。
	in.forms = func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		if name == "Form1" {
			return []byte("BT /Fx1 8 Tf 50 80 Td (FORM) Tj ET"), [6]float64{1, 0, 0, 1, 10, 5}, localFonts, nil, nil, "Form1", true
		}
		return nil, [6]float64{}, nil, nil, nil, nil, false
	}
	// 页面流引用 Form；缺失引用 (Missing) 跳过。
	in.Run([]byte("BT /F1 10 Tf 0 0 Td <41424243> Tj ET /Form1 Do /Missing Do ET"), nil)

	glyphs := in.Glyphs()
	if len(glyphs) != 2 {
		t.Fatalf("字符事实数 = %d, 期望 2（页面 + Form）", len(glyphs))
	}
	form := glyphs[1]
	if form.Text != "FORM" {
		t.Errorf("Form 文本不符: %+v", form)
	}
	// Form 坐标 = 局部 (50,80) + /Matrix (10,5)。
	if form.X != 60 || form.Y != 85 {
		t.Errorf("Form 坐标不符: %v %v, 期望 60 85", form.X, form.Y)
	}
}

func TestNilFontResolver(t *testing.T) {
	// 页资源缺失时 New(nil)：解码走 Latin-1 回退而非调用 nil 函数 panic。
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.Run([]byte("BT /F1 12 Tf 72 700 Td (Hi) Tj ET"), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 1 || glyphs[0].Text != "Hi" {
		t.Errorf("nil 字体解析器解码不符: %+v", glyphs)
	}
}

func TestRunOrphanDelimiter(t *testing.T) {
	// 孤立 `]` 在算子位（isRegularContent 排除）：曾经零推进死循环，
	// 现在强制推进跑完。
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.Run([]byte("BT 1 0 0 1 0 0 Tm ]] ]] (Hi) Tj ET"), nil)
	if len(in.Glyphs()) != 1 || in.Glyphs()[0].Text != "Hi" {
		t.Errorf("孤立 ] 后解码不符: %+v", in.Glyphs())
	}
}

func TestParseOperandStrayDelimiter(t *testing.T) {
	// 数组内孤立 `)`：parseOperand 空 token 曾不推进，数组循环原地
	// 打转（全量语料 images_1bit_grayscale 的挂死根因）。
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.Run([]byte("BT [ 1 2 ) 3 ] TJ ET"), nil)
}

func TestFormCycle(t *testing.T) {
	// Form 环引用 A→B→A：深度限不限度广度，曾经指数展开事实挂死；
	// activeForms 环剪枝后有界终止。
	forms := func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		switch name {
		case "A":
			return []byte("/B Do"), [6]float64{1, 0, 0, 1, 0, 0}, nil, nil, nil, "A", true
		case "B":
			return []byte("/A Do (X) Tj"), [6]float64{1, 0, 0, 1, 0, 0}, nil, nil, nil, "B", true
		}
		return nil, [6]float64{}, nil, nil, nil, nil, false
	}
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.SetForms(forms)
	in.Run([]byte("/A Do"), nil)
	// A→B 处 A 被剪枝，B 的 Tj 输出一次。
	if len(in.Glyphs()) != 1 || in.Glyphs()[0].Text != "X" {
		t.Errorf("Form 环剪枝后输出不符: %+v", in.Glyphs())
	}
}

func TestRunContextCancel(t *testing.T) {
	// ctx 取消：Run 提前退出并记录原因，已收集 Glyph 保留。
	ctx, cancel := context.WithCancel(context.Background())
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.SetContext(ctx)
	in.Run([]byte("(A) Tj"), nil)
	cancel()
	in.Run([]byte("(B) Tj"), nil)
	if in.Err() == nil {
		t.Fatal("取消后 Run 应记录中断原因")
	}
	if len(in.Glyphs()) != 1 || in.Glyphs()[0].Text != "A" {
		t.Errorf("取消前 Glyph 应保留: %+v", in.Glyphs())
	}
}

func TestNestedSameNameForms(t *testing.T) {
	// 同名不同对象的 Form 嵌套链（Acrobat FillSign 的 Fm0 三层同名
	// 链，issue19484_1）：判环按对象身份，链应完整下钻；同名同一
	// 对象再入才是环。
	fonts := func(name string) *font.Font {
		if name == "Fx1" {
			return &font.Font{Kind: font.KindSimple, Encoding: "WinAnsiEncoding"}
		}
		return nil
	}
	leaf := func(string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		return []byte("BT /Fx1 8 Tf (DEEP) Tj ET"), [6]float64{1, 0, 0, 1, 0, 0}, fonts, nil, nil, "leaf", true
	}
	mid := func(string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		return []byte("/Fm0 Do"), [6]float64{1, 0, 0, 1, 0, 0}, fonts, leaf, nil, "mid", true
	}
	top := func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		if name == "Fm0" {
			return []byte("/Fm0 Do"), [6]float64{1, 0, 0, 1, 0, 0}, fonts, mid, nil, "top", true
		}
		return nil, [6]float64{}, nil, nil, nil, nil, false
	}
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.SetForms(top)
	in.Run([]byte("/Fm0 Do"), nil)
	glyphs := in.Glyphs()
	var b []byte
	for _, g := range glyphs {
		b = append(b, g.Text...)
	}
	// top/mid 只做 /Fm0 Do 下钻，文本在 leaf 层：应输出一次 DEEP。
	if len(glyphs) != 1 || string(b) != "DEEP" {
		t.Fatalf("同名嵌套链应下钻到 leaf 画 DEEP: %q (%d 段)", string(b), len(glyphs))
	}
}

func TestFormSameObjectReentry(t *testing.T) {
	// 同一 Form 对象自引用（真环）：按身份剪枝，有界终止。
	fonts := func(name string) *font.Font {
		if name == "Fx1" {
			return &font.Font{Kind: font.KindSimple, Encoding: "WinAnsiEncoding"}
		}
		return nil
	}
	var self FormProvider
	self = func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		return []byte("(X) Tj /Fm0 Do"), [6]float64{1, 0, 0, 1, 0, 0}, fonts, self, nil, "self", true
	}
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetForms(func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		return self(name)
	})
	in.Run([]byte("/Fm0 Do"), nil)
	// maxOut=100 截断：环被身份剪枝后实际只输出一次 X，其余由
	// 深度限制兜底；断言有输出且远小于上限即有界。
	if n := len(in.Glyphs()); n == 0 || n > 100 {
		t.Fatalf("同对象再入应有界终止: %d 字符", n)
	}
}

// TestMarkedContentMCID 标注内容追踪：内联属性字典的 MCID 戳进字符
// 事实（Tagged PDF 结构树的内容定位键）；未标记内容为 -1。
func TestMarkedContentMCID(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetStructParents(func(id any) int { return 7 })
	in.SetIdentity("page")
	content := "/Span<</MCID 0>>BDC (Head) Tj EMC\n" +
		"(body) Tj\n" +
		"/P<</MCID 1>>BDC (tail) Tj EMC"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 3 {
		t.Fatalf("字符事实数 = %d, 期望 3", len(glyphs))
	}
	want := []struct {
		text string
		sP   int
		mcid int
	}{{"Head", 7, 0}, {"body", 7, -1}, {"tail", 7, 1}}
	for i, w := range want {
		if glyphs[i].Text != w.text || glyphs[i].SP != w.sP || glyphs[i].MCID != w.mcid {
			t.Errorf("glyph[%d] = %q SP=%d MCID=%d, 期望 %q SP=%d MCID=%d",
				i, glyphs[i].Text, glyphs[i].SP, glyphs[i].MCID, w.text, w.sP, w.mcid)
		}
	}
}

// TestMarkedContentNesting 嵌套标注内容：无 MCID 的内层样式标签
// （Span）不遮蔽外层内容项的 MCID；EMC 逐层恢复。
func TestMarkedContentNesting(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetStructParents(func(any) int { return 0 })
	in.SetIdentity("page")
	content := "/P<</MCID 3>>BDC (a) Tj /Span<</Language/en-US>>BDC (b) Tj EMC (c) Tj EMC (d) Tj"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 4 {
		t.Fatalf("字符事实数 = %d, 期望 4", len(glyphs))
	}
	want := []int{3, 3, 3, -1}
	for i, mcid := range want {
		if glyphs[i].MCID != mcid {
			t.Errorf("glyph[%d] MCID = %d, 期望 %d", i, glyphs[i].MCID, mcid)
		}
	}
}

// TestMarkedContentProperties DP 与带名 BDC：属性经 /Properties 资源
// 解析（当前流身份参与）。
func TestMarkedContentProperties(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetStructParents(func(any) int { return 5 })
	in.SetProperties(func(id any, name string) *syntax.Dict {
		if name != "mc3" {
			return nil
		}
		d := syntax.NewDict()
		d.Set("MCID", syntax.Int(3))
		return d
	})
	in.SetIdentity("page")
	content := "/P /mc3 DP (x) Tj EMC /Span /mc3 BDC (y) Tj EMC"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 2 || glyphs[0].MCID != 3 || glyphs[1].MCID != 3 {
		for i, g := range glyphs {
			t.Logf("glyph[%d] %q MCID=%d", i, g.Text, g.MCID)
		}
		t.Fatalf("属性字典资源解析未生效: %d 个字符事实", len(glyphs))
	}
}

// TestMarkedContentFormBoundary Form XObject 边界：SP 换装为 Form 自己
// 的 /StructParents、MCID 序列不跨流；退出恢复页面状态。
func TestMarkedContentFormBoundary(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetStructParents(func(id any) int {
		if id == "form" {
			return 9
		}
		return 1
	})
	in.SetIdentity("page")
	in.SetForms(func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		return []byte("/P<</MCID 4>>BDC (in) Tj EMC"), [6]float64{1, 0, 0, 1, 0, 0}, nil, nil, nil, "form", true
	})
	content := "/P<</MCID 0>>BDC (out) Tj /Fm0 Do (after) Tj EMC"
	in.Run([]byte(content), nil)
	glyphs := in.Glyphs()
	if len(glyphs) != 3 {
		t.Fatalf("字符事实数 = %d, 期望 3", len(glyphs))
	}
	if glyphs[0].SP != 1 || glyphs[0].MCID != 0 {
		t.Errorf("页面字形 SP/MCID = %d/%d, 期望 1/0", glyphs[0].SP, glyphs[0].MCID)
	}
	if glyphs[1].SP != 9 || glyphs[1].MCID != 4 {
		t.Errorf("Form 字形 SP/MCID = %d/%d, 期望 9/4", glyphs[1].SP, glyphs[1].MCID)
	}
	if glyphs[2].SP != 1 || glyphs[2].MCID != 0 {
		t.Errorf("Form 退出后 SP/MCID = %d/%d, 期望 1/0", glyphs[2].SP, glyphs[2].MCID)
	}
}

// TestMarkedContentActualText MC 层 /ActualText（14.11.2.2）：BDC 序列
// 内字形文本被声明文本替换（首字形承载、其余清空、几何保留）；
// 无 MCID 的 Span 也生效；EMC 后恢复字形事实；嵌套取最内层。
func TestMarkedContentActualText(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	// 排版断词软连字符场景：空格字形被 /Span ActualText 声明为 U+00AD。
	content := "[(M)(i)(t)]TJ " +
		"/Span<</ActualText<feff00ad>>> BDC ( ) Tj EMC " +
		"(arbei)Tj " +
		"/Span<</ActualText<feff00ad>>> BDC ( ) Tj EMC " +
		"(t)Tj"
	in.Run([]byte(content), nil)
	gs := in.Glyphs()
	var got strings.Builder
	for _, g := range gs {
		got.WriteString(g.Text)
	}
	if got.String() != "Mit\u00adarbei\u00adt" {
		t.Errorf("ActualText 替换 = %q, 期望 %q", got.String(), "Mit\u00adarbei\u00adt")
	}
	// 几何保留：替换字形的 X1 推进与原字形一致（这里逐字形 Tj 无法直接
	// 对拍推进量，锁 X 递增即可）。
	for i := 1; i < len(gs); i++ {
		if gs[i].X < gs[i-1].X {
			t.Errorf("字形 X 非递增: glyphs[%d].X=%v < glyphs[%d].X=%v", i, gs[i].X, i-1, gs[i-1].X)
		}
	}
}

// TestMarkedContentActualTextNestedAndBMC 嵌套 /ActualText 外层优先替换
// 整个子树（ISO 32000-1 §14.9.4），且内层 BMC/EMC 配对不提前弹出外层状态。
func TestMarkedContentActualTextNestedAndBMC(t *testing.T) {
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 100)
	in.SetStructParents(func(any) int { return 1 })
	in.SetIdentity("page")
	content := "/Span<</MCID 7 /ActualText (OUTER)>> BDC " +
		"(a) Tj " +
		"/Span<</ActualText (INNER)>> BDC (b) Tj EMC " +
		"/Artifact BMC (c) Tj EMC " +
		"(d) Tj " +
		"EMC " +
		"(tail) Tj"
	in.Run([]byte(content), nil)
	gs := in.Glyphs()
	var got strings.Builder
	for _, g := range gs {
		got.WriteString(g.Text)
	}
	if got.String() != "OUTERtail" {
		t.Errorf("嵌套 ActualText + BMC = %q, 期望 %q", got.String(), "OUTERtail")
	}
	// (d) 仍在外层 BDC 内（未被 /Artifact BMC 的 EMC 提前弹出），MCID 应为 7；
	// (tail) 在外层 EMC 之后，MCID 应恢复 -1。
	if len(gs) != 5 || gs[3].MCID != 7 || gs[4].MCID != -1 {
		t.Errorf("BMC 配对后 MCID 状态不符: %+v", gs)
	}
}

// TestFormImagePlacement 图像放置回调的名字解析随 Form 换装：页面级
// 图像走页面 XObject 字典，Form 内图像走 Form 自己的资源字典
// （tracemonkey 类全图在 Form 内的版面，页面级解析不到即漏提）。
func TestFormImagePlacement(t *testing.T) {
	forms := func(name string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
		if name == "Fm0" {
			child := func(string) ([]byte, [6]float64, FontProvider, FormProvider, func(string) (syntax.Ref, bool), any, bool) {
				return nil, [6]float64{}, nil, nil, nil, nil, false
			}
			xo := func(n string) (syntax.Ref, bool) {
				if n == "ImForm" {
					return syntax.Ref{Num: 2}, true
				}
				return syntax.Ref{}, false
			}
			return []byte("/ImForm Do"), [6]float64{1, 0, 0, 1, 0, 0}, nil, child, xo, "Fm0", true
		}
		return nil, [6]float64{}, nil, nil, nil, nil, false
	}
	in := New([6]float64{1, 0, 0, 1, 0, 0}, nil, 1000)
	in.SetForms(forms)
	in.SetXObjectRefs(func(n string) (syntax.Ref, bool) {
		if n == "ImPage" {
			return syntax.Ref{Num: 1}, true
		}
		return syntax.Ref{}, false
	})
	var got []string
	in.SetImagePlacement(func(name string, _ [4]float64, ref syntax.Ref) {
		got = append(got, name, string(rune('0'+ref.Num)))
	})
	in.Run([]byte("/ImPage Do q 1 0 0 1 10 0 cm /Fm0 Do Q"), nil)
	// 两个都回调：页面级 ImPage→对象 1，Form 内 ImForm→对象 2。
	if len(got) != 4 || got[0] != "ImPage" || got[1] != "1" || got[2] != "ImForm" || got[3] != "2" {
		t.Fatalf("图像回调与对象号不符: %v", got)
	}
}
