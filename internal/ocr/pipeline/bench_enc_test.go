package pipeline

import (
	"crypto/md5"
	"fmt"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"
)

// Formula encoder forward performance benchmark (env-gated: OWL_FORMULA_MODEL
// points to formula.onnx).
// SIMD build, M4 baseline ~151ms (compute v0.1.45 native 2D depthwise conv path,
// i.e. the engine default DwGrouped=true); 1D unrolled path ~155ms; upstream
// without the parallelism threshold fix ~1.5s.
func TestBenchEncoder(t *testing.T) {
	modelPath := os.Getenv("OWL_FORMULA_MODEL")
	if modelPath == "" {
		t.Skip("OWL_FORMULA_MODEL not set, skipping")
	}
	data, _ := os.ReadFile(modelPath)
	m, _ := onnx.Parse(data)
	backend, _ := gobackend.New("")
	comp, err := build.CompileFormulaEncoder(backend, m, build.Options{BatchSize: 1, DwGrouped: true})
	if err != nil {
		t.Fatal(err)
	}
	defer comp.Finalize()
	im := make([]float32, 384*384)
	for i := range im {
		im[i] = float32(i%251) / 251
	}
	in := tensors.FromFlatDataAndDimensions(im, 1, 384, 384, 1)
	comp.MustRunFormula(in) // warm up (lazy compilation)
	for r := 0; r < 3; r++ {
		t0 := time.Now()
		outs := comp.MustRunFormula(in)
		dt := time.Since(t0)
		h := md5.New()
		cnt := 0
		for _, o := range outs {
			o.ConstFlatData(func(v any) {
				for _, f := range v.([]float32) {
					fmt.Fprintf(h, "%v\n", f)
					cnt++
				}
			})
		}
		t.Logf("run%d: %v elems=%d md5=%x", r, dt, cnt, h.Sum(nil))
	}
	t.Logf("GOMAXPROCS=%d", runtime.GOMAXPROCS(0))
}
