// 公式识别（PP-FormulaNet_plus-M，外部目录 opt-in）。
//
// 权重不内嵌（591MB）：owl.WithFormulaModelDir 指定目录，文件名 formula.onnx
// 与 tokenizer.json（来源与 SHA-256 见 docs/models.md；tokenizer.json 由
// tools/gen-formula-tokenizer.py 从 inference.yml 派生）。
// 链路：前处理（pipeline.FormulaPreprocess，MinerU/RapidDoc 同源）→ encoder
// 一次前向（gomlx 编译，输出 12 组 cross-attention K/V）→ MBart decoder
// 自回归（Go 手写，KV cache）→ BPE 解码为 LaTeX。
package ocr

import (
	"fmt"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
	"github.com/gomlx/gomlx/core/tensors"
)

// formulaInit 惰性加载公式模型（encoder 编译 + decoder 权重 + 词表）。
func (e *Engine) formulaInit() (*formulaEngine, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.formula != nil {
		return e.formula, nil
	}
	if e.opts.FormulaModelDir == "" {
		return nil, errInvalid("公式模型未配置: 需 WithFormulaModelDir 指定 formula.onnx 所在目录")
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

// RecognizeFormula 识别一张公式裁剪图，返回 LaTeX 文本。rgb 为 8 位
// RGB，行优先 H×W×3。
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
	// 自回归：BOS 起步，EOS 或步数上限终止（嵌入表 2562 行 − 起始偏移 = 2560 位）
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

// RecognizeFormulaRegion 识别页面中的一个公式区域（实现 owl.FormulaRecognizer）。
// rgb 为整页 8 位 RGB（H×W×3），box 为区域像素坐标，裁剪后走 RecognizeFormula。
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
