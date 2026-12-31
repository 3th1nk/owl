// Formula recognition (PP-FormulaNet_plus-M, opt-in external directory).
//
// Weights are not embedded (591MB): owl.WithFormulaModelDir specifies the
// directory containing formula.onnx and tokenizer.json (sources and SHA-256 in
// docs/models.md; tokenizer.json is derived from inference.yml by
// tools/gen-formula-tokenizer.py).
// Pipeline: preprocessing (pipeline.FormulaPreprocess, same lineage as
// MinerU/RapidDoc) -> one full-model forward through onnx-gomlx (encoder CNN +
// autoregressive MBart Loop decode, formerly a truncated encoder compile plus
// a hand-written decoder) -> BPE decode to LaTeX.
package ocr

import (
	"fmt"

	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/infer"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
	"github.com/gomlx/gomlx/core/tensors"
)

// formulaInit lazily loads the formula model (full-graph compile + vocabulary).
func (e *Engine) formulaInit() (*formulaEngine, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.formula != nil {
		return e.formula, nil
	}
	if e.opts.FormulaModelDir == "" {
		return nil, errInvalid("formula model not configured: set WithFormulaModelDir to the directory containing formula.onnx")
	}
	data, err := readModel(e.opts.FormulaModelDir, "formula.onnx")
	if err != nil {
		return nil, fmt.Errorf("ocr: formula model: %w", err)
	}
	m, err := infer.Load(data)
	if err != nil {
		return nil, fmt.Errorf("ocr: formula model: %w", err)
	}
	exec, err := m.Compile(e.backend, []int{1, pipeline.FormulaInputSize, pipeline.FormulaInputSize, 1})
	if err != nil {
		m.Finalize()
		return nil, fmt.Errorf("ocr: compile formula model: %w", err)
	}
	tok, err := pipeline.LoadFormulaTokenizer(e.opts.FormulaModelDir)
	if err != nil {
		exec.Finalize()
		m.Finalize()
		return nil, err
	}
	e.formula = &formulaEngine{model: m, exec: exec, tok: tok}
	return e.formula, nil
}

type formulaEngine struct {
	model *infer.Model
	exec  *infer.Exec
	tok   *pipeline.FormulaTokenizer
}

// RecognizeFormula recognizes a cropped formula image and returns LaTeX text.
// rgb is 8-bit RGB in row-major HxWx3.
func (e *Engine) RecognizeFormula(w, h int, rgb []uint8) (string, error) {
	if err := e.enter(); err != nil {
		return "", err
	}
	defer e.leave()
	im := &imops.Image{W: w, H: h, RGB: rgb}
	fe, err := e.formulaInit()
	if err != nil {
		return "", err
	}
	inp := pipeline.FormulaPreprocess(im)
	if inp == nil {
		return "", nil
	}
	inT := tensors.FromFlatDataAndDimensions(inp, 1, pipeline.FormulaInputSize, pipeline.FormulaInputSize, 1)
	outs := fe.exec.MustRun(inT)
	finalizeTensors(inT)
	defer finalizeTensors(outs...)
	ids, err := flatInts(outs[0])
	if err != nil {
		return "", err
	}
	// The model's Loop emits BOS/EOS itself; the BPE decode skips EOS but not
	// BOS, so drop both explicitly.
	toks := make([]int, 0, len(ids))
	for _, id := range ids {
		if id != pipeline.FormulaBOSID && id != pipeline.FormulaEOSID {
			toks = append(toks, id)
		}
	}
	return fe.tok.Decode(toks), nil
}

// RecognizeFormulaRegion recognizes a formula region on a page (implements
// owl.FormulaRecognizer). rgb is the full-page 8-bit RGB (HxWx3), box is the
// region in pixel coordinates; the crop is passed to RecognizeFormula.
func (e *Engine) RecognizeFormulaRegion(w, h int, rgb []uint8, box [4]float64) (string, error) {
	if err := e.enter(); err != nil {
		return "", err
	}
	defer e.leave()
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
	if x1-x0 < 8 || y1-y0 < 8 {
		return "", nil
	}
	crop := &imops.Image{W: x1 - x0, H: y1 - y0, RGB: make([]uint8, (x1-x0)*(y1-y0)*3)}
	for y := 0; y < crop.H; y++ {
		srcOff := ((y+y0)*w + x0) * 3
		copy(crop.RGB[y*crop.W*3:(y+1)*crop.W*3], rgb[srcOff:srcOff+crop.W*3])
	}
	return e.RecognizeFormula(crop.W, crop.H, crop.RGB)
}

// closeFormula releases the formula model (called by Close).
func (e *Engine) closeFormula() {
	if e.formula == nil {
		return
	}
	e.formula.exec.Finalize()
	e.formula.model.Finalize()
	e.formula = nil
}

// flatInts reads an integer tensor (formula token ids) as []int.
func flatInts(t *tensors.Tensor) ([]int, error) {
	var out []int
	err := t.ConstFlatData(func(v any) {
		switch x := v.(type) {
		case []int32:
			out = make([]int, len(x))
			for i, n := range x {
				out[i] = int(n)
			}
		case []int64:
			out = make([]int, len(x))
			for i, n := range x {
				out[i] = int(n)
			}
		}
	})
	return out, err
}
