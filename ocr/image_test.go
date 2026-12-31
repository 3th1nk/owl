package ocr_test

// RecognizeImage (image.Image convenience entry) matches RecognizePage (pixel
// buffer) on identical pixels, verifying image.Image -> RGB conversion. Uses
// embedded weights, no external environment needed.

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

	linesImg, err := eng.RecognizeImage(nil, img)
	if err != nil {
		t.Fatalf("RecognizeImage: %v", err)
	}
	if len(linesImg) == 0 {
		t.Fatal("no text lines detected on synthetic page, test is ineffective")
	}
	linesPix, err := eng.RecognizePage(nil, w, h, rgbaToRGB(img))
	if err != nil {
		t.Fatalf("RecognizePage: %v", err)
	}
	if len(linesImg) != len(linesPix) {
		t.Fatalf("line count mismatch: image %d vs pixel %d", len(linesImg), len(linesPix))
	}
	for i := range linesImg {
		if linesImg[i].Text != linesPix[i].Text {
			t.Errorf("line %d text mismatch: %q vs %q", i, linesImg[i].Text, linesPix[i].Text)
		}
	}
}
