// Formula recognition (PP-FormulaNet_plus-M, opt-in external directory).
//
// Weights are not embedded (591MB): owl.WithFormulaModelDir specifies the
// directory containing formula.onnx and tokenizer.json (sources and SHA-256 in
// docs/models.md; tokenizer.json is derived from inference.yml by
// tools/gen-formula-tokenizer.py).
// Pipeline: preprocessing (pipeline.FormulaPreprocess, same lineage as
// MinerU/RapidDoc) -> one encoder forward (gomlx-compiled, outputs 12 groups of
// cross-attention K/V) -> MBart decoder autoregression (hand-written Go, KV
// cache) -> BPE decode to LaTeX.
package ocr

import (
	"fmt"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
	"github.com/gomlx/gomlx/core/tensors"
)

// formulaInit lazily loads the formula model (encoder compilation + decoder weights + vocabulary).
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
	m, err := onnx.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("ocr: parse formula model: %w", err)
	}
	comp, err := build.CompileFormulaEncoder(e.backend, m, build.Options{BatchSize: 1, DwGrouped: e.dwGrouped})
	if err != nil {
		return nil, fmt.Errorf("ocr: compile formula encoder: %w", err)
	}
	var loop *onnx.Node
	for _, n := range m.Graph.Nodes {
		if n.OpType == "Loop" {
			loop = n
		}
	}
	if loop == nil || loop.Attr("body") == nil || loop.Attr("body").G == nil {
		comp.Finalize()
		return nil, fmt.Errorf("ocr: formula model has no Loop subgraph")
	}
	w, err := pipeline.ExtractFormulaDecoderWeights(m, loop.Attr("body").G)
	if err != nil {
		comp.Finalize()
		return nil, err
	}
	tok, err := pipeline.LoadFormulaTokenizer(e.opts.FormulaModelDir)
	if err != nil {
		comp.Finalize()
		return nil, err
	}
	e.formula = &formulaEngine{comp: comp, w: w, tok: tok, names: comp.CapturedNames()}
	return e.formula, nil
}

type formulaEngine struct {
	comp  *build.FormulaCompiled
	w     *pipeline.FormulaDecoderWeights
	tok   *pipeline.FormulaTokenizer
	names []string
}

// RecognizeFormula recognizes a cropped formula image and returns LaTeX text.
// rgb is 8-bit RGB in row-major HxWx3.
func (e *Engine) RecognizeFormula(w, h int, rgb []uint8) (string, error) {
	im := &imops.Image{W: w, H: h, RGB: rgb}
	fe, err := e.formulaInit()
	if err != nil {
		return "", err
	}
	inp := pipeline.FormulaPreprocess(im)
	if inp == nil {
		return "", nil
	}
	in := tensors.FromFlatDataAndDimensions(inp, 1, pipeline.FormulaInputSize, pipeline.FormulaInputSize, 1)
	outs := fe.comp.MustRunFormula(in)
	if len(outs) != 12 {
		return "", fmt.Errorf("ocr: formula encoder outputs %d != 12", len(outs))
	}
	encT := outs[0].Shape().Dimensions[2]
	cross := make([]float32, 0, 12*encT*512)
	for _, o := range outs {
		if err := o.ConstFlatData(func(v any) {
			cross = append(cross, v.([]float32)...)
		}); err != nil {
			return "", err
		}
	}
	dec, err := pipeline.NewFormulaDecoder(fe.w, encT, cross)
	if err != nil {
		return "", err
	}
	defer dec.Reset()
	// Autoregressive decode: start at BOS, stop at EOS or max steps (embedding table 2562 rows - start offset = 2560 positions)
	const maxSteps = 2560
	tok := 0
	toks := make([]int, 0, 128)
	for step := 0; step < maxSteps; step++ {
		logits := dec.Step(tok, step)
		next := pipeline.ArgMax(logits)
		if next == pipeline.FormulaEOSID {
			break
		}
		toks = append(toks, next)
		tok = next
	}
	return fe.tok.Decode(toks), nil
}

// RecognizeFormulaRegion recognizes a formula region on a page (implements
// owl.FormulaRecognizer). rgb is the full-page 8-bit RGB (HxWx3), box is the
// region in pixel coordinates; the crop is passed to RecognizeFormula.
func (e *Engine) RecognizeFormulaRegion(w, h int, rgb []uint8, box [4]float64) (string, error) {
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
