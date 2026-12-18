package build

// Full-model latency baseline for det/rec/cls (env-gated by OWL_S0B_MODELS).
// Note: backend compilation is lazy (triggered by the first MustRun), so Compile
// timing is 0; the first run includes lazy compilation, and its difference from
// steady state is compile cost (measured det ~70ms, not the dominant cost).
// Must be built with GOEXPERIMENT=simd (otherwise SIMD kernels are silently
// absent and it is an order of magnitude slower).

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gomlx/compute"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
)

func timeSteadyRuns(t *testing.T, backend compute.Backend, modelFile string, batchSize int, inDims []int, inElems int) {
	t.Helper()
	data, err := os.ReadFile(modelFile)
	if err != nil {
		t.Fatalf("read model: %v", err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatalf("onnx.Parse: %v", err)
	}
	c, err := Compile(backend, m, Options{BatchSize: batchSize, DwGrouped: true})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}

	in := tensors.FromFlatDataAndDimensions(make([]float32, inElems), inDims...)
	durs := make([]time.Duration, 4)
	for i := range durs {
		t1 := time.Now()
		_ = c.MustRun(in)
		durs[i] = time.Since(t1)
	}
	t.Logf("%s batch%d %v: first run (incl. lazy compile) %v | steady %v %v %v",
		filepath.Base(modelFile), batchSize, inDims[1:3],
		durs[0].Round(time.Millisecond),
		durs[1].Round(time.Millisecond), durs[2].Round(time.Millisecond),
		durs[3].Round(time.Millisecond))
}

func TestModelTiming(t *testing.T) {
	models := os.Getenv("OWL_S0B_MODELS")
	if models == "" {
		t.Skip("requires OWL_S0B_MODELS")
	}
	backend, err := gobackend.New("")
	if err != nil {
		t.Fatal(err)
	}
	// det: two typical full-page sizes (multiples of 32).
	timeSteadyRuns(t, backend, filepath.Join(models, "det.onnx"), 1, []int{1, 1248, 1760, 3}, 1248*1760*3)
	timeSteadyRuns(t, backend, filepath.Join(models, "det.onnx"), 1, []int{1, 1504, 2016, 3}, 1504*2016*3)
	// rec: batch 6, width 640; cls: batch 6.
	timeSteadyRuns(t, backend, filepath.Join(models, "rec.onnx"), 6, []int{6, 48, 640, 3}, 6*48*640*3)
	timeSteadyRuns(t, backend, filepath.Join(models, "cls.onnx"), 6, []int{6, pipeline.CLS_H, pipeline.CLS_W, 3}, 6*pipeline.CLS_H*pipeline.CLS_W*3)
}
