package build

// det/rec/cls 的整模型延迟基线（env 门控：OWL_S0B_MODELS）。
// 注意：后端编译是惰性的（MustRun 首跑触发），Compile 计时为 0；首跑
// 含惰性编译，与稳态的差即编译成本（实测 det ~70ms，非耗时大头）。
// 须 GOEXPERIMENT=simd 构建（否则 SIMD 核静默缺失，慢一个数量级）。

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
		t.Fatalf("读模型: %v", err)
	}
	m, err := onnx.Parse(data)
	if err != nil {
		t.Fatalf("onnx.Parse: %v", err)
	}
	c, err := Compile(backend, m, Options{BatchSize: batchSize})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}

	in := tensors.FromFlatDataAndDimensions(make([]float32, inElems), inDims...)
	durs := make([]time.Duration, 4)
	for i := range durs {
		t1 := time.Now()
		_ = c.MustRun(in)
		_ = c.MustRun(in) // 对策：跑两遍取第二遍（exec 污染）
		durs[i] = time.Since(t1)
	}
	t.Logf("%s batch%d %v: 首跑(含惰性编译) %v | 稳态双跑 %v %v %v",
		filepath.Base(modelFile), batchSize, inDims[1:3],
		durs[0].Round(time.Millisecond),
		durs[1].Round(time.Millisecond), durs[2].Round(time.Millisecond),
		durs[3].Round(time.Millisecond))
}

func TestModelTiming(t *testing.T) {
	models := os.Getenv("OWL_S0B_MODELS")
	if models == "" {
		t.Skip("需要 OWL_S0B_MODELS")
	}
	backend, err := gobackend.New("")
	if err != nil {
		t.Fatal(err)
	}
	// det：两档典型整页尺寸（32 倍数）。
	timeSteadyRuns(t, backend, filepath.Join(models, "det.onnx"), 1, []int{1, 1248, 1760, 3}, 1248*1760*3)
	timeSteadyRuns(t, backend, filepath.Join(models, "det.onnx"), 1, []int{1, 1504, 2016, 3}, 1504*2016*3)
	// rec：批 6 宽 640；cls：批 6。
	timeSteadyRuns(t, backend, filepath.Join(models, "rec.onnx"), 6, []int{6, 48, 640, 3}, 6*48*640*3)
	timeSteadyRuns(t, backend, filepath.Join(models, "cls.onnx"), 6, []int{6, pipeline.CLS_H, pipeline.CLS_W, 3}, 6*pipeline.CLS_H*pipeline.CLS_W*3)
}
