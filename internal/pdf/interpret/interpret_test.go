package interpret

import (
	"testing"

	"github.com/3th1nk/owl/internal/pdf/font"
)

// tounicode：字节码 → 中文。
const testCMap = `beginbfchar
<4142> <4E2D>
<4243> <6587>
endbfchar`

func testFont(name string) *font.Font {
	if name == "F1" {
		return font.FromDict("Type0", "", []byte(testCMap))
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
	if len(in.Glyphs()) != 1 {
		t.Fatalf("字符事实数 = %d", len(in.Glyphs()))
	}
	// TJ 数组内的字符串拼接解码。
	if got := in.Glyphs()[0].Text; got != "中中文" {
		t.Errorf("TJ 拼接 = %q, 期望 中中文", got)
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
