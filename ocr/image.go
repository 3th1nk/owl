package ocr

import (
	"context"
	"image"
	"image/draw"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

// RecognizeImage recognizes a standard-library image (any product of
// image.Decode) and returns sorted text lines. Convenience entry for Recognize:
// takes a stdlib type (composited onto white as HxWx3 RGB internally);
// transparent areas are treated as white. ctx may be nil; see Recognize for
// the cancellation semantics.
func (e *Engine) RecognizeImage(ctx context.Context, img image.Image) ([]Line, error) {
	if err := e.enter(); err != nil {
		return nil, err
	}
	defer e.leave()
	im := imageToImops(img)
	return e.recognize(ctx, im.W, im.H, im.RGB)
}

// imageToImops converts a standard-library image to HxWx3 RGB (composited
// through RGBA onto white; transparent areas are treated as white).
func imageToImops(img image.Image) *imops.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	rgba := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(rgba, rgba.Bounds(), img, b.Min, draw.Src)
	out := &imops.Image{W: w, H: h, RGB: make([]uint8, w*h*3)}
	for i, j := 0, 0; i < len(out.RGB); i, j = i+3, j+4 {
		out.RGB[i], out.RGB[i+1], out.RGB[i+2] = rgba.Pix[j], rgba.Pix[j+1], rgba.Pix[j+2]
	}
	return out
}
