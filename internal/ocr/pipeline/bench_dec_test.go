package pipeline

// Single-step formula decoder performance benchmark (env-gated: OWL_FORMULA_MODEL
// points to formula.onnx). Same pattern as the encoder benchmark (bench_enc_test.go):
// log only, no threshold assertions.
//
// Timing covers only decoder Step calls (hashing is outside the timed section).
// The cross-machine comparison key is the md5 of the token sequence: encoder output
// is non-deterministic across runs on multi-core arm64 (recorded in the ledger), so
// logits md5 is unusable; argmax is stable under last-bit logits noise (verified by
// e2e cross-check).

import (
	"crypto/md5"
	"encoding/binary"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"
)

func TestBenchDecoder(t *testing.T) {
	modelPath := os.Getenv("OWL_FORMULA_MODEL")
	if modelPath == "" {
		t.Skip("OWL_FORMULA_MODEL not set, skipping")
	}
	data, err := os.ReadFile(modelPath)
	if err != nil {
		t.Fatal(err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := gobackend.New("")
	if err != nil {
		t.Fatal(err)
	}
	comp, err := build.CompileFormulaEncoder(backend, m, build.Options{BatchSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer comp.Finalize()
	im := make([]float32, 384*384)
	for i := range im {
		im[i] = float32(i%251) / 251
	}
	in := tensors.FromFlatDataAndDimensions(im, 1, 384, 384, 1)
	outs := comp.MustRunFormula(in) // warm up (lazy compilation)
	encT := outs[0].Shape().Dimensions[2]
	cross := make([]float32, 0, 12*encT*512)
	for _, o := range outs {
		if err := o.ConstFlatData(func(v any) {
			cross = append(cross, v.([]float32)...)
		}); err != nil {
			t.Fatal(err)
		}
	}
	var loop *onnx.Node
	for _, n := range m.Graph.Nodes {
		if n.OpType == "Loop" {
			loop = n
		}
	}
	w, err := ExtractFormulaDecoderWeights(m, loop.Attr("body").G)
	if err != nil {
		t.Fatal(err)
	}
	dec, err := NewFormulaDecoder(w, encT, cross)
	if err != nil {
		t.Fatal(err)
	}
	const steps = 32
	tok := 0
	dec.Step(tok, 0) // warm up
	toks := make([]int, 0, steps)
	t0 := time.Now()
	for s := 0; s < steps; s++ {
		logits := dec.Step(tok, s)
		tok = ArgMax(logits)
		toks = append(toks, tok)
	}
	dt := time.Since(t0)
	h := md5.New()
	for _, tk := range toks {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], uint32(tk))
		h.Write(b[:])
	}
	t.Logf("%d steps: %v (%.2f ms/step) tokens_md5=%x", steps, dt, float64(dt.Microseconds())/1000/steps, h.Sum(nil))
	t.Logf("GOMAXPROCS=%d", runtime.GOMAXPROCS(0))
}
