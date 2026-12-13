package ocr_test

// RecognizeImage(image.Image 便利入口)与 RecognizePage(像素 buffer)同源
// 像素下的识别一致性,验证 image.Image→RGB 转换。内嵌权重,无需外部环境。

import (
	"image"
	"image/color"
	"image/draw"
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"

	"github.com/3th1nk/owl/ocr"
)

func TestRecognizeImage(t *testing.T) {
	eng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New: %v", err)
	}
	defer eng.Close()

	w, h := 320, 120
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	d := &font.Drawer{Dst: img, Src: image.Black, Face: basicfont.Face7x13}
	d.Dot = fixed.P(16, 24)
	d.DrawString("OWL OCR IMAGE ENTRY CHECK 99")

	linesImg, err := eng.RecognizeImage(img)
	if err != nil {
		t.Fatalf("RecognizeImage: %v", err)
	}
	if len(linesImg) == 0 {
		t.Fatal("合成页未检出文本行,测试无效")
	}
	linesPix, err := eng.RecognizePage(w, h, rgbaToRGB(img))
	if err != nil {
		t.Fatalf("RecognizePage: %v", err)
	}
	if len(linesImg) != len(linesPix) {
		t.Fatalf("行数不一致: image %d vs 像素 %d", len(linesImg), len(linesPix))
	}
	for i := range linesImg {
		if linesImg[i].Text != linesPix[i].Text {
			t.Errorf("行 %d 文本不一致: %q vs %q", i, linesImg[i].Text, linesPix[i].Text)
		}
	}
}
