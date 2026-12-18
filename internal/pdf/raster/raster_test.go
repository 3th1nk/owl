package raster

import (
	"bytes"
	"compress/zlib"
	"fmt"
	"testing"

	"github.com/3th1nk/owl/internal/pdf/syntax"
	"golang.org/x/image/font/gofont/goregular"
	"image"
	"image/color"
)

// buildPDF 由对象表构造最小 PDF 字节流：objs 的键为对象号，值为对象体
// （含 stream ... endstream 的完整文本）。
func buildPDF(objs map[int][]byte, root int) []byte {
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.7\n")
	maxNum := 0
	for n := range objs {
		if n > maxNum {
			maxNum = n
		}
	}
	offsets := make([]int, maxNum+1)
	for n := 1; n <= maxNum; n++ {
		body, ok := objs[n]
		if !ok {
			offsets[n] = -1
			continue
		}
		offsets[n] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n", n)
		buf.Write(body)
		buf.WriteString("\nendobj\n")
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n", maxNum+1)
	buf.WriteString("0000000000 65535 f \n")
	for n := 1; n <= maxNum; n++ {
		if offsets[n] < 0 {
			buf.WriteString("0000000000 00000 f \n")
		} else {
			fmt.Fprintf(&buf, "%010d 00000 n \n", offsets[n])
		}
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", maxNum+1, root, xref)
	return buf.Bytes()
}

func streamBody(dict string, data []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "<< %s /Length %d >>\nstream\n", dict, len(data))
	b.Write(data)
	b.WriteString("\nendstream")
	return b.Bytes()
}

// renderTestPDF 打开 PDF 并渲染第 1 页。
func renderTestPDF(t *testing.T, objs map[int][]byte, dpi float64) (*Page, *syntax.Document) {
	t.Helper()
	pdf, err := syntax.OpenWithContext(t.Context(), buildPDF(objs, 1), syntax.DefaultLimits(), "")
	if err != nil {
		t.Fatalf("打开 PDF: %v", err)
	}
	root := pdf.Root()
	pagesDict, _ := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
	pages := collectTestPages(pdf, pagesDict)
	if len(pages) == 0 {
		t.Fatalf("无页面")
	}
	pg, err := RenderPage(pdf, pages[0], Options{DPI: dpi, Context: t.Context()})
	if err != nil {
		t.Fatalf("RenderPage: %v", err)
	}
	return pg, pdf
}

func collectTestPages(pdf *syntax.Document, node *syntax.Dict) []*syntax.Dict {
	return collectTestPagesDepth(pdf, node, 0)
}

func collectTestPagesDepth(pdf *syntax.Document, node *syntax.Dict, depth int) []*syntax.Dict {
	if node == nil || depth > 32 {
		return nil
	}
	if nameOf(pdf.Resolve(node.Get("Type"))) == "Page" {
		return []*syntax.Dict{node}
	}
	var out []*syntax.Dict
	if kids, ok := pdf.Resolve(node.Get("Kids")).(syntax.Array); ok {
		for _, k := range kids {
			if kd, ok := pdf.Resolve(k).(*syntax.Dict); ok {
				if !kd.Has("MediaBox") && node.Has("MediaBox") {
					kd.Set("MediaBox", node.Get("MediaBox"))
				}
				out = append(out, collectTestPagesDepth(pdf, kd, depth+1)...)
			}
		}
	}
	return out
}

func px(pg *Page, x, y int) color.NRGBA {
	c := pg.Image.RGBAAt(x, y)
	return color.NRGBA{R: c.R, G: c.G, B: c.B, A: c.A}
}

func TestRenderFillStrokeEvenOdd(t *testing.T) {
	content := `1 0 0 rg
10 10 30 30 re f
0 0 1 RG 4 w
60 20 m 60 80 l S
0 1 0 rg 60 10 20 20 re 65 15 10 10 re f*
0 0 1 rg 60 50 20 20 re 65 55 10 10 re f
`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	// 红色矩形内部（PDF 10..40 → 像素 x 10..39，y 100-40..100-10）
	if c := px(pg, 20, 75); c.R != 255 || c.G != 0 || c.B != 0 {
		t.Fatalf("填充矩形像素不对: %+v", c)
	}
	if c := px(pg, 5, 5); c.R != 255 || c.G != 255 || c.B != 255 {
		t.Fatalf("空白像素应为白色: %+v", c)
	}
	// 蓝色竖线 x=60，线宽 4 → 像素中心 x≈60 应偏蓝
	c := px(pg, 60, 50)
	if c.B < 200 || c.R > 60 {
		t.Fatalf("描边像素应偏蓝: %+v", c)
	}
	// 偶奇填充：外绿框 (60..80,10..30) 内挖 (65..75,15..25)，孔中心 PDF(70,20) → 像素 (70,80) 应为白
	if c := px(pg, 70, 80); c.R < 240 || c.G < 240 || c.B < 240 {
		t.Fatalf("偶奇填充内孔应为空: %+v", c)
	}
	if c := px(pg, 61, 89); c.G < 200 || c.R > 60 {
		t.Fatalf("偶奇填充外环应为绿: %+v", c)
	}
	// 非零填充：同向嵌套仍实心，中心 PDF(70,60) → 像素 (70,40) 应为蓝
	if c := px(pg, 70, 40); c.B < 200 || c.R > 60 {
		t.Fatalf("非零填充内区应为蓝: %+v", c)
	}
}

func TestRenderClip(t *testing.T) {
	content := `q 10 10 30 30 re W n 0 255 0 rg 0 0 100 100 re f Q
1 0 0 rg 60 10 20 20 re f
`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	if c := px(pg, 20, 75); c.G < 200 || c.R > 60 {
		t.Fatalf("裁剪区内应为绿: %+v", c)
	}
	if c := px(pg, 80, 80); c.R != 255 || c.G != 255 || c.B != 255 {
		t.Fatalf("裁剪区外应保持白: %+v", c)
	}
	// Q 恢复裁剪后第二个矩形可见
	if c := px(pg, 70, 80); c.R < 200 || c.G > 60 {
		t.Fatalf("恢复状态后矩形应为红: %+v", c)
	}
}

func TestRenderImageAndMask(t *testing.T) {
	// 2x2 RGB 图像：红绿蓝白
	pix := []byte{
		255, 0, 0, 0, 255, 0,
		0, 0, 255, 255, 255, 255,
	}
	// ImageMask 4x4：偶数行 0xF0，奇数行 0x0F（样本 0 绘制）
	mask := []byte{0xF0, 0x0F, 0xF0, 0x0F}
	content := `q 60 0 0 60 0 0 cm /Im1 Do Q
q 40 0 0 40 60 0 cm 0 0 1 rg /Im2 Do Q
`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /XObject << /Im1 5 0 R /Im2 6 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: streamBody("/Type /XObject /Subtype /Image /Width 2 /Height 2 /ColorSpace /DeviceRGB /BitsPerComponent 8", pix),
		6: streamBody("/Type /XObject /Subtype /Image /Width 4 /Height 4 /ImageMask true /BitsPerComponent 1", mask),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	// 图像占 PDF (0..60, 0..60) → 设备 x 0..60、y 40..100；顶部像素对应图像第 0 行
	if c := px(pg, 15, 45); c.R < 200 || c.B > 60 {
		t.Fatalf("图像左上应红: %+v", c)
	}
	if c := px(pg, 15, 95); c.B < 200 || c.R > 60 {
		t.Fatalf("图像左下应蓝: %+v", c)
	}
	// ImageMask 区域（60..100，y PDF 0..40 → 像素 y 60..100）：检测有蓝色与白色
	blue, white := 0, 0
	for y := 62; y < 98; y++ {
		for x := 62; x < 98; x++ {
			c := px(pg, x, y)
			if c.B > 200 && c.R < 60 {
				blue++
			}
			if c.R > 240 && c.G > 240 && c.B > 240 {
				white++
			}
		}
	}
	if blue == 0 || white == 0 {
		t.Fatalf("ImageMask 应产生蓝白相间图案: blue=%d white=%d", blue, white)
	}
}

func TestRenderInlineImage(t *testing.T) {
	// 内联 2x2 灰度图（值 0/255 交替），无滤镜
	raw := []byte{0, 255, 255, 0}
	content := "q 80 0 0 80 10 10 cm BI /W 2 /H 2 /BPC 8 /CS /G ID " + string(raw) + " EI Q\n"
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	// 图像占 PDF (10..90, 10..90)：设备顶部像素对应图像第 0 行
	c := px(pg, 30, 30)
	if c.R > 240 {
		t.Fatalf("内联图像左上应黑: %+v", c)
	}
	c = px(pg, 30, 70)
	if c.R < 240 {
		t.Fatalf("内联图像左下应白: %+v", c)
	}
	// 图像区域外应为白
	c = px(pg, 5, 5)
	if c.R < 240 {
		t.Fatalf("图像外应白: %+v", c)
	}
}

func TestRenderFormAndRotation(t *testing.T) {
	content := `q 1 0 0 1 10 10 cm /Fm1 Do Q 1 0 0 rg 80 80 15 15 re f
`
	form := []byte("0 0 1 rg 0 0 20 20 re f")
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Rotate 90 /Resources << /XObject << /Fm1 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: streamBody("/Type /XObject /Subtype /Form /BBox [0 0 20 20] /Matrix [1 0 0 1 5 5]", form),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	if pg.Rotate != 90 || pg.Width != 100 || pg.Height != 100 {
		t.Fatalf("旋转页尺寸/角度不对: %dx%d rot=%d", pg.Width, pg.Height, pg.Rotate)
	}
	// 页 100x100 /Rotate 90：用户空间 (15,15) → 显示 px=v? 公式 px=y, py=x
	// Form 在用户空间 (15..35, 15..35) 涂蓝。像素坐标 px=y, py=x → 左上区域应为蓝。
	foundBlue := false
	for y := 0; y < 100 && !foundBlue; y++ {
		for x := 0; x < 100; x++ {
			c := px(pg, x, y)
			if c.B > 200 && c.R < 60 {
				foundBlue = true
				break
			}
		}
	}
	if !foundBlue {
		t.Fatalf("旋转页未找到 Form 蓝色矩形")
	}
	// 红色矩形在用户空间 (80..95, 80..95) → 显示 px=80..95, py=80..95 右下象限
	c := px(pg, 87, 87)
	if c.R < 200 || c.B > 60 {
		t.Fatalf("旋转后红色矩形像素应在 (87,87) 附近: %+v", c)
	}
	// PixelToUser 逆向映射抽查：/Rotate 90 顺时针后用户空间左下角仍落设备左上。
	x, y := pg.PixelToUser(0, 0)
	if x < -1 || x > 1 || y < -1 || y > 1 {
		t.Fatalf("PixelToUser(0,0)=(%.2f,%.2f)，期望 ≈(0,0)", x, y)
	}
	x, y = pg.PixelToUser(0, 100)
	if x < 99 || x > 101 || y < -1 || y > 1 {
		t.Fatalf("PixelToUser(0,100)=(%.2f,%.2f)，期望 ≈(100,0)", x, y)
	}
}

func TestRenderTextBase14Substitute(t *testing.T) {
	content := `BT /F1 40 Tf 20 40 Td (Hello) Tj ET
`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 100] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	dark := 0
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			c := px(pg, x, y)
			if c.R < 100 && c.G < 100 && c.B < 100 {
				dark++
			}
		}
	}
	if dark < 100 {
		t.Fatalf("base14 替代字体应绘制出文字，暗像素仅 %d", dark)
	}
}

func TestRenderTextTrueTypeEmbedded(t *testing.T) {
	var z bytes.Buffer
	zw := zlib.NewWriter(&z)
	zw.Write(goregular.TTF)
	zw.Close()
	content := `BT /F1 40 Tf 10 30 Td (A) Tj ET
`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: []byte("<< /Type /Font /Subtype /TrueType /BaseFont /TestTT /Encoding /WinAnsiEncoding /FirstChar 32 /Widths [250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 250 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 500 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60 60] /FontDescriptor 6 0 R >>"),
		6: []byte("<< /Type /FontDescriptor /FontName /TestTT /Flags 32 /FontFile2 7 0 R >>"),
		7: streamBody("/Filter /FlateDecode", z.Bytes()),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	dark := 0
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			c := px(pg, x, y)
			if c.R < 100 && c.G < 100 && c.B < 100 {
				dark++
			}
		}
	}
	if dark < 100 {
		t.Fatalf("嵌入 TrueType 应绘制出文字，暗像素仅 %d", dark)
	}
}

func TestRenderShadingAxial(t *testing.T) {
	content := `q 0 0 100 100 re W n /Sh1 sh Q`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /Shading << /Sh1 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: []byte("<< /ShadingType 2 /ColorSpace /DeviceRGB /Coords [0 0 100 0] /Domain [0 1] /Extend [true true] /Function << /FunctionType 2 /Domain [0 1] /C0 [1 0 0] /C1 [0 0 1] /N 1 >> >>"),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	left := px(pg, 5, 50)
	right := px(pg, 95, 50)
	if left.R < 180 || left.B > 80 {
		t.Fatalf("轴向渐变左端应偏红: %+v", left)
	}
	if right.B < 180 || right.R > 80 {
		t.Fatalf("轴向渐变右端应偏蓝: %+v", right)
	}
}

func TestRenderTilingPattern(t *testing.T) {
	content := `/Pattern cs /P1 scn 0 0 20 20 re f`
	pat := []byte("1 0 0 rg 0 0 5 10 re f")
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 20 20] /Resources << /Pattern << /P1 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: streamBody("/PatternType 1 /PaintType 1 /TilingType 1 /BBox [0 0 10 10] /XStep 10 /YStep 10", pat),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	// 单元内左半红、右半白（两个平铺单元；设备 y 翻转）
	if c := px(pg, 2, 10); c.R < 200 || c.G > 60 {
		t.Fatalf("平铺图案单元左半应红: %+v", c)
	}
	if c := px(pg, 8, 10); c.R < 240 || c.G < 240 || c.B < 240 {
		t.Fatalf("平铺图案单元右半应白: %+v", c)
	}
	if c := px(pg, 12, 10); c.R < 200 || c.G > 60 {
		t.Fatalf("第二个平铺单元左半应红: %+v", c)
	}
}

func TestRenderBlendMultiply(t *testing.T) {
	content := `0 1 1 rg 0 0 100 100 re f /GS1 gs 1 1 0 rg 0 0 100 100 re f`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /ExtGState << /GS1 << /BM /Multiply >> >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	c := px(pg, 50, 50)
	if c.G < 200 || c.R > 60 || c.B > 60 {
		t.Fatalf("青色 × 黄色 Multiply 应为绿色: %+v", c)
	}
}

func TestRenderSoftMaskLuminosity(t *testing.T) {
	content := `/GS1 gs 1 0 0 rg 0 0 100 100 re f`
	maskForm := []byte("1 1 1 rg 0 0 50 100 re f")
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /ExtGState << /GS1 << /SMask << /S /Luminosity /BC [0 0 0] /G 5 0 R >> >> >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: streamBody("/Type /XObject /Subtype /Form /BBox [0 0 100 100]", maskForm),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	if c := px(pg, 20, 50); c.R < 200 || c.G > 60 || c.B > 60 {
		t.Fatalf("软蒙版左半应保留红色: %+v", c)
	}
	if c := px(pg, 80, 50); c.R < 240 || c.G < 240 || c.B < 240 {
		t.Fatalf("软蒙版右半应被遮罩为白: %+v", c)
	}
}

func TestRenderAnnotationDefaultHighlight(t *testing.T) {
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << >> /Contents 4 0 R /Annots [5 0 R] >>"),
		4: streamBody("", []byte("")),
		5: []byte("<< /Type /Annot /Subtype /Highlight /Rect [10 10 90 40] /QuadPoints [10 40 90 40 10 20 90 20] /C [1 1 0] >>"),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	c := px(pg, 50, 70) // PDF (50,30)
	if c.R < 200 || c.G < 200 || c.B > 80 {
		t.Fatalf("高亮注释缺省外观应为黄色: %+v", c)
	}
}

func TestRenderTextClipMode(t *testing.T) {
	content := `q BT /F1 60 Tf 7 Tr 5 30 Td (AB) Tj ET 0 0 1 rg 0 0 100 100 re f Q`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /Font << /F1 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	blue := 0
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			c := px(pg, x, y)
			if c.B > 200 && c.R < 60 && c.G < 60 {
				blue++
			}
		}
	}
	if blue < 30 {
		t.Fatalf("文本裁剪模式应留下字形形状蓝色区域，实际 %d 像素", blue)
	}
	if c := px(pg, 0, 0); c.B > 200 && c.R < 60 {
		t.Fatalf("文本裁剪外应为白: %+v", c)
	}
}

func TestRenderMeshShadingType4SharedEdge(t *testing.T) {
	var b bytes.Buffer
	rec := func(flag, x, y, r, g, bl int) {
		b.Write([]byte{byte(flag), byte(x), byte(y), byte(r), byte(g), byte(bl)})
	}
	// 三角形 ABC + 共享边 BC 的第二个三角形（flag=1）
	rec(0, 0, 0, 255, 0, 0)
	rec(0, 255, 0, 0, 255, 0)
	rec(0, 128, 255, 0, 0, 255)
	rec(1, 255, 255, 255, 255, 0)
	content := `/Sh1 sh`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /Shading << /Sh1 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: streamBody("/ShadingType 4 /ColorSpace /DeviceRGB /BitsPerCoordinate 8 /BitsPerComponent 8 /BitsPerFlag 8 /Decode [0 100 0 100 0 1 0 1 0 1]", b.Bytes()),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	if len(pg.Warnings) != 0 {
		t.Fatalf("自由三角网格不应有告警: %v", pg.Warnings)
	}
	// PDF(10,10) 重心 (0.85, 0.05, 0.10) → 约 (217,13,26)
	if c := px(pg, 10, 89); c.R < 180 || c.G > 60 || c.B > 70 {
		t.Fatalf("第一个三角形近红角应为红: %+v", c)
	}
	// PDF(95,95) 在共享三角形内近黄角 → 约 (217,230,26)
	if c := px(pg, 95, 5); c.R < 180 || c.G < 180 || c.B > 80 {
		t.Fatalf("共享边第二个三角形近黄角应为黄: %+v", c)
	}
}

func TestRenderMeshShadingType5Lattice(t *testing.T) {
	var b bytes.Buffer
	pt := func(x, y, r, g, bl int) {
		b.Write([]byte{byte(x), byte(y), byte(r), byte(g), byte(bl)})
	}
	// 2×2 格点：上行红绿，下行蓝黄（PDF 坐标 y 向上）
	pt(0, 255, 255, 0, 0)
	pt(255, 255, 0, 255, 0)
	pt(0, 0, 0, 0, 255)
	pt(255, 0, 255, 255, 0)
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /Shading << /Sh1 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(`/Sh1 sh`)),
		5: streamBody("/ShadingType 5 /VerticesPerRow 2 /ColorSpace /DeviceRGB /BitsPerCoordinate 8 /BitsPerComponent 8 /Decode [0 100 0 100 0 1 0 1 0 1]", b.Bytes()),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	if len(pg.Warnings) != 0 {
		t.Fatalf("格点网格不应有告警: %v", pg.Warnings)
	}
	if c := px(pg, 2, 2); c.R < 200 || c.G > 80 || c.B > 80 {
		t.Fatalf("左上角应近红: %+v", c)
	}
	if c := px(pg, 97, 2); c.G < 200 || c.R > 80 || c.B > 80 {
		t.Fatalf("右上角应近绿: %+v", c)
	}
	if c := px(pg, 2, 97); c.B < 200 || c.R > 80 || c.G > 80 {
		t.Fatalf("左下角应近蓝: %+v", c)
	}
	if c := px(pg, 97, 97); c.R < 200 || c.G < 200 || c.B > 80 {
		t.Fatalf("右下角应近黄: %+v", c)
	}
}

func TestRenderMeshShadingPatchTypes(t *testing.T) {
	// 单位正方形控制网（3 细分点 → 0/85/170/255），四角颜色：
	// (0,0) 红、(0,100) 蓝、(100,100) 黄、(100,0) 绿。
	perimeter := [][2]int{
		{0, 0}, {0, 85}, {0, 170}, {0, 255},
		{85, 255}, {170, 255}, {255, 255}, {255, 170},
		{255, 85}, {255, 0}, {170, 0}, {85, 0},
	}
	interior := [][2]int{
		{85, 85}, {85, 170}, {170, 170}, {170, 85},
	}
	for _, tc := range []struct {
		name string
		st   int
	}{
		{"Coons", 6},
		{"Tensor", 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			b.WriteByte(0) // flag
			pts := perimeter
			if tc.st == 7 {
				pts = append(append([][2]int{}, perimeter...), interior...)
			}
			for _, p := range pts {
				b.WriteByte(byte(p[0]))
				b.WriteByte(byte(p[1]))
			}
			// 颜色流顺序：c00 红、c03 蓝、c33 黄、c30 绿
			for _, c := range [][3]int{{255, 0, 0}, {0, 0, 255}, {255, 255, 0}, {0, 255, 0}} {
				b.Write([]byte{byte(c[0]), byte(c[1]), byte(c[2])})
			}
			objs := map[int][]byte{
				1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
				2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
				3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /Shading << /Sh1 5 0 R >> >> /Contents 4 0 R >>"),
				4: streamBody("", []byte(`/Sh1 sh`)),
				5: streamBody(fmt.Sprintf("/ShadingType %d /ColorSpace /DeviceRGB /BitsPerCoordinate 8 /BitsPerComponent 8 /BitsPerFlag 8 /Decode [0 100 0 100 0 1 0 1 0 1]", tc.st), b.Bytes()),
			}
			pg, _ := renderTestPDF(t, objs, 72)
			if len(pg.Warnings) != 0 {
				t.Fatalf("面片网格不应有告警: %v", pg.Warnings)
			}
			// 设备左上是 PDF(0,100) 蓝，右上是 PDF(100,100) 黄，
			// 左下是 PDF(0,0) 红，右下是 PDF(100,0) 绿。
			if c := px(pg, 5, 5); c.B < 200 || c.R > 80 || c.G > 80 {
				t.Fatalf("左上角应近蓝: %+v", c)
			}
			if c := px(pg, 95, 5); c.R < 200 || c.G < 200 || c.B > 80 {
				t.Fatalf("右上角应近黄: %+v", c)
			}
			if c := px(pg, 5, 95); c.R < 200 || c.G > 80 || c.B > 80 {
				t.Fatalf("左下角应近红: %+v", c)
			}
			if c := px(pg, 95, 95); c.G < 200 || c.R > 80 || c.B > 80 {
				t.Fatalf("右下角应近绿: %+v", c)
			}
		})
	}
}

func TestRenderMeshShadingWithFunction(t *testing.T) {
	var b bytes.Buffer
	rec := func(flag, x, y, tv int) {
		b.Write([]byte{byte(flag), byte(x), byte(y), byte(tv)})
	}
	rec(0, 0, 0, 0)
	rec(0, 255, 0, 255)
	rec(0, 0, 255, 0)
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /Shading << /Sh1 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(`/Sh1 sh`)),
		5: streamBody("/ShadingType 4 /ColorSpace /DeviceRGB /BitsPerCoordinate 8 /BitsPerComponent 8 /BitsPerFlag 8 /Decode [0 100 0 100 0 1] /Function << /FunctionType 2 /Domain [0 1] /C0 [1 0 0] /C1 [0 0 1] /N 1 >>", b.Bytes()),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	if len(pg.Warnings) != 0 {
		t.Fatalf("带 Function 的网格不应有告警: %v", pg.Warnings)
	}
	// 底边中点 PDF(50,5) t≈0.5 → 红蓝混合
	if c := px(pg, 50, 95); c.R < 90 || c.B < 90 || c.G > 40 {
		t.Fatalf("函数网格底边中点应红蓝混合: %+v", c)
	}
}

func TestRenderShadingPatternIgnoresCurrentCTM(t *testing.T) {
	// 渐变图案 Matrix 位于父内容流默认用户空间，不被内容流 cm 缩放
	content := `q 0.5 0 0 0.5 0 0 cm /Pattern cs /P1 scn 0 0 200 200 re f Q`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /Pattern << /P1 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: []byte("<< /PatternType 2 /Shading 6 0 R /Matrix [1 0 0 1 0 0] >>"),
		6: []byte("<< /ShadingType 2 /ColorSpace /DeviceRGB /Coords [0 0 100 0] /Extend [true true] /Function << /FunctionType 2 /Domain [0 1] /C0 [1 0 0] /C1 [0 0 1] /N 1 >> >>"),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	// x=40/100 处未缩放渐变约为 R=153/B=102；若被 0.5 缩放则为 R≈51/B≈204
	if c := px(pg, 40, 50); c.R < 120 || c.B > 140 {
		t.Fatalf("渐变图案在 x=40 应未被 CTM 缩放（偏红）: %+v", c)
	}
	if c := px(pg, 95, 50); c.B < 180 || c.R > 80 {
		t.Fatalf("渐变图案右端应偏蓝: %+v", c)
	}
}

func TestRenderTransparencyGroupIsolation(t *testing.T) {
	content := `1 0 0 rg 0 0 50 100 re f /Fm Do`
	form := `/GSd gs 0 0 1 rg 0 0 100 100 re f`
	for _, tc := range []struct {
		name     string
		isolated bool
	}{
		{"Isolated", true},
		{"NonIsolated", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := "/Group << /S /Transparency /CS /DeviceRGB /I false /K false >>"
			if tc.isolated {
				group = "/Group << /S /Transparency /CS /DeviceRGB /I true /K false >>"
			}
			objs := map[int][]byte{
				1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
				2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
				3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /XObject << /Fm 5 0 R >> >> /Contents 4 0 R >>"),
				4: streamBody("", []byte(content)),
				5: streamBody("/Type /XObject /Subtype /Form /BBox [0 0 100 100] "+group+" /Resources << /ExtGState << /GSd << /BM /Difference >> >> >>", []byte(form)),
			}
			pg, _ := renderTestPDF(t, objs, 72)
			if tc.isolated {
				// 隔离组内初始背景透明，Difference 不改变蓝色
				if c := px(pg, 25, 50); c.B < 200 || c.R > 80 || c.G > 80 {
					t.Fatalf("隔离组左侧应保持蓝: %+v", c)
				}
			} else {
				// 非隔离组内 Difference 与页面红底合成 → 洋红
				if c := px(pg, 25, 50); c.R < 200 || c.B < 200 || c.G > 80 {
					t.Fatalf("非隔离组左侧红与蓝 Difference 应为洋红: %+v", c)
				}
			}
			if c := px(pg, 75, 50); c.B < 200 || c.R > 80 || c.G > 80 {
				t.Fatalf("透明背景区应保持蓝: %+v", c)
			}
		})
	}
}

func TestRenderTransparencyGroupKnockout(t *testing.T) {
	content := `1 0 0 rg 0 0 60 100 re f /GSm gs 0 0 1 rg 30 0 60 100 re f`
	form := "/GSk gs " + content
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /XObject << /Fm 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(`/Fm Do`)),
		5: streamBody("/Type /XObject /Subtype /Form /BBox [0 0 100 100] /Group << /S /Transparency /CS /DeviceRGB /I true /K true >> /Resources << /ExtGState << /GSm << /BM /Multiply >> /GSk << /BM /Normal >> >> >>", []byte(form)),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	// 第一元素红方块：x<30 红
	if c := px(pg, 20, 50); c.R < 200 || c.G > 80 || c.B > 80 {
		t.Fatalf("敲除组红方块应为红: %+v", c)
	}
	// 第二元素蓝方块 Multiply：初始背景透明 → 不产生黑，敲除红方块后为蓝
	if c := px(pg, 45, 50); c.B < 200 || c.R > 80 || c.G > 80 {
		t.Fatalf("敲除组第二元素应敲除红块为蓝: %+v", c)
	}
	if c := px(pg, 75, 50); c.B < 200 || c.R > 80 || c.G > 80 {
		t.Fatalf("敲除组第二元素右半应为蓝: %+v", c)
	}
}

func TestRenderTransparencyGroupAlpha(t *testing.T) {
	content := `1 0 0 rg 0 0 50 100 re f /GSa gs /Fm Do`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /ExtGState << /GSa << /ca 0.5 >> >> /XObject << /Fm 5 0 R >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: streamBody("/Type /XObject /Subtype /Form /BBox [0 0 100 100] /Group << /S /Transparency /CS /DeviceRGB /I false /K false >> /Resources << >>", []byte(`0 0 1 rg 0 0 100 100 re f`)),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	// 非隔离组背景含红底，蓝色组以 ca=0.5 合成：左≈(127,0,127)，右透明底压白≈(127,127,255)
	if c := px(pg, 25, 50); c.R < 100 || c.R > 160 || c.G > 60 || c.B < 100 || c.B > 160 {
		t.Fatalf("组 alpha 叠红底应约洋红: %+v", c)
	}
	if c := px(pg, 75, 50); c.R < 100 || c.R > 160 || c.G < 100 || c.G > 160 || c.B < 220 {
		t.Fatalf("组 alpha 叠白底应约浅蓝: %+v", c)
	}
}

var _ = image.Rect
