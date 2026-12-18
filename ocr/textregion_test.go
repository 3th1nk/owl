package ocr_test

// Second-pass region recognition (RecognizeTextRegion): capability used for
// inline formula localization -- re-recognize text in one rectangular region
// of a page. Uses embedded weights, no external environment needed.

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
	// Region covering the text segment (x 10..200, y 25..55)
	text, err := eng.RecognizeTextRegion(w, h, rgb, [4]float64{10, 25, 200, 55})
	if err != nil {
		t.Fatalf("RecognizeTextRegion: %v", err)
	}
	if text == "" {
		t.Fatal("region second-pass recognition produced no text")
	}
	t.Logf("region recognized text: %q", text)

	// Too-small regions return an empty string without error
	if s, err := eng.RecognizeTextRegion(w, h, rgb, [4]float64{0, 0, 2, 2}); err != nil || s != "" {
		t.Errorf("too-small region should return empty string without error: %q %v", s, err)
	}
}
