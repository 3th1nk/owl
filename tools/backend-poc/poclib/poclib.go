// Package poclib is the shared PoC batch runner for candidate inference
// backends (compute-cuda, etc.): for the three OCR models it runs four probes:
// graph construction -> execution -> numeric comparison against the gobackend
// reference -> latency. det/rec/cls each also probe both DwGrouped depthwise
// convolution paths -- the 2D general grouped convolution (engine default since
// compute v0.1.45) and the 1D unfolded comparison path -- for
// compatibility/latency on that backend.
//
// The reference backend is fixed to gobackend: self-contained in the same
// binary, with no onnxruntime dependency. On darwin, GOMLX_GO_SIMD_SME=false
// used to be required to keep the reference from being polluted by
// gomlx/compute#108; no longer needed after upstream v0.1.42 fixed it (old
// versions still recommend setting it when running the reference). Acceptance
// threshold: max absolute numeric difference <= 1e-3 (same as the M1
// acceptance).
//
// Probe entry points are build-tag-gated tests in this package (owl_cuda),
// excluded from the default build; compute-cuda is a direct dependency of the
// main module (registered by ocr/backend_cuda.go). Usage: see
// tools/backend-poc/README.md.
package poclib

import (
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"

	"github.com/gomlx/compute"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/onnx"
)

// modelSpecs are the nominal input shapes of the three models (logical NCHW,
// multiples of 32, dynamic dims at nominal values).
var modelSpecs = []struct {
	Name string
	Dims []int
}{
	{"det", []int{1, 3, 512, 512}},
	{"rec", []int{1, 3, 48, 320}},
	{"cls", []int{1, 3, 80, 160}},
}

// Logger receives probe output from the caller (t.Logf / fmt.Printf).
type Logger interface {
	Printf(format string, args ...any)
}

// ModelsDir resolves the model directory: explicit argument > OWL_S0B_MODELS > /tmp/owl-ocr-models.
func ModelsDir(dir string) string {
	if dir != "" {
		return dir
	}
	if v := os.Getenv("OWL_S0B_MODELS"); v != "" {
		return v
	}
	return "/tmp/owl-ocr-models"
}

// Run probes the three models one by one on the target backend; logger prints details.
func Run(logger Logger, target compute.Backend, dir string) {
	ref, err := gobackend.New("")
	if err != nil {
		logger.Printf("failed to construct reference backend: %v", err)
		return
	}
	defer ref.Finalize()
	logger.Printf("target backend: %s", target)
	logger.Printf("reference backend: %s", ref)

	rng := rand.New(rand.NewPCG(1, 2))
	for _, m := range modelSpecs {
		data, err := os.ReadFile(filepath.Join(dir, m.Name+".onnx"))
		if err != nil {
			logger.Printf("%s: failed to read model: %v", m.Name, err)
			continue
		}
		mm, err := onnx.Parse(data)
		if err != nil {
			logger.Printf("%s: failed to parse ONNX: %v", m.Name, err)
			continue
		}
		n := 1
		for _, d := range m.Dims {
			n *= d
		}
		inData := make([]float32, n)
		for i := range inData {
			inData[i] = rng.Float32()
		}
		// Compile expects inputs in NHWC physical layout (logical NCHW with H,W,C
		// transposed); the probe only compares reference and target outputs on
		// the same input, so data order semantics do not matter.
		phys := []int{m.Dims[0], m.Dims[2], m.Dims[3], m.Dims[1]}
		// Once a tensor is materialized on a backend it is bound to that
		// instance, so reference and target cannot share one input tensor --
		// each backend gets a fresh copy (same data).
		newInput := func() *tensors.Tensor {
			return tensors.FromFlatDataAndDimensions(append([]float32(nil), inData...), phys...)
		}

		// A single model failure (execution panic, etc.) is recorded without aborting the batch.
		func() {
			defer func() {
				if r := recover(); r != nil {
					logger.Printf("%s: execution panic: %v", m.Name, firstLine(fmt.Sprint(r)))
				}
			}()

			in := newInput()
			refC, err := build.Compile(ref, mm, build.Options{BatchSize: 1, InputNCHW: m.Dims})
			if err != nil {
				logger.Printf("%s: reference build failed (unexpected): %v", m.Name, err)
				return
			}
			defer refC.Finalize()
			refOut := runOnce(refC, in)
			_, refSteady := timing(refC, in, 3)

			for _, dw := range []bool{false, true} {
				label := fmt.Sprintf("%s DwGrouped=%v", m.Name, dw)
				c, err := build.Compile(target, mm, build.Options{BatchSize: 1, InputNCHW: m.Dims, DwGrouped: dw})
				if err != nil {
					logger.Printf("%s: build failed: %v", label, firstLine(err.Error()))
					continue
				}
				ti := newInput() // input dedicated to the target backend (not bound to the reference tensor)
				out, first := timing(c, ti, 1)
				_, steady := timing(c, ti, 3)
				diff := maxDiff(out, refOut)
				verdict := "pass (<=1e-3)"
				if diff > 1e-3 {
					verdict = "exceeds tolerance"
				}
				logger.Printf("%s: max abs diff %.3g (%s) | first run (with compile) %v | steady %v | reference steady %v",
					label, diff, verdict, first.Round(time.Millisecond), steady.Round(time.Millisecond), refSteady.Round(time.Millisecond))
				c.Finalize()
			}
		}()
	}
}

func runOnce(c *build.Compiled, in *tensors.Tensor) []float32 {
	out := c.MustRun(in)
	var f []float32
	if err := out.ConstFlatData(func(v any) { f = v.([]float32) }); err != nil {
		panic(err)
	}
	return append([]float32(nil), f...)
}

// timing runs runs times and returns the last output and that run's duration
// (the first run includes lazy compilation).
func timing(c *build.Compiled, in *tensors.Tensor, runs int) ([]float32, time.Duration) {
	var out []float32
	var d time.Duration
	for i := 0; i < runs; i++ {
		t1 := time.Now()
		out = runOnce(c, in)
		d = time.Since(t1)
	}
	return out, d
}

func maxDiff(a, b []float32) float64 {
	if len(a) != len(b) {
		return math.Inf(1)
	}
	m := 0.0
	for i := range a {
		if d := math.Abs(float64(a[i]) - float64(b[i])); d > m {
			m = d
		}
	}
	return m
}

// firstLine returns the first line of an error (graph build errors often
// carry multi-line stack-like context).
func firstLine(s string) string {
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			return s[:i]
		}
	}
	return s
}
