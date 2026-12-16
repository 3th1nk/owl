// 区域文字识别：对页面中的一个矩形区域单独再跑一次文字识别（PP-OCR rec）。
//
// 用途：版面模型圈定 inline_formula 区域后，行文本里公式那一段仍是 OCR 的
// 字符（识别质量差且非 LaTeX）。对该区域再识别一次拿到公式的字符后，可在
// 行文本中定位该段并替换为公式模型的 LaTeX。
package ocr

import (
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
	"github.com/gomlx/gomlx/core/tensors"
)

// RecognizeTextRegion 识别页面中的一个矩形区域内的文字（实现
// owl.TextRegionRecognizer）。rgb 为整页 8 位 RGB（H×W×3），box 为区域像素
// 坐标（左上原点）。区域过小返回空串。
func (e *Engine) RecognizeTextRegion(w, h int, rgb []uint8, box [4]float64) (string, error) {
	crop := cropRGB(rgb, w, h, box)
	if crop == nil {
		return "", nil
	}
	texts, err := e.recognizeCrops([]*imops.Image{crop})
	if err != nil {
		return "", err
	}
	if len(texts) == 0 {
		return "", nil
	}
	return texts[0], nil
}

// recognizeCrops 对若干裁剪图跑文字识别（rec），返回每图文本。
func (e *Engine) recognizeCrops(crops []*imops.Image) ([]string, error) {
	texts := make([]string, len(crops))
	if len(crops) == 0 {
		return texts, nil
	}
	for _, batch := range pipeline.RecBatch(crops, e.opts.RecBatchSize) {
		rec, err := e.recExec(batch[0].W)
		if err != nil {
			return nil, err
		}
		data := make([]float32, 0, len(batch)*pipeline.REC_H*batch[0].W*3)
		for _, it := range batch {
			data = append(data, it.Data...)
		}
		inT := tensors.FromFlatDataAndDimensions(data, len(batch), pipeline.REC_H, batch[0].W, 3)
		out := rec.MustRun(inT)
		f, err := flatF32(out)
		if err != nil {
			return nil, err
		}
		shape := out.Shape().Dimensions
		steps, classes := shape[1], shape[2]
		for k, it := range batch {
			text, _ := pipeline.CTCDecode(f[k*steps*classes:(k+1)*steps*classes], steps, classes, e.chars)
			texts[it.Index] = text
		}
	}
	return texts, nil
}

// cropRGB 按 box 从整页 RGB 裁出一块，box 越界处夹紧；裁出区域过小返回 nil。
func cropRGB(rgb []uint8, w, h int, box [4]float64) *imops.Image {
	x0, y0 := int(box[0]), int(box[1])
	x1, y1 := int(box[2]), int(box[3])
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > w {
		x1 = w
	}
	if y1 > h {
		y1 = h
	}
	if x1-x0 < 4 || y1-y0 < 4 {
		return nil
	}
	crop := &imops.Image{W: x1 - x0, H: y1 - y0, RGB: make([]uint8, (x1-x0)*(y1-y0)*3)}
	for y := 0; y < crop.H; y++ {
		srcOff := ((y+y0)*w + x0) * 3
		copy(crop.RGB[y*crop.W*3:(y+1)*crop.W*3], rgb[srcOff:srcOff+crop.W*3])
	}
	return crop
}
