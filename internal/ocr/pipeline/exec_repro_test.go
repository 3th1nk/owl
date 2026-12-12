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

// TestExecReuseRepro gomlx 同 backend 多 exec 场景的输出污染最小复现。
// 现象(2026-12-12,M4):共享 backend 上交替执行 det(896x256)与
// det(224x4000),其中一方的首次执行输出错误(差 0.95 级),复用执行后
// 转为正常(4e-6);独立 backend 则 3 轮全对。solo 模式(OWL_S0B_EXEC_MODE=
// solo)为单 exec 对照(全对);sepbackend 为独立 backend 对照(全对);
// twodet 为 det 双尺寸共享 backend(先编译者首次执行错)。
func TestExecReuseRepro(t *testing.T) {
	models := os.Getenv("OWL_S0B_MODELS")
	imgs := os.Getenv("OWL_S0B_IMGS")
	if models == "" || imgs == "" {
		t.Skip("需要环境变量")
	}
	data, err := os.ReadFile(filepath.Join(models, "det.onnx"))
	if err != nil {
		t.Skip("无模型")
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
			t.Fatalf("%s 尺寸 %dx%d != %dx%d", name, in.W, in.H, w, h)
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

	// 独立参照:两图各自单次执行的输出
	refTest, _ := loadProb("test.png", 896, 256)
	refLong, _ := loadProb("detnorm_long.png", 224, 4000)

	// 共享 exec:交替执行 3 轮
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
		// det 多尺寸共享同一 backend:896x256 与 896x1312 交替执行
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
			t.Logf("twoDet 轮 %d: A 差 %.3g, B 差 %.3g", round, maxDiff(gA, refA), maxDiff(gB, refB2))
		}
		return
	}
	if os.Getenv("OWL_S0B_EXEC_MODE") == "sepbackend" {
		// 独立 backend 实验:long 的 exec 用独立 backend 编译执行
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
			t.Logf("sep 轮 %d: test 差 %.3g, long 差 %.3g", round, maxDiff(gotT, refTest), maxDiff(got, refLong))
		}
		return
	}
	if os.Getenv("OWL_S0B_EXEC_MODE") == "solo" {
		// 单 exec:仅编译 long,连续执行 3 次(区分首次执行固有 vs 多 exec 干扰)
		cSolo := compileDetT2(backend, m, 224, 4000)
		defer cSolo.Finalize()
		for round := 1; round <= 3; round++ {
			got := run(cSolo, inLong)
			t.Logf("solo 轮 %d: long 差 %.3g", round, maxDiff(got, refLong))
		}
		return
	}
	for round := 1; round <= 3; round++ {
		gotTest := run(cTest, inTest)
		gotLong := run(cLong, inLong)
		dT := maxDiff(gotTest, refTest)
		dL := maxDiff(gotLong, refLong)
		t.Logf("轮 %d: test 差 %.3g, long 差 %.3g", round, dT, dL)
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
