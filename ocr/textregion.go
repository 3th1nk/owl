// Region text recognition: re-run text recognition (PP-OCR rec) on one
// rectangular region of a page.
//
// Purpose: after the layout model marks an inline_formula region, that formula
// segment inside the line text is still OCR characters (poor quality and not
// LaTeX). Recognizing the region again yields those formula characters, which
// can then be located in the line text and replaced with the formula model's
// LaTeX.
package ocr

import (
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
	"github.com/gomlx/gomlx/core/tensors"
)

// RecognizeTextRegion recognizes text inside a rectangular region of a page
// (implements owl.TextRegionRecognizer). rgb is the full-page 8-bit RGB
// (HxWx3), box is the region in pixel coordinates (top-left origin). Returns
// an empty string if the region is too small.
func (e *Engine) RecognizeTextRegion(w, h int, rgb []uint8, box [4]float64) (string, error) {
	text, _, err := e.RecognizeTextRegionScored(w, h, rgb, box)
	return text, err
}

// RecognizeTextRegionScored is RecognizeTextRegion that also reports the mean
// per-character recognition confidence (CTC decode mean prob; 0 when the region
// is too small or nothing was recognized). The selective OCR fallback gates
// text replacement on it.
func (e *Engine) RecognizeTextRegionScored(w, h int, rgb []uint8, box [4]float64) (string, float64, error) {
	crop := cropRGB(rgb, w, h, box)
	if crop == nil {
		return "", 0, nil
	}
	texts, scores, err := e.recognizeCrops([]*imops.Image{crop})
	if err != nil {
		return "", 0, err
	}
	if len(texts) == 0 {
		return "", 0, nil
	}
	return texts[0], scores[0], nil
}

// recognizeCrops runs text recognition (rec) on several crops and returns the
// text and mean per-character confidence per image.
func (e *Engine) recognizeCrops(crops []*imops.Image) ([]string, []float64, error) {
	texts := make([]string, len(crops))
	scores := make([]float64, len(crops))
	if len(crops) == 0 {
		return texts, scores, nil
	}
	for _, batch := range pipeline.RecBatch(crops, e.opts.RecBatchSize) {
		rec, err := e.recExec(batch[0].W)
		if err != nil {
			return nil, nil, err
		}
		data := make([]float32, 0, len(batch)*pipeline.REC_H*batch[0].W*3)
		for _, it := range batch {
			data = append(data, it.Data...)
		}
		inT := tensors.FromFlatDataAndDimensions(data, len(batch), pipeline.REC_H, batch[0].W, 3)
		out := rec.MustRun(inT)[0]
		f, err := flatF32(out)
		if err != nil {
			return nil, nil, err
		}
		shape := out.Shape().Dimensions
		steps, classes := shape[1], shape[2]
		for k, it := range batch {
			text, score := pipeline.CTCDecode(f[k*steps*classes:(k+1)*steps*classes], steps, classes, e.chars)
			texts[it.Index] = text
			scores[it.Index] = score
		}
	}
	return texts, scores, nil
}

// cropRGB crops a block from the full-page RGB by box, clamping out-of-bounds
// edges; returns nil if the crop is too small.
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
