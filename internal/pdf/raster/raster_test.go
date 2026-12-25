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

// buildPDF constructs a minimal PDF byte stream from an object table: objs
// maps object number -> object body (full text including stream ... endstream).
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

// renderTestPDF opens the PDF and renders page 1.
func renderTestPDF(t *testing.T, objs map[int][]byte, dpi float64) (*Page, *syntax.Document) {
	t.Helper()
	pdf, err := syntax.OpenWithContext(t.Context(), buildPDF(objs, 1), syntax.DefaultLimits(), "")
	if err != nil {
		t.Fatalf("open PDF: %v", err)
	}
	root := pdf.Root()
	pagesDict, _ := pdf.Resolve(root.Get("Pages")).(*syntax.Dict)
	pages := collectTestPages(pdf, pagesDict)
	if len(pages) == 0 {
		t.Fatalf("no pages")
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
	// Inside the red rectangle (PDF 10..40 -> pixels x 10..39, y 100-40..100-10)
	if c := px(pg, 20, 75); c.R != 255 || c.G != 0 || c.B != 0 {
		t.Fatalf("filled rectangle pixel mismatch: %+v", c)
	}
	if c := px(pg, 5, 5); c.R != 255 || c.G != 255 || c.B != 255 {
		t.Fatalf("blank pixel should be white: %+v", c)
	}
	// Blue vertical line x=60, width 4 -> pixel center x~60 should be bluish
	c := px(pg, 60, 50)
	if c.B < 200 || c.R > 60 {
		t.Fatalf("stroked pixel should be blue-ish: %+v", c)
	}
	// Even-odd fill: green outer box (60..80,10..30) with hole (65..75,15..25); hole center PDF(70,20) -> pixel (70,80) should be white
	if c := px(pg, 70, 80); c.R < 240 || c.G < 240 || c.B < 240 {
		t.Fatalf("even-odd fill hole should be empty: %+v", c)
	}
	if c := px(pg, 61, 89); c.G < 200 || c.R > 60 {
		t.Fatalf("even-odd fill outer ring should be green: %+v", c)
	}
	// Nonzero fill: same-direction nesting stays solid; center PDF(70,60) -> pixel (70,40) should be blue
	if c := px(pg, 70, 40); c.B < 200 || c.R > 60 {
		t.Fatalf("nonzero fill interior should be blue: %+v", c)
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
		t.Fatalf("inside clip should be green: %+v", c)
	}
	if c := px(pg, 80, 80); c.R != 255 || c.G != 255 || c.B != 255 {
		t.Fatalf("outside clip should stay white: %+v", c)
	}
	// After Q restores clipping, the second rectangle is visible
	if c := px(pg, 70, 80); c.R < 200 || c.G > 60 {
		t.Fatalf("rectangle should be red after restoring state: %+v", c)
	}
}

func TestRenderImageAndMask(t *testing.T) {
	// 2x2 RGB image: red, green, blue, white
	pix := []byte{
		255, 0, 0, 0, 255, 0,
		0, 0, 255, 255, 255, 255,
	}
	// ImageMask 4x4: even rows 0xF0, odd rows 0x0F (sample 0 paints)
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
	// Image covers PDF (0..60, 0..60) -> device x 0..60, y 40..100; top pixels correspond to image row 0
	if c := px(pg, 15, 45); c.R < 200 || c.B > 60 {
		t.Fatalf("image top-left should be red: %+v", c)
	}
	if c := px(pg, 15, 95); c.B < 200 || c.R > 60 {
		t.Fatalf("image bottom-left should be blue: %+v", c)
	}
	// ImageMask region (60..100, PDF y 0..40 -> pixel y 60..100): check that blue and white are present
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
		t.Fatalf("ImageMask should produce an alternating blue/white pattern: blue=%d white=%d", blue, white)
	}
}

func TestRenderInlineImage(t *testing.T) {
	// Inline 2x2 grayscale image (values 0/255 alternating), no filter
	raw := []byte{0, 255, 255, 0}
	content := "q 80 0 0 80 10 10 cm BI /W 2 /H 2 /BPC 8 /CS /G ID " + string(raw) + " EI Q\n"
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	// Image covers PDF (10..90, 10..90): device top pixels correspond to image row 0
	c := px(pg, 30, 30)
	if c.R > 240 {
		t.Fatalf("inline image top-left should be black: %+v", c)
	}
	c = px(pg, 30, 70)
	if c.R < 240 {
		t.Fatalf("inline image bottom-left should be white: %+v", c)
	}
	// White outside the image area
	c = px(pg, 5, 5)
	if c.R < 240 {
		t.Fatalf("outside image should be white: %+v", c)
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
		t.Fatalf("rotated page size/rotation mismatch: %dx%d rot=%d", pg.Width, pg.Height, pg.Rotate)
	}
	// Page 100x100 /Rotate 90: user space (15,15) -> display px=v? formula px=y, py=x
	// Form paints blue at user space (15..35, 15..35). Pixel coords px=y, py=x -> top-left region should be blue.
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
		t.Fatalf("rotated page missing blue Form rectangle")
	}
	// Red rectangle at user space (80..95, 80..95) -> display px=80..95, py=80..95 in the lower-right quadrant
	c := px(pg, 87, 87)
	if c.R < 200 || c.B > 60 {
		t.Fatalf("red rectangle pixel should be near (87,87) after rotation: %+v", c)
	}
	// PixelToUser inverse mapping spot check: after /Rotate 90 clockwise, user-space bottom-left still lands at device top-left.
	x, y := pg.PixelToUser(0, 0)
	if x < -1 || x > 1 || y < -1 || y > 1 {
		t.Fatalf("PixelToUser(0,0)=(%.2f,%.2f), want ~(0,0)", x, y)
	}
	x, y = pg.PixelToUser(0, 100)
	if x < 99 || x > 101 || y < -1 || y > 1 {
		t.Fatalf("PixelToUser(0,100)=(%.2f,%.2f), want ~(100,0)", x, y)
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
		t.Fatalf("base14 fallback font should draw text, only %d dark pixels", dark)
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
		t.Fatalf("embedded TrueType should draw text, only %d dark pixels", dark)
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
		t.Fatalf("axial shading left end should be red-ish: %+v", left)
	}
	if right.B < 180 || right.R > 80 {
		t.Fatalf("axial shading right end should be blue-ish: %+v", right)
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
	// Left half red, right half white within the cell (two tiling cells; device y flipped)
	if c := px(pg, 2, 10); c.R < 200 || c.G > 60 {
		t.Fatalf("tiling pattern cell left half should be red: %+v", c)
	}
	if c := px(pg, 8, 10); c.R < 240 || c.G < 240 || c.B < 240 {
		t.Fatalf("tiling pattern cell right half should be white: %+v", c)
	}
	if c := px(pg, 12, 10); c.R < 200 || c.G > 60 {
		t.Fatalf("second tiling cell left half should be red: %+v", c)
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
		t.Fatalf("cyan x yellow Multiply should be green: %+v", c)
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
		t.Fatalf("soft mask left half should keep red: %+v", c)
	}
	if c := px(pg, 80, 50); c.R < 240 || c.G < 240 || c.B < 240 {
		t.Fatalf("soft mask right half should be masked to white: %+v", c)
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
		t.Fatalf("highlight annotation default appearance should be yellow: %+v", c)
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
		t.Fatalf("text clip mode should leave blue glyph-shaped area, got %d pixels", blue)
	}
	if c := px(pg, 0, 0); c.B > 200 && c.R < 60 {
		t.Fatalf("outside text clip should be white: %+v", c)
	}
}

func TestRenderMeshShadingType4SharedEdge(t *testing.T) {
	var b bytes.Buffer
	rec := func(flag, x, y, r, g, bl int) {
		b.Write([]byte{byte(flag), byte(x), byte(y), byte(r), byte(g), byte(bl)})
	}
	// Triangle ABC + second triangle sharing edge BC (flag=1)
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
		t.Fatalf("free triangle mesh should have no warnings: %v", pg.Warnings)
	}
	// PDF(10,10) barycentric (0.85, 0.05, 0.10) -> approx (217,13,26)
	if c := px(pg, 10, 89); c.R < 180 || c.G > 60 || c.B > 70 {
		t.Fatalf("first triangle near red corner should be red: %+v", c)
	}
	// PDF(95,95) inside the shared triangle near the yellow corner -> approx (217,230,26)
	if c := px(pg, 95, 5); c.R < 180 || c.G < 180 || c.B > 80 {
		t.Fatalf("second triangle near shared-edge yellow corner should be yellow: %+v", c)
	}
}

func TestRenderMeshShadingType5Lattice(t *testing.T) {
	var b bytes.Buffer
	pt := func(x, y, r, g, bl int) {
		b.Write([]byte{byte(x), byte(y), byte(r), byte(g), byte(bl)})
	}
	// 2x2 lattice: top row red/green, bottom row blue/yellow (PDF coordinates y up)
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
		t.Fatalf("lattice mesh should have no warnings: %v", pg.Warnings)
	}
	if c := px(pg, 2, 2); c.R < 200 || c.G > 80 || c.B > 80 {
		t.Fatalf("top-left corner should be near red: %+v", c)
	}
	if c := px(pg, 97, 2); c.G < 200 || c.R > 80 || c.B > 80 {
		t.Fatalf("top-right corner should be near green: %+v", c)
	}
	if c := px(pg, 2, 97); c.B < 200 || c.R > 80 || c.G > 80 {
		t.Fatalf("bottom-left corner should be near blue: %+v", c)
	}
	if c := px(pg, 97, 97); c.R < 200 || c.G < 200 || c.B > 80 {
		t.Fatalf("bottom-right corner should be near yellow: %+v", c)
	}
}

func TestRenderMeshShadingPatchTypes(t *testing.T) {
	// Unit square control net (3 subdivisions -> 0/85/170/255), corner colors:
	// (0,0) red, (0,100) blue, (100,100) yellow, (100,0) green.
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
			// Color stream order: c00 red, c03 blue, c33 yellow, c30 green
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
				t.Fatalf("patch mesh should have no warnings: %v", pg.Warnings)
			}
			// Device top-left is PDF(0,100) blue, top-right is PDF(100,100) yellow,
			// bottom-left is PDF(0,0) red, bottom-right is PDF(100,0) green.
			if c := px(pg, 5, 5); c.B < 200 || c.R > 80 || c.G > 80 {
				t.Fatalf("top-left corner should be near blue: %+v", c)
			}
			if c := px(pg, 95, 5); c.R < 200 || c.G < 200 || c.B > 80 {
				t.Fatalf("top-right corner should be near yellow: %+v", c)
			}
			if c := px(pg, 5, 95); c.R < 200 || c.G > 80 || c.B > 80 {
				t.Fatalf("bottom-left corner should be near red: %+v", c)
			}
			if c := px(pg, 95, 95); c.G < 200 || c.R > 80 || c.B > 80 {
				t.Fatalf("bottom-right corner should be near green: %+v", c)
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
		t.Fatalf("mesh with Function should have no warnings: %v", pg.Warnings)
	}
	// Bottom edge midpoint PDF(50,5) t~0.5 -> red-blue blend
	if c := px(pg, 50, 95); c.R < 90 || c.B < 90 || c.G > 40 {
		t.Fatalf("function mesh bottom edge midpoint should blend red and blue: %+v", c)
	}
}

func TestRenderShadingPatternIgnoresCurrentCTM(t *testing.T) {
	// The shading pattern Matrix is in the parent content stream default user space and is not scaled by content stream cm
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
	// At x=40/100 the unscaled shading is approx R=153/B=102; if scaled by 0.5 it would be R~51/B~204
	if c := px(pg, 40, 50); c.R < 120 || c.B > 140 {
		t.Fatalf("shading pattern at x=40 should not be CTM-scaled (red-ish): %+v", c)
	}
	if c := px(pg, 95, 50); c.B < 180 || c.R > 80 {
		t.Fatalf("shading pattern right end should be blue-ish: %+v", c)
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
				// Isolated group initial backdrop is transparent; Difference leaves blue unchanged
				if c := px(pg, 25, 50); c.B < 200 || c.R > 80 || c.G > 80 {
					t.Fatalf("isolated group left side should stay blue: %+v", c)
				}
			} else {
				// Non-isolated group Difference composites with the page's red backdrop -> magenta
				if c := px(pg, 25, 50); c.R < 200 || c.B < 200 || c.G > 80 {
					t.Fatalf("non-isolated group left side red Difference blue should be magenta: %+v", c)
				}
			}
			if c := px(pg, 75, 50); c.B < 200 || c.R > 80 || c.G > 80 {
				t.Fatalf("transparent backdrop area should stay blue: %+v", c)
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
	// First element red square: x<30 red
	if c := px(pg, 20, 50); c.R < 200 || c.G > 80 || c.B > 80 {
		t.Fatalf("knockout group red square should be red: %+v", c)
	}
	// Second element blue square Multiply: initial backdrop is transparent -> no black; knocks out the red square to blue
	if c := px(pg, 45, 50); c.B < 200 || c.R > 80 || c.G > 80 {
		t.Fatalf("knockout group second element should knock out red to blue: %+v", c)
	}
	if c := px(pg, 75, 50); c.B < 200 || c.R > 80 || c.G > 80 {
		t.Fatalf("knockout group second element right half should be blue: %+v", c)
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
	// Non-isolated group backdrop includes red; blue group composites with ca=0.5: left ~(127,0,127), right transparent backdrop over white ~(127,127,255)
	if c := px(pg, 25, 50); c.R < 100 || c.R > 160 || c.G > 60 || c.B < 100 || c.B > 160 {
		t.Fatalf("group alpha over red backdrop should be about magenta: %+v", c)
	}
	if c := px(pg, 75, 50); c.R < 100 || c.R > 160 || c.G < 100 || c.G > 160 || c.B < 220 {
		t.Fatalf("group alpha over white backdrop should be about light blue: %+v", c)
	}
}

var _ = image.Rect

// TestRenderSeparationTint covers Separation fill color: the tint value must
// transform through the tint function into the alternate space (ISO 32000
// 8.6.6.6). Before the tint transform was applied, `1 scn` painted as gray-1.0
// (white), rendering black-separation text invisible (TAMReview corpus class).
func TestRenderSeparationTint(t *testing.T) {
	// Tint function: Type 2 exponential, C0=white, C1=black (tint 1 -> black).
	fn := "/FunctionType 2 /Domain [0 1] /Range [0 1 0 1 0 1] /C0 [1 1 1] /C1 [0 0 0] /N 1"
	content := `/Cs8 cs 1 scn
10 10 30 30 re f
0 scn
60 10 30 30 re f
`
	objs := map[int][]byte{
		1: []byte("<< /Type /Catalog /Pages 2 0 R >>"),
		2: []byte("<< /Type /Pages /Kids [3 0 R] /Count 1 >>"),
		3: []byte("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /ColorSpace << /Cs8 [/Separation /Black /DeviceRGB 5 0 R] >> >> /Contents 4 0 R >>"),
		4: streamBody("", []byte(content)),
		5: streamBody(fn, []byte("")),
	}
	pg, _ := renderTestPDF(t, objs, 72)
	if got := px(pg, 25, 75); got.R > 64 || got.G > 64 || got.B > 64 {
		t.Errorf("tint 1 (Black separation) should paint near-black, got %v", got)
	}
	if got := px(pg, 75, 75); got.R < 192 || got.G < 192 || got.B < 192 {
		t.Errorf("tint 0 should paint white, got %v", got)
	}
}
