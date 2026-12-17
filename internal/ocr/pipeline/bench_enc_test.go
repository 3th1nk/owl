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

// 公式 encoder 前向性能基准（env 门控：OWL_FORMULA_MODEL 指向 formula.onnx）。
// SIMD 构建 M4 基线 ~151ms（compute v0.1.45 原生 2D 深度卷积路径，即引擎
// 缺省 DwGrouped=true）；1D 展开路径 ~155ms，未修并行阈值的上游为 ~1.5s。
func TestBenchEncoder(t *testing.T) {
	modelPath := os.Getenv("OWL_FORMULA_MODEL")
	if modelPath == "" {
		t.Skip("未设 OWL_FORMULA_MODEL,跳过")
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
	comp.MustRunFormula(in) // 预热(惰性编译)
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
