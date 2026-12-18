package build

// Numerical equivalence and timing comparison on gobackend between DwGrouped
// (2D general grouped convolution carrying depthwise convolution, engine default)
// and the 1D-expansion reference path.
// env-gated: OWL_S0B_MODELS; requires a GOEXPERIMENT=simd build.

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gomlx/compute"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/onnx"
)

func TestDwGroupedEquivalence(t *testing.T) {
	models := os.Getenv("OWL_S0B_MODELS")
	if models == "" {
		t.Skip("requires OWL_S0B_MODELS")
	}
	data, err := os.ReadFile(filepath.Join(models, "det.onnx"))
	if err != nil {
		t.Skip("no model")
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	backend, err := gobackend.New("")
	if err != nil {
		t.Fatal(err)
	}
	_ = backend.(compute.Backend)

	const w, h = 512, 512
	in := tensors.FromFlatDataAndDimensions(dwRandF32(h*w*3, 1), 1, h, w, 3)
	run := func(dwGrouped bool) []float32 {
		c, err := Compile(backend, m, Options{BatchSize: 1, InputNCHW: []int{1, 3, h, w}, DwGrouped: dwGrouped})
		if err != nil {
			t.Fatalf("Compile(DwGrouped=%v): %v", dwGrouped, err)
		}
		defer c.Finalize()
		out := c.MustRun(in)
		var f []float32
		if err := out.ConstFlatData(func(v any) { f = v.([]float32) }); err != nil {
			t.Fatal(err)
		}
		return append([]float32(nil), f...)
	}

	t1 := time.Now()
	ref := run(false)
	dw1D := time.Since(t1)
	t1 = time.Now()
	got := run(true)
	dwG := time.Since(t1)
	if len(got) != len(ref) {
		t.Fatalf("output length mismatch: %d vs %d", len(got), len(ref))
	}
	max := 0.0
	for i := range ref {
		if d := math.Abs(float64(got[i]) - float64(ref[i])); d > max {
			max = d
		}
	}
	t.Logf("det @%dx%d: 1D expansion %v | grouped conv %v | max abs diff %g", w, h,
		dw1D.Round(time.Millisecond), dwG.Round(time.Millisecond), max)
	if max > 1e-3 {
		t.Fatalf("DwGrouped vs 1D expansion output diff %g exceeds 1e-3", max)
	}
}

func dwRandF32(n, seed int) []float32 {
	out := make([]float32, n)
	x := uint32(seed)*747796405 + 2891336453
	for i := range out {
		x = (x ^ (x >> 4)) * 2669672759
		out[i] = float32(int32(x>>8&0xFFFF)-0x8000) / float32(0x8000)
	}
	return out
}
