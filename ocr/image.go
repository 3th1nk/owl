package ocr

import (
	"image"
	"image/draw"

	"github.com/3th1nk/owl/internal/ocr/imops"
)

// RecognizeImage 识别一张标准库图像（image.Decode 的任意产物），返回排序
// 后的文本行。Recognize 的便利入口：参数为标准库类型（内部先经白底
// 合成转 H×W×3 RGB），透明区域按白色处理。
func (e *Engine) RecognizeImage(img image.Image) ([]Line, error) {
	im := imageToImops(img)
	return e.Recognize(im.W, im.H, im.RGB)
}

// imageToImops 把标准库图像统一转为 H×W×3 RGB（经 RGBA 白底合成，透明
// 区域按白色处理）。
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
