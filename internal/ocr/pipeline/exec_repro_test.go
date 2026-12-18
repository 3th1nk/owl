package pipeline_test

import (
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/gomlx/compute"
	"github.com/gomlx/compute/gobackend"
	"github.com/gomlx/gomlx/core/tensors"

	"github.com/3th1nk/owl/internal/ocr/build"
	"github.com/3th1nk/owl/internal/ocr/imops"
	"github.com/3th1nk/owl/internal/ocr/onnx"
	"github.com/3th1nk/owl/internal/ocr/pipeline"
)

// TestExecReuseRepro minimal reproduction of output pollution when multiple
// execs share one gomlx backend.
// Symptom (2026-12-12, M4): alternating det(896x256) and det(224x4000) on a
// shared backend, one side's first execution outputs wrong values (~0.95 off),
// while reused executions become normal (4e-6); independent backends are
// correct across all 3 rounds. solo mode (OWL_S0B_EXEC_MODE=solo) is the
// single-exec control (all correct); sepbackend is an independent-backend
// control (all correct); twodet runs two det sizes on a shared backend (the
// earlier-compiled one errs on first execution).
func TestExecReuseRepro(t *testing.T) {
	models := os.Getenv("OWL_S0B_MODELS")
	imgs := os.Getenv("OWL_S0B_IMGS")
	if models == "" || imgs == "" {
		t.Skip("requires environment variables")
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

	loadProb := func(name string, w, h int) ([]float32, *imops.Image) {
		rgb := imageToRGBT(t, filepath.Join(imgs, name))
		in, err := pipeline.DetPreprocess(rgb)
		if err != nil {
			t.Fatal(err)
		}
		if in.W != w || in.H != h {
			t.Fatalf("%s size %dx%d != %dx%d", name, in.W, in.H, w, h)
		}
		c := compileDetT2(backend, m, w, h)
		defer c.Finalize()
		inT := tensors.FromFlatDataAndDimensions(in.Data, 1, h, w, 3)
		out := c.MustRun(inT)
		var f []float32
		if err := out.ConstFlatData(func(v any) { f = v.([]float32) }); err != nil {
			t.Fatal(err)
		}
		return append([]float32(nil), f...), rgb
	}

	// independent reference: single-execution output of each image
	refTest, _ := loadProb("test.png", 896, 256)
	refLong, _ := loadProb("detnorm_long.png", 224, 4000)

	// shared exec: alternate for 3 rounds
	cTest := compileDetT2(backend, m, 896, 256)
	cLong := compileDetT2(backend, m, 224, 4000)
	defer cTest.Finalize()
	defer cLong.Finalize()

	rgbTest := imageToRGBT(t, filepath.Join(imgs, "test.png"))
	inTest, err := pipeline.DetPreprocess(rgbTest)
	if err != nil {
		t.Fatal(err)
	}
	rgbLong := imageToRGBT(t, filepath.Join(imgs, "detnorm_long.png"))
	inLong, err := pipeline.DetPreprocess(rgbLong)
	if err != nil {
		t.Fatal(err)
	}

	run := func(c *build.Compiled, in *pipeline.DetInput) []float32 {
		inT := tensors.FromFlatDataAndDimensions(in.Data, 1, in.H, in.W, 3)
		out := c.MustRun(inT)
		var f []float32
		if err := out.ConstFlatData(func(v any) { f = v.([]float32) }); err != nil {
			t.Fatal(err)
		}
		return append([]float32(nil), f...)
	}

	if os.Getenv("OWL_S0B_EXEC_MODE") == "twodet" {
		// det multiple sizes sharing one backend: alternate between 896x256 and 896x1312
		cA := compileDetT2(backend, m, 896, 256)
		cB := compileDetT2(backend, m, 896, 1312)
		defer cA.Finalize()
		defer cB.Finalize()
		rgbDT := imageToRGBT(t, filepath.Join(imgs, "test.png"))
		inA, err := pipeline.DetPreprocess(rgbDT)
		if err != nil {
			t.Fatal(err)
		}
		rgbDB := imageToRGBT(t, filepath.Join(imgs, "detnorm_test.png"))
		inB, err := pipeline.DetPreprocess(rgbDB)
		if err != nil {
			t.Fatal(err)
		}
		refA, _ := loadProb("test.png", 896, 256)
		refB2, _ := loadProb("detnorm_test.png", 896, 1312)
		for round := 1; round <= 3; round++ {
			gA := run(cA, inA)
			gB := run(cB, inB)
			t.Logf("twoDet round %d: A diff %.3g, B diff %.3g", round, maxDiff(gA, refA), maxDiff(gB, refB2))
		}
		return
	}
	if os.Getenv("OWL_S0B_EXEC_MODE") == "sepbackend" {
		// separate backend experiment: long's exec is compiled and run on an independent backend
		b2, err2 := gobackend.New("")
		if err2 != nil {
			t.Fatal(err2)
		}
		cSolo := compileDetT2(b2, m, 224, 4000)
		defer cSolo.Finalize()
		cTest := compileDetT2(backend, m, 896, 256)
		defer cTest.Finalize()
		for round := 1; round <= 3; round++ {
			gotT := run(cTest, inTest)
			got := run(cSolo, inLong)
			t.Logf("sep round %d: test diff %.3g, long diff %.3g", round, maxDiff(gotT, refTest), maxDiff(got, refLong))
		}
		return
	}
	if os.Getenv("OWL_S0B_EXEC_MODE") == "solo" {
		// single exec: compile only long and run 3 times in a row (distinguish first-execution inherent error vs multi-exec interference)
		cSolo := compileDetT2(backend, m, 224, 4000)
		defer cSolo.Finalize()
		for round := 1; round <= 3; round++ {
			got := run(cSolo, inLong)
			t.Logf("solo round %d: long diff %.3g", round, maxDiff(got, refLong))
		}
		return
	}
	for round := 1; round <= 3; round++ {
		gotTest := run(cTest, inTest)
		gotLong := run(cLong, inLong)
		dT := maxDiff(gotTest, refTest)
		dL := maxDiff(gotLong, refLong)
		t.Logf("round %d: test diff %.3g, long diff %.3g", round, dT, dL)
	}
	_ = rgbTest
	_ = rgbLong
}

func maxDiff(a, b []float32) float64 {
	var m float64
	for i := range a {
		d := absF64(float64(a[i]) - float64(b[i]))
		if d > m {
			m = d
		}
	}
	return m
}

func absF64(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func compileDetT2(backend compute.Backend, m *onnx.Model, w, h int) *build.Compiled {
	c, err := build.Compile(backend, m, build.Options{BatchSize: 1, InputNCHW: []int{1, 3, h, w}})
	if err != nil {
		panic(err)
	}
	return c
}

var _ = image.Point{}
