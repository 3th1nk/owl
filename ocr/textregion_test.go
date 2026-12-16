package ocr_test

// 区域二次识别（RecognizeTextRegion）：行内公式定位用的能力——对页面中的
// 一个矩形区域单独再识别一次文字。用内嵌权重，无需外部环境。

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

func TestRecognizeTextRegion(t *testing.T) {
	eng, err := ocr.New()
	if err != nil {
		t.Fatalf("ocr.New: %v", err)
	}
	defer eng.Close()

	const w, h = 320, 120
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.White}, image.Point{}, draw.Src)
	d := &font.Drawer{Dst: img, Src: image.Black, Face: basicfont.Face7x13}
	d.Dot = fixed.P(16, 40)
	d.DrawString("REGION TEXT CHECK")

	rgb := rgbaToRGB(img)
	// 区域取文字所在的一段（x 10~200, y 25~55）
	text, err := eng.RecognizeTextRegion(w, h, rgb, [4]float64{10, 25, 200, 55})
	if err != nil {
		t.Fatalf("RecognizeTextRegion: %v", err)
	}
	if text == "" {
		t.Fatal("区域二次识别未产出文本")
	}
	t.Logf("区域识别文本: %q", text)

	// 过小的区域应返回空串而不报错
	if s, err := eng.RecognizeTextRegion(w, h, rgb, [4]float64{0, 0, 2, 2}); err != nil || s != "" {
		t.Errorf("过小区域应返回空串且无错误: %q %v", s, err)
	}
}
